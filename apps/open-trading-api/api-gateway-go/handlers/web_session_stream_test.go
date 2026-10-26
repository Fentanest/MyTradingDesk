package handlers

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	fhws "github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/redis/go-redis/v9"
)

// A controllable clock proves open-stream use across the old absolute deadline.
type webStreamClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *webStreamClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *webStreamClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func webStreamFixture(t *testing.T) (*fiber.App, *WebSessions, *webStreamClock, string) {
	t.Helper()
	app, sessions, _ := webSessionFixture(t)
	clock := &webStreamClock{now: time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC)}
	sessions.now = clock.Now
	return app, sessions, clock, webLogin(t, app, "")
}

func webStreamServer(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- app.Listener(ln) }()
	t.Cleanup(func() {
		if err := app.ShutdownWithTimeout(2 * time.Second); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return "http://" + ln.Addr().String()
}

func endWebStreamSession(t *testing.T, mode string, app *fiber.App, clock *webStreamClock, cookie string) {
	t.Helper()
	if mode == "absolute-expiry" {
		clock.Advance(time.Second) // no request/frame: the deadline timer must close Done
	} else if mode == "eviction" {
		// Keep every other session equally recent. With equal last use, the
		// oldest issued session is evicted even if it still has a stream.
		var others []string
		for i := 0; i < webSessionLimit-1; i++ {
			clock.Advance(time.Minute)
			others = append(others, webLogin(t, app, ""))
		}
		for _, other := range others {
			webDo(t, app, webRequest("GET", "/fixture", "", other), 204)
		}
		webLogin(t, app, "")
	} else {
		webDo(t, app, webRequest("POST", "/auth/logout-all", "", cookie), 204)
	}
}

func TestWebSessionWSLifetime(t *testing.T) {
	for _, mode := range []string{"logout", "eviction", "absolute-expiry"} {
		t.Run(mode, func(t *testing.T) {
			app, sessions, clock, cookie := webStreamFixture(t)
			if mode == "absolute-expiry" {
				for _, session := range sessions.sessions {
					session.createdAt = clock.Now().Add(-30*24*time.Hour + time.Second)
				}
			}
			upstreamClosed := make(chan struct{})
			upgrader := fhws.Upgrader{}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer close(upstreamClosed)
				defer conn.Close()
				for {
					kind, data, err := conn.ReadMessage()
					if err != nil {
						return
					}
					if conn.WriteMessage(kind, data) != nil {
						return
					}
				}
			}))
			defer upstream.Close()
			RegisterWS(app, &Deps{WebSessions: sessions, RustEngine: upstream.URL})
			base := webStreamServer(t, app)
			headers := http.Header{"Cookie": {cookie}, "Origin": {webTestOrigin}}
			conn, _, err := fhws.DefaultDialer.Dial(strings.Replace(base, "http", "ws", 1)+"/api/realtime", headers)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.WriteMessage(fhws.TextMessage, []byte("synthetic-frame")); err != nil {
				t.Fatal(err)
			}
			conn.SetReadDeadline(time.Now().Add(testWaitLimit(t)))
			if _, data, err := conn.ReadMessage(); err != nil || string(data) != "synthetic-frame" {
				t.Fatal("bidirectional forwarding failed")
			}
			if mode != "absolute-expiry" {
				clock.Advance(webSessionTTL + time.Hour)
				status := webDo(t, app, webRequest("GET", "/auth/status", "", cookie), 200)
				if len(status.Cookies()) != 1 || !status.Cookies()[0].Expires.After(clock.Now()) {
					t.Fatal("open stream did not extend the session and browser cookie")
				}
				if err := conn.WriteMessage(fhws.TextMessage, []byte("after-old-expiry")); err != nil {
					t.Fatal(err)
				}
				if _, data, err := conn.ReadMessage(); err != nil || string(data) != "after-old-expiry" {
					t.Fatal("active websocket ended at the old absolute deadline")
				}
			}
			endWebStreamSession(t, mode, app, clock, cookie)
			if _, _, err := conn.ReadMessage(); err == nil {
				t.Fatal("browser socket remained open")
			} else if e, ok := err.(net.Error); ok && e.Timeout() {
				t.Fatal("browser socket timed out instead of closing")
			}
			select {
			case <-upstreamClosed:
			case <-time.After(testWaitLimit(t)):
				t.Fatal("upstream socket remained open")
			}
			webDo(t, app, webRequest("GET", "/api/realtime", "", cookie), 401)
		})
	}
}

func readWebSSEFrame(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	var frame strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal("SSE frame read failed:", err)
		}
		frame.WriteString(line)
		if line == "\n" {
			return frame.String()
		}
	}
}

func TestWebSessionSSELifetime(t *testing.T) {
	redisURL := os.Getenv("REDIS_TEST_URL")
	if redisURL == "" {
		t.Skip("REDIS_TEST_URL is required for isolated stream subscription test")
	}
	if redisURL != "redis://127.0.0.1:6416/15" {
		t.Fatal("stream test requires the approved isolated Redis endpoint")
	}
	md, err := marketdata.New(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer md.Close()
	options, _ := redis.ParseURL(redisURL)
	rdb := redis.NewClient(options)
	defer rdb.Close()
	ctx, cancel := context.WithTimeout(context.Background(), testWaitLimit(t))
	defer cancel()
	const channel = "md:tick:AUTH02TEST"
	waitSubscribers := func(t *testing.T, want int64) {
		t.Helper()
		deadline := time.Now().Add(testWaitLimit(t))
		for {
			counts, err := rdb.PubSubNumSub(ctx, channel).Result()
			if err != nil {
				t.Fatal(err)
			}
			if counts[channel] == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("subscription count=%d want=%d", counts[channel], want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	for _, mode := range []string{"logout", "eviction", "absolute-expiry"} {
		t.Run(mode, func(t *testing.T) {
			app, sessions, clock, cookie := webStreamFixture(t)
			if mode == "absolute-expiry" {
				for _, session := range sessions.sessions {
					session.createdAt = clock.Now().Add(-30*24*time.Hour + time.Second)
				}
			}
			app.Get("/stream", marketRedisStream(&Deps{MarketData: md}))
			base := webStreamServer(t, app)
			req, _ := http.NewRequest("GET", base+"/stream?codes=AUTH02TEST", nil)
			req.Header.Set("Cookie", cookie)
			resp, err := (&http.Client{Timeout: testWaitLimit(t)}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store, no-transform" {
				t.Fatal("SSE admission/cache contract")
			}
			reader := bufio.NewReader(resp.Body)
			readWebSSEFrame(t, reader) // connected
			readWebSSEFrame(t, reader) // axis
			waitSubscribers(t, 1)
			if err := rdb.Publish(ctx, channel, `{"price":"123"}`).Err(); err != nil {
				t.Fatal(err)
			}
			if frame := readWebSSEFrame(t, reader); !strings.Contains(frame, `"code":"AUTH02TEST"`) {
				t.Fatal("tick was not delivered")
			}
			if mode != "absolute-expiry" {
				clock.Advance(webSessionTTL + time.Hour)
				status := webDo(t, app, webRequest("GET", "/auth/status", "", cookie), 200)
				if len(status.Cookies()) != 1 || !status.Cookies()[0].Expires.After(clock.Now()) {
					t.Fatal("open stream did not extend the session and browser cookie")
				}
			}
			endWebStreamSession(t, mode, app, clock, cookie)
			if _, err := reader.ReadByte(); err == nil {
				t.Fatal("SSE emitted data after session ended")
			} else if e, ok := err.(net.Error); ok && e.Timeout() {
				t.Fatal("SSE timed out instead of closing")
			}
			waitSubscribers(t, 0)
			webDo(t, app, webRequest("GET", "/stream?codes=AUTH02TEST", "", cookie), 401)
		})
	}
}

func TestWebSessionInternalFillSurvivesLogout(t *testing.T) {
	app, _, clock, cookie := webStreamFixture(t)
	key := bytes.Repeat([]byte("k"), 32)
	bus := &fakeFillBus{live: make(chan string, 1), status: map[string]string{"session_state": "registered", "session_id": "synthetic"}}
	defer close(bus.live)
	RegisterFillStreamInternal(app, &Deps{FillBus: bus, FillStream: &FillStreamControl{
		key: key, Now: clock.Now, Heartbeat: 10 * time.Millisecond,
	}})
	base := webStreamServer(t, app)
	req, _ := http.NewRequest("GET", base+fillStreamPath+"?provider=ls", nil)
	ts := fmt.Sprint(clock.Now().Unix())
	req.Header.Set(fillTimestampHeader, ts)
	req.Header.Set(fillSignatureHeader, FillStreamSign(key, "GET", fillStreamPath, "provider=ls", ts))
	resp, err := (&http.Client{Timeout: testWaitLimit(t)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("signed internal admission status=%d", resp.StatusCode)
	}
	reader := bufio.NewReader(resp.Body)
	readWebSSEFrame(t, reader) // connected
	readWebSSEFrame(t, reader) // status, subscription established
	endWebStreamSession(t, "logout", app, clock, cookie)
	bus.live <- fillFixture("synthetic", 1, "SYNTHETIC")
	for {
		if strings.Contains(readWebSSEFrame(t, reader), "event: notice\n") {
			break
		}
	}
}

// A ready data/heartbeat branch can win select alongside cancellation. Check
// the per-frame guard directly as well; no bytes may enter the writer then.
func TestWebSessionSSEFrameGuard(t *testing.T) {
	done := make(chan struct{})
	now := time.Now()
	lifetime := &webStreamSession{session: &WebSession{Done: done, lastUsed: now}, store: &WebSessions{now: func() time.Time { return now }}}
	var output bytes.Buffer
	s := &sseStream{w: bufio.NewWriter(&output), session: lifetime}
	close(done)
	if s.Emit("", "synthetic") || s.Ping() {
		t.Fatal("revoked session accepted a frame")
	}
	s.w.Flush()
	if _, err := output.ReadByte(); err != io.EOF {
		t.Fatal("revoked session wrote bytes")
	}
}
