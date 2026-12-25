package sim

import (
	"path/filepath"
	"testing"

	"edgegw-poc/internal/outbox"
)

// The last batches of a lane never arrive. No later batch shows the gap, so
// only the high-water mark from the heartbeat reveals it.
func TestCloudFindsMissingBatchesAtTheEndOfALane(t *testing.T) {
	db, err := outbox.OpenDB(filepath.Join(t.TempDir(), "cloud.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(cloudSchema); err != nil {
		t.Fatal(err)
	}
	for seq := int64(1); seq <= 3; seq++ {
		rec := outbox.Record{Device: "d", Boot: "b", Seq: uint64(seq), Lane: outbox.LaneTelemetry}
		if _, err := commitUpload(db, "gw", 1, seq, []outbox.Record{rec}); err != nil {
			t.Fatal(err)
		}
	}
	s, err := cloudStats(db)
	if err != nil || s.BatchGaps["gw/lane1"] != 0 {
		t.Fatalf("without a heartbeat the cloud sees no gap, got %v %v", s.BatchGaps, err)
	}
	// The gateway assigned batches 1 to 5, so batches 4 and 5 are missing.
	if err := recordHeartbeat(db, "gw", map[uint8]int64{1: 6}); err != nil {
		t.Fatal(err)
	}
	if s, _ := cloudStats(db); s.BatchGaps["gw/lane1"] != 2 {
		t.Fatalf("want 2 missing batches at the end of the lane, got %v", s.BatchGaps)
	}
	// A lane that has a high-water mark but no batch in the cloud.
	if err := recordHeartbeat(db, "gw", map[uint8]int64{0: 3, 1: 6}); err != nil {
		t.Fatal(err)
	}
	if s, _ := cloudStats(db); s.BatchGaps["gw/lane0"] != 2 {
		t.Fatalf("want 2 missing alarm batches, got %v", s.BatchGaps)
	}
	// An older heartbeat never lowers the high-water mark.
	if err := recordHeartbeat(db, "gw", map[uint8]int64{1: 2}); err != nil {
		t.Fatal(err)
	}
	if s, _ := cloudStats(db); s.BatchGaps["gw/lane1"] != 2 {
		t.Fatalf("an old heartbeat lowered the high-water mark: %v", s.BatchGaps)
	}
}
