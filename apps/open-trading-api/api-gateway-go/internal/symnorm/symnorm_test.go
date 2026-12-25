package symnorm

import "testing"

func TestChartExchangeMapping(t *testing.T) {
	for _, raw := range []string{"81", "NYS", "NYSE", "AMS", "AMEX", "ARCA", "US-NYSE", "US-AMEX"} {
		if got := NormalizeOverseasChartExchange(raw); got != "81" {
			t.Fatalf("NormalizeOverseasChartExchange(%q) = %q, want 81", raw, got)
		}
	}
	for _, raw := range []string{"82", "NAS", "NASD", "NASDAQ", "US-NASDAQ"} {
		if got := NormalizeOverseasChartExchange(raw); got != "82" {
			t.Fatalf("NormalizeOverseasChartExchange(%q) = %q, want 82", raw, got)
		}
	}
	for _, raw := range []string{"", "bogus"} {
		if got := NormalizeOverseasChartExchange(raw); got != "" {
			t.Fatalf("NormalizeOverseasChartExchange(%q) = %q, want empty", raw, got)
		}
	}
	if v, ok := NormalizeDeskChartExchange(" nas "); !ok || v != "NAS" {
		t.Fatalf("NormalizeDeskChartExchange = %q %v", v, ok)
	}
	if _, ok := NormalizeDeskChartExchange("NYSE"); ok {
		t.Fatal("desk exchange must accept only NAS/NYS/AMS")
	}
}

func TestKRAndUSCatalogExchange(t *testing.T) {
	if NormalizeKRExchange(" KOSPI ") != "kospi" || NormalizeKRExchange("NASDAQ") != "" {
		t.Fatal("NormalizeKRExchange mismatch")
	}
	if NormalizeUSCatalogExchange(" nasdaq ") != "NAS" || NormalizeUSCatalogExchange("amex") != "AMS" || NormalizeUSCatalogExchange("arca") != "ARCA" {
		t.Fatal("NormalizeUSCatalogExchange mismatch")
	}
	if code, ok := ParseOverseasNatcode(""); !ok || code != "US" {
		t.Fatalf("ParseOverseasNatcode empty = %q %v", code, ok)
	}
	if _, ok := ParseOverseasNatcode("JP"); ok {
		t.Fatal("ParseOverseasNatcode must reject non-US")
	}
}

func TestBrokerExchangeMappings(t *testing.T) {
	if KISMarketToLSExchange("nx") != "N" || KISMarketToLSExchange("unified") != "U" || KISMarketToLSExchange("J") != "K" {
		t.Fatal("KISMarketToLSExchange mismatch")
	}
	if OverseasDaytimeExchange("NYS") != "BAY" || OverseasDaytimeExchange("AMS") != "BAA" || OverseasDaytimeExchange("NAS") != "BAQ" {
		t.Fatal("OverseasDaytimeExchange mismatch")
	}
	if code, err := KiwoomOverseasExchange("nasdaq"); err != nil || code != "ND" {
		t.Fatalf("KiwoomOverseasExchange = %q %v", code, err)
	}
	if _, err := KiwoomOverseasExchange("bogus"); err == nil {
		t.Fatal("KiwoomOverseasExchange must reject unknown")
	}
	if code, err := LSOverseasMarket("NYS"); err != nil || code != "81" {
		t.Fatalf("LSOverseasMarket = %q %v", code, err)
	}
	if _, err := LSOverseasMarket("AMEX"); err == nil {
		t.Fatal("LSOverseasMarket must reject AMEX")
	}
	if KiwoomExchangeNameCode("NASDAQ") != "NAS" || KiwoomExchangeNameCode("NYSE") != "NYS" || KiwoomExchangeNameCode("AMEX") != "AMS" || KiwoomExchangeNameCode("X") != "" {
		t.Fatal("KiwoomExchangeNameCode mismatch")
	}
	if LSMarketExchange("82") != "NAS" || LSMarketExchange("81") != "" {
		t.Fatal("LSMarketExchange mismatch")
	}
}
