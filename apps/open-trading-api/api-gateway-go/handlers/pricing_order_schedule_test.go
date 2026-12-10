package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"

	"github.com/gofiber/fiber/v2"
	pricingmodel "github.com/koreainvestment/open-trading-api/api-gateway-go/pricing"
)

// AU-W-COST-F1: the watch-bot schedule carries the account's user input and
// the official defaults, and leaves products without published rows unknown.
func TestOrderScheduleAppliesAccountOverlayAndLeavesUnpublishedProductsUnknown(t *testing.T) {
	deps, _, accountRef := pricingFixtureDeps(t)
	raw, err := os.ReadFile("testdata/portfolio-classification-master-20261020.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for market, rows := range fixture {
		path := filepath.Join(deps.DataRoot, "shared", "catalog", market, "symbols.json")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, rows, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := deps.PricingSettings.SavePatch(accountRef, "kiwoom", "kiwoom.kr.stock.krx", map[string]string{"/notional_rate": "0.0001"}); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	get := func(query string) (int, orderScheduleDTO) {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/pricing/order-schedule?"+query, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var envelope struct {
			Data orderScheduleDTO `json:"data"`
		}
		_ = json.NewDecoder(response.Body).Decode(&envelope)
		return response.StatusCode, envelope.Data
	}
	rate := func(charge pricingmodel.ScheduledCharge) string {
		if charge.Charge == nil || charge.Charge.NotionalRate == nil {
			return ""
		}
		return *charge.Charge.NotionalRate
	}

	status, kr := get("broker=kiwoom&market=kr&symbols=005930,069500,999999")
	if status != http.StatusOK || kr.AccountStatus != "selected" || len(kr.Items) != 3 {
		t.Fatalf("kr status=%d dto=%#v", status, kr)
	}
	stock, etf, unknown := kr.Items[0], kr.Items[1], kr.Items[2]
	if stock.Schedule == nil || rate(stock.Schedule.Commission["KRX"]) != "0.0001" || stock.Schedule.Commission["KRX"].Source != "overlay" ||
		rate(stock.Schedule.Commission["NXT"]) != "0.000145" || stock.Schedule.SellStatus != "available" || len(stock.Schedule.SellCharges) != 2 {
		t.Fatalf("KOSPI stock schedule=%#v", stock.Schedule)
	}
	if etf.Schedule == nil || etf.Schedule.SellStatus != "partial" || etf.Schedule.SellReason != "fund_tax_type_unavailable" || len(etf.Schedule.Commission) != 1 {
		t.Fatalf("KR ETF schedule=%#v", etf.Schedule)
	}
	if unknown.Status != "unclassified" || unknown.Schedule != nil {
		t.Fatalf("unclassified=%#v", unknown)
	}

	status, us := get("broker=toss&market=us&symbols=AMZN,SPY,FNGU,ACP")
	if status != http.StatusOK || us.AccountStatus != "none" {
		t.Fatalf("us status=%d dto=%#v", status, us)
	}
	amzn, spy, fngu, acp := us.Items[0], us.Items[1], us.Items[2], us.Items[3]
	if amzn.Schedule == nil || rate(amzn.Schedule.Commission["any"]) != "0.001" || amzn.Schedule.SellStatus != "available" {
		t.Fatalf("US stock schedule=%#v", amzn.Schedule)
	}
	// Decision 12: master [22] 001 = ETF (SEC applied), 002 = ETN (SEC estimated),
	// 004 Others stays unclassified.
	if spy.InstrumentType != "ETF" || spy.Schedule == nil || rate(spy.Schedule.Commission["any"]) != "0.001" || spy.Schedule.SellCharges[0].Status != "resolved" {
		t.Fatalf("US ETF schedule=%#v", spy)
	}
	if fngu.InstrumentType != "ETN" || fngu.Schedule == nil || fngu.Schedule.SellCharges[0].Status != "estimated" {
		t.Fatalf("US ETN schedule=%#v", fngu)
	}
	if acp.Status != "unclassified" || acp.Schedule != nil {
		t.Fatalf("US Others must stay unclassified: %#v", acp)
	}
	if status, _ := get("broker=other&market=kr&symbols=005930"); status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid broker status=%d", status)
	}
}

// WTS #33: a late reconciliation asks for the rate schedule of each trade
// date; a rate revision must select the fill-date rate, not today's.
func TestOrderScheduleTradeDatesUseTheFillDateRate(t *testing.T) {
	deps := &Deps{DataRoot: t.TempDir()}
	raw, err := os.ReadFile("testdata/portfolio-classification-master-20261020.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for market, rows := range fixture {
		path := filepath.Join(deps.DataRoot, "shared", "catalog", market, "symbols.json")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, rows, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A temporary contract where kiwoom's KR stock KRX commission changed on
	// 2026-11-01: 0.03% before, 0.015% from then on.
	contract, err := pricingmodel.LoadFile("../../contracts/cost-pricing-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]pricingmodel.BrokerPricingRow, 0, len(contract.BrokerPricing)+1)
	for _, row := range contract.BrokerPricing {
		if row.Broker == "kiwoom" && row.Market == "KR" && row.ExecutionVenue == "KRX" && row.InstrumentType == "stock" {
			row.EffectiveFrom = "2026-11-01"
			prior := row
			prior.RowID = row.RowID + ".prior"
			prior.EffectiveFrom = "2026-09-05"
			priorEffectiveTo := "2026-10-31"
			prior.EffectiveTo = &priorEffectiveTo
			priorNotionalRate := "0.0003"
			prior.NotionalRate = &priorNotionalRate
			rows = append(rows, prior)
		}
		rows = append(rows, row)
	}
	contract.BrokerPricing = rows
	encoded, err := json.Marshal(contract)
	if err != nil {
		t.Fatal(err)
	}
	contractPath := filepath.Join(deps.DataRoot, "cost-pricing-revised.json")
	if err := os.WriteFile(contractPath, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRICING_CONTRACT_FILE", contractPath)

	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/pricing/order-schedule?broker=kiwoom&market=kr&symbols=005930&trade_dates=20261015,20261115", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var envelope struct {
		Data orderScheduleDTO `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || len(envelope.Data.Items) != 1 {
		t.Fatalf("status=%d items=%#v", response.StatusCode, envelope.Data.Items)
	}
	item := envelope.Data.Items[0]
	if item.Schedule == nil {
		t.Fatalf("missing current schedule: %#v", item)
	}
	rate := func(schedule *pricingmodel.OrderSchedule) string {
		if schedule == nil || schedule.Commission["KRX"].Charge == nil || schedule.Commission["KRX"].Charge.NotionalRate == nil {
			return ""
		}
		return *schedule.Commission["KRX"].Charge.NotionalRate
	}
	if got := rate(item.Schedule); got != "0.00015" {
		t.Fatalf("current rate=%q", got)
	}
	if got := rate(item.SchedulesByDate["20261015"]); got != "0.0003" {
		t.Fatalf("pre-revision trade date rate=%q", got)
	}
	if got := rate(item.SchedulesByDate["20261115"]); got != "0.00015" {
		t.Fatalf("post-revision trade date rate=%q", got)
	}
	// The trade date sits at local noon in the market zone, not the container's.
	noon, ok := orderScheduleTradeDateAt("20261015", "kr")
	if !ok || noon.Hour() != 12 {
		t.Fatalf("helper=%v ok=%v", noon, ok)
	}
	t.Setenv("TZ", "UTC")
	noon, ok = orderScheduleTradeDateAt("20261015", "kr")
	if !ok || noon.Hour() != 12 || noon.Format("20060102") != "20261015" {
		t.Fatalf("helper under UTC=%v ok=%v", noon, ok)
	}
	if _, ok := orderScheduleTradeDateAt("2026101", "kr"); ok {
		t.Fatal("short trade date must not parse")
	}
}

// AU-W-COST-F3 (coordinator decision b): a missing or failed overview never
// stops buying — older overview, then saved settings, then official default,
// and the response names the basis used.
func TestOrderScheduleFallsBackAndNamesItsBasis(t *testing.T) {
	deps, _, accountRef := pricingFixtureDeps(t)
	basis := func(d *Deps, broker string) (int, string, string) {
		app := fiber.New()
		RegisterPortfolioPublic(app.Group("/api/portfolio"), d)
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/pricing/order-schedule?broker="+broker+"&market=kr&symbols=005930", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var envelope struct {
			Data orderScheduleDTO `json:"data"`
		}
		_ = json.NewDecoder(response.Body).Decode(&envelope)
		return response.StatusCode, envelope.Data.Basis, envelope.Data.AccountStatus
	}
	if status, got, account := basis(deps, "kiwoom"); status != 200 || got != "latest" || account != "selected" {
		t.Fatalf("latest: %d %s %s", status, got, account)
	}
	// A newer refresh that failed for the broker: the older overview's account answers.
	latest, _ := deps.PortfolioRefresh.Latest()
	failed := latest
	failed.Mode, failed.CompletedAt = portfoliomodel.RefreshDailyFull, latest.CompletedAt.Add(time.Minute)
	failed.Overview.Accounts = nil
	failed.Overview.Errors = []portfoliomodel.AccountError{{Broker: "kiwoom", ErrorClass: "broker_rejected"}}
	deps.PortfolioRefresh.SeedCachePinned(failed)
	if status, got, account := basis(deps, "kiwoom"); status != 200 || got != "previous" || account != "selected" {
		t.Fatalf("previous: %d %s %s", status, got, account)
	}
	// No overview at all: a saved overlay of the broker, else the official default.
	if _, err := deps.PricingSettings.SavePatch(accountRef, "kiwoom", "kiwoom.kr.stock.krx", map[string]string{"/notional_rate": "0.0001"}); err != nil {
		t.Fatal(err)
	}
	empty := *deps
	empty.PortfolioRefresh = portfoliomodel.NewRefreshCoordinator(deps.Portfolio, portfoliomodel.NewOverviewStore(t.TempDir()), time.Now)
	if status, got, account := basis(&empty, "kiwoom"); status != 200 || got != "saved_settings" || account != "selected" {
		t.Fatalf("saved settings: %d %s %s", status, got, account)
	}
	if status, got, account := basis(&empty, "toss"); status != 200 || got != "official_default" || account != "none" {
		t.Fatalf("official default: %d %s %s", status, got, account)
	}
	// F5 (r3 N3): a damaged overlay of an account the overview names as
	// another broker is skipped; one of unknown owner keeps 503.
	if err := os.WriteFile(filepath.Join(deps.DataRoot, "settings", "accounts", accountRef, "cost-pricing-overrides.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if status, got, _ := basis(deps, "toss"); status != 200 || got != "official_default" {
		t.Fatalf("other broker's damaged overlay: %d %s", status, got)
	}
	if status, _, _ := basis(&empty, "toss"); status != fiber.StatusServiceUnavailable {
		t.Fatalf("damaged overlay of unknown owner: %d", status)
	}
	// F5 (r3 N2): no portfolio runtime (HMAC key not prepared) and no saved
	// settings on disk: the official default answers.
	t.Setenv("PRICING_CONTRACT_FILE", "../../contracts/cost-pricing-defaults.json")
	if status, got, account := basis(&Deps{DataRoot: t.TempDir()}, "kiwoom"); status != 200 || got != "official_default" || account != "none" {
		t.Fatalf("no runtime: %d %s %s", status, got, account)
	}
}
