package handlers

// Last-value observations read existing native cache rows only. The internal
// snapshot route cannot fetch a provider, collect history or repair a file.
import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type RetainedHistoryReader struct {
	coreURL string
	key     []byte
}

func NewRetainedHistoryReader(coreURL string) *RetainedHistoryReader {
	path := os.Getenv("LS_COORDINATOR_AUTH_SECRET_FILE")
	if path == "" {
		path = "/run/secrets/ls_coordinator_api_gateway"
	}
	key, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return newRetainedHistoryReader(coreURL, bytes.TrimSpace(key))
}
func newRetainedHistoryReader(coreURL string, key []byte) *RetainedHistoryReader {
	if strings.TrimSpace(coreURL) == "" || len(key) < 32 {
		return nil
	}
	return &RetainedHistoryReader{coreURL: strings.TrimRight(coreURL, "/"), key: append([]byte(nil), key...)}
}
func retainedSignature(key, body []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("wts-retained-observations-v1\n"))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func lastKnownTradedSnapshot(ctx context.Context, d *Deps, market, axis, code, period, before string, now time.Time) (chartCacheResponse, bool) {
	return lastKnownTradedSnapshotAdjusted(ctx, d, market, axis, code, period, before, now, false)
}

func lastKnownTradedSnapshotAdjusted(ctx context.Context, d *Deps, market, axis, code, period, before string, now time.Time, adjusted bool) (chartCacheResponse, bool) {
	response, _, ok := lastKnownTradedSnapshotAcquired(ctx, d, market, axis, code, period, before, now, adjusted)
	return response, ok
}

// lastKnownTradedSnapshotAcquired also returns when this gateway obtained the
// stored answer: the request time of a new read, or the original read time when
// the bounded snapshot cache reuses it (a reuse is not a new acquisition).
func lastKnownTradedSnapshotAcquired(ctx context.Context, d *Deps, market, axis, code, period, before string, now time.Time, adjusted bool) (chartCacheResponse, time.Time, bool) {
	if d == nil || d.RetainedHistory == nil {
		return chartCacheResponse{}, time.Time{}, false
	}
	native, _, exchange, valid := lastKnownDailySource(d, market, axis, code, "", now)
	if !valid {
		return chartCacheResponse{}, time.Time{}, false
	}
	key := chartCacheKey{Market: market, Symbol: code, Timeframe: period, Adjusted: adjusted}
	if market == "kr" {
		key.Axis = native
		key.Session = native
	} else {
		key.Axis = exchange
		key.Session = axis
	}
	ck := projectionCloseKey{market: market, symbol: code, exchange: key.Axis, axis: "traded:" + period + ":" + key.Session + ":" + strconv.FormatBool(key.Adjusted), priceDate: before, observation: true}
	cache := d.projectionCloses
	source := map[string]string{"kr": "KIS", "us": "LS"}[market]
	requestAsOf := now
	scope, closed := lastKnownClosedSessionAt(d, market, axis, now)
	if closed {
		ck.axis += ":closed:" + scope.end.UTC().Format(time.RFC3339Nano)
		if period == "3m" && !scope.cutoff.After(now) {
			requestAsOf = scope.cutoff.Add(-time.Nanosecond)
		}
	}

	if cache != nil {
		cache.mu.Lock()
		entry, hit := cache.entries[ck]
		cache.mu.Unlock()
		if hit && !now.Before(entry.observed) && now.Before(entry.expires) {
			return chartCacheResponse{Key: key, Source: source, AsOf: requestAsOf.UTC().Format(time.RFC3339), CacheObservedAt: entry.cacheObservedAt, Bars: entry.bars}, entry.observed, true
		}
	}
	if ctx.Err() != nil {
		lastKnownReadFailed(ctx)
		return chartCacheResponse{}, time.Time{}, false
	}
	input := struct {
		Key    chartCacheKey `json:"key"`
		AsOf   string        `json:"as_of"`
		Before string        `json:"before,omitempty"`
		Limit  int           `json:"limit"`
	}{key, requestAsOf.UTC().Format(time.RFC3339), before, 2}
	if before != "" {
		input.Limit = 1
	}
	signed, _ := json.Marshal(input)
	mode := struct {
		Before string `json:"before,omitempty"`
		Limit  int    `json:"limit"`
	}{before, input.Limit}
	wire := struct {
		Key      chartCacheKey `json:"key"`
		From     string        `json:"from"`
		To       string        `json:"to"`
		AsOf     string        `json:"as_of"`
		MinBars  int           `json:"min_bars"`
		Retained any           `json:"retained_snapshot"`
	}{key, now.UTC().Format("2006-01-02"), now.UTC().Format("2006-01-02"), input.AsOf, 1, mode}
	raw, _ := json.Marshal(wire)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.RetainedHistory.coreURL+"/api/history-cache", bytes.NewReader(raw))
	if err != nil {
		lastKnownReadFailed(ctx)
		return chartCacheResponse{}, time.Time{}, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-MTD-Retained-Signature", retainedSignature(d.RetainedHistory.key, signed))
	response, err := httpClientFactory(8 * time.Second).Do(req)
	if err != nil {
		lastKnownReadFailed(ctx)
		return chartCacheResponse{}, time.Time{}, false
	}
	defer response.Body.Close()
	var out chartCacheResponse
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&out) != nil || out.Key != key || out.Source != source || out.AsOf != input.AsOf || out.Reason != "retained_traded_observations" {
		lastKnownReadFailed(ctx)
		return chartCacheResponse{}, time.Time{}, false
	}
	if cache != nil && ctx.Err() == nil {
		cache.mu.Lock()
		if cache.entries == nil {
			cache.entries = map[projectionCloseKey]projectionCloseEntry{}
		}
		expires := now.Add(5 * time.Second)
		if closed && !scope.expires.IsZero() {
			expires = scope.expires
		}
		cache.entries[ck] = projectionCloseEntry{bars: out.Bars, cacheObservedAt: out.CacheObservedAt, observed: now, expires: expires}
		cache.mu.Unlock()
	}
	return out, now, true
}

func lastKnownTradedMinute(ctx context.Context, d *Deps, market, axis, code string, now time.Time) (lastKnownPriceDTO, bool) {
	rows, ok := lastKnownTradedSnapshot(ctx, d, market, axis, code, "3m", "", now)
	if !ok {
		return lastKnownPriceDTO{}, false
	}
	scope, closed := lastKnownClosedSessionAt(d, market, axis, now)
	var latest *chartCacheBar
	for i := range rows.Bars {
		bar := &rows.Bars[i]
		c := bar.Candle
		if !finiteQuoteNumber(c.Close) || c.Close <= 0 || !finiteQuoteNumber(c.Volume) || c.Volume <= 0 || c.Ts > now.Unix() || bar.Settlement <= c.Ts {
			continue
		}
		if closed {
			start, end := time.Unix(c.Ts, 0), time.Unix(bar.Settlement, 0)
			if start.Before(scope.start) || !start.Before(scope.cutoff) || end.After(scope.cutoff) {
				continue
			}
		}
		if latest == nil || c.Ts > latest.Candle.Ts {
			latest = bar
		}
	}
	if latest == nil {
		return lastKnownPriceDTO{}, false
	}
	c := latest.Candle
	start := time.Unix(c.Ts, 0)
	end := time.Unix(latest.Settlement, 0)
	a, b := start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339)
	date := start.In(kstZone).Format("2006-01-02")
	session := ""
	if market == "us" {
		date = ussession.TradingDateAt(start)
		session = axis
	} else if declaration, ok := projectionDomesticDeclaration(); ok {
		boundary := declaration.Projections.EvaluationSessions["J"].CloseBoundary
		if closeAt, exists := declaration.Boundaries[boundary]; exists {
			at := start.In(kstZone)
			if at.Hour()*3600+at.Minute()*60+at.Second() > closeAt {
				session = "after"
			}
		}
	}
	source := "minute_observation"
	if !end.After(now) {
		source = "minute_close"
	}
	price := c.Close
	return lastKnownPriceDTO{Kind: "snapshot", Market: market, Symbol: code, QuoteAxis: axis, Price: &price, PriceDate: date, Source: source, StaleReason: "last_traded_bar", BasisStart: &a, BasisEnd: &b, BasisSession: session, CacheObservedAt: rows.CacheObservedAt, PollIntervalMs: int64(lastKnownPollInterval(ctx) / time.Millisecond), DisplayOnly: true}, true
}

// Only the prior-regular-close lookup uses the normalized trading date.
// PriceDate/QuotedAt remain the source's original display metadata, including
// old journal records that retain the ET calendar date.
func lastKnownReferenceTradingDate(quote lastKnownPriceDTO) string {
	if quote.Market == "us" && quote.QuotedAt != nil {
		if at, err := time.Parse(time.RFC3339Nano, *quote.QuotedAt); err == nil {
			return ussession.TradingDateAt(at)
		}
	}
	return quote.PriceDate
}

// The newest closed, traded regular daily bar before the reference date.
func lastKnownPriorRegularBar(bars []chartCacheBar, referenceDate string, now time.Time) *chartCacheBar {
	var latest *chartCacheBar
	for i := range bars {
		bar := &bars[i]
		c := bar.Candle
		date := time.Unix(c.Ts, 0).UTC().Format("2006-01-02")
		if date >= referenceDate || bar.State != "Closed" || bar.Settlement <= 0 || bar.Settlement > now.Unix() || !finiteQuoteNumber(c.Volume) || c.Volume <= 0 || !finiteQuoteNumber(c.Close) || c.Close <= 0 {
			continue
		}
		if latest == nil || c.Ts > latest.Candle.Ts {
			latest = bar
		}
	}
	return latest
}

func lastKnownRegularBasis(ctx context.Context, d *Deps, quote *lastKnownPriceDTO, now time.Time) {
	if quote.Price == nil || quote.PriceDate == "" {
		return
	}
	referenceDate := lastKnownReferenceTradingDate(*quote)
	quote.ReferenceTradingDate = referenceDate
	// A daytime publisher delta may still refer to the original ET date.
	// Without an available regular close, unknown is safer than that old basis.
	if referenceDate != quote.PriceDate || quote.Market == "us" && quote.QuoteAxis == "daytime" {
		quote.PreviousClose, quote.Change, quote.ChangePct = nil, nil, nil
		quote.PreviousCloseDate = ""
	}
	choose := func(bars []chartCacheBar) *chartCacheBar { return lastKnownPriorRegularBar(bars, referenceDate, now) }
	latest := choose(quote.regularBars)
	if latest == nil {
		axis := "regular"
		if quote.Market == "kr" {
			axis = "krx"
		}
		// Reuse the existing regular-history variants. Canonical D consumers
		// already store adjusted=true; missing raw cache is not missing history.
		for _, adjusted := range []bool{false, true} {
			response, ok := lastKnownTradedSnapshotAdjusted(ctx, d, quote.Market, axis, quote.Symbol, "D", referenceDate, now, adjusted)
			if ok {
				latest = choose(response.Bars)
			}
			if latest != nil {
				break
			}
		}
	}
	if latest != nil {
		previous := latest.Candle.Close
		change := *quote.Price - previous
		rate := change / previous * 100
		quote.PreviousClose, quote.Change, quote.ChangePct = &previous, &change, &rate
		quote.PreviousCloseDate = time.Unix(latest.Candle.Ts, 0).UTC().Format("2006-01-02")
	}
}

// A date label is not a trade. This restriction is for display observations;
// stored/provider zero-volume rows and valuation contracts are unchanged.
func dailyDisplayTradeEvidence(bar chartCacheBar, market string, at time.Time) bool {
	if finiteQuoteNumber(bar.Candle.Volume) && bar.Candle.Volume > 0 {
		return true
	}
	if bar.QuotedAt == nil {
		return false
	}
	quoted, err := time.Parse(time.RFC3339Nano, *bar.QuotedAt)
	if err != nil || quoted.After(at) {
		return false
	}
	date := quoted.In(kstZone).Format("2006-01-02")
	if market == "us" {
		date = ussession.TradingDateAt(quoted)
	}
	return date == time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02")
}

// A bar label is an interval start, not an invented exact trade time. Native
// trades at/after that label retain priority; same-interval bar corrections can
// replace an earlier received bar. Receipt time never ranks different records.
func lastKnownBarAfter(candidate, current lastKnownPriceDTO) (bool, bool) {
	if candidate.BasisStart == nil && current.BasisStart == nil {
		return false, false
	}
	if candidate.PriceDate != current.PriceDate {
		return candidate.PriceDate > current.PriceDate, true
	}
	stamp := func(q lastKnownPriceDTO) time.Time {
		p := q.BasisStart
		if p == nil {
			p = q.QuotedAt
		}
		if p != nil {
			if at, e := time.Parse(time.RFC3339Nano, *p); e == nil {
				return at
			}
		}
		return time.Time{}
	}
	a, b := stamp(candidate), stamp(current)
	if a.Equal(b) {
		if (candidate.QuotedAt != nil) != (current.QuotedAt != nil) {
			return candidate.QuotedAt != nil, true
		}
		return candidate.BasisStart != nil, true
	}
	return a.After(b), true
}
