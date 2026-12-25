package outbox

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func openTemp(tb testing.TB) (*Store, string) {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "gw.db")
	st, err := OpenStore(path)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { st.Close() })
	return st, path
}

func recs(dev string, from, n int, lane uint8) []Record {
	out := make([]Record, n)
	for i := range out {
		out[i] = Record{Device: dev, Boot: "b1", Seq: uint64(from + i), Lane: lane, TS: int64(from + i), Value: float64(i)}
	}
	return out
}

func TestPendingReturnsAlarmsFirstAndDeleteDrains(t *testing.T) {
	st, _ := openTemp(t)
	if err := st.Commit(map[uint8][]Record{LaneTelemetry: recs("a", 1, 5, LaneTelemetry)}); err != nil {
		t.Fatal(err)
	}
	if err := st.Commit(map[uint8][]Record{LaneAlarm: recs("a", 6, 1, LaneAlarm)}); err != nil {
		t.Fatal(err)
	}
	p, err := st.Pending(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 2 || p[0].Lane != LaneAlarm {
		t.Fatalf("want alarm batch first of 2, got %+v", p)
	}
	got, err := DecodeBatch(p[1].Payload)
	if err != nil || len(got) != 5 || got[4].Seq != 5 {
		t.Fatalf("telemetry batch round trip: %v %+v", err, got)
	}
	for _, b := range p {
		if err := st.Delete(b.Lane, b.Seq); err != nil {
			t.Fatal(err)
		}
	}
	bl, err := st.Backlog()
	if err != nil || bl.Batches != 0 || bl.Records != 0 {
		t.Fatalf("backlog after drain: %+v %v", bl, err)
	}
}

func TestBatchSeqNeverReusedAfterDeleteAndReopen(t *testing.T) {
	st, path := openTemp(t)
	if err := st.Commit(map[uint8][]Record{LaneTelemetry: recs("a", 1, 1, LaneTelemetry)}); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(LaneTelemetry, 1); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st2, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if err := st2.Commit(map[uint8][]Record{LaneTelemetry: recs("a", 2, 1, LaneTelemetry)}); err != nil {
		t.Fatal(err)
	}
	p, err := st2.Pending(10)
	if err != nil || len(p) != 1 || p[0].Seq != 2 {
		t.Fatalf("want seq 2 after reopen, got %+v %v", p, err)
	}
}

func TestCommitterGroupsConcurrentSubmissions(t *testing.T) {
	st, _ := openTemp(t)
	c := NewCommitter(st, 10*time.Millisecond, 100000, 1024)
	const writers, per = 50, 20
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := c.Submit(context.Background(), recs(fmt.Sprintf("d%d", i), 1, per, LaneTelemetry)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	bl, err := st.Backlog()
	if err != nil {
		t.Fatal(err)
	}
	if bl.Records != writers*per {
		t.Fatalf("want %d durable records, got %d", writers*per, bl.Records)
	}
	if bl.Batches >= writers {
		t.Fatalf("group commit did not group: %d batches for %d submissions", bl.Batches, writers)
	}
}

func TestCommitterRejectsWhenQueueFull(t *testing.T) {
	// No run loop, queue of one: the second submission must be refused at once.
	c := &Committer{in: make(chan submission, 1)}
	c.in <- submission{done: make(chan error, 1)}
	if err := c.Submit(context.Background(), recs("a", 1, 1, LaneTelemetry)); !errors.Is(err, ErrOverloaded) {
		t.Fatalf("want ErrOverloaded, got %v", err)
	}
}

func benchCommit(b *testing.B, perCommit int) {
	st, _ := openTemp(b)
	batch := recs("bench", 1, perCommit, LaneTelemetry)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := st.Commit(map[uint8][]Record{LaneTelemetry: batch}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.N*perCommit)/b.Elapsed().Seconds(), "records/s")
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "commits/s")
}

func BenchmarkCommit1(b *testing.B)    { benchCommit(b, 1) }
func BenchmarkCommit100(b *testing.B)  { benchCommit(b, 100) }
func BenchmarkCommit1000(b *testing.B) { benchCommit(b, 1000) }
func BenchmarkCommit5000(b *testing.B) { benchCommit(b, 5000) }
