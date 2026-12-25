package outbox

import (
	"bytes"
	"compress/flate"
	"encoding/json"
	"fmt"
)

// Lanes, in sync priority order: a lower lane is always uploaded first.
const (
	LaneAlarm     uint8 = 0
	LaneTelemetry uint8 = 1
)

// Record is one normalized data point. (Device, Boot, Seq) is its identity,
// assigned by the device. Boot changes on each start of the device, because
// many devices count Seq from 1 again after a restart.
type Record struct {
	Device string  `json:"d"`
	Boot   string  `json:"b"`
	Seq    uint64  `json:"s"`
	Lane   uint8   `json:"l"`
	TS     int64   `json:"t"`
	Value  float64 `json:"v"`
}

func (r Record) Key() string { return fmt.Sprintf("%s/%s/%d", r.Device, r.Boot, r.Seq) }

// EncodeBatch serializes and compresses records. The PoC uses JSON+DEFLATE from
// the standard library; the design proposes a binary encoding with zstd.
func EncodeBatch(recs []Record) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := flate.NewWriter(&buf, flate.BestSpeed)
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(zw).Encode(recs); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func DecodeBatch(b []byte) ([]Record, error) {
	zr := flate.NewReader(bytes.NewReader(b))
	defer zr.Close()
	var recs []Record
	if err := json.NewDecoder(zr).Decode(&recs); err != nil {
		return nil, err
	}
	return recs, nil
}
