package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/intraday"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

// Provider identity and calendar interpretation are inputs; transport, row
// validation and pending-result handling are identical for both markets.
type chartSeriesPolicy struct {
	provider   string
	minuteDate func(time.Time) string
	session    func(time.Time) string
}

var chartSeriesPolicies = map[string]chartSeriesPolicy{
	"kr": {provider: "KIS", minuteDate: func(at time.Time) string { return at.In(kstZone).Format("2006-01-02") }},
	"us": {provider: "LS", minuteDate: func(at time.Time) string { return ussession.At(at).TradingDate },
		session: func(at time.Time) string { return string(ussession.At(at).Code) }},
}

type chartSeriesRequest struct {
	Key                chartCacheKey             `json:"key"`
	From               string                    `json:"from"`
	To                 string                    `json:"to"`
	AsOf               string                    `json:"as_of"`
	MinBars            int                       `json:"min_bars"`
	Control            *minuteWire               `json:"control,omitempty"`
	Desk               *deskHistoryRequest       `json:"desk,omitempty"`
	DisplayAcquisition *minuteAcquisitionRequest `json:"display_acquisition,omitempty"`
}

type chartWindowPlan struct {
	oldest, newest time.Time
	count          int
	truncated      bool
}

// Calendar/session readers supply the number of started slots for each date.
// Zero means no eligible input; neither market invents weekday/open-day rules.
func planChartWindow(start *time.Time, end time.Time, wanted, capacity int, slotsFor func(time.Time) (int, error)) (plan chartWindowPlan, err error) {
	slots := 0
	for day := end; start == nil || !day.Before(*start); day = day.AddDate(0, 0, -1) {
		n, readErr := slotsFor(day)
		if readErr != nil {
			return plan, readErr
		}
		if n == 0 {
			continue
		}
		if capacity > 0 && slots+n > capacity {
			plan.truncated = true
			break
		}
		if plan.count == 0 {
			plan.newest = day
		}
		plan.oldest = day
		plan.count++
		slots += n
		if wanted > 0 && plan.count == wanted {
			break
		}
	}
	return plan, nil
}

func planChartRequest(ctx context.Context, key chartCacheKey, start, end, now time.Time) chartSeriesRequest {
	in := chartSeriesRequest{Key: key, From: start.Format("2006-01-02"), To: end.Format("2006-01-02"), AsOf: now.UTC().Format(time.RFC3339), MinBars: 1}
	if entry, ok := ctx.Value(minuteContextKey{}).(*minuteEntry); ok {
		in.Control = &entry.wire
	}
	return in
}

// Reuse only validated minute responses, with the same short window for both
// provider adapters. Explicit revalidation always reaches the source. As-of and
// control IDs are request metadata, never cache identity or renewed authority.
var chartMinuteCacheTTL = 20 * time.Second

type chartMinuteCacheEntry struct {
	at  time.Time
	out chartCacheResponse
}
type chartMinuteFlight struct {
	gate  chan struct{}
	users int
}

var chartMinuteCache = struct {
	sync.Mutex
	entries map[string]chartMinuteCacheEntry
	flights map[string]*chartMinuteFlight
}{entries: map[string]chartMinuteCacheEntry{}, flights: map[string]*chartMinuteFlight{}}

func chartSeriesCacheKey(d *Deps, in chartSeriesRequest, now time.Time) string {
	in.AsOf, in.Control, in.DisplayAcquisition = "", nil, nil
	body, _ := json.Marshal(in)
	// A prior minute/session's current-bar facts cannot serve the next one.
	return d.RustEngine + "|" + now.UTC().Truncate(time.Minute).Format(time.RFC3339) + "|" + string(body)
}

func chartSeriesReusable(entry chartMinuteCacheEntry, now time.Time) bool {
	acquired, err := time.Parse(time.RFC3339, entry.out.AsOf)
	if time.Since(entry.at) >= chartMinuteCacheTTL || err != nil || acquired.After(now) ||
		!acquired.Truncate(time.Minute).Equal(now.Truncate(time.Minute)) {
		return false
	}
	if len(entry.out.DeskChartResponse) > 0 {
		var body struct {
			Desk struct {
				ValidUntil *int64 `json:"valid_until"`
			} `json:"desk_chart"`
		}
		if json.Unmarshal(entry.out.DeskChartResponse, &body) != nil ||
			(body.Desk.ValidUntil != nil && now.Unix() >= *body.Desk.ValidUntil) {
			return false
		}
	}
	return true
}

func serveChartSeriesCached(ctx context.Context, d *Deps, in chartSeriesRequest, now time.Time) (chartCacheResponse, string) {
	if ctx.Err() != nil {
		return chartCacheResponse{}, "조회 취소"
	}
	if option, ok := ctx.Value(minuteAcquisitionContextKey{}).(*minuteAcquisitionRequest); ok && d != nil {
		return serveMinuteAcquisition(ctx, d, in, now, option)
	}
	if d == nil || !strings.HasSuffix(in.Key.Timeframe, "m") || chartMinuteCacheTTL <= 0 || (in.Desk != nil && in.Desk.Validation != "") {
		return serveChartSeries(ctx, d, in, now)
	}
	started := time.Now()
	serveNow := func() time.Time { return now.Add(time.Since(started)) }
	key := chartSeriesCacheKey(d, in, now)
	chartMinuteCache.Lock()
	if entry, ok := chartMinuteCache.entries[key]; ok && chartSeriesReusable(entry, serveNow()) {
		chartMinuteCache.Unlock()
		return entry.out, ""
	}
	flight := chartMinuteCache.flights[key]
	if flight == nil {
		flight = &chartMinuteFlight{gate: make(chan struct{}, 1)}
		chartMinuteCache.flights[key] = flight
	}
	flight.users++
	chartMinuteCache.Unlock()
	defer func() {
		chartMinuteCache.Lock()
		flight.users--
		if flight.users == 0 {
			delete(chartMinuteCache.flights, key)
		}
		chartMinuteCache.Unlock()
	}()
	select {
	case flight.gate <- struct{}{}:
		defer func() { <-flight.gate }()
	case <-ctx.Done():
		return chartCacheResponse{}, "조회 취소"
	}
	if ctx.Err() != nil {
		return chartCacheResponse{}, "조회 취소"
	}
	chartMinuteCache.Lock()
	if entry, ok := chartMinuteCache.entries[key]; ok && chartSeriesReusable(entry, serveNow()) {
		chartMinuteCache.Unlock()
		return entry.out, ""
	}
	chartMinuteCache.Unlock()
	out, failure := serveChartSeries(ctx, d, in, now)
	storeChartSeriesResult(ctx, d, in, now, out, failure)
	return out, failure
}

func storeChartSeriesResult(ctx context.Context, d *Deps, in chartSeriesRequest, now time.Time, out chartCacheResponse, failure string) {
	key := chartSeriesCacheKey(d, in, now)
	cacheable := (out.Acquisition == nil || out.Acquisition.State == "finished") && failure == "" && out.Verified && out.Health != "query_failed" && out.Health != "unverified" && ctx.Err() == nil
	if cacheable && in.Desk != nil {
		decoded, decodeError := decodeOverseasChart(out.DeskChartResponse, in.Key.Symbol, in.Key.Timeframe, in.Key.Session)
		cacheable = decodeError == "" && decoded.Symbol == in.Key.Symbol && decoded.Period == in.Key.Timeframe && decoded.Session == in.Key.Session && decoded.DeskChart != nil
	}
	if cacheable {
		chartMinuteCache.Lock()
		if len(chartMinuteCache.entries) >= 256 {
			oldestKey := ""
			var oldest time.Time
			for k, entry := range chartMinuteCache.entries {
				if oldestKey == "" || entry.at.Before(oldest) {
					oldestKey, oldest = k, entry.at
				}
			}
			delete(chartMinuteCache.entries, oldestKey)
		}
		chartMinuteCache.entries[key] = chartMinuteCacheEntry{time.Now(), out}
		chartMinuteCache.Unlock()
	}
}

func serveChartSeries(ctx context.Context, d *Deps, in chartSeriesRequest, now time.Time) (chartCacheResponse, string) {
	var out chartCacheResponse
	policy, ok := chartSeriesPolicies[in.Key.Market]
	if !ok || d == nil || d.RustEngine == "" {
		return out, "core-engine 미설정"
	}
	body, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(d.RustEngine, "/")+"/api/history-cache", bytes.NewReader(body))
	if err != nil {
		return out, "요청 생성 실패"
	}
	req.Header.Set("Content-Type", "application/json")
	body, status, err := readChartResponse(req, 30*time.Second)
	if err != nil {
		return out, "시세 조회 실패"
	}
	if status != http.StatusOK {
		if in.DisplayAcquisition != nil {
			out.HTTPStatus = status
			return out, "시세 조회 실패"
		}
		log.Printf("history cache %v: HTTP %d", in.Key, status)
		return out, "시세 조회 실패"
	}
	if json.Unmarshal(body, &out) != nil || out.Key != in.Key || out.Source != policy.provider || out.AsOf != in.AsOf || out.Bars == nil || out.Health == "" {
		return chartCacheResponse{}, "시세 응답 확인 실패"
	}
	if in.DisplayAcquisition != nil && !(out.Acquisition == nil && !out.Verified && out.Reason == "history_consumer_expired") {
		a := out.Acquisition
		if a == nil || a.Contract != "minute_first_page_v1" || !oneOf(a.State, "partial", "finished", "failed", "expired") ||
			a.Generation != in.DisplayAcquisition.RequestGeneration || a.Deadline != in.DisplayAcquisition.AcquisitionControl.Deadline ||
			a.Revision < 1 || a.Revision > 2 || a.ID == "" || a.Calls != out.ProviderCalls ||
			(a.State == "partial" && (a.Continuation == nil || out.Verified ||
				a.Complete || a.PaginationComplete || (len(out.MinuteDisplay) > 0 && string(out.MinuteDisplay) != "null"))) {
			return chartCacheResponse{}, "시세 응답 확인 실패"
		}
	}
	previous := int64(0)
	minute := strings.HasSuffix(in.Key.Timeframe, "m")
	first, _ := time.Parse("2006-01-02", in.From)
	last, _ := time.Parse("2006-01-02", in.To)
	for _, bar := range out.Bars {
		c := bar.Candle
		at := time.Unix(c.Ts, 0)
		date := chartPeriodDate(at.UTC(), in.Key.Timeframe)
		future := at.UTC().Format("2006-01-02") > policy.minuteDate(now)
		if minute {
			date, future = policy.minuteDate(at), c.Ts > now.Unix()
		}
		// Desk days/to are resolved by core; the transport from/to are placeholders.
		if c.Ts <= previous || future || (in.Desk == nil && (date < chartPeriodDate(first, in.Key.Timeframe) || date > chartPeriodDate(last, in.Key.Timeframe))) ||
			(policy.session != nil && minute && in.Key.Session != "all" && policy.session(at) != in.Key.Session) ||
			!finiteQuoteNumber(c.Open) || !finiteQuoteNumber(c.High) || !finiteQuoteNumber(c.Low) || !finiteQuoteNumber(c.Close) || !finiteQuoteNumber(c.Volume) ||
			c.Open <= 0 || c.High <= 0 || c.Low <= 0 || c.Close <= 0 || c.Volume < 0 ||
			(c.Volume > 0 && (c.High < c.Open || c.High < c.Close || c.Low > c.Open || c.Low > c.Close)) ||
			(bar.State != "Closed" && bar.State != "Forming") || (bar.State == "Closed" && bar.Settlement > now.Unix()) {
			return chartCacheResponse{}, "봉 확인 실패"
		}
		if minute && bar.QuotedAt != nil {
			quoted, err := time.Parse(time.RFC3339Nano, *bar.QuotedAt)
			width, parseErr := time.ParseDuration(in.Key.Timeframe)
			if err != nil || parseErr != nil || quoted.Before(at) || !quoted.Before(at.Add(width)) || quoted.After(now) {
				return chartCacheResponse{}, "체결 시각 확인 실패"
			}
		}
		previous = c.Ts
	}
	if minute && (out.Reason == "history_backfill_in_progress" || out.Reason == "history_consumer_expired" || out.Reason == "history_call_budget_exhausted") {
		count := len(out.Bars)
		out.BackfillBars = &count
	}

	return out, ""
}

// Both provider adapters own their decoder and status semantics, while one
// transport owns cancellation, timeout, body reads and connection cleanup.
func readChartResponse(req *http.Request, timeout time.Duration) ([]byte, int, error) {
	resp, err := httpClientFactory(timeout).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if req.Context().Err() != nil {
		return nil, resp.StatusCode, req.Context().Err()
	}
	return body, resp.StatusCode, err
}

// Expiry withdraws current-use authority, never historical observations.
func applyChartExpiry(out map[string]any) {
	out["current_bar_state"] = "missing_retryable"
	out["current_bar_ts"] = nil
	out["current_bar_finality"] = nil
	out["provider_finality"] = "unknown"
	out["current_bar_capture_coverage"] = nil
	out["expected_bucket"] = ""
	out["stale"] = true
	out["stale_reason"] = overseasChartAppendReason(out["stale_reason"], "cache_authority_expired")
}

// All expiry adapters withdraw the same current-use layers. Provider-specific
// clearing fields are input; acquired rows and historical facts stay intact.
func expireChartAuthority(out map[string]any, clear map[string]any) {
	applyChartExpiry(out)
	for key, value := range clear {
		out[key] = value
	}
	intraday.Attach(out, intraday.Unavailable("cache_authority_expired"))
	if desk, ok := out["desk_chart"]; ok {
		out["desk_chart"] = overseasDeskChartExpired(desk)
	}
}

// Shared empty/failure/pending transition after decoding provider wire facts.
func chartSeriesHTTPStatus(failure, emptyKind string) int {
	if failure != "" || emptyKind == "query_failed" {
		return fiber.StatusBadGateway
	}
	if emptyKind == "history_backfill" {
		return fiber.StatusAccepted
	}
	return fiber.StatusOK
}

func chartSeriesEmptyFailure(out map[string]any, count int, failure string) {
	if count == 0 && out["empty_reason"] == "" && failure != "" {
		out["empty_reason"] = failure
		out["empty_kind"] = "fetch_failed"
	}
}

// Expiry withdraws only current-use authority. Historical observation bytes
// and their generations remain available for audit and display.
func overseasDeskChartExpired(raw any) any {
	var encoded []byte
	switch value := raw.(type) {
	case json.RawMessage:
		encoded = value
	case []byte:
		encoded = value
	default:
		var err error
		encoded, err = json.Marshal(value)
		if err != nil {
			return raw
		}
	}
	var envelope map[string]any
	if json.Unmarshal(encoded, &envelope) != nil {
		return raw
	}
	envelope["state"] = "stale"
	envelope["reason"] = "authority_expired"
	envelope["forming"] = nil
	envelope["api_observation"] = nil
	next, err := json.Marshal(envelope)
	if err != nil {
		return raw
	}
	return json.RawMessage(next)
}
