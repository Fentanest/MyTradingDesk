package handlers

// Client-disconnect cancellation for read-only portfolio reads.
//
// fasthttp v1.51.0 reads one request and then runs the handler in the same
// goroutine without watching the socket, and Fiber's default UserContext is
// context.Background(). A browser that navigates away therefore leaves
// /api/portfolio/projection and /api/portfolio/overview running for the whole
// 25-30s budget, still spending broker REST quota.
//
// The middleware below watches the raw connection with MSG_PEEK so it never
// consumes bytes. It only cancels the handler context when the peer really
// closed (FIN/RST). A pipelined next request is data, not a disconnect.

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v2"
)

// cancelOnClientDisconnect is applied route-by-route to the read-only
// portfolio routes. It must never be installed with group.Use because the same
// /api/portfolio prefix also carries operator mutations.
func cancelOnClientDisconnect(c *fiber.Ctx) error {
	prev := c.UserContext()
	ctx, stop := withClientDisconnectCancel(prev, c.Context().Conn())
	c.SetUserContext(ctx)
	defer func() {
		c.SetUserContext(prev)
		stop()
	}()
	return c.Next()
}

// withClientDisconnectCancel returns a child context that is canceled when the
// peer closes the TCP connection, plus a stop function that must be called when
// the handler returns.
//
// Connections that do not implement syscall.Conn keep the previous behavior:
// app.Test's in-memory connection and *tls.Conn (which has no SyscallConn
// method) get the parent context and a no-op stop. No watcher is started and
// nothing is canceled, so the existing context deadline still governs.
func withClientDisconnectCancel(parent context.Context, conn net.Conn) (context.Context, func()) {
	sysConn, ok := conn.(syscall.Conn)
	if !ok {
		return parent, func() {}
	}
	rawConn, err := sysConn.SyscallConn()
	if err != nil {
		return parent, func() {}
	}

	ctx, cancel := context.WithCancel(parent)
	var stopping atomic.Bool
	var disconnected atomic.Bool
	done := make(chan struct{})

	// fasthttp may have armed ReadTimeout for the request it just read. A stale
	// deadline would wake the watcher and look like a disconnect; clear it while
	// the handler owns the connection and restore it in stop().
	_ = conn.SetReadDeadline(time.Time{})

	go func() {
		defer close(done)
		readErr := rawConn.Read(func(fd uintptr) bool {
			var buf [1]byte
			n, _, recvErr := syscall.Recvfrom(int(fd), buf[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
			switch {
			case recvErr == syscall.EAGAIN || recvErr == syscall.EWOULDBLOCK || recvErr == syscall.EINTR:
				// Spurious wake-up: keep waiting in the poller.
				return false
			case recvErr != nil:
				disconnected.Store(true)
				return true
			case n == 0:
				// TCP FIN/EOF: the peer is gone.
				disconnected.Store(true)
				return true
			default:
				// Pipelined bytes are waiting for the next request. Peeked only,
				// so the handler chain keeps the stream intact.
				disconnected.Store(false)
				return true
			}
		})
		if stopping.Load() {
			return
		}
		if readErr != nil || disconnected.Load() {
			cancel()
		}
	}()

	var once sync.Once
	stop := func() {
		once.Do(func() {
			stopping.Store(true)
			// Interrupt a blocked rawConn.Read and join the watcher so no
			// goroutine outlives the request and no data race remains.
			_ = conn.SetReadDeadline(time.Now())
			<-done
			_ = conn.SetReadDeadline(time.Time{})
			cancel()
		})
	}
	return ctx, stop
}
