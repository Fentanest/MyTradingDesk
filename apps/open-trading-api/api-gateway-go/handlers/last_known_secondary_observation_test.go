package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func w94USDeps() *Deps {
	return &Deps{OrderAuthority: &OrderAuthority{Calendar: n14ICalendar{}}}
}

func w94USClose(priceDate string) lastKnownPriceDTO {
	price := 243.12
	requestedOpen := false
	return lastKnownPriceDTO{
		Kind: "snapshot", Market: "us", Symbol: "AAPL", QuoteAxis: "regular",
		Price: &price, Source: "daily_close", PriceDate: priceDate,
		QuotedAt: nil, StaleReason: "official_daily_close", DisplayOnly: true,
		RequestedAxis: "regular", RequestedAxisDate: priceDate, RequestedAxisOpen: &requestedOpen,
	}
}

func w94Records(records ...marketdata.LastKnownRecord) map[string]marketdata.LastKnownRecord {
	out := map[string]marketdata.LastKnownRecord{}
	for _, record := range records {
		out[record.QuoteAxis] = record
	}
	return out
}

func w94Attach(t *testing.T, d *Deps, selected lastKnownPriceDTO, records map[string]marketdata.LastKnownRecord, live *lastKnownPriceDTO, market, axis string, now time.Time) lastKnownPriceDTO {
	t.Helper()
	lastKnownAttachSecondaryObservation(d, &selected, records, live, market, axis, now)
	return selected
}

func TestW94USAfterObservedCompanion(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC) // Fri 21:00 ET, after window closed
	records := w94Records(n14BRecord("us", "AAPL", "after", "2026-12-04", "2026-12-05T00:59:58Z", 243.12))
	got := w94Attach(t, w94USDeps(), w94USClose("2026-12-04"), records, nil, "us", "regular", now)
	obs := got.SecondaryObservation
	if obs == nil || obs.Session != "after" || obs.Status != "observed" || obs.Price == nil || *obs.Price != 243.12 ||
		obs.PriceDate != "2026-12-04" || obs.QuotedAt == nil || *obs.QuotedAt != "2026-12-05T00:59:58Z" || obs.Source != "feed_snapshot" {
		t.Fatalf("observed companion mismatch: %+v", obs)
	}
	if got.Price == nil || *got.Price != 243.12 || got.Source != "daily_close" {
		t.Fatalf("companion changed the displayed close: %+v", got)
	}
}

func TestW94USAfterAbsentCompanion(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	got := w94Attach(t, w94USDeps(), w94USClose("2026-12-04"), w94Records(), nil, "us", "regular", now)
	obs := got.SecondaryObservation
	if obs == nil || obs.Session != "after" || obs.Status != "absent" || obs.Price != nil || obs.QuotedAt != nil || obs.PriceDate != "" || obs.Source != "" {
		t.Fatalf("absent companion must not invent a value: %+v", obs)
	}
	raw, _ := json.Marshal(obs)
	if string(raw) != `{"session":"after","price":null,"quoted_at":null,"status":"absent"}` {
		t.Fatalf("absent wire shape: %s", raw)
	}
}

func TestW94USAfterOlderDateIsStale(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	records := w94Records(n14BRecord("us", "AAPL", "after", "2026-12-03", "2026-12-04T00:59:58Z", 241.5))
	got := w94Attach(t, w94USDeps(), w94USClose("2026-12-04"), records, nil, "us", "regular", now)
	obs := got.SecondaryObservation
	if obs == nil || obs.Status != "stale" || obs.Price != nil || obs.QuotedAt != nil || obs.PriceDate != "" {
		t.Fatalf("a previous day's after print must be stale: %+v", obs)
	}
}

func TestW94USAfterUntrustedClocks(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	closeAt := w94USClose("2026-12-04")
	missing := n14BRecord("us", "AAPL", "after", "2026-12-04", "2026-12-05T00:59:58Z", 243.12)
	missing.QuotedAt = nil
	outside := n14BRecord("us", "AAPL", "after", "2026-12-04", "2026-12-05T03:00:00Z", 243.12) // 22:00 ET
	future := n14BRecord("us", "AAPL", "after", "2026-12-04", "2026-12-05T05:00:00Z", 243.12)
	for name, record := range map[string]marketdata.LastKnownRecord{"missing clock": missing, "outside window": outside, "future": future} {
		t.Run(name, func(t *testing.T) {
			got := w94Attach(t, w94USDeps(), closeAt, w94Records(record), nil, "us", "regular", now)
			obs := got.SecondaryObservation
			if obs == nil || (obs.Status != "stale" && obs.Status != "absent") || obs.Price != nil || obs.QuotedAt != nil {
				t.Fatalf("%s must not be shown as observed: %+v", name, obs)
			}
		})
	}
}

// An early-close day's after window (13:00~17:00 ET) comes from the shared dated
// calendar override; nothing here is US-session-specific.
func TestW94USAfterEarlyCloseWindow(t *testing.T) {
	calendar := n14ICalendar{}
	entry := n14ICalendarEntry("us", "regular", "20261127", calendarRuleOpen)
	entry.BoundaryOverrides = &boundaryOverrides{Windows: []boundaryWindow{
		{WindowCode: "regular", Start: "09:30:00", End: "13:00:00"},
		{WindowCode: "after", Start: "13:00:00", End: "17:00:00"},
	}}
	calendar["us:regular:20261127"] = entry
	d := &Deps{OrderAuthority: &OrderAuthority{Calendar: calendar}}
	now := time.Date(2026, 11, 28, 2, 0, 0, 0, time.UTC) // Fri 21:00 ET
	inside := w94Records(n14BRecord("us", "AAPL", "after", "2026-11-27", "2026-11-27T21:59:58Z", 243.12))
	if got := w94Attach(t, d, w94USClose("2026-11-27"), inside, nil, "us", "regular", now); got.SecondaryObservation.Status != "observed" {
		t.Fatalf("16:59:58 ET on an early close must be observed: %+v", got.SecondaryObservation)
	}
	outside := w94Records(n14BRecord("us", "AAPL", "after", "2026-11-27", "2026-11-27T23:30:00Z", 243.12))
	if got := w94Attach(t, d, w94USClose("2026-11-27"), outside, nil, "us", "regular", now); got.SecondaryObservation.Status != "stale" {
		t.Fatalf("18:30 ET on an early close must be stale: %+v", got.SecondaryObservation)
	}
}

func TestW94USAfterNotAttachedOutsideClosedRegularClose(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	records := w94Records(n14BRecord("us", "AAPL", "after", "2026-12-04", "2026-12-05T00:59:58Z", 243.12))
	livePrice, liveDate := 355.83, "2026-12-04"
	live := lastKnownPriceDTO{Kind: "live_tick", Market: "us", QuoteAxis: "after", Price: &livePrice, PriceDate: liveDate, Source: "ls-redis",
		QuotedAt: strPtrW94("2026-12-05T00:59:58Z")}
	for name, tc := range map[string]struct {
		market, axis string
		selected     lastKnownPriceDTO
	}{
		"kr holiday":         {"kr", "krx", lastKnownPriceDTO{Market: "kr", Symbol: "005930", QuoteAxis: "krx", Price: &livePrice, Source: "daily_close", PriceDate: "2026-12-04", RequestedAxisOpen: boolPtrW94(false)}},
		"kr nxt holiday":     {"kr", "nxt", lastKnownPriceDTO{Market: "kr", Symbol: "005930", QuoteAxis: "nxt", Price: &livePrice, Source: "daily_close", PriceDate: "2026-12-04", RequestedAxisOpen: boolPtrW94(false)}},
		"kr unified holiday": {"kr", "unified", lastKnownPriceDTO{Market: "kr", Symbol: "005930", QuoteAxis: "unified", Price: &livePrice, Source: "daily_close", PriceDate: "2026-12-04", RequestedAxisOpen: boolPtrW94(false)}},
		"us open live tick":  {"us", "regular", lastKnownPriceDTO{Market: "us", QuoteAxis: "regular", Price: &livePrice, Source: "ls-redis", PriceDate: "2026-12-04", Kind: "live_tick"}},
		"us after axis":      {"us", "after", w94USClose("2026-12-04")},
		"us stored snapshot": {"us", "regular", lastKnownPriceDTO{Market: "us", QuoteAxis: "regular", Price: &livePrice, Source: "feed_snapshot", PriceDate: "2026-12-04", RequestedAxisOpen: boolPtrW94(false)}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := w94Attach(t, w94USDeps(), tc.selected, records, &live, tc.market, tc.axis, now); got.SecondaryObservation != nil {
				t.Fatalf("%s must not carry a companion: %+v", name, got.SecondaryObservation)
			}
		})
	}
	raw, _ := json.Marshal(w94Attach(t, w94USDeps(), w94USClose("2026-12-04"), nil, nil, "kr", "krx", now))
	if strings.Contains(string(raw), "secondary_observation") {
		t.Fatalf("KR wire bytes gained a companion: %s", raw)
	}
}

func TestW94USAfterNewestCandidateWins(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	records := w94Records(n14BRecord("us", "AAPL", "after", "2026-12-04", "2026-12-05T00:30:00Z", 242.5))
	livePrice := 244.25
	live := lastKnownPriceDTO{Kind: "snapshot", Market: "us", QuoteAxis: "after", Price: &livePrice, PriceDate: "2026-12-04",
		Source: "ls-redis", QuotedAt: strPtrW94("2026-12-05T00:59:58Z")}
	obs := w94Attach(t, w94USDeps(), w94USClose("2026-12-04"), records, &live, "us", "regular", now).SecondaryObservation
	if obs == nil || obs.Status != "observed" || obs.Price == nil || *obs.Price != 244.25 || obs.Source != "ls-redis" {
		t.Fatalf("newest after candidate must win: %+v", obs)
	}
}

// A close restored from the closed-display cache is re-paired with the current
// after facts. Stored-only, the full lookup and a later cache hit therefore
// return identical companion bytes, so the row cannot appear/disappear.
func TestW94USAfterCompanionIsByteIdenticalAcrossStages(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Health: "healthy", Verified: true, Bars: []chartCacheBar{}})
	}))
	defer core.Close()
	d := &Deps{RustEngine: core.URL, LastKnownQuotes: nil, projectionCloses: &projectionCloseCache{}}
	calendar := n14ICalendar{}
	n14IAddCalendarDays(calendar, "us", "regular", map[string]string{
		"20261204": calendarRuleOpen,
		"20261205": calendarRuleClosed,
		"20261206": calendarRuleClosed,
	})
	d.OrderAuthority = &OrderAuthority{Calendar: calendar}
	records := w94Records(n14BRecord("us", "AAPL", "after", "2026-12-04", "2026-12-05T00:59:58Z", 243.12))

	stored := w94USClose("2026-12-04")
	stored.PriceDate = "2026-12-04"
	scope, ok := lastKnownClosedSessionAt(d, "us", "regular", now)
	if !ok {
		t.Fatal("closed session scope must be available for the cache fixture")
	}
	key := lastKnownClosedCacheKey("us", "regular", "AAPL", scope)
	d.projectionCloses.entries = map[projectionCloseKey]projectionCloseEntry{
		key: {lastKnown: &stored, observed: now.Add(-time.Minute), expires: now.Add(time.Hour)},
	}
	state := &lastKnownReadState{retainedFailed: true}
	ctx := context.WithValue(context.Background(), lastKnownReadStateKey{}, state)

	var bodies []string
	for _, withDaily := range []bool{false, true, false} {
		value := selectLastKnownPriceFromRecords(ctx, d, "us", "regular", "AAPL", marketdata.Quote{}, now, records, nil, withDaily)
		if value.Source != "daily_close" || value.Price == nil || *value.Price != 243.12 {
			t.Fatalf("stage withDaily=%t did not restore the cached close: %+v", withDaily, value)
		}
		raw, err := json.Marshal(value.SecondaryObservation)
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, string(raw))
	}
	for i := range bodies {
		if bodies[i] != bodies[0] {
			t.Fatalf("companion changed between stages: %v", bodies)
		}
	}
	if bodies[0] != `{"session":"after","price":243.12,"price_date":"2026-12-04","quoted_at":"2026-12-05T00:59:58Z","source":"feed_snapshot","status":"observed"}` {
		t.Fatalf("unexpected companion wire bytes: %s", bodies[0])
	}
}

func strPtrW94(value string) *string { return &value }
func boolPtrW94(value bool) *bool    { return &value }

// A cached/earlier companion must never leak into an answer that no longer
// qualifies (open axis, other market): the attach entry point clears it first.
func TestW94SecondaryObservationClearedOnEveryPath(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	stale := &lastKnownSecondaryObservationDTO{Session: "after", Status: "stale"}
	open := true
	openSession := w94USClose("2026-12-04")
	openSession.RequestedAxisOpen = &open
	openSession.SecondaryObservation = stale
	if got := w94Attach(t, w94USDeps(), openSession, nil, nil, "us", "regular", now); got.SecondaryObservation != nil {
		t.Fatalf("an open axis kept an old companion: %+v", got.SecondaryObservation)
	}
	snapshot := lastKnownPriceDTO{Market: "us", QuoteAxis: "regular", Price: strPtrFloatW94(10), Source: "feed_snapshot", PriceDate: "2026-12-04", SecondaryObservation: stale}
	if got := w94Attach(t, w94USDeps(), snapshot, nil, nil, "us", "regular", now); got.SecondaryObservation != nil {
		t.Fatalf("a stored snapshot kept an old companion: %+v", got.SecondaryObservation)
	}
	kr := lastKnownPriceDTO{Market: "kr", QuoteAxis: "krx", Price: strPtrFloatW94(10), Source: "daily_close", PriceDate: "2026-12-04", SecondaryObservation: stale}
	if got := w94Attach(t, w94USDeps(), kr, nil, nil, "kr", "krx", now); got.SecondaryObservation != nil {
		t.Fatalf("a KR answer kept an old companion: %+v", got.SecondaryObservation)
	}
}

func strPtrFloatW94(value float64) *float64 { return &value }
