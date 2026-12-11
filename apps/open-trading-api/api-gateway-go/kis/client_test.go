package kis

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func TestN14DKISFinalBoundaryRunsAfterTokenWait(t *testing.T) {
	var tokenRequests, businessRequests int
	expiresAt := time.Now().In(time.FixedZone("KST", 9*60*60)).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/tokenP":
			tokenRequests++
			_, _ = w.Write([]byte(`{"access_token":"TOK","access_token_token_expired":"` + expiresAt + `"}`))
		case "/uapi/overseas-price/v1/quotations/dailyprice":
			businessRequests++
			_, _ = w.Write([]byte(`{"rt_cd":"0","output2":[]}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL})
	client := NewClient(manager)
	want := errors.New("queued_outside_window")
	_, _, err := client.CallWithHeadersLimitBeforeSend(
		auth.WithKISOrigin(context.Background(), "manual"),
		"alice", "prod", http.MethodGet,
		"/uapi/overseas-price/v1/quotations/dailyprice", "HHDFS76240000",
		map[string]string{"EXCD": "NAS", "SYMB": "AAPL", "GUBN": "1", "BYMD": "20260903", "MODP": "1"},
		nil, nil, 1,
		func() error { return want },
	)
	if !errors.Is(err, want) {
		t.Fatalf("final boundary error=%v, want queued_outside_window", err)
	}
	if tokenRequests != 1 || businessRequests != 0 {
		t.Fatalf("token=%d business=%d, want token wait followed by zero business sends", tokenRequests, businessRequests)
	}
}

func TestCallWithHeadersRefreshesExpiredTokenAndRetriesOnce(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	tokenRequests := 0
	apiRequests := 0

	expiresAt := time.Now().In(time.FixedZone("KST", 9*60*60)).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		switch r.URL.Path {
		case "/oauth2/tokenP":
			tokenRequests++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"TOK-NEW","access_token_token_expired":"` + expiresAt + `"}`))
		case "/uapi/domestic-stock/v1/quotations/inquire-price":
			apiRequests++
			w.Header().Set("Content-Type", "application/json")
			switch got := r.Header.Get("authorization"); got {
			case "Bearer TOK-OLD":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"rt_cd":"1","msg_cd":"EGW00123","msg1":"기간이 만료된 token 입니다."}`))
			case "Bearer TOK-NEW":
				_, _ = w.Write([]byte(`{"rt_cd":"0","msg_cd":"MCA00000","msg1":"정상처리"}`))
			default:
				t.Fatalf("unexpected authorization header: %s", got)
			}
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	cfg := &config.Config{
		MyApp:   "prod-app",
		MySec:   "prod-sec",
		ProdUrl: server.URL,
	}
	// A token issued over a minute ago may be refreshed on EGW00123. A
	// just-issued token is covered separately by the MK-4 cooldown tests.
	dir := t.TempDir()
	cached, _ := json.Marshal(map[string]any{"version": 1, "app_key_fingerprint": fmt.Sprintf("%x", sha256.Sum256([]byte(cfg.MyApp))), "token": map[string]any{"access_token": "TOK-OLD", "access_token_token_expired": expiresAt}})
	if err := os.WriteFile(filepath.Join(dir, "api-gateway-prod.json"), cached, 0600); err != nil {
		t.Fatal(err)
	}
	manager := auth.NewManagerWithTokenCache(cfg, dir)
	client := NewClient(manager)

	raw, headers, err := client.CallWithHeaders(
		auth.WithKISOrigin(context.Background(), "manual"),
		"alice",
		"prod",
		http.MethodGet,
		"/uapi/domestic-stock/v1/quotations/inquire-price",
		"FHKST01010100",
		map[string]string{"FID_INPUT_ISCD": "005930"},
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("CallWithHeaders returned error: %v", err)
	}
	if string(raw) != `{"rt_cd":"0","msg_cd":"MCA00000","msg1":"정상처리"}` {
		t.Fatalf("unexpected response body: %s", string(raw))
	}
	if headers.Get("Content-Type") != "application/json" {
		t.Fatalf("unexpected headers: %#v", headers)
	}

	mu.Lock()
	defer mu.Unlock()
	if tokenRequests != 1 {
		t.Fatalf("expected 1 refresh token request, got %d", tokenRequests)
	}
	if apiRequests != 2 {
		t.Fatalf("expected 2 api requests, got %d", apiRequests)
	}
}

func TestCalendarAllowlistContainsOnlyTheTwoCanonicalGETTuples(t *testing.T) {
	t.Parallel()
	for _, fixture := range []struct {
		method, path, trID string
		allowed            bool
	}{
		{http.MethodGet, "/uapi/domestic-stock/v1/quotations/chk-holiday", "CTCA0903R", true},
		{http.MethodGet, "/uapi/overseas-price/v1/quotations/inquire-daily-chartprice", "FHKST03030100", true},
		{http.MethodPost, "/uapi/domestic-stock/v1/quotations/chk-holiday", "CTCA0903R", false},
		{http.MethodGet, "/uapi/domestic-stock/v1/quotations/chk-holiday", "FHKST03030100", false},
		{http.MethodGet, "/uapi/domestic-stock/v1/quotations/inquire-price", "FHKST01010100", false},
	} {
		if got := allowedCalendar(fixture.method, fixture.path, fixture.trID); got != fixture.allowed {
			t.Fatalf("allowedCalendar(%s,%s,%s)=%v want=%v", fixture.method, fixture.path, fixture.trID, got, fixture.allowed)
		}
	}
}

func TestPortfolioReadOriginCannotUseManualOrOrderTuple(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests++
	}))
	defer server.Close()
	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL})
	client := NewClient(manager)
	_, _, err := client.CallWithHeaders(
		auth.WithKISOrigin(context.Background(), "portfolio_read"),
		"portfolio-page", "prod", http.MethodPost,
		"/uapi/domestic-stock/v1/trading/order-cash", "TTTC0802U", nil, nil, nil,
	)
	if err == nil {
		t.Fatal("portfolio_read order tuple must fail closed")
	}
	if requests != 0 {
		t.Fatalf("rejected portfolio tuple reached network: %d", requests)
	}
}

func TestProductOriginAndExactBondTupleReachNetwork(t *testing.T) {
	t.Parallel()

	requests := 0
	expiresAt := time.Now().In(time.FixedZone("KST", 9*60*60)).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Path {
		case "/oauth2/tokenP":
			_, _ = w.Write([]byte(`{"access_token":"TOK","access_token_token_expired":"` + expiresAt + `"}`))
		case "/uapi/domestic-bond/v1/quotations/inquire-daily-itemchartprice":
			if got := r.Header.Get("tr_id"); got != "FHKBJ773701C0" {
				t.Fatalf("tr_id = %q", got)
			}
			_, _ = w.Write([]byte(`{"rt_cd":"0","output2":[]}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL})
	client := NewClient(manager)
	_, _, err := client.CallWithHeaders(
		auth.WithKISOrigin(context.Background(), "market_data"),
		"alice", "prod", http.MethodGet,
		"/uapi/domestic-bond/v1/quotations/inquire-daily-itemchartprice",
		"FHKBJ773701C0", nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("exact ingestion tuple: %v", err)
	}
	if requests != 2 {
		t.Fatalf("token+bond requests = %d, want 2", requests)
	}
}

func TestShouldRetryExpiredToken(t *testing.T) {
	t.Parallel()

	if !shouldRetryExpiredToken(1, []byte(`{"msg_cd":"EGW00123"}`)) {
		t.Fatal("expected EGW00123 to trigger retry")
	}
	if shouldRetryExpiredToken(4, []byte(`{"msg_cd":"EGW00123"}`)) {
		t.Fatal("did not expect retry after refresh budget is exhausted")
	}
	if shouldRetryExpiredToken(1, []byte(`{"msg_cd":"MCA00000"}`)) {
		t.Fatal("did not expect success msg_cd to trigger retry")
	}
}

func TestKISBusinessResponseRequiresProviderCodeAndJSONSchema(t *testing.T) {
	t.Parallel()
	for name, body := range map[string][]byte{
		"invalid json":  []byte(`not-json`),
		"array":         []byte(`[]`),
		"missing rt_cd": []byte(`{"output":{}}`),
		"wrong type":    []byte(`{"rt_cd":0}`),
		"broker error":  []byte(`{"rt_cd":"1","msg_cd":"E","msg1":"failed"}`),
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateKISBusinessResponse(body); err == nil {
				t.Fatalf("response unexpectedly accepted: %s", body)
			}
		})
	}
	if err := validateKISBusinessResponse([]byte(`{"rt_cd":"0","output":{}}`)); err != nil {
		t.Fatalf("valid response rejected: %v", err)
	}
}

// Orders stay protected: an order TR needs an explicit execution/manual origin
// whatever the HTTP method.
func TestOrderTRsStayProtectedWithoutExplicitOrigin(t *testing.T) {
	var sends int
	expiry := time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiry)
			return
		}
		sends++
		w.Write([]byte(`{"rt_cd":"0","output":{}}`))
	}))
	defer server.Close()
	client := NewClient(auth.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture", ProdUrl: server.URL}))
	for _, method := range []string{"POST", "GET"} {
		_, err := client.Call(context.Background(), "", "prod", method, "/uapi/domestic-stock/v1/trading/order-cash", "TTTC0802U", nil, nil)
		if err == nil || sends != 0 {
			t.Fatalf("order sent: %s count=%d err=%v", method, sends, err)
		}
	}
}

func TestCallWithHeadersRejectsUnclassifiedOriginBeforeNetwork(t *testing.T) {
	t.Parallel()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests++
	}))
	defer server.Close()
	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL})
	client := NewClient(manager)
	_, _, err := client.CallWithHeaders(
		context.Background(), "alice", "prod", http.MethodGet, "/uapi/test", "TEST", nil, nil, nil,
	)
	if err == nil {
		t.Fatal("unclassified KIS request must fail closed")
	}
	if requests != 0 {
		t.Fatalf("unclassified request reached network: %d", requests)
	}
}

func TestCallWithHeadersRejectsUnallowlistedAutomaticMarketDataOriginBeforeNetwork(t *testing.T) {
	t.Parallel()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests++
	}))
	defer server.Close()
	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL})
	client := NewClient(manager)
	_, _, err := client.CallWithHeaders(
		auth.WithKISOrigin(context.Background(), "market_data"),
		"alice", "prod", http.MethodGet, "/uapi/test", "TEST", nil, nil, nil,
	)
	if err == nil {
		t.Fatal("automatic KIS market-data origin must fail closed")
	}
	if requests != 0 {
		t.Fatalf("automatic market-data request reached network: %d", requests)
	}
}

func TestAutomaticMarketDataAllowlistIsExact(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		method  string
		path    string
		trID    string
		allowed bool
	}{
		{"product daily", http.MethodGet, "/uapi/domestic-futureoption/v1/quotations/inquire-daily-fuopchartprice", "FHKIF03020100", true},
		{"product minute", http.MethodGet, "/uapi/domestic-futureoption/v1/quotations/inquire-time-fuopchartprice", "FHKIF03020200", true},
		{"bond daily", http.MethodGet, "/uapi/domestic-bond/v1/quotations/inquire-daily-itemchartprice", "FHKBJ773701C0", true},
		{"etf price", http.MethodGet, "/uapi/etfetn/v1/quotations/inquire-price", "FHPST02400000", true},
		{"etf components", http.MethodGet, "/uapi/etfetn/v1/quotations/inquire-component-stock-price", "FHKST121600C0", true},
		{"etf price write denied", http.MethodPost, "/uapi/etfetn/v1/quotations/inquire-price", "FHPST02400000", false},
		{"etf price/component cross tuple", http.MethodGet, "/uapi/etfetn/v1/quotations/inquire-price", "FHKST121600C0", false},
		{"etf components cross tuple", http.MethodGet, "/uapi/etfetn/v1/quotations/inquire-component-stock-price", "FHPST02400000", false},
		{"product cross tuple", http.MethodGet, "/uapi/domestic-futureoption/v1/quotations/inquire-time-fuopchartprice", "FHKIF03020100", false},
		{"product write denied", http.MethodPost, "/uapi/domestic-futureoption/v1/quotations/inquire-time-fuopchartprice", "FHKIF03020200", false},
		{"0403", http.MethodGet, "/uapi/domestic-stock/v1/quotations/inquire-investor-time-by-market", "FHPTJ04030000", true},
		{"0433", http.MethodGet, "/uapi/domestic-stock/v1/quotations/frgnmem-pchs-trend", "FHKST644400C0", true},
		{"0416", http.MethodGet, "/uapi/domestic-stock/v1/quotations/investor-trend-estimate", "HHPTJ04160200", true},
		{"0440", http.MethodGet, "/uapi/domestic-stock/v1/quotations/foreign-institution-total", "FHPTJ04400000", true},
		{"wrong method", http.MethodPost, "/uapi/domestic-stock/v1/quotations/investor-trend-estimate", "HHPTJ04160200", false},
		{"wrong path", http.MethodGet, "/uapi/domestic-stock/v1/quotations/inquire-price", "HHPTJ04160200", false},
		{"wrong tr", http.MethodGet, "/uapi/domestic-stock/v1/quotations/investor-trend-estimate", "FHKST01010100", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := allowedAutomaticMarketData(tc.method, tc.path, tc.trID); got != tc.allowed {
				t.Fatalf("allowedAutomaticMarketData() = %v, want %v", got, tc.allowed)
			}
		})
	}
}

func TestAllowedAutomaticMarketDataBondTuples(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		method  string
		path    string
		trID    string
		allowed bool
	}{
		{"bond price GET", http.MethodGet, "/uapi/domestic-bond/v1/quotations/inquire-price", "FHKBJ773400C0", true},
		{"bond issue-info GET", http.MethodGet, "/uapi/domestic-bond/v1/quotations/issue-info", "CTPF1101R", true},
		{"bond search-bond-info GET", http.MethodGet, "/uapi/domestic-bond/v1/quotations/search-bond-info", "CTPF1114R", true},
		{"bond price POST denied", http.MethodPost, "/uapi/domestic-bond/v1/quotations/inquire-price", "FHKBJ773400C0", false},
		{"bond issue-info POST denied", http.MethodPost, "/uapi/domestic-bond/v1/quotations/issue-info", "CTPF1101R", false},
		{"bond search-bond-info POST denied", http.MethodPost, "/uapi/domestic-bond/v1/quotations/search-bond-info", "CTPF1114R", false},
		{"bond price/issue cross tuple denied", http.MethodGet, "/uapi/domestic-bond/v1/quotations/inquire-price", "CTPF1101R", false},
		{"bond issue/search cross tuple denied", http.MethodGet, "/uapi/domestic-bond/v1/quotations/issue-info", "CTPF1114R", false},
		{"bond search/price cross tuple denied", http.MethodGet, "/uapi/domestic-bond/v1/quotations/search-bond-info", "FHKBJ773400C0", false},
		{"bond orderbook still denied", http.MethodGet, "/uapi/domestic-bond/v1/quotations/inquire-asking-price", "FHKBJ773401C0", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := allowedAutomaticMarketData(tc.method, tc.path, tc.trID); got != tc.allowed {
				t.Fatalf("allowedAutomaticMarketData(%s, %s, %s) = %v, want %v", tc.method, tc.path, tc.trID, got, tc.allowed)
			}
		})
	}
}

func TestPortfolioReadAllowlistIsExactFourGETTuples(t *testing.T) {
	t.Parallel()
	for _, fixture := range []struct {
		method, path, trID string
		allowed            bool
	}{
		{http.MethodGet, "/uapi/domestic-stock/v1/trading/inquire-balance", "TTTC8434R", true},
		{http.MethodGet, "/uapi/overseas-stock/v1/trading/inquire-balance", "TTTS3012R", true},
		{http.MethodGet, "/uapi/overseas-stock/v1/trading/inquire-present-balance", "CTRP6504R", true},
		{http.MethodGet, "/uapi/overseas-stock/v1/trading/foreign-margin", "TTTC2101R", true},
		{http.MethodGet, "/uapi/overseas-stock/v1/trading/foreign-margin", "CTRP6504R", false},
		{http.MethodPost, "/uapi/domestic-stock/v1/trading/inquire-balance", "TTTC8434R", false},
		{http.MethodGet, "/uapi/domestic-stock/v1/trading/inquire-balance", "TTTS3012R", false},
		{http.MethodGet, "/uapi/domestic-stock/v1/quotations/inquire-price", "FHKST01010100", false},
	} {
		if got := allowedPortfolioRead(fixture.method, fixture.path, fixture.trID); got != fixture.allowed {
			t.Fatalf("allowedPortfolioRead(%s,%s,%s)=%v want=%v", fixture.method, fixture.path, fixture.trID, got, fixture.allowed)
		}
	}
}

func TestWrongIngestionTupleIsRejectedBeforeNetwork(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL})
	client := NewClient(manager)
	_, _, err := client.CallWithHeaders(
		auth.WithKISOrigin(context.Background(), "ingestion"),
		"alice", "prod", http.MethodGet, "/uapi/domestic-stock/v1/quotations/inquire-price", "FHKBJ773701C0", nil, nil, nil,
	)
	if err == nil {
		t.Fatal("wrong ingestion tuple must fail closed")
	}
	if requests != 0 {
		t.Fatalf("wrong ingestion tuple reached network: %d", requests)
	}
}

func TestAutomaticOriginCannotUseMismatchedBondTuple(t *testing.T) {
	t.Parallel()

	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests++
	}))
	defer server.Close()
	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL})
	client := NewClient(manager)
	_, _, err := client.CallWithHeaders(
		auth.WithKISOrigin(context.Background(), "market_data"),
		"alice", "prod", http.MethodGet,
		"/uapi/domestic-bond/v1/quotations/inquire-daily-itemchartprice",
		"FHKIF03020100", nil, nil, nil,
	)
	if err == nil {
		t.Fatal("market_data must reject a mismatched bond path/derivative TR before auth/network")
	}
	if requests != 0 {
		t.Fatalf("wrong origin reached network: %d", requests)
	}
}

func TestRetiredFinancialTRsNeverAuthenticateOrSend(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "retired request escaped", 500)
	}))
	defer server.Close()
	client := NewClient(auth.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture", ProdUrl: server.URL}))
	for _, tr := range []string{"FHKST66430100", "FHKST66430200", "FHKST66430300", "FHKST66430400", "FHKST66430500", "FHKST66430600", "FHKST66430800"} {
		_, err := client.Call(context.Background(), "default", "prod", http.MethodGet, "/uapi/domestic-stock/v1/finance/financial-ratio", tr, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "서비스 종료") {
			t.Fatalf("%s error=%v", tr, err)
		}
	}
	if calls != 0 {
		t.Fatalf("outbound calls=%d", calls)
	}
}

func TestStatusErrorRetainsBrokerCodeWithoutLeakingBody(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      string
		wantRTCD  string
		wantMsgCD string
	}{
		{"json", `{"rt_cd":"1","msg_cd":"OPSQ2000","msg1":"sensitive account info"}`, "1", "OPSQ2000"},
		{"non-json", `upstream unavailable`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expiresAt := time.Now().In(time.FixedZone("KST", 9*60*60)).Add(time.Hour).Format("2006-01-02 15:04:05")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/tokenP" {
					fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiresAt)
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			manager := auth.NewManager(&config.Config{MyApp: "wts106-" + t.Name(), MySec: "fixture", ProdUrl: server.URL})
			client := NewClient(manager)
			_, _, err := client.CallWithHeaders(
				auth.WithKISOrigin(context.Background(), "manual"),
				"alice", "prod", http.MethodGet,
				"/uapi/domestic-stock/v1/quotations/inquire-price", "FHKST01010100",
				nil, nil, nil,
			)
			var statusErr *StatusError
			if !errors.As(err, &statusErr) {
				t.Fatalf("err=%v, want *StatusError", err)
			}
			if statusErr.StatusCode != http.StatusInternalServerError || statusErr.RTCD != tc.wantRTCD || statusErr.MsgCD != tc.wantMsgCD {
				t.Fatalf("status=%d rt_cd=%q msg_cd=%q", statusErr.StatusCode, statusErr.RTCD, statusErr.MsgCD)
			}
			if got := err.Error(); got != "kis status 500" {
				t.Fatalf("Error()=%q, want compact status text", got)
			}
			if strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), "account") {
				t.Fatalf("response body leaked through Error(): %q", err)
			}
		})
	}
}

func TestWTS106ReadGetRecoversFromLedgerRateLimitEGW00215(t *testing.T) {
	expiresAt := time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05")
	var physicalCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiresAt)
			return
		}
		physicalCalls++
		if physicalCalls == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"rt_cd":"1","msg_cd":"EGW00215"}`)
			return
		}
		fmt.Fprint(w, `{"rt_cd":"0"}`)
	}))
	defer server.Close()
	c := NewClient(auth.NewManager(&config.Config{MyApp: "wts106-ledger-recover", MySec: "fixture", ProdUrl: server.URL}))
	raw, _, err := c.CallWithHeadersLimit(
		auth.WithKISOrigin(context.Background(), "execution"),
		"alice", "prod", http.MethodGet,
		"/uapi/domestic-stock/v1/trading/inquire-balance", "TTTC8434R",
		nil, nil, nil, 3,
	)
	if err != nil || !strings.Contains(string(raw), `"rt_cd":"0"`) {
		t.Fatalf("raw=%s err=%v", raw, err)
	}
	if physicalCalls != 2 {
		t.Fatalf("physical_calls=%d, want 2 (one backoff retry)", physicalCalls)
	}
}

func TestWTS106ReadGetExhaustsLedgerRateLimitEGW00215(t *testing.T) {
	expiresAt := time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05")
	var physicalCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiresAt)
			return
		}
		physicalCalls++
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"rt_cd":"1","msg_cd":"EGW00215"}`)
	}))
	defer server.Close()
	c := NewClient(auth.NewManager(&config.Config{MyApp: "wts106-ledger-exhaust", MySec: "fixture", ProdUrl: server.URL}))
	_, _, err := c.CallWithHeadersLimit(
		auth.WithKISOrigin(context.Background(), "execution"),
		"alice", "prod", http.MethodGet,
		"/uapi/domestic-stock/v1/trading/inquire-balance", "TTTC8434R",
		nil, nil, nil, 3,
	)
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("err=%v, want *StatusError", err)
	}
	if statusErr.StatusCode != 500 || statusErr.RTCD != "1" || statusErr.MsgCD != "EGW00215" {
		t.Fatalf("status=%d rt_cd=%q msg_cd=%q", statusErr.StatusCode, statusErr.RTCD, statusErr.MsgCD)
	}
	if physicalCalls != 3 {
		t.Fatalf("physical_calls=%d, want 3", physicalCalls)
	}
}

func TestReadGetRecoversFromSingleTransient500AndPostNeverRetries(t *testing.T) {
	expiresAt := time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05")

	// 1) Idempotent GET CTPF1702R recovers from a single transient upstream HTTP 500.
	var getCalls int
	getSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiresAt)
			return
		}
		getCalls++
		if getCalls == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `upstream gateway error`)
			return
		}
		fmt.Fprint(w, `{"rt_cd":"0","output":{"prdt_name":"NVIDIA"}}`)
	}))
	defer getSrv.Close()
	c := NewClient(auth.NewManager(&config.Config{MyApp: "obs-ctpf1702r-recover", MySec: "fixture", ProdUrl: getSrv.URL}))
	raw, _, err := c.CallWithHeaders(
		auth.WithKISOrigin(context.Background(), "manual"),
		"alice", "prod", http.MethodGet,
		"/uapi/overseas-price/v1/quotations/search-info", "CTPF1702R",
		map[string]string{"PRDT_TYPE_CD": "512", "PDNO": "NVDA"}, nil, nil,
	)
	if err != nil || !strings.Contains(string(raw), `"NVIDIA"`) {
		t.Fatalf("raw=%s err=%v", raw, err)
	}
	if getCalls != 2 {
		t.Fatalf("getCalls=%d, want 2 (1 bounded retry)", getCalls)
	}

	// 2) Persistent 500 stops after 2 calls (1 retry max) and returns *StatusError.
	var persistentCalls int
	persistSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiresAt)
			return
		}
		persistentCalls++
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `upstream gateway error`)
	}))
	defer persistSrv.Close()
	cPersist := NewClient(auth.NewManager(&config.Config{MyApp: "obs-ctpf1702r-persist", MySec: "fixture", ProdUrl: persistSrv.URL}))
	_, _, err = cPersist.CallWithHeaders(
		auth.WithKISOrigin(context.Background(), "manual"),
		"alice", "prod", http.MethodGet,
		"/uapi/overseas-price/v1/quotations/search-info", "CTPF1702R",
		nil, nil, nil,
	)
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusInternalServerError {
		t.Fatalf("err=%v, want *StatusError 500", err)
	}
	if persistentCalls != 2 {
		t.Fatalf("persistentCalls=%d, want 2", persistentCalls)
	}

	// 3) POST must NEVER retry on HTTP 500.
	var postCalls int
	postSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiresAt)
			return
		}
		postCalls++
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `upstream gateway error`)
	}))
	defer postSrv.Close()
	cPost := NewClient(auth.NewManager(&config.Config{MyApp: "obs-post-no-retry", MySec: "fixture", ProdUrl: postSrv.URL}))
	_, _, err = cPost.CallWithHeaders(
		auth.WithKISOrigin(context.Background(), "manual"),
		"alice", "prod", http.MethodPost,
		"/uapi/domestic-stock/v1/quotations/test-post", "TESTPOST",
		nil, map[string]string{"x": "1"}, nil,
	)
	if err == nil || postCalls != 1 {
		t.Fatalf("postCalls=%d err=%v, want 1 call and error", postCalls, err)
	}
}
