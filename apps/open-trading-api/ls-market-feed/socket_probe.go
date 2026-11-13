package main

// Stage one observes control pings/pongs on the existing connection. Missing
// pongs and write errors never close or reconnect a socket.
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
	mu         sync.Mutex
	generation string
	sequence   uint64
	pending    map[string]socketProbeRequest
	stats      *socketProbeStats
	now        func() time.Time
	// Production uses Conn.WriteControl; no receiver/store lock spans this call.
	sendControl func(payload []byte, deadline time.Time) error
}

func (p *socketProbe) send() {
	started := p.now()
	p.mu.Lock()
	p.sequence++
	key := p.generation + "/" + strconv.FormatUint(p.sequence, 10)
	p.pending[key] = socketProbeRequest{startedAt: started}
	p.mu.Unlock()
	err := p.sendControl([]byte(key), time.Now().Add(socketControlWriteWait))
	p.mu.Lock()
	defer p.mu.Unlock()
	request := p.pending[key]
	if err != nil {
		p.stats.writeErrors.Add(1)
		delete(p.pending, key)
		return
	}
	p.stats.lastPingSent.Store(started.UnixNano())
	p.stats.sent.Add(1)
	if !request.pongAt.IsZero() {
		delete(p.pending, key)
		return
	}
	request.deadline = p.now().Add(socketControlWriteWait)
	p.pending[key] = request
}
func (p *socketProbe) pong(payload string, received time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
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
func (p *socketProbe) expire(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, request := range p.pending {
		if !request.deadline.IsZero() && !now.Before(request.deadline) {
			delete(p.pending, key)
			p.stats.missing.Add(1)
			p.stats.lastPongMissing.Store(now.UnixNano())
		}
	}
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
			if ctx.Err() != nil {
				return
			}
			p.expire(p.now())
			p.send()
		case <-boundary.C:
			if ctx.Err() != nil {
				return
			}
			p.expire(p.now())
			p.send()
			boundary.Reset(nextSocketProbeBoundary(p.now()).Sub(p.now()))
		case <-expiryC:
			p.expire(p.now())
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
	if !ok || state.ended {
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
