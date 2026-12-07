package handlers

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/intraday"
)

func TestN18A1FAftermarketSupportDateStatesAreStrictAndTimezoneIndependent(t *testing.T) {
	for _, timezone := range []string{"UTC", "Asia/Seoul", "America/New_York", "Pacific/Kiritimati"} {
		t.Run(timezone, func(t *testing.T) {
			t.Setenv("TZ", timezone)
			before := domesticAftermarketSupport("2026-09-13", true)
			if before.TradingDate == nil || *before.TradingDate != "20260913" || before.State != "not_effective" || before.Reason != "before_effective_date" {
				t.Fatalf("before=%+v", before)
			}
			effective := domesticAftermarketSupport("20260914", true)
			if effective.TradingDate == nil || *effective.TradingDate != "20260914" || effective.State != "unavailable" || effective.Reason != "contracts_pending" {
				t.Fatalf("effective=%+v", effective)
			}
			for _, raw := range []string{"", "2026-9-14", "20260230", "202609140"} {
				invalid := domesticAftermarketSupport(raw, true)
				if invalid.TradingDate != nil || invalid.State != "unavailable" || invalid.Reason != "calendar_unverified" {
					t.Fatalf("raw=%q support=%+v", raw, invalid)
				}
			}
			unverified := domesticAftermarketSupport("20260914", false)
			if unverified.TradingDate == nil || unverified.Reason != "calendar_unverified" {
				t.Fatalf("unverified=%+v", unverified)
			}
		})
	}
}

func TestN18A1FSeriesFactsAddsSiblingWithoutChangingCoreFacts(t *testing.T) {
	facts := engineSeriesFacts{
		TradingDate:     "20260914",
		EmptyReason:     "fixture empty reason",
		EmptyKind:       "axis_empty",
		LatestBarDate:   "20260911",
		CurrentBarState: "missing_final",
	}
	out := fiber.Map{"candles": []any{map[string]any{"c": 70000}}}
	seriesFactsJSON(facts, out)
	if out["empty_reason"] != facts.EmptyReason || out["empty_kind"] != facts.EmptyKind || out["latest_bar_date"] != facts.LatestBarDate || out["current_bar_state"] != facts.CurrentBarState {
		t.Fatalf("core facts changed: %#v", out)
	}
	if len(out["candles"].([]any)) != 1 {
		t.Fatalf("candles changed: %#v", out["candles"])
	}
	support, ok := out["aftermarket_support"].(*DomesticAftermarketSupport)
	if !ok || support.Reason != "contracts_pending" {
		t.Fatalf("support=%#v", out["aftermarket_support"])
	}

	expired := fiber.Map{}
	facts.Intraday = intraday.Unavailable("cache_authority_expired")
	seriesFactsJSON(facts, expired)
	support, ok = expired["aftermarket_support"].(*DomesticAftermarketSupport)
	if !ok || support.Reason != "calendar_unverified" {
		t.Fatalf("expired support=%#v", expired["aftermarket_support"])
	}
}

func TestN18A1FOrderCapabilityCarriesSupportInRevisionWithoutChangingEligibility(t *testing.T) {
	now := time.Date(2026, 9, 14, 10, 0, 0, 0, time.FixedZone("KST", 9*60*60))
	authority := &OrderAuthority{
		Calendar:   n6Calendar{},
		Now:        func() time.Time { return now },
		Membership: &NxtOrderMembership{},
	}
	capability := authority.Capability("kis", "prod", "kr", "005930", "BUY", "")
	if capability.AftermarketSupport == nil || capability.AftermarketSupport.Reason != "contracts_pending" {
		t.Fatalf("support=%+v", capability.AftermarketSupport)
	}
	allowed := append([]string(nil), capability.AllowedVenues...)
	blockReason := capability.BlockReason

	withoutSupport := capability
	withoutSupport.CapabilityRevision = ""
	withoutSupport.AftermarketSupport = nil
	withSupport := withoutSupport
	withSupport.AftermarketSupport = capability.AftermarketSupport
	if orderContentHash(withoutSupport) == orderContentHash(withSupport) {
		t.Fatal("aftermarket support is absent from the capability revision input")
	}
	if got, want := capability.CapabilityRevision, orderContentHash(withSupport); got != want {
		t.Fatalf("capability revision=%s want %s", got, want)
	}
	if stringMustJSON(t, capability.AftermarketSupport) == "null" ||
		len(capability.AllowedVenues) != len(allowed) || capability.BlockReason != blockReason {
		t.Fatalf("support changed eligibility: %+v", capability)
	}
}

// WTS #104: the core now answers "no trade so far" for the unstarted after-hours
// window (08:30~15:29 KST) instead of walking the provider. The gateway must carry
// that as a normal state (no_aftermarket_trades), while a real 16:05 lookup failure
// stays data_unavailable and a real after-hours trade becomes available/applied.
func TestWTS104AftermarketSupportTimeAxis(t *testing.T) {
	day := "20261207"
	kst := time.FixedZone("KST", 9*60*60)
	at := func(hms string) time.Time {
		parsed, err := time.ParseInLocation("20060102150405", day+hms, kst)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	tradeBar := func() chartCacheBar {
		var b chartCacheBar
		b.Candle.Ts = at("160500").Unix()
		b.Candle.Open, b.Candle.High, b.Candle.Low, b.Candle.Close = 72000, 72100, 71900, 72050
		b.Candle.Volume = 10
		b.State = "Closed"
		b.Settlement = b.Candle.Ts + 60
		return b
	}
	cases := []struct {
		name   string
		hms    string
		answer func(asof time.Time) chartCacheResponse
		want   func(*DomesticAftermarketSupport) bool
		why    string
	}{
		{"pre-open 08:30", "083000", func(asof time.Time) chartCacheResponse {
			return chartCacheResponse{Health: "no_trade", Reason: "window_no_trade_so_far", AsOf: asof.UTC().Format(time.RFC3339)}
		}, func(s *DomesticAftermarketSupport) bool { return s.Reason == "no_aftermarket_trades" }, "unstarted window is not a failure"},
		{"pre-open 08:59", "085900", nil, func(s *DomesticAftermarketSupport) bool { return s.Reason == "no_aftermarket_trades" }, ""},
		{"pre-open 09:01", "090100", nil, func(s *DomesticAftermarketSupport) bool { return s.Reason == "no_aftermarket_trades" }, ""},
		{"pre-window 15:29", "152900", nil, func(s *DomesticAftermarketSupport) bool { return s.Reason == "no_aftermarket_trades" }, ""},
		{"window failure 16:05", "160500", func(asof time.Time) chartCacheResponse {
			return chartCacheResponse{Health: "provider_not_provided", Reason: "window_rows_not_provided", AsOf: asof.UTC().Format(time.RFC3339)}
		}, func(s *DomesticAftermarketSupport) bool { return s.Reason == "data_unavailable" }, "a real lookup failure still shows"},
		{"window trade 16:05", "160500", func(asof time.Time) chartCacheResponse {
			return chartCacheResponse{Health: "healthy", Verified: true, AsOf: asof.UTC().Format(time.RFC3339), Bars: []chartCacheBar{tradeBar()}}
		}, func(s *DomesticAftermarketSupport) bool { return s.State == "available" && s.Reason == "applied" }, "observed after-hours trade"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			answer := c.answer
			if answer == nil {
				answer = func(asof time.Time) chartCacheResponse {
					return chartCacheResponse{Health: "no_trade", Reason: "window_no_trade_so_far", AsOf: asof.UTC().Format(time.RFC3339)}
				}
			}
			resetDailyU9Store()
			original := dailyU9Fetch
			t.Cleanup(func() { u9WaitForWorkers(t); dailyU9Fetch = original; resetDailyU9Store() })
			var calls int32
			dailyU9Fetch = func(ctx context.Context, d *Deps, code, date string, asof time.Time) (chartCacheResponse, string) {
				atomic.AddInt32(&calls, 1)
				return answer(asof), ""
			}
			d := u9At(&Deps{RustEngine: "http://core.invalid"}, at(c.hms))
			bars := u9Rows(day)
			applyDailyU9Range(d, "005930", bars, "")
			if bars[0].DailyDisplay == nil {
				t.Fatalf("no display: %+v", bars[0])
			}
			support := domesticAftermarketDisplaySupport(bars)
			if !c.want(support) {
				t.Fatalf("%s: support=%+v display=%+v", c.why, support, bars[0].DailyDisplay)
			}
			if support.TradingDate == nil || *support.TradingDate != day {
				t.Fatalf("trading date lost: %+v", support)
			}
			if wantCalls := int32(1); calls != wantCalls {
				t.Fatalf("provider lookups=%d want %d", calls, wantCalls)
			}
		})
	}
}

func stringMustJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
