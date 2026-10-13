package kis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

const mk4KR = "/uapi/domestic-stock/v1/quotations/inquire-daily-itemchartprice"
const historyIndex = "/uapi/domestic-stock/v1/quotations/inquire-daily-indexchartprice"

func TestMK4PhysicalCredentialsExactTuplesAndOneAttempt(t *testing.T) {
	t.Setenv("KIS_COLLECTION_RPS", "20")
	var mu sync.Mutex
	var keys []string
	tokens := map[string]int{}
	reply := `{"rt_cd":"0"}`
	redirect := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/oauth2/tokenP" {
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b["appsecret"] != "sec-"+b["appkey"] {
				t.Error("token credential mismatch")
			}
			tokens[b["appkey"]]++
			fmt.Fprintf(w, `{"access_token":%q,"access_token_token_expired":%q}`, "token-"+b["appkey"], time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		key := r.Header.Get("appkey")
		if r.Header.Get("appsecret") != "sec-"+key || r.Header.Get("authorization") != "Bearer token-"+key {
			t.Error("business header/token mismatch")
		}
		keys = append(keys, key)
		if redirect {
			w.Header().Set("Location", "/redirect-must-not-send")
			w.WriteHeader(307)
			return
		}
		_, _ = w.Write([]byte(reply))
	}))
	defer server.Close()
	cfg := &config.Config{MyApp: "prod", MySec: "sec-prod", ProdUrl: server.URL}
	client := NewClient(auth.NewManager(cfg))
	call := func(origin, path, tr string, q map[string]string, headers map[string]string, hook func() error) error {
		_, _, err := client.CallWithHeadersLimitBeforeSend(auth.WithKISOrigin(context.Background(), origin), "default", "prod", "GET", path, tr, q, nil, headers, 4, hook)
		return err
	}
	kr := map[string]string{"FID_PERIOD_DIV_CODE": "D"}
	indexDaily := map[string]string{"FID_PERIOD_DIV_CODE": "D"}
	if err := call("history_cache", mk4KR, "FHKST03010100", kr, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := call("history_cache", historyIndex, "FHKUP03500100", indexDaily, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || keys[0] != "prod" || keys[1] != "prod" {
		t.Fatalf("selected keys=%v", keys)
	}
	for _, tc := range []struct{ origin, path, tr string }{
		{"manual", mk4KR, "FHKST03010100"},
		{"execution", historyIndex, "FHKUP03500100"},
		{"portfolio_read", "/uapi/domestic-stock/v1/trading/inquire-balance", "TTTC8434R"},
	} {
		if err := call(tc.origin, tc.path, tc.tr, kr, nil, nil); err != nil {
			t.Fatal(err)
		}
		if keys[len(keys)-1] != "prod" {
			t.Fatalf("outside tuple used pool: %+v", tc)
		}
	}
	reply = `{"rt_cd":"0"}`
	redirect = true
	before := len(keys)
	if err := call("history_cache", historyIndex, "FHKUP03500100", indexDaily, nil, nil); err == nil {
		t.Fatal("redirect accepted")
	}
	if len(keys) != before+1 {
		t.Fatal("redirect caused extra physical send")
	}
	redirect = false
	before = len(keys)
	for _, q := range []map[string]string{{"FID_PERIOD_DIV_CODE": "3"}, {"FID_PERIOD_DIV_CODE": ""}, {"FID_PERIOD_DIV_CODE": "1m"}} {
		if err := call("history_cache", historyIndex, "FHKUP03500100", q, nil, nil); err == nil {
			t.Fatal("index unsupported period accepted")
		}
	}
	if err := call("history_cache", mk4KR, "FHKUP03500100", kr, nil, nil); err == nil {
		t.Fatal("cross tuple accepted")
	}
	if err := call("history_cache", mk4KR, "FHKST03010100", kr, map[string]string{"AppKey": "extra"}, nil); err == nil {
		t.Fatal("credential override accepted")
	}
	closed := errors.New("window closed")
	if err := call("history_cache", mk4KR, "FHKST03010100", kr, nil, func() error { return closed }); !errors.Is(err, closed) {
		t.Fatal("window hook lost")
	}
	if len(keys) != before {
		t.Fatal("rejected request physically sent")
	}
	for _, code := range []string{"EGW00201", "EGW00123"} {
		reply = `{"rt_cd":"1","msg_cd":"` + code + `"}`
		before := len(keys)
		if err := call("history_cache", mk4KR, "FHKST03010100", kr, nil, nil); err == nil {
			t.Fatal("provider failure accepted")
		}
		if len(keys) != before+1 {
			t.Fatal("hidden retry/failover")
		}
	}
	if tokens["prod"] != 1 || tokens["extra"] != 0 {
		t.Fatalf("tokenP counts=%v", tokens)
	}
}

func TestMK4ProdShareAcrossTRsAndDelayedTokenWindow(t *testing.T) {
	t.Setenv("KIS_COLLECTION_RPS", "10")
	t.Setenv("KIS_PROD_COLLECTION_PERCENT", "50")
	var mu sync.Mutex
	var sends []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"t","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		mu.Lock()
		sends = append(sends, time.Now())
		mu.Unlock()
		_, _ = w.Write([]byte(`{"rt_cd":"0"}`))
	}))
	defer server.Close()
	// Duplicate app aliases cannot create an additional budget.
	c := NewClient(auth.NewManager(&config.Config{MyApp: "prod", MySec: "sec", ProdUrl: server.URL}))
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path, tr, q := mk4KR, "FHKST03010100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}
			if i%2 == 1 {
				path, tr, q = historyIndex, "FHKUP03500100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}
			}
			if _, _, err := c.CallWithHeaders(auth.WithKISOrigin(context.Background(), "history_cache"), "", "prod", "GET", path, tr, q, nil, nil); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if len(sends) != 3 || c.historyBudget.owner != c.auth {
		t.Fatal("duplicate budget/physical count")
	}
	for i := 1; i < len(sends); i++ {
		if sends[i].Sub(sends[i-1]) < 195*time.Millisecond {
			t.Fatalf("PROD share exceeded: %v", sends)
		}
	}
	// The window can expire while waiting for the shared TR budget.
	end := time.Now().Add(30 * time.Millisecond)
	_, _, err := c.CallWithHeadersLimitBeforeSend(auth.WithKISOrigin(context.Background(), "history_cache"), "", "prod", "GET", mk4KR, "FHKST03010100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}, nil, nil, 1, func() error {
		if time.Now().After(end) {
			return errors.New("window closed")
		}
		return nil
	})
	if err == nil || len(sends) != 3 {
		t.Fatal("window was checked before budget wait")
	}
	ctx, cancel := context.WithCancel(auth.WithKISOrigin(context.Background(), "history_cache"))
	cancel()
	if _, _, err := c.CallWithHeaders(ctx, "", "prod", "GET", mk4KR, "FHKST03010100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}, nil, nil); err == nil || len(sends) != 3 {
		t.Fatal("cancel sent")
	}
}

func TestMK4BudgetConfiguration(t *testing.T) {
	for _, invalid := range []string{"0", "-1", "NaN", "Inf", "101", "1e-300"} {
		t.Setenv("KIS_PROD_COLLECTION_PERCENT", invalid)
		p := newHistoryBudget(auth.NewManager(&config.Config{}))
		if p.err == nil {
			t.Fatalf("invalid share %s accepted", invalid)
		}
	}
	t.Setenv("KIS_PROD_COLLECTION_PERCENT", "25")
	t.Setenv("KIS_COLLECTION_RPS", "10")
	p := newHistoryBudget(auth.NewManager(&config.Config{MyApp: "prod", MySec: "sec"}))
	if p.err != nil || p.interval != 400*time.Millisecond {
		t.Fatal("budget not key-wide/configured")
	}
}

func TestWTSCollectionPoolHasOneProdMember(t *testing.T) {
	owner := auth.NewManager(&config.Config{MyApp: "prod", MySec: "fixture"})
	pool := newHistoryBudget(owner)
	if pool.err != nil || pool.owner != owner {
		t.Fatal("single-key WTS configuration must retain one PROD REST member")
	}
}
