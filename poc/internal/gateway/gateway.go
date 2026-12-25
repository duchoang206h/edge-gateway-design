package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"edgegw-poc/internal/outbox"
)

// lastUpload is the Unix time in nanoseconds of the last upload that the cloud
// acknowledged, or of the start of the process.
var lastUpload atomic.Int64

// Run starts the gateway: device ingestion with acknowledgment after the
// commit, the sync loop, and the health endpoint.
func Run(args []string) error {
	fs := flag.NewFlagSet("gateway", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:18080", "listen address for device ingestion")
	dbPath := fs.String("db", "gateway.db", "local store path")
	cloud := fs.String("cloud", "http://127.0.0.1:18081", "cloud ingestion base URL")
	id := fs.String("id", "gw-1", "gateway ID")
	window := fs.Duration("commit-window", 20*time.Millisecond, "group-commit window")
	queue := fs.Int("queue", 256, "bounded ingestion queue (submissions)")
	version := fs.Int("version", 1, "store schema version that this build writes (stands for the release)")
	fault := fs.String("fault", "", "fault injection for the update test: stall (no uploads) or crash (exit after 2s)")
	stallAfter := fs.Duration("health-stall", 3*time.Second, "unhealthy when a backlog exists and no upload succeeded for this long")
	fs.Parse(args)

	st, err := outbox.OpenStoreSchema(*dbPath, *version)
	if err != nil {
		return err
	}
	c := outbox.NewCommitter(st, *window, 5000, *queue)
	lastUpload.Store(time.Now().UnixNano())

	// SIGTERM or SIGINT starts a graceful stop (see the end of Run).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	var workers sync.WaitGroup
	startSync := func() {
		workers.Add(2)
		go func() { defer workers.Done(); syncLoop(ctx, st, *cloud, *id) }()
		go func() { defer workers.Done(); heartbeatLoop(ctx, st, *cloud, *id) }()
	}
	switch *fault {
	case "":
		startSync()
	case "stall":
		// A bad release that accepts and commits data but never uploads it.
	case "crash":
		startSync()
		go func() {
			time.Sleep(2 * time.Second)
			log.Print("fault injection: crash")
			os.Exit(3)
		}()
	default:
		return fmt.Errorf("unknown fault %q", *fault)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /ingest", func(w http.ResponseWriter, r *http.Request) {
		var recs []outbox.Record
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&recs); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, rec := range recs {
			if rec.Device == "" || rec.Boot == "" || rec.Seq == 0 || rec.Lane > outbox.LaneTelemetry {
				http.Error(w, "invalid record", http.StatusBadRequest)
				return
			}
		}
		// The request context ends when the device disconnects. Then the
		// handler stops waiting, and the device gets no acknowledgment.
		switch err := c.Submit(r.Context(), recs); {
		case errors.Is(err, outbox.ErrOverloaded), errors.Is(err, outbox.ErrClosed):
			w.Header().Set("Retry-After", "1")
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		default:
			// Acknowledge only now: the records are durable in the local store.
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) {
		b, err := st.Backlog()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(b)
	})
	// GET /health is what the update agent watches. The gateway is unhealthy
	// when data waits to go up and no upload succeeded recently. A long cloud
	// outage also makes it unhealthy, so the agent must not roll back while the
	// cloud is known to be down (see poc/README.md).
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		b, err := st.Backlog()
		since := time.Since(time.Unix(0, lastUpload.Load()))
		ok := err == nil && (b.Batches == 0 || since < *stallAfter)
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"ok": ok, "version": *version, "store_schema": st.StoreSchema(),
			"backlog_batches": b.Batches, "since_last_upload_s": since.Seconds(),
		})
	})
	log.Printf("gateway %s version %d listening on %s, store %s (schema %d)", *id, *version, *addr, *dbPath, st.StoreSchema())
	srv := &http.Server{Addr: *addr, Handler: mux}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.ListenAndServe() }()
	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	// Graceful stop, in the order that keeps every acknowledgment true:
	//  1. Stop accepting requests, and let the running ones finish. Each one
	//     waits for its commit, so every acknowledgment that goes out is durable.
	//  2. Commit what is still in the queue of the committer.
	//  3. Stop the sync and the heartbeat. An upload that is cut off is not
	//     deleted, so it goes up again after the restart.
	//  4. Close the store.
	log.Print("stopping")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	c.Close()
	workers.Wait()
	if err := st.Close(); err != nil {
		return err
	}
	log.Print("stopped cleanly")
	return nil
}

// heartbeatLoop sends the high-water mark of each lane to the cloud every
// second. With it, the cloud also finds batches that are missing at the end of
// a lane, which no later batch reveals.
func heartbeatLoop(ctx context.Context, st *outbox.Store, cloud, id string) {
	client := &http.Client{Timeout: 2 * time.Second}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if next, err := st.NextSeq(); err == nil && len(next) > 0 {
			body, _ := json.Marshal(map[string]any{"gateway": id, "next_seq": next})
			if req, err := http.NewRequestWithContext(ctx, http.MethodPost, cloud+"/heartbeat", bytes.NewReader(body)); err == nil {
				if resp, err := client.Do(req); err == nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// syncLoop uploads pending batches in priority order and deletes them only
// after the cloud acknowledges them. It reads the head of the queue again
// before every upload, so a new alarm waits for at most the one upload in
// progress. (An earlier version uploaded up to 64 batches from one read, so an
// alarm could wait behind 64 telemetry batches.)
//
// One upload carries several batches of the same lane, up to maxUploadBatches
// and maxUploadBytes. Each alarm flushes its own commit group, so under load
// the alarm lane holds many batches of one record each. With one batch for
// each upload, the round trip and the two fsyncs (cloud commit and local
// delete) of each batch used up the uplink, and alarms fell behind.
//
// Failures back off with full jitter. The backoff grows only across
// consecutive failures and resets on any success, so sporadic errors do not
// throttle a healthy link (the first crash-test run showed escalating backoff
// collapsing catch-up throughput).
func syncLoop(ctx context.Context, st *outbox.Store, cloud, id string) {
	client := &http.Client{Timeout: 5 * time.Second}
	const base, maxBackoff = 100 * time.Millisecond, 2 * time.Second
	backoff := base
	sleep := func(d time.Duration) {
		select {
		case <-ctx.Done():
		case <-time.After(d):
		}
	}
	for ctx.Err() == nil {
		pending, err := st.Pending(maxUploadBatches)
		if err != nil || len(pending) == 0 {
			sleep(50 * time.Millisecond)
			continue
		}
		group := nextUpload(pending)
		if err := upload(ctx, client, cloud, id, group); err != nil {
			sleep(time.Duration(rand.Int64N(int64(backoff))))
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		backoff = base
		lastUpload.Store(time.Now().UnixNano())
		st.DeleteBatches(group)
	}
}

const (
	maxUploadBatches = 64
	maxUploadBytes   = 1 << 20
)

// nextUpload takes the batches at the head of the queue that share the lane
// of the first one, within the limits. pending is in priority order.
func nextUpload(pending []outbox.Batch) []outbox.Batch {
	n, size := 1, len(pending[0].Payload)
	for n < len(pending) && pending[n].Lane == pending[0].Lane && size+len(pending[n].Payload) <= maxUploadBytes {
		size += len(pending[n].Payload)
		n++
	}
	return pending[:n]
}

// UploadBatch is one batch in an upload request. The cloud commits all the
// batches of one request in one transaction.
type UploadBatch struct {
	Lane    uint8  `json:"lane"`
	Seq     int64  `json:"seq"`
	Payload []byte `json:"payload"`
}

func upload(ctx context.Context, c *http.Client, cloud, id string, bs []outbox.Batch) error {
	body := make([]UploadBatch, len(bs))
	for i, b := range bs {
		body[i] = UploadBatch{Lane: b.Lane, Seq: b.Seq, Payload: b.Payload}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cloud+"/upload", bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("X-Gateway", id)
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("cloud status %d", resp.StatusCode)
	}
	return nil
}
