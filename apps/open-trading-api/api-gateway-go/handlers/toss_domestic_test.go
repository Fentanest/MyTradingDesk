package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func TestTossHoldingsOfficialKRWCashAndFailurePartial(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cashStatus int
		cashBody   string
		wantCash   bool
		wantAmount int
	}{
		{name: "cash", cashStatus: http.StatusOK, cashBody: `{"result":{"currency":"KRW","cashBuyingPower":"250000"}}`, wantCash: true, wantAmount: 250000},
		{name: "real zero", cashStatus: http.StatusOK, cashBody: `{"result":{"currency":"KRW","cashBuyingPower":"0"}}`, wantCash: true},
		{name: "lookup failure", cashStatus: http.StatusServiceUnavailable, cashBody: `{"message":"upstream unavailable"}`},
		{name: "missing amount", cashStatus: http.StatusOK, cashBody: `{"result":{"currency":"KRW"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/oauth2/token":
					_, _ = w.Write([]byte(`{"access_token":"test-only","expires_in":3600}`))
				case "/api/v1/accounts":
					_, _ = w.Write([]byte(`{"result":[{"accountNo":"fixture-private-account","accountSeq":1,"accountType":"BROKERAGE"}]}`))
				case "/api/v1/holdings":
					_, _ = w.Write([]byte(`{"result":{"items":[{"symbol":"005930","marketCountry":"KR","name":"fixture stock","quantity":"2","averagePurchasePrice":"100","lastPrice":"120","marketValue":{"amount":"240"},"profitLoss":{"amount":"40"}}],"totalPurchaseAmount":"200","marketValue":{"amount":"240"},"profitLoss":{"amount":"40"}}}`))
				case "/api/v1/buying-power":
					if r.URL.Query().Get("currency") != "KRW" {
						t.Errorf("buying-power currency = %q", r.URL.RawQuery)
					}
					w.WriteHeader(tc.cashStatus)
					_, _ = w.Write([]byte(tc.cashBody))
				default:
					t.Errorf("unexpected upstream path %q", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)
			client := toss.NewClient(&config.Config{TossProdAppKey: "test-only", TossProdSecretKey: "test-only", TossProdURL: upstream.URL})
			app := fiber.New()
			app.Get("/account", func(c *fiber.Ctx) error { return tossOrderAccount(c, &Deps{Toss: client}, "prod") })
			app.Get("/info", func(c *fiber.Ctx) error { return tossAccountInfo(c, &Deps{Toss: client}, "prod") })
			req := httptest.NewRequest(http.MethodGet, "/account", nil)
			req.Header.Set("X-User-Id", "toss-cash-"+strings.ReplaceAll(tc.name, " ", "-"))
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var envelope struct {
				Data struct {
					Deposit  map[string]any   `json:"deposit"`
					Holdings []map[string]any `json:"holdings"`
				} `json:"data"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK || len(envelope.Data.Holdings) != 1 {
				t.Fatalf("status=%d holdings=%d", resp.StatusCode, len(envelope.Data.Holdings))
			}
			summary := envelope.Data.Deposit
			if tc.wantCash {
				if summary["deposit"] != float64(tc.wantAmount) || summary["total_eval"] != float64(tc.wantAmount+240) || summary["cash_basis"] != "toss_krw_buying_power" || summary["valuation_status"] != "complete" {
					t.Fatalf("cash summary = %#v", summary)
				}
			} else if summary["deposit"] != nil || summary["total_eval"] != nil || summary["valuation_status"] != "partial" || summary["cash_state"] != "unavailable" || summary["cash_reason"] == "" || strings.Contains(asString(summary["cash_reason"]), "upstream unavailable") {
				t.Fatalf("failed cash lookup summary = %#v", summary)
			}
			infoResp, err := app.Test(httptest.NewRequest(http.MethodGet, "/info", nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer infoResp.Body.Close()
			var body bytes.Buffer
			if _, err := body.ReadFrom(infoResp.Body); err != nil {
				t.Fatal(err)
			}
			if infoResp.StatusCode != http.StatusOK || strings.Contains(body.String(), "fixture-private-account") || strings.Contains(body.String(), "test-only") || !strings.Contains(body.String(), "fixt****") {
				t.Fatalf("account response did not mask identifier")
			}
		})
	}
}

func TestTossOrderHistoryTransformsOpenAndClosedRawOrders(t *testing.T) {
	var mu sync.Mutex
	requestedStatuses := make([]string, 0, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth2/token":
			_, _ = w.Write([]byte(`{"access_token":"fixture-token","expires_in":3600}`))
		case "/api/v1/accounts":
			_, _ = w.Write([]byte(`{"result":[{"accountNo":"123-45","accountSeq":77,"accountType":"BROKERAGE"}]}`))
		case "/api/v1/orders":
			status := r.URL.Query().Get("status")
			mu.Lock()
			requestedStatuses = append(requestedStatuses, status)
			mu.Unlock()
			var payload string
			switch status {
			case "OPEN":
				payload = `{"result":{"orders":[{"orderId":"OPEN-1","symbol":"005930","marketCountry":"KR","side":"BUY","quantity":10,"price":70000,"status":"OPEN","orderedAt":"2026-08-25T09:01:02+09:00","execution":{"filledQuantity":3,"averageFilledPrice":70100,"filledAmount":210300}}],"hasNext":false,"nextCursor":""}}`
			case "CLOSED":
				payload = `{"result":{"orders":[{"orderId":"CLOSED-1","symbol":"000660","marketCountry":"KR","side":"SELL","quantity":4,"price":120000,"status":"FILLED","orderedAt":"2026-08-25T10:03:04+09:00","execution":{"filledQuantity":4,"averageFilledPrice":121000,"filledAmount":484000}}],"hasNext":false,"nextCursor":""}}`
			default:
				http.Error(w, "unexpected status", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(payload))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	client := toss.NewClient(&config.Config{
		TossProdAppKey:    "fixture-key",
		TossProdSecretKey: "fixture-secret",
		TossProdURL:       upstream.URL,
	})
	app := fiber.New()
	RegisterOrders(app.Group("/api/domestic-stock/order"), &Deps{Toss: client})

	query := url.Values{}
	query.Set("execution_provider", "toss")
	query.Set("execution_profile", "prod")
	req := httptest.NewRequest(http.MethodGet, "/api/domestic-stock/order/history?"+query.Encode(), nil)
	req.Header.Set("X-User-Id", "toss-open-closed-raw-fixture")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("history request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var envelope struct {
		Data struct {
			Orders     []map[string]any `json:"orders"`
			TotalCount int              `json:"total_count"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode history response: %v", err)
	}
	if envelope.Data.TotalCount != 2 || len(envelope.Data.Orders) != 2 {
		t.Fatalf("OPEN+CLOSED rows not merged: %+v", envelope.Data)
	}
	orders := map[string]map[string]any{}
	for _, order := range envelope.Data.Orders {
		orders[asString(order["order_no"])] = order
	}
	if got := asInt(orders["OPEN-1"]["filled_qty"]); got != 3 {
		t.Fatalf("OPEN filled quantity = %d, want 3", got)
	}
	if got := asInt(orders["OPEN-1"]["unfilled_qty"]); got != 7 {
		t.Fatalf("OPEN unfilled quantity = %d, want 7", got)
	}
	if got := asInt(orders["CLOSED-1"]["total_filled_amount"]); got != 484000 {
		t.Fatalf("CLOSED filled amount = %d, want 484000", got)
	}
	if got := asInt(orders["CLOSED-1"]["unfilled_qty"]); got != 0 {
		t.Fatalf("FILLED unfilled quantity = %d, want 0", got)
	}

	mu.Lock()
	statuses := append([]string(nil), requestedStatuses...)
	mu.Unlock()
	sort.Strings(statuses)
	if len(statuses) != 2 || statuses[0] != "CLOSED" || statuses[1] != "OPEN" {
		t.Fatalf("raw status groups requested = %v, want [CLOSED OPEN]", statuses)
	}
}
