package handlers

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

const (
	batchPriceTRID     = "LS-MD-BATCH"
	batchPriceMaxCodes = 30
)

// marketBatchPrices serves 관심종목 멀티시세 from the LS realtime bus only.
// 누락 종목이나 축 불일치는 다른 증권사 값으로 조용히 채우지 않고 missing_codes 로
// 자기서술한다. 이 경로는 30초 recorder와 UI poll의 공용 자동 소비자이므로 KIS
// 멀티시세를 폴백으로 두면 LS 장애가 곧 KIS 호출 폭주로 바뀐다.
//
// 세션 규칙(11~12): LS 피드는 **자기가 구독한 축 하나**만 담는 단일 스냅샷이다
// (`md:last` 에 venue 차원이 없다). 예전에는 요청 market(J/NX/UN)을 그대로 라벨로만
// 돌려줬는데, 그러면 배포 기본값(feed_mode=unified)에서 J/NX 탭 사이드바·스파크라인이
// **통합 값에 J/NX 도장만 찍힌 것**을 봤다 — 규칙 12 가 금지한 "다른 세션 값 덮어쓰기".
// 이제 버스 축과 요청 축이 같을 때만 LS 를 쓰고, 다르면 unavailable 로 남긴다.
func marketBatchPrices(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		market := strings.ToUpper(strings.TrimSpace(c.Query("market")))
		codes := parseBatchStockCodes(c.Query("codes"))
		if market == "US" {
			codes = parseRealtimeCodes(c.Query("codes"))
		}
		if len(codes) == 0 {
			return errJSON(c, fiber.StatusBadRequest, "codes query required")
		}
		if len(codes) > batchPriceMaxCodes {
			return errJSON(c, fiber.StatusBadRequest, fmt.Sprintf("up to %d codes per request", batchPriceMaxCodes))
		}
		if strings.EqualFold(strings.TrimSpace(c.Query("include_stale")), "true") {
			return marketBatchLastKnownPrices(c, d, codes, market)
		}

		maxQuoteAge := parseBatchQuoteMaxAge(c.Query("max_age_ms"))

		// 1) LS 실시간 버스(md:last) — 요청 축을 버스가 실제로 싣고 있을 때만.
		lsRows := map[string]fiber.Map{}
		venue := ""
		if market != "" {
			venue = venueForMarket(market)
		}
		if market == "US" {
			venue = "us"
		}
		if d.MarketData != nil {
			scope := "kr"
			if market == "US" {
				scope = "us"
			}
			route, routeErr := realtimeRoute(c.Context(), d, scope, venue, c.Query("session"), codes)
			if market == "" {
				market = map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[route.venue]
			}
			if routeErr != nil {
				return marketLookupFailure(c, fiber.StatusBadGateway, "redis market-data error: "+routeErr.Error())
			}
			if quotes, err := route.quotes(c.Context(), d.MarketData); err == nil && route.servesTrades() {
				now := lastKnownNow(d)
				books := map[string]marketdata.Orderbook{}
				if fetched, obErr := route.books(c.Context(), d.MarketData); obErr == nil {
					books = fetched
				}
				for _, code := range codes {
					quote := quotes[code]
					// 전일 스냅샷은 unavailable로 둔다(md:last TTL 26h → 경계는 payload date).
					// max_age_ms는 watch-bot처럼 주문 판단에 쓰는 소비자가 요청하는 엄격한
					// 수신 신선도다. 일반 UI 호출은 이를 생략해 저유동 종목까지 무조건
					// stale 처리하지 않는다.
					if !quote.Present || quote.Price <= 0 || !quote.FromTradingDay(now) ||
						!batchQuoteFreshEnough(quote, now, maxQuoteAge) {
						continue
					}
					lsRows[code] = lsBatchPriceRow(code, market, quote, books[code])
				}
			}
		}

		missing := make([]string, 0, len(codes))
		for _, code := range codes {
			if _, ok := lsRows[code]; !ok {
				missing = append(missing, code)
			}
		}

		prices := make([]fiber.Map, 0, len(codes))
		for _, code := range codes {
			if row, ok := lsRows[code]; ok {
				prices = append(prices, row)
			}
		}

		result := fiber.Map{
			"market":          market,
			"requested_count": len(codes),
			"count":           len(prices),
			"prices":          prices,
			"source":          "ls-redis",
		}
		if len(missing) > 0 {
			result["unavailable"] = true
			result["missing_codes"] = missing
			result["unavailable_reason"] = "requested LS session snapshots are unavailable"
		}
		return c.JSON(successEnvelope(batchPriceTRID, result))
	}
}

// lsBatchPriceRow maps one LS md:last snapshot (+ optional md:orderbook best levels)
// to the KIS 멀티시세 row shape consumers already parse. stock_name/w52 are not on
// the LS tick and stay empty/0 (the desk keeps names locally; w52 was already 0 on
// the KIS path too). turnover is intentionally omitted (LS 단위 미확정 — the client
// derives it from price*volume, same as the LS poll/stream path).
func lsBatchPriceRow(code, market string, quote marketdata.Quote, book marketdata.Orderbook) fiber.Map {
	change := normalizedLSChange(quote)
	// Unknown values are null, not 0 (no orderbook, no 52-week range on this path).
	var askPrice, bidPrice any
	if book.Present {
		if len(book.AskPrices) > 0 {
			askPrice = int(math.Round(book.AskPrices[0]))
		}
		if len(book.BidPrices) > 0 {
			bidPrice = int(math.Round(book.BidPrices[0]))
		}
	}
	row := fiber.Map{
		"stock_code":     code,
		"stock_name":     "",
		"market":         market,
		"price":          int(math.Round(quote.Price)),
		"change":         int(math.Round(change)),
		"change_rate":    quote.ChangePct,
		"open":           int(math.Round(quote.Open)),
		"high":           int(math.Round(quote.High)),
		"low":            int(math.Round(quote.Low)),
		"volume":         int(math.Round(quote.AccVolume)),
		"turnover":       nil,
		"previous_close": int(math.Round(quote.Price - change)),
		"ask_price":      askPrice,
		"bid_price":      bidPrice,
		"w52_high":       nil,
		"w52_low":        nil,
		"source":         "ls-redis",
		"recv_ts":        quote.RecvTs,
	}
	// 체결강도(LS chdegree): md:last에 있을 때만 실어 "데이터 없음"을 0과 구분한다.
	if quote.Strength != nil {
		row["strength"] = *quote.Strength
	}
	return row
}

// normalizedLSChange returns the signed 전일대비 for an LS snapshot. The feed already
// normalizes the sign (redisbus normalizeChangeSign), but keep the same defensive
// check the frontend applies in case an unsigned frame slips through.
func normalizedLSChange(quote marketdata.Quote) float64 {
	change := quote.Change
	if quote.ChangePct < 0 && change > 0 {
		return -change
	}
	if quote.ChangePct > 0 && change < 0 {
		return -change
	}
	return change
}

func parseBatchQuoteMaxAge(raw string) time.Duration {
	millis, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || millis <= 0 {
		return 0
	}
	// 이 endpoint의 엄격 신선도 노브는 주문/상태 소비용이다. 비정상적으로 큰
	// 값으로 거래일 가드를 대체하지 못하도록 1분에서 제한한다.
	if millis > 60_000 {
		millis = 60_000
	}
	return time.Duration(millis) * time.Millisecond
}

func batchQuoteFreshEnough(quote marketdata.Quote, now time.Time, maxAge time.Duration) bool {
	if maxAge <= 0 {
		return true
	}
	if quote.RecvTs <= 0 {
		return false
	}
	age := now.Sub(time.UnixMilli(quote.RecvTs))
	return age >= 0 && age <= maxAge
}

func parseBatchStockCodes(raw string) []string {
	if raw == "" {
		return nil
	}

	seen := make(map[string]struct{})
	codes := make([]string, 0, batchPriceMaxCodes)
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '|' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	}) {
		code := normalizeDomesticStockCode(field)
		if code == "" {
			continue
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		codes = append(codes, code)
	}
	return codes
}

// include_stale=true is display-only. The legacy batch path above remains
// untouched; this branch uses the shared last-known/projection-close reader
// with explicit axis validation and the same request budget as the realtime
// last-known route.
func marketBatchLastKnownAxis(c *fiber.Ctx) (string, string, bool) {
	raw := strings.ToLower(strings.TrimSpace(c.Query("market")))
	switch raw {
	case "", "kr", "j", "krx", "nx", "nxt", "un", "unified":
		venue, err := domesticQuoteVenue(c)
		if err != nil || venue == "" {
			return "", "", false
		}
		return "kr", venue, true
	default:
		return lastKnownRequestAxis(c)
	}
}

func marketBatchLastKnownPrices(c *fiber.Ctx, d *Deps, codes []string, marketRaw string) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	market, axis, ok := marketBatchLastKnownAxis(c)
	if !ok {
		return errJSON(c, fiber.StatusBadRequest, "include_stale requires one explicit supported market axis")
	}
	storedOnly := strings.EqualFold(strings.TrimSpace(c.Query("stored_only")), "true")
	quotes := map[string]marketdata.Quote{}
	route := realtimeRead{market: market, venue: axis, session: lastKnownUSSession(market, axis), busVenue: axis}
	readError := false
	if !storedOnly && d != nil && d.MarketData != nil {
		var err error
		route, err = realtimeRoute(c.UserContext(), d, market, axis, lastKnownUSSession(market, axis), codes)
		if err == nil {
			quotes, err = route.quotes(c.UserContext(), d.MarketData)
		}
		readError = err != nil
	}
	stored, storeErr := lastKnownRequestRecords(d, market, codes, lastKnownPriceAxes(market), "trade")
	lookupContext, cancel := context.WithTimeout(c.UserContext(), 8*time.Second)
	defer cancel()
	lookupContext = context.WithValue(lookupContext, lastKnownClosingReadsKey{}, &lastKnownClosingReads{codes: codes, records: map[int64]map[string]map[string]marketdata.LastKnownRecord{}, errors: map[int64]error{}})
	now := lastKnownNow(d)
	out := make([]lastKnownPriceDTO, len(codes))
	var wg sync.WaitGroup
	for i, code := range codes {
		wg.Add(1)
		go func(i int, code string) {
			defer wg.Done()
			out[i] = selectLastKnownPriceFromRecords(lookupContext, d, market, axis, code, quotes[code], now, stored[strings.ToUpper(code)], storeErr, !storedOnly)
		}(i, code)
	}
	wg.Wait()
	prices := make([]fiber.Map, 0, len(codes))
	missing := make([]string, 0)
	available := false
	failed := false
	for i := range out {
		value := &out[i]
		value.QueryFailed = readError || value.QueryFailed
		failed = failed || value.QueryFailed
		if value.Price == nil {
			missing = append(missing, codes[i])
		} else {
			available = true
		}
		prices = append(prices, lastKnownBatchPriceRow(value, market))
	}
	result := fiber.Map{
		"market":          marketRaw,
		"quote_axis":      axis,
		"requested_count": len(codes),
		"count":           len(prices),
		"prices":          prices,
		"source":          "ls-last-known",
		"display_only":    true,
		"query_failed":    failed,
	}
	if len(missing) > 0 {
		result["unavailable"] = !available
		result["missing_codes"] = missing
		result["unavailable_reason"] = "requested axis value is unavailable"
	}
	if failed && !available {
		c.Status(fiber.StatusBadGateway)
	}
	return c.JSON(successEnvelope(batchPriceTRID, result))
}

func lastKnownBatchPriceRow(value *lastKnownPriceDTO, market string) fiber.Map {
	row := fiber.Map{
		"stock_code":          value.Symbol,
		"stock_name":          "",
		"market":              market,
		"price":               nil,
		"change":              nil,
		"change_rate":         nil,
		"open":                nil,
		"high":                nil,
		"low":                 nil,
		"volume":              nil,
		"turnover":            nil,
		"previous_close":      nil,
		"previous_close_date": value.PreviousCloseDate,
		"ask_price":           nil,
		"bid_price":           nil,
		"w52_high":            nil,
		"w52_low":             nil,
		"source":              value.Source,
		"quote_axis":          value.QuoteAxis,
		"kind":                value.Kind,
		"price_date":          value.PriceDate,
		"quoted_at":           value.QuotedAt,
		"observed_at":         value.ObservedAt,
		"durable_at":          value.DurableAt,
		"stale_reason":        value.StaleReason,
		"daily_close_reason":  value.DailyCloseReason,
		"display_only":        true,
		"unavailable":         value.Price == nil,
		"query_failed":        value.QueryFailed,
	}
	round := func(v *float64) any {
		if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
			return nil
		}
		return int(math.Round(*v))
	}
	if value.Price != nil {
		row["price"] = round(value.Price)
	}
	if value.Change != nil {
		row["change"] = round(value.Change)
	}
	if value.ChangePct != nil {
		row["change_rate"] = *value.ChangePct
	}
	if value.Open != nil {
		row["open"] = round(value.Open)
	}
	if value.High != nil {
		row["high"] = round(value.High)
	}
	if value.Low != nil {
		row["low"] = round(value.Low)
	}
	if value.Volume != nil {
		row["volume"] = round(value.Volume)
	}
	if value.PreviousClose != nil {
		row["previous_close"] = round(value.PreviousClose)
	}
	if value.Strength != nil {
		row["strength"] = *value.Strength
	}
	return row
}
