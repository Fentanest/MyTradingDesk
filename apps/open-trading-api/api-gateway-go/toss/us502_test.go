package toss

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUS502TossColdTokenSerialized(t *testing.T) {
	var issues atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issues.Add(1)
		time.Sleep(30 * time.Millisecond)
		fmt.Fprint(w, `{"access_token":"fixture-only","expires_in":3600}`)
	}))
	defer server.Close()
	client := testClient(server.URL)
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

func TestUS502TossRevokedReadRecoveryIsBounded(t *testing.T) {
	for _, tc := range []struct {
		name, method, code    string
		permanent             bool
		wantCalls, wantIssues int
		wantOK                bool
	}{
		{"revoked-read", "GET", "token-revoked", false, 2, 2, true},
		{"permanent-revocation", "GET", "token-revoked", true, 2, 2, false},
		{"other-auth-error", "GET", "invalid-client", true, 1, 1, false},
		{"mutation-not-replayed", "POST", "token-revoked", true, 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var issues, calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/oauth2/token" {
					fmt.Fprintf(w, `{"access_token":"fixture-%d","expires_in":3600}`, issues.Add(1))
					return
				}
				n := calls.Add(1)
				if tc.permanent || n == 1 {
					w.WriteHeader(401)
					fmt.Fprintf(w, `{"error":{"code":%q,"message":"fixture-only"}}`, tc.code)
					return
				}
				if r.Header.Get("Authorization") != "Bearer fixture-2" {
					t.Error("replacement token not used")
				}
				fmt.Fprint(w, `{"result":[]}`)
			}))
			defer server.Close()
			client := testClient(server.URL)
			path := "/api/v1/holdings"
			if tc.method == "POST" {
				path = "/api/v1/orders/fixture/cancel"
			}
			var body map[string]any
			if tc.method == "POST" {
				body = map[string]any{}
			}
			_, _, err := client.Call(context.Background(), "prod", tc.method, path, body, false)
			if (err == nil) != tc.wantOK || int(calls.Load()) != tc.wantCalls || int(issues.Load()) != tc.wantIssues {
				t.Fatalf("err=%v calls=%d issues=%d", err, calls.Load(), issues.Load())
			}
		})
	}
}
