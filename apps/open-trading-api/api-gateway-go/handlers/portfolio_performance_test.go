package handlers

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	p "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

func TestSWP15PerformanceReadFailureAndRetry(t *testing.T) {
	root := t.TempDir()
	store := p.NewStore(root)
	deps := &Deps{PortfolioSnapshots: store, PortfolioRefresh: p.NewRefreshCoordinator(nil, p.NewOverviewStore(root), nil)}
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	read := func(path string, wantHTTP int, wantStatus string) {
		t.Helper()
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/"+path, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var body map[string]any
		if err = json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != wantHTTP {
			t.Fatalf("%s: HTTP %d, want %d: %v", path, response.StatusCode, wantHTTP, body)
		}
		status := body["status"]
		if wantHTTP >= 400 {
			status = body["code"]
			if body["details"] != nil || body["message"] != "성과 조회 실패" {
				t.Fatalf("unsanitized failure: %v", body)
			}
		}
		if path == "performance" && wantHTTP == http.StatusOK {
			status = asMap(asMap(body["data"])["performance_state"])["status"]
		}
		if status != wantStatus {
			t.Fatalf("%s: status=%v want=%s", path, status, wantStatus)
		}
	}
	read("public-performance", http.StatusOK, "no_data")
	read("performance", http.StatusOK, "no_data")

	t4Capture(t, store, "2026-10-18", 100, 0, false)
	read("public-performance", http.StatusOK, "unavailable")
	read("performance", http.StatusOK, "unavailable")
	t4Capture(t, store, "2026-10-19", 100, 1, false)
	read("public-performance", http.StatusOK, "insufficient_data")
	read("performance", http.StatusOK, "insufficient_data")
	manifest := filepath.Join(root, "portfolio", "automation", "days", "2026-10-19.json")
	original, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(manifest, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	read("public-performance", http.StatusServiceUnavailable, "service_unavailable")
	read("performance", http.StatusOK, "unavailable")
	if err = os.WriteFile(manifest, original, 0600); err != nil {
		t.Fatal(err)
	}
	t4Capture(t, store, "2026-10-20", 110, 1, false)
	read("public-performance", http.StatusOK, "available_unadjusted")
	read("performance", http.StatusOK, "available_unadjusted")

	// The failed account-history read does not erase either aggregate.
	orphan := filepath.Join(root, "portfolio", "snapshots", "kis", t4Refs[0], "global", "2026-10-17.v2.json")
	if err = os.WriteFile(orphan, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	read("performance", http.StatusOK, "available_unadjusted")
	read("public-performance", http.StatusOK, "available_unadjusted")
}

func TestSWP15F1PerformanceFailurePreservesPage(t *testing.T) {
	root := t.TempDir()
	store := p.NewStore(root)
	t4Capture(t, store, "2026-10-18", 100, 3, false)
	t4Capture(t, store, "2026-10-19", 110, 3, false)
	at := time.Date(2026, 10, 20, 1, 0, 0, 0, time.UTC)
	overview := p.NewOverviewStore(root)
	cache := p.OverviewCache{
		SchemaVersion: p.SchemaVersion, Mode: p.RefreshFastBalance,
		StartedAt: at, CompletedAt: at, NextRefreshAt: at.Add(time.Minute),
		Overview: p.Overview{SchemaVersion: p.SchemaVersion, AsOf: at, Accounts: []p.Account{{
			Broker: "kis", AccountRef: t4Refs[0], AsOf: at, ValuationStatus: "complete",
			NativeCoverage: []p.NativeSourceCoverage{{Currency: "KRW", HoldingsStatus: "complete", CashStatus: "complete"}},
			Cash:           []p.CashBalance{{Currency: "KRW", Amount: 100}},
			Holdings: []p.Holding{{
				Market: "kr", Symbol: "005930", Currency: "KRW", Quantity: 2,
				AveragePrice: 40, CurrentPrice: 50, EvaluationAmount: 100, ProfitLoss: 20,
			}},
		}}},
	}
	if err := overview.Write(cache); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), &Deps{
		PortfolioSnapshots: store, PortfolioRefresh: p.NewRefreshCoordinator(nil, overview, nil),
	})
	read := func(t *testing.T, route string) portfolioPageDTO {
		t.Helper()
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/"+route, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s: HTTP %d, want 200 with cached holdings", route, response.StatusCode)
		}
		var body struct {
			Data portfolioPageDTO `json:"data"`
		}
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body.Data
	}
	normal := map[string]portfolioPageDTO{}
	t.Run("normal", func(t *testing.T) {
		for _, route := range []string{"performance", "overview", "snapshots"} {
			page := read(t, route)
			if len(page.Holdings) != 1 || page.Holdings[0].Symbol != "005930" ||
				page.Holdings[0].EvaluationAmount == nil || *page.Holdings[0].EvaluationAmount != 100 ||
				len(page.Valuations) != 1 || page.Valuations[0].NAVKRW == nil || *page.Valuations[0].NAVKRW != 200 ||
				len(page.NativeTotals) == 0 || page.NativeTotals[0].Currency != "KRW" ||
				page.NativeTotals[0].EvaluationAmount.Amount == nil || *page.NativeTotals[0].EvaluationAmount.Amount != "100" ||
				page.NativeTotals[0].CashAmount.Amount == nil || *page.NativeTotals[0].CashAmount.Amount != "100" {
				t.Fatalf("%s: missing cached holdings/valuation/totals: %+v", route, page)
			}
			performance := page.AggregatePerformance.Performance
			if page.PerformanceState.Status != "available_unadjusted" || len(performance.Curve) != 2 ||
				page.PerformanceState.CompleteAccounts != 2 || page.PerformanceState.ExpectedAccounts != 2 ||
				len(page.AggregatePerformance.IncludedAccounts) != 2 || page.TWRStatus != "ready" || len(page.TWR) != 2 ||
				performance.PeriodReturnsPct.All == nil || math.Abs(*performance.PeriodReturnsPct.All-10) > 1e-8 {
				t.Fatalf("%s: normal performance lost: %+v", route, page)
			}
			normal[route] = page
		}
	})
	for _, damaged := range []struct{ name, path string }{
		{"history", filepath.Join(root, "portfolio", "snapshots", "kis", t4Refs[0], "global", "2026-10-17.v2.json")},
		{"capture_day", filepath.Join(root, "portfolio", "automation", "days", "2026-10-19.json")},
	} {
		t.Run(damaged.name, func(t *testing.T) {
			original, err := os.ReadFile(damaged.path)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if err := os.WriteFile(damaged.path, []byte("{broken"), 0600); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if original == nil {
					err = os.Remove(damaged.path)
				} else {
					err = os.WriteFile(damaged.path, original, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}()
			for _, route := range []string{"performance", "overview", "snapshots"} {
				page := read(t, route)
				before := normal[route]
				if !reflect.DeepEqual(page.Holdings, before.Holdings) ||
					!reflect.DeepEqual(page.Valuations, before.Valuations) ||
					!reflect.DeepEqual(page.NativeTotals, before.NativeTotals) ||
					page.HoldingGeneration != before.HoldingGeneration || page.ValuationGeneration != before.ValuationGeneration {
					t.Fatalf("%s: performance failure changed cached holdings/valuation/totals", route)
				}
				aggregate := page.AggregatePerformance
				if page.TWRStatus != "read_failed" || len(page.TWR) != 0 ||
					!reflect.DeepEqual(page.BrokerErrors, before.BrokerErrors) {
					t.Fatalf("%s: account TWR failure not isolated: %+v", route, page)
				}
				if damaged.name == "history" {
					response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/public-performance", nil), testWaitLimitMS(t))
					if err != nil {
						t.Fatal(err)
					}
					var public publicPortfolioPerformance
					err = json.NewDecoder(response.Body).Decode(&public)
					response.Body.Close()
					if err != nil || response.StatusCode != http.StatusOK {
						t.Fatalf("public aggregate: HTTP %d, err=%v", response.StatusCode, err)
					}
					if !reflect.DeepEqual(aggregate.Performance, public) ||
						!reflect.DeepEqual(aggregate, before.AggregatePerformance) ||
						!reflect.DeepEqual(page.PeriodReturnsPct, before.PeriodReturnsPct) ||
						page.PerformanceState != before.PerformanceState {
						t.Fatalf("%s: history failure erased days-based aggregate: page=%+v public=%+v", route, page, public)
					}
					continue
				}
				if page.PerformanceState.Status != "unavailable" || page.PerformanceState.Reason != "read_failed" ||
					aggregate.Performance.Status != "unavailable" || len(aggregate.Performance.Curve) != 0 ||
					len(aggregate.IncludedAccounts) != 0 || len(page.TWR) != 0 ||
					page.PeriodReturnsPct != (publicPortfolioPeriodReturns{}) ||
					aggregate.Performance.PeriodReturnsPct != (publicPortfolioPeriodReturns{}) {
					t.Fatalf("%s: performance failure hidden: %+v", route, page)
				}
			}
		})
	}
}

func TestSWP15F2HistoryFailurePreservesUSDValuation(t *testing.T) {
	root := t.TempDir()
	store := p.NewStore(root)
	// Existing snapshots without a capture-day manifest still supply valuation
	// FX. Performance eligibility must not become a new valuation prerequisite.
	for i, date := range []string{"2026-10-18", "2026-10-19"} {
		if _, _, err := store.Write(p.Snapshot{
			SchemaVersion: p.SchemaVersion, NAVBasis: p.NAVBasisCorrectedGross,
			Broker: "kis", AccountRef: t4Refs[0], Scope: "global", LogicalDate: date,
			ExchangeRate: &p.ExchangeRate{MidRate: 1300 + float64(i)*100},
		}); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 10, 20, 1, 0, 0, 0, time.UTC)
	cache := p.OverviewCache{
		CompletedAt: at, Overview: p.Overview{AsOf: at, Accounts: []p.Account{{
			Broker: "kis", AccountRef: t4Refs[0], AsOf: at, ValuationStatus: "complete",
			NativeCoverage: []p.NativeSourceCoverage{{Currency: "USD", HoldingsStatus: "complete", CashStatus: "complete"}},
			Cash:           []p.CashBalance{{Currency: "USD", Amount: 100}},
			Holdings: []p.Holding{{
				Market: "us", Symbol: "AAPL", Currency: "USD", Quantity: 2,
				AveragePrice: 40, CurrentPrice: 50, EvaluationAmount: 100, ProfitLoss: 20,
			}},
		}}},
	}
	var normal portfolioPageDTO
	t.Run("normal", func(t *testing.T) {
		normal = portfolioPageFromCache(store, cache, true, nil, at)
		if len(normal.Valuations) != 1 || normal.Valuations[0].Status != "complete" ||
			normal.Valuations[0].NAVKRW == nil || *normal.Valuations[0].NAVKRW != 280000 {
			t.Fatalf("USD 200 × 1400 valuation missing: %+v", normal.Valuations)
		}
	})
	t.Run("history", func(t *testing.T) {
		orphan := filepath.Join(root, "portfolio", "snapshots", "kis", t4Refs[0], "global", "2026-10-17.v2.json")
		if err := os.WriteFile(orphan, []byte("{broken"), 0600); err != nil {
			t.Fatal(err)
		}
		page := portfolioPageFromCache(store, cache, true, nil, at)
		if !reflect.DeepEqual(page.Valuations, normal.Valuations) ||
			!reflect.DeepEqual(page.Holdings, normal.Holdings) ||
			!reflect.DeepEqual(page.NativeTotals, normal.NativeTotals) ||
			page.HoldingGeneration != normal.HoldingGeneration || page.ValuationGeneration != normal.ValuationGeneration {
			t.Fatalf("history failure changed USD valuation: before=%+v after=%+v", normal.Valuations, page.Valuations)
		}
	})
	t.Run("latest_rate_unreadable", func(t *testing.T) {
		latest := filepath.Join(root, "portfolio", "snapshots", "kis", t4Refs[0], "global", "2026-10-19.v2.json")
		if err := os.WriteFile(latest, []byte("{broken"), 0600); err != nil {
			t.Fatal(err)
		}
		page := portfolioPageFromCache(store, cache, true, nil, at)
		if len(page.Valuations) != 1 || page.Valuations[0].NAVKRW != nil ||
			page.Valuations[0].Status != "exchange_rate_unavailable" ||
			!reflect.DeepEqual(page.Holdings, normal.Holdings) || !reflect.DeepEqual(page.NativeTotals, normal.NativeTotals) {
			t.Fatalf("unreadable latest FX substituted or affected native values: %+v", page)
		}
	})
}

func TestSWP15EligibleAggregateReachesPageAcrossMidnight(t *testing.T) {
	root := t.TempDir()
	store := p.NewStore(root)
	brokers := []string{"kis", "kiwoom", "ls", "toss"}
	for i, date := range []string{"2026-10-18", "2026-10-19"} {
		day, _ := p.LogicalUTCDate(date)
		at := day.Add(20*time.Hour + 11*time.Minute)
		accounts := []p.Account{}
		for j, broker := range brokers {
			status := "complete"
			if j == 2 {
				status = "partial"
			}
			accounts = append(accounts, p.Account{
				Broker: broker, AccountRef: t4Refs[0], AsOf: at, ValuationStatus: status,
				Cash:             []p.CashBalance{{Currency: "KRW", Amount: float64(j+1) * (100 + float64(i)*10)}},
				ReturnAdjustment: "unadjusted",
			})
		}
		cache := p.OverviewCache{SchemaVersion: 2, Mode: p.RefreshDailyFull, StartedAt: at, CompletedAt: at,
			Overview: p.Overview{SchemaVersion: 2, AsOf: at, Accounts: accounts}}
		plan := p.EvaluationPlan{LogicalDate: date, Cutoff: day.Add(20 * time.Hour), Eligible: true, Status: "final"}
		if out, err := store.CaptureDay(cache, plan, p.ExchangeRate{MidRate: 1400}, brokers, at); err != nil || out.CompleteAccounts != 3 {
			t.Fatal(out, err)
		}
	}
	// The aggregate uses the three verified captures, not all four registered
	// slots or the page request's local date.
	for _, instant := range []string{"2026-10-20T23:00:00+09:00", "2026-10-21T00:01:00+09:00"} {
		now, _ := time.Parse(time.RFC3339, instant)
		page := portfolioPageFromCache(store, p.OverviewCache{}, false, nil, now)
		aggregate := page.AggregatePerformance
		if len(page.TWR) != 3 || len(aggregate.IncludedAccounts) != 3 || aggregate.ExpectedAccounts != 4 {
			t.Fatalf("%s: account curves=%d aggregate=%+v", instant, len(page.TWR), aggregate)
		}
		if page.PerformanceState.CompleteAccounts != 3 || page.PerformanceState.UnrecordedAccounts != 1 {
			t.Fatal(page.PerformanceState)
		}
		curve := aggregate.Performance
		if curve.Status != "available_unadjusted" || len(curve.Curve) != 2 || curve.AsOfDate != "2026-10-19" ||
			curve.PeriodReturnsPct.All == nil || math.Abs(*curve.PeriodReturnsPct.All-10) > 1e-8 {
			t.Fatal(curve)
		}
		for _, account := range page.TWR {
			if account.Broker == "ls" || len(account.Points) != 2 || account.Points[1].CumulativeReturnPct == nil ||
				math.Abs(*account.Points[1].CumulativeReturnPct-10) > 1e-8 {
				t.Fatal(account)
			}
		}
	}
}
