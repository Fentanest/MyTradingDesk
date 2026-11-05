package handlers

import (
	"context"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/intraday"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// SPLIT-P3C: all KR periods come from the core KIS cache. Forming bars are
// request-time values; no local stale cache or Redis seed is used by this route.

type dailyLiveCandle struct {
	Ts           int64    `json:"ts"`
	Date         string   `json:"date"`
	O            float64  `json:"o"`
	H            float64  `json:"h"`
	L            float64  `json:"l"`
	C            float64  `json:"c"`
	V            float64  `json:"v"`
	Unsettled    bool     `json:"unsettled"`
	Provisional  bool     `json:"provisional"`
	DailyDisplay *dailyU9 `json:"daily_display,omitempty"`
}

type dailyLiveStoreResponse struct {
	Candles []struct {
		Ts        int64   `json:"ts"`
		Date      string  `json:"date"`
		Open      float64 `json:"open"`
		High      float64 `json:"high"`
		Low       float64 `json:"low"`
		Close     float64 `json:"close"`
		Volume    float64 `json:"volume"`
		Unsettled bool    `json:"unsettled"`
	} `json:"candles"`
	UnsettledCount  int    `json:"unsettled_count"`
	UnsettledSource string `json:"unsettled_source"`
	engineSeriesFacts
}

// Kept as an alias for existing core/cache decoders.
type engineSeriesFacts = ChartSeriesFacts

// seriesFactsJSON: 응답에 실을 모양. `axis_stale_days` 는 "모름"과 "0일"이
// 달라야 하므로 포인터 그대로 내보낸다(모름 = null).
func seriesFactsJSON(f engineSeriesFacts, out fiber.Map) {
	if f.BackfillBars != nil {
		out["backfill_bars"] = *f.BackfillBars
	}
	intraday.Attach(out, f.Intraday)
	out["aftermarket_support"] = domesticAftermarketSupport(f.TradingDate, !krCacheExpired(f.Intraday))
	out["persistence_coverage"] = normalizePersistenceCoverage(f.PersistenceCoverage)
	out["empty_reason"] = f.EmptyReason
	out["empty_kind"] = f.EmptyKind
	out["latest_bar_date"] = f.LatestBarDate
	out["axis_stale_days"] = f.AxisStaleDays
	out["provider_failure_reason"] = f.ProviderFailureReason
	out["provider_retry_after"] = f.ProviderRetryAfter
	out["provider_prefix_retry_after"] = f.ProviderPrefixRetryAfter
	out["provider_missing_range"] = f.ProviderMissingRange
	chartSeriesFactsJSON(f, out)
	if krCacheExpired(f.Intraday) {
		krExpiredCurrent(out)
	}
}

const (
	// dailyLiveDefaultLimit: limit 미지정 시 코어엔진 기본과 같은 4000봉.
	dailyLiveDefaultLimit = 4000
	// dailyLiveMaxLimit: 코어엔진 /api/candles의 clamp(200k)와 동일한 상한.
	dailyLiveMaxLimit = 200000
)

// normalizeDailyPeriod: "d"/"1d"/"W"/"" → D/W/M/Y. 분봉 토큰은 이 경로가 아니다.
func normalizeDailyPeriod(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "W", "1W", "WEEK", "WEEKLY":
		return "W"
	case "M", "1MO", "MONTH", "MONTHLY":
		return "M"
	case "Y", "1Y", "YEAR", "YEARLY":
		return "Y"
	default:
		return "D"
	}
}

func parseDailyLiveLimit(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return dailyLiveDefaultLimit
	}
	if n > dailyLiveMaxLimit {
		return dailyLiveMaxLimit
	}
	return n
}

func fetchDailyLiveCandles(d *Deps, code, venue, period string, limit int, from, to string) ([]dailyLiveCandle, string, string, engineSeriesFacts) {
	r, fetchError := fetchChartCache(d, code, venue, period, from, to, false, lastKnownNow(d))
	out := make([]dailyLiveCandle, 0, len(r.Bars))
	for _, b := range r.Bars {
		c := b.Candle
		out = append(out, dailyLiveCandle{Ts: c.Ts, Date: time.Unix(c.Ts, 0).UTC().Format("20060102"), O: c.Open, H: c.High, L: c.Low, C: c.Close, V: c.Volume, Unsettled: b.State == "Forming" && b.CurrentBar, Provisional: b.State == "Forming"})
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	facts := chartCacheFacts(r)
	if fetchError != "" {
		facts.EmptyReason = fetchError
		facts.EmptyKind = "fetch_failed"
	}
	return out, "KIS", fetchError, facts
}

const (
	domesticDailySeedFreshness  = 12 * time.Hour
	domesticFeedStatusFreshness = 20 * time.Second
)

func expectedDomesticAxis(venue string) string {
	switch venue {
	case "nxt":
		return "N"
	case "unified":
		return "U"
	default:
		return "K"
	}
}

// feedStatusCanSeedDaily는 md:last가 살아 있는 exact 축의 스냅샷이라는 최소 증거다.
// status hash 자체 TTL 외에도 마지막 게시시각을 확인해 멎은 피드의 오래된 hash를
// 시드 권위로 승격하지 않는다.
func feedStatusCanSeedDaily(status map[string]string, venue string, now time.Time) bool {
	if strings.TrimSpace(status["feed_mode"]) != venue || status["startup_state"] != "streaming" {
		return false
	}
	shards, shardErr := strconv.Atoi(strings.TrimSpace(status["shards"]))
	connected, connectedErr := strconv.Atoi(strings.TrimSpace(status["connected_shards"]))
	subscribed, subscribedErr := strconv.ParseInt(strings.TrimSpace(status["subscribed"]), 10, 64)
	observedMS, observedErr := strconv.ParseInt(strings.TrimSpace(status["observed_at_unix_ms"]), 10, 64)
	if shardErr != nil || connectedErr != nil || subscribedErr != nil || observedErr != nil ||
		shards <= 0 || connected != shards || subscribed <= 0 || observedMS <= 0 {
		return false
	}
	age := now.Sub(time.UnixMilli(observedMS))
	return age >= -5*time.Second && age <= domesticFeedStatusFreshness
}

func validDomesticDailySnapshot(quote marketdata.Quote, venue, tradingDate string, now time.Time) bool {
	wantDate := strings.ReplaceAll(strings.TrimSpace(tradingDate), "-", "")
	if len(wantDate) != 8 || quote.Date != wantDate || quote.TZ != "Asia/Seoul" ||
		strings.TrimSpace(quote.FeedMode) != venue || !quote.FromTradingDay(now) {
		return false
	}
	age := now.Sub(time.UnixMilli(quote.RecvTs))
	if quote.RecvTs <= 0 || age < -5*time.Second || age > domesticDailySeedFreshness {
		return false
	}
	return quote.Open > 0 && quote.High >= math.Max(quote.Open, quote.Price) &&
		quote.Low > 0 && quote.Low <= math.Min(quote.Open, quote.Price) &&
		quote.Price > 0 && quote.AccVolume > 0
}

// seedDomesticDailyFromSnapshot은 Redis I/O와 무관한 순수 조립부다. t8451 레그의
// no_row/error 관측은 그대로 두고 current bar 권위만 md_last_seed로 보정한다.
func seedDomesticDailyFromSnapshot(
	candles []dailyLiveCandle,
	quote marketdata.Quote,
	status map[string]string,
	venue, period string,
	limit int,
	facts engineSeriesFacts,
	now time.Time,
) ([]dailyLiveCandle, string, engineSeriesFacts, bool) {
	if krCacheExpired(facts.Intraday) || period != "D" || facts.CurrentBarState != "missing_retryable" ||
		(facts.LiveLegOutcome != "no_row" && facts.LiveLegOutcome != "error") ||
		facts.ExpectedSourceAxis != expectedDomesticAxis(venue) ||
		!feedStatusCanSeedDaily(status, venue, now) ||
		!validDomesticDailySnapshot(quote, venue, facts.TradingDate, now) {
		return candles, "", facts, false
	}
	date := strings.ReplaceAll(facts.TradingDate, "-", "")
	parsed, err := time.Parse("20060102", date)
	if err != nil {
		return candles, "", facts, false
	}
	seed := dailyLiveCandle{
		Ts: parsed.Unix(), Date: date, O: quote.Open, H: quote.High, L: quote.Low,
		C: quote.Price, V: quote.AccVolume, Unsettled: true,
	}
	replaced := false
	for i := range candles {
		if candles[i].Ts == seed.Ts {
			candles[i] = seed
			replaced = true
			break
		}
	}
	if !replaced {
		candles = append(candles, seed)
	}
	if limit > 0 && len(candles) > limit {
		candles = candles[len(candles)-limit:]
	}
	facts.CurrentBarState = "seeded"
	facts.CurrentBarTs = &seed.Ts
	facts.CurrentBarSource = "md_last_seed"
	facts.ProviderFinality = "unknown"
	facts.ProviderCapturedAt = time.UnixMilli(quote.RecvTs).UTC().Format(time.RFC3339Nano)
	facts.RetryAt = now.UTC().Add(30 * time.Second).Format(time.RFC3339)
	return candles, "md_last_seed", facts, true
}

func maybeSeedDomesticDaily(
	ctx context.Context,
	d *Deps,
	code, venue, period string,
	limit int,
	candles []dailyLiveCandle,
	facts engineSeriesFacts,
	now time.Time,
) ([]dailyLiveCandle, string, engineSeriesFacts) {
	if krCacheExpired(facts.Intraday) || d == nil || d.MarketData == nil || period != "D" || facts.CurrentBarState != "missing_retryable" {
		return candles, "", facts
	}
	status, err := d.MarketData.FeedStatus(ctx)
	if err != nil {
		return candles, "", facts
	}
	quotes, err := d.MarketData.BatchLast(ctx, []string{code})
	if err != nil {
		return candles, "", facts
	}
	seeded, source, seededFacts, ok := seedDomesticDailyFromSnapshot(
		candles, quotes[code], status, venue, period, limit, facts, now,
	)
	if !ok {
		return candles, "", facts
	}
	return seeded, source, seededFacts
}

// marketDailyLiveCandles serves GET /api/markets/realtime/daily-candles/:code.
// 오름차순 {ts,date,o,h,l,c,v,unsettled}. 마지막 봉이 오늘이면 `unsettled:true`이며,
// 그 봉은 장중 계속 변한다 — 확정봉이 필요한 소비자는 이 경로를 쓰면 안 된다.
func marketDailyLiveCandles(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		code := normalizeStockCode(c.Params("code"))
		if code == "" {
			return errJSON(c, fiber.StatusBadRequest, "stock code required")
		}
		// 세션 축은 요청 그대로 유지한다(J/NX/UN → krx/nxt/unified). 코어엔진이
		// 그 축의 exchgubun으로만 오늘 봉을 받으므로 축이 섞이지 않는다.
		venue := venueForMarket(c.Query("market", "UN"))
		period := normalizeDailyPeriod(c.Query("period", "D"))
		limit := parseDailyLiveLimit(c.Query("limit"))
		from := strings.TrimSpace(c.Query("from"))
		to := strings.TrimSpace(c.Query("to"))

		candles, unsettledSource, fetchError, facts := fetchDailyLiveCandles(d, code, venue, period, limit, from, to)
		if venue == "krx" && period == "D" && fetchError == "" {
			applyDailyU9(d, code, candles, lastKnownNow(d))
		}
		if candles == nil {
			candles = []dailyLiveCandle{}
		}
		unsettled := 0
		for _, b := range candles {
			if b.Unsettled {
				unsettled += 1
			}
		}
		out := fiber.Map{
			"source":           "history-cache:KIS",
			"venue":            venue,
			"period":           period,
			"unsettled_count":  unsettled,
			"unsettled_source": unsettledSource,
			// 빈 배열이 "그 축에 봉이 없다"인지 "가져오다 실패했다"인지 구분한다.
			// 후자를 조용히 빈 배열로 내보내면 클라이언트가 세션 폴백을 타고
			// **통합 차트가 말없이 정규장 차트로 바뀐다**(CLAUDE.md 11).
			//
			// ── 계약 (`error` vs `empty_reason`) ───────────────────────────
			//  `error`        = **이 홉이 답을 얻지 못했다**(전송/HTTP/파싱/타임아웃).
			//  `empty_reason` = 답은 얻었는데 **왜 0행인가**(코어엔진이 만든 문장).
			//  불변식: `len(candles)==0` 이면 둘 중 **적어도 하나**는 비어 있지 않다.
			//  소비자 규칙은 배타가 아니라 **우선순위**다 — `error` 가 있으면 폴백,
			//  없고 `empty_reason` 만 있으면 폴백을 멈추고 그 문장을 고지한다.
			//  ("정확히 하나"로 못박으면 미장 경로가 깨진다: 홉 실패 시 두 필드에
			//   같은 사유를 싣는 계약이 이미 배포돼 있다 — market_overseas_chart.go)
			"error":   fetchError,
			"candles": candles,
		}
		seriesFactsJSON(facts, out)
		out["stock_code"] = code
		if venue == "krx" && period == "D" {
			out["aftermarket_support"] = domesticAftermarketDisplaySupport(candles)
		}
		// 홉이 실패한 회차에는 엔진 사유가 없다 — 계약 불변식(0행이면 사유 하나는
		// 있다)을 지키려고 홉 실패 문장을 여기에도 싣는다(미장과 같은 모양).
		if len(candles) == 0 && out["empty_reason"] == "" && fetchError != "" {
			out["empty_reason"] = fetchError
			out["empty_kind"] = "fetch_failed"
		}
		if fetchError != "" || facts.EmptyKind == "query_failed" {
			c.Status(fiber.StatusBadGateway)
		}
		return intradayJSON(c, out)
	}
}
