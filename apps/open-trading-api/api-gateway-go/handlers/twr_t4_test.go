package handlers

import (
	"encoding/json"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	p "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

var t4Refs = []string{"acct_abcdefghijklmnopqrstuvwx", "acct_123456789012345678901234"}

func t4Capture(t *testing.T, store *p.Store, date string, nav float64, successes int, closed bool) {
	t.Helper()
	day, _ := p.LogicalUTCDate(date)
	at := day.Add(20*time.Hour + 11*time.Minute)
	accounts := []p.Account{}
	for i, ref := range t4Refs {
		status := "partial"
		if successes&(1<<i) != 0 {
			status = "complete"
		}
		accounts = append(accounts, p.Account{Broker: []string{"kis", "ls"}[i], AccountRef: ref, AsOf: at, ValuationStatus: status, Cash: []p.CashBalance{{Currency: "KRW", Amount: nav * float64(i+1)}}, ReturnAdjustment: "unadjusted"})
	}
	cache := p.OverviewCache{SchemaVersion: 2, Mode: p.RefreshDailyFull, StartedAt: at, CompletedAt: at, Overview: p.Overview{SchemaVersion: 2, AsOf: at, Accounts: accounts}}
	plan := p.EvaluationPlan{LogicalDate: date, Cutoff: day.Add(20 * time.Hour), Eligible: !closed, Status: "final"}
	if closed {
		plan.Reason = "both_markets_closed"
		plan.Components = []p.Component{{Market: "kr", Status: "closed", Holiday: true, TradingDate: date}, {Market: "us", Status: "closed", Holiday: true, TradingDate: date}}
	}
	if _, err := store.CaptureDay(cache, plan, p.ExchangeRate{MidRate: 1400}, []string{"kis", "ls"}, at); err != nil {
		t.Fatal(err)
	}
}

func t4Projection(t *testing.T, store *p.Store) (publicPortfolioPerformance, []p.CaptureDayState) {
	t.Helper()
	days, err := store.PerformanceDays()
	if err != nil {
		t.Fatal(err)
	}
	return projectPublicPortfolioPerformance(nil, days), days
}

func TestTWRPortfolioContributorSegments(t *testing.T) {
	store := p.NewStore(t.TempDir())
	dates := []string{"2025-12-31", "2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04", "2026-01-05"}
	for i, date := range dates {
		mask := 3
		if i == 2 || i == 3 {
			mask = 1
		}
		t4Capture(t, store, date, 100+float64(i)*10, mask, false)
		result, days := t4Projection(t, store)
		if days[0].ConfigurationGeneration != days[i].ConfigurationGeneration {
			t.Fatal("fixture changed registration")
		}
		start := i - i%2
		if len(result.Curve) != i%2+1 || result.Curve[0].Date != dates[start] {
			t.Fatalf("day %s: %+v", date, result)
		}
		if i%2 == 0 {
			if result.Status != "insufficient_data" || result.PeriodReturnsPct.OneDay != nil || result.PeriodReturnsPct.All != nil {
				t.Fatal(result)
			}
		} else {
			want := (100+float64(i)*10)/(100+float64(i-1)*10)*100 - 100
			if result.Status != "available_unadjusted" || result.PeriodReturnsPct.All == nil || math.Abs(*result.PeriodReturnsPct.All-want) > 1e-8 {
				t.Fatal(result)
			}
		}
		if i >= 2 && (result.PeriodReturnsPct.YTD != nil || result.PeriodReturnsPct.OneMonth != nil) {
			t.Fatal("period crossed contributor break", result)
		}
		page := portfolioPageFromCache(store, p.OverviewCache{}, false, nil, time.Time{})
		aggregate := page.AggregatePerformance
		count := 2
		if mask == 1 {
			count = 1
		}
		if len(aggregate.IncludedAccounts) != count || aggregate.ExpectedAccounts != 2 || aggregate.Performance.AsOfDate != date {
			t.Fatal(aggregate)
		}
		if mask == 1 && aggregate.IncludedAccounts[0].AccountRef != t4Refs[0] {
			t.Fatal(aggregate)
		}
		encoded, _ := json.Marshal(result)
		if strings.Contains(string(encoded), "acct_") || strings.Contains(string(encoded), "nav_krw") || strings.Contains(string(encoded), "broker") {
			t.Fatal(string(encoded))
		}
	}
}

func TestTWRPortfolioNoAccountsVersusClosed(t *testing.T) {
	for _, closed := range []bool{false, true} {
		name := "missing"
		if closed {
			name = "closed"
		}
		t.Run(name, func(t *testing.T) {
			store := p.NewStore(t.TempDir())
			t4Capture(t, store, "2026-08-31", 100, 3, false)
			t4Capture(t, store, "2026-09-01", 110, 3, false)
			t4Capture(t, store, "2026-09-02", 120, 0, closed)
			result, _ := t4Projection(t, store)
			if closed {
				if result.Status != "available_unadjusted" || result.PeriodReturnsPct.OneDay == nil {
					t.Fatal(result)
				}
			} else if result.Status != "unavailable" || result.PeriodReturnsPct.OneDay != nil {
				t.Fatal(result)
			}
			// The closed/missing day's 0/2 must not relabel the displayed 9/1 segment.
			page := portfolioPageFromCache(store, p.OverviewCache{}, false, nil, time.Time{})
			if len(page.AggregatePerformance.IncludedAccounts) != 2 || page.AggregatePerformance.Performance.AsOfDate != "2026-09-01" {
				t.Fatal(page.AggregatePerformance)
			}
			t4Capture(t, store, "2026-09-03", 130, 3, false)
			result, _ = t4Projection(t, store)
			if closed {
				if len(result.Curve) != 3 || result.PeriodReturnsPct.OneDay == nil {
					t.Fatal(result)
				}
			} else if len(result.Curve) != 1 || result.Curve[0].Date != "2026-09-03" || result.PeriodReturnsPct.OneDay != nil {
				t.Fatal("missing day bridged", result)
			}
		})
	}
}

func TestTWRPortfolioScopeFailureOnlyExcludesThatAccount(t *testing.T) {
	for _, scope := range []string{"kr-regular", "global"} {
		t.Run(scope, func(t *testing.T) {
			root := t.TempDir()
			store := p.NewStore(root)
			for i, date := range []string{"2026-09-01", "2026-09-02"} {
				t4Capture(t, store, date, 100+float64(i)*10, 3, false)
				path := filepath.Join(root, "portfolio", "snapshots", "kis", t4Refs[0], scope, date+".v2.json")
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var row map[string]any
				if err = json.Unmarshal(raw, &row); err != nil {
					t.Fatal(err)
				}
				row["nav_krw"] = 99999
				raw, _ = json.Marshal(row)
				if scope == "global" {
					raw = []byte("{broken")
				}
				if err = os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			result, days := t4Projection(t, store)
			if result.Status != "available_unadjusted" || len(result.Curve) != 2 || result.PeriodReturnsPct.All == nil || math.Abs(*result.PeriodReturnsPct.All-10) > 1e-8 {
				t.Fatal(result)
			}
			for _, d := range days {
				persisted, err := store.ReadCaptureDay(d.LogicalDate)
				if err != nil || persisted.Status != "complete" || persisted.Accounts[0].State != "complete" {
					t.Fatal("read verification rewrote stored completion", persisted, err)
				}
				if d.Status != "partial" || d.Accounts[0].PerformanceSnapshot != nil || d.Accounts[1].PerformanceSnapshot == nil {
					t.Fatal(d)
				}
			}
			page := portfolioPageFromCache(store, p.OverviewCache{}, false, nil, time.Time{})
			if scope == "global" {
				// The shared page isolates history read failures in its performance
				// state; the independent public aggregate below still excludes only
				// the unverified account.
				if page.PerformanceState.Reason != "read_failed" || page.PerformanceState.Status != "unavailable" ||
					page.AggregatePerformance.Performance.Status != "unavailable" || len(page.AggregatePerformance.Performance.Curve) != 0 {
					t.Fatal(page.AggregatePerformance, page.PerformanceState)
				}
			} else if page.PerformanceState.CompleteAccounts != 1 || page.AggregatePerformance.ExpectedAccounts != 2 || len(page.AggregatePerformance.IncludedAccounts) != 1 || page.AggregatePerformance.IncludedAccounts[0].AccountRef != t4Refs[1] {
				t.Fatal(page.AggregatePerformance, page.PerformanceState)
			}
			// Exercise the actual public route: no directory reader may let the broken
			// account poison the surviving account, and no identity/NAV crosses the DTO.
			app := fiber.New()
			RegisterPortfolioPublic(app.Group("/api/portfolio"), &Deps{PortfolioSnapshots: store})
			response, err := app.Test(httptest.NewRequest("GET", "/api/portfolio/public-performance", nil))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var body map[string]any
			if err = json.NewDecoder(response.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			assertExactJSONKeys(t, body, "schema_version", "as_of_date", "status", "curve", "period_returns_pct")
			if body["status"] != "available_unadjusted" {
				t.Fatal(body)
			}
		})
	}
}
