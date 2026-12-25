package outbox

import (
	"path/filepath"
	"strings"
	"testing"
)

func openAt(t *testing.T, path string, schema int) *Store {
	t.Helper()
	st, err := OpenStoreSchema(path, schema)
	if err != nil {
		t.Fatalf("open with schema %d: %v", schema, err)
	}
	return st
}

// The rollback rule of ADR-008: version N-1 must read, write, and drain a
// store that version N has already migrated.
func TestOlderVersionUsesStoreMigratedByNewer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gw.db")

	v1 := openAt(t, path, 1)
	if err := v1.Commit(map[uint8][]Record{LaneTelemetry: recs("a", 1, 3, LaneTelemetry)}); err != nil {
		t.Fatal(err)
	}
	v1.Close()

	v2 := openAt(t, path, 2)
	if got := v2.StoreSchema(); got != 2 {
		t.Fatalf("v2 must migrate the store to schema 2, got %d", got)
	}
	if err := v2.Commit(map[uint8][]Record{LaneAlarm: recs("a", 4, 1, LaneAlarm)}); err != nil {
		t.Fatal(err)
	}
	v2.Close()

	// Rollback: v1 opens the schema-2 store.
	v1 = openAt(t, path, 1)
	defer v1.Close()
	if got := v1.StoreSchema(); got != 2 {
		t.Fatalf("v1 must not change the schema version, got %d", got)
	}
	if err := v1.Commit(map[uint8][]Record{LaneTelemetry: recs("a", 5, 2, LaneTelemetry)}); err != nil {
		t.Fatalf("v1 commit on a schema-2 store: %v", err)
	}
	p, err := v1.Pending(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 3 || p[0].Lane != LaneAlarm {
		t.Fatalf("v1 must see all 3 batches, alarm first, got %+v", p)
	}
	var n int
	for _, b := range p {
		got, err := DecodeBatch(b.Payload)
		if err != nil {
			t.Fatalf("v1 decode of batch %d/%d: %v", b.Lane, b.Seq, err)
		}
		n += len(got)
		if err := v1.Delete(b.Lane, b.Seq); err != nil {
			t.Fatal(err)
		}
	}
	if n != 6 {
		t.Fatalf("want 6 records across versions, got %d", n)
	}
}

func TestStoreRefusesSchemaTwoVersionsAhead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gw.db")
	openAt(t, path, 3).Close()
	_, err := OpenStoreSchema(path, 1)
	if err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("v1 must refuse a schema-3 store, got %v", err)
	}
}

func TestMigrationRunsOnceAndKeepsSequenceNumbers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gw.db")
	v1 := openAt(t, path, 1)
	if err := v1.Commit(map[uint8][]Record{LaneTelemetry: recs("a", 1, 1, LaneTelemetry)}); err != nil {
		t.Fatal(err)
	}
	v1.Close()
	openAt(t, path, 2).Close()
	v2 := openAt(t, path, 2) // second open: the migration must not run again
	defer v2.Close()
	if err := v2.Commit(map[uint8][]Record{LaneTelemetry: recs("a", 2, 1, LaneTelemetry)}); err != nil {
		t.Fatal(err)
	}
	p, err := v2.Pending(10)
	if err != nil || len(p) != 2 || p[1].Seq != 2 {
		t.Fatalf("want seq 1 and 2 after the migration, got %+v %v", p, err)
	}
}
