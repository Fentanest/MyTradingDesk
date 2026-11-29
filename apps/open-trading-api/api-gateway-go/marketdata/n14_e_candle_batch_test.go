package marketdata

import (
	"context"
	"testing"
)

func TestN14EBoundedReaderReturnsOneTypedFailurePerRequestedCoordinateWhenUnavailable(t *testing.T) {
	coords := []RealtimeCoordinate{
		{Market: "us", ListingExchange: "us-nasdaq", Symbol: "AAPL", FeedAxis: "us-nasdaq"},
		{Market: "us", ListingExchange: "us-nasdaq", Symbol: "MSFT", FeedAxis: "us-nasdaq"},
		{Market: "kr", ListingExchange: "kospi", Symbol: "005930", FeedAxis: ""}, // no axis: never defaulted
	}
	results := (*Client)(nil).BatchCandlesBounded(context.Background(), coords, 10)
	if len(results) != 3 || results[0].Code != "AAPL" || results[0].Status != CandleBatchRedisError || results[1].Code != "MSFT" || results[1].Status != CandleBatchRedisError ||
		results[2].Status != CandleBatchInvalidCode {
		t.Fatalf("results=%#v", results)
	}
}
