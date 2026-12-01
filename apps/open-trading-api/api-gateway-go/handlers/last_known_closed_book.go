package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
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

func closedBookWindows(d *Deps, axis string, scope lastKnownClosedSession) (lastKnownSessionWindow, lastKnownSessionWindow) {
	regular := lastKnownSessionWindow{axis: axis, start: scope.start, end: scope.end}
	final := regular
	if axis != "krx" {
		final = lastKnownSessionWindow{}
	}
	_, execution := lastKnownSessionWindows(d, "kr", scope.end.In(kstZone).Format("2006-01-02"))
	for _, window := range execution {
		if axis != "unified" && window.axis != axis || axis == "krx" && window.phase != "krx_aftermarket" {
			continue
		}
		if window.end.After(final.end) || window.end.Equal(final.end) && window.start.Before(final.start) {
			final = window
		}
	}
	return regular, final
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
	regular, final := closedBookWindows(d, axis, scope)
	if final.end.IsZero() || now.Before(final.end) {
		return stored
	}
	date := final.end.In(kstZone).Format("2006-01-02")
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
		entry.book, entry.reason = fetchLastKnownClosedBook(ctx, d, axis, code, regular, final, now)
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
	date := window.end.In(kstZone)
	before := date.AddDate(0, 0, 1).Format("2006-01-02")
	for _, adjusted := range []bool{false, true} {
		response, ok := lastKnownTradedSnapshotAdjusted(ctx, d, "kr", axis, code, "D", before, now, adjusted)
		if !ok {
			continue
		}
		for _, bar := range response.Bars {
			day := time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02")
			if day == date.Format("2006-01-02") && lastKnownClosedPriorTrade(&bar, now) &&
				finiteQuoteNumber(bar.Candle.Close) && bar.Candle.Close > 0 {
				return bar.Candle.Close, true
			}
		}
	}
	return 0, false
}

func lastKnownAfterBookPrice(d *Deps, code string, window lastKnownSessionWindow, now time.Time) (float64, bool) {
	date := window.end.In(kstZone).Format("2006-01-02")
	key := dailyU9Key(d, code, window.end.In(kstZone).Format("20060102"))
	dailyU9Store.Lock()
	entry, found := dailyU9Store.entries[key]
	state := dailyU9Store.dates[key]
	current := found && state != nil && entry.gen == state.gen
	dailyU9Store.Unlock()
	if current && entry.fail == "" && entry.r.Verified && entry.r.Health == "healthy" {
		if asOf, err := time.Parse(time.RFC3339Nano, entry.r.AsOf); err == nil && !asOf.Before(window.end) {
			var latest chartCacheBar
			for _, bar := range entry.r.Bars {
				if bar.Candle.Ts >= window.start.Unix() && bar.Candle.Ts < window.end.Unix() &&
					bar.Candle.Ts > latest.Candle.Ts && finiteQuoteNumber(bar.Candle.Volume) && bar.Candle.Volume > 0 &&
					lastKnownClosedPriorTrade(&bar, now) && finiteQuoteNumber(bar.Candle.Close) && bar.Candle.Close > 0 {
					latest = bar
				}
			}
			if latest.Candle.Close > 0 {
				return latest.Candle.Close, true
			}
		}
	}
	if d.LastKnownQuotes != nil {
		records, err := d.LastKnownQuotes.ReadManyBefore("equity", "kr", []string{code}, []string{"krx"}, "trade", window.end.Add(time.Nanosecond))
		if record, ok := records[code]["krx"]; err == nil && ok {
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

func fetchLastKnownClosedBook(ctx context.Context, d *Deps, axis, code string, regular, final lastKnownSessionWindow, now time.Time) (*lastKnownOrderbookDTO, string) {
	marketCode := map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[axis]
	if d.KIS == nil || marketCode == "" {
		return nil, closedBookUnverified
	}
	var price, afterPrice float64
	if axis == "krx" {
		price, _ = lastKnownClosedBookPrice(ctx, d, axis, code, regular, now)
		if closedBookSession(final) == "after" {
			afterPrice, _ = lastKnownAfterBookPrice(d, code, final, now)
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
	window := final
	if axis == "krx" {
		if closedBookSession(final) == "after" && !at.Before(final.start) {
			price = afterPrice
		} else {
			window = regular
		}
	}
	if err != nil || price <= 0 || providerPrice != price || normalizeDomesticStockCode(payload.Quote.Code) != code ||
		clockErr != nil || len(clock) != 6 || at.Before(window.start) || at.After(window.end) {
		return nil, closedBookUnverified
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
			return nil, closedBookUnverified
		}
		book.AskPrices, book.BidPrices = append(book.AskPrices, ask), append(book.BidPrices, bid)
		book.AskVolumes, book.BidVolumes = append(book.AskVolumes, askQty), append(book.BidVolumes, bidQty)
	}
	askTotal, askErr := strconv.ParseInt(payload.Book["total_askp_rsqn"], 10, 64)
	bidTotal, bidErr := strconv.ParseInt(payload.Book["total_bidp_rsqn"], 10, 64)
	if askErr != nil || bidErr != nil || askTotal < 0 || bidTotal < 0 || !validLastKnownBook(book) {
		return nil, closedBookUnverified
	}
	book.TotalAskVolume, book.TotalBidVolume = askTotal, bidTotal
	quotedAt, observedAt := at.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339Nano)
	return &lastKnownOrderbookDTO{Orderbook: book, Kind: "snapshot", Source: "kis-close-orderbook",
		QuoteAxis: axis, PriceDate: date, QuotedAt: &quotedAt, ObservedAt: &observedAt,
		StaleReason: closedBookVerified, ClosingSession: closedBookSession(window), DisplayOnly: true}, closedBookVerified
}
