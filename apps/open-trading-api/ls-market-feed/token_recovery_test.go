package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// The fake coordinator has the production /v2/ws-token cache contract: readers
// share its token; only matching signed rejection feedback can replace it.
func tokenRecoveryCoordinator(t *testing.T, mode string) (*atomic.Int64, *atomic.Int64, *[]time.Time, *sync.Mutex) {
	t.Helper()
	var reads, mints atomic.Int64
	var mu sync.Mutex
	var times []time.Time
	cached := "fixture-old"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(strings.Repeat("x", 64)))
		mac.Write(body)
		if r.Header.Get("X-LS-Signature") != hex.EncodeToString(mac.Sum(nil)) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var request map[string]any
		if r.URL.Path != "/v2/ws-token" || json.Unmarshal(body, &request) != nil || request["caller"] != "ls-market-feed" || request["profile"] != "prod" || len(request) != 5 || request["ws_session_schema_version"] != float64(1) || request["process_boot_id"] == "" || (mode != "new-rejected" && request["rejected_token"] != "fixture-old") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reads.Add(1)
		mu.Lock()
		defer mu.Unlock()
		times = append(times, time.Now())
		if mode == "failure" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if mode == "unchanged" {
			cached = "fixture-old"
		}
		if mode == "new-rejected" && cached == request["rejected_token"] {
			cached = fmt.Sprintf("fixture-new-%d", mints.Add(1))
		}
		if mode == "success" && cached == request["rejected_token"] {
			mints.Add(1)
			cached = "fixture-current"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": cached, "expires_in": 300})
	}))
	t.Cleanup(server.Close)
	secret := filepath.Join(t.TempDir(), "coordinator.key")
	if err := os.WriteFile(secret, []byte(strings.Repeat("x", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LS_COORDINATOR_URL", server.URL)
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", secret)
	return &reads, &mints, &times, &mu
}

func TestLSTokenRecoveryAfterByeAcrossShards(t *testing.T) {
	reads, mints, _, _ := tokenRecoveryCoordinator(t, "success")
	var mu sync.Mutex
	attempts := map[string]int{}
	var oldRegistrations, recovered atomic.Int64
	allRecovered := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var msg map[string]map[string]string
		if conn.ReadJSON(&msg) != nil {
			return
		}
		code := msg["body"]["tr_key"]
		mu.Lock()
		attempts[code]++
		attempt := attempts[code]
		mu.Unlock()
		token := msg["header"]["token"]
		if token == "fixture-old" {
			oldRegistrations.Add(1)
			if attempt == 1 {
				_ = conn.WriteJSON(map[string]any{"header": map[string]string{"tr_cd": "S3_", "rsp_cd": registerOK}})
				_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "Bye"))
			} else {
				// Account rejects can have null tr_cd. Token recovery precedes routing.
				_ = conn.WriteJSON(map[string]any{"header": map[string]any{"tr_cd": nil, "rsp_cd": "IGW00121"}})
				_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "Bye"))
			}
		} else if token == "fixture-current" {
			_ = conn.WriteJSON(map[string]any{"header": map[string]string{"tr_cd": "S3_", "rsp_cd": registerOK}})
			if recovered.Add(1) == 2 {
				close(allRecovered)
			}
		}
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	bus, _ := observationTestBus(t, observationTestStore())
	var wg sync.WaitGroup
	var shards []*Shard
	for i, code := range []string{"005930", "000660"} {
		shard := NewShard(i, Config{WSURL: "ws" + strings.TrimPrefix(server.URL, "http"), FeedMode: "krx", Subscribe: []string{"trade"}}, "fixture-old", []Symbol{{Market: "kospi", Shcode: code}}, bus, func() string { return "본장" }, false)
		shards = append(shards, shard)
		wg.Add(1)
		go func() { defer wg.Done(); shard.Run(ctx) }()
	}
	select {
	case <-allRecovered:
		for ctx.Err() == nil && (shards[0].subscribed.Load() != 1 || shards[1].subscribed.Load() != 1) {
			time.Sleep(time.Millisecond)
		}
	case <-ctx.Done():
	}
	confirmed := shards[0].subscribed.Load() == 1 && shards[1].subscribed.Load() == 1
	cancel()
	wg.Wait()
	if !confirmed || recovered.Load() != 2 || oldRegistrations.Load() != 4 || reads.Load() != 2 || mints.Load() != 1 {
		t.Fatalf("recovered=%d rejected/initial registrations=%d coordinator_reads=%d physical_mints=%d", recovered.Load(), oldRegistrations.Load(), reads.Load(), mints.Load())
	}
	t.Logf("normal -> Bye -> IGW00121 -> success: shards=2 old_registrations=4 coordinator_reads=%d physical_mints=%d", reads.Load(), mints.Load())
}

func TestLSTokenRecoveryFailureUsesReconnectBackoff(t *testing.T) {
	tokenRecoveryBackoff(t, "failure")
}

func TestLSTokenRecoveryDoesNotReuseRejectedSharedCache(t *testing.T) {
	tokenRecoveryBackoff(t, "unchanged")
}

func TestLSTokenRecoveryNewTokenAlsoRejectedUsesReconnectBackoff(t *testing.T) {
	tokenRecoveryBackoff(t, "new-rejected")
}

func tokenRecoveryBackoff(t *testing.T, mode string) {
	t.Helper()
	reads, mints, times, mu := tokenRecoveryCoordinator(t, mode)
	var sockets atomic.Int64
	ctx, cancel := context.WithTimeout(context.Background(), 2400*time.Millisecond)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		sockets.Add(1)
		var msg any
		if conn.ReadJSON(&msg) != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{"header": map[string]string{"tr_cd": "S3_", "rsp_cd": "IGW00121"}})
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	bus, _ := observationTestBus(t, observationTestStore())
	shard := NewShard(0, Config{WSURL: "ws" + strings.TrimPrefix(server.URL, "http"), FeedMode: "krx", Subscribe: []string{"trade"}}, "fixture-old", []Symbol{{Market: "kospi", Shcode: "005930"}}, bus, func() string { return "본장" }, false)
	shard.Run(ctx)
	wantSockets, wantMints := int64(1), int64(0)
	if mode == "new-rejected" {
		wantSockets, wantMints = reads.Load()+1, reads.Load()
	}
	if sockets.Load() != wantSockets || reads.Load() < 1 || reads.Load() > 3 || mints.Load() != wantMints {
		t.Fatalf("sockets=%d coordinator_reads=%d physical_mints=%d", sockets.Load(), reads.Load(), mints.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	for i := 1; i < len(*times); i++ {
		if gap := (*times)[i].Sub((*times)[i-1]); gap < time.Second {
			t.Fatalf("retry gap=%s, backoff bypassed", gap)
		}
	}
	t.Logf("failed refresh: sockets=%d coordinator_reads=%d physical_mints=%d; existing exponential backoff retained", sockets.Load(), reads.Load(), mints.Load())
}
