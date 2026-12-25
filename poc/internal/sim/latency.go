package sim

import (
	"fmt"
	"slices"
	"sync"
	"time"
)

// Latencies collects durations and reports percentiles. It keeps every
// sample, which is fine for the size of a PoC run.
type Latencies struct {
	mu sync.Mutex
	ms []float64
}

func (l *Latencies) Add(d time.Duration) {
	l.mu.Lock()
	l.ms = append(l.ms, float64(d.Microseconds())/1000)
	l.mu.Unlock()
}

// Summary holds latency percentiles in milliseconds.
type Summary struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_ms"`
	P95 float64 `json:"p95_ms"`
	P99 float64 `json:"p99_ms"`
	Max float64 `json:"max_ms"`
}

func (l *Latencies) Summary() Summary {
	l.mu.Lock()
	xs := slices.Clone(l.ms)
	l.mu.Unlock()
	if len(xs) == 0 {
		return Summary{}
	}
	slices.Sort(xs)
	at := func(p float64) float64 { return xs[min(len(xs)-1, int(p*float64(len(xs))))] }
	return Summary{N: len(xs), P50: at(0.50), P95: at(0.95), P99: at(0.99), Max: xs[len(xs)-1]}
}

func (s Summary) String() string {
	return fmt.Sprintf("n=%d p50=%.1fms p95=%.1fms p99=%.1fms max=%.1fms", s.N, s.P50, s.P95, s.P99, s.Max)
}
