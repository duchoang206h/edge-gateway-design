package outbox

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// OpenDB opens SQLite in WAL mode with synchronous=FULL, so a committed
// transaction survives a process crash (and, on hardware that honors fsync,
// a power loss).
func OpenDB(path string) (*sql.DB, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Store is the gateway's durable outbox: immutable, compressed batches keyed by
// (lane, seq). seq is assigned per lane at commit time and never reused, so the
// cloud can detect gaps.
type Store struct {
	db     *sql.DB
	code   int // schema version that this build writes
	schema int // schema version of the store file
}

// migrations[n] moves the store from schema n-1 to schema n. Each one only
// adds (a column with a default, an index), so a build one version older can
// still read and write the store after a rollback (ADR-008).
var migrations = map[int]string{
	2: `ALTER TABLE batches ADD COLUMN codec INTEGER NOT NULL DEFAULT 1`,
	3: `CREATE INDEX IF NOT EXISTS batches_created ON batches(created)`,
}

const maxSchema = 3

type Batch struct {
	Lane    uint8
	Seq     int64
	Created int64
	Payload []byte
}

type Backlog struct {
	Batches          int64   `json:"batches"`
	Records          int64   `json:"records"`
	OldestAgeSeconds float64 `json:"oldest_age_seconds"`
}

func OpenStore(path string) (*Store, error) { return OpenStoreSchema(path, 1) }

// OpenStoreSchema opens the store as a build that writes schema code. An older
// store is migrated forward. A store one version newer is used as it is: that
// is the rollback case. A store two or more versions newer is refused.
func OpenStoreSchema(path string, code int) (*Store, error) {
	if code < 1 || code > maxSchema {
		return nil, fmt.Errorf("unknown schema version %d", code)
	}
	db, err := OpenDB(path)
	if err != nil {
		return nil, err
	}
	const schema = `
CREATE TABLE IF NOT EXISTS lanes (lane INTEGER PRIMARY KEY, next_seq INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS batches (
  lane    INTEGER NOT NULL,
  seq     INTEGER NOT NULL,
  created INTEGER NOT NULL,
  records INTEGER NOT NULL,
  payload BLOB    NOT NULL,
  PRIMARY KEY (lane, seq)
);`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	sv, err := migrate(db, code)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, code: code, schema: sv}, nil
}

// migrate brings the store up to schema code in one transaction and returns the
// schema version of the store afterwards.
func migrate(db *sql.DB, code int) (int, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var cur int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&cur); err != nil {
		return 0, err
	}
	if cur == 0 {
		cur = 1 // a new file, or one from before versioning: the base schema
	}
	if cur > code+1 {
		return 0, fmt.Errorf("store schema %d is newer than this build can read (schema %d, at most %d); roll forward instead", cur, code, code+1)
	}
	for v := cur + 1; v <= code; v++ {
		if _, err := tx.Exec(migrations[v]); err != nil {
			return 0, fmt.Errorf("migration to schema %d: %w", v, err)
		}
	}
	if code > cur {
		cur = code
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, cur)); err != nil {
		return 0, err
	}
	return cur, tx.Commit()
}

// StoreSchema returns the schema version of the store file.
func (s *Store) StoreSchema() int { return s.schema }

func (s *Store) Close() error { return s.db.Close() }

// Commit writes one batch per lane in a single transaction. A nil return means
// every record is durable and may be acknowledged.
func (s *Store) Commit(byLane map[uint8][]Record) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixNano()
	for lane, recs := range byLane {
		if len(recs) == 0 {
			continue
		}
		payload, err := EncodeBatch(recs)
		if err != nil {
			return err
		}
		var seq int64
		err = tx.QueryRow(`SELECT next_seq FROM lanes WHERE lane = ?`, lane).Scan(&seq)
		if errors.Is(err, sql.ErrNoRows) {
			seq = 1
		} else if err != nil {
			return err
		}
		if s.code >= 2 {
			// Schema 2 records the batch encoding. Schema 1 builds omit the
			// column, and the default fills it in.
			_, err = tx.Exec(`INSERT INTO batches(lane, seq, created, records, payload, codec) VALUES (?, ?, ?, ?, ?, 1)`,
				lane, seq, now, len(recs), payload)
		} else {
			_, err = tx.Exec(`INSERT INTO batches(lane, seq, created, records, payload) VALUES (?, ?, ?, ?, ?)`,
				lane, seq, now, len(recs), payload)
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO lanes(lane, next_seq) VALUES (?, ?)
ON CONFLICT(lane) DO UPDATE SET next_seq = excluded.next_seq`, lane, seq+1); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Pending returns unsynced batches, highest-priority lane first, oldest first within a lane.
func (s *Store) Pending(limit int) ([]Batch, error) {
	rows, err := s.db.Query(`SELECT lane, seq, created, payload FROM batches ORDER BY lane, seq LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Batch
	for rows.Next() {
		var b Batch
		if err := rows.Scan(&b.Lane, &b.Seq, &b.Created, &b.Payload); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// NextSeq returns, for each lane that has had a batch, the next batch number.
// Every number below it was assigned. The heartbeat sends it to the cloud as a
// high-water mark, so the cloud can also find missing batches at the end of a
// lane, which have no later batch to show the gap.
func (s *Store) NextSeq() (map[uint8]int64, error) {
	rows, err := s.db.Query(`SELECT lane, next_seq FROM lanes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uint8]int64{}
	for rows.Next() {
		var lane uint8
		var next int64
		if err := rows.Scan(&lane, &next); err != nil {
			return nil, err
		}
		out[lane] = next
	}
	return out, rows.Err()
}

// Delete removes a batch after the cloud has acknowledged it.
// DeleteBatches removes the batches of one upload in one transaction.
func (s *Store) DeleteBatches(bs []Batch) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, b := range bs {
		if _, err := tx.Exec(`DELETE FROM batches WHERE lane = ? AND seq = ?`, b.Lane, b.Seq); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Delete(lane uint8, seq int64) error {
	_, err := s.db.Exec(`DELETE FROM batches WHERE lane = ? AND seq = ?`, lane, seq)
	return err
}

func (s *Store) Backlog() (Backlog, error) {
	var b Backlog
	var oldest sql.NullInt64
	err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(records), 0), MIN(created) FROM batches`).
		Scan(&b.Batches, &b.Records, &oldest)
	if oldest.Valid {
		b.OldestAgeSeconds = time.Since(time.Unix(0, oldest.Int64)).Seconds()
	}
	return b, err
}
