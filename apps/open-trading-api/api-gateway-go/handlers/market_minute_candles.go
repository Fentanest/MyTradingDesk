// SPLIT-P3K2: US historical minutes use the LS §6 cache; today stays feed-owned.
package handlers

import (
	"context"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"

	"github.com/gofiber/fiber/v2"
)

// SPLIT-P3C: KR minute charts use the KIS cache, including request-time forming
// bars. US chart and the retained storage helpers belong to separate tasks.

type minuteOutCandle struct {
	Ts               int64   `json:"ts"`
	O                float64 `json:"o"`
	H                float64 `json:"h"`
	L                float64 `json:"l"`
	C                float64 `json:"c"`
	V                float64 `json:"v"`
	CaptureCoverage  string  `json:"capture_coverage,omitempty"`
	Finality         string  `json:"finality,omitempty"`
	Source           string  `json:"source,omitempty"`
	OwnerID          string  `json:"owner_id,omitempty"`
	FlushSeq         uint64  `json:"flush_seq,omitempty"`
	Origin           string  `json:"origin,omitempty"`
	Stale            bool    `json:"stale"`
	SourceAcquiredAt *string `json:"source_acquired_at,omitempty"`
}

const (
	// minuteCandlesDefaultLimit: limit 미지정 시 기존 동작 유지(가장 최근 3000봉).
	minuteCandlesDefaultLimit = 3000
	// minuteCandlesMaxLimit: 코어엔진 /api/candles의 clamp(200k)와 동일한 상한.
	minuteCandlesMaxLimit = 200000
)

// parseMinuteLimit: ?limit= → 반환 봉 수. 없거나 잘못되면 기본 3000, 최대 200k.
func parseMinuteLimit(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return minuteCandlesDefaultLimit
	}
	if n > minuteCandlesMaxLimit {
		return minuteCandlesMaxLimit
	}
	return n
}

// minuteTradingDayTail: `?days=N` → **실제로 봉이 있는 마지막 N 개 날짜**만 남긴다.
//
// `days` 는 계약에는 있었지만 **어디에서도 읽히지 않았다** — 게이트웨이 핸들러가
// market/period/limit/from/to 만 봤고 엔진에도 그 이름의 파라미터가 없다. 실측
// (2026-08-17): `?period=3&days={1,5,20,없음}` 네 요청이 n=3000, KST 구간
// [2026-07-13 12:36 .. 2026-08-14 15:30] 로 완전히 동일했다. 즉 "최근 며칠만 달라"는
// 요청을 표현할 방법 자체가 없었다.
//
// **캘린더일 하한(`from=YYYYMMDD`)으로 번역하지 않는다.** 그렇게 하면 두 가지가
// 깨진다. (1) `days=1` 이 토요일·공휴일에 빈 차트가 된다 — 엔진에 국장 휴장일
// 달력이 없어 "오늘이 거래일인지"를 판정할 수 없고, 지어내면 실제 거래일의 봉을
// 잃는다. (2) `from` 이 실리면 엔진의 꼬리 읽기(`read_for_timeframe_tail`)가 꺼져
// 1분봉 CSV(krx 4.7MB/102,810행, nxt 8.2MB/182,302행)를 전량 파싱한 뒤 0행을
// 돌려주는 최악 조합이 된다.
//
// 그래서 창을 **데이터 자신에게 묻는다**: 응답 꼬리에서 KST 달력일이 바뀐 횟수를
// 세어 N 개째 경계에서 자른다. 휴장일은 애초에 봉이 없으므로 세어지지 않는다 =
// 달력 없이도 "최근 N 거래일"이 된다. 명시적 `from`/`to` 는 이 경로를 타지 않고
// 그대로 엔진에 전달된다(더 구체적인 지정이므로 그쪽이 이긴다).
//
// 상한은 `limit` 이다 — `days` 가 요구하는 날 수가 `limit` 봉에 안 들어가면 들어온
// 만큼만 남는다(종전 `limit` 계약과 동일하며, 조용히 늘리지 않는다).
func minuteTradingDayTail(bars []minuteOutCandle, daysRaw string) []minuteOutCandle {
	return chartTradingDayTail(bars, daysRaw, chartSeriesPolicies["kr"].minuteDate)
}

func chartTradingDayTail(bars []minuteOutCandle, daysRaw string, dateOf func(time.Time) string) []minuteOutCandle {
	n, err := strconv.Atoi(strings.TrimSpace(daysRaw))
	if err != nil || n <= 0 || len(bars) == 0 {
		return bars
	}
	days, cur := 0, ""
	for i := len(bars) - 1; i >= 0; i-- {
		day := dateOf(time.Unix(bars[i].Ts, 0))
		if day == cur {
			continue
		}
		days++
		if days > n {
			return bars[i+1:]
		}
		cur = day
	}
	return bars
}

// The adapters supply validated rows and a trading-date interpretation. Range
// filtering is already done upstream; explicit bounds disable the day-tail.
func selectChartMinuteRows(bars []minuteOutCandle, limit int, from, to, days string, dateOf func(time.Time) string) []minuteOutCandle {
	sort.Slice(bars, func(i, j int) bool { return bars[i].Ts < bars[j].Ts })
	if limit > 0 && len(bars) > limit {
		bars = bars[len(bars)-limit:]
	}
	if from == "" && to == "" {
		bars = chartTradingDayTail(bars, days, dateOf)
	}
	return bars
}

// Current state follows explicit row finality, never row position alone.
func currentMinuteBar(bars []minuteOutCandle) *minuteOutCandle {
	for index := len(bars) - 1; index >= 0; index-- {
		if bars[index].Finality == "forming" {
			bar := bars[index]
			return &bar
		}
	}
	return nil
}

// parsePeriodMinutes: "15m"/"1m"/"15"/"3" → 분. 기본 1분.
func parsePeriodMinutes(raw string) int {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimSuffix(s, "m")
	if s == "" {
		return 1
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 1
	}
	return n
}

// KR minute charts use only the KIS cache; no receiver-prefix repair or feed overlay.
func fetchStoreMinuteCandles(d *Deps, code, venue, period string, limit int, from, to string) ([]minuteOutCandle, string, engineSeriesFacts) {
	return fetchStoreMinuteCandlesContext(context.Background(), d, code, venue, period, limit, from, to)
}
func fetchStoreMinuteCandlesContext(ctx context.Context, d *Deps, code, venue, period string, limit int, from, to string) ([]minuteOutCandle, string, engineSeriesFacts) {
	sourcePeriod := period
	switch period {
	case "1m", "3m", "5m", "15m", "30m", "60m":
	default:
		sourcePeriod = "1m"
	}
	r, err := fetchChartCacheContext(ctx, d, code, venue, sourcePeriod, from, to, false, lastKnownNow(d))
	// Core already assembles 60m from the calendar-checked 1m grid. Use its
	// own cache coordinate instead of re-paging the shared 1m history.
	// A verified gap response may still contain individually complete CLOSED
	// buckets. Display only those with positive continuity proof; do not expose
	// a missing bucket or a forming bar, or promote the whole series to healthy.
	partial60 := period == "60m" && r.Verified && r.Health == "gap"
	if partial60 {
		states := make(map[int64]string, len(r.Continuity))
		for _, slot := range r.Continuity {
			states[slot.Ts] = slot.State
		}
		closed := make([]chartCacheBar, 0, len(r.Bars))
		for _, bar := range r.Bars {
			if bar.State == "Closed" && states[bar.Candle.Ts] == "healthy" {
				closed = append(closed, bar)
			}
		}
		r.Bars = closed
	}
	out := chartCacheMinutes(r)
	if (sourcePeriod != period || period == "60m") && (r.Health != "healthy" || !r.Verified) {
		if !partial60 {
			out = []minuteOutCandle{}
		}
	} else if sourcePeriod != period {
		out = aggregateMinuteOutBars(out, parsePeriodMinutes(period))
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	facts := chartCacheFacts(r)
	// Provider input only. Both markets project through minuteDisplayArrays in
	// the shared UI; official rows, storage and cache health stay untouched.
	if err == "" && r.Verified && sourcePeriod == period && len(r.MinuteDisplay) > 0 && string(r.MinuteDisplay) != "null" {
		facts.MinuteDisplay = r.MinuteDisplay
	}

	if err != "" {
		facts.EmptyReason = err
		facts.EmptyKind = "fetch_failed"
	}
	return out, err, facts
}

// filterFeedBarsBySession: 피드 1분봉에서 요청 세션의 봉만 남긴다.
//
// 봉의 `s`(세션 코드)는 **쓰기 시점의 피드**가 붙인다. ts 에서 도출할 수 없는
// 유일한 정보라서(조기폐장은 시각만 보고 모른다) 저장돼 있고, 읽는 쪽은 한 줄로
// 규칙 12("다른 세션 봉이 섞이면 안 된다")를 강제할 수 있다.
//
// 라벨이 없는 봉(`s == ""`)은 **버린다**. 세션 라벨을 싣기 전에 적재된 봉이라
// 어느 세션인지 알 수 없고, 모르는 것을 요청 세션인 척 섞느니 비는 게 맞다.
// 몇 개를 버렸는지 돌려줘서 호출부가 "왜 비었는지"를 사용자에게 그대로 옮긴다.
func filterFeedBarsBySession(bars []marketdata.MinuteBar, session string) (kept []marketdata.MinuteBar, unlabeled int) {
	if session == "" {
		return bars, 0
	}
	kept = make([]marketdata.MinuteBar, 0, len(bars))
	for _, b := range bars {
		if b.Session == "" {
			unlabeled++
			continue
		}
		if b.Session == session {
			kept = append(kept, b)
		}
	}
	return kept, unlabeled
}

// aggregateFeedBars: 피드 1분봉을 요청 주기로 집계(ts는 진짜 UTC epoch — N*60 경계로 floor).
// 2026-07-30 정규화 이전 주석은 "KST 분-UTC epoch"였다. 경계 floor 자체는
// 오프셋과 무관하게 동작하므로 로직 변경은 없다.
func aggregateFeedBars(bars []marketdata.MinuteBar, periodMin int) []minuteOutCandle {
	base := make([]minuteOutCandle, 0, len(bars))
	for _, b := range bars {
		base = append(base, minuteOutCandle{
			Ts: b.Ts, O: b.Open, H: b.High, L: b.Low, C: b.Cls, V: b.Vol,
			CaptureCoverage: b.CaptureCoverage, Finality: b.Finality, Source: b.Source,
			OwnerID: b.OwnerID, FlushSeq: b.FlushSeq, Origin: b.Origin,
		})
	}
	return aggregateMinuteOutBars(base, periodMin)
}

// aggregateMinuteOutBars: 로컬 CSV와 피드가 같은 OHLCV 집계기를 쓰게 한다.
func aggregateMinuteOutBars(bars []minuteOutCandle, periodMin int) []minuteOutCandle {
	if periodMin <= 1 {
		return bars
	}
	step := int64(periodMin * 60)
	byBucket := map[int64]*minuteOutCandle{}
	order := make([]int64, 0, len(bars))
	for _, b := range bars {
		bk := b.Ts - (b.Ts % step)
		if cur, ok := byBucket[bk]; ok {
			if b.H > cur.H {
				cur.H = b.H
			}
			if b.L < cur.L {
				cur.L = b.L
			}
			cur.C = b.C
			cur.V += b.V
			if b.CaptureCoverage == "partial" {
				cur.CaptureCoverage = "partial"
			} else if cur.CaptureCoverage == "" {
				cur.CaptureCoverage = b.CaptureCoverage
			}
			if b.Finality == "forming" {
				cur.Finality = "forming"
			} else if cur.Finality == "" {
				cur.Finality = b.Finality
			}
			if cur.Source == "" {
				cur.Source = b.Source
			} else if b.Source != "" && cur.Source != b.Source {
				cur.Source = "mixed"
			}
		} else {
			byBucket[bk] = &minuteOutCandle{
				Ts: bk, O: b.O, H: b.H, L: b.L, C: b.C, V: b.V,
				CaptureCoverage: b.CaptureCoverage, Finality: b.Finality, Source: b.Source,
			}
			order = append(order, bk)
		}
	}
	out := make([]minuteOutCandle, 0, len(order))
	for _, bk := range order {
		out = append(out, *byBucket[bk])
	}
	return out
}

func feedMinuteBarWithProviderCorrection(provider, feed minuteOutCandle, providerFound bool) minuteOutCandle {
	if feed.CaptureCoverage != "partial" || !providerFound || provider.CaptureCoverage != "complete" {
		return feed
	}
	// Provider OHLCV repairs the missing receiver prefix/gap, while finality
	// still comes from the live bar. The axes stay independent.
	provider.Finality = feed.Finality
	if provider.Source == "" {
		provider.Source = "provider_minute_correction"
	}
	return provider
}

func hasPartialCapture(bars []minuteOutCandle) bool {
	for _, bar := range bars {
		if bar.CaptureCoverage == "partial" {
			return true
		}
	}
	return false
}

func fetchUSProviderMinuteCorrection(
	ctx context.Context, d *Deps,
	symbol, exchange, period, session string,
	limit int,
) ([]minuteOutCandle, string) {
	res, fetchErr := fetchOverseasChartContext(ctx, d, symbol, exchange, period, session, 1, limit, "")
	if fetchErr != "" {
		return nil, fetchErr
	}
	if res == nil {
		return nil, "LS g3203 보정 응답이 없습니다"
	}
	out := make([]minuteOutCandle, 0, len(res.Candles))
	for _, bar := range res.Candles {
		if bar.Ts <= 0 || bar.Close <= 0 {
			continue
		}
		finality := "final"
		if res.CurrentBarTs != nil && *res.CurrentBarTs == bar.Ts {
			finality = res.CurrentBarFinality
			if finality == "" {
				finality = "forming"
			}
		}
		out = append(out, minuteOutCandle{
			Ts: bar.Ts, O: bar.Open, H: bar.High, L: bar.Low, C: bar.Close, V: bar.Volume,
			CaptureCoverage: "complete", Finality: finality, Source: "ls_g3203_correction",
		})
	}
	return out, ""
}

func applyCurrentMinuteFacts(facts *engineSeriesFacts, bars []minuteOutCandle) {
	if krCacheExpired(facts.Intraday) {
		return
	}
	if bar := currentMinuteBar(bars); bar != nil {
		facts.CurrentBarState = "present"
		facts.CurrentBarTs = &bar.Ts
		facts.CurrentBarSource = bar.Source
		facts.CurrentBarFinality = bar.Finality
		facts.CurrentBarCoverage = bar.CaptureCoverage
	}
}

// usMinuteCandlesRequested: `?market=` 이 미장을 가리키는가.
//
// 국장 세션 축(J/NX/UN)과 겹치지 않는 토큰만 받는다. 미장 세션은 `?session=` 으로
// 따로 받는다 — `regular` 는 국장에도 있는 말이라 `market=` 한 칸에 섞으면
// 국장 요청이 조용히 미장 경로로 새어 나간다.
func usMinuteCandlesRequested(market string) bool {
	switch strings.ToLower(strings.TrimSpace(market)) {
	case "us", "usa", "overseas", "us-nasdaq", "us-nyse", "us-amex":
		return true
	}
	return false
}

// normalizeUSSymbol: 미장 티커 정규화. normalizeStockCode 도 A 시작 티커를 보존하지만,
// 미장 전용 길이와 허용 문자 검증을 적용하려고 별도 정규화를 유지한다.
func normalizeUSSymbol(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' {
			continue
		}
		return ""
	}
	if len(s) == 0 || len(s) > 12 {
		return ""
	}
	return s
}

// compactUSDateFilter: from/to를 코어엔진 미장 스토어와 같은 ET 달력일
// YYYYMMDD로 정규화한다. 빈 값은 무제한이고, 미상 형식은 조용히 무시하지 않는다.
func compactUSDateFilter(raw string) (string, bool) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "-", "")
	if s == "" {
		return "", true
	}
	if len(s) != 8 {
		return "", false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return s, true
}

// usMinuteTradingDayTail: 미장은 KST 날짜가 아니라 ET 계약의 거래일로 days를 센다.
// 주간거래 ET 20:00~24:00이 다음 거래일로 이어지는 것도 ussession이 결정한다.
func usMinuteTradingDayTail(bars []minuteOutCandle, daysRaw string) []minuteOutCandle {
	return chartTradingDayTail(bars, daysRaw, chartSeriesPolicies["us"].minuteDate)
}

// usMinuteCandles merges session-filtered LS cache history with today's feed.
// Feed timestamps/coverage/display objects and provider correction keep their
// existing authority; no historical CSV/ledger is consulted.
func usMinuteCandles(d *Deps, c *fiber.Ctx) error {
	symbol := normalizeUSSymbol(c.Params("code"))
	if symbol == "" {
		return errJSON(c, fiber.StatusBadRequest, "us symbol required")
	}
	periodMin := parsePeriodMinutes(c.Query("period", "1m"))
	periodTok := strconv.Itoa(periodMin) + "m"
	limit := parseMinuteLimit(c.Query("limit"))
	from, fromOK := compactUSDateFilter(c.Query("from"))
	to, toOK := compactUSDateFilter(c.Query("to"))
	if !fromOK || !toOK {
		return errJSON(c, fiber.StatusBadRequest, "미국 주식 분봉 조회 날짜를 확인해 주세요. 예: 2026-10-25")
	}

	// 세션 미지정이면 전 세션을 그대로 준다(종전 동작과 같은 관용).
	session := ""
	if code, ok := ussession.Parse(c.Query("session", "")); ok && code != ussession.Closed {
		session = string(code)
	}

	store1m, storeNote, storeAvailable := readUSCacheMinuteCandlesContext(
		minuteContext(c), d, symbol, c.Query("exchange"), session, from, to, c.Query("days"), lastKnownNow(d),
	)
	storeBars := aggregateMinuteOutBars(store1m, periodMin)

	feedBars := []minuteOutCandle{}
	feedNote := ""
	unlabeled := 0
	feedServed := false
	feedFailed := false
	if d.MarketData == nil {
		feedFailed = true
		feedNote = "실시간 봉 미설정"
	} else if bars, err := d.MarketData.BatchCandles(c.Context(), []string{symbol}); err != nil {
		feedFailed = true
		log.Printf("minute candles feed %s: %v", symbol, err)
		feedNote = "실시간 봉 조회 실패"
	} else {
		kept, dropped := filterFeedBarsBySession(bars[symbol], session)
		unlabeled = dropped
		feedBars = aggregateFeedBars(kept, periodMin)
		feedServed = true
		if len(feedBars) == 0 {
			switch {
			case unlabeled > 0:
				feedNote = "세션 미확인 봉 " + strconv.Itoa(unlabeled) + "개 제외"
			case session != "":
				feedNote = "이 세션 체결 없음"
			default:
				feedNote = "실시간 봉 없음"
			}
		}
	}
	providerCorrection := []minuteOutCandle{}
	correctionError := ""
	if hasPartialCapture(feedBars) {
		providerCorrection, correctionError = fetchUSProviderMinuteCorrection(
			minuteContext(c), d, symbol, normalizeOverseasChartExchange(c.Query("exchange", "")),
			periodTok, session, limit,
		)
	}

	// ts upsert: 확정 과거를 먼저 넣고 오늘 피드가 같은 bucket을 덮어 forming 값을
	// 반영한다. 세션 필터는 두 레그 모두 집계 전에 적용돼 경계 봉이 섞이지 않는다.
	merged := make(map[int64]minuteOutCandle, len(storeBars)+len(providerCorrection)+len(feedBars))
	for _, bar := range storeBars {
		merged[bar.Ts] = bar
	}
	for _, bar := range providerCorrection {
		merged[bar.Ts] = bar
	}
	for _, bar := range feedBars {
		provider, found := merged[bar.Ts]
		merged[bar.Ts] = feedMinuteBarWithProviderCorrection(provider, bar, found)
	}
	out := make([]minuteOutCandle, 0, len(merged))
	for _, bar := range merged {
		localDate := strings.ReplaceAll(ussession.At(time.Unix(bar.Ts, 0)).ETDate, "-", "")
		if from != "" && localDate < from {
			continue
		}
		if to != "" && localDate > to {
			continue
		}
		out = append(out, bar)
	}
	out = selectChartMinuteRows(out, limit, from, to, c.Query("days"), chartSeriesPolicies["us"].minuteDate)

	source := "none"
	if storeAvailable {
		source = "history-cache:LS"
	}
	if feedServed {
		if storeAvailable {
			source = "history-cache:LS+feed"
		} else {
			source = "feed"
		}
	}
	current := currentMinuteBar(out)

	failed := !storeAvailable && feedFailed
	partial := !storeAvailable || feedFailed || correctionError != ""
	if storeNote != "" || feedNote != "" || correctionError != "" {
		log.Printf("minute lookup symbol=%s store=%q feed=%q correction=%q", symbol, storeNote, feedNote, correctionError)
	}
	if storeNote != "" {
		storeNote = "일부 데이터 없음"
		if !storeAvailable {
			storeNote = "조회 실패"
		}
	}
	if feedNote != "" {
		feedNote = "데이터 없음"
		if feedFailed {
			feedNote = "조회 실패"
		}
	}
	if correctionError != "" {
		correctionError = "조회 실패"
	}
	if failed {
		c.Status(fiber.StatusBadGateway)
	}
	note := ""
	if len(out) == 0 {
		note = strings.Trim(strings.Join([]string{storeNote, feedNote}, " / "), " / ")
	}
	return intradayUnavailableJSON(c, fiber.Map{
		"source":  source,
		"market":  "us",
		"venue":   "us",
		"period":  periodTok,
		"session": session,
		// Legacy store_* response fields now describe the cache leg. 행 수와 실패 사유를 따로 내보내
		// 한 레그의 장애를 다른 레그의 "빈 데이터"로 접지 않는다.
		"query_failed":              failed,
		"partial":                   partial,
		"store_query_failed":        !storeAvailable,
		"feed_query_failed":         feedFailed,
		"store_available":           storeAvailable,
		"store_rows":                len(storeBars),
		"store_note":                storeNote,
		"feed_venue":                "us",
		"feed_overlay":              feedServed,
		"feed_rows":                 len(feedBars),
		"feed_note":                 feedNote,
		"feed_unlabeled_bars":       unlabeled,
		"provider_correction_rows":  len(providerCorrection),
		"provider_correction_error": correctionError,
		"current_bar_state": func() string {
			if current != nil {
				return "present"
			}
			return "missing_retryable"
		}(),
		"current_bar_ts": func() any {
			if current != nil {
				return current.Ts
			}
			return nil
		}(),
		"current_bar_source": func() any {
			if current != nil {
				return current.Source
			}
			return nil
		}(),
		"current_bar_finality": func() any {
			if current != nil {
				return current.Finality
			}
			return nil
		}(),
		"current_bar_capture_coverage": func() any {
			if current != nil {
				return current.CaptureCoverage
			}
			return nil
		}(),
		// Provider correction-end proof is not available on this composite
		// feed/store response. Display finality above must not be reused as proof.
		"provider_finality":    "unknown",
		"provider_captured_at": nil,
		"note":                 note,
		"candles":              out,
	})
}

func marketMinuteCandles(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		session, today, queryErr := todayQuery(string(c.Request().URI().QueryString()))
		if queryErr != nil {
			return errJSON(c, fiber.StatusBadRequest, "invalid today query")
		}
		if today {
			return marketTodayMinuteCandles(d, c, session)
		}

		// Normalize provider coordinates before the shared history-cache executor.
		// US feed/correction inputs retain their own authority and session labels.
		if usMinuteCandlesRequested(c.Query("market", "")) {
			return usMinuteCandles(d, c)
		}
		code := normalizeStockCode(c.Params("code"))
		if code == "" {
			return errJSON(c, fiber.StatusBadRequest, "stock code required")
		}
		venue := venueForMarket(c.Query("market", "UN"))
		periodMin := parsePeriodMinutes(c.Query("period", "1m"))
		periodTok := strconv.Itoa(periodMin) + "m"
		limit := parseMinuteLimit(c.Query("limit"))
		from := strings.TrimSpace(c.Query("from"))
		to := strings.TrimSpace(c.Query("to"))

		out, fetchError, facts := fetchStoreMinuteCandlesContext(minuteContext(c), d, code, venue, periodTok, limit, from, to)
		out = selectChartMinuteRows(out, limit, from, to, c.Query("days"), chartSeriesPolicies["kr"].minuteDate)
		source := "history-cache:KIS"
		feedVenue := ""
		feedOverlay := false
		applyCurrentMinuteFacts(&facts, out)
		payload := fiber.Map{
			"stock_code": code,
			"source":     source,
			"venue":      venue,
			"period":     periodTok,
			// 축 자기서술 — 프론트가 "지금 어느 축을 보는지" 표시하고, 오버레이가
			// 꺼진 이유(버스가 다른 축)를 사용자에게 그대로 옮길 수 있게 한다.
			"feed_venue":   feedVenue,
			"feed_overlay": feedOverlay,
			// 일봉과 **같은 모양**이라야 프론트가 한 가지 규칙으로 읽는다
			// (market_daily_live.go 의 계약 주석 참조).
			"error":   fetchError,
			"candles": out,
		}
		if facts.MinuteDisplay != nil {
			payload["minute_display"] = facts.MinuteDisplay
		}
		seriesFactsJSON(facts, payload)
		chartSeriesEmptyFailure(payload, len(out), fetchError)
		c.Status(chartSeriesHTTPStatus(fetchError, facts.EmptyKind))
		return intradayJSON(c, payload)
	}
}
