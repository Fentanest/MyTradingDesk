package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	p "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"net/http"
	"net/http/httptest"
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
	RegisterPortfolio(app.Group("/api/portfolio", control.RequireOperator), deps)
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
