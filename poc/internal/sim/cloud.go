package sim

import (
	"database/sql"
	"encoding/json"
	"flag"
	"log"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"

	"edgegw-poc/internal/outbox"
)

const cloudSchema = `
CREATE TABLE IF NOT EXISTS records (key TEXT PRIMARY KEY, lane INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS batches (gateway TEXT, lane INTEGER, seq INTEGER, PRIMARY KEY (gateway, lane, seq));
CREATE TABLE IF NOT EXISTS counters (name TEXT PRIMARY KEY, n INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS high_water (gateway TEXT, lane INTEGER, next_seq INTEGER NOT NULL, PRIMARY KEY (gateway, lane));`

// Cloud is a fake cloud ingestion endpoint. It commits idempotently by record
// key, and can inject failures before processing (cloud down) and after
// processing (acknowledgment lost, which forces a duplicate upload).
func Cloud(args []string) error {
	fs := flag.NewFlagSet("cloud", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:18081", "listen address")
	dbPath := fs.String("db", "cloud.db", "cloud database path")
	failRate := fs.Float64("fail-rate", 0, "fraction of uploads rejected before processing")
	dropAckRate := fs.Float64("drop-ack-rate", 0, "fraction of uploads processed but answered with an error")
	fs.Parse(args)

	db, err := outbox.OpenDB(*dbPath)
	if err != nil {
		return err
	}
	if _, err := db.Exec(cloudSchema); err != nil {
		return err
	}

	// Delivery latency for each lane: from the creation of a record on the
	// device to its first commit in the cloud. Device and cloud run on the same
	// machine, so they share one clock.
	delivery := map[uint8]*Latencies{outbox.LaneAlarm: {}, outbox.LaneTelemetry: {}}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /upload", func(w http.ResponseWriter, r *http.Request) {
		if rand.Float64() < *failRate {
			http.Error(w, "injected failure", http.StatusServiceUnavailable)
			return
		}
		var upload []struct {
			Lane    int    `json:"lane"`
			Seq     int64  `json:"seq"`
			Payload []byte `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&upload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		batches := make([]cloudBatch, len(upload))
		for i, u := range upload {
			recs, err := outbox.DecodeBatch(u.Payload)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			batches[i] = cloudBatch{lane: u.Lane, seq: u.Seq, recs: recs}
		}
		fresh, err := commitUploads(db, r.Header.Get("X-Gateway"), batches)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		now := time.Now()
		for _, rec := range fresh {
			if l, ok := delivery[rec.Lane]; ok {
				l.Add(now.Sub(time.Unix(0, rec.TS)))
			}
		}
		if rand.Float64() < *dropAckRate {
			http.Error(w, "injected lost acknowledgment", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// POST /heartbeat carries the next batch number of each lane. With it, the
	// cloud also finds batches that are missing at the end of a lane.
	mux.HandleFunc("POST /heartbeat", func(w http.ResponseWriter, r *http.Request) {
		var hb struct {
			Gateway string          `json:"gateway"`
			NextSeq map[uint8]int64 `json:"next_seq"`
		}
		if err := json.NewDecoder(r.Body).Decode(&hb); err != nil || hb.Gateway == "" {
			http.Error(w, "invalid heartbeat", http.StatusBadRequest)
			return
		}
		if err := recordHeartbeat(db, hb.Gateway, hb.NextSeq); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) {
		s, err := cloudStats(db)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(s)
	})
	mux.HandleFunc("GET /latency", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]Summary{
			"alarm":     delivery[outbox.LaneAlarm].Summary(),
			"telemetry": delivery[outbox.LaneTelemetry].Summary(),
		})
	})
	log.Printf("cloud listening on %s, fail-rate %.2f, drop-ack-rate %.2f", *addr, *failRate, *dropAckRate)
	return http.ListenAndServe(*addr, mux)
}

// recordHeartbeat stores the high-water mark of each lane. It only moves
// forward, because heartbeats can arrive out of order.
func recordHeartbeat(db *sql.DB, gateway string, next map[uint8]int64) error {
	for lane, n := range next {
		if _, err := db.Exec(`INSERT INTO high_water(gateway, lane, next_seq) VALUES (?, ?, ?)
			ON CONFLICT(gateway, lane) DO UPDATE SET next_seq = MAX(next_seq, excluded.next_seq)`, gateway, lane, n); err != nil {
			return err
		}
	}
	return nil
}

// commitUpload commits a batch idempotently and returns the records that the
// cloud did not have before.
type cloudBatch struct {
	lane int
	seq  int64
	recs []outbox.Record
}

func commitUpload(db *sql.DB, gateway string, lane int, seq int64, recs []outbox.Record) ([]outbox.Record, error) {
	return commitUploads(db, gateway, []cloudBatch{{lane, seq, recs}})
}

// commitUploads commits all the batches of one upload in one transaction.
func commitUploads(db *sql.DB, gateway string, batches []cloudBatch) ([]outbox.Record, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var fresh []outbox.Record
	dups := 0
	for _, b := range batches {
		res, err := tx.Exec(`INSERT OR IGNORE INTO batches(gateway, lane, seq) VALUES (?, ?, ?)`, gateway, b.lane, b.seq)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			if err := bump(tx, "duplicate_batches", 1); err != nil {
				return nil, err
			}
		}
		for _, rec := range b.recs {
			res, err := tx.Exec(`INSERT OR IGNORE INTO records(key, lane) VALUES (?, ?)`, rec.Key(), rec.Lane)
			if err != nil {
				return nil, err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				dups++
			} else {
				fresh = append(fresh, rec)
			}
		}
	}
	if err := bump(tx, "duplicate_records", dups); err != nil {
		return nil, err
	}
	return fresh, tx.Commit()
}

func bump(tx *sql.Tx, name string, n int) error {
	_, err := tx.Exec(`INSERT INTO counters(name, n) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET n = n + excluded.n`, name, n)
	return err
}

type CloudStats struct {
	Records          int64            `json:"records"`
	DuplicateRecords int64            `json:"duplicate_records"`
	DuplicateBatches int64            `json:"duplicate_batches"`
	BatchGaps        map[string]int64 `json:"batch_gaps"`
}

func cloudStats(db *sql.DB) (CloudStats, error) {
	s := CloudStats{BatchGaps: map[string]int64{}}
	if err := db.QueryRow(`SELECT COUNT(*) FROM records`).Scan(&s.Records); err != nil {
		return s, err
	}
	db.QueryRow(`SELECT n FROM counters WHERE name = 'duplicate_records'`).Scan(&s.DuplicateRecords)
	db.QueryRow(`SELECT n FROM counters WHERE name = 'duplicate_batches'`).Scan(&s.DuplicateBatches)
	// Batch seqs start at 1 per (gateway, lane) and are never reused. The
	// highest assigned seq is the larger of max(seq) in the cloud and the
	// high-water mark from the heartbeat minus 1. That number minus count(*)
	// is the number of batches the cloud did not receive. While a backlog
	// exists, it includes the backlog, so an alert fires only when the
	// number stays above zero after the backlog is gone. Without the
	// high-water mark, batches missing at the end of a lane stay invisible.
	rows, err := db.Query(`
		WITH lanes AS (
			SELECT gateway, lane FROM batches UNION SELECT gateway, lane FROM high_water)
		SELECT l.gateway, l.lane,
			MAX(COALESCE((SELECT MAX(seq) FROM batches b WHERE b.gateway = l.gateway AND b.lane = l.lane), 0),
			    COALESCE((SELECT next_seq - 1 FROM high_water h WHERE h.gateway = l.gateway AND h.lane = l.lane), 0))
			- (SELECT COUNT(*) FROM batches b WHERE b.gateway = l.gateway AND b.lane = l.lane)
		FROM lanes l`)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var gw string
		var lane, gaps int64
		if err := rows.Scan(&gw, &lane, &gaps); err != nil {
			return s, err
		}
		s.BatchGaps[gw+"/lane"+strconv.FormatInt(lane, 10)] = gaps
	}
	return s, rows.Err()
}
