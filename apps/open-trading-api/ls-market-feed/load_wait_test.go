package main

import (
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
