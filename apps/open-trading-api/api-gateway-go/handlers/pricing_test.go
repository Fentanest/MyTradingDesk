package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	pricingmodel "github.com/koreainvestment/open-trading-api/api-gateway-go/pricing"
)

type pricingFixtureSource struct {
	calls    atomic.Int32
	holdings []portfoliomodel.Holding
}

func (source *pricingFixtureSource) Broker() string { return "kiwoom" }

func (source *pricingFixtureSource) Fetch(context.Context, portfoliomodel.Request) (portfoliomodel.SourceAccount, error) {
	source.calls.Add(1)
	now := time.Now().UTC()
	holdings := source.holdings
	if holdings == nil {
		holdings = []portfoliomodel.Holding{
			{Market: "kr", Symbol: "005930", Name: "삼성전자", ListingBoard: "KOSPI", InstrumentType: "stock", Currency: "KRW", Quantity: 10, AveragePrice: 90_000, CurrentPrice: 100_000, PurchaseAmount: 900_000, EvaluationAmount: 1_000_000},
			{Market: "kr", Symbol: "000660", Name: "SK하이닉스", ListingBoard: "KOSPI", InstrumentType: "stock", Currency: "KRW", Quantity: 2, AveragePrice: 200_000, CurrentPrice: 210_000, PurchaseAmount: 400_000, EvaluationAmount: 420_000},
		}
	}
	return portfoliomodel.SourceAccount{Identity: "fixture-account", Account: portfoliomodel.Account{
		BrokerLabel: "키움증권", Profile: "prod", AsOf: now, ValuationStatus: "complete",
		Cash:         []portfoliomodel.CashBalance{{Currency: "KRW", Amount: 100_000}},
		Holdings:     holdings,
		Transactions: []portfoliomodel.Transaction{}, CashFlows: []portfoliomodel.CashFlow{},
	}}, nil
}

func TestPricingSettingsAccountDTOHasExactThreeKeysAndNoAccountNumber(t *testing.T) {
	deps, _, accountRef := pricingFixtureDeps(t)
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/pricing/settings?account_ref="+accountRef, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var envelope map[string]any
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		t.Fatal(err)
	}
	data := envelope["data"].(map[string]any)
	accounts := data["accounts"].([]any)
	if len(accounts) != 1 {
		t.Fatalf("accounts=%#v", accounts)
	}
	account := accounts[0].(map[string]any)
	keys := make([]string, 0, len(account))
	for key := range account {
		keys = append(keys, key)
	}
	sortStrings(keys)
	if !reflect.DeepEqual(keys, []string{"account_ref", "broker", "broker_label"}) {
		t.Fatalf("account DTO keys=%v payload=%#v", keys, account)
	}
	encoded, _ := json.Marshal(envelope)
	if bytes.Contains(bytes.ToLower(encoded), []byte("account_no")) || bytes.Contains(encoded, []byte("fixture-account")) {
		t.Fatalf("account identity leaked: %s", encoded)
	}
}

func TestProjectionIsCacheOnlyCardinalityExactAndMissingPriceIsNull(t *testing.T) {
	deps, source, accountRef := pricingFixtureDeps(t)
	deps.PricingSettings.SetKnownAccounts(map[string]string{accountRef: "kiwoom"})
	for _, rowID := range []string{"kiwoom.kr.stock.krx", "kiwoom.kr.stock.nxt"} {
		if _, err := deps.PricingSettings.SavePatch(accountRef, "kiwoom", rowID, map[string]string{"/notional_rate": "0.0002"}); err != nil {
			t.Fatal(err)
		}
	}
	source.calls.Store(0)
	beforeCache, _ := deps.PortfolioRefresh.Latest()
	beforeCacheJSON, _ := json.Marshal(beforeCache)
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	body := `{"account_ref":"` + accountRef + `","venue_axis":"UN","prices":[{"market":"kr","symbol":"005930","price":"100000","quoted_at":"` + now + `"}],"pricing_revision_seen":"old"}`
	response, err := app.Test(httptest.NewRequest(http.MethodPost, "/api/portfolio/projection", strings.NewReader(body)), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(response.Body)
		t.Fatalf("projection status=%d body=%s", response.StatusCode, payload)
	}
	if source.calls.Load() != 0 {
		t.Fatalf("projection triggered %d broker refreshes", source.calls.Load())
	}
	afterCache, _ := deps.PortfolioRefresh.Latest()
	afterCacheJSON, _ := json.Marshal(afterCache)
	if !bytes.Equal(beforeCacheJSON, afterCacheJSON) {
		t.Fatalf("projection changed corrected NAV/TWR input cache")
	}
	var envelope map[string]any
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		t.Fatal(err)
	}
	data := envelope["data"].(map[string]any)
	projections := data["projections"].([]any)
	if len(projections) != 2 {
		t.Fatalf("projection cardinality=%d", len(projections))
	}
	bySymbol := map[string]map[string]any{}
	for _, raw := range projections {
		row := raw.(map[string]any)
		bySymbol[row["symbol"].(string)] = row
	}
	if bySymbol["005930"]["projection_price"] != "100000" || bySymbol["005930"]["status"] != "available" || bySymbol["005930"]["conservative_venue_assumption"] != true {
		t.Fatalf("priced projection=%#v", bySymbol["005930"])
	}
	if bySymbol["000660"]["projection_price"] != nil || bySymbol["000660"]["reason"] != "price_missing" {
		t.Fatalf("missing projection=%#v", bySymbol["000660"])
	}
}

func TestProjectionRejectsDuplicateOutsideHoldingAndClientCurrency(t *testing.T) {
	deps, source, accountRef := pricingFixtureDeps(t)
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	base := `{"account_ref":"` + accountRef + `","venue_axis":"J","prices":%s}`
	tests := []string{
		`[{"market":"kr","symbol":"005930","price":"1","quoted_at":"` + now + `"},{"market":"kr","symbol":"005930","price":"2","quoted_at":"` + now + `"}]`,
		`[{"market":"kr","symbol":"999999","price":"1","quoted_at":"` + now + `"}]`,
		`[{"market":"kr","symbol":"005930","price":"1","currency":"KRW","quoted_at":"` + now + `"}]`,
	}
	for _, prices := range tests {
		response, err := app.Test(httptest.NewRequest(http.MethodPost, "/api/portfolio/projection", strings.NewReader(fmt.Sprintf(base, prices))), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusUnprocessableEntity && response.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid prices status=%d: %s", response.StatusCode, prices)
		}
	}
	if source.calls.Load() != 1 {
		t.Fatalf("invalid projections triggered refreshes: calls=%d", source.calls.Load())
	}
}

func TestProjectionRejectsETFAndETNOnNXWith422(t *testing.T) {
	for _, instrument := range []string{"ETF", "ETN"} {
		t.Run(instrument, func(t *testing.T) {
			deps, _, accountRef := pricingFixtureDepsWithHoldings(t, []portfoliomodel.Holding{{
				Market: "kr", Symbol: "069500", Name: instrument, ListingBoard: "KOSPI", InstrumentType: instrument,
				Currency: "KRW", Quantity: 1, AveragePrice: 10_000, PurchaseAmount: 10_000, EvaluationAmount: 11_000,
			}})
			app := fiber.New()
			RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
			body := `{"account_ref":"` + accountRef + `","venue_axis":"NX","prices":[]}`
			response, err := app.Test(httptest.NewRequest(http.MethodPost, "/api/portfolio/projection", strings.NewReader(body)), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			if response.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("%s/NX status=%d", instrument, response.StatusCode)
			}
		})
	}
}

func TestPricingMutationUsesCanonicalChallengeScopeAndNeverRefreshesOverview(t *testing.T) {
	deps, source, accountRef := pricingFixtureDeps(t)
	control, _ := newTestOperatorControl(t)
	deps.Operator = control
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	RegisterPortfolio(app.Group("/api/portfolio", control.RequireOperator), deps)
	source.calls.Store(0)

	rowID := "kiwoom.kr.stock.krx"
	binding := OperatorBinding{OperationClass: "pricing_settings_update", Scope: OperatorScope{RequestID: "pricing:" + accountRef + ":" + rowID}, IdempotencyKey: "pricing-mutation-001"}
	challenge, err := control.IssueChallenge(operatorPrincipal, binding)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(pricingMutationBody{IdempotencyKey: binding.IdempotencyKey, ChallengeID: challenge.ID, Patch: map[string]string{"/notional_rate": "0.0002"}})
	request := httptest.NewRequest(http.MethodPatch, "/api/portfolio/pricing/settings/"+accountRef+"/rows/"+rowID, bytes.NewReader(payload))
	request.Header.Set(fiber.HeaderAuthorization, "Bearer "+strings.Repeat("a", 64))
	request.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	request.Header.Set("X-User-Id", "spoofed-owner")
	response, err := app.Test(request, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("mutation status=%d body=%s", response.StatusCode, body)
	}
	if source.calls.Load() != 0 {
		t.Fatalf("settings save triggered %d overview/broker refreshes", source.calls.Load())
	}
	if bytes.Contains(body, []byte("spoofed-owner")) {
		t.Fatalf("X-User-Id became owner: %s", body)
	}
	overlay, _, err := deps.PricingSettings.Read(accountRef)
	if err != nil || len(overlay.Overrides) != 1 {
		t.Fatalf("overlay=%#v err=%v", overlay, err)
	}

	wrong := binding
	wrong.IdempotencyKey = "pricing-mutation-002"
	wrongChallenge, _ := control.IssueChallenge(operatorPrincipal, wrong)
	wrongPayload, _ := json.Marshal(pricingMutationBody{IdempotencyKey: wrong.IdempotencyKey, ChallengeID: wrongChallenge.ID, Patch: map[string]string{"/notional_rate": "0.0003"}})
	wrongRequest := httptest.NewRequest(http.MethodPatch, "/api/portfolio/pricing/settings/"+accountRef+"/rows/kiwoom.kr.stock.nxt", bytes.NewReader(wrongPayload))
	wrongRequest.Header.Set(fiber.HeaderAuthorization, "Bearer "+strings.Repeat("a", 64))
	wrongRequest.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	wrongResponse, err := app.Test(wrongRequest, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	_ = wrongResponse.Body.Close()
	if wrongResponse.StatusCode != http.StatusConflict {
		t.Fatalf("target-mismatched challenge status=%d", wrongResponse.StatusCode)
	}
}

func pricingFixtureDeps(t *testing.T) (*Deps, *pricingFixtureSource, string) {
	return pricingFixtureDepsWithHoldings(t, nil)
}

func pricingFixtureDepsWithHoldings(t *testing.T, holdings []portfoliomodel.Holding) (*Deps, *pricingFixtureSource, string) {
	t.Helper()
	root := t.TempDir()
	contract, err := pricingmodel.LoadFile("../../contracts/cost-pricing-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	key := []byte("0123456789abcdef0123456789abcdef")
	settings, err := pricingmodel.NewStore(root, contract, key, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	source := &pricingFixtureSource{holdings: holdings}
	service := portfoliomodel.NewService([]portfoliomodel.Source{source}, key, time.Now)
	overviewStore := portfoliomodel.NewOverviewStore(root)
	refresh := portfoliomodel.NewRefreshCoordinator(service, overviewStore, time.Now)
	cache, err := refresh.Refresh(context.Background(), portfoliomodel.RefreshFastBalance, portfoliomodel.Request{})
	if err != nil {
		t.Fatal(err)
	}
	accountRef := cache.Overview.Accounts[0].AccountRef
	deps := &Deps{
		projectionCloses: &projectionCloseCache{},
		DataRoot:         root, Portfolio: service, PortfolioOverview: overviewStore, PortfolioRefresh: refresh,
		PortfolioSnapshots: portfoliomodel.NewStore(root), PricingContract: contract, PricingSettings: settings,
	}
	syncPricingKnownAccounts(deps)
	return deps, source, accountRef
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// Check every settings row, including unverified sibling funds and standard KIS rates.
func TestPricingUnverifiedCalculationBadge(t *testing.T) {
	fields := pricingmodel.ChargeFields{}
	fields.Resolution = "unverified"
	label, code := pricingCalculationBadge(fields, "US", "STOCK", false, false)
	if label != "수수료를 입력해 주세요" || code != "unverified" {
		t.Fatalf("badge=%q code=%q", label, code)
	}
}

func TestCostFixSettingsCalculationBadges(t *testing.T) {
	deps, _, _ := pricingFixtureDeps(t)
	rows := pricingSettingsRows(deps.PricingContract, deps.PricingContract, nil, nil)
	counts := map[string]int{}
	for _, row := range rows {
		want := "계산 사용"
		switch {
		// Decision 12: every broker's KR ETF/ETN commission is its stock rate;
		// the fund's own tax rows stay held while the tax type is unknown.
		case row.OwnerArray == "broker_pricing" && row.Market == "KR" && (row.InstrumentType == "ETF" || row.InstrumentType == "ETN"):
			want = "수수료 계산 · 과세 유형 미확인"
		case row.Market == "KR" && (row.InstrumentType == "ETF" || row.InstrumentType == "ETN"):
			want = "과세 유형 확인 전 계산 보류"
		case row.RowID == "us.sec.section31.etn":
			want = "예상 비용 · 증권사 청구 미확인"
		case row.ComponentID == "us_finra_taf":
			want = "시장 일정 · 지원 증권사 고객 비용 미적용"
		case !row.Default.ResolverEligible:
			want = "수수료를 입력해 주세요"
		}
		if row.CalculationBadge != want {
			t.Fatalf("%s badge=%s want=%s", row.RowID, row.CalculationBadge, want)
		}
		if (want == "계산 사용" || want == "수수료 계산 · 과세 유형 미확인") != (row.Current != nil) {
			t.Fatalf("%s current disagrees with badge: %+v", row.RowID, row)
		}
		counts[want]++
		if row.EvidenceBadgeCode != row.Default.EvidenceKind || row.CalculationBadgeCode == "" {
			t.Fatalf("missing badge codes: %+v", row)
		}
		if want == "수수료 계산 · 과세 유형 미확인" && row.CalculationBadgeCode != "commission_only_tax_unavailable" {
			t.Fatalf("fund commission code: %+v", row)
		}
	}
	if len(rows) != 49 || counts["과세 유형 확인 전 계산 보류"] != 2 || counts["수수료 계산 · 과세 유형 미확인"] != 10 || counts["시장 일정 · 지원 증권사 고객 비용 미적용"] != 3 || counts["예상 비용 · 증권사 청구 미확인"] != 1 {
		t.Fatal(len(rows), counts)
	}
	for _, row := range pricingSettingsRows(deps.PricingContract, deps.PricingContract, nil, &pricingmodel.PricingProfile{AccountType: "bankis_direct", Source: "user_asserted"}) {
		if row.RowID == "kis.kr.stock.krx" && (row.Current == nil || row.CalculationBadge != "계산 사용") {
			t.Fatal(row)
		}
		if row.RowID == "kis.kr.etf.krx" && (row.Current == nil || row.CalculationBadgeCode != "commission_only_tax_unavailable") {
			t.Fatal(row)
		}
	}
	// Synthetic API rows for the paired browser render check; no account data.
	payload, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("COST_FIX_SETTINGS=%s", payload)
}
