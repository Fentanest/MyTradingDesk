// N9 connects the existing cold-start retry to the coordinator's 422/200
// contract. HTTP and WS are intercepted before DNS/TCP; pacing is unchanged.
package main

import (
	"context"
	"encoding/json"
	"github.com/gorilla/websocket"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type n9PeerMockRT func(*http.Request) (*http.Response, error)

func (f n9PeerMockRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func n9PeerMockStartup(t *testing.T, status func() int, dial func(context.Context, string, string) (net.Conn, error)) *Feed {
	t.Helper()
	dir := t.TempDir()
	catalog := filepath.Join(dir, "catalog", "kr")
	if err := os.MkdirAll(catalog, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(catalog, "kis-master-date.txt"), []byte("20261004"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(catalog, "symbols.json"), []byte(`[{"code":"000001","market":"KOSPI"},{"code":"000002","market":"KOSPI"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LS_FEED_DATA_ROOT", filepath.Join(dir, "catalog", "us"))
	secret := filepath.Join(dir, "synthetic.secret")
	if err := os.WriteFile(secret, []byte(strings.Repeat("synthetic", 8)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LS_COORDINATOR_URL", "http://coordinator.invalid")
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", secret)
	oldRT := http.DefaultTransport
	http.DefaultTransport = n9PeerMockRT(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "coordinator.invalid" {
			t.Errorf("unexpected HTTP destination")
			return nil, context.Canceled
		}
		code := 200
		body := ""
		switch r.URL.Path {
		case "/v2/ws-sessions":
			var q struct {
				Action   string `json:"action"`
				Boot     string `json:"boot_id"`
				Slot     string `json:"slot"`
				Revision uint64 `json:"revision"`
			}
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				return nil, err
			}
			state := "released"
			occupied := 0
			if q.Action == "reserve" {
				state = "reserved"
				occupied = 1
			}
			rows := []map[string]any{}
			if q.Action == "reserve" || q.Action == "release" {
				rows = append(rows, map[string]any{"caller": "ls-market-feed", "boot_id": q.Boot, "slot": q.Slot, "revision": q.Revision, "state": state})
			}
			payload, _ := json.Marshal(map[string]any{"schema_version": 1, "limit": 3, "occupied": occupied, "complete": true, "observed_at": "2026-11-13T03:00:00Z", "owners": map[string]string{"ls-market-feed": q.Boot, "core-engine": strings.Repeat("b", 32)}, "slots": rows})
			body = string(payload)
		case "/v2/ws-token":
			code = status()
			body = `{"access_token":"synthetic-only","expires_in":3600}`
		case "/v2/execute":
			t.Error("domestic master must not call LS REST")
			return nil, context.Canceled
		default:
			t.Errorf("unexpected HTTP path")
			return nil, context.Canceled
		}
		return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	oldDial := websocket.DefaultDialer
	websocket.DefaultDialer = &websocket.Dialer{NetDialContext: dial, HandshakeTimeout: time.Second}
	oldStagger := connectStagger
	connectStagger = time.Second
	t.Cleanup(func() { http.DefaultTransport = oldRT; websocket.DefaultDialer = oldDial; connectStagger = oldStagger })
	f := newFeed(Config{WSURL: "ws://wire.invalid/websocket", Markets: []string{"kospi"}, IncludeNoncommon: true, OverseasUniverse: "off", WatchlistRoot: dir, DataRoot: dir}, nil, time.FixedZone("KST", 9*3600))
	// Control returns after Close must finish before restoring the fake transport.
	t.Cleanup(func() {
		if !f.stopShards(testWaitLimit(t)) {
			t.Error("fixture shard shutdown incomplete")
		}
	})
	return f
}

func TestN9PeerColdStartWaitsForAdmission(t *testing.T) {
	var attempts, dials atomic.Int32
	entered := make(chan struct{}, 8)
	f := n9PeerMockStartup(t, func() int {
		n := attempts.Add(1)
		if n <= 3 {
			if dials.Load() != 0 {
				t.Error("WS dial before admission")
			}
			return 422
		}
		return 200
	}, func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		entered <- struct{}{}
		return nil, syscall.ECONNREFUSED
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := f.connectInitialShards(ctx, f.startShards, time.Millisecond, 2*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("admitted feed never dialed")
	}
	cancel()
	time.Sleep(20 * time.Millisecond)
	if attempts.Load() != 4 || f.initRetries.Load() != 3 || dials.Load() != 1 {
		t.Fatalf("attempts=%d retries=%d dials=%d", attempts.Load(), f.initRetries.Load(), dials.Load())
	}
}
func TestN9PeerColdStartCancelKeepsDialZero(t *testing.T) {
	var attempts, dials atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := n9PeerMockStartup(t, func() int {
		if attempts.Add(1) == 3 {
			cancel()
		}
		return 422
	}, func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, syscall.ECONNREFUSED
	})
	if err := f.connectInitialShards(ctx, f.startShards, time.Millisecond, 2*time.Millisecond); err == nil {
		t.Fatal("canceled wait succeeded")
	}
	if dials.Load() != 0 || attempts.Load() != 3 {
		t.Fatalf("attempts=%d dials=%d", attempts.Load(), dials.Load())
	}
}
