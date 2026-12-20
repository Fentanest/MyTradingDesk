package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

type r3MinuteCoreRequest struct {
	Key  chartCacheKey
	From string
	To   string
	AsOf string
}

func r3HolidayDeps(engineURL string, now time.Time, calendarDates map[string]string) *Deps {
	return &Deps{
		RustEngine: engineURL,
		OrderAuthority: &OrderAuthority{
			Now:      func() time.Time { return now },
			Calendar: closedFixesCalendar(calendarDates),
		},
	}
}

func r3DecodeCoreRange(body map[string]json.RawMessage) (from, to string) {
	_ = json.Unmarshal(body["from"], &from)
	_ = json.Unmarshal(body["to"], &to)
	return from, to
}

func TestR3HolidayMinuteCandlesRedirectToPriorConfirmedTradingDay(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, kstZone)
	var mu sync.Mutex
	var requests []r3MinuteCoreRequest
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		from, to := r3DecodeCoreRange(body)
		mu.Lock()
		requests = append(requests, r3MinuteCoreRequest{Key: key, From: from, To: to, AsOf: asOf})
		mu.Unlock()
		bar17 := p3cBar(time.Date(2026, 12, 17, 9, 0, 0, 0, kstZone).Unix(), 121, "Closed")
		bar18 := p3cBar(time.Date(2026, 12, 18, 9, 0, 0, 0, kstZone).Unix(), 123, "Closed")
		_ = json.NewEncoder(w).Encode(chartCacheResponse{
			Key: key, AsOf: asOf, Source: "KIS", Verified: true, Health: "healthy",
			Bars: []chartCacheBar{bar17, bar18},
		})
	})
	defer core.Close()
	deps := r3HolidayDeps(core.URL, now, map[string]string{
		"20261218": calendarRuleOpen, "20261219": calendarRuleClosed, "20261220": calendarRuleClosed,
	})
	app := fiber.New()
	app.Get("/minute/:code", marketMinuteCandles(deps))
	resp, err := app.Test(httptest.NewRequest("GET", "/minute/005930?market=UN&period=30m", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || out["error"] != "" || len(asArray(out["candles"])) != 2 {
		t.Fatalf("status=%d out=%+v", resp.StatusCode, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("core requests=%d want 1: %+v", len(requests), requests)
	}
	req := requests[0]
	if req.Key != (chartCacheKey{"kr", "UN", "005930", "30m", false, "UN"}) {
		t.Fatalf("key=%+v", req.Key)
	}
	if req.From != "2026-12-17" || req.To != "2026-12-18" {
		t.Fatalf("holiday 30m range=%s..%s want=2026-12-17..2026-12-18", req.From, req.To)
	}
}

func TestR3MinuteCandlesNoRedirectOnOpenDayExplicitRangeOrMissingCalendar(t *testing.T) {
	t.Run("open day", func(t *testing.T) {
		now := time.Date(2026, 10, 21, 11, 0, 0, 0, kstZone)
		var mu sync.Mutex
		var requests []r3MinuteCoreRequest
		core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
			key := keyFromBody(body)
			asOf := asOfFromBody(body)
			from, to := r3DecodeCoreRange(body)
			mu.Lock()
			requests = append(requests, r3MinuteCoreRequest{Key: key, From: from, To: to, AsOf: asOf})
			mu.Unlock()
			bar := p3cBar(time.Date(2026, 10, 21, 9, 0, 0, 0, kstZone).Unix(), 10, "Closed")
			_ = json.NewEncoder(w).Encode(chartCacheResponse{
				Key: key, AsOf: asOf, Source: "KIS", Verified: true, Health: "healthy",
				Bars: []chartCacheBar{bar},
			})
		})
		defer core.Close()
		deps := r3HolidayDeps(core.URL, now, map[string]string{"20261021": calendarRuleOpen})
		bars, failure, _ := fetchStoreMinuteCandlesContext(context.Background(), deps, "005930", "unified", "30m", 10, "", "")
		if failure != "" || len(bars) != 1 {
			t.Fatalf("failure=%q bars=%d", failure, len(bars))
		}
		mu.Lock()
		got := append([]r3MinuteCoreRequest(nil), requests...)
		mu.Unlock()
		if len(got) != 1 || got[0].From != "2026-10-20" || got[0].To != "2026-10-21" {
			t.Fatalf("open-day requests=%+v", got)
		}
	})

	t.Run("explicit range on holiday", func(t *testing.T) {
		now := time.Date(2026, 12, 20, 12, 0, 0, 0, kstZone)
		var mu sync.Mutex
		var requests []r3MinuteCoreRequest
		core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
			key := keyFromBody(body)
			asOf := asOfFromBody(body)
			from, to := r3DecodeCoreRange(body)
			mu.Lock()
			requests = append(requests, r3MinuteCoreRequest{Key: key, From: from, To: to, AsOf: asOf})
			mu.Unlock()
			bar := p3cBar(time.Date(2026, 12, 1, 9, 0, 0, 0, kstZone).Unix(), 10, "Closed")
			_ = json.NewEncoder(w).Encode(chartCacheResponse{
				Key: key, AsOf: asOf, Source: "KIS", Verified: true, Health: "healthy",
				Bars: []chartCacheBar{bar},
			})
		})
		defer core.Close()
		deps := r3HolidayDeps(core.URL, now, map[string]string{
			"20261201": calendarRuleOpen, "20261202": calendarRuleOpen,
			"20261218": calendarRuleOpen, "20261219": calendarRuleClosed, "20261220": calendarRuleClosed,
		})
		bars, failure, _ := fetchStoreMinuteCandlesContext(context.Background(), deps, "005930", "unified", "30m", 10, "20261201", "20261202")
		if failure != "" || len(bars) != 1 {
			t.Fatalf("failure=%q bars=%d", failure, len(bars))
		}
		mu.Lock()
		got := append([]r3MinuteCoreRequest(nil), requests...)
		mu.Unlock()
		if len(got) != 1 || got[0].From != "2026-12-01" || got[0].To != "2026-12-02" {
			t.Fatalf("explicit requests=%+v", got)
		}
	})

	t.Run("calendar unset", func(t *testing.T) {
		now := time.Date(2026, 12, 20, 12, 0, 0, 0, kstZone)
		var mu sync.Mutex
		var requests []r3MinuteCoreRequest
		core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
			key := keyFromBody(body)
			asOf := asOfFromBody(body)
			from, to := r3DecodeCoreRange(body)
			mu.Lock()
			requests = append(requests, r3MinuteCoreRequest{Key: key, From: from, To: to, AsOf: asOf})
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(chartCacheResponse{
				Key: key, AsOf: asOf, Source: "KIS", Verified: true, Health: "healthy",
				Bars: []chartCacheBar{},
			})
		})
		defer core.Close()
		deps := &Deps{
			RustEngine: core.URL,
			DataRoot:   t.TempDir(),
			OrderAuthority: &OrderAuthority{
				Now: func() time.Time { return now },
			},
		}
		bars, failure, _ := fetchStoreMinuteCandlesContext(context.Background(), deps, "005930", "unified", "30m", 10, "", "")
		if failure != "" || len(bars) != 0 {
			t.Fatalf("failure=%q bars=%d", failure, len(bars))
		}
		mu.Lock()
		got := append([]r3MinuteCoreRequest(nil), requests...)
		mu.Unlock()
		if len(got) != 1 || got[0].From != "2026-12-19" || got[0].To != "2026-12-20" {
			t.Fatalf("missing-calendar requests=%+v", got)
		}
	})
}

func TestR3HolidayMinuteCandlesFallbackOnceWhenPriorDayReadFails(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, kstZone)
	var mu sync.Mutex
	var requests []r3MinuteCoreRequest
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		from, to := r3DecodeCoreRange(body)
		mu.Lock()
		requests = append(requests, r3MinuteCoreRequest{Key: key, From: from, To: to, AsOf: asOf})
		mu.Unlock()
		if to == "2026-12-18" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(chartCacheResponse{
			Key: key, AsOf: asOf, Source: "KIS", Verified: true, Health: "healthy",
			Bars: []chartCacheBar{},
		})
	})
	defer core.Close()
	deps := r3HolidayDeps(core.URL, now, map[string]string{
		"20261218": calendarRuleOpen, "20261219": calendarRuleClosed, "20261220": calendarRuleClosed,
	})
	bars, failure, facts := fetchStoreMinuteCandlesContext(context.Background(), deps, "005930", "unified", "30m", 10, "", "")
	if failure != "" || len(bars) != 0 || facts.EmptyKind == "fetch_failed" {
		t.Fatalf("fallback failure=%q bars=%d facts=%+v", failure, len(bars), facts)
	}
	mu.Lock()
	got := append([]r3MinuteCoreRequest(nil), requests...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("fallback calls=%d want 2: %+v", len(got), got)
	}
	if got[0].From != "2026-12-17" || got[0].To != "2026-12-18" {
		t.Fatalf("first request=%+v", got[0])
	}
	if got[1].From != "2026-12-19" || got[1].To != "2026-12-20" {
		t.Fatalf("fallback request=%+v want original unredirected window", got[1])
	}
}
