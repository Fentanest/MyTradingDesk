package handlers

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/"+path, nil))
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
	read("performance", http.StatusServiceUnavailable, "service_unavailable")
	if err = os.WriteFile(manifest, original, 0600); err != nil {
		t.Fatal(err)
	}
	t4Capture(t, store, "2026-10-20", 110, 1, false)
	read("public-performance", http.StatusOK, "available_unadjusted")
	read("performance", http.StatusOK, "available_unadjusted")

	// An unreadable per-account history is also a failed page read, not an
	// empty successful TWR. The independent verified aggregate remains readable.
	orphan := filepath.Join(root, "portfolio", "snapshots", "kis", t4Refs[0], "global", "2026-10-17.v2.json")
	if err = os.WriteFile(orphan, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	read("performance", http.StatusServiceUnavailable, "service_unavailable")
	read("public-performance", http.StatusOK, "available_unadjusted")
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
