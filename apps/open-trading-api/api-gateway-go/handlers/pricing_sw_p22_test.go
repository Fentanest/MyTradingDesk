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
	if _, err := deps.PricingSettings.SavePatch(ref, "kiwoom", "kiwoom.kr.stock.krx", map[string]string{"/notional_rate": "0.0002"}); err != nil {
		t.Fatal(err)
	}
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
		row := raw.(map[string]any)
		if row["editable"] != false {
			t.Fatalf("unknown account must not enable account edits: %+v", row)
		}
		if override, present := row["user_override"]; !present || override != nil {
			t.Fatalf("unknown account must expose an explicit null override: %+v", row)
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

func TestSWP22F3SettingsSavedOverrideIndependentOfCurrent(t *testing.T) {
	for _, tc := range []struct {
		name, broker, rowID string
		observed            bool
	}{
		{"observed", "toss", "toss.kr.stock.krx", true},
		{"fund_tax_unavailable", "ls", "ls.kr.etf.krx", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, source, ref := pricingFixtureDeps(t)
			cache, _ := deps.PortfolioRefresh.Latest()
			cache.Overview.Accounts[0].Broker = tc.broker
			if tc.observed {
				cache.Overview.Accounts[0].BrokerCommissionRates = []portfoliomodel.BrokerCommissionRate{{Market: "KR", Rate: "0.0001"}}
			}
			deps.PortfolioRefresh.SeedCachePinned(cache)
			deps.PricingSettings.SetKnownAccounts(map[string]string{ref: tc.broker})
			patch := map[string]string{"/notional_rate": "0.0002"}
			if _, err := deps.PricingSettings.SavePatch(ref, tc.broker, tc.rowID, patch); err != nil {
				t.Fatal(err)
			}
			source.calls.Store(0)
			app := fiber.New()
			RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
			response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/pricing/settings?account_ref="+ref, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var wire struct {
				Data struct {
					Rows []struct {
						RowID        string          `json:"row_id"`
						Current      map[string]any  `json:"current"`
						UserOverride json.RawMessage `json:"user_override"`
					} `json:"rows"`
				} `json:"data"`
			}
			if err := json.NewDecoder(response.Body).Decode(&wire); err != nil || response.StatusCode != 200 {
				t.Fatalf("settings status=%d error=%v", response.StatusCode, err)
			}
			found := false
			for _, row := range wire.Data.Rows {
				if row.RowID != tc.rowID {
					if string(row.UserOverride) != "null" {
						t.Fatalf("unsaved row %s override=%s; want explicit null", row.RowID, row.UserOverride)
					}
					continue
				}
				found = true
				var saved map[string]string
				if err := json.Unmarshal(row.UserOverride, &saved); err != nil || !reflect.DeepEqual(saved, patch) {
					t.Fatalf("saved patch lost: override=%s error=%v", row.UserOverride, err)
				}
				if row.Current["resolution_status"] != "user_asserted" || row.Current["notional_rate"] != "0.0002" {
					t.Fatalf("saved rate must take precedence: %+v", row.Current)
				}
			}
			if !found || source.calls.Load() != 0 {
				t.Fatalf("row found=%v broker fetches=%d", found, source.calls.Load())
			}
		})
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

func TestSWP22F5UserRatePrecedesOpaqueTotal(t *testing.T) {
	for _, override := range []bool{true, false} {
		name := "opaque_without_override"
		if override {
			name = "override"
		}
		t.Run(name, func(t *testing.T) {
			now := time.Date(2026, 10, 21, 1, 0, 0, 0, time.UTC)
			deps, source, ref := pricingFixtureDepsWithHoldings(t, []portfoliomodel.Holding{{
				Market: "kr", Symbol: "005930", ListingBoard: "KOSPI", InstrumentType: "stock", Currency: "KRW",
				Quantity: 10, AveragePrice: 90000, PurchaseAmount: 900000, EvaluationAmount: 1000000,
				BrokerProjectedCost: "1234", BrokerProjectionMode: "opaque_total", BrokerProjectionPrice: "100000",
				BrokerProjectionQuantity: "10", BrokerProjectionObservedAt: now.Add(-time.Second),
			}})
			cache, _ := deps.PortfolioRefresh.Latest()
			cache.Overview.Accounts[0].Broker = "ls"
			deps.PortfolioRefresh.SeedCachePinned(cache)
			deps.PricingSettings.SetKnownAccounts(map[string]string{ref: "ls"})
			if override {
				if _, err := deps.PricingSettings.SavePatch(ref, "ls", "ls.kr.stock.krx", map[string]string{"/notional_rate": "0.0002"}); err != nil {
					t.Fatal(err)
				}
			}
			source.calls.Store(0)
			app := fiber.New()
			app.Post("/projection", func(c *fiber.Ctx) error { return projectPortfolioCostsAt(c, deps, now) })
			body := `{"account_ref":"` + ref + `","venue_axis":"J","prices":[{"market":"kr","symbol":"005930","price":"100000","quoted_at":"` + now.Format(time.RFC3339Nano) + `"}]}`
			response, err := app.Test(httptest.NewRequest(http.MethodPost, "/projection", strings.NewReader(body)))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var projection struct {
				Data struct {
					Projections []projectionHoldingDTO `json:"projections"`
				} `json:"data"`
			}
			if err := json.NewDecoder(response.Body).Decode(&projection); err != nil || response.StatusCode != 200 || len(projection.Data.Projections) != 1 {
				t.Fatalf("projection status=%d body=%+v err=%v", response.StatusCode, projection, err)
			}
			row := projection.Data.Projections[0]
			wantTotal := "1234"
			want := map[string][2]string{"opaque_total": {"1234", "broker"}}
			if override {
				wantTotal = "2200"
				want = map[string][2]string{
					"broker_commission":             {"200", "overlay"},
					"kr_securities_transaction_tax": {"500", "default"},
					"kr_rural_special_tax":          {"1500", "default"},
				}
			}
			if row.Status != "available" || row.LiquidationCost.Amount == nil || *row.LiquidationCost.Amount != wantTotal || len(row.Components) != len(want) {
				t.Errorf("projection=%+v; want components=%v", row, want)
			}
			for _, component := range row.Components {
				expected, ok := want[component.ComponentID]
				if !ok || component.Amount == nil || *component.Amount != expected[0] || component.Source == nil || *component.Source != expected[1] {
					t.Errorf("component=%+v; want=%v", component, want)
				}
			}
			after, _ := deps.PortfolioRefresh.Latest()
			if !reflect.DeepEqual(after.Overview.Accounts[0].Holdings, cache.Overview.Accounts[0].Holdings) || source.calls.Load() != 0 {
				t.Fatal("observed total changed or broker fetch triggered")
			}
		})
	}
}

func TestSWP22F4UserRatePrecedesObservedRate(t *testing.T) {
	for _, tc := range []struct {
		name, rate, resolution, source, amount string
		override                               bool
	}{
		{"override", "0.0002", "user_asserted", "overlay", "200", true},
		{"observed_without_override", "0.0001", "observed", "broker", "100", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, source, ref := pricingFixtureDepsWithHoldings(t, []portfoliomodel.Holding{
				{Market: "kr", Symbol: "005930", ListingBoard: "KOSPI", InstrumentType: "stock", Currency: "KRW", Quantity: 10, AveragePrice: 90000, PurchaseAmount: 900000, EvaluationAmount: 1000000},
			})
			cache, _ := deps.PortfolioRefresh.Latest()
			cache.Overview.Accounts[0].Broker = "toss"
			cache.Overview.Accounts[0].BrokerCommissionRates = []portfoliomodel.BrokerCommissionRate{{Market: "KR", Rate: "0.0001", ObservedAt: time.Now().UTC()}}
			deps.PortfolioRefresh.SeedCachePinned(cache)
			deps.PricingSettings.SetKnownAccounts(map[string]string{ref: "toss"})
			if tc.override {
				if _, err := deps.PricingSettings.SavePatch(ref, "toss", "toss.kr.stock.krx", map[string]string{"/notional_rate": tc.rate}); err != nil {
					t.Fatal(err)
				}
			}
			source.calls.Store(0)
			app := fiber.New()
			RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
			response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/pricing/settings?account_ref="+ref, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var settings struct {
				Data pricingSettingsDTO `json:"data"`
			}
			if err := json.NewDecoder(response.Body).Decode(&settings); err != nil || response.StatusCode != 200 {
				t.Fatalf("settings status=%d err=%v", response.StatusCode, err)
			}
			found := false
			for _, row := range settings.Data.Rows {
				if row.RowID == "toss.kr.stock.krx" {
					found = true
					if row.Current == nil || row.Current.NotionalRate == nil || *row.Current.NotionalRate != tc.rate || row.Current.Resolution != tc.resolution {
						t.Errorf("current=%+v; want rate=%s resolution=%s", row.Current, tc.rate, tc.resolution)
					}
				}
			}
			if !found {
				t.Fatal("Toss commission settings row missing")
			}
			now := time.Now().UTC().Format(time.RFC3339Nano)
			body := `{"account_ref":"` + ref + `","venue_axis":"J","prices":[{"market":"kr","symbol":"005930","price":"100000","quoted_at":"` + now + `"}]}`
			response, err = app.Test(httptest.NewRequest(http.MethodPost, "/api/portfolio/projection", strings.NewReader(body)))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var projection struct {
				Data struct {
					Projections []projectionHoldingDTO `json:"projections"`
				} `json:"data"`
			}
			if err := json.NewDecoder(response.Body).Decode(&projection); err != nil || response.StatusCode != 200 || len(projection.Data.Projections) != 1 {
				t.Fatalf("projection status=%d body=%+v err=%v", response.StatusCode, projection, err)
			}
			row := projection.Data.Projections[0]
			if len(row.Components) == 0 {
				t.Fatalf("missing commission: %+v", row)
			}
			commission := row.Components[0]
			if commission.ComponentID != "broker_commission" || commission.Amount == nil || *commission.Amount != tc.amount || commission.Source == nil || *commission.Source != tc.source {
				t.Errorf("commission=%+v; want amount=%s source=%s", commission, tc.amount, tc.source)
			}
			after, _ := deps.PortfolioRefresh.Latest()
			if !reflect.DeepEqual(after.Overview.Accounts[0].BrokerCommissionRates, cache.Overview.Accounts[0].BrokerCommissionRates) || source.calls.Load() != 0 {
				t.Fatal("observed rate changed or broker fetch triggered")
			}
		})
	}
}

func TestSWP22F6FundUserCommission(t *testing.T) {
	for _, tc := range []struct {
		name, broker string
		override     bool
	}{
		{"ls_override", "ls", true},
		{"ls_without_override", "ls", false},
		{"toss_override", "toss", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 10, 21, 1, 0, 0, 0, time.UTC)
			deps, source, ref := pricingFixtureDepsWithHoldings(t, []portfoliomodel.Holding{{
				Market: "kr", Symbol: "069500", ListingBoard: "KOSPI", InstrumentType: "ETF", Currency: "KRW",
				Quantity: 10, AveragePrice: 90000, PurchaseAmount: 900000, EvaluationAmount: 1000000,
			}})
			cache, _ := deps.PortfolioRefresh.Latest()
			cache.Overview.Accounts[0].Broker = tc.broker
			if tc.broker == "toss" {
				cache.Overview.Accounts[0].BrokerCommissionRates = []portfoliomodel.BrokerCommissionRate{{Market: "KR", Rate: "0.0001", ObservedAt: now}}
			}
			deps.PortfolioRefresh.SeedCachePinned(cache)
			deps.PricingSettings.SetKnownAccounts(map[string]string{ref: tc.broker})
			rowID := tc.broker + ".kr.etf.krx"
			if tc.override {
				if _, err := deps.PricingSettings.SavePatch(ref, tc.broker, rowID, map[string]string{"/notional_rate": "0.00015"}); err != nil {
					t.Fatal(err)
				}
			}
			source.calls.Store(0)
			app := fiber.New()
			RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
			app.Post("/projection", func(c *fiber.Ctx) error { return projectPortfolioCostsAt(c, deps, now) })
			response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/pricing/settings?account_ref="+ref, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var settings struct {
				Data pricingSettingsDTO `json:"data"`
			}
			if err := json.NewDecoder(response.Body).Decode(&settings); err != nil || response.StatusCode != 200 {
				t.Fatalf("settings status=%d err=%v", response.StatusCode, err)
			}
			found := false
			for _, row := range settings.Data.Rows {
				if row.RowID != rowID {
					continue
				}
				found = true
				if tc.override {
					if row.Current == nil || row.Current.NotionalRate == nil || *row.Current.NotionalRate != "0.00015" || row.Current.Resolution != "user_asserted" ||
						row.UserOverride["/notional_rate"] != "0.00015" || row.CalculationBadgeCode != "commission_only_tax_unavailable" || row.CalculationBadge != "수수료 계산 · 과세 유형 미확인" {
						t.Errorf("user commission settings: %+v", row)
					}
				} else if row.Current != nil || row.UserOverride != nil || row.CalculationBadgeCode != "fund_tax_type_unavailable" || row.CalculationBadge != "과세 유형 확인 전 계산 보류" {
					t.Errorf("unverified commission settings: %+v", row)
				}
			}
			if !found {
				t.Fatal("fund settings row missing")
			}
			body := `{"account_ref":"` + ref + `","venue_axis":"J","prices":[{"market":"kr","symbol":"069500","price":"100000","quoted_at":"` + now.Format(time.RFC3339Nano) + `"}]}`
			response, err = app.Test(httptest.NewRequest(http.MethodPost, "/projection", strings.NewReader(body)))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var projection struct {
				Data struct {
					Projections []projectionHoldingDTO `json:"projections"`
				} `json:"data"`
			}
			if err := json.NewDecoder(response.Body).Decode(&projection); err != nil || response.StatusCode != 200 || len(projection.Data.Projections) != 1 {
				t.Fatalf("projection status=%d body=%+v err=%v", response.StatusCode, projection, err)
			}
			row := projection.Data.Projections[0]
			if row.LiquidationCost.Amount != nil || row.ProjectedAfterCostReturnPct != nil {
				t.Errorf("unknown tax must prevent complete totals: %+v", row)
			}
			if tc.override {
				if row.Status != "partial" || row.LiquidationCost.Status != "partial" || row.Reason != "fund_tax_type_unavailable" || len(row.Components) != 2 {
					t.Fatalf("user commission must remain partially resolved: %+v", row)
				}
				commission, tax := row.Components[0], row.Components[1]
				if commission.ComponentID != "broker_commission" || commission.Amount == nil || *commission.Amount != "150" || commission.Source == nil || *commission.Source != "overlay" || commission.Status != "resolved" ||
					tax.ComponentID != "kr_fund_tax" || tax.Status != "unavailable" || tax.Amount != nil {
					t.Errorf("commission or unknown tax: %+v", row.Components)
				}
			} else if row.Status != "unavailable" || row.LiquidationCost.Status != "unavailable" || row.Reason != "fund_tax_type_and_commission_unavailable" || len(row.Components) != 0 {
				t.Errorf("no override must preserve unavailable result: %+v", row)
			}
			if source.calls.Load() != 0 {
				t.Fatal("broker fetch triggered")
			}
		})
	}
}
