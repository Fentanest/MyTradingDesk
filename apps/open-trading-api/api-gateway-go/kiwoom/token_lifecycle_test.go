package kiwoom

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func TestLateKiwoom8005CannotEvictReplacement(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	arrived := make(chan struct{})
	release := make(chan struct{})
	var tokens, oldRequests, newRequests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			fmt.Fprintf(w, `{"return_code":0,"token":"fixture-%d","expires_in":3600}`, tokens.Add(1))
			return
		}
		if r.Header.Get("Authorization") == "Bearer fixture-1" {
			if oldRequests.Add(1) == 1 {
				close(arrived)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			fmt.Fprint(w, `{"return_code":8005}`)
			return
		}
		newRequests.Add(1)
		fmt.Fprint(w, `{"return_code":0}`)
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	read := func() error {
		_, _, err := client.Call(ctx, "prod", "/api/us/acnt", "ust21070", nil)
		return err
	}
	late := make(chan error, 1)
	go func() { late <- read() }()
	select {
	case <-arrived:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err := read()
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-late; err != nil {
		t.Fatal(err)
	}
	if tokens.Load() != 2 || oldRequests.Load() != 2 || newRequests.Load() != 2 {
		t.Fatalf("late 8005 caused reissuance: tokens=%d, old=%d, new=%d", tokens.Load(), oldRequests.Load(), newRequests.Load())
	}
}

func TestKiwoomReconnectReplacesTokenAfterInFlightIssuance(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	arrived := make(chan struct{})
	release := make(chan struct{})
	var issues atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		generation := issues.Add(1)
		if generation == 1 {
			close(arrived)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		fmt.Fprintf(w, `{"return_code":0,"token":"fixture-%d","expires_in":3600}`, generation)
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	cold := make(chan error, 1)
	go func() {
		_, err := client.token(ctx, "prod")
		cold <- err
	}()
	select {
	case <-arrived:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	reconnect := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		reconnect <- client.Reconnect(ctx, "prod")
	}()
	<-started
	// Leave the first issuance in flight while Reconnect enters the token mutex.
	select {
	case err := <-reconnect:
		close(release)
		t.Fatalf("reconnect escaped the in-flight token lock: %v", err)
	case <-time.After(25 * time.Millisecond):
		close(release)
	}
	if err := <-cold; err != nil {
		t.Fatal(err)
	}
	if err := <-reconnect; err != nil {
		t.Fatal(err)
	}
	if token, err := client.token(ctx, "prod"); err != nil || token != "fixture-2" || issues.Load() != 2 {
		t.Fatalf("reconnect did not replace the token issued before it: issues=%d err=%v", issues.Load(), err)
	}
}
