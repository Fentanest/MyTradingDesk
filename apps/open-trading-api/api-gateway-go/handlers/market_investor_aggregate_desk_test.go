package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBuildInvestorAggregate0440RowsFromOfficialKISFixture(t *testing.T) {
	t.Parallel()

	items := []any{
		map[string]any{
			"mksc_shrn_iscd":        "005930",
			"hts_kor_isnm":          "삼성전자",
			"ntby_qty":              "2200",
			"stck_prpr":             "71000",
			"prdy_vrss_sign":        "2",
			"prdy_vrss":             "500",
			"prdy_ctrt":             "0.71",
			"acml_vol":              "12345678",
			"frgn_ntby_qty":         "1200",
			"orgn_ntby_qty":         "800",
			"ivtr_ntby_qty":         "300",
			"bank_ntby_qty":         "20",
			"insu_ntby_qty":         "30",
			"mrbn_ntby_qty":         "10",
			"fund_ntby_qty":         "90",
			"etc_orgt_ntby_vol":     "50",
			"etc_corp_ntby_vol":     "150",
			"frgn_ntby_tr_pbmn":     "1200",
			"orgn_ntby_tr_pbmn":     "800",
			"ivtr_ntby_tr_pbmn":     "300",
			"bank_ntby_tr_pbmn":     "20",
			"insu_ntby_tr_pbmn":     "30",
			"mrbn_ntby_tr_pbmn":     "10",
			"fund_ntby_tr_pbmn":     "90",
			"etc_orgt_ntby_tr_pbmn": "50",
			"etc_corp_ntby_tr_pbmn": "150",
		},
	}

	qtyRows := buildInvestorAggregate0440Rows(items, "qty")
	if len(qtyRows) != 1 || qtyRows[0]["code"] != "005930" || qtyRows[0]["rank"] != 1 {
		t.Fatalf("unexpected official quantity rows: %#v", qtyRows)
	}
	if qtyRows[0]["net_value"] != int64(2200) || qtyRows[0]["insurance_other_finance_value"] != int64(40) {
		t.Fatalf("unexpected quantity mapping: %#v", qtyRows[0])
	}
	amountRows := buildInvestorAggregate0440Rows(items, "amount")
	if amountRows[0]["net_value"] != int64(2200)*1_000_000 {
		t.Fatalf("unexpected amount mapping: %#v", amountRows[0])
	}
}

func TestBuildInvestorAggregate0441PayloadSupportsNetRankingButNotGrossValues(t *testing.T) {
	t.Parallel()

	rows := buildInvestorAggregate0441Rows([]any{map[string]any{
		"mksc_shrn_iscd": "005930", "hts_kor_isnm": "삼성전자",
		"orgn_ntby_qty": "1234", "orgn_ntby_tr_pbmn": "-88", "acml_vol": "999", "stck_prpr": "71000",
		"prdy_vrss_sign": "5", "prdy_vrss": "100", "prdy_ctrt": "0.14",
	}})
	if rows[0]["net_qty"] != int64(1234) || rows[0]["net_amount"] != int64(-88)*1_000_000 {
		t.Fatalf("0441 row must carry both net quantity and net amount, got %#v", rows[0])
	}
	payload := buildInvestorAggregate0441Payload(
		"KOSPI",
		"qty",
		rows,
		rows,
		nil,
		nil,
	)

	if payload["available"] != true || payload["unsupported"] != false {
		t.Fatalf("expected supported net-ranking contract, got %#v", payload)
	}
	if payload["absolute_values_available"] != false || payload["absolute_values_unsupported"] != true {
		t.Fatalf("absolute quantities must stay empty, got %#v", payload)
	}
	if payload["absolute_values_unsupported_reason"] != "gross_buy_sell_not_in_official_response" {
		t.Fatalf("expected typed unsupported reason, got %#v", payload)
	}
	if !strings.Contains(payload["note"].(string), "0441 전용 공개 TR은 없습니다") {
		t.Fatalf("expected official single-TR explanation, got %#v", payload["note"])
	}
}

func TestInvestorAggregateOfficialQueryAllowlistIsExact(t *testing.T) {
	t.Parallel()
	query := investorAggregateKISQuery("KOSPI200", "amount", "sell", "2")
	if !validKISInvestorQuery(kisInvestorAggregatePath, kisInvestorAggregateTRID, query) {
		t.Fatal("official 0440 query must be allowed")
	}
	for _, mutate := range []func(map[string]string){
		func(q map[string]string) { q["FID_COND_MRKT_DIV_CODE"] = "J" },
		func(q map[string]string) { q["FID_INPUT_ISCD"] = "9999" },
		func(q map[string]string) { q["FID_ETC_CLS_CODE"] = "1" },
		func(q map[string]string) { q["extra"] = "1" },
	} {
		candidate := investorAggregateKISQuery("KOSPI200", "amount", "sell", "2")
		mutate(candidate)
		if validKISInvestorQuery(kisInvestorAggregatePath, kisInvestorAggregateTRID, candidate) {
			t.Fatalf("widened 0440 query was allowed: %#v", candidate)
		}
	}
}

func TestInvestorAggregateCacheCoalescesSameFullQuery(t *testing.T) {
	resetInvestorAggregateKISCacheForTest()
	resetInvestorFlowRateLimiterForTest()
	var aggregateCalls atomic.Int32
	expires := time.Now().In(kstZone).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/tokenP":
			_, _ = fmt.Fprintf(w, `{"access_token":"FIXTURE","access_token_token_expired":%q}`, expires)
		case kisInvestorAggregatePath:
			aggregateCalls.Add(1)
			_, _ = w.Write([]byte(`{"rt_cd":"0","output":[{"mksc_shrn_iscd":"005930","hts_kor_isnm":"삼성전자","orgn_ntby_qty":"123"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	deps := fixtureKISInvestorDeps(server.URL, t.TempDir())
	query := investorAggregateKISQuery("KOSPI", "qty", "buy", "2")

	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			payload, stale, _, err := fetchCachedInvestorAggregateKIS(deps, context.Background(), query)
			if err != nil {
				errCh <- err
				return
			}
			if stale || len(asArray(payload["output"])) != 1 {
				errCh <- fmt.Errorf("unexpected cached payload stale=%v payload=%#v", stale, payload)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if got := aggregateCalls.Load(); got != 1 {
		t.Fatalf("concurrent cold miss made %d broker calls, want 1", got)
	}
	// A button-triggered refresh is the same GET/query and must stay behind cache.
	if _, _, _, err := fetchCachedInvestorAggregateKIS(deps, context.Background(), query); err != nil {
		t.Fatal(err)
	}
	if got := aggregateCalls.Load(); got != 1 {
		t.Fatalf("same-query manual refresh bypassed cache: %d calls", got)
	}
}

func TestInvestorAggregateCacheServesStaleDuringFailureBackoff(t *testing.T) {
	resetInvestorAggregateKISCacheForTest()
	query := investorAggregateKISQuery("KOSPI", "qty", "buy", "0")
	key := investorAggregateKISQueryKey(query)
	now := time.Now()
	investorAggregateKISCache.mu.Lock()
	investorAggregateKISCache.items[key] = investorAggregateKISCacheEntry{
		body:        []byte(`{"rt_cd":"0","output":[]}`),
		expiresAt:   now.Add(-time.Minute),
		staleUntil:  now.Add(time.Hour),
		retryAfter:  now.Add(time.Minute),
		lastFailure: "fixture failure",
	}
	investorAggregateKISCache.mu.Unlock()

	_, stale, reason, err := fetchCachedInvestorAggregateKIS(nil, context.Background(), query)
	if err != nil || !stale || reason != "fixture failure" {
		t.Fatalf("stale/backoff contract failed stale=%v reason=%q err=%v", stale, reason, err)
	}
}

func TestInvestorAggregateRefreshWindowsUseKST(t *testing.T) {
	t.Parallel()
	kst := kstZone
	for _, tc := range []struct {
		name string
		at   time.Time
		etc  string
		want time.Time
	}{
		{"foreign first", time.Date(2026, 9, 2, 9, 0, 0, 0, kst), "0", time.Date(2026, 9, 2, 9, 40, 0, 0, kst)},
		{"institution first", time.Date(2026, 9, 2, 9, 0, 0, 0, kst), "2", time.Date(2026, 9, 2, 10, 10, 0, 0, kst)},
		{"next session", time.Date(2026, 9, 2, 15, 0, 0, 0, kst), "2", time.Date(2026, 9, 3, 10, 10, 0, 0, kst)},
		{"same instant UTC", time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC), "0", time.Date(2026, 9, 2, 9, 40, 0, 0, kst)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := investorAggregateNextRefresh(tc.at, tc.etc); !got.Equal(tc.want) {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}

func resetInvestorAggregateKISCacheForTest() {
	investorAggregateKISCache.mu.Lock()
	investorAggregateKISCache.items = map[string]investorAggregateKISCacheEntry{}
	investorAggregateKISCache.inflight = map[string]*investorAggregateKISFlight{}
	investorAggregateKISCache.mu.Unlock()
}

// SW-P16-F1 INV-03: 금액 전환 때 기관 상위표도 금액 단위로 바뀐다(수량 고정 회귀 금지).
func TestInvestorAggregate0441PayloadFollowsMetric(t *testing.T) {
	t.Parallel()
	amount := buildInvestorAggregate0441Payload("KOSPI", "amount", nil, nil, nil, nil)
	if amount["metric"] != "amount" || amount["unit_label"] != "억원" {
		t.Fatalf("amount view must label 0441 in 억원, got metric=%v unit=%v", amount["metric"], amount["unit_label"])
	}
	qty := buildInvestorAggregate0441Payload("KOSPI", "qty", nil, nil, nil, nil)
	if qty["metric"] != "qty" || qty["unit_label"] != "만주" {
		t.Fatalf("qty view must stay 만주, got metric=%v unit=%v", qty["metric"], qty["unit_label"])
	}
	if q := investorAggregateKISQuery("KOSPI", "amount", "buy", "2"); q["FID_DIV_CLS_CODE"] != "1" {
		t.Fatalf("0441 amount ranking must request FID_DIV_CLS_CODE=1, got %#v", q)
	}
}

// SW-P16-F3: 매도 쪽만 실패하면 그 표만 실패로 표시하고 rows 는 null 이 아닌 빈 목록이다.
func TestInvestorAggregate0441PartialFailureMarksOnlyFailedTable(t *testing.T) {
	t.Parallel()
	rows := buildInvestorAggregate0441Rows([]any{map[string]any{"mksc_shrn_iscd": "316140", "orgn_ntby_qty": "236000"}})
	payload := buildInvestorAggregate0441Payload("KOSPI", "qty", rows, nil, nil, errors.New("KIS 0440 refresh backoff"))
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Available bool `json:"available"`
		BuyTop    struct {
			Available bool              `json:"available"`
			Rows      []json.RawMessage `json:"rows"`
		} `json:"buy_top"`
		SellTop struct {
			Available bool               `json:"available"`
			Rows      *[]json.RawMessage `json:"rows"`
		} `json:"sell_top"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Available || !decoded.BuyTop.Available || len(decoded.BuyTop.Rows) != 1 {
		t.Fatalf("successful buy table must stay available with its row: %s", encoded)
	}
	if decoded.SellTop.Available || decoded.SellTop.Rows == nil || len(*decoded.SellTop.Rows) != 0 {
		t.Fatalf("failed sell table must be marked unavailable with an empty (non-null) row list: %s", encoded)
	}
}

// SW-P16-F3: 응답에 없는 금액·수량은 null — 실제 0 과 구분한다.
func TestInvestorAggregateMissingValuesStayNull(t *testing.T) {
	t.Parallel()
	missing := buildInvestorAggregate0441Rows([]any{map[string]any{"mksc_shrn_iscd": "005930", "orgn_ntby_qty": "-1301000"}})
	if missing[0]["net_amount"] != nil || missing[0]["current_price"] != nil || missing[0]["change_pct"] != nil {
		t.Fatalf("missing fields must be nil, got %#v", missing[0])
	}
	zero := buildInvestorAggregate0441Rows([]any{map[string]any{"mksc_shrn_iscd": "005930", "orgn_ntby_tr_pbmn": "0", "stck_prpr": "209000"}})
	if zero[0]["net_amount"] != int64(0) || zero[0]["current_price"] != int64(209000) {
		t.Fatalf("reported zero must stay 0, got %#v", zero[0])
	}
	partialAmount := buildInvestorAggregate0440Rows([]any{map[string]any{
		"mksc_shrn_iscd": "005440", "frgn_ntby_tr_pbmn": "-10", "orgn_ntby_tr_pbmn": "1", "etc_corp_ntby_tr_pbmn": "20",
	}}, "amount")
	if partialAmount[0]["net_value"] != nil || partialAmount[0]["national_local_value"] != nil {
		t.Fatalf("a total with a missing part must be nil, got %#v", partialAmount[0])
	}
}
