package handlers

import (
	"encoding/json"
	"fmt"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestP3EFixedKISTuplesAndNoLSREST(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	lsCalls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture-token","access_token_token_expired":%q}`, time.Now().In(kstZone).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("tr_id") == "" {
			lsCalls++
			http.Error(w, "unexpected outbound", 500)
			return
		}
		if r.Header.Get("tr_id") == "FHPTJ04160001" && r.Header.Get("tr_cont") != "N" {
			t.Error("continuation header lost")
		}
		w.Header().Set("tr_cont", "M")
		seen[r.Header.Get("tr_id")] = r.URL.Path
		_, _ = w.Write([]byte(`{"rt_cd":"0","output":{}}`))
	}))
	defer upstream.Close()
	manager := auth.NewManager(&config.Config{MyApp: "fixture-app", MySec: "fixture-secret", ProdUrl: upstream.URL})
	app := fiber.New()
	RegisterWTSStockInfoInternal(app, &Deps{KIS: kis.NewClient(manager)})
	expected := map[string]string{
		"FHKST01010100": "/uapi/domestic-stock/v1/quotations/inquire-price",
		"CTPF1002R":     "/uapi/domestic-stock/v1/quotations/search-stock-info",
		"FHPTJ04400000": "/uapi/domestic-stock/v1/quotations/foreign-institution-total",
		"FHPTJ04040000": "/uapi/domestic-stock/v1/quotations/inquire-investor-daily-by-market",
		"FHKUP03500100": "/uapi/domestic-stock/v1/quotations/inquire-daily-indexchartprice",
		"FHPUP02140000": "/uapi/domestic-stock/v1/quotations/inquire-index-category-price",
		"FHPUP02100000": "/uapi/domestic-stock/v1/quotations/inquire-index-price",
		"FHKST01010600": "/uapi/domestic-stock/v1/quotations/inquire-member",
		"FHPST04830000": "/uapi/domestic-stock/v1/quotations/daily-short-sale",
		"HHPST074500C0": "/uapi/domestic-stock/v1/quotations/daily-loan-trans",
		"FHMIF10000000": "/uapi/domestic-futureoption/v1/quotations/inquire-price",
		"FHPST04540000": "/uapi/domestic-stock/v1/quotations/inquire-member-daily",
		"FHMIF10010000": "/uapi/domestic-futureoption/v1/quotations/inquire-asking-price",
		"FHPIF05030200": "/uapi/domestic-futureoption/v1/quotations/display-board-futures",
		"FHPTJ04160001": "/uapi/domestic-stock/v1/quotations/investor-trade-by-stock-daily",
	}
	for tr := range expected {
		request := httptest.NewRequest(http.MethodGet, "/internal/wts-stock-info/"+tr+"?FID_INPUT_ISCD=005930", nil)
		if tr == "FHPTJ04160001" {
			request.Header.Set("tr_cont", "N")
		}
		response, err := app.Test(request, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		_ = json.NewDecoder(response.Body).Decode(&payload)
		_ = response.Body.Close()
		if response.StatusCode != 200 || payload["rt_cd"] != "0" || response.Header.Get("tr_cont") != "M" {
			t.Fatalf("%s status=%d payload=%#v", tr, response.StatusCode, payload)
		}
	}
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/internal/wts-stock-info/TTTC0802U", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != 400 {
		t.Fatal("order TR must be rejected")
	}
	mu.Lock()
	defer mu.Unlock()
	if lsCalls != 0 || len(seen) != len(expected) {
		t.Fatalf("LS calls=%d KIS=%d", lsCalls, len(seen))
	}
	for tr, path := range expected {
		if seen[tr] != path {
			t.Fatalf("%s path=%s expected=%s", tr, seen[tr], path)
		}
	}
}

func TestP3EMissingInvestorFieldsStayEmpty(t *testing.T) {
	history := buildInvestorHistoryFromLS([]any{map[string]any{"date": "20261002", "investors": map[string]any{"foreign_total": -1.25}}}, nil)
	if history[0]["close"] != nil || history[0]["volume"] != nil || history[0]["change"] != nil {
		t.Fatal("missing history values must remain null")
	}
	flows := history[0]["flows"].([]fiber.Map)
	if flows[0]["netBuy"] != nil || flows[0]["netQty"] != nil {
		t.Fatal("missing fields must remain null")
	}
	if flows[1]["netBuy"] != int64(-1_250_000) {
		t.Fatalf("amount conversion=%v", flows[1]["netBuy"])
	}
}

type p3e2MasterTransport func(*http.Request) (*http.Response, error)

func (f p3e2MasterTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestP3E2OfficialMemberMasterIsFixedAndCredentialFree(t *testing.T) {
	previous := wtsMemberMasterClient
	defer func() { wtsMemberMasterClient = previous }()
	wtsMemberMasterClient = &http.Client{Transport: p3e2MasterTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://new.real.download.dws.co.kr/common/master/memcode.mst" {
			t.Fatalf("unexpected master URL %s", r.URL)
		}
		if r.Header.Get("authorization") != "" || r.Header.Get("appkey") != "" {
			t.Fatal("credentials on public master")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("00001Local0\n00002Foreign1\n"))}, nil
	})}
	app := fiber.New()
	RegisterWTSStockInfoInternal(app, nil)
	response, err := app.Test(httptest.NewRequest("GET", "/internal/wts-stock-info/MEMCODE?url=ignored", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload struct {
		RTCD   string `json:"rt_cd"`
		Master []byte `json:"master_bytes"`
	}
	if err = json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 || payload.RTCD != "0" || string(payload.Master) != "00001Local0\n00002Foreign1\n" {
		t.Fatalf("unexpected master payload %#v", payload)
	}
}

func TestRetiredFinancialRoutesReturnGone(t *testing.T) {
	app := fiber.New()
	// nil dependencies make any attempted broker dispatch fail the test.
	RegisterDomesticStockQuoteGenerated(app, nil)
	RegisterWTSStockInfoInternal(app, nil)
	for _, route := range []string{"finance-balance-sheet", "finance-income-statement", "finance-financial-ratio", "finance-profit-ratio", "finance-other-major-ratios", "finance-stability-ratio", "finance-growth-ratio", "internal/wts-stock-info/FHKST66430300"} {
		resp, err := app.Test(httptest.NewRequest("GET", "/"+route, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusGone || !strings.Contains(string(raw), "서비스 종료") {
			t.Fatalf("%s status=%d body=%s", route, resp.StatusCode, raw)
		}
	}
}
