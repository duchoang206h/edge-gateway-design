package sim

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"edgegw-poc/internal/outbox"
)

// Devices simulates push devices with at-least-once delivery: each device
// sends batches with increasing sequence numbers and retries the same batch
// until the gateway acknowledges it. Every acknowledged key is appended to the
// acked log, which is the ground truth for verification.
func Devices(args []string) error {
	fs := flag.NewFlagSet("devices", flag.ExitOnError)
	gateway := fs.String("gateway", "http://127.0.0.1:18080", "gateway base URL")
	devices := fs.Int("devices", 20, "number of simulated devices")
	batch := fs.Int("batch", 10, "records per request")
	interval := fs.Duration("interval", 50*time.Millisecond, "pause between requests per device")
	duration := fs.Duration("duration", 60*time.Second, "how long to generate new data")
	ackedPath := fs.String("acked", "acked.log", "file receiving acknowledged record keys")
	fs.Parse(args)

	f, err := os.Create(*ackedPath)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	var mu sync.Mutex
	var acked, retries atomic.Int64
	start := time.Now()
	deadline := start.Add(*duration)
	var ackLatency Latencies

	var wg sync.WaitGroup
	for i := 0; i < *devices; i++ {
		wg.Add(1)
		go func(dev string) {
			defer wg.Done()
			// A new boot ID for each run of this process: seq starts at 1 again,
			// as it does on a real device after a restart.
			boot := strconv.FormatInt(start.UnixNano(), 36)
			client := &http.Client{Timeout: 3 * time.Second}
			var seq uint64
			for time.Now().Before(deadline) {
				recs := make([]outbox.Record, *batch)
				for j := range recs {
					seq++
					lane := outbox.LaneTelemetry
					if seq%100 == 0 {
						lane = outbox.LaneAlarm
					}
					recs[j] = outbox.Record{Device: dev, Boot: boot, Seq: seq, Lane: lane, TS: time.Now().UnixNano(), Value: rand.Float64()}
				}
				body, _ := json.Marshal(recs)
				sent := time.Now()
				for post(client, *gateway+"/ingest", body) != nil {
					retries.Add(1)
					time.Sleep(50*time.Millisecond + time.Duration(rand.Int64N(int64(50*time.Millisecond))))
				}
				ackLatency.Add(time.Since(sent)) // includes retries, as the device sees it
				mu.Lock()
				for _, r := range recs {
					fmt.Fprintln(w, r.Key())
				}
				mu.Unlock()
				acked.Add(int64(len(recs)))
				time.Sleep(*interval)
			}
		}(fmt.Sprintf("dev-%03d", i))
	}
	wg.Wait()
	if err := w.Flush(); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	elapsed := time.Since(start).Seconds()
	log.Printf("devices done: %d records acknowledged, %d retried requests", acked.Load(), retries.Load())
	log.Printf("throughput: %.0f acknowledged records/s over %.1f s", float64(acked.Load())/elapsed, elapsed)
	log.Printf("ack latency per request: %s", ackLatency.Summary())
	return f.Close()
}

func post(c *http.Client, url string, body []byte) error {
	resp, err := c.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
