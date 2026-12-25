package handlers

// Last-value observations read existing native cache rows only. The internal
// snapshot route cannot fetch a provider, collect history or repair a file.
import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/hmacauth"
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
	key, err := hmacauth.LoadSecretFile(path)
	if err != nil {
		return nil
	}
	return newRetainedHistoryReader(coreURL, key)
}
func newRetainedHistoryReader(coreURL string, key []byte) *RetainedHistoryReader {
	if strings.TrimSpace(coreURL) == "" || len(key) < 32 {
		return nil
	}
	return &RetainedHistoryReader{coreURL: strings.TrimRight(coreURL, "/"), key: append([]byte(nil), key...)}
}
func retainedSignature(key, body []byte) string {
	payload := make([]byte, 0, len("wts-retained-observations-v1\n")+len(body))
	payload = append(payload, "wts-retained-observations-v1\n"...)
	payload = append(payload, body...)
	return hmacauth.SignHex(key, payload)
}

func lastKnownTradedSnapshot(ctx context.Context, d *Deps, market, axis, code, period, before string, now time.Time) (chartCacheResponse, bool) {
	return lastKnownTradedSnapshotAdjusted(ctx, d, market, axis, code, period, before, now, false)
}

func lastKnownTradedSnapshotAdjusted(ctx context.Context, d *Deps, market, axis, code, period, before string, now time.Time, adjusted bool) (chartCacheResponse, bool) {
	response, _, ok := lastKnownTradedSnapshotAcquired(ctx, d, market, axis, code, period, before, now, adjusted)
	return response, ok
}

// One retained read per key at a time; joiners take its answer, its failure
// state, and when it was obtained.
type retainedReadFlight struct {
	done     chan struct{}
	response chartCacheResponse
	acquired time.Time
	ok       bool
	reason   string
}

// lastKnownTradedSnapshotAcquired also returns when this gateway obtained the
// stored answer: the request time of a new read (also for requests that joined
// that read), or the original read time when the bounded snapshot cache reuses
// it (a reuse is not a new acquisition).
func lastKnownTradedSnapshotAcquired(ctx context.Context, d *Deps, market, axis, code, period, before string, now time.Time, adjusted bool) (result chartCacheResponse, acquired time.Time, validResult bool) {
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

	state, _ := ctx.Value(lastKnownReadStateKey{}).(*lastKnownReadState)
	storedOnly := state != nil && state.storedOnly
	if state != nil {
		// The earlier read already supplied the value and pending status.
		// Optional later reads cannot start after this display budget expires.
		if state.dailyFinalityReason == dailyFinalityPending && ctx.Err() != nil {
			return chartCacheResponse{}, time.Time{}, false
		}
		if pending, ok := state.pendingDailyReads[ck]; ok {
			return pending, now, true
		}
	}
	var finalityReason string
	defer func() {
		lastKnownFinalityOutcome(state, finalityReason)
		if state == nil {
			return
		}
		state.retainedFailed = state.retainedFailed || !validResult
		state.failed = state.failed || !validResult
		if finalityReason == dailyFinalityPending || result.staleDailyThrough != 0 {
			if state.pendingDailyReads == nil {
				state.pendingDailyReads = make(map[projectionCloseKey]chartCacheResponse)
			}
			state.pendingDailyReads[ck] = result
		}
	}()

	if cache != nil {
		flightKey := ck
		if storedOnly && closed && market == "kr" && key.Axis == "J" && !adjusted && period == "D" && before == "" {
			// A display poll that can revalidate an old tail must not join a
			// bootstrap that can only return the old file.
			flightKey.axis += ":stored-only"
		}
		cache.mu.Lock()
		entry, hit := cache.entries[ck]
		if hit && !now.Before(entry.observed) && now.Before(entry.expires) {
			cache.mu.Unlock()
			finalityReason = entry.reason
			return chartCacheResponse{Key: key, Source: source, AsOf: requestAsOf.UTC().Format(time.RFC3339), CacheObservedAt: entry.cacheObservedAt, Bars: entry.bars, staleDailyThrough: entry.staleDailyThrough}, entry.observed, true
		}
		if flight := cache.retainedFlights[flightKey]; flight != nil {
			cache.mu.Unlock()
			select {
			case <-ctx.Done():
				return chartCacheResponse{}, time.Time{}, false
			case <-flight.done:
				finalityReason = flight.reason
				return flight.response, flight.acquired, flight.ok
			}
		}
		flight := &retainedReadFlight{done: make(chan struct{})}
		if cache.retainedFlights == nil {
			cache.retainedFlights = map[projectionCloseKey]*retainedReadFlight{}
		}
		cache.retainedFlights[flightKey] = flight
		cache.mu.Unlock()
		defer func() {
			cache.mu.Lock()
			flight.response, flight.acquired, flight.ok = result, acquired, validResult
			flight.reason = finalityReason
			delete(cache.retainedFlights, flightKey)
			close(flight.done)
			cache.mu.Unlock()
		}()
	}
	if ctx.Err() != nil {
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
	readRetained := func(ctx context.Context, readKey chartCacheKey) (chartCacheResponse, bool) {
		query, envelope := input, wire
		query.Key, envelope.Key = readKey, readKey
		signed, _ := json.Marshal(query)
		raw, _ := json.Marshal(envelope)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.RetainedHistory.coreURL+"/api/history-cache", bytes.NewReader(raw))
		if err != nil {
			return chartCacheResponse{}, false
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-MTD-Retained-Signature", retainedSignature(d.RetainedHistory.key, signed))
		response, err := httpClientFactory(8 * time.Second).Do(req)
		if err != nil {
			return chartCacheResponse{}, false
		}
		defer response.Body.Close()
		var out chartCacheResponse
		if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&out) != nil || out.Key != readKey || out.Source != source || out.AsOf != input.AsOf || out.Reason != "retained_traded_observations" {
			return chartCacheResponse{}, false
		}
		return out, true
	}
	out, ok := readRetained(ctx, key)
	if !ok {
		return chartCacheResponse{}, time.Time{}, false
	}
	if closed && market == "kr" && period == "D" && before == "" {
		var target *chartCacheBar
		var latestTs int64
		for i := range out.Bars {
			bar := &out.Bars[i]
			if bar.Candle.Ts > latestTs {
				latestTs = bar.Candle.Ts
			}
			if bar.Settlement > 0 && bar.Settlement <= now.Unix() && (target == nil || bar.Candle.Ts > target.Candle.Ts) {
				target = bar
			}
		}
		if target != nil {
			observed := retainedFileObservation(out)
			stale := key.Axis == "J" && !adjusted &&
				time.Unix(latestTs, 0).UTC().Format("2006-01-02") < scope.end.In(kstZone).Format("2006-01-02") &&
				!observed.IsZero() && observed.Before(scope.end)
			if stale {
				// The adjusted canonical file may already cover this close.
				// Check the signed observation before starting a collection.
				canonicalKey := key
				canonicalKey.Adjusted = true
				if canonical, ok := readRetained(ctx, canonicalKey); ok && len(canonical.Bars) > 0 &&
					!retainedFileObservation(canonical).Before(scope.end) {
					stale = false
				}
			}
			if stale && storedOnly {
				out.staleDailyThrough = target.Candle.Ts
			} else if target.State != "Closed" || stale {
				// The normal query collects this exact native coordinate. For
				// stale tails, the signed read verifies the refreshed file clock.
				if stale {
					out.staleDailyThrough = target.Candle.Ts
				}
				refresh := func(lookup context.Context) (chartCacheResponse, bool) {
					fresh, ok := refreshRetainedDaily(lookup, d, key, *target, now, stale)
					if ok && stale {
						fresh, ok = readRetained(lookup, key)
						ok = ok && !retainedFileObservation(fresh).Before(scope.end)
					}
					return fresh, ok
				}
				entry := awaitDailyFinality(ctx, cache, ck, out, now, scope.expires, refresh)
				out.Bars, out.CacheObservedAt = entry.bars, entry.cacheObservedAt
				out.staleDailyThrough, finalityReason = entry.staleDailyThrough, entry.reason
				return out, entry.observed, true
			}
		}
	}
	cachePreReference := true
	if closed && market == "kr" && period == "D" && before != "" && len(out.Bars) > 0 {
		target, known := lastKnownPreviousConfirmedDate(d, market, axis, before)
		if !known {
			target, known = lastKnownPreviousBusinessDate(before)
		}
		latest := ""
		for _, bar := range out.Bars {
			if date := time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02"); date > latest {
				latest = date
			}
		}
		// A stale pre-reference basis snapshot must not hide a later refreshed
		// own-axis file (e.g. right after a daily finality refresh).
		if known && latest != "" && latest < target {
			cachePreReference = false
		}
	}
	if cache != nil && ctx.Err() == nil && out.staleDailyThrough == 0 && cachePreReference {
		cache.mu.Lock()
		if cache.entries == nil {
			cache.entries = map[projectionCloseKey]projectionCloseEntry{}
		}
		expires := now.Add(5 * time.Second)
		if closed && !scope.expires.IsZero() {
			expires = scope.expires
		}
		// A closed display cache acquired before finality must be revisited
		// at the core's boundary; no gateway copy of the 06:00 constant.
		if closed && market == "kr" && period == "D" {
			for _, bar := range out.Bars {
				boundary := time.Unix(bar.Settlement, 0)
				if bar.Settlement > 0 && now.Before(boundary) && boundary.Before(expires) {
					expires = boundary
				}
			}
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
			if market == "kr" && axis == "krx" && start.After(scope.end) {
				continue
			}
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
	if closed && market == "kr" && axis == "krx" && start.Equal(scope.end) &&
		latest.State == "Closed" && !end.After(now) {
		return lastKnownPriceDTO{Kind: "snapshot", Market: market, Symbol: code, QuoteAxis: axis,
			Price: &price, PriceDate: date, QuotedAt: &a, Source: "daily_close", StaleReason: "official_daily_close", DisplayOnly: true}, true
	}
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

// Find the latest trade before testing finality. A newer provisional trade
// supersedes older dates as evidence of which regular close is needed.
func lastKnownPriorRegularTrade(bars []chartCacheBar, referenceDate string) *chartCacheBar {
	var latest *chartCacheBar
	for i := range bars {
		bar := &bars[i]
		c := bar.Candle
		date := time.Unix(c.Ts, 0).UTC().Format("2006-01-02")
		if date >= referenceDate || !finiteQuoteNumber(c.Volume) || c.Volume <= 0 || !finiteQuoteNumber(c.Close) || c.Close <= 0 {
			continue
		}
		if latest == nil || c.Ts > latest.Candle.Ts {
			latest = bar
		}
	}
	return latest
}

func lastKnownClosedPriorTrade(bar *chartCacheBar, now time.Time) bool {
	return bar != nil && bar.State == "Closed" && bar.Settlement > 0 && bar.Settlement <= now.Unix()
}

func lastKnownPriorRegularBar(bars []chartCacheBar, referenceDate string, now time.Time) *chartCacheBar {
	latest := lastKnownPriorRegularTrade(bars, referenceDate)
	if lastKnownClosedPriorTrade(latest, now) {
		return latest
	}
	return nil
}

// The newest stored row before the reference date, only if it is itself an
// eligible prior regular bar: an older eligible row behind a newer row that is
// not final yet (KR rows are Closed only after the post-boundary receipt) does
// not stand for the prior regular close.
func lastKnownNewestPriorRegularBar(bars []chartCacheBar, referenceDate string, now time.Time) *chartCacheBar {
	var newest *chartCacheBar
	for i := range bars {
		date := time.Unix(bars[i].Candle.Ts, 0).UTC().Format("2006-01-02")
		if date < referenceDate && (newest == nil || bars[i].Candle.Ts > newest.Candle.Ts) {
			newest = &bars[i]
		}
	}
	if newest == nil || lastKnownPriorRegularBar([]chartCacheBar{*newest}, referenceDate, now) == nil {
		return nil
	}
	return newest
}

func lastKnownRegularBasis(ctx context.Context, d *Deps, quote *lastKnownPriceDTO, now time.Time, staleThrough int64) {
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
	closed := lastKnownEvaluationClosed(d, quote.Market, quote.QuoteAxis, now)
	strict := d != nil && closed
	previousDate, dateKnown := "", false
	if strict {
		previousDate, dateKnown = lastKnownPreviousConfirmedDate(d, quote.Market, quote.QuoteAxis, referenceDate)
		if !dateKnown {
			previousDate, dateKnown = lastKnownPreviousBusinessDate(referenceDate)
		}
	}
	var latest *chartCacheBar
	consider := func(bars []chartCacheBar) {
		bar := lastKnownPriorRegularTrade(bars, referenceDate)
		if dateKnown && bar != nil && time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02") != previousDate {
			bar = nil
		}
		if bar == nil || (staleThrough != 0 && bar.Candle.Ts <= staleThrough) {
			return
		}
		if latest == nil || bar.Candle.Ts > latest.Candle.Ts ||
			(bar.Candle.Ts == latest.Candle.Ts && !lastKnownClosedPriorTrade(latest, now) && lastKnownClosedPriorTrade(bar, now)) {
			latest = bar
		}
	}
	axes := []string{"regular"}
	regularAxis := "regular"
	if quote.Market == "kr" {
		regularAxis = quote.QuoteAxis
		switch regularAxis {
		case "krx", "nxt", "unified":
		default:
			regularAxis = "krx"
		}
		if !strict {
			// Open-axis legacy basis keeps its existing KRX coordinate.
			axes = []string{"krx"}
		} else {
			// Strict closed-axis basis stays on the quote's own axis. A missing
			// retained row must leave previousBasisResolved false so the caller
			// can query the own-axis official daily close.
			axes = []string{regularAxis}
		}
	}
	// In strict closed-axis mode, regularBars comes from the KRX regular file;
	// never use it as a unified or NXT basis. Legacy open-axis callers without a
	// closed calendar keep their existing KRX coordinate behavior.
	if !(strict && quote.Market == "kr" && regularAxis != "krx") {
		consider(quote.regularBars)
	}
	// Compare the raw and canonical variants even when the raw file had a
	// candidate. At equal finality and date, the first (raw) result wins.
	for _, axis := range axes {
		for _, adjusted := range []bool{false, true} {
			if response, ok := lastKnownTradedSnapshotAdjusted(ctx, d, quote.Market, axis, quote.Symbol, "D", referenceDate, now, adjusted); ok {
				consider(response.Bars)
			}
		}
	}
	if lastKnownClosedPriorTrade(latest, now) {
		previous := latest.Candle.Close
		change := *quote.Price - previous
		rate := change / previous * 100
		quote.PreviousClose, quote.Change, quote.ChangePct = &previous, &change, &rate
		quote.PreviousCloseDate = time.Unix(latest.Candle.Ts, 0).UTC().Format("2006-01-02")
		quote.previousBasisResolved = true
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

func retainedFileObservation(response chartCacheResponse) time.Time {
	if response.CacheObservedAt == nil {
		return time.Time{}
	}
	at, _ := time.Parse(time.RFC3339Nano, *response.CacheObservedAt)
	return at
}

// Finality repair requires the original row to have settled. Freshness repair
// verifies the file clock separately because the collection response has no clock.
func refreshRetainedDaily(ctx context.Context, d *Deps, key chartCacheKey, target chartCacheBar, now time.Time, stale bool) (chartCacheResponse, bool) {
	date := time.Unix(target.Candle.Ts, 0).UTC().Format("2006-01-02")
	input := struct {
		Key     chartCacheKey `json:"key"`
		From    string        `json:"from"`
		To      string        `json:"to"`
		AsOf    string        `json:"as_of"`
		MinBars int           `json:"min_bars"`
	}{key, date, now.In(kstZone).Format("2006-01-02"), now.UTC().Format(time.RFC3339), 1}
	raw, _ := json.Marshal(input)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.RetainedHistory.coreURL+"/api/history-cache", bytes.NewReader(raw))
	if err != nil {
		return chartCacheResponse{}, false
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := httpClientFactory(chartCoreTimeout).Do(req)
	if err != nil {
		return chartCacheResponse{}, false
	}
	defer response.Body.Close()
	var out chartCacheResponse
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&out) != nil || out.Key != key || out.Source != "KIS" || out.AsOf != input.AsOf {
		return chartCacheResponse{}, false
	}
	if out.Health == "query_failed" {
		return out, false
	}
	if stale {
		return out, out.Health == "healthy" && out.Verified
	}
	for _, bar := range out.Bars {
		if bar.Candle.Ts == target.Candle.Ts && bar.State == "Closed" && bar.Settlement == target.Settlement && finiteQuoteNumber(bar.Candle.Close) && bar.Candle.Close > 0 {
			return out, true
		}
	}
	return chartCacheResponse{}, false
}
