package handlers

import (
	"encoding/json"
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

func stringMustJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
