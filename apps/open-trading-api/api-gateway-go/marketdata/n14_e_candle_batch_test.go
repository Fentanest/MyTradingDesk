package marketdata

import (
	"context"
	"fmt"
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

// The real reader against a real Redis: the same symbol's J/NX/UN series sit in
// three physical keys and each axis reads only its own. Requires the isolated
// REDIS_TEST_URL, redirected to this package's own DB (DB 12), like the E0
// harness.
func TestN14EBoundedReaderReadsExactPhysicalKeyPerAxisFromRedis(t *testing.T) {
	url := IsolatedTestRedisURL(t)
	client, err := New(url)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx := context.Background()
	if client.rdb.Options().DB != MarketdataTestRedisDB {
		t.Fatalf("REDIS_TEST_URL must select the isolated DB %d; got %d", MarketdataTestRedisDB, client.rdb.Options().DB)
	}
	want := map[string]float64{"krx": 100, "nxt": 200, "unified": 300}
	var keys []string
	var coords []RealtimeCoordinate
	for axis, closePrice := range want {
		coord := RealtimeCoordinate{Market: "kr", ListingExchange: "kospi", Symbol: "005930", FeedAxis: axis}
		key, err := coord.CandleKey()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
		coords = append(coords, coord)
		row := fmt.Sprintf(`{"ts":1789693200,"o":%[1]v,"h":%[1]v,"l":%[1]v,"c":%[1]v,"v":1}`, closePrice)
		if err := client.rdb.Del(ctx, key).Err(); err != nil {
			t.Fatal(err)
		}
		if err := client.rdb.RPush(ctx, key, row).Err(); err != nil {
			t.Fatal(err)
		}
	}
	// A bare-key row for the same code must never be what an axis read returns.
	bare := "md:candle:005930:1m"
	keys = append(keys, bare)
	if err := client.rdb.Del(ctx, bare).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.rdb.RPush(ctx, bare, `{"ts":1789693200,"o":999,"h":999,"l":999,"c":999,"v":1}`).Err(); err != nil {
		t.Fatal(err)
	}
	defer client.rdb.Del(ctx, keys...)
	results := client.BatchCandlesBounded(ctx, coords, 10)
	if len(results) != len(coords) {
		t.Fatalf("results=%d", len(results))
	}
	for i, result := range results {
		axis := coords[i].FeedAxis
		if result.Status != CandleBatchOK || len(result.Bars) != 1 || result.Bars[0].Cls != want[axis] {
			t.Fatalf("%s: %#v", axis, result)
		}
	}
}
