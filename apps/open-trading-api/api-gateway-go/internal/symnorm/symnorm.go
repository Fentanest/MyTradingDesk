// Package symnorm holds gateway-specific analyst/broker exchange mappings.
// Pure symbol validation and normalization lives in pkg/svckit/symnorm.
package symnorm

import (
	"fmt"
	"strings"
)

// NormalizeOverseasChartExchange maps a desk exchange selector to the LS
// overseas chart exchcd (81 New York/AMEX, 82 NASDAQ). Unknown stays "".
func NormalizeOverseasChartExchange(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "81", "NYS", "NYSE", "AMS", "AMEX", "ARCA", "US-NYSE", "US-AMEX":
		return "81"
	case "82", "NAS", "NASD", "NASDAQ", "US-NASDAQ":
		return "82"
	default:
		return ""
	}
}

// NormalizeDeskChartExchange upper-trims a desk exchange value and reports
// whether it is one of the three accepted desk codes.
func NormalizeDeskChartExchange(raw string) (string, bool) {
	value := strings.ToUpper(strings.TrimSpace(raw))
	return value, value == "NAS" || value == "NYS" || value == "AMS"
}

// NormalizeKRExchange maps a domestic listing market name to its lowercase id.
func NormalizeKRExchange(market string) string {
	switch strings.ToLower(strings.TrimSpace(market)) {
	case "kosdaq":
		return "kosdaq"
	case "kospi":
		return "kospi"
	default:
		return ""
	}
}

// NormalizeUSCatalogExchange maps an exchange alias to the catalog's NAS/NYS/AMS
// form. Unknown values pass through upper-trimmed.
func NormalizeUSCatalogExchange(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "NASD", "NAS", "NASDAQ":
		return "NAS"
	case "NYSE", "NYS":
		return "NYS"
	case "AMEX", "AMS":
		return "AMS"
	default:
		return strings.ToUpper(strings.TrimSpace(raw))
	}
}

// ParseOverseasNatcode normalizes the natcode query. Only US is supported.
func ParseOverseasNatcode(raw string) (string, bool) {
	natcode := strings.ToUpper(strings.TrimSpace(raw))
	if natcode == "" {
		natcode = "US"
	}
	if !IsValidOverseasNatcode(natcode) {
		return "", false
	}
	return natcode, true
}

// IsValidOverseasNatcode reports whether natcode is the supported US code.
func IsValidOverseasNatcode(natcode string) bool { return natcode == "US" }

// KISMarketToLSExchange maps the desk market selector to the LS exchgubun.
func KISMarketToLSExchange(market string) string {
	switch strings.ToUpper(strings.TrimSpace(market)) {
	case "NX", "NXT", "N":
		return "N"
	case "UN", "UNIFIED", "U":
		return "U"
	default:
		return "K"
	}
}

// OverseasDaytimeExchange maps a regular exchange code to the KIS daytime
// exchange (NYS->BAY, AMS->BAA, NAS->BAQ).
func OverseasDaytimeExchange(exchange string) string {
	switch strings.ToUpper(strings.TrimSpace(exchange)) {
	case "NYS", "NYSE", "BAY":
		return "BAY"
	case "AMS", "AMEX", "BAA":
		return "BAA"
	default:
		return "BAQ"
	}
}

// KiwoomOverseasExchange maps a desk/exchange alias to Kiwoom's ND/NY/NA code.
func KiwoomOverseasExchange(value string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "NAS", "NASD", "NASDAQ", "BAQ", "ND":
		return "ND", nil
	case "NYS", "NYSE", "BAY", "NY":
		return "NY", nil
	case "AMS", "AMEX", "BAA", "NA":
		return "NA", nil
	default:
		return "", fmt.Errorf("unsupported Kiwoom overseas exchange %q", value)
	}
}

// LSOverseasMarket maps a desk/exchange alias to LS OrdMktCode. AMEX is
// deliberately unsupported because LS does not document it.
func LSOverseasMarket(value string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "NAS", "NASD", "NASDAQ", "BAQ", "ND", "82":
		return "82", nil
	case "NYS", "NYSE", "BAY", "NY", "81":
		return "81", nil
	case "AMS", "AMEX", "BAA", "NA":
		return "", fmt.Errorf("LS official OpenAPI does not document an AMEX OrdMktCode")
	default:
		return "", fmt.Errorf("unsupported LS overseas exchange %q", value)
	}
}

// KiwoomExchangeNameCode maps a Kiwoom balance exchange name to NAS/NYS/AMS.
func KiwoomExchangeNameCode(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "NASDAQ":
		return "NAS"
	case "NYSE":
		return "NYS"
	case "AMEX":
		return "AMS"
	}
	return ""
}

// LSMarketExchange maps LS FcurrMktCode to the desk exchange code. Only 82 is
// recognized; 81 cannot separate NYSE from AMEX.
func LSMarketExchange(value string) string {
	if strings.TrimSpace(value) == "82" {
		return "NAS"
	}
	return ""
}
