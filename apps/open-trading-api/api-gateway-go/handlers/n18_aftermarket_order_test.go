package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/valyala/fasthttp"
)

type n18OrderTestClock struct{ now time.Time }

func (c n18OrderTestClock) Wall() time.Time   { return c.now }
func (n18OrderTestClock) Mono() time.Duration { return 0 }

func TestN18GTPBrokerStopConflictTypedBeforeBrokerAccess(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	now := time.Date(2026, 9, 14, 8, 35, 0, 0, time.FixedZone("KST", 9*60*60))
	app := fiber.New()
	RegisterOrders(app.Group("/orders"), &Deps{OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}})
	body := []byte(`{"stock_code":"005930","action":"BUY","order_type":"limit","quantity":1,"price":70000,"intent":"limit_gtp","stop_price":69000}`)
	request := httptest.NewRequest("POST", "/orders/execute", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Execution-Broker", "kiwoom")
	response, err := app.Test(request, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload map[string]any
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 400 || payload["code"] != gtpStopConflictCode || payload["sent"] != false {
		t.Fatalf("status=%d payload=%v", response.StatusCode, payload)
	}

	conflict := brokerOrderExecuteRequest{Intent: "limit_gtp", StopPrice: 69000, IsBrokerStop: true}
	ctx := app.AcquireCtx(&fasthttp.RequestCtx{})
	defer app.ReleaseCtx(ctx)
	if _, err := executeKiwoomOrder(ctx, &Deps{}, "prod", conflict); err == nil || err.Error() != gtpStopConflictCode {
		t.Fatalf("kiwoom direct conflict err=%v", err)
	}
	if _, err := (kisBroker{}).PlaceOrder(ctx, &Deps{}, "prod", conflict); err == nil || err.Error() != gtpStopConflictCode {
		t.Fatalf("KIS direct conflict err=%v", err)
	}
}

func TestN18KiwoomGTPAndBrokerStopRemainIndependent(t *testing.T) {
	now := time.Date(2026, 9, 14, 8, 35, 0, 0, time.FixedZone("KST", 9*60*60))
	var oauthCalls atomic.Int64
	var orderBodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/oauth2/token" {
			oauthCalls.Add(1)
			_, _ = w.Write([]byte(`{"token":"fixture-token","return_code":0}`))
			return
		}
		var body map[string]any
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		orderBodies = append(orderBodies, body)
		_, _ = w.Write([]byte(`{"return_code":0,"ord_no":"fixture-order"}`))
	}))
	defer server.Close()
	client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	client.OrderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: n18OrderTestClock{now: now}}
	app := fiber.New()
	route := kiwoomRouting{DmstStex: "NXT", GTPAllowed: true}
	deps := &Deps{Kiwoom: client, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return now }}}
	app.Post("/routed/:kind", func(c *fiber.Ctx) error {
		req := brokerOrderExecuteRequest{StockCode: "005930", Action: "BUY", OrderType: "limit", Price: 70000, Quantity: 1}
		switch c.Params("kind") {
		case "gtp":
			req.Intent = "limit_gtp"
		case "stop":
			req.StopPrice, req.IsBrokerStop = 69000, true
		case "conflict":
			req.Intent, req.StopPrice, req.IsBrokerStop = "limit_gtp", 69000, true
		}
		result, err := executeKiwoomRoutedOrder(c, deps, "prod", req, route, "kt10000")
		if err != nil {
			return err
		}
		return c.JSON(result)
	})
	for _, tc := range []struct {
		kind string
		want int
	}{{"gtp", 200}, {"stop", 200}, {"conflict", 400}} {
		response, err := app.Test(httptest.NewRequest("POST", "/routed/"+tc.kind, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.want {
			t.Fatalf("kind=%s status=%d", tc.kind, response.StatusCode)
		}
	}
	if oauthCalls.Load() != 1 || len(orderBodies) != 2 || orderBodies[0]["trde_tp"] != "40" || orderBodies[1]["trde_tp"] != "28" || orderBodies[1]["cond_uv"] != "69000" {
		t.Fatalf("oauth=%d order bodies=%v", oauthCalls.Load(), orderBodies)
	}
}

func TestN18KISAftermarketOfficialIntentMapping(t *testing.T) {
	want := map[string]string{
		"limit": "41", "limit_ioc": "42", "limit_fok": "43",
		"best_limit": "44", "best_limit_ioc": "45", "best_limit_fok": "46",
		"priority_limit": "47",
	}
	for intent, code := range want {
		got, ok := kisAftermarketOrderDivision(intent)
		if !ok || got != code {
			t.Fatalf("intent=%s got=%s ok=%v", intent, got, ok)
		}
		payload := map[string]any{}
		applyKisOfficialPriceIntent(payload, intent)
		if payload["intent"] != intent {
			t.Fatalf("intent=%s payload=%v", intent, payload)
		}
	}
	if _, ok := kisAftermarketOrderDivision("market"); ok {
		t.Fatal("시장가에 확인되지 않은 KIS 코드를 만들었다")
	}
	payload := map[string]any{}
	applyKisOfficialPriceIntent(payload, "market")
	if _, ok := payload["intent"]; ok {
		t.Fatalf("시장가가 애프터 wire 의도로 승격됐다: %v", payload)
	}
}

func TestN18KiwoomGTPOnlyExplicitOfficialIntents(t *testing.T) {
	for intent, want := range map[string]string{"limit_gtp": "40", "best_limit_gtp": "46", "priority_limit_gtp": "47"} {
		body := map[string]any{"trde_tp": "0"}
		err := applyKiwoomGTPIntent(body, intent, kiwoomRouting{DmstStex: "NXT", GTPAllowed: true})
		if err != nil || body["trde_tp"] != want {
			t.Fatalf("intent=%s body=%v err=%v", intent, body, err)
		}
	}
	for _, implicit := range []string{"limit", "market", "aftermarket"} {
		body := map[string]any{"trde_tp": "0"}
		if err := applyKiwoomGTPIntent(body, implicit, kiwoomRouting{DmstStex: "NXT", GTPAllowed: true}); err != nil || body["trde_tp"] != "0" {
			t.Fatalf("implicit intent %s selected GTP: body=%v err=%v", implicit, body, err)
		}
	}
	if err := applyKiwoomGTPIntent(map[string]any{}, "limit_gtp", kiwoomRouting{DmstStex: "NXT"}); err == nil {
		t.Fatal("프리마켓 밖에서 GTP가 허용됐다")
	}
	if err := applyKiwoomGTPIntent(map[string]any{}, "limit_gtp", kiwoomRouting{DmstStex: "KRX", GTPAllowed: true}); err == nil {
		t.Fatal("KRX 경로에서 GTP가 허용됐다")
	}
}

func TestN18KiwoomMarketOperationAftermarketCodes(t *testing.T) {
	for code, want := range map[string]string{"g": "krx_aftermarket_open", "h": "krx_aftermarket_close"} {
		got, ok := kiwoomMarketOperationPhase(code)
		if !ok || got != want {
			t.Fatalf("code=%s got=%s ok=%v", code, got, ok)
		}
	}
	if _, ok := kiwoomMarketOperationPhase("9"); ok {
		t.Fatal("기존 전체장마감 코드를 새 애프터 이벤트로 해석했다")
	}
}

func TestN18LSAftermarketTypedRejectsBeforeWireMapping(t *testing.T) {
	cap := OrderCapability{
		AllowedVenues: []string{"KRX"},
		OrderSessionProjection: OrderSessionProjection{Venues: map[string]SessionVenueProjection{
			"krx": {Phase: "krx_aftermarket"},
		}},
	}
	_, _, err := resolveLsVenueType(cap, "KRX", "limit", 70000)
	if err == nil || err.Error() != "ls_aftermarket_ordptncode_unconfirmed" {
		t.Fatalf("err=%v", err)
	}
}

func TestN18AftermarketETPClassificationRejectsWithoutTransport(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "shared", "catalog", "kr", "symbols.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]Symbol{
		{Code: "069500", Market: "KOSPI", ETFGubun: "1", SecurityGroup: "08"},
		{Code: "Q500001", Market: "KOSPI", ETFGubun: "2", SecurityGroup: "15"},
		{Code: "005930", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"},
	})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cap := OrderCapability{OrderSessionProjection: OrderSessionProjection{Venues: map[string]SessionVenueProjection{
		"krx": {Phase: "krx_aftermarket"},
	}}}
	if err := rejectDomesticAftermarketETP(cap, root, "069500"); err == nil || err.Error() != "krx_aftermarket_etp_ineligible" {
		t.Fatalf("ETF err=%v", err)
	}
	if err := rejectDomesticAftermarketETP(cap, root, "Q500001"); err == nil || err.Error() != "krx_aftermarket_etp_ineligible" {
		t.Fatalf("ETN err=%v", err)
	}
	if err := rejectDomesticAftermarketETP(cap, root, "005930"); err != nil {
		t.Fatalf("stock err=%v", err)
	}
	for _, phase := range []string{"opening_auction", "regular"} {
		counterexample := OrderCapability{OrderSessionProjection: OrderSessionProjection{Venues: map[string]SessionVenueProjection{
			"krx": {Phase: phase},
		}}}
		if err := rejectDomesticAftermarketETP(counterexample, root, "069500"); err != nil {
			t.Fatalf("phase=%s ETF err=%v", phase, err)
		}
	}
}

func TestN18AftermarketETPExecutePreAndRegularReachMockUpstreamWithoutRevision(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	kst, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	path := filepath.Join(root, "shared", "catalog", "kr", "symbols.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]Symbol{
		{Code: "069500", Market: "KOSPI", ETFGubun: "1", SecurityGroup: "08"},
		{Code: "Q500001", Market: "KOSPI", ETFGubun: "2", SecurityGroup: "15"},
		{Code: "005930", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"},
	})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		now  time.Time
	}{
		{"nxt_pre_0835", time.Date(2026, 9, 14, 8, 35, 0, 0, kst)},
		{"regular_1000", time.Date(2026, 9, 14, 10, 0, 0, 0, kst)},
	} {
		for _, code := range []string{"005930", "069500", "Q500001"} {
			t.Run(tc.name+"_"+code, func(t *testing.T) {
				var tokenCalls, orderCalls atomic.Int64
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch request.URL.Path {
					case "/oauth2/tokenP":
						tokenCalls.Add(1)
						_, _ = w.Write([]byte(`{"access_token":"fixture-token","access_token_token_expired":"2099-12-31 23:59:59"}`))
					case "/api/orders/execute":
						orderCalls.Add(1)
						_, _ = w.Write([]byte(`{"rt_cd":"0"}`))
					default:
						t.Fatalf("unexpected upstream path %s", request.URL.Path)
					}
				}))
				defer upstream.Close()
				auth := authpkg.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture", ProdUrl: upstream.URL})

				app := fiber.New()
				RegisterOrders(app.Group("/orders"), &Deps{
					Auth:       auth,
					RustEngine: upstream.URL,
					DataRoot:   root,
					OrderAuthority: &OrderAuthority{
						Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}},
						Now:      func() time.Time { return tc.now },
					},
				})
				body := []byte(`{"stock_code":"` + code + `","action":"BUY","order_type":"limit","quantity":1,"price":35000}`)
				request := httptest.NewRequest("POST", "/orders/execute", bytes.NewReader(body))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("X-Execution-Broker", "kis")
				request.Header.Set("X-Confirm-Live", "yes")
				response, err := app.Test(request, testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				if response.StatusCode != fiber.StatusOK || tokenCalls.Load() != 1 || orderCalls.Load() != 1 {
					raw, _ := io.ReadAll(response.Body)
					t.Fatalf("status=%d token=%d order=%d body=%s", response.StatusCode, tokenCalls.Load(), orderCalls.Load(), raw)
				}
			})
		}
	}
}

func TestN18AftermarketETPExecuteWithoutConsentMakesNoUpstreamCall(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	var upstreamCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	now := time.Date(2026, 9, 14, 16, 30, 0, 0, time.FixedZone("KST", 9*60*60))
	app := fiber.New()
	RegisterOrders(app.Group("/orders"), &Deps{
		RustEngine:     upstream.URL,
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }},
	})
	request := httptest.NewRequest("POST", "/orders/execute", bytes.NewReader([]byte(`{"stock_code":"069500","action":"BUY","order_type":"limit","quantity":1,"price":35000}`)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Execution-Broker", "kis")
	response, err := app.Test(request, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	if response.StatusCode != fiber.StatusForbidden || !bytes.Contains(raw, []byte("live orders require X-Confirm-Live: yes")) {
		t.Fatalf("status=%d body=%s", response.StatusCode, raw)
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("unconfirmed ETF execute reached OAuth/account/order upstream %d times", upstreamCalls.Load())
	}
}

func TestN18AftermarketETPExecuteBoundaryRejectsIndependentlyBeforeTransport(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	root := t.TempDir()
	path := filepath.Join(root, "shared", "catalog", "kr", "symbols.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]Symbol{
		{Code: "069500", Market: "KOSPI", ETFGubun: "1", SecurityGroup: "08"},
		{Code: "Q500001", Market: "KOSPI", ETFGubun: "2", SecurityGroup: "15"},
	})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var upstreamCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()

	before := time.Date(2026, 9, 14, 15, 59, 59, 999999999, time.FixedZone("KST", 9*60*60))
	after := before.Add(time.Nanosecond)
	for _, code := range []string{"069500", "Q500001"} {
		var clockReads atomic.Int64
		authority := &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}, Now: func() time.Time {
			if clockReads.Add(1) == 1 {
				return before
			}
			return after
		}}
		app := fiber.New()
		RegisterOrders(app.Group("/orders"), &Deps{RustEngine: upstream.URL, DataRoot: root, OrderAuthority: authority})
		body := []byte(`{"stock_code":"` + code + `","action":"BUY","order_type":"limit","quantity":1,"price":35000}`)
		request := httptest.NewRequest("POST", "/orders/execute", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Execution-Broker", "kis")
		response, err := app.Test(request, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		responseRaw, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal(responseRaw, &payload); err != nil {
			t.Fatalf("code=%s status=%d raw=%q reads=%d: %v", code, response.StatusCode, responseRaw, clockReads.Load(), err)
		}
		if response.StatusCode != fiber.StatusUnprocessableEntity || payload["message"] != "krx_aftermarket_etp_ineligible" {
			t.Fatalf("code=%s status=%d payload=%v reads=%d", code, response.StatusCode, payload, clockReads.Load())
		}
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("ETF/ETN guard reached OAuth/account/order upstream %d times", upstreamCalls.Load())
	}
}
