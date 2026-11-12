package handlers

import (
	"context"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
	"testing"
	"time"
)

func TestR2DomesticTimeAxisMatrix(t *testing.T) {
	cases := []struct {
		name, at       string
		krx, nxt, live bool
	}{
		{"opening", "2026-11-12T09:01:00+09:00", true, true, true},
		{"after-regular", "2026-11-12T15:31:00+09:00", false, false, false},
		{"nxt-after-1630", "2026-11-12T16:30:00+09:00", false, true, true},
		{"nxt-after-1900", "2026-11-12T19:00:00+09:00", false, true, true},
		{"closed", "2026-11-12T20:30:00+09:00", false, false, false},
		{"midnight", "2026-11-13T00:01:00+09:00", false, false, false},
		{"weekend", "2026-11-14T12:00:00+09:00", false, false, false},
	}
	for _, tc := range cases {
		now, _ := time.Parse(time.RFC3339, tc.at)
		state := "KnownOpen"
		if tc.name == "weekend" {
			state = "KnownClosed"
		}
		d := &Deps{OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": state, "nxt": state}}}}
		for _, axis := range []string{"krx", "nxt", "unified"} {
			for _, stopped := range []bool{false, true} {
				t.Run(tc.name+"/"+axis+map[bool]string{true: "/stopped", false: "/normal"}[stopped], func(t *testing.T) {
					open, known := lastKnownAxisContinuousState(d, "kr", axis, now)
					wantOpen := map[string]bool{"krx": tc.krx, "nxt": tc.nxt, "unified": tc.krx || tc.nxt}[axis]
					if !known || open != wantOpen {
						t.Fatal("wrong existing session projection", open, known, wantOpen)
					}
					ownPrice := 1271000.0
					if axis == "nxt" {
						ownPrice = 1274000
					}
					observed := now.Add(-57 * time.Second).Format(time.RFC3339)
					if stopped {
						observed = now.Add(-10 * time.Minute).Format(time.RFC3339)
					}
					own := lastKnownPriceDTO{Market: "kr", QuoteAxis: axis, Price: &ownPrice, PriceDate: now.In(kstZone).Format("2006-01-02"), Source: "daily_observation", CacheObservedAt: &observed, PollIntervalMs: 60000}
					got := own
					if tc.live {
						price := 1285000.0
						stamp := now.Add(-time.Second).Format(time.RFC3339)
						native := lastKnownPriceDTO{Market: "kr", QuoteAxis: "unified", Price: &price, PriceDate: own.PriceDate, Source: "feed_snapshot", QuotedAt: &stamp}
						if lastKnownDisplayAfter(native, got, axis, now, time.Minute, open && known) {
							got = native
						}
					}
					fallback := tc.live && (axis == "unified" || open && stopped)
					if fallback {
						if got.QuoteAxis != "unified" || *got.Price != 1285000 {
							t.Fatal("missing active fallback", got)
						}
					} else if got.QuoteAxis != axis || *got.Price != ownPrice {
						t.Fatal("closed/healthy axis was replaced", got)
					}
				})
			}
		}
	}
}

func TestR2USRequestedSessionAndSourceMatrix(t *testing.T) {
	cases := []struct {
		phase, local string
		live         bool
	}{
		{"premarket", "2026-11-12 08:00:00", true}, {"regular", "2026-11-12 10:00:00", true},
		{"after", "2026-11-12 17:00:00", true}, {"daytime", "2026-11-12 21:00:00", true},
		{"weekend", "2026-11-14 12:00:00", false},
	}
	for _, tc := range cases {
		now, _ := time.ParseInLocation("2006-01-02 15:04:05", tc.local, ussession.Location())
		state := "KnownOpen"
		if !tc.live {
			state = "KnownClosed"
		}
		d := &Deps{OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"regular": state}}}}
		for index, axis := range []string{"premarket", "regular", "after", "daytime"} {
			for _, stopped := range []bool{false, true} {
				t.Run(tc.phase+"/"+axis+map[bool]string{true: "/stopped", false: "/normal"}[stopped], func(t *testing.T) {
					open, known := lastKnownAxisContinuousState(d, "us", axis, now)
					if !known || open != (tc.live && tc.phase == axis) {
						t.Fatal(open, known, tc.phase, axis)
					}
					price := 248.0 + float64(index)
					observed := now.Add(-57 * time.Second).Format(time.RFC3339)
					if stopped {
						observed = now.Add(-10 * time.Minute).Format(time.RFC3339)
					}
					own := lastKnownPriceDTO{Market: "us", QuoteAxis: axis, Price: &price, PriceDate: now.In(ussession.Location()).Format("2006-01-02"), Source: "daily_observation", CacheObservedAt: &observed, PollIntervalMs: 180000}
					got := own
					if tc.live {
						value := 300.0
						stamp := now.Add(-time.Second).Format(time.RFC3339)
						native := lastKnownPriceDTO{Market: "us", QuoteAxis: tc.phase, Price: &value, PriceDate: own.PriceDate, Source: "feed_snapshot", QuotedAt: &stamp}
						if lastKnownDisplayAfter(native, got, axis, now, 3*time.Minute, open && known) {
							got = native
						}
					}
					if open {
						if got.QuoteAxis != axis || *got.Price != 300 {
							t.Fatal("active native session did not advance", got)
						}
					} else if got.QuoteAxis != axis || *got.Price != price {
						t.Fatal("inactive requested session was replaced", got)
					}
				})
			}
		}
	}
}

func TestR2UnknownNeverReplacesKnownAxisAndOpeningWithoutAxisUsesFirstTrade(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-12T09:01:00+09:00")
	ownPrice, livePrice := 1271000.0, 1285000.0
	stamp := now.Add(-time.Second).Format(time.RFC3339)
	own := lastKnownPriceDTO{Market: "kr", QuoteAxis: "krx", Price: &ownPrice, PriceDate: "2026-11-12"}
	native := lastKnownPriceDTO{Market: "kr", QuoteAxis: "unified", Price: &livePrice, PriceDate: "2026-11-12", QuotedAt: &stamp}
	open, known := lastKnownAxisContinuousState(&Deps{}, "kr", "krx", now)
	if open || known || lastKnownDisplayAfter(native, own, "krx", now, time.Minute, open && known) {
		t.Fatal("unknown allowed replacement")
	}
	record := n14BRecord("kr", "000660", "unified", "2026-11-12", stamp, livePrice)
	d := &Deps{OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}}}
	d.LastKnownQuotes = n14BWriteRecords(t, record)
	got := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "000660", marketdata.Quote{}, now, map[string]marketdata.LastKnownRecord{"unified": record}, nil, false)
	if got.Price == nil || *got.Price != livePrice || got.QuoteAxis != "unified" || got.RequestedAxisOpen == nil || !*got.RequestedAxisOpen || got.QuotedAt == nil || *got.QuotedAt != stamp {
		t.Fatalf("first opening trade was hidden: %+v", got)
	}
}
