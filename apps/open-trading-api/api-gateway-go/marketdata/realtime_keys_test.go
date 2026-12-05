package marketdata

import "testing"

func TestRealtimeCoordinateKeysSeparatePhysicalAxes(t *testing.T) {
	for _, axis := range []string{"krx", "nxt", "unified"} {
		c := RealtimeCoordinate{Market: "kr", ListingExchange: "kospi", Symbol: "000660", FeedAxis: axis}
		id := "kr:kospi:000660:" + axis
		if got, err := c.Identity(); err != nil || got != id {
			t.Fatal(got, err)
		}
		last, e1 := c.LastKey()
		book, e2 := c.OrderbookKey()
		candle, e3 := c.CandleKey()
		if e1 != nil || e2 != nil || e3 != nil || last != "md:last:"+id || book != "md:orderbook:"+id || candle != "md:candle:"+id+":1m" {
			t.Fatal(last, book, candle, e1, e2, e3)
		}
	}
	us := RealtimeCoordinate{Market: " US ", ListingExchange: "us-nasdaq", Symbol: "msft", FeedAxis: "us-nasdaq"}
	if got, err := us.CandleKey(); err != nil || got != "md:candle:us:us-nasdaq:MSFT:us-nasdaq:1m" {
		t.Fatal(got, err)
	}
	other := RealtimeCoordinate{Market: "kr", ListingExchange: "kosdaq", Symbol: "000660", FeedAxis: "krx"}
	if got, err := other.LastKey(); err != nil || got != "md:last:kr:kosdaq:000660:krx" {
		t.Fatal("listing dimension lost", got, err)
	}
}

// L7-G2-1 absorbs the missing v2 US golden cases. The Redis key bytes must
// stay identical: the US feed axis is the listing, never the selected session.
func TestL7G2USCoordinateKeyGolden(t *testing.T) {
	c := RealtimeCoordinate{Market: "us", ListingExchange: "us-nasdaq", Symbol: "AAPL", FeedAxis: "us-nasdaq"}
	if got, err := c.LastKey(); err != nil || got != "md:last:us:us-nasdaq:AAPL:us-nasdaq" {
		t.Fatalf("last key: %q %v", got, err)
	}
	if got, err := c.OrderbookKey(); err != nil || got != "md:orderbook:us:us-nasdaq:AAPL:us-nasdaq" {
		t.Fatalf("orderbook key: %q %v", got, err)
	}
}

func TestRealtimeCoordinateIncompleteOrWrongAxisDoesNotBecomeDefault(t *testing.T) {
	for _, c := range []RealtimeCoordinate{
		{Market: "kr", ListingExchange: "kospi", Symbol: "000660"},
		{Market: "us", Symbol: "MSFT", FeedAxis: "us-nasdaq"},
		{Market: "kr", ListingExchange: "kospi", Symbol: "000660", FeedAxis: "regular"},
		{Market: "us", ListingExchange: "us-nasdaq", Symbol: "MSFT", FeedAxis: "regular"},
		{Market: "us", ListingExchange: "us-nyse", Symbol: "MSFT", FeedAxis: "us-nasdaq"},
		{Market: "kr", ListingExchange: "kospi", Symbol: "000660:other", FeedAxis: "krx"},
	} {
		for _, key := range []func() (string, error){c.Identity, c.LastKey, c.OrderbookKey, c.CandleKey} {
			if got, err := key(); err != ErrInvalidRealtimeCoordinate || got != "" {
				t.Fatal("invalid coordinate produced a key", c, got, err)
			}
		}
	}
}

func TestRealtimeCoordinateTickChannels(t *testing.T) {
	for _, axis := range []string{"krx", "nxt", "unified"} {
		c := RealtimeCoordinate{Market: "kr", ListingExchange: "kospi", Symbol: "005930", FeedAxis: axis}
		if got, err := c.TickChannel(); err != nil || got != "md:tick:kr:kospi:005930:"+axis {
			t.Fatalf("trade topic: %q %v", got, err)
		}
		if got, err := c.OrderbookTickChannel(); err != nil || got != "md:obtick:kr:kospi:005930:"+axis {
			t.Fatalf("book topic: %q %v", got, err)
		}
	}
	if _, err := (RealtimeCoordinate{}).TickChannel(); err == nil {
		t.Fatal("empty coordinate produced a tick topic")
	}
}
