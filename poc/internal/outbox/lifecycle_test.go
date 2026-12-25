package outbox

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A device that restarts counts seq from 1 again. With the boot ID in the key,
// the cloud does not treat the new records as duplicates of the old ones.
func TestRecordKeyIncludesBootID(t *testing.T) {
	before := Record{Device: "dev-1", Boot: "boot-a", Seq: 1}
	after := Record{Device: "dev-1", Boot: "boot-b", Seq: 1}
	if before.Key() == after.Key() {
		t.Fatalf("records from two boots share the key %q", before.Key())
	}
	if before.Key() != (Record{Device: "dev-1", Boot: "boot-a", Seq: 1, Value: 9}).Key() {
		t.Fatal("the key must depend only on device, boot, and seq")
	}
}

// Close commits the work that is already queued, and refuses new work.
func TestCommitterCloseCommitsQueuedWorkAndRefusesNew(t *testing.T) {
	st, _ := openTemp(t)
	c := NewCommitter(st, time.Hour, 1_000_000, 16) // the window never ends by itself
	done := make(chan error, 1)
	go func() { done <- c.Submit(context.Background(), recs("a", 1, 3, LaneTelemetry)) }()
	time.Sleep(20 * time.Millisecond) // let the submission reach the queue
	c.Close()
	if err := <-done; err != nil {
		t.Fatalf("queued submission must be committed on close, got %v", err)
	}
	bl, err := st.Backlog()
	if err != nil || bl.Records != 3 {
		t.Fatalf("want 3 durable records after close, got %+v %v", bl, err)
	}
	if err := c.Submit(context.Background(), recs("a", 4, 1, LaneTelemetry)); !errors.Is(err, ErrClosed) {
		t.Fatalf("want ErrClosed after close, got %v", err)
	}
}

// A caller that gives up stops waiting. The commit still happens, which is
// safe: the device got no acknowledgment, so it sends again, and the cloud
// removes the duplicate.
func TestSubmitReturnsWhenContextEnds(t *testing.T) {
	st, _ := openTemp(t)
	c := NewCommitter(st, time.Hour, 1_000_000, 16)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.Submit(ctx, recs("a", 1, 1, LaneTelemetry)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want DeadlineExceeded, got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("Submit did not return when the context ended")
	}
}

func TestNextSeqReportsHighWaterMarkPerLane(t *testing.T) {
	st, _ := openTemp(t)
	for i := 0; i < 3; i++ {
		if err := st.Commit(map[uint8][]Record{LaneTelemetry: recs("a", 1+i, 1, LaneTelemetry)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Delete(LaneTelemetry, 3); err != nil {
		t.Fatal(err)
	}
	hw, err := st.NextSeq()
	if err != nil || hw[LaneTelemetry] != 4 {
		t.Fatalf("want next_seq 4 for telemetry, also after a delete, got %v %v", hw, err)
	}
	if _, ok := hw[LaneAlarm]; ok {
		t.Fatal("a lane without batches has no high-water mark")
	}
}

// The sync engine deletes the batches of one upload in one transaction, so a
// group of small alarm batches costs one fsync instead of one for each batch.
func TestDeleteBatchesRemovesOnlyTheGivenBatches(t *testing.T) {
	st, _ := openTemp(t)
	for i := 0; i < 4; i++ {
		if err := st.Commit(map[uint8][]Record{LaneAlarm: recs("a", 1+i, 1, LaneAlarm)}); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := st.Pending(3)
	if err != nil || len(pending) != 3 {
		t.Fatalf("want 3 pending batches, got %d %v", len(pending), err)
	}
	if err := st.DeleteBatches(pending); err != nil {
		t.Fatal(err)
	}
	left, _ := st.Pending(10)
	if len(left) != 1 || left[0].Seq != 4 {
		t.Fatalf("want only batch 4 left, got %+v", left)
	}
}
