package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

// Public master rows observed on 2026-10-20, not a guessed stock classification.
// Holding symbols match the reported incident and catalog GETs. Quantities and
// prices below are synthetic; no broker account response is stored in this test.
func TestPortfolioCatalogObservedMasters(t *testing.T) {
	raw, err := os.ReadFile("testdata/portfolio-classification-master-20261020.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for market, rows := range fixture {
		path := filepath.Join(root, "shared", "catalog", market, "symbols.json")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, rows, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var holdings []portfoliomodel.Holding
	for _, code := range []string{"000660", "005930", "009150", "024110", "032830", "257720", "069500", "500067"} {
		holdings = append(holdings, portfolioDomesticHoldings([]fiber.Map{{"stock_code": code, "quantity": 1, "avg_price": 100}}, time.Time{})...)
	}
	// AU-W-COST-F2 adds the KIS master [22] classification values observed on
	// 2026-10-03: AGG bond ETF 001, FNGU ETN 002, ACP closed-end fund 004.
	for _, code := range []string{"STX", "AMZN", "NET", "HPE", "HPQ", "IBM", "SPY", "AGG", "FNGU", "ACP"} {
		holdings = append(holdings, portfolioTossHolding(map[string]any{"symbol": code, "marketCountry": "US", "currency": "USD", "quantity": "1", "averagePurchasePrice": "100"}, time.Time{}))
	}
	enrichPortfolioHoldings(root, holdings)
	for _, h := range holdings {
		t.Run(h.Symbol, func(t *testing.T) {
			instrument, board := "stock", ""
			if h.Market == "kr" {
				board = "KOSPI"
				if h.Symbol == "257720" {
					board = "KOSDAQ"
				}
			}
			reason := ""
			switch h.Symbol {
			case "069500", "SPY", "AGG":
				instrument = "ETF"
			case "500067", "FNGU":
				instrument = "ETN"
			case "ACP":
				instrument, reason = "", "instrument_master_ambiguous"
			}
			if h.InstrumentType != instrument || h.ListingBoard != board || h.ClassificationReason != reason {
				t.Fatalf("master classification: %s %s/%s reason=%s", h.Symbol, h.ListingBoard, h.InstrumentType, h.ClassificationReason)
			}
		})
	}
}

func TestPortfolioCatalogUncertainMasters(t *testing.T) {
	for _, tc := range []struct{ name, kr, us, reason string }{
		{"missing_files", "", "", "instrument_master_unavailable"},
		{"invalid_files", "{", "{", "instrument_master_unavailable"},
		{"absent_symbol", `[{"code":"OTHER"}]`, `[{"symbol":"OTHER"}]`, "instrument_master_missing"},
		{"missing_class", `[{"code":"005930","market":"KOSPI"}]`, `[{"symbol":"AMZN"}]`, "instrument_master_ambiguous"},
		{"conflicting_class", `[{"code":"005930","market":"KOSPI","security_group":"ST","etf_gubun":"1"}]`, `[{"symbol":"AMZN","security_type":"4"}]`, "instrument_master_ambiguous"},
		{"duplicate_identity", `[{"code":"005930","market":"KOSPI","security_group":"ST","etf_gubun":" "},{"code":"005930"}]`, `[{"symbol":"AMZN","security_type":"2"},{"symbol":"AMZN","security_type":"3"}]`, "instrument_master_ambiguous"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for market, raw := range map[string]string{"kr": tc.kr, "us": tc.us} {
				if raw == "" {
					continue
				}
				path := filepath.Join(root, "shared", "catalog", market, "symbols.json")
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
					t.Fatal(err)
				}
			}
			holdings := []portfoliomodel.Holding{{Market: "kr", Symbol: "005930"}, {Market: "us", Symbol: "AMZN"}}
			enrichPortfolioHoldings(root, holdings)
			for _, h := range holdings {
				if h.InstrumentType != "" || h.ClassificationReason != tc.reason {
					t.Fatalf("unknown master guessed: %#v", h)
				}
			}
		})
	}
}
