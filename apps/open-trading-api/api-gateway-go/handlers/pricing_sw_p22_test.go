package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

func TestSWP22SettingsUnknownAccountsAndRetryToConfirmedEmpty(t *testing.T) {
	deps, source, ref := pricingFixtureDeps(t)
	deps.PortfolioRefresh = portfoliomodel.NewRefreshCoordinator(deps.Portfolio, nil, time.Now)
	source.calls.Store(0)
	app := fiber.New()
	app.Use(StandardizeHTTPErrors)
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	read := func(query string) (int, map[string]any) {
		t.Helper()
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/pricing/settings"+query, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var body map[string]any
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, body
	}
	status, body := read("")
	if status != 200 {
		t.Fatalf("unknown list: %d %+v", status, body)
	}
	data := body["data"].(map[string]any)
	rows := data["rows"].([]any)
	wantRows := len(deps.PricingContract.MarketCharges) + len(deps.PricingContract.BrokerPricing) + len(deps.PricingContract.FXPricing)
	if data["accounts_status"] != "unavailable" || len(data["accounts"].([]any)) != 0 || len(rows) == 0 || len(rows) != wantRows {
		t.Fatalf("unknown list must retain default rates: %+v", data)
	}
	for _, raw := range rows {
		if row := raw.(map[string]any); row["editable"] != false {
			t.Fatalf("unknown account must not enable account edits: %+v", row)
		}
	}
	deps.PortfolioRefresh.SeedCachePinned(portfoliomodel.OverviewCache{
		Mode: portfoliomodel.RefreshFastBalance, CompletedAt: time.Now(),
		Overview: portfoliomodel.Overview{Errors: []portfoliomodel.AccountError{{Broker: "kiwoom", Message: "unavailable"}}},
	})
	status, body = read("?account_ref=" + ref)
	if status != 200 {
		t.Fatalf("failed list with previous selection: %d %+v", status, body)
	}
	data = body["data"].(map[string]any)
	if data["accounts_status"] != "unavailable" || len(data["accounts"].([]any)) != 0 || data["selected_account_ref"] != nil || data["pricing_profile"] != nil || !reflect.DeepEqual(data["rows"], rows) {
		t.Fatalf("failed list must omit account settings and retain default rates: %+v", data)
	}
	deps.PortfolioRefresh.SeedCachePinned(portfoliomodel.OverviewCache{
		Mode: portfoliomodel.RefreshFastBalance, CompletedAt: time.Now(),
		Overview: portfoliomodel.Overview{Accounts: []portfoliomodel.Account{}},
	})
	status, body = read("")
	if status != 200 {
		t.Fatalf("confirmed empty retry: %d %+v", status, body)
	}
	data = body["data"].(map[string]any)
	if data["accounts_status"] != "available" || len(data["accounts"].([]any)) != 0 || !reflect.DeepEqual(data["rows"], rows) || source.calls.Load() != 0 {
		t.Fatalf("empty/retry must be cache only: %+v calls=%d", data, source.calls.Load())
	}
	deps.PricingContract = nil
	status, body = read("")
	if status != 503 {
		t.Fatalf("missing rate table must fail: %d %+v", status, body)
	}
}

func TestSWP22ProjectionRetainsCommissionAndPartialTotals(t *testing.T) {
	deps, source, ref := pricingFixtureDepsWithHoldings(t, []portfoliomodel.Holding{
		{Market: "kr", Symbol: "069500", ListingBoard: "KOSPI", InstrumentType: "ETF", Currency: "KRW", Quantity: 100, AveragePrice: 90000, PurchaseAmount: 9000000, EvaluationAmount: 10000000},
	})
	source.calls.Store(0)
	cache, _ := deps.PortfolioRefresh.Latest()
	cache.Overview.Accounts[0].NativeCoverage = []portfoliomodel.NativeSourceCoverage{
		{Currency: "KRW", HoldingsStatus: "complete", CashStatus: "complete", CashBasis: "fixture"},
		{Currency: "USD", HoldingsStatus: "complete", CashStatus: "complete", CashBasis: "fixture"},
	}
	deps.PortfolioRefresh.SeedCachePinned(cache)
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	request := `{"account_ref":"` + ref + `","venue_axis":"J","prices":[{"market":"kr","symbol":"069500","price":"100000","quoted_at":"` + now + `"}]}`
	response, err := app.Test(httptest.NewRequest(http.MethodPost, "/api/portfolio/projection", strings.NewReader(request)))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	// Decode via a small wire shape so the assertions cover serialized values.
	var wire struct {
		Data struct {
			Projections []projectionHoldingDTO       `json:"projections"`
			Totals      []portfoliomodel.NativeTotal `json:"native_currency_totals"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil || response.StatusCode != 200 || len(wire.Data.Projections) != 1 {
		t.Fatalf("response=%s err=%v", raw, err)
	}
	row := wire.Data.Projections[0]
	if row.Status != "partial" || row.LiquidationCost.Status != "partial" || row.LiquidationCost.Amount != nil || row.ProjectedAfterCostReturnPct != nil ||
		len(row.Components) != 2 || row.Components[0].Amount == nil || *row.Components[0].Amount != "1500" {
		t.Fatalf("commission lost or total falsely complete: %s", raw)
	}
	if len(wire.Data.Totals) != 2 || wire.Data.Totals[0].Currency != "KRW" || wire.Data.Totals[0].GrossReturnPct.Status != "available" ||
		wire.Data.Totals[0].ProjectedLiquidationCost.Status != "partial" || wire.Data.Totals[0].ProjectedAfterCostReturnPct.ValuePct != nil || source.calls.Load() != 0 {
		t.Fatalf("aggregate: %s calls=%d", raw, source.calls.Load())
	}
}
