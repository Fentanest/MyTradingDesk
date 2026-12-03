package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

type fakeLSOverseasSymbolClient struct {
	tickerCalls int
	masterCalls int
}

func (f *fakeLSOverseasSymbolClient) Call(
	ctx context.Context,
	profile string,
	resourceURL string,
	trCD string,
	body map[string]any,
) ([]byte, map[string]any, error) {
	f.tickerCalls++
	payload := map[string]any{
		"rsp_cd":  "00000",
		"rsp_msg": "조회완료",
		"g3104OutBlock": map[string]any{
			"keysymbol":     "82TSLA",
			"exchcd":        "82",
			"exchange":      "NAS",
			"exchange_name": "NASDAQ",
			"symbol":        "TSLA",
			"korname":       "테슬라",
			"engname":       "TESLA INC",
			"currency":      "USD",
		},
	}
	raw, _ := json.Marshal(payload)
	return raw, payload, nil
}

func (f *fakeLSOverseasSymbolClient) CallWithContinuation(
	ctx context.Context,
	profile string,
	resourceURL string,
	trCD string,
	body map[string]any,
	continuationKey string,
) ([]byte, map[string]any, error) {
	f.masterCalls++
	payload := map[string]any{
		"rsp_cd":  "00000",
		"rsp_msg": "조회완료",
		"g3190OutBlock": map[string]any{
			"delaygb":   "R",
			"natcode":   "US",
			"exgubun":   "2",
			"cts_value": "",
			"rec_count": 2,
		},
		"g3190OutBlock1": []any{
			map[string]any{
				"keysymbol": "82TSLA",
				"natcode":   "US",
				"exchcd":    "82",
				"symbol":    "TSLA",
				"korname":   "테슬라",
				"engname":   "TESLA INC",
				"currency":  "USD",
			},
			map[string]any{
				"keysymbol": "82MSFT",
				"natcode":   "US",
				"exchcd":    "82",
				"symbol":    "MSFT",
				"korname":   "마이크로소프트",
				"engname":   "MICROSOFT CORP",
				"currency":  "USD",
			},
		},
	}
	raw, _ := json.Marshal(payload)
	return raw, payload, nil
}

// D17: a ticker already in the loaded master is answered from it, never by
// waiting on a synchronous g3104 probe. The cold probe stays covered by
// TestLSOverseasSymbolSearchKeepsBlankVerifiedTicker, the probe for listings
// missing from g3190 by TestLSOverseasSearchProbesTickerMissingFromMaster.
func TestLSOverseasSymbolSearchUsesLoadedMasterWithoutTickerProbe(t *testing.T) {
	client := &fakeLSOverseasSymbolClient{}
	app := fiber.New()
	store := &lsOverseasSymbolStore{root: t.TempDir(), client: client}
	preloadLSOverseasMaster(t, store, "2")
	app.Get("/api/symbols/overseas/search", lsOverseasSymbolSearchHandler(store))

	req := httptest.NewRequest(http.MethodGet, "/api/symbols/overseas/search?q=TSLA&exchange=nasdaq&limit=5", nil)
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}

	var payload map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload["source"] != "ls" {
		t.Fatalf("source = %v, want ls", payload["source"])
	}
	items, ok := payload["items"].([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("items missing: %#v", payload["items"])
	}
	first, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("first item type = %T", items[0])
	}
	if first["symbol"] != "TSLA" || first["exchange"] != "NAS" {
		t.Fatalf("first item = %#v", first)
	}
	if client.tickerCalls != 0 || client.masterCalls == 0 {
		t.Fatalf("want master only, got ticker=%d master=%d", client.tickerCalls, client.masterCalls)
	}
	if payload["partial"] != nil || payload["stale"] != nil {
		t.Fatalf("complete master reported partial/stale: %#v", payload)
	}
}

// g3104 answers only 81SPY (live 2026-10-21: exchange_name "아멕스"); the
// master (TSLA, MSFT) lacks it, as the live g3190 master lacks NYSE Arca ETFs.
type fakeLSOverseasArcaProbeClient struct {
	fakeLSOverseasSymbolClient
	probes atomic.Int32 // probes for 82 and 81 run concurrently
}

func (f *fakeLSOverseasArcaProbeClient) Call(ctx context.Context, profile, resourceURL, trCD string, body map[string]any) ([]byte, map[string]any, error) {
	f.probes.Add(1)
	block, _ := body["g3104InBlock"].(map[string]any)
	payload := map[string]any{"rsp_cd": "00000", "rsp_msg": "해당자료가 없습니다."}
	if block["keysymbol"] == "81SPY" {
		payload = map[string]any{"rsp_cd": "00000", "rsp_msg": "조회완료", "g3104OutBlock": map[string]any{
			"keysymbol": "81SPY", "exchcd": "81", "exchange_name": "아멕스", "symbol": "SPY", "engname": "STATE STREET SPDR S&P 500 ETF",
		}}
	}
	raw, _ := json.Marshal(payload)
	return raw, payload, nil
}

func TestLSOverseasSearchProbesTickerMissingFromMaster(t *testing.T) {
	client := &fakeLSOverseasArcaProbeClient{}
	store := &lsOverseasSymbolStore{root: t.TempDir(), client: client}
	preloadLSOverseasMaster(t, store, "0")
	app := fiber.New()
	app.Get("/search", lsOverseasSymbolSearchHandler(store))
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/search?q=SPY&exchange=all", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Partial bool                                `json:"partial"`
		Items   []struct{ Symbol, Exchange string } `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	// A probe that answers within the wait leaves the answer complete.
	if body.Partial || len(body.Items) == 0 || body.Items[0].Symbol != "SPY" || body.Items[0].Exchange != "AMS" || client.probes.Load() != 2 {
		t.Fatalf("items=%+v probes=%d", body.Items, client.probes.Load())
	}
}

// Supplemental, master and probe rows obey the requested listing venue.
func TestLSOverseasSearchSupplementalRowsObeyExchangeFilter(t *testing.T) {
	store := &lsOverseasSymbolStore{root: t.TempDir(), client: &fakeLSOverseasArcaProbeClient{}}
	store.storeMemory("US:0", []lsOverseasSymbol{
		{Symbol: "F1NY", Exchange: "NYS", EnglishName: "F1 fixture"},
		{Symbol: "F1AM", Exchange: "AMS", EnglishName: "F1 fixture"},
	}, time.Now())
	app := fiber.New()
	app.Get("/search", lsOverseasSymbolSearchHandler(store))
	exchanges := func(query, exchange, venue string) map[string]string {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/search?q="+url.QueryEscape(query)+"&exchange="+exchange+"&limit=50", nil), -1)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body struct {
			Items []struct{ Symbol, Exchange string } `json:"items"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s/%s status=%d err=%v", query, exchange, resp.StatusCode, err)
		}
		out := map[string]string{}
		for _, item := range body.Items {
			if venue != "" && item.Exchange != venue {
				t.Fatalf("q=%s exchange=%s leaked %s on %s", query, exchange, item.Symbol, item.Exchange)
			}
			out[item.Symbol] = item.Exchange
		}
		return out
	}
	for _, tc := range []struct{ query, exchange, symbol, want, venue string }{
		{"KO", "nasdaq", "KO", "", "NAS"},
		{"SPY", "nasdaq", "SPY", "", "NAS"},
		{"애플", "nyse", "AAPL", "", "NYS"},
		{"KO", "all", "KO", "NYS", ""},
		{"SPY", "nyse", "SPY", "", "NYS"},
		{"SPY", "amex", "SPY", "AMS", "AMS"},
		{"SPY", "81", "SPY", "AMS", ""},
		{"KO", "amex", "KO", "", "AMS"},
		{"KO", "nyse", "KO", "NYS", "NYS"},
		{"애플", "nasdaq", "AAPL", "NAS", "NAS"},
		{"F1 fixture", "nyse", "F1NY", "NYS", "NYS"},
		{"F1 fixture", "amex", "F1AM", "AMS", "AMS"},
	} {
		got := exchanges(tc.query, tc.exchange, tc.venue)
		if got[tc.symbol] != tc.want {
			t.Fatalf("q=%s exchange=%s %s=%q want %q (all=%v)", tc.query, tc.exchange, tc.symbol, got[tc.symbol], tc.want, got)
		}
	}
}

// IBM/SPCX answer with a blank reply, which F6 treats as a failed lookup (no
// listing data); those searches are served by the assist table. Others get
// LS's documented no-data reply.
type fakeLSOverseasBlankVerifiedTickerClient struct{}

func (f *fakeLSOverseasBlankVerifiedTickerClient) Call(
	ctx context.Context,
	profile string,
	resourceURL string,
	trCD string,
	body map[string]any,
) ([]byte, map[string]any, error) {
	symbol := ""
	if block, ok := body["g3104InBlock"].(map[string]any); ok {
		symbol, _ = block["symbol"].(string)
	}
	payload := map[string]any{
		"rsp_cd":  "",
		"rsp_msg": "",
	}
	switch symbol {
	case "IBM", "SPCX":
	default:
		payload["rsp_cd"] = "00000"
		payload["rsp_msg"] = "해당자료가 없습니다."
	}
	raw, _ := json.Marshal(payload)
	return raw, payload, nil
}

func (f *fakeLSOverseasBlankVerifiedTickerClient) CallWithContinuation(
	ctx context.Context,
	profile string,
	resourceURL string,
	trCD string,
	body map[string]any,
	continuationKey string,
) ([]byte, map[string]any, error) {
	payload := map[string]any{
		"rsp_cd":         "",
		"rsp_msg":        "",
		"g3190OutBlock1": []any{},
		"g3190OutBlock":  map[string]any{"cts_value": ""},
	}
	raw, _ := json.Marshal(payload)
	return raw, payload, nil
}

// A blank g3104 reply is not a verified ticker: the answer is partial, and IBM
// comes from the assist table only.
func TestLSOverseasBlankProbeReplyIsPartialAndAssistServesIBM(t *testing.T) {
	app := fiber.New()
	store := &lsOverseasSymbolStore{root: t.TempDir(), client: &fakeLSOverseasBlankVerifiedTickerClient{}}
	app.Get("/api/symbols/overseas/search", lsOverseasSymbolSearchHandler(store))
	// A loaded (empty) master, so partial can only come from the probe.
	preloadLSOverseasMaster(t, store, "1")
	req := httptest.NewRequest(http.MethodGet, "/api/symbols/overseas/search?q=IBM&exchange=nyse&limit=5", nil)
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}

	var payload map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	items, ok := payload["items"].([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("items missing: %#v", payload["items"])
	}
	first, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("first item type = %T", items[0])
	}
	if first["symbol"] != "IBM" || first["exchange"] != "NYS" || first["exchange_name"] != "NYSE" || first["english_name"] != "International Business Machines Corp" ||
		first["industry"] != "소프트웨어/인프라" || payload["partial"] != true {
		t.Fatalf("first item = %#v partial=%v", first, payload["partial"])
	}
}

func TestLSOverseasSymbolSearchFindsAssistCatalogByNameAndAlias(t *testing.T) {
	app := fiber.New()
	store := &lsOverseasSymbolStore{root: t.TempDir(), client: &fakeLSOverseasBlankVerifiedTickerClient{}}
	app.Get("/api/symbols/overseas/search", lsOverseasSymbolSearchHandler(store))

	t.Cleanup(func() { waitLSOverseasRefresh(t, store, "0") })
	for _, query := range []string{"SpaceX", "space", "스페이스"} {
		req := httptest.NewRequest(http.MethodGet, "/api/symbols/overseas/search?q="+url.QueryEscape(query)+"&exchange=all&limit=5", nil)
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatalf("request failed for %q: %v", query, err)
		}
		var payload map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			resp.Body.Close()
			t.Fatalf("decode response for %q: %v", query, err)
		}
		resp.Body.Close()
		items, ok := payload["items"].([]any)
		if !ok || len(items) == 0 {
			t.Fatalf("items missing for %q: %#v", query, payload["items"])
		}
		first, ok := items[0].(map[string]any)
		if !ok {
			t.Fatalf("first item type for %q = %T", query, items[0])
		}
		if first["symbol"] != "SPCX" || first["name"] != "스페이스X" || first["exchange"] != "NAS" {
			t.Fatalf("first item for %q = %#v", query, first)
		}
	}

	for _, query := range []string{"SanDisk", "sandisk", "샌디스크"} {
		req := httptest.NewRequest(http.MethodGet, "/api/symbols/overseas/search?q="+url.QueryEscape(query)+"&exchange=all&limit=5", nil)
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatalf("request failed for %q: %v", query, err)
		}
		var payload map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			resp.Body.Close()
			t.Fatalf("decode response for %q: %v", query, err)
		}
		resp.Body.Close()
		items, ok := payload["items"].([]any)
		if !ok || len(items) == 0 {
			t.Fatalf("items missing for %q: %#v", query, payload["items"])
		}
		first, ok := items[0].(map[string]any)
		if !ok {
			t.Fatalf("first item type for %q = %T", query, items[0])
		}
		if first["symbol"] != "SNDK" || first["name"] != "샌디스크" || first["exchange"] != "NAS" {
			t.Fatalf("first item for %q = %#v", query, first)
		}
	}
}

// LS venue per symbol, captured 2026-10-21 through the gateway search probe.
// 38 symbols are g3104 rows in .sol-logs/SW-P8/f3-ls-g3104-live.json. WMT is
// not: that capture kept the assist row (81/NYSE, from_g3104 false). Its value
// comes from the g3190 master (82WMT NAS in US_0 and US_2), the KIS master
// (NAS), and the g3104 row 82 "나스닥" in .sol-logs/SW-P8/f4-wmt-nasdaq-live.json.
var lsG3104Live20261021 = map[string][2]string{
	"AAPL": {"82", "나스닥"}, "AMD": {"82", "나스닥"}, "AMZN": {"82", "나스닥"}, "AVGO": {"82", "나스닥"},
	"BA": {"81", "뉴욕"}, "COST": {"82", "나스닥"}, "CRM": {"81", "뉴욕"}, "DIA": {"81", "아멕스"},
	"DIS": {"81", "뉴욕"}, "GE": {"81", "뉴욕"}, "GOOGL": {"82", "나스닥"}, "HD": {"81", "뉴욕"},
	"IBM": {"81", "뉴욕"}, "INTC": {"82", "나스닥"}, "IWM": {"81", "아멕스"}, "JPM": {"81", "뉴욕"},
	"KO": {"81", "뉴욕"}, "LLY": {"81", "뉴욕"}, "MA": {"81", "뉴욕"}, "MCD": {"81", "뉴욕"},
	"META": {"82", "나스닥"}, "MSFT": {"82", "나스닥"}, "MU": {"82", "나스닥"}, "NFLX": {"82", "나스닥"},
	"NKE": {"81", "뉴욕"}, "NVDA": {"82", "나스닥"}, "ORCL": {"81", "뉴욕"}, "PLTR": {"82", "나스닥"},
	"QQQ": {"82", "나스닥"}, "SNDK": {"82", "나스닥"}, "SOXX": {"82", "나스닥"}, "SPCX": {"82", "나스닥"},
	"SPY": {"81", "아멕스"}, "TSLA": {"82", "나스닥"}, "UBER": {"81", "뉴욕"}, "UNH": {"81", "뉴욕"},
	"V": {"81", "뉴욕"}, "WMT": {"82", "나스닥"}, "XOM": {"81", "뉴욕"},
}

// F3: every assist and default feed row names the venue LS g3104 reports, and
// the probe parser reads LS's Korean venue names the same way.
func TestLSOverseasAssistAndFeedRowsMatchLSVenue(t *testing.T) {
	rows := lsSearchAssistOverseasSymbols()
	for _, row := range rows {
		live, ok := lsG3104Live20261021[row.Symbol]
		if !ok {
			t.Fatalf("%s has no LS capture", row.Symbol)
		}
		want := lsOverseasExchangeFromCodes(live[0], "", live[1])
		if row.Exchange != want || row.ExchCD != live[0] || row.KeySymbol != live[0]+row.Symbol {
			t.Fatalf("%s row=%s/%s/%s LS=%s %s -> %s", row.Symbol, row.Exchange, row.ExchCD, row.KeySymbol, live[0], live[1], want)
		}
	}
	for name, want := range map[string]string{"아멕스": "AMS", "나스닥": "NAS", "뉴욕": "NYS"} {
		if got := lsOverseasExchangeFromCodes("81", "", name); got != want {
			t.Fatalf("%s -> %s want %s", name, got, want)
		}
	}
}

func TestSymbolSearchDispatchesByMarket(t *testing.T) {
	root := t.TempDir()
	fetchedAt := time.Now().UTC().Truncate(time.Second)
	store := &lsOverseasSymbolStore{root: root}
	if err := store.storeDisk("US", "0", []lsOverseasSymbol{{Symbol: "F1US", Exchange: "NYS"}}, fetchedAt); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})
	for _, tc := range []struct {
		path, code, timestamp string
		partial               bool
	}{
		{"/search?market=us&q=F1US", "F1US", fetchedAt.Format(time.RFC3339), false},
		{"/overseas/search?q=F1US", "F1US", fetchedAt.Format(time.RFC3339), false},
		{"/search?q=005930", "005930", "", true},
		{"/search?market=kr&q=207940", "207940", "", true},
	} {
		res, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/symbols"+tc.path, nil))
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Partial   bool                    `json:"partial"`
			Stale     bool                    `json:"stale"`
			FetchedAt string                  `json:"master_fetched_at"`
			Items     []struct{ Code string } `json:"items"`
		}
		err = json.NewDecoder(res.Body).Decode(&body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || body.Partial != tc.partial || body.Stale ||
			body.FetchedAt != tc.timestamp || len(body.Items) != 1 || body.Items[0].Code != tc.code {
			t.Fatalf("%s status=%d body=%+v err=%v", tc.path, res.StatusCode, body, err)
		}
	}
}
