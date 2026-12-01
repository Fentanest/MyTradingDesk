package main

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Reuses the existing KIS control-pong write wait, without a new setting.
const socketControlWriteWait = 5 * time.Second
const socketProbeFailureThreshold = 3

type socketProbeError struct{ reason string }

func (e *socketProbeError) Error() string { return e.reason }

type socketProbeStats struct {
	lastPingSent, lastPongReceived, lastPongMissing atomic.Int64
	lastMatchedPingSent, lastMatchedPong            atomic.Int64
	sent, missing, writeErrors                      atomic.Uint64
	matched                                         atomic.Uint64
}
type socketProbeRequest struct {
	startedAt time.Time
	deadline  time.Time
	pongAt    time.Time
}
type socketProbe struct {
	mu                     sync.Mutex
	generation             string
	sequence               uint64
	pending                map[string]socketProbeRequest
	stats                  *socketProbeStats
	now                    func() time.Time
	consecutivePongMissing int
	consecutiveWriteErrors int
	unhealthy              bool
	onUnhealthy            func(error)
	// Production uses Conn.WriteControl; no receiver/store lock spans this call.
	sendControl func(payload []byte, deadline time.Time) error
}

func (p *socketProbe) send() bool {
	started := p.now()
	p.mu.Lock()
	p.sequence++
	key := p.generation + "/" + strconv.FormatUint(p.sequence, 10)
	p.pending[key] = socketProbeRequest{startedAt: started}
	p.mu.Unlock()
	err := p.sendControl([]byte(key), time.Now().Add(socketControlWriteWait))
	p.mu.Lock()
	request := p.pending[key]
	if err != nil {
		p.stats.writeErrors.Add(1)
		delete(p.pending, key)
		p.consecutiveWriteErrors++
		return p.finishCheck(p.consecutiveWriteErrors, "probe_write_error")
	}
	p.consecutiveWriteErrors = 0
	defer p.mu.Unlock()
	p.stats.lastPingSent.Store(started.UnixNano())
	p.stats.sent.Add(1)
	if !request.pongAt.IsZero() {
		delete(p.pending, key)
		return true
	}
	request.deadline = p.now().Add(socketControlWriteWait)
	p.pending[key] = request
	return true
}

func (p *socketProbe) noteRead() {
	p.mu.Lock()
	p.consecutivePongMissing = 0
	p.mu.Unlock()
}

func (p *socketProbe) pong(payload string, received time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.consecutivePongMissing = 0
	p.stats.lastPongReceived.Store(received.UnixNano())
	request, ok := p.pending[payload]
	if !ok || !request.pongAt.IsZero() {
		return
	}
	p.stats.matched.Add(1)
	p.stats.lastMatchedPingSent.Store(request.startedAt.UnixNano())
	p.stats.lastMatchedPong.Store(received.UnixNano())
	if request.deadline.IsZero() {
		request.pongAt = received
		p.pending[payload] = request
	} else {
		delete(p.pending, payload)
	}
}
func (p *socketProbe) expire(now time.Time) bool {
	p.mu.Lock()
	for key, request := range p.pending {
		if !request.deadline.IsZero() && !now.Before(request.deadline) {
			delete(p.pending, key)
			p.stats.missing.Add(1)
			p.stats.lastPongMissing.Store(now.UnixNano())
			p.consecutivePongMissing++
		}
	}
	return p.finishCheck(p.consecutivePongMissing, "probe_timeout")
}

// finishCheck releases the probe mutex before notifying the socket owner.
// It returns false once the probe has decided to end the generation.
func (p *socketProbe) finishCheck(failures int, reason string) bool {
	notify := !p.unhealthy && failures >= socketProbeFailureThreshold
	p.unhealthy = p.unhealthy || notify
	healthy := !p.unhealthy
	p.mu.Unlock()
	if notify && p.onUnhealthy != nil {
		p.onUnhealthy(&socketProbeError{reason: reason})
	}
	return healthy
}
func (p *socketProbe) earliestDeadline() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	var at time.Time
	for _, request := range p.pending {
		if !request.deadline.IsZero() && (at.IsZero() || request.deadline.Before(at)) {
			at = request.deadline
		}
	}
	return at
}
func nextSocketProbeBoundary(now time.Time) time.Time {
	return now.Truncate(time.Minute).Add(time.Minute)
}
func stopProbeTimer(timer *time.Timer) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}
func (p *socketProbe) run(ctx context.Context) {
	periodic := time.NewTicker(statusPublishInterval)
	defer periodic.Stop()
	boundary := time.NewTimer(nextSocketProbeBoundary(p.now()).Sub(p.now()))
	defer boundary.Stop()
	expiry := time.NewTimer(time.Hour)
	stopProbeTimer(expiry)
	defer expiry.Stop()
	// Start the three-probe window before the reader's longer idle deadline.
	if ctx.Err() != nil || !p.send() {
		return
	}
	for {
		var expiryC <-chan time.Time
		if deadline := p.earliestDeadline(); !deadline.IsZero() {
			wait := deadline.Sub(p.now())
			if wait < 0 {
				wait = 0
			}
			stopProbeTimer(expiry)
			expiry.Reset(wait)
			expiryC = expiry.C
		} else {
			stopProbeTimer(expiry)
		}
		select {
		case <-ctx.Done():
			return
		case <-periodic.C:
			if ctx.Err() != nil || !p.expire(p.now()) || !p.send() {
				return
			}
		case <-boundary.C:
			if ctx.Err() != nil || !p.expire(p.now()) || !p.send() {
				return
			}
			boundary.Reset(nextSocketProbeBoundary(p.now()).Sub(p.now()))
		case <-expiryC:
			if !p.expire(p.now()) {
				return
			}
		}
	}
}

func (s *Shard) newSocketProbe(conn *websocket.Conn, generation uint64) *socketProbe {
	if s.bus == nil || s.bus.observations == nil {
		return nil
	}
	store := s.bus.observations
	store.mu.Lock()
	defer store.mu.Unlock()
	key := observationGenerationKey(s.id, generation)
	state, ok := store.generations[key]
	if !ok {
		return nil
	}
	stats := &socketProbeStats{}
	state.facts.Probe = stats
	store.generations[key] = state
	return &socketProbe{generation: subscriptionGenerationID(store.bootID, s.id, generation), pending: map[string]socketProbeRequest{}, stats: stats, now: s.noticeNow, sendControl: func(payload []byte, deadline time.Time) error {
		return conn.WriteControl(websocket.PingMessage, payload, deadline)
	}}
}

type subscriptionProbeWire struct {
	LastPingSentAt        *string `json:"last_ping_sent_at"`
	LastPongReceivedAt    *string `json:"last_pong_received_at"`
	LastMatchedPingSentAt *string `json:"last_matched_ping_sent_at"`
	LastMatchedPongAt     *string `json:"last_matched_pong_received_at"`
	LastPongMissingAt     *string `json:"last_pong_missing_at"`
	PingsSent             uint64  `json:"pings_sent"`
	PongRepliesMatched    uint64  `json:"pong_replies_matched"`
	PongMissingCount      uint64  `json:"pong_missing_count"`
	PingWriteErrorCount   uint64  `json:"ping_write_error_count"`
}

func probeWire(stats *socketProbeStats) subscriptionProbeWire {
	if stats == nil {
		return subscriptionProbeWire{}
	}
	return subscriptionProbeWire{LastPingSentAt: atomicFactTime(&stats.lastPingSent), LastPongReceivedAt: atomicFactTime(&stats.lastPongReceived), LastMatchedPingSentAt: atomicFactTime(&stats.lastMatchedPingSent), LastMatchedPongAt: atomicFactTime(&stats.lastMatchedPong), LastPongMissingAt: atomicFactTime(&stats.lastPongMissing), PingsSent: stats.sent.Load(), PongRepliesMatched: stats.matched.Load(), PongMissingCount: stats.missing.Load(), PingWriteErrorCount: stats.writeErrors.Load()}
}
