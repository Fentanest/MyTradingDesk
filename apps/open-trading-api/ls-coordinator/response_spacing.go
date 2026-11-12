package main

import (
	"context"
	"errors"
	"time"
)

// The 2026-11-12 ledger shows 14–27% rejection near the preceding response,
// versus 2–3% at least 0.5s after it. Keep this common read-side boundary;
// the provider's per-TR send interval remains independent and unchanged.
const responseProtectionInterval = 500 * time.Millisecond

func guardsResponse(lane string) bool {
	l, err := parseLane(lane)
	return err == nil && l != LaneExecution
}

func responseDue(state *trState, now time.Time) time.Time {
	if state.inFlightID != "" {
		until := state.inFlightUntil.Add(responseProtectionInterval)
		if now.Before(state.inFlightUntil) {
			return until
		}
		// The bounded transport context has expired. A missing callback must
		// not keep another reader parked forever, nor release a newer flight.
		state.inFlightID = ""
		state.inFlightUntil = time.Time{}
		if until.After(state.responseReady) {
			state.responseReady = until
		}
	}
	return state.responseReady
}

func finishResponse(state *trState, id string, at time.Time) {
	if state.inFlightID != id {
		return
	}
	state.inFlightID = ""
	state.inFlightUntil = time.Time{}
	if next := at.Add(responseProtectionInterval); next.After(state.responseReady) {
		state.responseReady = next
	}
}

// Transport classification is shared by every TR, including OAuth and
// supervised orders. Reporting itself is never skipped.
func (c *Coordinator) ReportTransport(ctx context.Context, transportErr error, report Report) {
	report.callerCanceled = errors.Is(ctx.Err(), context.Canceled) && errors.Is(transportErr, context.Canceled)
	if report.callerCanceled {
		report.Detail += " caller_canceled=true"
	}
	c.Report(report)
}
