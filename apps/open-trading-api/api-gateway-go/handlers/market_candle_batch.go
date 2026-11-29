package handlers

// N14-E typed realtime-candle batch boundary. Legacy GET remains unchanged.
// Runtime activation requires an E0-reviewed policy JSON; absent policy is a
// typed capability failure, never a per-symbol GET fallback.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"os"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// maxUniverseMemberCap bounds the codes in one watch-bot candle batch. It
// outlived the universe tickers (removed 2026-09-23, F1 D4) as the
// per-request code cap.
const maxUniverseMemberCap = 200

const (
	candleBatchPolicyEnv = "MARKET_CANDLE_BATCH_POLICY_JSON"
	candleBatchMaxDepth  = 6
	candleBatchHardBody  = 64 * 1024
)

type CandleBatchReader interface {
	BatchCandlesBounded(context.Context, []marketdata.RealtimeCoordinate, int) []marketdata.CandleBatchReadResult
}

type CandleBatchPolicy struct {
	Revision         string `json:"revision"`
	MaxCodes         int    `json:"max_codes"`
	MaxBars          int    `json:"max_bars"`
	MaxBodyBytes     int    `json:"max_body_bytes"`
	MaxResponseBytes int    `json:"max_response_bytes"`
	TimeoutMillis    int    `json:"timeout_ms"`
	Concurrency      int    `json:"concurrency"`
}

func (p CandleBatchPolicy) valid() bool {
	return strings.TrimSpace(p.Revision) != "" &&
		p.MaxCodes > 0 && p.MaxCodes <= maxUniverseMemberCap &&
		p.MaxBars > 0 && p.MaxBars <= 1560 &&
		p.MaxBodyBytes > 0 && p.MaxBodyBytes <= candleBatchHardBody &&
		p.MaxResponseBytes >= 4096 && p.MaxResponseBytes <= 64*1024*1024 &&
		p.TimeoutMillis >= 10 && p.TimeoutMillis <= 30_000 &&
		p.Concurrency > 0 && p.Concurrency <= 32
}

// CandleBatchPolicyFromEnv accepts one immutable E0 result as JSON. Individual
// defaults are intentionally absent: partial deployment cannot invent capacity
// numbers and silently activate the consumer.
func CandleBatchPolicyFromEnv() *CandleBatchPolicy {
	raw := strings.TrimSpace(os.Getenv(candleBatchPolicyEnv))
	if raw == "" || len(raw) > candleBatchHardBody {
		return nil
	}
	var policy CandleBatchPolicy
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&policy) != nil || !policy.valid() {
		return nil
	}
	return &policy
}

type candleBatchRequest struct {
	Codes         []string `json:"codes"`
	MarketSession string   `json:"market_session"`
	Venue         string   `json:"venue"`
	TradingDate   string   `json:"trading_date"`
	AsOf          string   `json:"as_of"`
	MaxBars       int      `json:"max_bars"`
	// Listings optionally names each code's listing exchange (kr: kospi|kosdaq,
	// us: us-nasdaq|us-nyse|us-amex). A code without one is looked up under every
	// listing of its market; a single non-empty physical series decides it.
	Listings map[string]string `json:"listings,omitempty"`
}

type candleBatchResultDTO struct {
	Code            string                       `json:"code"`
	Status          marketdata.CandleBatchStatus `json:"status"`
	Bars            []marketdata.MinuteBar       `json:"bars"`
	Source          string                       `json:"source,omitempty"`
	Session         string                       `json:"session,omitempty"`
	CaptureCoverage string                       `json:"capture_coverage,omitempty"`
	Finality        string                       `json:"finality,omitempty"`
	ObservedAt      *string                      `json:"observed_at"`
	NewestTS        *int64                       `json:"newest_ts"`
}

func marketRedisCandleBatch(d *Deps) fiber.Handler {
	var concurrency chan struct{}
	if d != nil && d.CandleBatchPolicy != nil && d.CandleBatchPolicy.Concurrency > 0 {
		concurrency = make(chan struct{}, d.CandleBatchPolicy.Concurrency)
	}
	return func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		if d.CandleBatchPolicy == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"schema_version": 1, "status": "unavailable",
				"reason": "batch_capability_policy_unavailable",
			})
		}
		policy := *d.CandleBatchPolicy
		if concurrency != nil {
			select {
			case concurrency <- struct{}{}:
				defer func() { <-concurrency }()
			default:
				return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
					"schema_version": 1, "status": "unavailable", "reason": "batch_concurrency_exhausted",
				})
			}
		}
		if d.CandleBatchReader == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"schema_version": 1, "status": "unavailable", "reason": "redis_unavailable",
			})
		}
		mediaType, _, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType))
		if err != nil || mediaType != fiber.MIMEApplicationJSON {
			return errJSON(c, fiber.StatusUnsupportedMediaType, "Content-Type must be application/json")
		}
		body := c.Body()
		if len(body) == 0 || len(body) > policy.MaxBodyBytes {
			return errJSON(c, fiber.StatusRequestEntityTooLarge, "batch request body exceeds policy")
		}
		if err := validateJSONShape(body, candleBatchMaxDepth); err != nil {
			return errJSON(c, fiber.StatusBadRequest, "invalid batch JSON: "+err.Error())
		}
		var request candleBatchRequest
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			return errJSON(c, fiber.StatusBadRequest, "invalid batch request")
		}
		codes, invalid, err := validateCandleBatchRequest(request, policy)
		if err != nil {
			return errJSON(c, fiber.StatusBadRequest, err.Error())
		}
		asOf, _ := time.Parse(time.RFC3339, request.AsOf)
		ctx, cancel := context.WithTimeout(c.Context(), time.Duration(policy.TimeoutMillis)*time.Millisecond)
		defer cancel()

		// The feed writes one physical series per (market, listing, symbol, axis),
		// so the requested axis selects the key itself. A different feed mode
		// never makes another axis's series stand in for it. An axis the feed does
		// not carry is not written any more, but its keys live 26h (candleKeyTTL),
		// so rows from an earlier feed mode can remain readable until they expire;
		// the consumer's freshness checks, not this read, reject them as old. A
		// required tuple on such an axis is reported by markUnservedAxes.
		coords, spans := candleBatchCoordinates(request, codes)
		byCode := make(map[string]marketdata.CandleBatchReadResult, len(codes))
		if len(coords) > 0 {
			reads := d.CandleBatchReader.BatchCandlesBounded(ctx, coords, request.MaxBars)
			for code, span := range spans {
				if span[1] > len(reads) {
					byCode[code] = marketdata.CandleBatchReadResult{Code: code, Status: marketdata.CandleBatchRedisError}
					continue
				}
				byCode[code] = resolveCandleListing(code, reads[span[0]:span[1]])
			}
		}
		results := make([]candleBatchResultDTO, 0, len(request.Codes))
		for _, rawCode := range request.Codes {
			code := strings.TrimSpace(rawCode)
			if invalid[code] {
				results = append(results, emptyCandleBatchResult(code, marketdata.CandleBatchInvalidCode))
				continue
			}
			read, ok := byCode[code]
			if !ok {
				results = append(results, emptyCandleBatchResult(code, marketdata.CandleBatchRedisError))
				continue
			}
			results = append(results, projectCandleBatchResult(read, request, asOf))
		}
		markUnservedAxes(ctx, d, request, results)
		payload, err := encodeCandleBatchResponse(policy, request, results)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, "batch response encoding failed")
		}
		c.Type("json")
		return c.Send(payload)
	}
}

var candleBatchListings = map[string][]string{
	"kr": {"kospi", "kosdaq"},
	"us": {"us-nasdaq", "us-nyse", "us-amex"},
}

// candleBatchCoordinates lists the physical series to read per valid code, in
// request order. spans[code] is that code's [start,end) range in the list.
func candleBatchCoordinates(request candleBatchRequest, codes []string) ([]marketdata.RealtimeCoordinate, map[string][2]int) {
	market := "kr"
	if request.Venue == "us" {
		market = "us"
	}
	coords := make([]marketdata.RealtimeCoordinate, 0, len(codes))
	spans := make(map[string][2]int, len(codes))
	for _, code := range codes {
		start := len(coords)
		listings := candleBatchListings[market]
		if given := strings.ToLower(strings.TrimSpace(request.Listings[code])); given != "" {
			listings = []string{given}
		}
		for _, listing := range listings {
			axis := request.Venue
			if market == "us" {
				axis = listing
			}
			coords = append(coords, marketdata.RealtimeCoordinate{Market: market, ListingExchange: listing, Symbol: code, FeedAxis: axis})
		}
		spans[code] = [2]int{start, len(coords)}
	}
	return coords, spans
}

// resolveCandleListing folds one code's per-listing reads into one result. Rows
// in exactly one listing decide it; rows in several are ambiguous, and any
// listing that could not be read keeps the answer from being called empty.
func resolveCandleListing(code string, reads []marketdata.CandleBatchReadResult) marketdata.CandleBatchReadResult {
	var found []marketdata.CandleBatchReadResult
	failure := marketdata.CandleBatchStatus("")
	for _, read := range reads {
		switch read.Status {
		case marketdata.CandleBatchEmpty:
		case marketdata.CandleBatchRedisError, marketdata.CandleBatchInvalidCode:
			if failure == "" {
				failure = read.Status
			}
		default:
			found = append(found, read)
		}
	}
	switch {
	case len(found) > 1:
		return marketdata.CandleBatchReadResult{Code: code, Status: marketdata.CandleBatchListingAmbiguous}
	case len(found) == 1:
		return found[0]
	case failure != "":
		return marketdata.CandleBatchReadResult{Code: code, Status: failure}
	case len(reads) > 0:
		return marketdata.CandleBatchReadResult{Code: code, Status: marketdata.CandleBatchEmpty, Bars: []marketdata.MinuteBar{}}
	}
	return marketdata.CandleBatchReadResult{Code: code, Status: marketdata.CandleBatchRedisError}
}

// markUnservedAxes replaces an empty read with the feed's own reason when the
// feed reports (md:feed:status demand_unserved_tuples) that it does not carry
// this code's requested axis for a required tuple. Only empty reads change; a
// status that cannot be read or parsed is itself the reason
// (demand_state_unavailable), never a silent empty.
func markUnservedAxes(ctx context.Context, d *Deps, request candleBatchRequest, results []candleBatchResultDTO) {
	if request.Venue == "us" || d == nil || d.MarketData == nil {
		return
	}
	hasEmpty := false
	for _, result := range results {
		hasEmpty = hasEmpty || result.Status == marketdata.CandleBatchEmpty
	}
	if !hasEmpty {
		return
	}
	markAll := func(status marketdata.CandleBatchStatus) {
		for i := range results {
			if results[i].Status == marketdata.CandleBatchEmpty {
				results[i].Status = status
			}
		}
	}
	status, err := d.MarketData.FeedStatus(ctx)
	if err != nil {
		markAll(marketdata.CandleBatchDemandStateUnavailable)
		return
	}
	var unserved []struct {
		Reason string `json:"reason"`
		Tuple  struct {
			Market  string `json:"market"`
			Symbol  string `json:"symbol"`
			Session string `json:"market_session"`
		} `json:"tuple"`
	}
	if json.Unmarshal([]byte(status["demand_unserved_tuples"]), &unserved) != nil {
		markAll(marketdata.CandleBatchDemandStateUnavailable)
		return
	}
	axis := map[string]string{"j": "krx", "nx": "nxt", "un": "unified"}
	for i := range results {
		if results[i].Status != marketdata.CandleBatchEmpty {
			continue
		}
		for _, row := range unserved {
			if row.Reason == string(marketdata.CandleBatchSessionAxisUnavailable) && row.Tuple.Market == "kr" &&
				row.Tuple.Symbol == results[i].Code && axis[row.Tuple.Session] == request.Venue {
				results[i].Status = marketdata.CandleBatchSessionAxisUnavailable
				break
			}
		}
	}
}

func validateCandleBatchRequest(request candleBatchRequest, policy CandleBatchPolicy) ([]string, map[string]bool, error) {
	if len(request.Codes) == 0 || len(request.Codes) > policy.MaxCodes {
		return nil, nil, fmt.Errorf("codes length must be 1..%d", policy.MaxCodes)
	}
	if request.MaxBars <= 0 || request.MaxBars > policy.MaxBars {
		return nil, nil, fmt.Errorf("max_bars must be 1..%d", policy.MaxBars)
	}
	venue := strings.ToLower(strings.TrimSpace(request.Venue))
	if request.Venue != venue || !map[string]bool{"krx": true, "nxt": true, "unified": true, "us": true}[venue] {
		return nil, nil, fmt.Errorf("unsupported venue")
	}
	session := strings.ToLower(strings.TrimSpace(request.MarketSession))
	allowedSessions := map[string]bool{
		"j": true, "nx": true, "un": true,
		"regular": true, "nxt_pre": true, "nxt_after": true, "krx_post_offhours": true,
		"daytime": true, "premarket": true, "after": true,
	}
	if request.MarketSession != session || !allowedSessions[session] {
		return nil, nil, fmt.Errorf("unsupported market_session")
	}
	if expectedVenue := map[string]string{"j": "krx", "nx": "nxt", "un": "unified"}[session]; expectedVenue != "" && venue != expectedVenue {
		return nil, nil, fmt.Errorf("market_session and venue axis mismatch")
	}
	date, err := time.Parse("2006-01-02", request.TradingDate)
	if err != nil || date.Format("2006-01-02") != request.TradingDate {
		return nil, nil, fmt.Errorf("trading_date must be YYYY-MM-DD")
	}
	if _, err := time.Parse(time.RFC3339, request.AsOf); err != nil {
		return nil, nil, fmt.Errorf("as_of must be RFC3339")
	}
	normalizeCode := normalizeRealtimeCode
	if venue == "krx" || venue == "nxt" || venue == "unified" {
		normalizeCode = normalizeDomesticStockCode
	}
	seen := map[string]bool{}
	invalid := map[string]bool{}
	valid := make([]string, 0, len(request.Codes))
	for listed := range request.Listings {
		found := false
		for _, value := range request.Codes {
			found = found || strings.TrimSpace(value) == listed
		}
		if !found {
			return nil, nil, fmt.Errorf("listings names a code outside codes")
		}
	}
	for _, value := range request.Codes {
		code := strings.TrimSpace(value)
		if seen[code] {
			return nil, nil, fmt.Errorf("duplicate code")
		}
		seen[code] = true
		if code == "" || len(code) > 24 || normalizeCode(code) != code {
			invalid[code] = true
			continue
		}
		valid = append(valid, code)
	}
	return valid, invalid, nil
}

func projectCandleBatchResult(read marketdata.CandleBatchReadResult, request candleBatchRequest, asOf time.Time) candleBatchResultDTO {
	if read.Status != marketdata.CandleBatchOK {
		return emptyCandleBatchResult(read.Code, read.Status)
	}
	filtered := make([]marketdata.MinuteBar, 0, len(read.Bars))
	for _, bar := range read.Bars {
		if bar.Ts > asOf.Unix() || !candleBatchSessionMatches(request.MarketSession, bar.Session) || candleTradingDate(bar.Ts, request.Venue) != request.TradingDate {
			continue
		}
		filtered = append(filtered, bar)
	}
	if len(filtered) == 0 {
		return emptyCandleBatchResult(read.Code, marketdata.CandleBatchEmpty)
	}
	result := candleBatchResultDTO{Code: read.Code, Status: marketdata.CandleBatchOK, Bars: filtered}
	result.Source = commonBarValue(filtered, func(bar marketdata.MinuteBar) string { return bar.Source })
	result.Session = commonBarValue(filtered, func(bar marketdata.MinuteBar) string { return bar.Session })
	result.CaptureCoverage = commonBarValue(filtered, func(bar marketdata.MinuteBar) string { return bar.CaptureCoverage })
	result.Finality = commonBarValue(filtered, func(bar marketdata.MinuteBar) string { return bar.Finality })
	newest := filtered[0].Ts
	for _, bar := range filtered {
		if bar.Ts > newest {
			newest = bar.Ts
		}
		if bar.ObservedAt != nil && (result.ObservedAt == nil || *bar.ObservedAt > *result.ObservedAt) {
			value := *bar.ObservedAt
			result.ObservedAt = &value
		}
	}
	result.NewestTS = &newest
	return result
}

func candleBatchSessionMatches(requested, observed string) bool {
	switch requested {
	case "j":
		return observed == "regular"
	case "nx":
		return observed == "nxt_pre" || observed == "regular" || observed == "nxt_after"
	case "un":
		return observed == "nxt_pre" || observed == "regular" || observed == "nxt_after" || observed == "krx_post_offhours"
	default:
		return observed == requested
	}
}

func candleTradingDate(epoch int64, venue string) string {
	zone := time.FixedZone("KST", 9*60*60)
	if venue == "us" {
		if value, err := time.LoadLocation("America/New_York"); err == nil {
			zone = value
		}
	}
	local := time.Unix(epoch, 0).In(zone)
	if venue == "us" && local.Hour() >= 20 {
		local = local.AddDate(0, 0, 1)
	}
	return local.Format("2006-01-02")
}

func commonBarValue(bars []marketdata.MinuteBar, get func(marketdata.MinuteBar) string) string {
	values := map[string]bool{}
	for _, bar := range bars {
		values[get(bar)] = true
	}
	if len(values) == 1 {
		for value := range values {
			return value
		}
	}
	return "mixed"
}

func emptyCandleBatchResult(code string, status marketdata.CandleBatchStatus) candleBatchResultDTO {
	return candleBatchResultDTO{Code: code, Status: status, Bars: []marketdata.MinuteBar{}, ObservedAt: nil, NewestTS: nil}
}

func encodeCandleBatchResponse(policy CandleBatchPolicy, request candleBatchRequest, results []candleBatchResultDTO) ([]byte, error) {
	// Reserve a minimal exact-code result for every member before admitting bars.
	chosen := make([]candleBatchResultDTO, len(results))
	encoded := make([][]byte, len(results))
	minimalBytes := 0
	for i, result := range results {
		chosen[i] = emptyCandleBatchResult(result.Code, marketdata.CandleBatchLimitExceeded)
		var err error
		encoded[i], err = json.Marshal(chosen[i])
		if err != nil {
			return nil, err
		}
		minimalBytes += len(encoded[i])
	}
	emptyEnvelope, err := json.Marshal(candleBatchEnvelope(policy, request, nil))
	if err != nil {
		return nil, err
	}
	used := len(emptyEnvelope) - len("null") + 2 + minimalBytes
	if len(results) > 1 {
		used += len(results) - 1
	}
	for i, result := range results {
		candidate, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		delta := len(candidate) - len(encoded[i])
		if used+delta <= policy.MaxResponseBytes {
			chosen[i] = result
			encoded[i] = candidate
			used += delta
		}
	}
	raw, err := json.Marshal(candleBatchEnvelope(policy, request, chosen))
	if err != nil {
		return nil, err
	}
	if len(raw) > policy.MaxResponseBytes {
		return nil, fmt.Errorf("response cap too small for exact code set")
	}
	return raw, nil
}

func candleBatchEnvelope(policy CandleBatchPolicy, request candleBatchRequest, results []candleBatchResultDTO) fiber.Map {
	return fiber.Map{
		"schema_version": 1, "capability_revision": policy.Revision, "source": "ls-redis",
		"venue": request.Venue, "market_session": request.MarketSession,
		"trading_date": request.TradingDate, "as_of": request.AsOf, "results": results,
	}
}

// validateJSONShape detects duplicate keys and bounds nesting before the typed
// decoder allocates request collections.
func validateJSONShape(raw []byte, maxDepth int) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var walk func(int) error
	walk = func(depth int) error {
		if depth > maxDepth {
			return fmt.Errorf("JSON depth exceeds %d", maxDepth)
		}
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return err
				}
				key, ok := keyToken.(string)
				if !ok || seen[key] {
					return fmt.Errorf("duplicate or invalid object key")
				}
				seen[key] = true
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
			_, err = decoder.Token()
			return err
		case '[':
			for decoder.More() {
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
			_, err = decoder.Token()
			return err
		default:
			return fmt.Errorf("invalid JSON delimiter")
		}
	}
	if err := walk(1); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing JSON value")
		}
		return err
	}
	return nil
}
