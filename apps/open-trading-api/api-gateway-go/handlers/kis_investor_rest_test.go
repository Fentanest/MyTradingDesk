package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gofiber/fiber/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// These request expectations come from workbook query rows, independently of
// the production builder. 0432's contradictory sample is corrected to its
// normative rule: stock code OR market code, never both.
func TestP3H1TenRESTBoxesOfficialTuplesAndCache(t *testing.T) {
	fixtures := map[string]json.RawMessage{}
	raw, err := os.ReadFile("testdata/p3h1-rest-official.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, path, tr string
		query          map[string]string
	}{
		{"foreign-estimate", "frgnmem-trade-estimate", "FHKST644100C0", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_COND_SCR_DIV_CODE": "16441", "FID_INPUT_ISCD": "1001", "FID_RANK_SORT_CLS_CODE": "0", "FID_RANK_SORT_CLS_CODE_2": "0"}},
		{"member-ticks", "frgnmem-trade-trend", "FHPST04320000", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_COND_SCR_DIV_CODE": "20432", "FID_INPUT_ISCD": "005930", "FID_INPUT_ISCD_2": "99999", "FID_MRKT_CLS_CODE": "", "FID_VOL_CNT": ""}},
		{"member-daily", "inquire-member-daily", "FHPST04540000", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_INPUT_ISCD": "005930", "FID_INPUT_ISCD_2": "00003", "FID_INPUT_DATE_1": "20261001", "FID_INPUT_DATE_2": "20261002", "FID_SCTN_CLS_CODE": ""}},
		{"program-time", "comp-program-trade-today", "FHPPG04600101", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_MRKT_CLS_CODE": "K", "FID_SCTN_CLS_CODE": "", "FID_INPUT_ISCD": "", "FID_COND_MRKT_DIV_CODE1": "", "FID_INPUT_HOUR_1": ""}},
		{"program-daily", "comp-program-trade-daily", "FHPPG04600001", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_MRKT_CLS_CODE": "K", "FID_INPUT_DATE_1": "20261001", "FID_INPUT_DATE_2": ""}},
		{"program-investors", "investor-program-trade-today", "HHPPG046600C1", map[string]string{"EXCH_DIV_CLS_CODE": "J", "MRKT_DIV_CLS_CODE": "1"}},
		{"stock-program-ticks", "program-trade-by-stock", "FHPPG04650101", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_INPUT_ISCD": "005930"}},
		{"stock-program-daily", "program-trade-by-stock-daily", "FHPPG04650201", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_INPUT_ISCD": "005930", "FID_INPUT_DATE_1": "20261001"}},
		{"short-top", "short-sale", "FHPST04820000", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_APLY_RANG_VOL": "", "FID_COND_SCR_DIV_CODE": "20482", "FID_INPUT_ISCD": "0001", "FID_PERIOD_DIV_CODE": "D", "FID_INPUT_CNT_1": "0", "FID_TRGT_EXLS_CLS_CODE": "", "FID_TRGT_CLS_CODE": "", "FID_APLY_RANG_PRC_1": "", "FID_APLY_RANG_PRC_2": ""}},
		{"trade-partition", "tradprt-byamt", "FHKST111900C0", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_COND_SCR_DIV_CODE": "11119", "FID_INPUT_ISCD": "005930"}},
	}
	marketDataCache.mu.Lock()
	marketDataCache.items = map[string]marketCacheEntry{}
	marketDataCache.mu.Unlock()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/oauth2/tokenP" {
					fmt.Fprintf(w, `{"access_token":"FIXTURE","access_token_token_expired":%q}`, time.Now().In(kisInvestorKST()).Add(time.Hour).Format("2006-01-02 15:04:05"))
					return
				}
				calls++
				wantPath := "/uapi/domestic-stock/v1/quotations/" + tc.path
				if tc.name == "short-top" {
					wantPath = "/uapi/domestic-stock/v1/ranking/short-sale"
				}
				got := map[string]string{}
				for k, values := range r.URL.Query() {
					got[k] = values[0]
				}
				if r.URL.Path != wantPath || r.Header.Get("tr_id") != tc.tr || !reflect.DeepEqual(got, tc.query) || r.Header.Get("tr_cont") != "" {
					t.Errorf("unexpected tuple path=%s tr=%s query=%v cont=%s", r.URL.Path, r.Header.Get("tr_id"), got, r.Header.Get("tr_cont"))
				}
				w.Header().Set("tr_cont", "M") // Must not trigger a second broker call.
				w.Write(fixtures[tc.tr])
			}))
			defer server.Close()
			app := fiber.New()
			RegisterMarket(app.Group("/api/domestic-stock/quote"), fixtureKISInvestorDeps(server.URL, t.TempDir()))
			for i := 0; i < 2; i++ {
				resp, err := app.Test(httptest.NewRequest("GET", "/api/domestic-stock/quote/investor-rest/"+tc.name+"?code=005930&exchange=J&market=kospi&member=00003&from=20261001&to=20261002", nil), testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				var envelope struct {
					Data struct {
						Available  bool             `json:"available"`
						Rows       []map[string]any `json:"rows"`
						Pagination string           `json:"pagination"`
						Note       string           `json:"note"`
					} `json:"data"`
				}
				err = json.NewDecoder(resp.Body).Decode(&envelope)
				resp.Body.Close()
				if err != nil || resp.StatusCode != 200 || !envelope.Data.Available || len(envelope.Data.Rows) != 1 || envelope.Data.Pagination != "not_supported" {
					t.Fatalf("bad box: %v %#v status %d", err, envelope, resp.StatusCode)
				}
				if !strings.Contains(envelope.Data.Note, "원문 수량·단위 미확인") || !strings.Contains(envelope.Data.Note, "금액 단위: 공식 시트 미기재(환산 안 함)") {
					t.Fatalf("undocumented units must remain unknown: %s", envelope.Data.Note)
				}
			}
			if calls != 1 {
				t.Fatalf("broker calls=%d, expected one cached call", calls)
			}
		})
	}
}

// Astra B1: actual failure-cache expiry must cover the +31s counterexample,
// without sleeping or calling a broker. Successes use the same store path.
func TestP3H1F1RESTCacheContract(t *testing.T) {
	at := time.Now()
	query, err := kisRestQuery("foreign-estimate", "", "J", "kospi", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(query)
	key := marketCacheKey("kis-investor-rest", "foreign-estimate", kisInvestorDate(at), string(encoded))
	kisRestMu.Lock()
	defer kisRestMu.Unlock()
	marketDataCache.mu.Lock()
	delete(marketDataCache.items, key)
	marketDataCache.mu.Unlock()
	defer func() {
		marketDataCache.mu.Lock()
		delete(marketDataCache.items, key)
		marketDataCache.mu.Unlock()
	}()
	started := time.Now()
	payload := fetchKISRestBoxLocked(nil, context.Background(), "foreign-estimate", query, at)
	finished := time.Now()
	marketDataCache.mu.RLock()
	entry, ok := marketDataCache.items[key]
	marketDataCache.mu.RUnlock()
	t.Logf("actual expiry offset=%s; available=%v; reason=%v", entry.expiresAt.Sub(started), payload["available"], payload["unavailable_reason"])
	if !ok || entry.expiresAt.Before(started.Add(60*time.Second)) || entry.expiresAt.After(finished.Add(60*time.Second)) || !entry.staleUntil.Equal(entry.expiresAt) {
		t.Fatalf("H2 requires exactly 60s cache; expiry=%s stale=%s", entry.expiresAt.Sub(started), entry.staleUntil.Sub(started))
	}
}
func TestP3H1Legacy0403IsPreservedAndAxesAreExact(t *testing.T) {
	d := fixtureKISInvestorDeps("", t.TempDir())
	r := NewKISInvestorRecorder(d)
	legacy := filepath.Join(r.root, "kospi", "20261005.json")
	os.MkdirAll(filepath.Dir(legacy), 0755)
	old := []byte(`{"version":1,"rows":[{"time":"090000"}]}`)
	os.WriteFile(legacy, old, 0644)
	if _, ok := r.loadLocked("kospi", "20261005"); ok {
		t.Fatal("legacy must never become new baseline")
	}
	server := newKISInvestorFixtureServer(t)
	defer server.Close()
	r.deps = fixtureKISInvestorDeps(server.URL, d.DataRoot)
	if err := r.recordMarketLocked(context.Background(), "kospi", time.Date(2026, 10, 5, 10, 1, 0, 0, kisInvestorKST())); err != nil {
		t.Fatal(err)
	}
	file, ok := r.loadLocked("kospi", "20261005")
	if !ok || len(file.Rows) != 1 || file.Rows[0].Time != "100100" {
		t.Fatal("only corrected observations may be shown")
	}
	preserved, _ := os.ReadFile(legacy)
	if !reflect.DeepEqual(old, preserved) {
		t.Fatal("legacy changed")
	}
	for _, market := range []string{"kospi", "kosdaq"} {
		axis := kisInvestorMarkets[market]
		if !validKISInvestorQuery(kisInvestorMarketPath, kisInvestorMarketTRID, map[string]string{"FID_INPUT_ISCD": axis[0], "FID_INPUT_ISCD_2": axis[1]}) {
			t.Fatal("corrected tuple denied")
		}
	}
	if validKISInvestorQuery(kisInvestorMarketPath, kisInvestorMarketTRID, map[string]string{"FID_INPUT_ISCD": "999", "FID_INPUT_ISCD_2": "S001"}) {
		t.Fatal("stock futures admitted as equity market")
	}
	app := fiber.New()
	app.Get("/trend", marketInvestorTimeTrend(d))
	// U20: no LS t1602 fallback — axes outside KIS 0403 (KRX kospi/kosdaq today value) are rejected.
	for _, query := range []string{"exchange=N", "exchange=U", "day=prev", "unit=volume", "market=kospi200"} {
		resp, _ := app.Test(httptest.NewRequest("GET", "/trend?"+query, nil), testWaitLimitMS(t))
		resp.Body.Close()
		if resp.StatusCode != fiber.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400", query, resp.StatusCode)
		}
	}
}
func TestP3H1ProgramRecorderRetainsDayExchangeMarketAndBlankReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"FIXTURE","access_token_token_expired":%q}`, time.Now().In(kisInvestorKST()).Add(time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		if r.Header.Get("tr_id") != "HHPPG046600C1" {
			t.Error("recorder must only call 0466")
		}
		w.Write([]byte(`{"rt_cd":"0","output1":[{"invr_cls_code":"9000","invr_cls_name":"외국인","all_ntby_qty":"-12"}]}`))
	}))
	defer server.Close()
	d := fixtureKISInvestorDeps(server.URL, t.TempDir())
	at := time.Date(2026, 10, 5, 10, 1, 0, 0, kisInvestorKST())
	NewKISInvestorRecorder(d).recordProgramOnce(at) // actual periodic-recording wiring
	q, err := kisRestQuery("program-investors", "", "NX", "kosdaq", "", "", "")
	if err != nil || q["EXCH_DIV_CLS_CODE"] != "NX" || q["MRKT_DIV_CLS_CODE"] != "4" {
		t.Fatal(q, err)
	}
	rows := []map[string]any{{"invr_cls_code": "9000", "invr_cls_name": "외국인", "all_ntby_qty": "-12"}}
	if err = recordKISProgramSample(d, q, rows, at); err != nil {
		t.Fatal(err)
	}
	at = at.Add(time.Minute)
	if err = recordKISProgramSample(d, q, rows, at); err != nil {
		t.Fatal(err)
	}
	samples, reason := loadKISProgramSeries(&Deps{DataRoot: d.DataRoot}, "NX", "kosdaq", at)
	if len(samples) != 2 || reason != "" || samples[0].Time != "10:01" {
		t.Fatal(samples, reason)
	}
	for _, axis := range [][2]string{{"J", "kosdaq"}, {"NX", "kospi"}} {
		s, _ := loadKISProgramSeries(d, axis[0], axis[1], at)
		if len(s) != 1 {
			t.Fatal("cross-axis series must retain only its own periodic sample")
		}
	}
	if s, _ := loadKISProgramSeries(d, "NX", "kosdaq", at.AddDate(0, 0, 1)); len(s) != 0 {
		t.Fatal("previous day leaked")
	}
	rows[0]["all_ntby_qty"] = ""
	if recordKISProgramSample(d, q, rows, at.Add(time.Minute)) == nil {
		t.Fatal("blank quantity must not create zero")
	}
	if _, err = kisRestQuery("member-daily", "005930", "J", "kospi", "", "", ""); err == nil {
		t.Fatal("must not guess member")
	}
	if _, err = kisRestQuery("foreign-estimate", "", "NX", "kospi", "", "", ""); err == nil {
		t.Fatal("must not downgrade NX to J")
	}
}
