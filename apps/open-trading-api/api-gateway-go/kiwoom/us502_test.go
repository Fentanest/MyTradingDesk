package kiwoom

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func TestUS502KiwoomColdTokenSerialized(t *testing.T) {
	var issues atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issues.Add(1)
		time.Sleep(30 * time.Millisecond) // Keep the cold-cache window open for both readers.
		fmt.Fprint(w, `{"token":"fixture-only","expires_in":3600,"return_code":0}`)
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := client.token(context.Background(), "prod"); err != nil {
				t.Error(err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if n := issues.Load(); n != 1 {
		t.Fatalf("concurrent cold token issues=%d want 1", n)
	}
}

func TestKiwoomColdTokenTransportRecoverySharedByMarkets(t *testing.T) {
	var issues, reads atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			if issues.Add(1) == 1 {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				conn.Close() // Match the observed token transport_failure before any TR.
				return
			}
			fmt.Fprint(w, `{"token":"fixture-only","expires_in":3600,"return_code":0}`)
			return
		}
		reads.Add(1)
		fmt.Fprint(w, `{"return_code":0}`)
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, tuple := range [][2]string{{"/api/dostk/acnt", "kt00018"}, {"/api/us/acnt", "ust21070"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, _, err := client.Call(context.Background(), "prod", tuple[0], tuple[1], map[string]any{}); err != nil {
				t.Error(err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if issues.Load() != 2 || reads.Load() != 2 {
		t.Fatalf("token attempts=%d business reads=%d, want 2 each", issues.Load(), reads.Load())
	}
}

func TestKiwoomTokenRecoveryIsBounded(t *testing.T) {
	for _, rejected := range []bool{false, true} {
		t.Run(fmt.Sprint(rejected), func(t *testing.T) {
			var issues atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				issues.Add(1)
				if rejected {
					fmt.Fprint(w, `{"return_code":1}`)
					return
				}
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				conn.Close()
			}))
			defer server.Close()
			client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
			if _, err := client.token(context.Background(), "prod"); err == nil {
				t.Fatal("failed token issue became success")
			}
			want := int64(2)
			if rejected {
				want = 1
			}
			if issues.Load() != want {
				t.Fatalf("token attempts=%d want %d", issues.Load(), want)
			}
		})
	}
}

func TestUS502KiwoomBuyingPowerReadExactTuple(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			fmt.Fprint(w, `{"token":"fixture-only","expires_in":3600,"return_code":0}`)
			return
		}
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/api/us/ordr" || r.Header.Get("api-id") != "ust31490" {
			t.Error("unexpected broker tuple")
		}
		fmt.Fprint(w, `{"return_code":0,"min_ord_alowa":"10","min_ord_alowq":"1"}`)
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	if _, _, err := client.Call(context.Background(), "prod", "/api/us/ordr", "ust31490", map[string]any{"stex_tp": "1", "stk_cd": "AAPL", "uv": "10"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Call(context.Background(), "prod", "/api/us/ordr", "ust31491", map[string]any{}); err == nil {
		t.Fatal("unknown order TR bypassed guard")
	}
	if calls.Load() != 1 {
		t.Fatalf("physical reads=%d want 1", calls.Load())
	}
}
