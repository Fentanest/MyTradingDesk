package handlers

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

// No broker clients, credentials or transport: exercise the real capability,
// resolution and raw encoder with synthetic order snapshots only.
func TestR3NativeOverseasOrderTypesReachResolutionAndWire(t *testing.T) {
	for _, tc := range []struct {
		name, provider, side, at string
		market, unknown          bool
	}{
		{"kiwoom-regular-buy", "kiwoom", "BUY", "2026-09-04T14:00:00Z", true, false},
		{"ls-regular-sell", "ls", "SELL", "2026-09-04T14:00:00Z", true, false},
		{"ls-buy-unverified", "ls", "BUY", "2026-09-04T14:00:00Z", false, false},
		{"kiwoom-daytime-unverified", "kiwoom", "BUY", "2026-09-04T01:00:00Z", false, false},
		{"ls-pre-unverified", "ls", "SELL", "2026-09-04T08:00:00Z", false, false},
		{"kis-native-unverified", "kis", "BUY", "2026-09-04T14:00:00Z", false, false},
		{"calendar-unknown", "kiwoom", "BUY", "2026-09-04T14:00:00Z", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, _ := time.Parse(time.RFC3339, tc.at)
			authority := &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return now }}
			if tc.unknown {
				authority.Calendar = nil
			}
			cap := authority.Capability(tc.provider, "prod", "us", "AAPL", tc.side, "")
			if containsVenue(cap.SupportedOrderTypes, "market") != tc.market {
				t.Fatalf("capability: %+v", cap)
			}
			app := fiber.New()
			RegisterOrderAuthority(app.Group("/order"), &Deps{OrderAuthority: authority})
			status, body := n6Request(t, app, "/order/preview", tc.provider, OrderResolutionRequest{Operation: "new", Market: "us", StockCode: "AAPL", Action: tc.side, Quantity: 2, Price: 0, OrderType: "market", RequestedVenue: "NASD"})
			if !tc.market {
				if status == 200 {
					t.Fatalf("unsupported accepted: %s", body)
				}
				return
			}
			var resolution OrderResolution
			if status != 200 || json.Unmarshal(body, &resolution) != nil || resolution.ResolvedOrderTypeCode != "03" || resolution.NormalizedPrice != 0 {
				t.Fatalf("resolution %d %s", status, body)
			}
			raw := map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NASD", "ORD_QTY": "2", "OVRS_ORD_UNPR": "0.00", "ORD_DVSN": resolution.ResolvedOrderTypeCode, "ord_dv": map[string]string{"BUY": "buy", "SELL": "sell"}[tc.side], "session": "regular"}
			wire, err := prepareOverseasCall(nil, tc.provider, "order", raw)
			if err != nil {
				t.Fatal(err)
			}
			if tc.provider == "kiwoom" {
				if wire.Body["trde_tp"] != "03" || wire.Body["ord_uv"] != "" {
					t.Fatalf("wire %+v", wire)
				}
			} else if asMap(wire.Body["COSAT00301InBlock1"])["OrdprcPtnCode"] != "03" {
				t.Fatalf("wire %+v", wire)
			}
			raw["ORD_DVSN"] = "00"
			if _, err := prepareOverseasCall(nil, tc.provider, "order", raw); err == nil {
				t.Fatal("zero-price limit silently became market")
			}
		})
	}
}
