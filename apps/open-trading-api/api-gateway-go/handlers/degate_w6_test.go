package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	p "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDegateW6ActualPricesAndPartialCurrencyTotals(t *testing.T) {
	holdings := []p.Holding{
		{Market: "kr", Symbol: "ONE", Currency: "KRW", Quantity: 2, AveragePrice: 100, CurrentPrice: 110, ListingBoard: "KOSPI", InstrumentType: "stock"},
		{Market: "kr", Symbol: "TWO", Currency: "KRW", Quantity: 3, AveragePrice: 10, CurrentPrice: 12, ListingBoard: "KOSPI", InstrumentType: "stock"},
		{Market: "kr", Symbol: "MISSING", Currency: "KRW", Quantity: 1, AveragePrice: 50, ListingBoard: "KOSPI", InstrumentType: "stock"},
		{Market: "us", Symbol: "USD", Exchange: "NAS", Currency: "USD", Quantity: 2, AveragePrice: 5, CurrentPrice: 8, InstrumentType: "stock"},
	}
	deps, _, ref := pricingFixtureDepsWithHoldings(t, holdings)
	request := n14IProjectionRequest(ref, "J", "kr", "J", "unknown")
	request.AxisStates = append(request.AxisStates, projectionAxisStateRequest{Market: "us", Axis: "regular", State: "unknown"})
	result, status := n14IProjectionAt(t, deps, request, time.Now().UTC())
	if status != 200 || len(result.Projections) != 4 {
		t.Fatal(status, result)
	}
	for i, want := range []string{"220", "36", "", "16"} {
		row := result.Projections[i]
		if want == "" {
			if row.ProjectionPrice != nil || row.Native.EvaluationAmount.Amount != nil || row.Reason != "price_missing" {
				t.Fatal(row)
			}
		} else if row.Native.EvaluationAmount.Amount == nil || *row.Native.EvaluationAmount.Amount != want {
			t.Fatal(row)
		}
	}
	for i, want := range []string{"256", "16"} {
		metric := result.NativeTotals[i].EvaluationAmount
		if metric.Amount == nil || *metric.Amount != want || i == 0 && (metric.Status != "partial" || metric.MissingCount != 1) {
			t.Fatal(metric)
		}
	}
	if result.NativeTotals[0].GrossProfitLoss.Amount != nil {
		t.Fatal("different contributor scopes produced a profit")
	}
}

func TestDegateW6UnverifiedHistoryUsesReceivedClose(t *testing.T) {
	at := time.Date(2026, 9, 21, 1, 0, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		var bar chartCacheBar
		bar.Candle.Ts = time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC).Unix()
		bar.Candle.Close = 123
		// No finality, health or verification proof accompanies the received daily row.
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, Source: "KIS", AsOf: in.AsOf, Health: "unverified", Bars: []chartCacheBar{bar}})
	}))
	defer server.Close()
	date, close, _, reason := projectionConfirmedClose(context.Background(), &Deps{RustEngine: server.URL}, p.Holding{Market: "kr", Symbol: "ONE"}, "J", "2026-09-21", "", true, at)
	if date != "2026-09-18" || close != 123 || reason != "" {
		t.Fatal(date, close, reason)
	}
	price, state, reason := projectionDisplayPrice(context.Background(), &Deps{RustEngine: server.URL}, p.Account{}, p.Holding{Market: "kr", Symbol: "ONE"}, "J", projectionAxisStateRequest{Market: "kr", Axis: "J", State: "unknown"}, at)
	if price.Price != "123" || state != "unknown" || reason != "" {
		t.Fatal(price, state, reason)
	}
}

func TestDegateW6ManualCapturePersistsKnownAndUnknownPrices(t *testing.T) {
	holdings := []p.Holding{
		{Market: "kr", Symbol: "ONE", Currency: "KRW", Quantity: 2, AveragePrice: 100, CurrentPrice: 110},
		{Market: "kr", Symbol: "TWO", Currency: "KRW", Quantity: 3, AveragePrice: 10, CurrentPrice: 12},
		{Market: "kr", Symbol: "MISSING", Currency: "KRW", Quantity: 1, AveragePrice: 50},
	}
	deps, _, ref := pricingFixtureDepsWithHoldings(t, holdings)
	control, _ := newTestOperatorControl(t)
	deps.Operator = control
	app := fiber.New()
	at, _ := p.GlobalCutoff("2026-11-11")
	seedW6CaptureAt(t, deps, at)
	app.Group("/api/portfolio", control.RequireOperator).Post("/snapshots/capture", func(c *fiber.Ctx) error { return capturePortfolioSnapshotsAt(c, deps, at) })
	binding := OperatorBinding{OperationClass: "portfolio_snapshot_capture", Scope: OperatorScope{Asset: "portfolio-global"}, IdempotencyKey: "degate-w6-manual"}
	challenge, err := control.IssueChallenge(operatorPrincipal, binding)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(operatorActionBody{IdempotencyKey: binding.IdempotencyKey, ChallengeID: challenge.ID})
	req := httptest.NewRequest(http.MethodPost, "/api/portfolio/snapshots/capture", bytes.NewReader(payload))
	req.Header.Set(fiber.HeaderAuthorization, "Bearer "+strings.Repeat("a", 64))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	response, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
	rows, err := deps.PortfolioSnapshots.History("kiwoom", ref, "global")
	if err != nil || len(rows) != 1 || len(rows[0].Holdings) != 3 {
		t.Fatal(rows, err)
	}
	snapshot := rows[0]
	if snapshot.NAVKRW != nil || snapshot.ExchangeRate != nil || snapshot.Holdings[0].EvaluationAmount == nil || *snapshot.Holdings[0].EvaluationAmount != "220" || snapshot.Holdings[1].EvaluationAmount == nil || *snapshot.Holdings[1].EvaluationAmount != "36" || snapshot.Holdings[2].Price != nil || snapshot.Holdings[2].EvaluationAmount != nil {
		t.Fatal(snapshot)
	}
	metric := snapshot.NativeTotals[0].EvaluationAmount
	if metric.Amount == nil || *metric.Amount != "256" || metric.MissingCount != 1 {
		t.Fatal(metric)
	}
	raw, err := json.Marshal(snapshot)
	if err != nil || !bytes.Contains(raw, []byte(`"nav_krw":null`)) || !bytes.Contains(raw, []byte(`"exchange_rate":null`)) || !bytes.Contains(raw, []byte(`"price":null,"evaluation_amount":null`)) {
		t.Fatal(string(raw), err)
	}
	points := p.CalculateTWR(rows)
	if len(points) != 1 || points[0].DailyReturn != nil || points[0].CumulativeLogReturn != nil {
		t.Fatal(points)
	}
}

func seedW6CaptureAt(t *testing.T, deps *Deps, at time.Time) p.OverviewCache {
	t.Helper()
	cache, ok := deps.PortfolioRefresh.Latest()
	if !ok {
		t.Fatal("fixture cache absent")
	}
	cache.Mode, cache.StartedAt, cache.CompletedAt, cache.NextRefreshAt = p.RefreshDailyFull, at, at, at.Add(time.Hour)
	cache.Overview.AsOf = at
	for i := range cache.Overview.Accounts {
		cache.Overview.Accounts[i].AsOf = at
	}
	deps.PortfolioRefresh = p.NewRefreshCoordinator(deps.Portfolio, deps.PortfolioOverview, func() time.Time { return at })
	deps.PortfolioRefresh.SeedCachePinned(cache)
	return cache
}

func TestDegateW6ManualBeforeCloseLeavesAutomaticCloseUnconflicted(t *testing.T) {
	deps, source, ref := pricingFixtureDepsWithHoldings(t, []p.Holding{{Market: "kr", Symbol: "ONE", Currency: "KRW", Quantity: 1, AveragePrice: 100, CurrentPrice: 120, EvaluationAmount: 120}})
	closeAt, _ := p.GlobalCutoff("2026-11-11")
	cache := seedW6CaptureAt(t, deps, closeAt)
	source.calls.Store(0)
	control, _ := newTestOperatorControl(t)
	deps.Operator = control
	app := fiber.New()
	app.Group("/api/portfolio", control.RequireOperator).Post("/snapshots/capture", func(c *fiber.Ctx) error { return capturePortfolioSnapshotsAt(c, deps, closeAt.Add(-time.Second)) })
	binding := OperatorBinding{OperationClass: "portfolio_snapshot_capture", Scope: OperatorScope{Asset: "portfolio-global"}, IdempotencyKey: "w6-before-close"}
	challenge, err := control.IssueChallenge(operatorPrincipal, binding)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(operatorActionBody{IdempotencyKey: binding.IdempotencyKey, ChallengeID: challenge.ID})
	req := httptest.NewRequest(http.MethodPost, "/api/portfolio/snapshots/capture", bytes.NewReader(raw))
	req.Header.Set(fiber.HeaderAuthorization, "Bearer "+strings.Repeat("a", 64))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	response, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		Message string `json:"message"`
	}
	json.NewDecoder(response.Body).Decode(&body)
	if response.StatusCode != 409 || body.Message != "portfolio close is not final" || source.calls.Load() != 0 {
		t.Fatal(response.StatusCode, body, source.calls.Load())
	}
	rows, err := deps.PortfolioSnapshots.History("kiwoom", ref, "global")
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if _, err = deps.PortfolioSnapshots.ReadCaptureDay("2026-11-11"); !os.IsNotExist(err) {
		t.Fatal("midday request persisted a day", err)
	}
	// The unchanged automatic path can still write the first complete triplet.
	at := closeAt.Add(11 * time.Minute)
	cache.StartedAt, cache.CompletedAt, cache.NextRefreshAt, cache.Overview.AsOf = at, at, at, at
	cache.Overview.Accounts[0].AsOf = at
	result, err := deps.PortfolioSnapshots.CaptureDay(cache, p.EvaluationPlan{LogicalDate: "2026-11-11", Cutoff: closeAt, Eligible: true, Status: "final"}, p.ExchangeRate{MidRate: 1400}, []string{"kiwoom"}, at)
	if err != nil || result.NewScopes != 3 || result.CompleteAccounts != 1 || len(result.Errors) != 0 {
		t.Fatal(result, err)
	}
	rows, err = deps.PortfolioSnapshots.History("kiwoom", ref, "global")
	if err != nil || len(rows) != 1 || rows[0].NAVKRW == nil || *rows[0].NAVKRW != 100120 {
		t.Fatal(rows, err)
	}
}

func TestPortfolioW6NullNAVConsumersKeepMissingReturns(t *testing.T) {
	deps, _, ref := pricingFixtureDeps(t)
	for i, nav := range []*float64{finitePortfolioPointer(100), nil, finitePortfolioPointer(110), finitePortfolioPointer(121)} {
		date := time.Date(2026, 11, 2+i, 0, 0, 0, 0, time.UTC)
		_, _, err := deps.PortfolioSnapshots.Write(p.Snapshot{SchemaVersion: p.SchemaVersion, Broker: "kiwoom", AccountRef: ref, Scope: "global", LogicalDate: date.Format("2006-01-02"), TS: date, AsOf: date.Add(23 * time.Hour), NAVKRW: nav, NAVBasis: p.NAVBasisCorrectedGross})
		if err != nil {
			t.Fatal(err)
		}
	}
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/performance", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Data portfolioPageDTO `json:"data"`
	}
	json.NewDecoder(response.Body).Decode(&body)
	response.Body.Close()
	if response.StatusCode != 200 || len(body.Data.TWR) != 1 || len(body.Data.TWR[0].Points) != 4 {
		t.Fatal(response.StatusCode, body)
	}
	points := body.Data.TWR[0].Points
	for _, i := range []int{1, 2} {
		if points[i].Status != "unavailable" || points[i].Reason != "valuation_unavailable" || points[i].DailyReturnPct != nil || points[i].CumulativeReturnPct != nil {
			t.Fatal(points[i])
		}
	}
	if points[3].DailyReturnPct == nil || math.Abs(*points[3].DailyReturnPct-10) > 1e-10 {
		t.Fatal(points[3])
	}
	// The separate public DTO exposes neither absolute NAV nor a fabricated zero return.
	response, err = app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/public-performance", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var public map[string]any
	json.NewDecoder(response.Body).Decode(&public)
	response.Body.Close()
	if response.StatusCode != 200 || public["status"] != "no_data" || len(public["curve"].([]any)) != 0 {
		t.Fatal(response.StatusCode, public)
	}
	if _, exists := public["nav_krw"]; exists {
		t.Fatal(public)
	}
}
