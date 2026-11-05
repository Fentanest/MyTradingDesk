package marketdata

import (
	"encoding/json"
	"testing"
)

func TestNativeExecutionPriceBasisReachesQuoteWire(t *testing.T) {
	// TickStream and Quotes both use ParseSnapshot. These are the original
	// normalized fields; feed frames do not supply a price_basis field.
	for _, input := range []struct{ code, market, price string }{
		{"005930", "kospi", "71300"},
		{"AAPL", "us-nasdaq", "349.45"},
	} {
		t.Run(input.code, func(t *testing.T) {
			quote := ParseSnapshot(input.code, map[string]string{
				"market": input.market, "price": input.price,
			})
			body, err := json.Marshal(quote)
			if err != nil {
				t.Fatal(err)
			}
			var wire map[string]any
			if err := json.Unmarshal(body, &wire); err != nil {
				t.Fatal(err)
			}
			if wire["price_basis"] != "raw" || wire["price"] != quote.Price {
				t.Fatalf("native execution quote lost its price or basis: %s", body)
			}
		})
	}
	if quote := ParseSnapshot("AAPL", nil); quote.Present {
		t.Fatalf("absent quote acquired a price basis: %+v", quote)
	}
}
