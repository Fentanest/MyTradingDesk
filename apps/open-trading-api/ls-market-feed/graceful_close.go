package main

import (
	"context"
	"time"

	"github.com/gorilla/websocket"
)

// gracefulCloseBudget bounds the whole per-socket goodbye. stopShards waits 5s
// for every shard, so this must stay well below it.
const gracefulCloseBudget = 2 * time.Second

// closeGracefully joins the registration writer and serializes with KIS reader
// writes before sending releases and close 1000. Closing the socket at the same
// deadline also interrupts an in-flight write; a mutex wait cannot delay return.
func (s *Shard) closeGracefully(conn *websocket.Conn, writerExited <-chan struct{}) {
	defer conn.Close()
	deadline := time.Now().Add(gracefulCloseBudget)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-writerExited:
		case <-ctx.Done():
			return
		}
		// SetWriteDeadline is a data-writer method in Gorilla too. A reader
		// PINGPONG may still be writing after the registration writer exits.
		if s.kis != nil {
			s.kis.writeMu.Lock()
		}
		if ctx.Err() == nil {
			_ = conn.SetWriteDeadline(deadline)
		}
		if s.kis != nil {
			s.kis.writeMu.Unlock()
		}
		if ctx.Err() != nil {
			return
		}
		sent := map[Sub]struct{}{}
		for _, sub := range s.registrations() {
			sent[sub] = struct{}{}
		}
		_ = s.releaseRegistrationSet(ctx, conn, sent, nil, nil)
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "shutdown"), deadline)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		// Close is allowed concurrently and breaks real network writes, including
		// the KIS reader's PONG. Do not wait here for a writer holding writeMu.
	}
}
