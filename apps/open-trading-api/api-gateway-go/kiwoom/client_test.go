package kiwoom

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func TestCallWithContinuationForwardsOfficialHeaders(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			_, _ = w.Write([]byte(`{"token":"fixture-token","expires_in":3600,"return_code":0}`))
		case "/api/dostk/acnt":
			calls++
			if calls == 1 {
				if r.Header.Get("cont-yn") != "N" || r.Header.Get("next-key") != "" {
					t.Errorf("first headers=%v", r.Header)
				}
				w.Header().Set("cont-yn", "Y")
				w.Header().Set("next-key", "page-2")
			} else {
				if r.Header.Get("cont-yn") != "Y" || r.Header.Get("next-key") != "page-2" {
					t.Errorf("next headers=%v", r.Header)
				}
				w.Header().Set("cont-yn", "N")
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["strt_dt"] != "20260901" {
				t.Errorf("body=%#v", body)
			}
			_, _ = w.Write([]byte(`{"return_code":0,"trst_ovrl_trde_prps_array":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "key", KiwoomProdSec: "secret", KiwoomProdURL: server.URL})
	body := map[string]any{"strt_dt": "20260901"}
	_, _, continuation, err := client.CallWithContinuation(fixtureOrderContext(), "prod", "/api/dostk/acnt", "kt00015", body, "")
	if err != nil || !continuation.More || continuation.NextKey != "page-2" {
		t.Fatalf("first continuation=%#v err=%v", continuation, err)
	}
	_, _, continuation, err = client.CallWithContinuation(fixtureOrderContext(), "prod", "/api/dostk/acnt", "kt00015", body, continuation.NextKey)
	if err != nil || continuation.More {
		t.Fatalf("second continuation=%#v err=%v", continuation, err)
	}
}

func TestKiwoomReadRateErrorsRetryWithCooldown(t *testing.T) {
	var mu sync.Mutex
	starts := []time.Time{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			_, _ = w.Write([]byte(`{"token":"fixture-token","expires_in":3600,"return_code":0}`))
		case "/api/dostk/acnt":
			mu.Lock()
			starts = append(starts, time.Now())
			call := len(starts)
			mu.Unlock()
			if call == 1 {
				_, _ = w.Write([]byte(`{"return_code":1700,"return_msg":"1700 유량 초과"}`))
			} else {
				_, _ = w.Write([]byte(`{"return_code":0}`))
			}
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "key", KiwoomProdSec: "secret", KiwoomProdURL: server.URL})
	if _, _, err := client.Call(fixtureOrderContext(), "prod", "/api/dostk/acnt", "kt00018", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(starts) != 2 || starts[1].Sub(starts[0]) < 200*time.Millisecond {
		t.Fatalf("rate retry starts=%v", starts)
	}
}

func TestKiwoomPortfolioFastBalanceRetryAllowlistHasFourExactTRs(t *testing.T) {
	want := [][2]string{
		{"/api/dostk/acnt", "kt00018"},
		{"/api/dostk/acnt", "kt00001"},
		{"/api/us/acnt", "ust21070"},
		{"/api/us/acnt", "ust21160"},
	}
	for _, tuple := range want {
		if !kiwoomReadRetryAllowed(tuple[0], tuple[1]) {
			t.Fatalf("portfolio read retry tuple denied: %#v", tuple)
		}
	}
	for _, tuple := range [][2]string{
		{"/api/dostk/acnt", "kt00002"},
		{"/api/dostk/ordr", "kt10000"},
		{"/api/us/acnt", "ust21050"},
	} {
		if kiwoomReadRetryAllowed(tuple[0], tuple[1]) {
			t.Fatalf("unapproved retry tuple accepted: %#v", tuple)
		}
	}
}

func TestKiwoomGroupRateErrorIsTerminalForMutationAndBlocksSibling(t *testing.T) {
	starts := []time.Time{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			_, _ = w.Write([]byte(`{"token":"fixture-token","expires_in":3600,"return_code":0}`))
		case "/api/dostk/ordr":
			starts = append(starts, time.Now())
			if len(starts) == 1 {
				_, _ = w.Write([]byte(`{"return_code":1702,"return_msg":"1702 그룹 한도"}`))
			} else {
				_, _ = w.Write([]byte(`{"return_code":0,"ord_no":"0000017"}`))
			}
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "key", KiwoomProdSec: "secret", KiwoomProdURL: server.URL})
	client.OrderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: &n18Clock{wall: time.Date(2026, 9, 14, 5, 0, 0, 0, time.UTC)}}
	if _, _, err := client.Call(fixtureOrderContext(), "prod", "/api/dostk/ordr", "kt10000", map[string]any{}); err == nil {
		t.Fatal("mutation rate error must remain terminal")
	}
	if len(starts) != 1 {
		t.Fatalf("mutation retried %d times", len(starts))
	}
	if _, _, err := client.Call(fixtureOrderContext(), "prod", "/api/dostk/ordr", "kt10001", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 2 || starts[1].Sub(starts[0]) < 200*time.Millisecond {
		t.Fatalf("group cooldown starts=%v", starts)
	}
}

func TestKiwoomGlobalRateErrorBlocksDifferentResourceGroup(t *testing.T) {
	starts := []time.Time{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			_, _ = w.Write([]byte(`{"token":"fixture-token","expires_in":3600,"return_code":0}`))
		case "/api/dostk/ordr":
			starts = append(starts, time.Now())
			_, _ = w.Write([]byte(`{"return_code":1701,"return_msg":"1701 전체 한도"}`))
		case "/api/us/acnt":
			starts = append(starts, time.Now())
			_, _ = w.Write([]byte(`{"return_code":0}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "key", KiwoomProdSec: "secret", KiwoomProdURL: server.URL})
	client.OrderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: &n18Clock{wall: time.Date(2026, 9, 14, 5, 0, 0, 0, time.UTC)}}
	if _, _, err := client.Call(fixtureOrderContext(), "prod", "/api/dostk/ordr", "kt10000", map[string]any{}); err == nil {
		t.Fatal("mutation global rate error must remain terminal")
	}
	if _, _, err := client.Call(fixtureOrderContext(), "prod", "/api/us/acnt", "ust21070", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 2 || starts[1].Sub(starts[0]) < 200*time.Millisecond {
		t.Fatalf("global cooldown starts=%v", starts)
	}
}

func TestKiwoomReturnCodeIsMandatoryAndTyped(t *testing.T) {
	for name, parsed := range map[string]map[string]any{
		"missing": {},
		"null":    {"return_code": nil},
		"boolean": {"return_code": true},
		"decimal": {"return_code": 0.5},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseKiwoomReturnCode(parsed); err == nil {
				t.Fatalf("provider code unexpectedly accepted: %#v", parsed)
			}
		})
	}
	for _, value := range []any{float64(0), 0, "0"} {
		if code, err := parseKiwoomReturnCode(map[string]any{"return_code": value}); err != nil || code != 0 {
			t.Fatalf("valid provider code %#v rejected: code=%d err=%v", value, code, err)
		}
	}
}

// No SetAccountInterval: this pins the production one-request-per-second default.
func TestKiwoomDefaultNotice68IntervalAndReset(t *testing.T) {
	var mu sync.Mutex
	arrivals := []time.Time{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"token":"fixture","expires_in":3600,"return_code":0}`))
			return
		}
		mu.Lock()
		arrivals = append(arrivals, time.Now())
		mu.Unlock()
		_, _ = w.Write([]byte(`{"return_code":0}`))
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	for i := 0; i < 2; i++ {
		if _, _, err := client.Call(fixtureOrderContext(), "prod", "/api/dostk/acnt", "kt00001", nil); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	got := append([]time.Time(nil), arrivals...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("domestic account requests=%d, want 2", len(got))
	}
	if gap := got[1].Sub(got[0]); gap < 950*time.Millisecond {
		t.Fatalf("default notice-68 spacing=%s, want at least 950ms", gap)
	}
	// Zero and negative overrides must fall back to the same 1s default.
	client.SetAccountInterval(0)
	if applied := client.accountInterval(); applied != time.Second {
		t.Fatalf("zero override interval=%s, want 1s default", applied)
	}
	client.SetAccountInterval(-time.Second)
	if applied := client.accountInterval(); applied != time.Second {
		t.Fatalf("negative override interval=%s, want 1s default", applied)
	}
}

func TestDomesticAccountGroupOneRequestPerSecond(t *testing.T) {
	var mu sync.Mutex
	starts := []time.Time{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"token":"fixture","expires_in":3600,"return_code":0}`))
			return
		}
		mu.Lock()
		starts = append(starts, time.Now())
		mu.Unlock()
		_, _ = w.Write([]byte(`{"return_code":0}`))
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	if _, _, err := client.Call(fixtureOrderContext(), "prod", "/api/dostk/acnt", "kt00001", nil); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 2)
	go func() {
		_, _, _, err := client.CallWithContinuation(fixtureOrderContext(), "prod", "/api/dostk/acnt", "kt00018", nil, "page-2")
		errs <- err
	}()
	go func() {
		_, _, err := client.Call(fixtureOrderContext(), "prod", "/api/dostk/acnt", "kt50032", nil)
		errs <- err
	}()
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	// A quote immediately following the limited group must retain its old policy.
	if _, _, err := client.Call(fixtureOrderContext(), "prod", "/api/dostk/stkinfo", "ka10001", nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(starts) != 4 {
		t.Fatalf("requests=%d", len(starts))
	}
	for i := 1; i < 3; i++ {
		gap := starts[i].Sub(starts[i-1])
		t.Logf("account interval %d: %s", i, gap)
		if gap < time.Second {
			t.Fatalf("account interval=%s", gap)
		}
	}
	if gap := starts[3].Sub(starts[2]); gap >= time.Second {
		t.Fatalf("quote inherited account delay: %s", gap)
	}
}
