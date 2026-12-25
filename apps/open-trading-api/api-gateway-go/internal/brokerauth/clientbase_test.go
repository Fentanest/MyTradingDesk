package brokerauth

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClientBaseObserveCredentialForProfile(t *testing.T) {
	base := NewClientBase("kiwoom", "", "")
	var got string
	base.SetCredentialObserver(func(label, op, result string) { got = label + "|" + op + "|" + result })
	base.ObserveCredentialForProfile(" PROD ", "token", "success")
	if got != "kiwoom:prod|token|success" {
		t.Fatalf("observer got %q", got)
	}
	base.ObserveCredentialForProfile("paper", "token", "failure")
	if got != "kiwoom:|token|failure" {
		t.Fatalf("disabled profile label got %q", got)
	}
}

func TestClientBaseTokenForAndReconnect(t *testing.T) {
	base := NewClientBase("toss", "", "")
	issue := func(_ context.Context, profile string) (string, error) {
		if profile != "prod" {
			t.Fatalf("issue profile = %q", profile)
		}
		return "token-" + profile, nil
	}
	tok, err := base.TokenFor(context.Background(), " prod ", "toss", true, issue)
	if err != nil || tok != "token-prod" {
		t.Fatalf("TokenFor = %q, %v", tok, err)
	}
	if _, err := base.TokenFor(context.Background(), "paper", "toss", true, issue); err == nil || !strings.Contains(err.Error(), "toss paper profile") {
		t.Fatalf("TokenFor disabled err = %v", err)
	}
	if _, err := base.TokenFor(context.Background(), "prod", "toss", false, issue); err == nil || err.Error() != "config not loaded" {
		t.Fatalf("TokenFor not ready err = %v", err)
	}
	if err := base.Reconnect(context.Background(), "prod", "toss", true, issue); err != nil {
		t.Fatalf("Reconnect = %v", err)
	}
	if err := base.Reconnect(context.Background(), "paper", "toss", true, issue); err == nil || !strings.Contains(err.Error(), "toss profile") {
		t.Fatalf("Reconnect disabled err = %v", err)
	}
	if err := base.Reconnect(context.Background(), "prod", "toss", false, issue); err == nil || err.Error() != "config not loaded" {
		t.Fatalf("Reconnect not ready err = %v", err)
	}
}

func TestClientBaseInvalidateTokenIfAndLocking(t *testing.T) {
	base := NewClientBase("kiwoom", "", "")
	expires := time.Now().Add(time.Hour)
	if err := base.Cache.Store("k", "s", "tok", expires); err != nil {
		t.Fatal(err)
	}
	if err := base.InvalidateTokenIf("paper", "tok"); err != nil {
		t.Fatal(err)
	}
	if tok, err := base.Cache.Load("k", "s"); err != nil || tok != "tok" {
		t.Fatalf("disabled profile must not invalidate: %q %v", tok, err)
	}
	if err := base.InvalidateTokenIf("prod", "other"); err != nil {
		t.Fatal(err)
	}
	if err := base.InvalidateTokenIf("prod", "tok"); err != nil {
		t.Fatal(err)
	}
	if tok, err := base.Cache.Load("k", "s"); err != nil || tok != "" {
		t.Fatalf("prod must invalidate: %q %v", tok, err)
	}

	// TokenFor must hold TokenMu while issuing so concurrent cold-cache callers
	// do not issue in parallel.
	var mu sync.Mutex
	active := 0
	maxActive := 0
	issueBlocking := func(_ context.Context, _ string) (string, error) {
		mu.Lock()
		active++
		if active > maxActive {
			maxActive = active
		}
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		return "tok2", nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := base.TokenFor(context.Background(), "prod", "kiwoom", true, issueBlocking); err != nil {
				t.Errorf("TokenFor: %v", err)
			}
		}()
	}
	wg.Wait()
	if maxActive != 1 {
		t.Fatalf("concurrent issue maxActive = %d, want 1", maxActive)
	}
}
