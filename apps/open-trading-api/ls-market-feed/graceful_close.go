package main

import (
	"context"
	"time"

	"github.com/gorilla/websocket"
)

// gracefulCloseBudget bounds the whole per-socket goodbye. stopShards waits 5s
// for every shard, so this must stay well below it.
const gracefulCloseBudget = 2 * time.Second

// closeGracefully runs only on process shutdown. A broker keeps the app-key
// session of a socket that just disappears (TCP close only) until its own
// timeout, which can block the next start with a reject. It waits for the
// registration writer to stop (one writer at a time), unsubscribes everything
// with the normal release message, sends a close frame (1000) and closes.
func (s *Shard) closeGracefully(conn *websocket.Conn, writerExited <-chan struct{}) {
	defer conn.Close()
	deadline := time.Now().Add(gracefulCloseBudget)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-writerExited:
	case <-timer.C:
		return // writer still busy: closing the TCP socket is the fallback
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	_ = conn.SetWriteDeadline(deadline)
	sent := map[Sub]struct{}{}
	for _, sub := range s.registrations() {
		sent[sub] = struct{}{}
	}
	_ = s.releaseRegistrationSet(ctx, conn, sent, nil, nil)
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "shutdown"), deadline)
}
