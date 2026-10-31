package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// gracefulServer records every text frame and how the client's socket ended.
func gracefulServer(t *testing.T) (url string, frames <-chan map[string]map[string]any, ended <-chan error) {
	t.Helper()
	got := make(chan map[string]map[string]any, 16)
	end := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			_, raw, err := c.ReadMessage()
			if err != nil {
				end <- err
				return
			}
			var msg map[string]map[string]any
			if json.Unmarshal(raw, &msg) == nil {
				got <- msg
			}
		}
	}))
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http"), got, end
}

func runGracefulShard(t *testing.T, closing bool) (frames <-chan map[string]map[string]any, ended <-chan error, serveReturned time.Duration) {
	t.Helper()
	url, frames, ended := gracefulServer(t)
	s := observationTestStore()
	bus, _ := observationTestBus(t, s)
	cfg := Config{WSURL: url, FeedMode: "unified", Subscribe: []string{"trade"}}
	shard := NewShard(0, cfg, "fixture", []Symbol{{Market: "kospi", Shcode: "005930"}}, bus, func() string { return "본장" }, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- shard.serve(ctx) }()
	select {
	case <-frames: // registration reached the broker
	case <-time.After(testWaitLimit(t)):
		t.Fatal("no registration")
	}
	if closing {
		shard.closing.Store(true)
	}
	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop within the shutdown limit")
	}
	return frames, ended, time.Since(start)
}

func TestShutdownReleasesRegistrationsAndSendsCloseFrame(t *testing.T) {
	frames, ended, took := runGracefulShard(t, true)
	select {
	case err := <-ended:
		if !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
			t.Fatalf("broker must see a normal close frame, got %v", err)
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("broker never saw the socket end")
	}
	select {
	case release := <-frames:
		if release["header"]["tr_type"] != "4" || !strings.Contains(release["body"]["tr_key"].(string), "005930") {
			t.Fatalf("unexpected release frame %v", release)
		}
	default:
		t.Fatal("registration must be released before the close frame")
	}
	if took >= gracefulCloseBudget+time.Second {
		t.Fatalf("goodbye took %s", took)
	}
}

func TestPlainCancelStillClosesWithoutGoodbye(t *testing.T) {
	_, ended, _ := runGracefulShard(t, false)
	select {
	case err := <-ended:
		if websocket.IsCloseError(err, websocket.CloseNormalClosure) {
			t.Fatalf("rebuild/reconnect cancel must keep the plain TCP close, got %v", err)
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("broker never saw the socket end")
	}
}
