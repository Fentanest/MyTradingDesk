package handlers

// WTS #7 (CM-06) K3 B3-c: 미장 분봉의 폐지된 단일 세션 토큰을 K2-5 시간순 한
// 줄로 정규화하고, 직접 조회한 확정 N분봉이 1분 피드 집계로 덮이지 않게 한다.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func TestUSMinuteSessionTokenCollapsesRetiredSingleSessionTokens(t *testing.T) {
	for raw, want := range map[string]string{
		"pre":         "all",
		"premarket":   "all",
		" PRE ":       "all",
		"regular":     "all",
		"after":       "all",
		"aftermarket": "all",
		"daytime":     "daytime",
		"day":         "daytime",
	} {
		if got, ok := normalizeUSMinuteSessionToken(raw); !ok || got != want {
			t.Fatalf("normalizeUSMinuteSessionToken(%q) = %q,%v want %q,true", raw, got, ok, want)
		}
	}
	// 빈 값·all·미상·closed 는 단일 세션 축이 없다 — 호출부 폴백(빈 세션은 응답
	// session "" 유지, N-f)을 그대로 쓴다.
	for _, raw := range []string{"", " ", "all", "nonsense", "closed"} {
		if got, ok := normalizeUSMinuteSessionToken(raw); ok || got != "" {
			t.Fatalf("normalizeUSMinuteSessionToken(%q) = %q,%v want \"\",false", raw, got, ok)
		}
	}
}

type k3CoreCapture struct {
	mu    sync.Mutex
	keys  []chartCacheKey
	calls int32
}

func (c *k3CoreCapture) add(key chartCacheKey) {
	c.mu.Lock()
	c.keys = append(c.keys, key)
	c.mu.Unlock()
	atomic.AddInt32(&c.calls, 1)
}

func (c *k3CoreCapture) snapshot() ([]chartCacheKey, int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]chartCacheKey(nil), c.keys...), atomic.LoadInt32(&c.calls)
}

func k3MinuteCacheBar(ts int64, open float64, state string) chartCacheBar {
	var b chartCacheBar
	b.Candle.Ts = ts
	b.Candle.Open = open
	b.Candle.High = open + 1
	b.Candle.Low = open - 1
	b.Candle.Close = open
	b.Candle.Volume = 1
	b.State = state
	b.CurrentBar = state == "Forming"
	b.Settlement = ts + 60
	return b
}

// k3USMinuteDeps: 코어엔진 history-cache 대역과 고정 시계를 가진 deps.
func k3USMinuteDeps(t *testing.T, bars func(chartCacheKey) []chartCacheBar) (*Deps, *k3CoreCapture) {
	t.Helper()
	capture := &k3CoreCapture{}
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" {
			t.Errorf("unexpected core call: %s %s", r.Method, r.URL.Path)
		}
		var in chartSeriesRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		capture.add(in.Key)
		json.NewEncoder(w).Encode(chartCacheResponse{
			Key: in.Key, AsOf: in.AsOf, Source: "LS", Verified: true, Health: "healthy", Bars: bars(in.Key),
		})
	}))
	t.Cleanup(core.Close)
	now := atET(2026, 12, 2, 23, 0)
	return &Deps{RustEngine: core.URL, OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}, capture
}

func k3USMinuteGet(t *testing.T, deps *Deps, symbol, query string) (int, []byte) {
	t.Helper()
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	target := "/api/markets/realtime/minute-candles/" + symbol + "?" + query
	res, err := app.Test(httptest.NewRequest(http.MethodGet, target, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("app.Test(%s): %v", target, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return res.StatusCode, body
}

// k3USMinuteStoreBars: ET 2026-12-02 의 주간거래(03:59)·프리(04:01)·정규(09:31)·
// 애프터(16:01) 봉. chronological 요청은 daytime 만 빠진 세 봉을 시간순으로 본다.
func k3USMinuteStoreBars(key chartCacheKey) []chartCacheBar {
	at := func(h, m int) int64 { return atET(2026, 12, 2, h, m).Unix() }
	if key.Session == "daytime" {
		return []chartCacheBar{k3MinuteCacheBar(at(3, 59), 5, "Closed")}
	}
	return []chartCacheBar{
		k3MinuteCacheBar(at(3, 59), 5, "Closed"),
		k3MinuteCacheBar(at(4, 1), 6, "Closed"),
		k3MinuteCacheBar(at(9, 31), 7, "Closed"),
		k3MinuteCacheBar(at(16, 1), 8, "Closed"),
	}
}

func TestUSMinuteCandlesNormalizesRetiredSessionsToChronologicalAxis(t *testing.T) {
	// 분봉 응답 캐시는 기본으로 꺼져 있다(테스트 init). 세 토큰이 한 키를 쓰는지
	// 보려면 캐시를 켜야 한다 — 운영 기본값과 같은 20초.
	oldTTL := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	t.Cleanup(func() { chartMinuteCacheTTL = oldTTL })
	deps, capture := k3USMinuteDeps(t, k3USMinuteStoreBars)
	wantTs := []int64{
		atET(2026, 12, 2, 4, 1).Unix(),
		atET(2026, 12, 2, 9, 31).Unix(),
		atET(2026, 12, 2, 16, 1).Unix(),
	}
	for _, token := range []string{"premarket", "regular", "after"} {
		status, body := k3USMinuteGet(t, deps, "K3B3CA",
			"market=us&exchange=NAS&period=1m&session="+token+"&from=20261202&to=20261202")
		if status != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", token, status, body)
		}
		var got struct {
			Session string            `json:"session"`
			Candles []minuteOutCandle `json:"candles"`
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		if got.Session != "all" {
			t.Fatalf("%s response session=%q, want all", token, got.Session)
		}
		if len(got.Candles) != len(wantTs) {
			t.Fatalf("%s rows=%d, want %d (daytime excluded): %s", token, len(got.Candles), len(wantTs), body)
		}
		for i, ts := range wantTs {
			if got.Candles[i].Ts != ts {
				t.Fatalf("%s row %d ts=%d, want %d (chronological): %s", token, i, got.Candles[i].Ts, ts, body)
			}
		}
		if got.Candles[0].O != 6 || got.Candles[1].O != 7 || got.Candles[2].O != 8 {
			t.Fatalf("%s OHLCV mapping changed: %s", token, body)
		}
	}
	keys, calls := capture.snapshot()
	if calls != 1 {
		t.Fatalf("core calls=%d, want 1 — retired sessions must share one chronological cache key", calls)
	}
	for _, key := range keys {
		if key.Session != "all" {
			t.Fatalf("cache key session=%q, want all: %+v", key.Session, keys)
		}
	}
}

func TestUSMinuteCandlesDaytimeKeepsOwnFilterAndWindow(t *testing.T) {
	deps, capture := k3USMinuteDeps(t, k3USMinuteStoreBars)
	status, body := k3USMinuteGet(t, deps, "K3B3CB",
		"market=us&exchange=NAS&period=1m&session=daytime&from=20261202&to=20261202")
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%s", status, body)
	}
	var got struct {
		Session string            `json:"session"`
		Candles []minuteOutCandle `json:"candles"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Session != "daytime" || len(got.Candles) != 1 ||
		got.Candles[0].Ts != atET(2026, 12, 2, 3, 59).Unix() {
		t.Fatalf("daytime axis changed: %s", body)
	}
	keys, _ := capture.snapshot()
	if len(keys) == 0 || keys[0].Session != "daytime" {
		t.Fatalf("daytime cache key=%+v", keys)
	}
}

func TestUSMinuteCandlesDefaultSessionKeepsEmptyTokenAndChronologicalRows(t *testing.T) {
	deps, capture := k3USMinuteDeps(t, k3USMinuteStoreBars)
	_, noParam := k3USMinuteGet(t, deps, "K3B3CC",
		"market=us&exchange=NAS&period=1m&from=20261202&to=20261202")
	_, emptyParam := k3USMinuteGet(t, deps, "K3B3CC",
		"market=us&exchange=NAS&period=1m&session=&from=20261202&to=20261202")
	if !bytes.Equal(noParam, emptyParam) {
		t.Fatalf("session 미지정과 빈 값의 응답 바이트가 달라졌다:\n%s\n%s", noParam, emptyParam)
	}
	var got struct {
		Session string            `json:"session"`
		Candles []minuteOutCandle `json:"candles"`
	}
	if err := json.Unmarshal(noParam, &got); err != nil {
		t.Fatal(err)
	}
	// N-f: 빈 요청은 응답 session 을 "" 로 유지하고, 주간거래만 제외한 시간순이다.
	if got.Session != "" || len(got.Candles) != 3 || got.Candles[0].Ts != atET(2026, 12, 2, 4, 1).Unix() {
		t.Fatalf("default chronological response changed: %s", noParam)
	}
	keys, _ := capture.snapshot()
	if len(keys) == 0 || keys[0].Session != "all" {
		t.Fatalf("default cache key=%+v", keys)
	}
}

func TestUSMinuteCandlesFinalNBucketSurvivesFeedOverlay(t *testing.T) {
	finalOpen := atET(2026, 12, 2, 9, 30).Unix()
	formingOpen := atET(2026, 12, 2, 9, 35).Unix()
	deps, _ := k3USMinuteDeps(t, func(chartCacheKey) []chartCacheBar {
		return []chartCacheBar{
			k3MinuteCacheBar(finalOpen, 100, "Closed"),
			k3MinuteCacheBar(formingOpen, 999, "Forming"),
		}
	})
	feedRows := make([]string, 0, 10)
	for i := 0; i < 5; i++ {
		wire, err := json.Marshal(marketdata.MinuteBar{
			Ts: atET(2026, 12, 2, 9, 30+i).Unix(), Open: 200, High: 201, Low: 199, Cls: 200, Vol: 1,
			Session: "regular", CaptureCoverage: "complete", Finality: "final", Source: "ls_realtime_capture",
		})
		if err != nil {
			t.Fatal(err)
		}
		feedRows = append(feedRows, string(wire))
	}
	for i := 0; i < 5; i++ {
		wire, err := json.Marshal(marketdata.MinuteBar{
			Ts: atET(2026, 12, 2, 9, 35+i).Unix(), Open: 300, High: 301, Low: 299, Cls: 300, Vol: 1,
			Session: "regular", CaptureCoverage: "complete", Finality: "forming", Source: "ls_realtime_capture",
		})
		if err != nil {
			t.Fatal(err)
		}
		feedRows = append(feedRows, string(wire))
	}
	deps.MarketData = f2Bus(t, map[string][]string{"md:candle:K3B3CF:1m": feedRows})

	status, body := k3USMinuteGet(t, deps, "K3B3CF",
		"market=us&exchange=NAS&period=5m&from=20261202&to=20261202")
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%s", status, body)
	}
	var got struct {
		Candles       []minuteOutCandle `json:"candles"`
		CurrentBarTs  *int64            `json:"current_bar_ts"`
		FeedOverlay   bool              `json:"feed_overlay"`
		CurrentSource string            `json:"current_bar_source"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if !got.FeedOverlay {
		t.Fatalf("feed overlay not served: %s", body)
	}
	byTs := map[int64]minuteOutCandle{}
	for _, bar := range got.Candles {
		byTs[bar.Ts] = bar
	}
	final, ok := byTs[finalOpen]
	if !ok || final.O != 100 || final.Finality != "final" {
		t.Fatalf("final store bucket overwritten by feed: %+v / %s", final, body)
	}
	forming, ok := byTs[formingOpen]
	if !ok || forming.O != 300 || forming.Finality != "forming" {
		t.Fatalf("forming bucket not overlaid by feed: %+v / %s", forming, body)
	}
	if got.CurrentBarTs == nil || *got.CurrentBarTs != formingOpen {
		t.Fatalf("forming feed bucket lost current authority: %s", body)
	}
}

// acquisition(표시 전용 첫 페이지) 게이트는 그대로다 — 미장 분봉과 비데스크 해외
// 분봉은 이 흐름을 쓰지 않고, 데스크 전체 세션 경로만 session=all 로 통과한다.
func TestMinuteAcquisitionGateKeepsUSDisplayRoutesOut(t *testing.T) {
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), &Deps{})
	RegisterOverseasChart(app.Group("/api/markets/overseas"), &Deps{})
	for _, target := range []string{
		"/api/markets/realtime/minute-candles/AAPL?market=us&exchange=NAS&period=1m&acquisition=first_page_v1&request_generation=7",
		"/api/markets/overseas/candles/AAPL?exchange=NAS&period=1m&acquisition=first_page_v1&request_generation=7",
		"/api/markets/overseas/candles/AAPL?exchange=NAS&period=1m&view=desk_all_sessions_v1&session=regular&acquisition=first_page_v1&request_generation=7",
	} {
		res, err := app.Test(httptest.NewRequest(http.MethodGet, target, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != fiber.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400", target, res.StatusCode)
		}
	}
}

func TestProjectMinuteSeriesFinalAuthorityProtectsFinalStoreRowsOnly(t *testing.T) {
	const finalTs, formingTs, soleTs = int64(1000), int64(1300), int64(1600)
	store := []minuteOutCandle{
		{Ts: finalTs, O: 1, Finality: "final"},
		{Ts: formingTs, O: 2, Finality: "forming"},
	}
	feed := []minuteOutCandle{
		{Ts: finalTs, O: 9, Finality: "final"},
		{Ts: formingTs, O: 8, Finality: "forming"},
	}
	correction := []minuteOutCandle{
		{Ts: finalTs, O: 7, Finality: "final", CaptureCoverage: "complete"},
		{Ts: soleTs, O: 6, Finality: "final", CaptureCoverage: "complete"},
	}
	legs := func(authority bool) []minuteSeriesLeg {
		return []minuteSeriesLeg{
			{Rows: store, Available: true, Required: true, Source: "history-cache:LS", FinalAuthority: authority},
			{Rows: correction, Available: true},
			{Rows: feed, Available: true, Required: true, Source: "feed", RepairPartial: true},
		}
	}
	rows := func(legs []minuteSeriesLeg) map[int64]minuteOutCandle {
		out := map[int64]minuteOutCandle{}
		for _, row := range projectMinuteSeries(legs, minuteSeriesWindow{Limit: 100}).Rows {
			out[row.Ts] = row
		}
		return out
	}
	protected := rows(legs(true))
	if protected[finalTs].O != 1 {
		t.Fatalf("final store bucket was overwritten: %+v", protected[finalTs])
	}
	if protected[formingTs].O != 8 {
		t.Fatalf("forming bucket was not overlaid by feed: %+v", protected[formingTs])
	}
	if protected[soleTs].O != 6 {
		t.Fatalf("missing bucket was not filled by correction: %+v", protected[soleTs])
	}
	// periodMin==1 경로(FinalAuthority 없음)의 기존 병합 계약은 불변이다.
	legacy := rows(legs(false))
	if legacy[finalTs].O != 9 {
		t.Fatalf("legacy 1m feed overlay changed: %+v", legacy[finalTs])
	}
}

// 정규화된 `all` 도 빈 세션과 같이 집계 뒤 주간거래 경계 버킷을 제외해야 한다.
func TestUSMinuteCandlesAllSessionDropsDaytimeStraddlingBucket(t *testing.T) {
	deps, _ := k3USMinuteDeps(t, func(chartCacheKey) []chartCacheBar { return nil })
	wire, err := json.Marshal(marketdata.MinuteBar{
		Ts: atET(2026, 12, 2, 19, 50).Unix(), Open: 200, High: 201, Low: 199, Cls: 200, Vol: 1,
		Session: "after", CaptureCoverage: "complete", Finality: "final", Source: "ls_realtime_capture",
	})
	if err != nil {
		t.Fatal(err)
	}
	deps.MarketData = f2Bus(t, map[string][]string{"md:candle:K3B3CD:1m": {string(wire)}})
	for _, session := range []string{"", "regular", "premarket", "after"} {
		query := "market=us&exchange=NAS&period=360m&from=20261202&to=20261202"
		if session != "" {
			query += "&session=" + session
		}
		status, body := k3USMinuteGet(t, deps, "K3B3CD", query)
		if status != http.StatusOK {
			t.Fatalf("session=%q status=%d body=%s", session, status, body)
		}
		var got struct {
			Candles []minuteOutCandle `json:"candles"`
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Candles) != 0 {
			t.Fatalf("session=%q daytime-straddling bucket kept: %s", session, body)
		}
	}
}

func TestUSMinuteLookbackStartSkipsWeekendForSingleDay(t *testing.T) {
	sunday := time.Date(2026, 8, 9, 0, 0, 0, 0, time.UTC)
	friday := time.Date(2026, 8, 7, 0, 0, 0, 0, time.UTC)
	wednesday := time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC)
	if got := usMinuteLookbackStart(sunday, 1); !got.Equal(friday) {
		t.Fatalf("sunday lookback=1 got %s want %s", got, friday)
	}
	if got := usMinuteLookbackStart(wednesday, 1); !got.Equal(wednesday) {
		t.Fatalf("weekday lookback=1 got %s", got)
	}
}
