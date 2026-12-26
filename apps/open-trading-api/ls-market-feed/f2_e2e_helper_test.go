package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// TestF2E2EFeedHelper runs only as a child of the Rust F2 E2E test. Its fake
// broker speaks WebSocket to the production Shard registration/reader loops.
func TestF2E2EFeedHelper(t *testing.T) {
	ready := os.Getenv("F2_E2E_FEED_READY")
	if ready == "" {
		t.Skip("F2 E2E child process only")
	}
	redisURL := testkit.RedisURL(t)
	bus, err := NewRedisBus(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.rdb.Close()
	ctx := context.Background()
	if err := bus.rdb.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{providerLS, providerKIS} {
		_ = bus.rdb.Del(ctx, "md:fill:"+provider+":recent", "md:fill:status:"+provider).Err()
	}
	defer func() {
		for _, provider := range []string{providerLS, providerKIS} {
			_ = bus.rdb.Del(ctx, "md:fill:"+provider+":recent", "md:fill:status:"+provider).Err()
		}
	}()

	type brokerSocket struct {
		mu         sync.Mutex
		conn       *websocket.Conn
		registered []string
	}
	type generation struct {
		shard  *Shard
		cancel context.CancelFunc
		done   chan struct{}
	}
	var mu sync.Mutex
	sockets := map[string]*brokerSocket{}
	generations := map[string]*generation{}
	material := kisCipherMaterial{key: "12345678901234567890123456789012", iv: "1234567890abcdef"}
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider := r.URL.Query().Get("provider")
		conn, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		entry := &brokerSocket{conn: conn}
		mu.Lock()
		sockets[provider] = entry
		mu.Unlock()
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var registration struct {
				Header struct {
					TrType string `json:"tr_type"`
				} `json:"header"`
				Body struct {
					TrCd  string `json:"tr_cd"`
					Input struct {
						TrID string `json:"tr_id"`
					} `json:"input"`
				} `json:"body"`
			}
			if json.Unmarshal(raw, &registration) != nil {
				continue
			}
			tr := registration.Body.TrCd
			if provider == providerKIS {
				tr = registration.Body.Input.TrID
			}
			entry.mu.Lock()
			entry.registered = append(entry.registered, tr)
			var ack string
			if provider == providerKIS {
				ack = fmt.Sprintf(`{"header":{"tr_id":"%s","tr_key":"SYNTHETIC_HTS_SENTINEL"},"body":{"rt_cd":"0","msg1":"SUBSCRIBE SUCCESS","output":{"iv":"%s","key":"%s"}}}`, tr, material.iv, material.key)
			} else if registration.Header.TrType == "1" {
				// Production LS account ACK (2026-09-26 probe): tr_cd null.
				ack = `{"header":{"rsp_cd":"00000","rsp_msg":"정상처리되었습니다","tr_cd":null,"tr_type":"1"},"body":null}`
			} else {
				ack = fmt.Sprintf(`{"header":{"rsp_cd":"00000","rsp_msg":"정상처리되었습니다","tr_cd":"%s","tr_type":"%s"},"body":null}`, tr, registration.Header.TrType)
			}
			_ = conn.WriteMessage(websocket.TextMessage, []byte(ack))
			entry.mu.Unlock()
		}
	}))
	defer broker.Close()
	wsBase := "ws" + strings.TrimPrefix(broker.URL, "http")
	start := func(provider string) error {
		cfg := Config{WSURL: wsBase + "?provider=" + provider, KISHTSID: "SYNTHETIC_HTS_SENTINEL", FeedMode: "unified", RegisterIntervalM: 1}
		var shard *Shard
		if provider == providerLS {
			shard = NewShard(0, cfg, "fixture-token", nil, bus, nil, true)
		} else {
			shard = NewKISShard(1, cfg, kisKey{ID: kisOrderKeyID, Active: true, SharedWithOrder: true}, newKISApprovals("http://127.0.0.1:1"), nil, nil, bus, nil)
			shard.kis.approval = "fixture-approval"
		}
		conn, _, err := websocket.DefaultDialer.Dial(cfg.WSURL, nil)
		if err != nil {
			return err
		}
		childCtx, cancel := context.WithCancel(ctx)
		g := &generation{shard: shard, cancel: cancel, done: make(chan struct{})}
		mu.Lock()
		generations[provider] = g
		mu.Unlock()
		go func() { defer close(g.done); _ = shard.serveConn(childCtx, conn) }()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if bus.rdb.HGet(ctx, "md:fill:status:"+provider, "session_state").Val() == "registered" {
				return nil
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		return fmt.Errorf("%s notice registration timed out", provider)
	}
	for _, provider := range []string{providerLS, providerKIS} {
		if err := start(provider); err != nil {
			t.Fatal(err)
		}
	}
	stop := make(chan struct{})
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider := r.URL.Query().Get("provider")
		switch r.URL.Path {
		case "/stop":
			select {
			case <-stop:
			default:
				close(stop)
			}
			w.WriteHeader(http.StatusNoContent)
		case "/status":
			mu.Lock()
			g := generations[provider]
			socket := sockets[provider]
			mu.Unlock()
			if g == nil || socket == nil {
				http.Error(w, "provider missing", 400)
				return
			}
			socket.mu.Lock()
			registrations := append([]string{}, socket.registered...)
			socket.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"session_id": g.shard.noticeStatus()["session_id"], "registrations": registrations, "session_state": g.shard.noticeStatus()["session_state"]})
		case "/rebuild", "/close":
			mu.Lock()
			old := generations[provider]
			mu.Unlock()
			if old == nil {
				http.Error(w, "provider missing", 400)
				return
			}
			old.cancel()
			select {
			case <-old.done:
			case <-time.After(3 * time.Second):
				http.Error(w, "old shard not closed", 500)
				return
			}
			if r.URL.Path == "/rebuild" {
				if err := start(provider); err != nil {
					http.Error(w, err.Error(), 500)
					return
				}
			}
			w.WriteHeader(http.StatusNoContent)
		case "/open":
			if err := start(provider); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case "/duplicate":
			if provider != providerLS && provider != providerKIS {
				http.Error(w, "bad provider", 400)
				return
			}
			items, err := bus.rdb.LRange(ctx, "md:fill:"+provider+":recent", -1, -1).Result()
			if err != nil || len(items) != 1 {
				http.Error(w, "no recent notice", 500)
				return
			}
			for range 2 {
				if err := bus.rdb.Publish(ctx, "md:fill:"+provider, items[0]).Err(); err != nil {
					http.Error(w, err.Error(), 500)
					return
				}
			}
			w.WriteHeader(http.StatusNoContent)
		case "/emit":
			var index int
			if _, err := fmt.Sscanf(r.URL.Query().Get("index"), "%d", &index); err != nil || index < 1 || index > 3 {
				http.Error(w, "index 1..3", 400)
				return
			}
			mu.Lock()
			socket := sockets[provider]
			mu.Unlock()
			if socket == nil {
				http.Error(w, "no socket", 500)
				return
			}
			var frame string
			if provider == providerLS {
				if index == 2 {
					frame = fmt.Sprintf(`{"header":{"tr_cd":"AS1"},"body":{"sOrdxctPtnCode":"11","sOrdAcntNo":"SYNTHETIC_ACCOUNT_SENTINEL","sOrdNo":"1001","sExecNO":"E%03d","sAbrdExecId":"ABRD-%d","sShtnIsuNo":"AAPL","sBnsTp":"1","sExecQty":"2","sExecPrc":"211.25","sExecTime":"10153%d000"}}`, index, index, index)
				} else {
					frame = fmt.Sprintf(`{"header":{"tr_cd":"SC1"},"body":{"ordxctptncode":"11","ordacntno":"SYNTHETIC_ACCOUNT_SENTINEL","ordno":"1001","execno":"F%03d","shtnIsuno":"A005930","bnstp":"2","execqty":"1","execprc":"71000","exectime":"10153%d000"}}`, index, index)
				}
			} else if provider == providerKIS {
				plain := fmt.Sprintf("cust1^SYNTHETIC_ACCOUNT_SENTINEL^1001^0999^02^00^00^00^005930^1^71000^09301%d^N^2^Y^001^3", index)
				frame = "1|H0STCNI0|001|" + encryptKISNoticeFixture(t, material, plain)
			} else {
				http.Error(w, "bad provider", 400)
				return
			}
			socket.mu.Lock()
			err := socket.conn.WriteMessage(websocket.TextMessage, []byte(frame))
			socket.mu.Unlock()
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer control.Close()
	if err := os.WriteFile(ready, []byte(control.URL), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stop:
	case <-time.After(2 * time.Minute):
		t.Fatal("F2 E2E feed helper timed out")
	}
	mu.Lock()
	for _, g := range generations {
		g.cancel()
	}
	mu.Unlock()
	t.Log("feed helper completed")
}
