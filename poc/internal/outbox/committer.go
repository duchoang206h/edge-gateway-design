package outbox

import (
	"context"
	"errors"
	"sync"
	"time"
)

var (
	ErrOverloaded = errors.New("gateway overloaded")
	ErrClosed     = errors.New("committer closed")
)

type submission struct {
	recs []Record
	done chan error // buffered, so the committer never waits for a caller that left
}

// Committer implements group commit: it collects submissions for up to
// window (or maxRecords), commits them in one transaction, then releases every
// waiter. An alarm in the group flushes it immediately.
type Committer struct {
	in         chan submission
	store      *Store
	window     time.Duration
	maxRecords int

	mu      sync.RWMutex // guards closed, and the send on in against close(in)
	closed  bool
	stopped chan struct{}
}

func NewCommitter(st *Store, window time.Duration, maxRecords, queue int) *Committer {
	c := &Committer{in: make(chan submission, queue), store: st, window: window,
		maxRecords: maxRecords, stopped: make(chan struct{})}
	go c.run()
	return c
}

// Submit returns nil once recs are durable. When the bounded queue is full it
// returns ErrOverloaded immediately, so the caller can push back on the device.
//
// When ctx ends first, Submit returns ctx.Err() and the caller must not
// acknowledge. The records may still be committed. That is safe: the device
// sends them again, and the cloud removes the duplicate.
func (c *Committer) Submit(ctx context.Context, recs []Record) error {
	s := submission{recs: recs, done: make(chan error, 1)}
	c.mu.RLock()
	if c.closed {
		c.mu.RUnlock()
		return ErrClosed
	}
	select {
	case c.in <- s:
	default:
		c.mu.RUnlock()
		return ErrOverloaded
	}
	c.mu.RUnlock()
	select {
	case err := <-s.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close refuses new submissions, commits everything already queued, and
// returns when the last group is durable.
func (c *Committer) Close() {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.in)
	}
	c.mu.Unlock()
	<-c.stopped
}

func hasAlarm(recs []Record) bool {
	for _, r := range recs {
		if r.Lane == LaneAlarm {
			return true
		}
	}
	return false
}

func (c *Committer) run() {
	defer close(c.stopped)
	for first := range c.in {
		group := []submission{first}
		n := len(first.recs)
		urgent := hasAlarm(first.recs)
		timer := time.NewTimer(c.window)
	collect:
		for !urgent && n < c.maxRecords {
			select {
			case s, ok := <-c.in:
				if !ok {
					break collect // closed: commit what we have
				}
				group = append(group, s)
				n += len(s.recs)
				urgent = hasAlarm(s.recs)
			case <-timer.C:
				break collect
			}
		}
		timer.Stop()
		byLane := map[uint8][]Record{}
		for _, s := range group {
			for _, r := range s.recs {
				byLane[r.Lane] = append(byLane[r.Lane], r)
			}
		}
		err := c.store.Commit(byLane)
		for _, s := range group {
			s.done <- err
		}
	}
}
