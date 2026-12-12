package kis

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func TestHistoryBudgetNextAtRaceFree(t *testing.T) {
	p := newHistoryBudget(auth.NewManager(&config.Config{MyApp: "prod", MySec: "fixture"}))
	if p.err != nil {
		t.Fatal(p.err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				p.holdForTest()
				_ = p.nextAt()
				p.release()
				_ = p.nextAt()
			}
		}()
	}
	wg.Wait()
}

// countingServer counts accepted TCP connections and received HTTP requests.
func countingServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *atomic.Int32, *atomic.Int32) {
	var conns, reqs atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		handler(w, r)
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, &conns, &reqs
}

func newKeepAliveClient() *http.Client {
	return collectionHTTP(&http.Client{Transport: &http.Transport{}})
}

func TestCollectionHTTPReusesOneConnection(t *testing.T) {
	srv, conns, reqs := countingServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
	client := newKeepAliveClient()
	for i := 0; i < 5; i++ {
		resp, err := client.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	if conns.Load() != 1 || reqs.Load() != 5 {
		t.Fatalf("conns=%d reqs=%d, want 1 and 5", conns.Load(), reqs.Load())
	}
}

// A server that closes the connection right after each response while the client
// still believes it idle must never see one logical request twice.
func TestCollectionHTTPNeverResendsOnClosedIdleConnection(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var requests atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				buf := make([]byte, 4096)
				first := true
				for {
					n, err := c.Read(buf)
					if err != nil || n == 0 {
						c.Close()
						return
					}
					requests.Add(1)
					if first {
						first = false
						// keep-alive reply, then silently close without notice
						_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}"))
						time.AfterFunc(0, func() { c.Close() })
						continue
					}
					// Any later request on a connection is a second physical send.
					c.Close()
					return
				}
			}(c)
		}
	}()
	client := newKeepAliveClient()
	url := "http://" + ln.Addr().String()
	for i := 0; i < 20; i++ {
		before := requests.Load()
		resp, err := client.Get(url)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		if sent := requests.Load() - before; sent > 1 {
			t.Fatalf("logical request %d produced %d physical sends", i, sent)
		}
	}
}

// Forces the race net/http cannot avoid: the connection is closed by the server
// after the request was written, so the transport would retry on a fresh conn.
func TestCollectionHTTPBlocksTransparentRetryAfterServerClose(t *testing.T) {
	var requests atomic.Int32
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				buf := make([]byte, 4096)
				for {
					n, err := c.Read(buf)
					if err != nil || n == 0 {
						c.Close()
						return
					}
					if requests.Add(1) == 1 {
						_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}"))
						continue
					}
					c.Close() // drop every later request without answering
					return
				}
			}(c)
		}
	}()
	client := newKeepAliveClient()
	url := "http://" + ln.Addr().String()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	// Reused conn, request 2 is dropped after being written: net/http would
	// retry it on a new connection. Exactly one physical send is allowed.
	if resp, err := client.Get(url); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		t.Fatal("expected error from dropped request")
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("physical sends = %d, want 2 (one per logical request)", got)
	}
}

func TestCollectionHTTPThroughputAtFiveRPS(t *testing.T) {
	srv, conns, _ := countingServer(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(5 * time.Millisecond)
		_, _ = w.Write([]byte("{}"))
	})
	client := newKeepAliveClient()
	const interval = 200 * time.Millisecond
	const pages = 15
	start := time.Now()
	var next time.Time
	for i := 0; i < pages; i++ {
		if d := time.Until(next); d > 0 {
			time.Sleep(d)
		}
		resp, err := client.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		next = time.Now().Add(interval) // same release-time scheme as historyBudget
	}
	rate := float64(pages) / time.Since(start).Seconds()
	t.Logf("effective %.2f pages/s, conns=%d", rate, conns.Load())
	if conns.Load() != 1 {
		t.Fatalf("conns=%d", conns.Load())
	}
	if rate < 4.5 {
		t.Fatalf("effective rate %.2f pages/s, want >= 4.5", rate)
	}
}
