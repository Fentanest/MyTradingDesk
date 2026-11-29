package handlers

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/redis/go-redis/v9"
)

type n14EBatchReader struct {
	calls  int
	rows   []marketdata.CandleBatchReadResult
	coords []marketdata.RealtimeCoordinate
}

func TestWA1GatewayCoreHTTPRoundTripServer(t *testing.T) {
	addressFile, stopFile := os.Getenv("W_A1_GATEWAY_ADDRESS_FILE"), os.Getenv("W_A1_GATEWAY_STOP_FILE")
	if addressFile == "" || stopFile == "" {
		t.Skip("cross-process runner not requested")
	}
	observed1, observed2, observed3 := "2026-09-18T19:01:00Z", "2026-09-18T19:02:00Z", "2026-09-18T19:03:00Z"
	bars := []marketdata.MinuteBar{
		{Ts: 1789758000, Open: 1, High: 2, Low: 1, Cls: 2, Vol: 3, Session: "regular", Source: "ls_realtime_capture", CaptureCoverage: "complete", Finality: "final", ObservedAt: &observed1, OwnerID: "owner-old", FlushSeq: 16, Origin: "observed"},
		{Ts: 1789758060, Open: 2, High: 3, Low: 2, Cls: 3, Vol: 4, Session: "regular", Source: "ls_realtime_capture", CaptureCoverage: "complete", Finality: "final", ObservedAt: &observed2, OwnerID: "owner-new", FlushSeq: 17, Origin: "observed"},
		{Ts: 1789758120, Open: 3, High: 4, Low: 3, Cls: 4, Vol: 5, Session: "regular", Source: "ls_realtime_capture", CaptureCoverage: "complete", Finality: "forming", ObservedAt: &observed3},
	}
	if input := os.Getenv("N15_WRITER_BAR_FILE"); input != "" {
		raw, err := os.ReadFile(input)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &bars); err != nil {
			t.Fatal(err)
		}
	}
	reader := &n14EBatchReader{rows: []marketdata.CandleBatchReadResult{{Code: "AAPL", Status: marketdata.CandleBatchOK, Bars: bars}}}
	policy := n14EPolicy()
	app := fiber.New()
	app.Post("/api/markets/realtime/candles/batch", marketRedisCandleBatch(&Deps{CandleBatchReader: reader, CandleBatchPolicy: &policy}))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() { _ = app.Listener(listener) }()
	if err := os.WriteFile(addressFile, []byte("http://"+listener.Addr().String()), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(stopFile); err == nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("cross-process runner stop timeout")
}

// TestN15CGatewayActualRedisServer is the reader/gateway leg of the W-N15-c
// round trip.  Unlike the older helper above it uses the production bounded
// Redis reader, so the writer's stored row must survive both real seams before
// the Rust consumer can classify it.
func TestN15CGatewayActualRedisServer(t *testing.T) {
	addressFile := os.Getenv("W_N15_C_GATEWAY_ADDRESS_FILE")
	stopFile := os.Getenv("W_N15_C_GATEWAY_STOP_FILE")
	redisURL := os.Getenv("W_N15_C_REDIS_URL")
	if addressFile == "" || stopFile == "" || redisURL == "" {
		t.Skip("W-N15-c cross-process runner not requested")
	}
	client, err := marketdata.New(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	policy := n14EPolicy()
	app := fiber.New()
	app.Post("/api/markets/realtime/candles/batch", marketRedisCandleBatch(&Deps{
		CandleBatchReader: client,
		CandleBatchPolicy: &policy,
	}))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() { _ = app.Listener(listener) }()
	if err := os.WriteFile(addressFile, []byte("http://"+listener.Addr().String()), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(stopFile); err == nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("W-N15-c gateway stop timeout")
}

func (r *n14EBatchReader) BatchCandlesBounded(_ context.Context, coords []marketdata.RealtimeCoordinate, _ int) []marketdata.CandleBatchReadResult {
	r.calls++
	r.coords = append(r.coords, coords...)
	// Fixture rows are keyed by code; the coordinate is copied so a test can see
	// which physical series the handler asked for.
	out := make([]marketdata.CandleBatchReadResult, 0, len(coords))
	for _, coord := range coords {
		result := marketdata.CandleBatchReadResult{Code: coord.Symbol, Coordinate: coord, Status: marketdata.CandleBatchEmpty, Bars: []marketdata.MinuteBar{}}
		for _, row := range r.rows {
			// A fixture row without a coordinate sits on the market's first listing.
			first := coord.ListingExchange == "kospi" || coord.ListingExchange == "us-nasdaq"
			if row.Code == coord.Symbol && (row.Coordinate.ListingExchange == coord.ListingExchange && row.Coordinate.FeedAxis == coord.FeedAxis ||
				row.Coordinate.ListingExchange == "" && first) {
				result = row
				result.Coordinate = coord
			}
		}
		out = append(out, result)
	}
	return out
}

func n14EPolicy() CandleBatchPolicy {
	return CandleBatchPolicy{Revision: "fixture-e0", MaxCodes: 200, MaxBars: 10,
		MaxBodyBytes: 8192, MaxResponseBytes: 8192, TimeoutMillis: 500, Concurrency: 1}
}

func TestN14EUnavailablePolicyNeverReadsOrFallsBack(t *testing.T) {
	reader := &n14EBatchReader{}
	app := fiber.New()
	getCalls := 0
	app.Get("/candles/:code", func(c *fiber.Ctx) error {
		getCalls++
		return c.SendStatus(200)
	})
	app.Post("/batch", marketRedisCandleBatch(&Deps{CandleBatchReader: reader}))
	req := httptest.NewRequest("POST", "/batch", strings.NewReader(`{"codes":["AAPL"]}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil || resp.StatusCode != 503 || reader.calls != 0 || getCalls != 0 {
		t.Fatalf("status=%v batchReads=%d legacyGets=%d err=%v", resp.StatusCode, reader.calls, getCalls, err)
	}
}

func TestN14ETypedExactCodeBatchAndMetadata(t *testing.T) {
	observed := "2026-09-18T19:01:00Z"
	reader := &n14EBatchReader{rows: []marketdata.CandleBatchReadResult{
		{Code: "AAPL", Status: marketdata.CandleBatchOK, Bars: []marketdata.MinuteBar{{Ts: 1789758000, Open: 1, High: 2, Low: 1, Cls: 2, Vol: 3, Session: "regular", Source: "ls", CaptureCoverage: "complete", Finality: "final", ObservedAt: &observed, OwnerID: "owner-a", FlushSeq: 17, Origin: "observed"}}},
		{Code: "MSFT", Status: marketdata.CandleBatchDecodeError},
	}}
	policy := n14EPolicy()
	app := fiber.New()
	app.Post("/batch", marketRedisCandleBatch(&Deps{CandleBatchReader: reader, CandleBatchPolicy: &policy}))
	body := `{"codes":["AAPL","MSFT"],"listings":{"AAPL":"us-nasdaq","MSFT":"us-nasdaq"},"market_session":"regular","venue":"us","trading_date":"2026-09-18","as_of":"2026-09-18T20:00:00Z","max_bars":10}`
	req := httptest.NewRequest("POST", "/batch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil || resp.StatusCode != 200 || reader.calls != 1 {
		t.Fatalf("status=%v calls=%d err=%v", resp.StatusCode, reader.calls, err)
	}
	var payload struct {
		Results []candleBatchResultDTO `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Results) != 2 || payload.Results[0].Code != "AAPL" || payload.Results[0].Status != marketdata.CandleBatchOK || payload.Results[0].ObservedAt == nil || payload.Results[1].Code != "MSFT" || payload.Results[1].Status != marketdata.CandleBatchDecodeError {
		t.Fatalf("results=%#v", payload.Results)
	}
	bar := payload.Results[0].Bars[0]
	if bar.OwnerID != "owner-a" || bar.FlushSeq != 17 || bar.Origin != "observed" {
		t.Fatalf("writer receipt identity was not preserved: %#v", bar)
	}
}

func TestN14ERejectsDuplicateKeysAndN14FKeepsCurrentHardCap(t *testing.T) {
	if err := validateJSONShape([]byte(`{"codes":[],"codes":[]}`), candleBatchMaxDepth); err == nil {
		t.Fatal("duplicate key accepted")
	}
	policy := n14EPolicy()
	policy.MaxCodes = maxUniverseMemberCap + 1
	if policy.valid() {
		t.Fatal("unmeasured cap expansion accepted")
	}
}

func TestN14EDomesticAxisAliasesPreserveSelectedSessionAndVenue(t *testing.T) {
	for _, tc := range []struct {
		session, venue string
		accepted       []string
	}{
		{"j", "krx", []string{"regular"}},
		{"nx", "nxt", []string{"nxt_pre", "regular", "nxt_after"}},
		{"un", "unified", []string{"nxt_pre", "regular", "nxt_after", "krx_post_offhours"}},
	} {
		for _, observed := range tc.accepted {
			if !candleBatchSessionMatches(tc.session, observed) {
				t.Fatalf("%s must include %s", tc.session, observed)
			}
		}
		request := candleBatchRequest{Codes: []string{"005930"}, MarketSession: tc.session, Venue: tc.venue, TradingDate: "2026-09-21", AsOf: "2026-09-21T02:00:00Z", MaxBars: 1}
		if _, _, err := validateCandleBatchRequest(request, CandleBatchPolicy{MaxCodes: 200, MaxBars: 1560}); err != nil {
			t.Fatalf("%s/%s: %v", tc.session, tc.venue, err)
		}
		request.Venue = "us"
		if _, _, err := validateCandleBatchRequest(request, CandleBatchPolicy{MaxCodes: 200, MaxBars: 1560}); err == nil {
			t.Fatalf("%s accepted incompatible venue", tc.session)
		}
	}
}

// n14EBars is one regular-session minute at 2026-09-18 10:00 KST.
func n14EBars(close float64) []marketdata.MinuteBar {
	return []marketdata.MinuteBar{{Ts: 1789693200, Open: close, High: close, Low: close, Cls: close, Vol: 1, Session: "regular", Source: "ls", CaptureCoverage: "complete", Finality: "final"}}
}

func n14EPost(t *testing.T, reader *n14EBatchReader, body string) []candleBatchResultDTO {
	t.Helper()
	policy := n14EPolicy()
	app := fiber.New()
	app.Post("/batch", marketRedisCandleBatch(&Deps{CandleBatchReader: reader, CandleBatchPolicy: &policy}))
	req := httptest.NewRequest("POST", "/batch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("status=%v err=%v", resp, err)
	}
	var payload struct {
		Results []candleBatchResultDTO `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	return payload.Results
}

// candle_batch_exact_physical_coordinate_isolates_axes: the same symbol on two
// axes lives in two physical keys; each request reads only its own, and the
// feed's default mode (unified here) never turns an nxt request into a miss.
func TestN14EExactPhysicalCoordinateIsolatesAxes(t *testing.T) {
	krx := marketdata.RealtimeCoordinate{Market: "kr", ListingExchange: "kospi", Symbol: "005930", FeedAxis: "krx"}
	nxt := marketdata.RealtimeCoordinate{Market: "kr", ListingExchange: "kospi", Symbol: "005930", FeedAxis: "nxt"}
	reader := &n14EBatchReader{rows: []marketdata.CandleBatchReadResult{
		{Code: "005930", Coordinate: krx, Status: marketdata.CandleBatchOK, Bars: n14EBars(100)},
		{Code: "005930", Coordinate: nxt, Status: marketdata.CandleBatchOK, Bars: n14EBars(200)},
	}}
	for _, tc := range []struct {
		session, venue string
		wantClose      float64
		wantKey        string
	}{
		{"j", "krx", 100, "md:candle:kr:kospi:005930:krx:1m"},
		{"nx", "nxt", 200, "md:candle:kr:kospi:005930:nxt:1m"},
	} {
		reader.coords = nil
		body := `{"codes":["005930"],"listings":{"005930":"kospi"},"market_session":"` + tc.session + `","venue":"` + tc.venue + `","trading_date":"2026-09-18","as_of":"2026-09-18T20:00:00Z","max_bars":10}`
		results := n14EPost(t, reader, body)
		if len(results) != 1 || results[0].Status != marketdata.CandleBatchOK || len(results[0].Bars) != 1 || results[0].Bars[0].Cls != tc.wantClose {
			t.Fatalf("%s: results=%#v", tc.venue, results)
		}
		if len(reader.coords) != 1 {
			t.Fatalf("%s: coords=%v", tc.venue, reader.coords)
		}
		if key, err := reader.coords[0].CandleKey(); err != nil || key != tc.wantKey {
			t.Fatalf("%s: key=%q err=%v", tc.venue, key, err)
		}
	}
}

func TestN14EUnlistedCodeProbesEveryListingAndNeverGuesses(t *testing.T) {
	kosdaq := marketdata.RealtimeCoordinate{Market: "kr", ListingExchange: "kosdaq", Symbol: "035720", FeedAxis: "unified"}
	reader := &n14EBatchReader{rows: []marketdata.CandleBatchReadResult{
		{Code: "035720", Coordinate: kosdaq, Status: marketdata.CandleBatchOK, Bars: n14EBars(50)},
	}}
	body := `{"codes":["035720"],"market_session":"un","venue":"unified","trading_date":"2026-09-18","as_of":"2026-09-18T20:00:00Z","max_bars":10}`
	results := n14EPost(t, reader, body)
	if len(reader.coords) != 2 || results[0].Status != marketdata.CandleBatchOK || results[0].Bars[0].Cls != 50 {
		t.Fatalf("coords=%v results=%#v", reader.coords, results)
	}
	// Two listings both holding rows is ambiguous, not "first wins".
	kospi := kosdaq
	kospi.ListingExchange = "kospi"
	reader = &n14EBatchReader{rows: []marketdata.CandleBatchReadResult{
		{Code: "035720", Coordinate: kosdaq, Status: marketdata.CandleBatchOK, Bars: n14EBars(50)},
		{Code: "035720", Coordinate: kospi, Status: marketdata.CandleBatchOK, Bars: n14EBars(60)},
	}}
	if results = n14EPost(t, reader, body); results[0].Status != marketdata.CandleBatchListingAmbiguous || len(results[0].Bars) != 0 {
		t.Fatalf("results=%#v", results)
	}
	// An unreadable listing keeps "empty" from being claimed.
	reader = &n14EBatchReader{rows: []marketdata.CandleBatchReadResult{
		{Code: "035720", Coordinate: kosdaq, Status: marketdata.CandleBatchRedisError},
	}}
	if results = n14EPost(t, reader, body); results[0].Status != marketdata.CandleBatchRedisError {
		t.Fatalf("results=%#v", results)
	}
}

// A required NX tuple on a UN-mode feed: the empty read carries the feed's
// reason instead of looking like "no trades". Needs the isolated Redis (DB 15).
func TestN14EEmptyReadCarriesFeedSessionAxisUnavailableReason(t *testing.T) {
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL is required for the isolated Redis status test")
	}
	client, err := marketdata.New(url)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx := context.Background()
	rdb := redis.NewClient(mustRedisOptions(t, url))
	defer rdb.Close()
	if rdb.Options().DB != 15 {
		t.Fatal("REDIS_TEST_URL must select the isolated DB 15")
	}
	if err := rdb.Del(ctx, "md:feed:status").Err(); err != nil {
		t.Fatal(err)
	}
	defer rdb.Del(context.Background(), "md:feed:status")
	unserved := `[{"reason":"session_axis_unavailable","tuple":{"market":"kr","confirmed_listing":"kospi","symbol":"005930","market_session":"nx","tier":"live_required"}}]`
	if err := rdb.HSet(ctx, "md:feed:status", "feed_mode", "unified", "demand_unserved_tuples", unserved).Err(); err != nil {
		t.Fatal(err)
	}
	reader := &n14EBatchReader{}
	policy := n14EPolicy()
	app := fiber.New()
	app.Post("/batch", marketRedisCandleBatch(&Deps{CandleBatchReader: reader, CandleBatchPolicy: &policy, MarketData: client}))
	post := func(session, venue, code string) candleBatchResultDTO {
		body := `{"codes":["` + code + `"],"market_session":"` + session + `","venue":"` + venue + `","trading_date":"2026-09-18","as_of":"2026-09-18T20:00:00Z","max_bars":10}`
		req := httptest.NewRequest("POST", "/batch", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req, testWaitLimitMS(t))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("status=%v err=%v", resp, err)
		}
		var payload struct {
			Results []candleBatchResultDTO `json:"results"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || len(payload.Results) != 1 {
			t.Fatalf("payload=%v err=%v", payload, err)
		}
		return payload.Results[0]
	}
	if got := post("nx", "nxt", "005930"); got.Status != marketdata.CandleBatchSessionAxisUnavailable {
		t.Fatalf("nxt read of the unserved tuple: %#v", got)
	}
	if got := post("un", "unified", "005930"); got.Status != marketdata.CandleBatchEmpty {
		t.Fatalf("another axis keeps its plain empty: %#v", got)
	}
	if got := post("nx", "nxt", "000660"); got.Status != marketdata.CandleBatchEmpty {
		t.Fatalf("another code keeps its plain empty: %#v", got)
	}
	// The demand state itself cannot be checked: absent field, then bad JSON.
	for _, value := range []string{"", "not json"} {
		if err := rdb.Del(ctx, "md:feed:status").Err(); err != nil {
			t.Fatal(err)
		}
		fields := []any{"feed_mode", "unified"}
		if value != "" {
			fields = append(fields, "demand_unserved_tuples", value)
		}
		if err := rdb.HSet(ctx, "md:feed:status", fields...).Err(); err != nil {
			t.Fatal(err)
		}
		if got := post("un", "unified", "005930"); got.Status != marketdata.CandleBatchDemandStateUnavailable {
			t.Fatalf("state %q: empty must carry the reason: %#v", value, got)
		}
	}
}

func mustRedisOptions(t *testing.T, url string) *redis.Options {
	t.Helper()
	options, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	return options
}
