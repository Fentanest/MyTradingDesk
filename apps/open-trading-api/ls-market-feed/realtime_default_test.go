package main

import (
	"testing"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func TestFeedConstructorBindsOnlyItsConfiguredLegacyPhysicalCoordinate(t *testing.T) {
	for _, mode := range []string{"krx", "nxt", "unified", "", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			bus := &RedisBus{roller: NewMinuteRoller(nil)}
			feed := newFeed(Config{FeedMode: mode}, bus, kstZone)
			if feed.bus != bus {
				t.Fatal("constructor changed the publisher")
			}
			for _, axis := range []string{"krx", "nxt", "unified"} {
				coordinate := marketdata.RealtimeCoordinate{Market: "kr", ListingExchange: "kospi", Symbol: "000660", FeedAxis: axis}
				want := mode == axis
				if got := bus.IsDefaultRealtimeCoordinate(coordinate); got != want {
					t.Fatalf("mode=%q axis=%q got=%v want=%v", mode, axis, got, want)
				}
				bus.roller.legacySelector.mu.RLock()
				selector := bus.roller.legacySelector.selectCoordinate
				bus.roller.legacySelector.mu.RUnlock()
				if selector == nil || selector(coordinate) != want {
					t.Fatal("real constructor did not bind the roller's predicate")
				}
			}
			for _, listing := range []string{"us-nasdaq", "us-nyse", "us-amex"} {
				coordinate := marketdata.RealtimeCoordinate{Market: "us", ListingExchange: listing, Symbol: "AAPL", FeedAxis: listing}
				if !bus.IsDefaultRealtimeCoordinate(coordinate) {
					t.Fatal("logical US sessions must retain the verified single physical stream", listing)
				}
				coordinate.FeedAxis = "regular"
				if bus.IsDefaultRealtimeCoordinate(coordinate) {
					t.Fatal("a logical US session was accepted as a physical axis")
				}
			}
			if bus.IsDefaultRealtimeCoordinate(marketdata.RealtimeCoordinate{Market: "kr", Symbol: "000660", FeedAxis: "unified"}) {
				t.Fatal("missing listing must not be inferred")
			}
		})
	}
}

func TestDefaultCoordinateBindingAcceptsNilFixtureSurfacesWithoutGuessing(t *testing.T) {
	newFeed(Config{FeedMode: "krx"}, nil, kstZone)
	var absent *RedisBus
	coordinate := marketdata.RealtimeCoordinate{Market: "kr", ListingExchange: "kospi", Symbol: "000660", FeedAxis: "krx"}
	if absent.IsDefaultRealtimeCoordinate(coordinate) {
		t.Fatal("nil publisher supplied an authority")
	}
	bus := &RedisBus{}
	if bus.IsDefaultRealtimeCoordinate(coordinate) {
		t.Fatal("unconfigured publisher supplied a default")
	}
	newFeed(Config{FeedMode: "krx"}, bus, kstZone)
	if !bus.IsDefaultRealtimeCoordinate(coordinate) {
		t.Fatal("default configuration incorrectly depends on a candle roller")
	}
}
