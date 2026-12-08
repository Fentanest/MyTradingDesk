package handlers

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

const (
	closedBookVerified   = "closed_book_verified"
	closedBookUnverified = "closed_book_unverified"
	closedBookFailed     = "closed_book_failed"
)

type closedBookLookups struct {
	mu     sync.Mutex
	latest map[[2]string]*closedBookLookup
}

type closedBookLookup struct {
	end    time.Time
	done   chan struct{}
	book   *lastKnownOrderbookDTO
	reason string
}

func closedBookWindows(d *Deps, axis string, scope lastKnownClosedSession) (regular, postOffhours, final lastKnownSessionWindow, execution []lastKnownSessionWindow) {
	regular = lastKnownSessionWindow{axis: axis, start: scope.start, end: scope.end}
	if axis == "krx" {
		final = regular
	}
	_, windows := lastKnownSessionWindows(d, "kr", scope.end.In(kstZone).Format("2006-01-02"))
	for _, window := range windows {
		if axis != "unified" && window.axis != axis {
			continue
		}
		if axis == "krx" {
			if window.phase == "post_offhours_close" {
				postOffhours = window
			}
			if window.phase != "krx_aftermarket" {
				continue
			}
		} else {
			execution = append(execution, window)
		}
		if window.end.After(final.end) || window.end.Equal(final.end) && window.start.Before(final.start) {
			final = window
		}
	}
	return regular, postOffhours, final, execution
}

func closedBookSession(window lastKnownSessionWindow) string {
	if window.phase == "krx_aftermarket" || window.phase == "after_execution" {
		return "after"
	}
	return "regular"
}

// A display-only result (including failure) lives for one closing session.
// Midnight on a holiday must not cause another provider attempt.
func lastKnownClosedBook(ctx context.Context, d *Deps, cache *closedBookLookups, axis, code string, stored lastKnownOrderbookDTO, scope lastKnownClosedSession, now time.Time) lastKnownOrderbookDTO {
	regular, postOffhours, final, execution := closedBookWindows(d, axis, scope)
	if final.end.IsZero() || now.Before(final.end) {
		return stored
	}
	date := final.end.In(kstZone).Format("2006-01-02")
	// A real-time quote from a later trading day (for example the opening call
	// auction) is not the previous close. Keep it instead of replacing it with
	// a failed previous-close verification.
	if stored.Present && stored.Kind == "live_tick" && len(stored.PriceDate) == len(date) {
		if storedDate, err := time.Parse("2006-01-02", stored.PriceDate); err == nil && storedDate.Format("2006-01-02") > date {
			return stored
		}
	}
	if stored.Present && stored.PriceDate == date && stored.QuotedAt != nil {
		if at, err := time.Parse(time.RFC3339Nano, *stored.QuotedAt); err == nil && at.Equal(final.end) {
			stored.Kind, stored.StaleReason = "snapshot", closedBookVerified
			stored.ClosingSession = closedBookSession(final)
			return stored
		}
	}

	// Both the lookup key and a verified book can outlive this request.
	axis, code = strings.Clone(axis), strings.Clone(code)
	key := [2]string{axis, code}
	cache.mu.Lock()
	entry := cache.latest[key]
	if entry != nil && entry.end.After(final.end) {
		cache.mu.Unlock()
		stored.StaleReason = closedBookUnverified
		return stored
	}
	fetch := entry == nil || !entry.end.Equal(final.end)
	if fetch {
		entry = &closedBookLookup{end: final.end, done: make(chan struct{})}
		if cache.latest == nil {
			cache.latest = make(map[[2]string]*closedBookLookup)
		}
		cache.latest[key] = entry
	}
	cache.mu.Unlock()
	if fetch {
		entry.book, entry.reason = fetchLastKnownClosedBook(ctx, d, axis, code, regular, postOffhours, final, execution, now)
		if entry.reason == "" {
			// No provider attempt happened. A later poll can use newly
			// available close evidence for this same trading day.
			entry.reason = closedBookUnverified
			cache.mu.Lock()
			if cache.latest[key] == entry {
				delete(cache.latest, key)
			}
			cache.mu.Unlock()
		}
		close(entry.done)
	}

	select {
	case <-entry.done:
		if entry.book != nil {
			return *entry.book
		}
		stored.StaleReason = entry.reason
		stored.QueryFailed = stored.QueryFailed || entry.reason == closedBookFailed
	case <-ctx.Done():
		stored.StaleReason, stored.QueryFailed = closedBookFailed, true
	}
	return stored
}

func lastKnownClosedBookPrice(ctx context.Context, d *Deps, axis, code string, window lastKnownSessionWindow, now time.Time) (float64, bool) {
	if axis == "krx" {
		quote, ok := lastKnownTradedMinute(ctx, d, "kr", axis, code, now)
		if ok && quote.Source == "daily_close" && quote.QuotedAt != nil && *quote.QuotedAt == window.end.UTC().Format(time.RFC3339) {
			return *quote.Price, true
		}
		if price, _, _ := lastKnownRegularCloseAt(ctx, d, d.projectionCloses, code, window.end, now, false, false); price != nil {
			return *price, true
		}
		return 0, false
	}
	if now.Before(window.end) {
		return 0, false
	}
	date := window.end.In(kstZone)
	targetDate := date.Format("2006-01-02")
	before := date.AddDate(0, 0, 1).Format("2006-01-02")
	var observedClose float64
	for _, adjusted := range []bool{false, true} {
		response, ok := lastKnownTradedSnapshotAdjusted(ctx, d, "kr", axis, code, "D", before, now, adjusted)
		if !ok {
			continue
		}
		observed := retainedFileObservation(response)
		for _, bar := range response.Bars {
			day := time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02")
			if day != targetDate || !finiteQuoteNumber(bar.Candle.Close) || bar.Candle.Close <= 0 {
				continue
			}
			if lastKnownClosedPriorTrade(&bar, now) {
				return bar.Candle.Close, true
			}
			if observedClose == 0 && closedBookObservedAfter(bar, observed, window.end) {
				observedClose = bar.Candle.Close
			}
		}
	}
	// A post-close observation can verify this display without promoting the
	// forming daily bar to a settled close for any other consumer.
	if observedClose > 0 {
		return observedClose, true
	}
	if price, ok := lastKnownClosingTradePrice(d, axis, code, window, targetDate); ok {
		return price, true
	}
	if d.RustEngine != "" {
		cacheAxis, _, exchange, _ := lastKnownDailySource(d, "kr", axis, code, "", now)
		_, _, bars, obtained, reason, providerFailed := d.projectionCloses.dailyObserved(ctx, d,
			portfoliomodel.Holding{Market: "kr", Symbol: code, Exchange: exchange}, cacheAxis, targetDate, targetDate, false, now, true)
		if !providerFailed && reason == "" {
			for _, bar := range bars {
				if time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02") == targetDate &&
					finiteQuoteNumber(bar.Candle.Close) && bar.Candle.Close > 0 &&
					closedBookObservedAfter(bar, obtained, window.end) {
					return bar.Candle.Close, true
				}
			}
		}
	}
	return 0, false
}

func closedBookObservedAfter(bar chartCacheBar, observed, end time.Time) bool {
	if !observed.Before(end) {
		return true
	}
	if bar.BarObservedAt == nil {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, *bar.BarObservedAt)
	return err == nil && !at.Before(end)
}

func lastKnownAfterBookPrice(ctx context.Context, d *Deps, code string, window lastKnownSessionWindow, now time.Time) (float64, bool, bool) {
	day := window.end.In(kstZone)
	date := day.Format("20060102")
	key := dailyU9Key(d, code, date)
	dailyU9Store.Lock()
	entry, found := dailyU9Store.entries[key]
	state := dailyU9Store.dates[key]
	current := found && state != nil && entry.gen == state.gen
	dailyU9Store.Unlock()
	if current && entry.fail == "" {
		if asOf, err := time.Parse(time.RFC3339Nano, entry.r.AsOf); err == nil && !asOf.Before(window.end) {
			if price, ok, noTrade := closedBookWindowPrice(entry.r, window, now); ok || noTrade {
				return price, ok, noTrade
			}
		}
	}
	if price, ok := lastKnownClosingTradePrice(d, "krx", code, window, day.Format("2006-01-02")); ok {
		return price, true, false
	}
	if d.RustEngine != "" {
		if response, failure := fetchDailyU9Window(ctx, d, code, date, window.end); failure == "" {
			return closedBookWindowPrice(response, window, now)
		}
	}
	return 0, false, false
}

func closedBookWindowPrice(response chartCacheResponse, window lastKnownSessionWindow, now time.Time) (float64, bool, bool) {
	if response.Verified && response.Health == "no_trade" && response.Reason == "window_no_trade" {
		return 0, false, true
	}
	if !response.Verified || response.Health != "healthy" {
		return 0, false, false
	}
	var latest chartCacheBar
	for _, bar := range response.Bars {
		if bar.Candle.Ts >= window.start.Unix() && bar.Candle.Ts < window.end.Unix() &&
			bar.Candle.Ts > latest.Candle.Ts && finiteQuoteNumber(bar.Candle.Volume) && bar.Candle.Volume > 0 &&
			lastKnownClosedPriorTrade(&bar, now) && finiteQuoteNumber(bar.Candle.Close) && bar.Candle.Close > 0 {
			latest = bar
		}
	}
	return latest.Candle.Close, latest.Candle.Close > 0, false
}

func lastKnownClosingTradePrice(d *Deps, axis, code string, window lastKnownSessionWindow, date string) (float64, bool) {
	if d.LastKnownQuotes != nil {
		records, err := d.LastKnownQuotes.ReadManyBefore("equity", "kr", []string{code}, []string{axis}, "trade", window.end.Add(time.Nanosecond))
		if record, ok := records[code][axis]; err == nil && ok {
			q, valid := lastKnownRecordDTO(record)
			if valid && q.QuotedAt != nil && q.PriceDate == date {
				if at, err := time.Parse(time.RFC3339Nano, *q.QuotedAt); err == nil && !at.Before(window.start) && !at.After(window.end) &&
					lastKnownFollowedClose(q, window.end, 0) {
					return *q.Price, true
				}
			}
		}
	}
	return 0, false
}

func fetchLastKnownClosedBook(ctx context.Context, d *Deps, axis, code string, regular, postOffhours, final lastKnownSessionWindow, execution []lastKnownSessionWindow, now time.Time) (*lastKnownOrderbookDTO, string) {
	marketCode := map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[axis]
	if d.KIS == nil || marketCode == "" {
		return nil, closedBookUnverified
	}
	var price, afterPrice float64
	var noAfterTrade bool
	if axis == "krx" {
		price, _ = lastKnownClosedBookPrice(ctx, d, axis, code, regular, now)
		if closedBookSession(final) == "after" {
			afterPrice, _, noAfterTrade = lastKnownAfterBookPrice(ctx, d, code, final, now)
		}
	} else {
		price, _ = lastKnownClosedBookPrice(ctx, d, axis, code, final, now)
	}
	if price <= 0 && afterPrice <= 0 {
		return nil, ""
	}
	raw, _, err := d.KIS.CallWithHeadersLimit(marketDataKISContext(ctx), "default", "prod", http.MethodGet,
		"/uapi/domestic-stock/v1/quotations/inquire-asking-price-exp-ccn", "FHKST01010200",
		map[string]string{"FID_COND_MRKT_DIV_CODE": marketCode, "FID_INPUT_ISCD": code}, nil, nil, 1)
	if err != nil {
		return nil, closedBookFailed
	}
	var payload struct {
		Status string            `json:"rt_cd"`
		Book   map[string]string `json:"output1"`
		Quote  struct {
			Price string `json:"stck_prpr"`
			Code  string `json:"stck_shrn_iscd"`
		} `json:"output2"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Status != "0" || payload.Book == nil {
		return nil, closedBookFailed
	}

	providerPrice, err := strconv.ParseFloat(payload.Quote.Price, 64)
	date := final.end.In(kstZone).Format("2006-01-02")
	clock := payload.Book["aspr_acpt_hour"]
	at, clockErr := time.ParseInLocation("2006-01-02 150405", date+" "+clock, kstZone)
	unverified := func(reason string) (*lastKnownOrderbookDTO, string) {
		loggedPrice := payload.Quote.Price
		if err != nil {
			loggedPrice = "invalid"
		}
		log.Printf("closed-book unverified axis=%s symbol=%s date=%s reason=%s clock=%q provider_price=%s expected_regular=%.6g expected_after=%.6g no_after_trade=%t provider_code=%q",
			axis, code, date, reason, clock, loggedPrice, price, afterPrice, noAfterTrade, payload.Quote.Code)
		return nil, closedBookUnverified
	}
	if normalizeDomesticStockCode(payload.Quote.Code) != code {
		return unverified("symbol_mismatch")
	}
	if clockErr != nil || len(clock) != 6 || clock == "000000" {
		return unverified("invalid_clock")
	}
	if err != nil || !finiteQuoteNumber(providerPrice) || providerPrice <= 0 {
		return unverified("invalid_price")
	}
	var session string
	if axis == "krx" {
		switch {
		case !at.Before(regular.start) && !at.After(regular.end),
			!postOffhours.start.IsZero() && !at.Before(postOffhours.start) && at.Before(postOffhours.end):
			if providerPrice == price {
				session = "regular"
			}
		case closedBookSession(final) == "after" && !at.Before(final.start) && !at.After(final.end):
			if providerPrice == afterPrice {
				session = "after"
			} else if at.Equal(final.start) && postOffhours.end.Equal(final.start) && providerPrice == price {
				session = "regular"
			} else if noAfterTrade && providerPrice == price {
				session = "after"
			}
		default:
			return unverified("clock_outside_session")
		}
	} else {
		var matched lastKnownSessionWindow
		for _, window := range execution {
			if !at.Before(window.start) && !at.After(window.end) &&
				(window.start.After(matched.start) || window.start.Equal(matched.start) && closedBookSession(window) == "after") {
				matched = window
			}
		}
		if matched.start.IsZero() {
			return unverified("clock_outside_session")
		}
		if providerPrice == price {
			session = closedBookSession(matched)
		}
	}
	if session == "" {
		return unverified("close_price_mismatch")
	}

	book := marketdata.Orderbook{Code: code, Market: "kr", Axis: axis, Axes: []string{axis},
		Hotime: clock, Date: at.Format("20060102"), TZ: "Asia/Seoul", RecvTs: now.UnixMilli(), Present: true}
	for i := 1; i <= 10; i++ {
		n := strconv.Itoa(i)
		ask, askErr := strconv.ParseFloat(payload.Book["askp"+n], 64)
		bid, bidErr := strconv.ParseFloat(payload.Book["bidp"+n], 64)
		askQty, aqErr := strconv.ParseInt(payload.Book["askp_rsqn"+n], 10, 64)
		bidQty, bqErr := strconv.ParseInt(payload.Book["bidp_rsqn"+n], 10, 64)
		if askErr != nil || bidErr != nil || aqErr != nil || bqErr != nil {
			return unverified("invalid_level")
		}
		book.AskPrices, book.BidPrices = append(book.AskPrices, ask), append(book.BidPrices, bid)
		book.AskVolumes, book.BidVolumes = append(book.AskVolumes, askQty), append(book.BidVolumes, bidQty)
	}
	askTotal, askErr := strconv.ParseInt(payload.Book["total_askp_rsqn"], 10, 64)
	bidTotal, bidErr := strconv.ParseInt(payload.Book["total_bidp_rsqn"], 10, 64)
	if askErr != nil || bidErr != nil || askTotal < 0 || bidTotal < 0 || !validLastKnownBook(book) {
		return unverified("invalid_book")
	}
	book.TotalAskVolume, book.TotalBidVolume = askTotal, bidTotal
	quotedAt, observedAt := at.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339Nano)
	return &lastKnownOrderbookDTO{Orderbook: book, Kind: "snapshot", Source: "kis-close-orderbook",
		QuoteAxis: axis, PriceDate: date, QuotedAt: &quotedAt, ObservedAt: &observedAt,
		StaleReason: closedBookVerified, ClosingSession: session, DisplayOnly: true}, closedBookVerified
}
