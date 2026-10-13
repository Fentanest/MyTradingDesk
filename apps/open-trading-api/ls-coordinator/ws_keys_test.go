package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestWTSUsesOnlyProdKeyForRESTAndWS(t *testing.T) {
	for n := 1; n <= 3; n++ {
		for _, field := range []string{"APP", "SEC", "NAME"} {
			t.Setenv(fmt.Sprintf("LS_WS_%s_%d", field, n), "obsolete-fixture")
		}
	}
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("appkey") != "test-app" {
			t.Fatal("non-PROD OAuth credential")
		}
		_, _ = w.Write([]byte(`{"access_token":"fixture-token","expires_in":3600}`))
	})
	if e.pool.key == nil || !e.pool.key.Prod || e.pool.key.App != "test-app" {
		t.Fatal("WTS REST pool must have one PROD member")
	}
	if len(e.wsKeyInventory()) != 0 {
		t.Fatal("additional WS inventory must be empty")
	}
	response, err := e.WSToken(context.Background(), "ls-market-feed", "prod", "127.0.0.1:1")
	if err != nil || response["key"] != 0 || response["shared_with_order"] != true {
		t.Fatalf("PROD WS response=%v err=%v", response, err)
	}
	for key := 1; key <= 3; key++ {
		if _, err := e.WSTokenForKey(context.Background(), "ls-market-feed", "prod", "127.0.0.1:1", key); err == nil || !strings.Contains(err.Error(), "not configured") {
			t.Fatalf("additional key %d accepted: %v", key, err)
		}
	}
}
