package main

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/redis/go-redis/v9"
)

// A minute boundary is a delivery fact, not coverage-through. A consumer must
// join the referenced writer's actual application/generation/drop facts and
// its historical repair result before treating an unobserved minute as fresh.
// No OHLC row is generated for a minute without an observed trade.
type minuteBoundary struct {
	MinuteEndUTC  int64      `json:"minute_end_utc"`
	EmittedAt     string     `json:"emitted_at"`
	OwnerID       string     `json:"owner_id"`
	Sink          WriterSink `json:"sink"`
	State         string     `json:"state"`
	ObservedTrade bool       `json:"observed_trade"`
}

type closedMinute struct {
	bar      minuteBar
	accepted bool
}

func boundaryIdentity(code string, receipt WriterReceipt) string {
	if receipt.valid() {
		return receipt.OwnerID + ":" + receipt.Sink.key()
	}
	// Legacy/test readers cannot bind this to an applied generation; unknown.
	return "unattributed:" + code
}

// closeElapsed is serialized with accepted writer frames/retirement using the
// existing authority transition lock. This avoids publishing an older forming
// copy after the clock has committed its final copy. Frame observation clocks
// stay intact: the boundary's clock is emitted_at, never bar.observed_at.
func (r *MinuteRoller) closeElapsed(ctx context.Context, now time.Time) bool {
	if r == nil || r.rdb == nil {
		return false
	}
	end := now.Truncate(time.Minute).Unix()
	r.mu.Lock()
	codes := map[string]bool{}
	for code := range r.cur {
		codes[code] = true
	}
	for code := range r.captureStartedAt {
		codes[code] = true
	}
	r.mu.Unlock()
	names := make([]string, 0, len(codes))
	for code := range codes {
		names = append(names, code)
	}
	sort.Strings(names)
	active := map[string]bool{}
	complete := true
	for _, stateKey := range names {
		if r.authority != nil {
			r.authority.transition.Lock()
		}
		r.mu.Lock()
		receipt := r.captureAuthority[stateKey]
		current := r.cur[stateKey]
		if !receipt.valid() && current != nil {
			receipt = current.authority
		}
		code := stateKey
		if receipt.valid() {
			code = receipt.Sink.Symbol
		}
		id := boundaryIdentity(code, receipt)
		active[id] = true
		state := "emitted"
		closed := r.closedMinutes[id]
		observed := (current != nil && current.Ts == end-60 && current.observedTrade) || (closed.bar.Ts == end-60 && closed.bar.observedTrade)
		if closed.bar.Ts == end-60 && !closed.accepted && (current == nil || current.Ts != closed.bar.Ts) {
			if r.flush(ctx, code, &closed.bar) {
				closed.accepted = true
				r.closedMinutes[id] = closed
			} else {
				state, complete = "flush_failed", false
			}
		}
		if current != nil && current.Ts+60 <= end && !current.clockClosed {
			copy := *current
			copy.Finality = "final"
			accepted := r.flush(ctx, code, &copy)
			r.rememberClosedLocked(code, copy, accepted)
			if accepted {
				current.Finality, current.clockClosed = "final", true
			} else {
				state, complete = "flush_failed", false
			}
		}
		old := r.boundaries[id]
		if old.MinuteEndUTC != end || old.State != state || old.ObservedTrade != observed {
			r.boundaries[id] = minuteBoundary{MinuteEndUTC: end, EmittedAt: now.UTC().Format(time.RFC3339Nano),
				OwnerID: receipt.OwnerID, Sink: receipt.Sink, State: state, ObservedTrade: observed}
		}
		r.mu.Unlock()
		if r.authority != nil {
			r.authority.transition.Unlock()
		}
	}
	r.mu.Lock()
	for id := range r.boundaries {
		if !active[id] {
			delete(r.boundaries, id)
		}
	}
	for id, closed := range r.closedMinutes {
		if !active[id] {
			if closed.bar.Ts != 0 && !closed.accepted {
				r.recordCandleDiscard(closed.bar.observation, closed.bar.authority, time.Now(), "inactive_uncommitted_minute")
			}
			delete(r.closedMinutes, id)
		}
	}
	r.mu.Unlock()
	return complete
}

// Do not create/revive the feed's liveness hash or extend its TTL. The ordinary
// status publisher remains its sole heartbeat. Only this field is updated.
var minuteBoundaryPublish = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 or redis.call('PTTL', KEYS[1]) <= 0 then return 0 end
redis.call('HSET', KEYS[1], 'minute_boundaries', ARGV[1])
return 1
`)

func (r *MinuteRoller) boundarySnapshot() []minuteBoundary {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0, len(r.boundaries))
	for id := range r.boundaries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	rows := make([]minuteBoundary, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, r.boundaries[id])
	}
	return rows
}

func (r *MinuteRoller) publishBoundaries(ctx context.Context, statusKey string) bool {
	raw, err := json.Marshal(r.boundarySnapshot())
	if err != nil {
		return false
	}
	ok, err := minuteBoundaryPublish.Run(ctx, r.rdb, []string{statusKey}, raw).Int()
	if err != nil {
		r.warnf("minute-boundary", "minute boundary publication failed: %v", err)
	}
	return err == nil && ok == 1
}

func (r *MinuteRoller) runClock(ctx context.Context, publishFacts ...func(context.Context) error) {
	r.runClockForStatus(ctx, "md:feed:status", publishFacts...)
}

func (r *MinuteRoller) publishClosedMinute(ctx context.Context, statusKey string, closedAt time.Time, publishFacts func(context.Context) error) bool {
	accepted := r.closeElapsed(ctx, closedAt)
	published := r.publishBoundaries(ctx, statusKey)
	if !published || publishFacts == nil {
		return accepted && published
	}
	if err := publishFacts(ctx); err != nil {
		r.warnf("boundary-facts", "candle boundary receiver facts publish failed: %v", err)
		return false
	}
	if !accepted {
		return false
	}
	// This is only a wake-up. Consumers read and join the two status
	// fields again before relying on a minute boundary.
	if err := r.rdb.Publish(ctx, "md:wts:minute-boundary", closedAt.Truncate(time.Minute).Unix()).Err(); err != nil {
		r.warnf("boundary-wakeup", "candle boundary wake-up failed: %v", err)
		return false
	}
	return true
}

func (r *MinuteRoller) runClockForStatus(ctx context.Context, statusKey string, publishFacts ...func(context.Context) error) {
	var facts func(context.Context) error
	if len(publishFacts) > 0 {
		facts = publishFacts[0]
	}
	retry := false
	for {
		now := time.Now()
		delay := time.Until(now.Truncate(time.Minute).Add(time.Minute))
		if retry {
			delay = formingBarPublishInterval
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
		}
		// Reuse the existing forming publication cadence for failed writes;
		// never turn a failed flush into a successful delivery assertion.
		retry = !r.publishClosedMinute(ctx, statusKey, time.Now(), facts)
	}
}
