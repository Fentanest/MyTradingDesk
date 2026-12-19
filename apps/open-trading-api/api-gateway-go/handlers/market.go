package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

const (
	lsPriceSeedTRID     = "LS-MD-PRICE"
	lsOrderbookSeedTRID = "LS-MD-ORDERBOOK"
	// t1102+t3320+t1926는 저빈도 종목요약이다. 20초 실시간 price 공유 주기와
	// 분리해 cold 3TR 비용을 15분 cache 뒤에 둔다.
	domesticFundamentalsCacheTTL = 15 * time.Minute
	domesticFundamentalsStaleTTL = 24 * time.Hour
	domesticFundamentalsAttempts = 3
	domesticFundamentalsBackoff  = 125 * time.Millisecond
)

// RegisterMarket wires /api/domestic-stock/quote/* endpoints. LS 전환: 현재가/호가
// seed는 LS 실시간 버스 스냅샷(md:last / md:orderbook)만 쓴다. 자동 UI 경로에서
// KIS REST로 내려가는 폴백은 없다. generated TR은 API explorer의 명시 호출용이다.
func RegisterMarket(g fiber.Router, d *Deps) {
	g.Get("/daily/:code", marketDailyChart(d))
	g.Get("/prices", marketBatchPrices(d))
	g.Get("/price/:code", marketQuotePriceLSFirst(d))
	g.Get("/orderbook/:code", marketQuoteOrderbookLSFirst(d))

	g.Get("/investor-flow/:code", marketInvestorFlow(d))
	g.Get("/investor-rest/:surface", marketKISRestBox(d))
	g.Get("/member-master", marketMemberMaster(d))
	g.Get("/short-loan/:code", marketShortLoanLS(d))
	g.Get("/investor-aggregate-desk", marketInvestorAggregateDesk(d))
	g.Get("/community-media", marketCommunityMedia())
	// 지수/업종: catalog는 live LS t8424, 선택한 업종과 대표지수 현재값은 t1511,
	// 대표지수 과거 시계열은 E2 canonical candle-store(년봉은 월봉 local fold)로
	// 제공한다. 전체 업종 가격 fan-out은 materialized store 전까지 만들지 않는다.
	g.Get("/inquire-index-category-price", marketIndexCategoryPrice(d))
	g.Get("/index-category/:upcode", marketIndexCategoryQuote(d))
	g.Get("/inquire-index-timeprice", marketIndexTimeprice(d))
	// generated FHKUP03500100 프록시보다 먼저 등록해 같은 경로를 store-only로 서빙.
	g.Get("/inquire-daily-indexchartprice", marketIndexDailyChart(d))

	RegisterDomesticStockQuoteGenerated(g, d)
}

// marketQuotePriceLSFirst serves 현재가 from the LS realtime bus (md:last) so the
// initial seed no longer depends on a KIS call. LS에 값이 없거나 요청 축과 다르면
// unavailable을 반환한다. KIS raw 호출은 generated API explorer에서만 명시한다.
//
// 축 규칙: `md:last` 는 venue 차원이 없는 단일 키라 **피드가 구독한 축 하나**만 담는다
// (배포 기본 feed_mode=unified). 요청 축이 그 축과 다르면 LS 를 쓰지 않고 KIS 축별
// 조회로 내려가지 않는다 — 통합값에 J 라벨만 붙여 내보내는 것이 세션 무결성
// 계약을 어기고, 자동 KIS 폴백은 장애 시 호출 폭주를 만든다.
var errInvalidDomesticQuoteAxis = errors.New("invalid domestic quote market or venue")

func domesticQuoteVenue(c *fiber.Ctx) (string, error) {
	parse := func(raw string) (string, bool) {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "", "kr":
			return "", true
		case "j", "krx":
			return "krx", true
		case "nx", "nxt":
			return "nxt", true
		case "un", "unified":
			return "unified", true
		default:
			return "", false
		}
	}
	marketVenue, ok := parse(c.Query("market"))
	if !ok {
		return "", errInvalidDomesticQuoteAxis
	}
	venue, ok := parse(c.Query("venue"))
	if !ok || marketVenue != "" && venue != "" && marketVenue != venue {
		return "", errInvalidDomesticQuoteAxis
	}
	if strings.EqualFold(strings.TrimSpace(c.Query("market")), "kr") {
		if venue != "" {
			return venue, nil
		}
		return "", nil
	}
	if venue != "" {
		return venue, nil
	}
	return marketVenue, nil
}

func marketQuotePriceLSFirst(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		code := normalizeDomesticStockCode(c.Params("code"))
		if code == "" {
			return errJSON(c, fiber.StatusBadRequest, "stock code required")
		}
		if c.Query("raw") == "1" {
			return errJSON(c, fiber.StatusBadRequest, "raw KIS quote is available only through the explicit generated API explorer")
		}
		route, routeErr := domesticQuoteRoute(c, d, code)
		if errors.Is(routeErr, errInvalidDomesticQuoteAxis) {
			return errJSON(c, fiber.StatusBadRequest, "invalid market or venue")
		}
		if c.Query("include_stale") == "true" {
			c.Set(fiber.HeaderCacheControl, "no-store")
			axis := route.venue
			var live marketdata.Quote
			failed := routeErr != nil
			if d.MarketData != nil && !failed {
				quotes, err := route.quotes(c.Context(), d.MarketData)
				live, failed = quotes[code], err != nil
			}
			lookupContext, cancel := context.WithTimeout(c.Context(), 8*time.Second)
			defer cancel()
			lookupContext = context.WithValue(lookupContext, lastKnownClosingReadsKey{}, &lastKnownClosingReads{codes: []string{code}, records: map[int64]map[string]map[string]marketdata.LastKnownRecord{}, errors: map[int64]error{}})
			value := selectLastKnownPrice(lookupContext, d, "kr", axis, code, live, lastKnownNow(d))
			failed = failed || value.QueryFailed
			value.QueryFailed = failed
			if failed && value.Price == nil {
				c.Status(fiber.StatusBadGateway)
			}
			payload := successEnvelope(lsPriceSeedTRID, fiber.Map{
				"stock_code": code, "price": value.Price, "change": value.Change,
				"change_rate": value.ChangePct, "previous_close": value.PreviousClose,
				"source": value.Source, "quote_axis": value.QuoteAxis, "kind": value.Kind,
				"cache_observed_at": value.CacheObservedAt,
				"price_date":        value.PriceDate, "quoted_at": value.QuotedAt,
				"observed_at": value.ObservedAt, "display_only": true,
				"stale_reason": value.StaleReason, "daily_close_reason": value.DailyCloseReason,
				"durable_at":  value.DurableAt,
				"unavailable": value.Price == nil, "query_failed": failed,
			})
			if failed && value.Price == nil {
				payload["status"] = "error"
			}
			return c.JSON(payload)
		}
		if d.MarketData == nil {
			return marketDataUnavailable(c.Status(503), lsPriceSeedTRID, code, "LS market-data bus is unavailable")
		}
		if routeErr != nil {
			return marketDataUnavailable(c.Status(502), lsPriceSeedTRID, code, routeErr.Error())
		}
		if !route.servesTrades() {
			return marketDataUnavailable(c, lsPriceSeedTRID, code, "requested LS session is not served by the active feed")
		}
		quotes, err := route.quotes(c.Context(), d.MarketData)
		if err != nil {
			return marketDataUnavailable(c.Status(502), lsPriceSeedTRID, code, "LS price snapshot is unavailable: "+err.Error())
		}
		quote := quotes[code]
		// 전일 스냅샷을 오늘 시세로 내보내지 않는다 — md:last TTL 이 26h 라
		// 다음 거래일 개장 시점에 전일 값이 살아 있다(경계는 TTL 이 아니라
		// payload date, ls-market-feed/redisbus.go snapshotKeyTTL 주석).
		now := lastKnownNow(d)
		if !quote.Present || quote.Price <= 0 || !quote.FromTradingDay(now) {
			return marketDataUnavailable(c, lsPriceSeedTRID, code, "LS price snapshot is missing or stale")
		}

		change := normalizedLSChange(quote)
		data := fiber.Map{
			"price":       int(math.Round(quote.Price)),
			"change":      int(math.Round(change)),
			"change_rate": quote.ChangePct,
			"open":        int(math.Round(quote.Open)),
			"high":        int(math.Round(quote.High)),
			"low":         int(math.Round(quote.Low)),
			"volume":      int(math.Round(quote.AccVolume)),
			// 전일종가 = 현재가 − 등락폭. md:last 가 둘 다 실으므로 파생만 하면 된다
			// (market_batch.go:148 이 배치 경로에서 쓰는 것과 같은 식). 종전에는 이
			// 키가 없어 데스크 인트라데이 도메인의 60초 폴이 통째로 죽은 호출이었다.
			"previous_close": int(math.Round(quote.Price - change)),
			// 누적거래대금(원). 피드가 LS `value`(백만원)를 원으로 정규화해 싣는다.
			// 종전에는 피드 별칭이 `tamt` 하나라 md:last 에 아예 없었고, hero 의
			// "거래대금" 행이 영구히 렌더되지 않았다.
			"turnover": nil,
			"w52_high": nil,
			"w52_low":  nil,
			"source":   "ls-redis",
		}
		if quote.Turnover != nil {
			data["turnover"] = int64(math.Round(*quote.Turnover))
		}
		// 체결강도(LS chdegree): 스냅샷에 있을 때만 실어 프론트가 "데이터 없음"과
		// 실제 값(0 근처 포함)을 구분할 수 있게 한다.
		if quote.Strength != nil {
			data["strength"] = *quote.Strength
		}
		fundamentals, fundamentalsErr := fetchDomesticFundamentalsLS(
			d,
			c,
			code,
			lsFundamentalsExchange(c.Query("market", "UN")),
		)
		if fundamentalsErr != nil {
			data["fundamentals_query_failed"] = true
			log.Printf("fundamentals lookup failed symbol=%s reason=%q", code, fundamentalsErr.Error())
		}
		if fundamentals == nil || !parseBoolLoose(fundamentals["available"]) {
			data["fundamentals_unavailable"] = true
			data["fundamentals_unavailable_reason"] = "데이터 없음"
			if fundamentalsErr != nil {
				data["fundamentals_unavailable_reason"] = "조회 실패"
			}
		} else {
			fields := asMap(fundamentals["fields"])
			for _, key := range []string{
				"w52_high", "w52_low", "market_cap", "foreign_ownership",
				"per", "pbr", "eps", "bps", "credit_ratio",
			} {
				if fields != nil && fields[key] != nil {
					data[key] = fields[key]
				}
			}
			data["fundamentals_unavailable"] = false
			if fundamentalsErr != nil || parseBoolLoose(fundamentals["stale"]) {
				data["fundamentals_stale"] = true
				data["fundamentals_unavailable_reason"] = fundamentals["stale_reason"]
			}
			data["fundamentals_partial"] = parseBoolLoose(fundamentals["partial"])
			data["fundamentals_sources"] = fundamentals["raw_availability"]
			if parseBoolLoose(fundamentals["partial"]) {
				log.Printf("fundamentals partial symbol=%s reason=%q", code, fmt.Sprint(fundamentals["errors"]))
				data["fundamentals_errors"] = "일부 데이터 없음"
			}
		}
		payload := successEnvelope(lsPriceSeedTRID, data)
		if c.Response().StatusCode() >= 400 {
			payload["status"] = "error"
		}
		return c.JSON(payload)
	}
}

func lsFundamentalsExchange(market string) string {
	switch venueForMarket(market) {
	case "krx":
		return "K"
	case "nxt":
		return "N"
	default:
		return "U"
	}
}

func fetchDomesticFundamentalsLS(
	d *Deps,
	c *fiber.Ctx,
	code string,
	exchange string,
) (fiber.Map, error) {
	cacheKey := marketCacheKey("domestic-fundamentals-ls", code, exchange)
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return cloneMarketPayload(entry.payload), nil
	}
	path := "/api/ls/domestic-fundamentals/" + url.PathEscape(code) + "?exchange=" + url.QueryEscape(exchange)
	var payload map[string]any
	var err error
	for attempt := 1; attempt <= domesticFundamentalsAttempts; attempt++ {
		payload, err = fetchCoreLSPayload(d, c, path)
		if err == nil && parseBoolLoose(payload["available"]) {
			break
		}
		if attempt < domesticFundamentalsAttempts {
			timer := time.NewTimer(time.Duration(attempt) * domesticFundamentalsBackoff)
			select {
			case <-c.Context().Done():
				if !timer.Stop() {
					<-timer.C
				}
				return nil, c.Context().Err()
			case <-timer.C:
			}
		}
	}
	if err != nil || !parseBoolLoose(payload["available"]) {
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"] = "데이터 없음"
			if err != nil {
				stale["stale_reason"] = "조회 실패"
			}
			return stale, err
		}
		return nil, err
	}
	result := fiber.Map(payload)
	storeMarketCache(
		cacheKey,
		"LS-DOMESTIC-FUNDAMENTALS",
		result,
		domesticFundamentalsCacheTTL,
		domesticFundamentalsStaleTTL,
	)
	return cloneMarketPayload(result), nil
}

// marketQuoteOrderbookLSFirst serves the 호가 seed from the LS realtime bus
// (md:orderbook + md:last 현재가) **for the requested session axis**.
//
// LS 통합 호가(UH1)는 가격 사다리 하나 위에 잔량 3계열(krx_/nxt_/unt_)을 함께 싣고,
// ls-market-feed 가 그 셋을 다 보존한다. 그래서 J/NX/UN 세 탭이 **추가 구독·추가
// 호출 없이** 각자 축의 잔량을 받는다. 예전에는 통합 책 하나를 세 탭에 그대로
// 줬는데(J 탭이 통합 잔량을 봄) 그게 CLAUDE.md 12 위반이었다.
//
// 요청 축이 스냅샷에 없으면(단일거래소 피드 등) unavailable로 남긴다.
func marketQuoteOrderbookLSFirst(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		code := normalizeDomesticStockCode(c.Params("code"))
		if code == "" {
			return errJSON(c, fiber.StatusBadRequest, "stock code required")
		}
		if c.Query("raw") == "1" {
			return errJSON(c, fiber.StatusBadRequest, "raw KIS orderbook is available only through the explicit generated API explorer")
		}
		route, routeErr := domesticQuoteRoute(c, d, code)
		if errors.Is(routeErr, errInvalidDomesticQuoteAxis) {
			return errJSON(c, fiber.StatusBadRequest, "invalid market or venue")
		}
		if c.Query("include_stale") == "true" {
			c.Set(fiber.HeaderCacheControl, "no-store")
			var live marketdata.Orderbook
			failed := routeErr != nil
			if d.MarketData != nil && !failed {
				books, err := route.books(c.Context(), d.MarketData)
				live, failed = books[code], err != nil
			}
			value := selectLastKnownBook(d, "kr", route.venue, code, live)
			failed = failed || value.QueryFailed
			value.QueryFailed = failed
			if failed && !value.Present {
				c.Status(fiber.StatusBadGateway)
			}
			payload := successEnvelope(lsOrderbookSeedTRID, value)
			if failed && !value.Present {
				payload["status"] = "error"
			}
			return c.JSON(payload)
		}
		if d.MarketData == nil {
			return marketDataUnavailable(c.Status(503), lsOrderbookSeedTRID, code, "LS market-data bus is unavailable")
		}
		if routeErr != nil {
			return marketDataUnavailable(c.Status(502), lsOrderbookSeedTRID, code, routeErr.Error())
		}
		venue := route.venue
		books, err := route.books(c.Context(), d.MarketData)
		if err != nil {
			return marketDataUnavailable(c.Status(502), lsOrderbookSeedTRID, code, "LS orderbook snapshot is unavailable: "+err.Error())
		}
		book := books[code]
		now := lastKnownNow(d)
		if !book.Present || !book.FromTradingDay(now) {
			return marketDataUnavailable(c, lsOrderbookSeedTRID, code, "LS orderbook snapshot is missing or stale")
		}
		// 요청 축 잔량이 실제로 있을 때만 LS 를 쓴다. 없으면 다른 축으로 채우지 않고
		// 다른 원천으로 넘기지 않고 unavailable로 끝낸다.
		axisBook, ok := book.AxisView(venue)
		if !ok || !lsOrderbookHasLevels(axisBook) {
			return marketDataUnavailable(c, lsOrderbookSeedTRID, code, "requested LS orderbook session is unavailable")
		}

		currentPrice := 0
		priceAxis := ""
		if quotes, err := route.quotes(c.Context(), d.MarketData); err == nil {
			if quote := quotes[code]; quote.Present && quote.Price > 0 && quote.FromTradingDay(now) {
				// 체결(US3/S3_/NS3)은 축 분해가 없다 — 버스 축과 요청 축이 같을 때만
				// 현재가를 싣는다. 다르면 0으로 두고 `price_axis` 를 비워 프론트가
				// "이 축 현재가 없음"으로 다루게 한다.
				currentPrice = int(math.Round(quote.Price))
				priceAxis = venue
			}
		}

		return c.JSON(successEnvelope(lsOrderbookSeedTRID, fiber.Map{
			"stock_code":       code,
			"stock_name":       "",
			"current_price":    currentPrice,
			"ask_prices":       lsPricesToInts(axisBook.AskPrices),
			"ask_volumes":      axisBook.AskVolumes,
			"bid_prices":       lsPricesToInts(axisBook.BidPrices),
			"bid_volumes":      axisBook.BidVolumes,
			"total_ask_volume": int(axisBook.TotalAskVolume),
			"total_bid_volume": int(axisBook.TotalBidVolume),
			"expected_price":   0,
			"expected_volume":  0,
			"hotime":           axisBook.Hotime,
			"source":           "ls-redis",
			// 축 자기서술 — 호가 카드가 "지금 어느 축 사다리인지" 표시할 수 있게.
			"axis":       venue,
			"axes":       book.Axes,
			"price_axis": priceAxis,
		}))
	}
}

func domesticQuoteRoute(c *fiber.Ctx, d *Deps, code string) (realtimeRead, error) {
	venue, err := domesticQuoteVenue(c)
	if err != nil {
		return realtimeRead{}, err
	}
	if d.MarketData != nil {
		return realtimeRoute(c.Context(), d, "kr", venue, "", []string{code})
	}
	if venue == "" {
		venue = feedAxisFallback
	}
	return realtimeRead{venue: venue}, nil
}

func marketLookupFailure(c *fiber.Ctx, status int, reason string) error {
	log.Printf("market lookup failed path=%s reason=%q", c.Path(), reason)
	return errJSON(c, status, "조회 실패")
}

func marketDataUnavailable(c *fiber.Ctx, trID, code, reason string) error {
	log.Printf("market data unavailable symbol=%s reason=%q", code, reason)
	failed := c.Response().StatusCode() >= 400
	note := "데이터 없음"
	if failed {
		note = "조회 실패"
	}
	payload := successEnvelope(trID, fiber.Map{
		"stock_code": code, "source": "ls-redis", "unavailable": true,
		"unavailable_reason": note, "query_failed": failed,
	})
	if failed {
		payload["status"] = "error"
	}
	return c.JSON(payload)
}

func lsOrderbookHasLevels(book marketdata.Orderbook) bool {
	for _, price := range book.AskPrices {
		if price > 0 {
			return true
		}
	}
	for _, price := range book.BidPrices {
		if price > 0 {
			return true
		}
	}
	return false
}

func lsPricesToInts(prices []float64) []int {
	out := make([]int, 0, len(prices))
	for _, price := range prices {
		out = append(out, int(math.Round(price)))
	}
	return out
}
