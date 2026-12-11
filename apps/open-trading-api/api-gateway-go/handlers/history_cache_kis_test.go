package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
)

func TestHistoryCacheKISExactSourceAxesAndAdjustment(t *testing.T) {
	type brokerCall struct {
		method, path, tr string
		query            url.Values
	}
	calls := make(chan brokerCall, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		query := r.URL.Query()
		calls <- brokerCall{r.Method, r.URL.Path, r.Header.Get("tr_id"), query}
		if query.Get("FID_INPUT_ISCD") == "2001" {
			if query.Get("FID_INPUT_HOUR_1") == "3600" {
				http.Error(w, "fixture upstream failure", http.StatusInternalServerError)
				return
			}
			fmt.Fprint(w, `{"rt_cd":"1","msg1":"fixture KIS error"}`)
			return
		}
		fmt.Fprint(w, `{"rt_cd":"0","output2":[]}`)
	}))
	defer server.Close()
	app := fiber.New()
	owner := auth.NewManagerWithTokenCache(&config.Config{MyApp: "p3a-fixture", MySec: "fixture", ProdUrl: server.URL}, t.TempDir()+"/tokens")
	RegisterWTSHistory(app.Group("/internal/candle-ingestion"), &Deps{KIS: kis.NewClient(owner)})
	fetch := func(symbol, axis, period, adjusted string) (*http.Response, []byte) {
		t.Helper()
		uri := fmt.Sprintf("/internal/candle-ingestion/history-cache/%s?axis=%s&period=%s&adjusted=%s&from=20261002&to=20261002", symbol, axis, period, adjusted)
		r, err := app.Test(httptest.NewRequest(http.MethodGet, uri, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		return r, body
	}
	oneCall := func() brokerCall {
		t.Helper()
		if len(calls) != 1 {
			t.Fatalf("KIS chart calls=%d, want 1", len(calls))
		}
		return <-calls
	}
	checkIndexMinute := func(call brokerCall, symbol, interval string) {
		t.Helper()
		if call.method != http.MethodGet || call.path != historyIndexMinutePath || call.tr != "FHKUP03500200" ||
			call.query.Get("FID_INPUT_ISCD") != symbol || call.query.Get("FID_COND_MRKT_DIV_CODE") != "U" ||
			call.query.Get("FID_INPUT_HOUR_1") != interval || call.query.Get("FID_ETC_CLS_CODE") != "1" ||
			call.query.Get("FID_PW_DATA_INCU_YN") != "Y" {
			t.Fatalf("unexpected KIS index minute call for %s at %ss: %+v", symbol, interval, call)
		}
	}
	for _, test := range []struct{ symbol, axis, period, adjusted, tr, wantAxis, interval string }{
		{"005930", "J", "D", "true", domesticEquityChartTR, "J", ""},
		{"005930", "NX", "D", "false", domesticEquityChartTR, "NX", ""},
		{"005930", "UN", "1m", "false", domesticMinuteChartTR, "UN", ""},
		{"0001", "J", "W", "true", "FHKUP03500100", "U", ""},
		{"1001", "J", "1m", "true", "FHKUP03500200", "U", "60"},
		{"0001", "J", "1m", "true", "FHKUP03500200", "U", "60"},
		{"0001", "J", "5m", "true", "FHKUP03500200", "U", "300"},
		{"0001", "J", "10m", "true", "FHKUP03500200", "U", "600"},
		{"0001", "J", "60m", "true", "FHKUP03500200", "U", "3600"},
	} {
		r, body := fetch(test.symbol, test.axis, test.period, test.adjusted)
		if r.StatusCode != http.StatusOK || string(body) != `{"output2":[],"rt_cd":"0"}` ||
			r.Header.Get("X-MTD-History-Priority") != "prod_collection_share" {
			t.Fatalf("%s %s: status=%d body=%s", test.symbol, test.period, r.StatusCode, body)
		}
		call := oneCall()
		if call.tr != test.tr || call.query.Get("FID_COND_MRKT_DIV_CODE") != test.wantAxis {
			t.Fatalf("unexpected KIS call: %+v", call)
		}
		fakeTick := call.query["FID_FAKE_TICK_INCU_YN"]
		if test.tr == domesticMinuteChartTR && (len(fakeTick) != 1 || fakeTick[0] != "") {
			t.Fatalf("KIS spec: FID_FAKE_TICK_INCU_YN must be sent blank, got %q", fakeTick)
		}
		if test.interval != "" {
			checkIndexMinute(call, test.symbol, test.interval)
		}
		if test.symbol == "005930" && test.period == "D" && call.query.Get("FID_ORG_ADJ_PRC") != map[string]string{"true": "0", "false": "1"}[test.adjusted] {
			t.Fatal("adjustment lost")
		}
	}
	for _, test := range []struct{ axis, period string }{
		{"NX", "D"}, {"J", "3m"}, {"J", "15m"}, {"J", "30m"}, {"J", "120m"}, {"J", "240m"},
	} {
		r, body := fetch("0001", test.axis, test.period, "true")
		var failure httpErrorEnvelope
		if r.StatusCode != http.StatusBadRequest || len(calls) != 0 ||
			json.Unmarshal(body, &failure) != nil || failure.Message != "invalid history-cache coordinate" {
			t.Fatalf("invalid index axis=%s period=%s: status=%d calls=%d body=%s", test.axis, test.period, r.StatusCode, len(calls), body)
		}
	}
	for _, test := range []struct{ period, interval string }{{"10m", "600"}, {"60m", "3600"}} {
		r, body := fetch("2001", "J", test.period, "true")
		var failure httpErrorEnvelope
		if r.StatusCode != http.StatusServiceUnavailable ||
			json.Unmarshal(body, &failure) != nil || failure.Message != "KIS history query failed" {
			t.Fatalf("KIS failure for %s: status=%d body=%s", test.period, r.StatusCode, body)
		}
		checkIndexMinute(oneCall(), "2001", test.interval)
	}
}

func TestFetchStoreMinuteKeepsCorePeriodBarsAndDisplay(t *testing.T) {
	for _, test := range []struct {
		period       string
		hour, minute int
		state        string
		finality     string
	}{
		{"10m", 10, 10, "Closed", "final"},
		{"120m", 8, 0, "Closed", "final"},
		{"240m", 8, 0, "Forming", "forming"},
	} {
		t.Run(test.period, func(t *testing.T) {
			ts := time.Date(2026, 10, 21, test.hour, test.minute, 0, 0, kstZone).Unix()
			display := json.RawMessage(fmt.Sprintf(`{"minutes":[{"candle":{"ts":%d,"open":70000,"high":71000,"low":69000,"close":70500,"volume":37},"session":"regular","trading_date":"2026-10-21","finality":%q}],"sessions":[],"api_authority_before":%d}`, ts, test.finality, p3cPinnedNow.Unix()))
			continuity := []chartCacheContinuity{{Ts: ts, State: "healthy"}}
			wantKey := chartCacheKey{Market: "kr", Axis: "UN", Symbol: "005930", Timeframe: test.period, Session: "UN"}
			asOf := p3cPinnedNow.UTC().Format(time.RFC3339)
			day := "2026-10-21"
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in chartSeriesRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
					http.Error(w, "invalid chart request", http.StatusBadRequest)
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" || in.Key != wantKey ||
					in.From != day || in.To != day || in.AsOf != asOf {
					t.Errorf("Core period request changed: %s %s %+v, want key=%+v", r.Method, r.URL.Path, in, wantKey)
				}
				out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true,
					Bars: []chartCacheBar{p3cBar(ts, 37, test.state)}, MinuteDisplay: display, Continuity: continuity}
				if err := json.NewEncoder(w).Encode(out); err != nil {
					t.Error(err)
				}
			}))
			defer core.Close()

			bars, failure, facts := fetchStoreMinuteCandlesContext(context.Background(), p3cPinnedDeps(core.URL), "005930", "unified", test.period, 10, "20261021", "20261021")
			wantBars := []minuteOutCandle{{Ts: ts, O: 70000, H: 71000, L: 69000, C: 70500, V: 37,
				Finality: test.finality, CaptureCoverage: "complete", Source: "KIS"}}
			if failure != "" || !reflect.DeepEqual(bars, wantBars) {
				t.Fatalf("Core bars changed: got %+v want %+v failure=%q", bars, wantBars, failure)
			}
			if string(facts.MinuteDisplay) != string(display) || facts.TodayContext["trading_date"] != day ||
				facts.TodayContext["as_of"] != asOf || !reflect.DeepEqual(facts.TodayContext["continuity"], continuity) {
				t.Fatalf("Core display or today context changed: display=%s today=%+v", facts.MinuteDisplay, facts.TodayContext)
			}
		})
	}
}

// A background-class page must not jump ahead of foreground chart pages that
// queued after it. The header is the only difference between the two requests.
func TestHistoryCacheKISBackgroundHeaderYieldsToForeground(t *testing.T) {
	arrivals := make(chan string, 8)
	releaseFirst := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		symbol := r.URL.Query().Get("FID_INPUT_ISCD")
		arrivals <- symbol
		if symbol == "035420" {
			<-releaseFirst
		}
		fmt.Fprint(w, `{"rt_cd":"0","output2":[]}`)
	}))
	defer server.Close()

	app := fiber.New()
	owner := auth.NewManagerWithTokenCache(&config.Config{MyApp: "priority-fixture", MySec: "fixture", ProdUrl: server.URL}, t.TempDir()+"/tokens")
	RegisterWTSHistory(app.Group("/internal/candle-ingestion"), &Deps{KIS: kis.NewClient(owner)})

	results := make(chan int, 3)
	fetch := func(symbol, class string) {
		uri := fmt.Sprintf("/internal/candle-ingestion/history-cache/%s?axis=J&period=D&adjusted=false&from=20261002&to=20261002", symbol)
		request := httptest.NewRequest(http.MethodGet, uri, nil)
		if class != "" {
			request.Header.Set("X-MTD-History-Class", class)
		}
		response, err := app.Test(request, testWaitLimitMS(t))
		if err != nil {
			results <- 0
			return
		}
		defer response.Body.Close()
		results <- response.StatusCode
	}

	go fetch("035420", "") // foreground holder blocks the single lease
	if first := <-arrivals; first != "035420" {
		t.Fatalf("first physical request = %s", first)
	}
	go fetch("005930", "background") // queued first, but background
	time.Sleep(100 * time.Millisecond)
	go fetch("000660", "") // queued later, foreground
	time.Sleep(100 * time.Millisecond)
	close(releaseFirst)

	if next := <-arrivals; next != "000660" {
		t.Fatalf("next physical request = %s, want foreground 000660", next)
	}
	if next := <-arrivals; next != "005930" {
		t.Fatalf("last physical request = %s, want background 005930", next)
	}
	for index := 0; index < 3; index++ {
		if status := <-results; status != http.StatusOK {
			t.Fatalf("request %d status = %d", index, status)
		}
	}
}
