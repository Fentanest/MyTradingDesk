package main

import (
	"io"
	"time"

	"github.com/gorilla/websocket"
)

const socketReadDeadline = feedStatusTTL

// The reader owns these fields. A control frame inside a fragmented data
// message cannot advance the public watermark before that message's hand-off.
type socketReadFacts struct {
	shard          *Shard
	generation     uint64
	inData         bool
	pendingControl time.Time
	restore        func()
	probe          *socketProbe
	journal        *socketJournalConnection
	handlingSince  time.Time
}

func (s *observationStore) MarkGenerationRead(shard int, generation uint64, at time.Time) {
	if s == nil || at.IsZero() {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if g, ok := s.generations[observationGenerationKey(shard, generation)]; ok && g.facts.LastRead != nil {
		g.facts.LastRead.Store(at.UnixNano())
	}
}
func (s *Shard) trackSocketReads(conn *websocket.Conn, generation uint64, probes ...*socketProbe) *socketReadFacts {
	r := &socketReadFacts{shard: s, generation: generation}
	ping, pong := conn.PingHandler(), conn.PongHandler()
	if len(probes) > 0 {
		r.probe = probes[0]
	}
	onControl := func(at time.Time) {
		if r.inData {
			r.pendingControl = at
		} else {
			r.publish(at)
		}
	}
	conn.SetPingHandler(func(data string) error {
		at := s.noticeNow()
		if r.probe != nil {
			r.probe.noteRead()
		}
		if err := conn.SetReadDeadline(time.Now().Add(socketReadDeadline)); err != nil {
			return err
		}
		if err := ping(data); err != nil {
			return err
		}
		r.journal.read(at, "WS_PING")
		onControl(at)
		return nil
	})
	conn.SetPongHandler(func(data string) error {
		at := s.noticeNow()
		if err := conn.SetReadDeadline(time.Now().Add(socketReadDeadline)); err != nil {
			return err
		}
		if err := pong(data); err != nil {
			return err
		}
		if r.probe != nil {
			r.probe.pong(data, at)
		}
		r.journal.read(at, "WS_PONG")
		onControl(at)
		return nil
	})
	r.restore = func() { conn.SetPingHandler(ping); conn.SetPongHandler(pong) }
	return r
}
func (r *socketReadFacts) publish(at time.Time) {
	if r.shard.bus != nil && r.shard.bus.observations != nil {
		r.shard.bus.observations.MarkGenerationRead(r.shard.id, r.generation, at)
	}
}
func (r *socketReadFacts) readMessage(conn *websocket.Conn) ([]byte, time.Time, error) {
	if err := conn.SetReadDeadline(time.Now().Add(socketReadDeadline)); err != nil {
		return nil, time.Time{}, err
	}
	_, reader, err := conn.NextReader()
	if err != nil {
		return nil, time.Time{}, err
	}
	r.inData = true
	raw, err := io.ReadAll(reader)
	if err == nil && r.probe != nil {
		r.probe.noteRead()
	}
	if err == nil && r.journal != nil {
		r.handlingSince = time.Now()
	}
	return raw, r.shard.noticeNow(), err
}

// Called after every decoded frame has completed Redis/roller hand-off. It
// publishes the read instant, not the later handler-completion clock.
// Also called on a fatal handler error, which must not advance the public watermark.
func (r *socketReadFacts) recordFrameHandling() {
	if r.journal != nil {
		r.journal.handled(r.handlingSince, time.Now())
	}
}

func (r *socketReadFacts) handled(at time.Time) {
	r.recordFrameHandling()
	if r.pendingControl.After(at) {
		at = r.pendingControl
	}
	r.pendingControl = time.Time{}
	r.inData = false
	r.publish(at)
}
