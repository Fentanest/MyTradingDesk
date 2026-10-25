package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestSystemStatusConcurrentSanitizedCachedAggregation(t *testing.T) {
	var calls atomic.Int32
	// Each probe is held until the next probe arrives (the last of the ten is
	// answered at once). A probe that is only started after earlier ones
	// finished, as in sequential or batched probing, never arrives while its
	// predecessor is held, so that predecessor runs into its own probe
	// timeout and the health assertions below fail. Concurrency is
	// thus proven by arrivals rather than by timing the whole response (the
	// old elapsed < 500ms bound flipped on a loaded host), and a held probe
	// waits only for one arrival gap, not for all ten to arrive.
	const systemStatusProbes = 10 // len(specs) in collectSystemStatus
	// Holding probes on purpose must not run a slow host into the probes' own
	// 1.5s bound, so it is lifted for this test only. 10s is over four times
	// the slowest whole test seen on a starved host (2.26s, NICE 19 runs of
	// W-LOADFLAKY-2 F2/F3), yet a probe that waits for a never-arriving
	// successor still times out, once per probe (at most nine, ~90s), well
	// within the test deadline, and fails the assertions below.
	realProbeTimeout := systemProbeTimeout
	systemProbeTimeout = min(10*time.Second, testWaitLimit(t)/(systemStatusProbes+1))
	t.Cleanup(func() { systemProbeTimeout = realProbeTimeout })
	var arrived [systemStatusProbes]chan struct{}
	for i := range arrived {
		arrived[i] = make(chan struct{})
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := int(calls.Add(1)); n <= systemStatusProbes {
			close(arrived[n-1])
			if n < systemStatusProbes {
				select {
				case <-arrived[n]:
				case <-r.Context().Done():
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/alpha-vantage/quota":
			_, _ = w.Write([]byte(`{"et_day_calls":3,"rolling_24h_calls":4,"rate_limit_detected_at":null,"estimated_remaining":21,"authoritative":false,"raw_key":"SECRET"}`))
		case "/diagnostics/credential-status", "/api/credentials/status":
			_, _ = w.Write([]byte(`{"credentials":[{"id":"sample:prod","owner":"owner","credential_kind":"api_key","configured":true,"masked":"LEAK","last_operation_class":"business","last_result_class":"success","last_success_at":"2026-09-02T00:00:00Z","url":"https://internal","raw_error":"Bearer SECRET"}]}`))
		default:
			_, _ = w.Write([]byte(`{"status":"ready","url":"http://internal:2998","message":"Bearer SECRET","watch_bot_cycles":{"active_jobs":2,"logical_cycle_total":{"count":20,"total_us":5000,"p50_us":200,"p95_us":400,"symbols":["SECRET"]},"evaluation_attempt_total":{"count":22,"total_us":4500,"p50_us":180,"p95_us":300},"user_id":"SECRET"}}`))
		}
	}))
	defer upstream.Close()

	dataRoot := t.TempDir()

	deps := &Deps{
		RustEngine: upstream.URL, TradingAgents: upstream.URL,
		ContextService: upstream.URL, LSCoordinator: upstream.URL, LSMarketFeed: upstream.URL,
		DataRoot: dataRoot,
	}
	app := fiber.New()
	RegisterSystem(app.Group("/api/system"), deps, true)
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/system/status", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.StatusCode, body)
	}
	text := string(body)
	for _, forbidden := range []string{"SECRET", "Bearer", "http://internal", "https://internal", "raw_error", "raw_key", `"url"`} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("system status leaked %q: %s", forbidden, text)
		}
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if asString(payload["status"]) != "healthy" || asString(asMap(payload["readiness"])["status"]) != "healthy" {
		t.Fatalf("unexpected health aggregation: %#v", payload)
	}
	cycles := asMap(payload["watch_bot_cycles"])
	if asInt(cycles["active_jobs"]) != 2 || asInt(asMap(cycles["logical_cycle_total"])["p95_us"]) != 400 || asInt(asMap(cycles["evaluation_attempt_total"])["p50_us"]) != 180 {
		t.Fatalf("cycle aggregate projection mismatch: %#v", cycles)
	}
	if systemStatusCacheTTL != 5*time.Second {
		t.Fatal("cycle metrics changed status cache TTL")
	}
	usage := asMap(asArray(payload["api_usage"])[0])
	if asInt(usage["et_day_calls"]) != 3 || asInt(usage["rolling_24h_calls"]) != 4 || asInt(usage["estimated_remaining"]) != 21 || usage["authoritative"] != false {
		t.Fatalf("C6 five-field projection mismatch: %#v", usage)
	}

	firstCalls := calls.Load()
	second, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/system/status", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Body.Close()
	var cached map[string]any
	if err := json.NewDecoder(second.Body).Decode(&cached); err != nil {
		t.Fatal(err)
	}
	if asMap(cached["cache"])["hit"] != true || calls.Load() != firstCalls {
		t.Fatalf("short cache was not reused: before=%d after=%d payload=%#v", firstCalls, calls.Load(), cached)
	}
}

func TestSystemDataSourceCatalogExposesOnlyReviewedFields(t *testing.T) {
	got := systemDataSourceCatalog(probeResult{payload: map[string]any{
		"source_catalog": []any{
			map[string]any{"key": "news", "label": "기업·시장 뉴스", "impact": "뉴스 분석", "secret": "must-not-leak"},
			map[string]any{"key": "", "label": "invalid"},
		},
	}})
	if len(got) != 1 || got[0]["key"] != "news" || got[0]["label"] != "기업·시장 뉴스" {
		t.Fatalf("catalog=%+v", got)
	}
	if _, leaked := got[0]["secret"]; leaked {
		t.Fatalf("unreviewed source metadata leaked: %+v", got[0])
	}
}
