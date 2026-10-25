package handlers

import (
	"context"
	"sync"
	"testing"
	"time"
)

// testWaitLimit bounds a wait for an event that must happen: until 5s before
// the go test deadline (an hour without one). A busy host then only slows the
// test, and an event that never comes still fails, at the deadline, instead of
// a short wall-clock guess deciding the verdict (W-LOADFLAKY-2).
func testWaitLimit(t *testing.T) time.Duration {
	if deadline, ok := t.Deadline(); ok {
		return time.Until(deadline) - 5*time.Second
	}
	return time.Hour
}

// testWaitLimitMS is testWaitLimit for fiber's app.Test timeout argument,
// never below 1ms (a negative value would make app.Test wait forever).
func testWaitLimitMS(t *testing.T) int {
	if ms := testWaitLimit(t).Milliseconds(); ms > 0 {
		return int(ms)
	}
	return 1
}

// manualDeadline is a context whose deadline the test expires at a chosen
// event; Err then reports context.DeadlineExceeded. "The deadline passed while
// X was in flight" then holds however slowly the host reaches X.
type manualDeadline struct {
	context.Context
	done chan struct{}
	once sync.Once
}

func newManualDeadline(parent context.Context) *manualDeadline {
	return &manualDeadline{Context: parent, done: make(chan struct{})}
}

func (c *manualDeadline) Done() <-chan struct{} { return c.done }

func (c *manualDeadline) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *manualDeadline) expire() { c.once.Do(func() { close(c.done) }) }
