package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestNormalizeStockCode(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "domestic six digits", input: "005930", want: "005930"},
		{name: "domestic prefixed six digits", input: "A005930", want: "005930"},
		{name: "domestic short digits", input: "5930", want: "005930"},
		{name: "domestic prefixed short digits", input: "A5930", want: "005930"},
		{name: "domestic lowercase prefix and whitespace", input: " a5930 ", want: "005930"},
		{name: "domestic seven digits", input: "1234567", want: ""},
		{name: "domestic prefixed seven digits", input: "A1234567", want: ""},
		{name: "amazon", input: "AMZN", want: "AMZN"},
		{name: "apple", input: "AAPL", want: "AAPL"},
		{name: "amd", input: "AMD", want: "AMD"},
		{name: "broadcom", input: "AVGO", want: "AVGO"},
		{name: "adobe", input: "ADBE", want: "ADBE"},
		{name: "airbnb", input: "ABNB", want: "ABNB"},
		{name: "cloudflare", input: "NET", want: "NET"},
		{name: "microsoft", input: "MSFT", want: "MSFT"},
		{name: "lowercase ticker", input: "amzn", want: "AMZN"},
		{name: "ticker with whitespace", input: " AMZN ", want: "AMZN"},
		{name: "empty", input: "", want: ""},
		{name: "whitespace only", input: " \t\n", want: ""},
		{name: "single A", input: "A", want: "A"},
		{name: "only As", input: "AAAA", want: "AAAA"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := normalizeStockCode(test.input); got != test.want {
				t.Fatalf("normalizeStockCode(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestParseBatchStockCodesNormalizesLeadingZeros(t *testing.T) {
	got := parseBatchStockCodes("003720,A3720,005930, 5930 ")
	want := []string{"003720", "005930"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseBatchStockCodes() = %#v, want %#v", got, want)
	}
}

func TestParseRealtimeCodesPreservesOverseasTickers(t *testing.T) {
	got := parseRealtimeCodes("AAPL,TSLA,NAS:NVDA,82MSFT,A005930,005930, 5930 ")
	want := []string{"AAPL", "TSLA", "NVDA", "MSFT", "005930"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseRealtimeCodes() = %#v, want %#v", got, want)
	}
}

func TestNormalizeTrendSymbolPadsLeadingZeros(t *testing.T) {
	if got := normalizeTrendSymbol("domestic", "A3720"); got != "A003720" {
		t.Fatalf("normalizeTrendSymbol() = %q, want %q", got, "A003720")
	}
}

func TestDomesticStockCodeContract(t *testing.T) {
	data, err := os.ReadFile("../../contracts/domestic-stock-code-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases [][2]string
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("invalid domestic code cases: %v", err)
	}
	for _, row := range cases {
		if got := normalizeDomesticStockCode(row[0]); got != row[1] {
			t.Errorf("normalizeDomesticStockCode(%q) = %q, want %q", row[0], got, row[1])
		}
	}
}

func TestDomesticAlphanumericCodeRoundTripsThroughWatchlistAndBatch(t *testing.T) {
	stored := normalizeTrendSymbol("domestic", "0005D0")
	if stored != "A0005D0" {
		t.Fatalf("stored code = %q, want A0005D0", stored)
	}
	if got := normalizeTrendSymbol("domestic", stored); got != stored {
		t.Fatalf("read watchlist code = %q, want %q", got, stored)
	}
	got := parseBatchStockCodes(stored + ",000050,00-050")
	want := []string{"0005D0", "000050"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseBatchStockCodes() = %#v, want %#v", got, want)
	}
}

func TestDomesticRealtimeCodesPreserveIdentity(t *testing.T) {
	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error {
		return c.JSON(parseRealtimeRequestCodes(c))
	})
	res, err := app.Test(httptest.NewRequest("GET", "/?market=J&codes=A0005D0,000050,8200A0,00-050", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var got []string
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	want := []string{"0005D0", "000050", "8200A0"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("domestic realtime codes = %#v, want %#v", got, want)
	}
}
