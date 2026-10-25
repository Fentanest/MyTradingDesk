package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// integ-5 composition (F2-18 × N13-R6): with FEED_AUCTION_INDICATION on, the
// reader-exit path joins the writer (joinAuctionWriter) before serveConn's
// deferred futures breaker runs. The breaker must still see the O01 send that
// LS answered by closing the socket, whether the writer is held after the
// write (completed marker) or before it (in-flight marker). Off keeps the
// F2-18 barrier tests in fill_notice_test.go.
func TestInteg5AuctionOnWriterJoinKeepsFuturesBreaker(t *testing.T) {
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL unset")
	}
	for _, stage := range []string{"after_write", "before_write"} {
		t.Run(stage, func(t *testing.T) {
			resetLSAccountBreakerForTest(t)
			bus, err := NewRedisBus(url)
			if err != nil {
				t.Fatal(err)
			}
			defer bus.rdb.Close()
			defer bus.rdb.Del(context.Background(), "md:fill:status:ls", "md:fill:ls:recent")
			reached := make(chan struct{})
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				for {
					_, raw, err := conn.ReadMessage()
					if err != nil {
						return
					}
					var msg struct {
						Body map[string]string `json:"body"`
					}
					if json.Unmarshal(raw, &msg) != nil {
						continue
					}
					if stage == "after_write" && msg.Body["tr_cd"] == "O01" {
						return // LS drops the socket on receiving O01
					}
					if err := conn.WriteJSON(productionAccountACK(registerOK, "정상처리되었습니다")); err != nil {
						return
					}
					if stage == "before_write" && msg.Body["tr_cd"] == "AS4" {
						// The writer claims O01 next; drop the socket while it is
						// held before the O01 write (in-flight marker).
						<-reached
						return
					}
				}
			}))
			defer server.Close()
			shard := NewShard(0, Config{WSURL: "ws" + strings.TrimPrefix(server.URL, "http"), AuctionIndication: true}, "fixture-token", nil, bus, nil, true)
			if !shard.auction.enabled {
				t.Fatal("switch on expected")
			}
			shard.regInterval = time.Millisecond
			hold := func(sub Sub) {
				if sub.TrCd == "O01" {
					close(reached)
					<-release
				}
			}
			if stage == "after_write" {
				shard.afterRegistrationWrite = hold
			} else {
				shard.beforeRegistrationWrite = hold
			}
			conn, _, err := websocket.DefaultDialer.Dial(shard.wsURL, nil)
			if err != nil {
				t.Fatal(err)
			}
			served := make(chan error, 1)
			go func() { served <- shard.serveConn(context.Background(), conn) }()
			select {
			case <-reached:
			case <-time.After(testWaitLimit(t)):
				t.Fatal("writer never reached O01")
			}
			// On mode: serveConn waits for the held writer (joinAuctionWriter).
			select {
			case <-served:
				t.Fatal("switch on returned before joining the writer")
			case <-time.After(200 * time.Millisecond):
			}
			close(release)
			select {
			case <-served:
			case <-time.After(testWaitLimit(t)):
				t.Fatal("serveConn did not return after the writer finished")
			}
			if !lsAccountBreaker.isExcluded("O01") {
				t.Fatalf("%s: breaker missed O01 with the auction writer join", stage)
			}
			for _, sub := range shard.registrations() {
				if sub.TrCd == "O01" {
					t.Fatal("O01 registered again")
				}
			}
			if got := bus.rdb.HGet(context.Background(), "md:fill:status:ls", "breaker_excluded").Val(); got != `["O01"]` {
				t.Fatalf("breaker_excluded=%q", got)
			}
		})
	}
}

// INTEG5-R1: with the switch on, the futures breaker must judge the close at
// the instant the socket ended, not after the auction writer join and
// endAuctions. The O01 write completes, LS closes the socket right after,
// and the auction cleanup "takes" 15 s on the injected clock (hook, no real
// sleep). O01 must still be excluded. Fails on cf97152f.
func TestInteg5BreakerUsesCloseInstantNotAuctionCleanupTime(t *testing.T) {
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL unset")
	}
	resetLSAccountBreakerForTest(t)
	bus, err := NewRedisBus(url)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.rdb.Close()
	defer bus.rdb.Del(context.Background(), "md:fill:status:ls", "md:fill:ls:recent")
	start := time.Unix(1_700_000_000, 0)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	var shardRef atomic.Pointer[Shard]
	var sentObserved atomic.Bool
	want := strconv.FormatInt(start.UnixMilli(), 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg struct {
				Body map[string]string `json:"body"`
			}
			if json.Unmarshal(raw, &msg) != nil {
				continue
			}
			if msg.Body["tr_cd"] == "O01" {
				// Close only after the feed recorded the completed O01 write.
				for deadline := time.Now().Add(testWaitLimit(t)); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
					if shardRef.Load().noticeStatus()["o01_sent_at"] == want {
						sentObserved.Store(true)
						break
					}
				}
				return
			}
			if err := conn.WriteJSON(productionAccountACK(registerOK, "정상처리되었습니다")); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	shard := NewShard(0, Config{WSURL: "ws" + strings.TrimPrefix(server.URL, "http"), AuctionIndication: true}, "fixture-token", nil, bus, nil, true)
	shard.regInterval = time.Millisecond
	shard.noticeClock = func() time.Time { return time.Unix(0, clock.Load()) }
	cleanupRan := make(chan struct{})
	shard.afterAuctionCleanup = func() {
		// The auction cleanup took 15 s (> the 10 s breaker window).
		clock.Add(int64(futuresBreakerWindow + 5*time.Second))
		close(cleanupRan)
	}
	shardRef.Store(shard)
	conn, _, err := websocket.DefaultDialer.Dial(shard.wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- shard.serveConn(context.Background(), conn) }()
	select {
	case <-served:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("serveConn did not return on the LS close")
	}
	select {
	case <-cleanupRan:
	default:
		t.Fatal("auction cleanup hook did not run on the exit path")
	}
	if !sentObserved.Load() {
		t.Fatal("the fake LS closed before the completed O01 write was recorded")
	}
	if !lsAccountBreaker.isExcluded("O01") {
		t.Fatal("breaker judged the close after the auction cleanup and missed O01")
	}
	for _, sub := range shard.registrations() {
		if sub.TrCd == "O01" {
			t.Fatal("O01 registered again")
		}
	}
}
