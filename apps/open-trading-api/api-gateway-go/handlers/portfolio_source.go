package handlers

// Broker transport adapters for the Fiber-free portfolio model.
//
// Each configured production account is a separate Source and the service fans
// them out concurrently. Existing broker clients and normalizers are reused;
// no second credential/token transport is introduced. Each market is read even
// when the other fails; incomplete coverage cannot be snapshotted. N4
// establishes the corrected NAV basis: Kiwoom cash is kt00001(qry_tp=3)
// d2_entra rather than estimated total assets; LS NAV uses the charge=0 gross
// t0424 response and sunamt1 while charge=1 is projection-only. Toss KRW/USD
// buying power is an explicitly labeled orderable-cash proxy, not withdrawable
// or settled cash; it changes the Toss NAV basis from the prior partial state.
// Reverse-derived cash and fee-net LS valuations remain excluded. Only Kiwoom
// kt00015 has an implemented external cash-flow capability; it runs only in daily_full. Page-entry fast_balance is
// the four approved Kiwoom balance TRs and never paginates kt00015. KIS calls
// use the exact portfolio_read origin rather than manual.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"math/big"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/convutil"
	svcket "github.com/fentanest/mytradingdesk/pkg/svckit/et"
	"github.com/fentanest/mytradingdesk/pkg/svckit/wireutil"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

type gatewayPortfolioSource struct {
	provider string
	deps     *Deps
	now      func() time.Time
}

func (source gatewayPortfolioSource) Broker() string { return source.provider }

func newGatewayPortfolioSources(deps *Deps) []portfoliomodel.Source {
	if deps == nil || deps.Auth == nil || deps.Auth.Config() == nil {
		return nil
	}
	configured := deps.Auth.Config().ConfiguredProviders()
	sources := make([]portfoliomodel.Source, 0, len(configured))
	for _, provider := range configured {
		if len(provider.Profiles) == 0 {
			continue
		}
		sources = append(sources, gatewayPortfolioSource{provider: provider.Provider, deps: deps})
	}
	return sources
}

func (source gatewayPortfolioSource) Fetch(ctx context.Context, request portfoliomodel.Request) (portfoliomodel.SourceAccount, error) {
	if source.deps == nil || source.deps.Auth == nil || source.deps.Auth.Config() == nil {
		return portfoliomodel.SourceAccount{}, fmt.Errorf("config not loaded")
	}
	startDate, endDate := portfolioRequestDates(request)
	switch source.provider {
	case "kis":
		return source.fetchKIS(ctx, request.UserID)
	case "kiwoom":
		return source.fetchKiwoom(ctx, startDate, endDate, request.Mode == portfoliomodel.RefreshDailyFull)
	case "ls":
		return source.fetchLS(ctx)
	case "toss":
		return source.fetchToss(ctx)
	default:
		return portfoliomodel.SourceAccount{}, fmt.Errorf("unsupported portfolio broker %q", source.provider)
	}
}

func portfolioRequestDates(request portfoliomodel.Request) (string, string) {
	end := strings.ReplaceAll(strings.TrimSpace(request.DateTo), "-", "")
	start := strings.ReplaceAll(strings.TrimSpace(request.DateFrom), "-", "")
	if end == "" {
		end = time.Now().In(kstZone).Format("20060102")
	}
	if start == "" {
		parsed, err := time.ParseInLocation("20060102", end, kstZone)
		if err == nil {
			start = parsed.AddDate(0, 0, -35).Format("20060102")
		}
	}
	return start, end
}

func basePortfolioAccount(provider string, at time.Time) portfoliomodel.Account {
	return portfoliomodel.Account{
		BrokerLabel: brokerPortfolioLabel(provider), Profile: "prod", AsOf: at.UTC(),
		ValuationStatus: "complete", Cash: []portfoliomodel.CashBalance{},
		Holdings: []portfoliomodel.Holding{}, Transactions: []portfoliomodel.Transaction{},
		NativeCoverage: []portfoliomodel.NativeSourceCoverage{{Currency: "KRW", HoldingsStatus: "unavailable", CashStatus: "unavailable", CashBasis: portfolioNativeCashBasis(provider, "KRW"), AsOf: at.UTC()}, {Currency: "USD", HoldingsStatus: "unavailable", CashStatus: "unavailable", CashBasis: portfolioNativeCashBasis(provider, "USD"), AsOf: at.UTC()}},
		FlowCoverage:   &portfoliomodel.FlowCoverage{Status: "unsupported"},
		CashFlows:      []portfoliomodel.CashFlow{}, CashFlowCapability: "cashflow_unavailable",
		ReturnAdjustment: "unadjusted",
	}
}

// Market adapters append only observed holdings/cash. The shared policy always
// visits both legs and keeps their coverage independent. If neither leg receives
// a response, return an account error so the existing failed-account cache path
// remains authoritative rather than publishing an empty successful account.
type portfolioMarketLeg struct {
	currency string
	read     func() error
}

func readPortfolioMarketLegs(account *portfoliomodel.Account, legs []portfolioMarketLeg) error {
	var failures []error
	for _, leg := range legs {
		if err := leg.read(); err != nil {
			failures = append(failures, err)
			account.ValuationStatus = "partial"
			var progress interface{ InProgressPages() int }
			if errors.As(err, &progress) {
				// Still running is not a failure: say how far it got, so the page can
				// show "조회 진행 중 n쪽" even when the other currency was received.
				account.Warnings = append(account.Warnings, fmt.Sprintf("in_progress:%s balance %d pages received", leg.currency, progress.InProgressPages()))
			} else {
				account.Warnings = append(account.Warnings, leg.currency+" balance unavailable")
			}
			var diagnostic interface {
				PortfolioDiagnostic() portfoliomodel.SourceDiagnostic
			}
			if errors.As(err, &diagnostic) {
				account.Diagnostics = append(account.Diagnostics, diagnostic.PortfolioDiagnostic())
			}
		}
	}
	finalizePortfolioNativeCoverage(account)
	if account.AsOf.IsZero() && len(failures) > 0 {
		return errors.Join(failures...)
	}
	return nil
}

// observePortfolio records a successful response, never a request or failure.
// A currency's AsOf is its last received leg; coverage status still determines
// whether the combined holdings/cash result is complete.
func (source gatewayPortfolioSource) observePortfolio(account *portfoliomodel.Account, currency string) func() {
	return func() {
		at := source.observedNow()
		account.AsOf = at
		for i := range account.NativeCoverage {
			if account.NativeCoverage[i].Currency == currency {
				account.NativeCoverage[i].AsOf = at
			}
		}
	}
}

func brokerPortfolioLabel(provider string) string {
	switch provider {
	case "kis":
		return "한국투자증권"
	case "kiwoom":
		return "키움증권"
	case "ls":
		return "LS증권"
	case "toss":
		return "토스증권"
	default:
		return provider
	}
}

func (source gatewayPortfolioSource) fetchKIS(ctx context.Context, userID string) (portfoliomodel.SourceAccount, error) {
	deps := source.deps
	cfg := deps.Auth.Config()
	if deps.KIS == nil {
		return portfoliomodel.SourceAccount{}, fmt.Errorf("KIS credentials not configured")
	}
	accountNo, productCode := acctNumbers(cfg, "prod")
	if err := validateConfiguredAccount("prod", accountNo, productCode); err != nil {
		return portfoliomodel.SourceAccount{}, err
	}
	if strings.TrimSpace(userID) == "" {
		userID = "default"
	}
	account := basePortfolioAccount("kis", time.Time{})
	usdGate := ""
	if err := readPortfolioMarketLegs(&account, []portfolioMarketLeg{
		{currency: "KRW", read: func() error {
			domesticPages, domesticEnd, err := source.kisPortfolioPages(ctx, userID, "/uapi/domestic-stock/v1/trading/inquire-balance", "TTTC8434R",
				kisBalanceParams(accountNo, productCode), "CTX_AREA_FK100", "CTX_AREA_NK100", "ctx_area_fk100", "ctx_area_nk100", source.observePortfolio(&account, "KRW"))
			if err != nil {
				return fmt.Errorf("KIS domestic balance: %w", err)
			}
			domesticRowsValid := true
			for _, page := range domesticPages {
				holdings, _, err := balanceParts(page.raw)
				if err != nil {
					return err
				}
				account.Holdings = append(account.Holdings, portfolioDomesticHoldings(holdings, account.AsOf)...)
				domesticRowsValid = domesticRowsValid && portfolioHoldingRowsValid(page.doc, "output1", "hldg_qty", "evlu_amt", "prpr", "pchs_avg_pric")
			}
			if domesticEnd != "final" {
				account.Warnings = append(account.Warnings, "KRW holdings continuation "+domesticEnd)
			}
			setPortfolioHoldingsCoverage(&account, "KRW", domesticEnd == "final" && domesticRowsValid)
			domesticDoc := domesticPages[0].doc
			if amount, state := portfolioKISKRWCash(domesticDoc); state == portfolioCashActual {
				account.Cash = append(account.Cash, portfoliomodel.CashBalance{Currency: "KRW", Amount: amount})
			} else {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "KRW cash "+string(state))
			}
			if liability := kisPortfolioLiability(domesticDoc); liability != "" {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, liability)
			}

			return nil
		}},
		{currency: "USD", read: func() error {
			overseasPages, overseasEnd, overseasErr := source.kisPortfolioPages(ctx, userID, "/uapi/overseas-stock/v1/trading/inquire-balance", "TTTS3012R",
				map[string]string{"CANO": accountNo, "ACNT_PRDT_CD": productCode, "OVRS_EXCG_CD": "NASD", "TR_CRCY_CD": "USD", "CTX_AREA_FK200": "", "CTX_AREA_NK200": ""},
				"CTX_AREA_FK200", "CTX_AREA_NK200", "ctx_area_fk200", "ctx_area_nk200", source.observePortfolio(&account, "USD"))
			if overseasErr != nil {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "US holdings unavailable")
			} else {
				rowsValid, rowCount := true, 0
				for _, page := range overseasPages {
					rows := firstArrayObjectsByKeys(page.doc, "output1")
					rowCount += len(rows)
					account.Holdings = append(account.Holdings, portfolioOverseasHoldings(rows)...)
					rowsValid = rowsValid && portfolioHoldingRowsValid(page.doc, "output1", "ovrs_cblc_qty", "ovrs_stck_evlu_amt", "now_pric2", "pchs_avg_pric")
				}
				if overseasEnd != "final" {
					account.Warnings = append(account.Warnings, "US holdings continuation "+overseasEnd)
				}
				// An empty listing is zero holdings only with an explicit zero summary.
				emptyProven := rowCount > 0 || kisOverseasEmptyHoldingsExplicit(overseasPages[len(overseasPages)-1].doc)
				setPortfolioHoldingsCoverage(&account, "USD", overseasEnd == "final" && rowsValid && emptyProven)
			}
			presentRaw, presentHeaders, presentErr := deps.KIS.CallWithHeaders(portfolioReadKISContext(ctx), userID, "prod", http.MethodGet,
				"/uapi/overseas-stock/v1/trading/inquire-present-balance", "CTRP6504R",
				map[string]string{
					"CANO": accountNo, "ACNT_PRDT_CD": productCode, "WCRC_FRCR_DVSN_CD": "02",
					"NATN_CD": "000", "TR_MKET_CD": "00", "INQR_DVSN_CD": "00",
				}, nil, nil)
			if presentErr == nil {
				source.observePortfolio(&account, "USD")()
			}
			if presentErr != nil {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "USD cash unavailable")
				usdGate = "present_" + kisCallGate(presentRaw, presentHeaders, presentErr)
			} else {
				var present map[string]any
				if err := json.Unmarshal(presentRaw, &present); err != nil {
					account.ValuationStatus = "partial"
					account.Warnings = append(account.Warnings, "USD cash decode failure")
					usdGate = "present_decode_error"
				} else if amount, gate := portfolioKISUSDCashGate(present); gate == "" {
					account.Cash = append(account.Cash, portfoliomodel.CashBalance{Currency: "USD", Amount: amount})
				} else if gate != kisPresentUSDRowAbsent {
					account.ValuationStatus = "partial"
					account.Warnings = append(account.Warnings, "USD cash field unavailable")
					usdGate = gate
				} else if amount, gate := source.kisForeignMarginUSDCash(ctx, userID, accountNo, productCode, source.observePortfolio(&account, "USD")); gate == "" {
					account.Cash = append(account.Cash, portfoliomodel.CashBalance{Currency: "USD", Amount: amount})
					setPortfolioCashBasis(&account, "USD", "kis_frcr_dncl_amt1")
				} else {
					account.ValuationStatus = "partial"
					account.Warnings = append(account.Warnings, "USD cash field unavailable")
					usdGate = gate
				}
			}
			return errors.Join(overseasErr, presentErr)
		}},
	}); err != nil {
		return portfoliomodel.SourceAccount{}, err
	}
	if usdGate != "" {
		// TWR-T2-LIVE: one line per live fetch naming the gate that left USD cash
		// unconfirmed, with this refresh's USD coverage (as_of, status, basis).
		// No amount, account number, key or token is logged.
		for _, c := range account.NativeCoverage {
			if c.Currency == "USD" {
				log.Printf("portfolio usd cash unconfirmed broker=kis requested_at=%s gate=%s cash_status=%s basis=%s",
					c.AsOf.UTC().Format(time.RFC3339Nano), usdGate, c.CashStatus, c.CashBasis)
			}
		}
	}
	enrichPortfolioHoldings(deps.DataRoot, account.Holdings)
	return portfoliomodel.SourceAccount{Identity: accountNo + "-" + productCode, Account: account}, nil
}

func (source gatewayPortfolioSource) fetchKiwoom(ctx context.Context, startDate, endDate string, includeLedger bool) (portfoliomodel.SourceAccount, error) {
	deps := source.deps
	cfg := deps.Auth.Config()
	if deps.Kiwoom == nil || !deps.Kiwoom.Available("prod") {
		return portfoliomodel.SourceAccount{}, fmt.Errorf("kiwoom credentials not configured")
	}
	accountNo, productCode, err := cfg.KiwoomAccountFor("prod")
	if err != nil {
		return portfoliomodel.SourceAccount{}, err
	}
	account := basePortfolioAccount("kiwoom", time.Time{})
	account.FlowCoverage = &portfoliomodel.FlowCoverage{Status: "not_requested"}
	if err := readPortfolioMarketLegs(&account, []portfolioMarketLeg{
		{currency: "KRW", read: func() error {
			domestic, err := kiwoomDomesticPages(ctx, deps.Kiwoom, "prod", "kt00018", map[string]any{"qry_tp": "2", "dmst_stex_tp": "KRX"}, "acnt_evlt_remn_indv_tot", source.observePortfolio(&account, "KRW"))
			if err != nil && domestic == nil {
				return fmt.Errorf("kiwoom domestic balance: %w", err)
			}
			holdings, _, normalizeErr := kiwoomNormalizeBalance(domestic)
			setPortfolioHoldingsCoverage(&account, "KRW", err == nil && normalizeErr == nil && portfolioHoldingRowsValid(domestic, "acnt_evlt_remn_indv_tot", "rmnd_qty", "evlt_amt", "cur_prc", "pur_pric"))
			account.Holdings = append(account.Holdings, portfolioDomesticHoldings(holdings, account.AsOf)...)
			_, deposit, depositErr := deps.Kiwoom.Call(ctx, "prod", "/api/dostk/acnt", "kt00001", map[string]any{"qry_tp": "3"})
			if depositErr == nil {
				source.observePortfolio(&account, "KRW")()
			}
			if depositErr != nil {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "KRW cash unavailable")
			} else if amount, state := kiwoomPortfolioKRWCash(deposit); state == portfolioCashActual {
				account.Cash = append(account.Cash, portfoliomodel.CashBalance{Currency: "KRW", Amount: amount})
			} else {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "KRW cash "+string(state))
			}
			if liabilities := kiwoomPortfolioLiabilities(domestic, deposit); len(liabilities) > 0 {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "liability_present:"+strings.Join(liabilities, ","))
			}
			return nil
		}},
		{currency: "USD", read: func() error {
			_, overseas, overseasErr := deps.Kiwoom.Call(ctx, "prod", "/api/us/acnt", "ust21070", map[string]any{"stex_tp": "", "stk_cd": ""})
			if overseasErr == nil {
				source.observePortfolio(&account, "USD")()
			}
			if overseasErr != nil {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "US holdings unavailable")
			} else {
				account.Holdings = append(account.Holdings, portfolioKiwoomOverseasHoldings(overseas)...)
				setPortfolioHoldingsCoverage(&account, "USD", portfolioHoldingRowsValid(overseas, "result_list", "poss_qty", "evlt_amt", "now_pric", "frgn_stk_book_uv"))
			}
			_, overseasCash, cashErr := deps.Kiwoom.Call(ctx, "prod", "/api/us/acnt", "ust21160", map[string]any{})
			if cashErr == nil {
				source.observePortfolio(&account, "USD")()
			}
			if cashErr != nil {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "USD cash unavailable")
			} else if amount, ok := portfolioRequiredNumber(overseasCash, "d0_usd_fx_entr"); ok {
				account.Cash = append(account.Cash, portfoliomodel.CashBalance{
					Currency: "USD", Amount: amount,
				})
			} else {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "USD cash field unavailable")
			}
			return errors.Join(overseasErr, cashErr)
		}},
	}); err != nil {
		return portfoliomodel.SourceAccount{}, err
	}
	if includeLedger {
		transactions, flows, txErr := source.fetchKiwoomTransactions(ctx, startDate, endDate)
		if txErr != nil {
			account.Warnings = append(account.Warnings, "cashflow_unavailable")
			var inProgress *kiwoomPagesInProgress
			if errors.As(txErr, &inProgress) {
				account.Warnings = append(account.Warnings, fmt.Sprintf("in_progress:cashflow %d pages received", inProgress.Received))
			}
			account.FlowCoverage = &portfoliomodel.FlowCoverage{Status: "failed", From: portfolioHyphenDate(startDate), To: portfolioHyphenDate(endDate)}
		} else {
			account.Transactions = transactions
			account.CashFlows = flows
			account.CashFlowCapability = "transactions"
			account.FlowCoverage = &portfoliomodel.FlowCoverage{Status: "complete", From: portfolioHyphenDate(startDate), To: portfolioHyphenDate(endDate)}
			account.ReturnAdjustment = "adjusted"
		}
	}
	enrichPortfolioHoldings(deps.DataRoot, account.Holdings)
	return portfoliomodel.SourceAccount{Identity: accountNo + "-" + productCode, Account: account}, nil
}

func (source gatewayPortfolioSource) fetchKiwoomTransactions(ctx context.Context, startDate, endDate string) ([]portfoliomodel.Transaction, []portfoliomodel.CashFlow, error) {
	raw, observedAt, err := fetchKiwoomLedgerPagesObserved(ctx, source.now, source.deps.Kiwoom, "prod", kiwoomLedgerRequest(startDate, endDate))
	if err != nil {
		return nil, nil, err
	}
	if !portfolioKiwoomFlowCoverageValid(raw) {
		return nil, nil, fmt.Errorf("kiwoom cashflow coverage invalid")
	}
	// Timestamp the completed existing ledger response; it does not establish
	// the field's tax-basis date or the completeness of acquisition history.
	receivedAt := observedAt.UTC()
	transactions, flows := kiwoomNormalizeTransactionsAt(raw, receivedAt)
	return transactions, flows, nil
}

func (source gatewayPortfolioSource) fetchLS(ctx context.Context) (portfoliomodel.SourceAccount, error) {
	deps := source.deps
	if deps.LS == nil || !deps.LS.Available("prod") {
		return portfoliomodel.SourceAccount{}, fmt.Errorf("LS credentials not configured")
	}
	accountNo, password, err := deps.Auth.Config().LSAccountFor("prod")
	if err != nil {
		return portfoliomodel.SourceAccount{}, err
	}
	requestDate := source.observedNow().In(svcket.Location()).Format("20060102")
	account := basePortfolioAccount("ls", time.Time{})
	if err := readPortfolioMarketLegs(&account, []portfolioMarketLeg{
		{currency: "KRW", read: func() error {
			domestic, err := lsDomesticPages(ctx, deps.LS, "prod", "t0424", lsPortfolioBalanceRequest(accountNo, password, "0"), source.observePortfolio(&account, "KRW"))
			if err != nil && domestic == nil {
				return portfolioLSError{portfolioLSDiagnostic("t0424", domestic, err)}
			}
			projected, projectionErr := lsDomesticPages(ctx, deps.LS, "prod", "t0424", lsPortfolioBalanceRequest(accountNo, password, "1"), source.observePortfolio(&account, "KRW"))
			if projectionErr != nil {
				projected = nil
			}
			holdings, _, normalizeErr := lsNormalizePortfolioBalance(domestic, projected)
			setPortfolioHoldingsCoverage(&account, "KRW", err == nil && normalizeErr == nil && portfolioHoldingRowsValid(domestic, "t0424OutBlock1", "janqty", "appamt", "price", "pamt"))
			account.Holdings = append(account.Holdings, portfolioDomesticHoldings(holdings, account.AsOf)...)
			if amount, state := portfolioCashValue(asMap(domestic["t0424OutBlock"]), "sunamt1"); state == portfolioCashActual {
				account.Cash = append(account.Cash, portfoliomodel.CashBalance{Currency: "KRW", Amount: amount})
			} else {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "KRW cash "+string(state))
			}
			if projectionErr != nil {
				account.Warnings = append(account.Warnings, "domestic cost projection unavailable")
				account.Diagnostics = append(account.Diagnostics, portfolioLSDiagnostic("t0424", projected, projectionErr))
			}
			if liabilities := lsPortfolioLiabilities(domestic); len(liabilities) > 0 {
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "liability_present:"+strings.Join(liabilities, ","))
			}
			return nil
		}},
		{currency: "USD", read: func() error {
			overseas, overseasErr := source.lsPortfolioOverseasPages(ctx, requestDate, source.observePortfolio(&account, "USD"))
			if overseas != nil {
				account.Holdings = append(account.Holdings, portfolioLSOverseasHoldings(overseas)...)
				setPortfolioHoldingsCoverage(&account, "USD", overseasErr == nil && portfolioHoldingRowsValid(overseas, "COSOQ00201OutBlock4", "AstkBalQty", "FcurrEvalAmt", "OvrsScrtsCurpri", "FcstckUprc"))
			}
			if overseasErr != nil {
				logBrokerReadFailure("ls", "COSOQ00201", overseasErr)
				account.ValuationStatus = "partial"
				account.Warnings = append(account.Warnings, "US holdings unavailable")
				account.Diagnostics = append(account.Diagnostics, portfolioLSDiagnostic("COSOQ00201", overseas, overseasErr))
			} else {
				if amount, ok := portfolioLSUSDCash(overseas); ok {
					account.Cash = append(account.Cash, portfoliomodel.CashBalance{Currency: "USD", Amount: amount})
				} else {
					account.ValuationStatus = "partial"
					account.Warnings = append(account.Warnings, "USD cash field unavailable")
					account.Diagnostics = append(account.Diagnostics, portfolioLSDiagnostic("COSOQ00201", overseas, nil))
				}
			}
			return overseasErr
		}},
	}); err != nil {
		return portfoliomodel.SourceAccount{}, err
	}
	enrichPortfolioHoldings(deps.DataRoot, account.Holdings)
	return portfoliomodel.SourceAccount{Identity: accountNo, Account: account}, nil
}

// COSOQ00201 has header-only continuation. Keep both currency and holding
// rows across pages; repeated currency summaries are validated by the cash reader.
func (source gatewayPortfolioSource) lsPortfolioOverseasPages(ctx context.Context, requestDate string, onPage func()) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, source.deps.overseasRequestBudget())
	defer cancel()
	body := map[string]any{"COSOQ00201InBlock1": map[string]any{
		"RecCnt": 1, "BaseDt": requestDate, "CrcyCode": "ALL", "AstkBalTpCode": "00",
	}}
	var merged map[string]any
	key := ""
	seen := map[string]bool{"": true}
	for page := 0; page < 10; page++ {
		if err := ctx.Err(); err != nil {
			return merged, err
		}
		_, raw, err := source.deps.LS.CallWithContinuation(ctx, "prod", "/overseas-stock/accno", "COSOQ00201", body, key)
		if err != nil && lsReadNoData(raw, "COSOQ00201") {
			err = nil
		}
		if err != nil {
			return merged, err
		}
		rows, ok := raw["COSOQ00201OutBlock4"].([]any)
		if !ok {
			return merged, fmt.Errorf("조회 실패")
		}
		for _, row := range rows {
			if _, ok := row.(map[string]any); !ok {
				return merged, fmt.Errorf("조회 실패")
			}
		}
		onPage()
		if merged == nil {
			merged = raw
		} else {
			merged["COSOQ00201OutBlock4"] = append(asArray(merged["COSOQ00201OutBlock4"]), rows...)
			merged["COSOQ00201OutBlock3"] = append(asArray(merged["COSOQ00201OutBlock3"]), asArray(raw["COSOQ00201OutBlock3"])...)
		}
		transport := asMap(raw["_ls_transport"])
		if strings.TrimSpace(mapString(transport, "tr_cont")) != "Y" {
			return merged, nil
		}
		key = strings.TrimSpace(mapString(transport, "tr_cont_key"))
		if seen[key] {
			return merged, fmt.Errorf("조회 미완료")
		}
		seen[key] = true
	}
	return merged, fmt.Errorf("조회 미완료")
}

func (source gatewayPortfolioSource) fetchToss(ctx context.Context) (portfoliomodel.SourceAccount, error) {
	deps := source.deps
	if deps.Toss == nil || !deps.Toss.Available("prod") {
		return portfoliomodel.SourceAccount{}, fmt.Errorf("toss credentials not configured")
	}
	identity, err := deps.Toss.Account(ctx, "prod")
	if err != nil {
		return portfoliomodel.SourceAccount{}, err
	}
	_, raw, err := deps.Toss.Call(ctx, "prod", http.MethodGet, "/api/v1/holdings", nil, true)
	if err != nil {
		return portfoliomodel.SourceAccount{}, fmt.Errorf("toss holdings: %w", err)
	}
	account := basePortfolioAccount("toss", source.observedNow())
	result := asMap(raw["result"])
	setPortfolioHoldingsCoverage(&account, "KRW", portfolioHoldingRowsValid(result, "items", "quantity", "lastPrice", "averagePurchasePrice"))
	setPortfolioHoldingsCoverage(&account, "USD", portfolioHoldingRowsValid(result, "items", "quantity", "lastPrice", "averagePurchasePrice"))
	for _, item := range asArray(result["items"]) {
		row := asMap(item)
		if row == nil {
			continue
		}
		holding := portfolioTossHolding(row, account.AsOf)
		if holding.Symbol != "" {
			account.Holdings = append(account.Holdings, holding)
			if _, known := overseasAmount(asMap(row["marketValue"])); !known && holding.Quantity > 0 {
				setPortfolioHoldingsCoverage(&account, holding.Currency, false)
			}
		}
	}
	_, commissionsRaw, commissionsErr := deps.Toss.Call(ctx, "prod", http.MethodGet, "/api/v1/commissions", nil, true)
	if commissionsErr != nil {
		account.Warnings = append(account.Warnings, "broker commission schedule unavailable")
	} else {
		account.BrokerCommissionRates = tossPortfolioCommissionRates(commissionsRaw, source.observedNow())
		if len(account.BrokerCommissionRates) == 0 {
			account.Warnings = append(account.Warnings, "broker commission schedule invalid")
		}
	}
	buyingPower, cashErr := tossKRWBuyingPower(ctx, deps.Toss, "prod")
	if cashErr == nil {
		source.observePortfolio(&account, "KRW")()
	}
	applyTossPortfolioCashPolicy(&account, "KRW", float64(buyingPower), cashErr)
	usdBuyingPower, usdCashErr := tossBuyingPower(ctx, deps.Toss, "prod", "USD")
	if usdCashErr == nil {
		source.observePortfolio(&account, "USD")()
	}
	applyTossPortfolioCashPolicy(&account, "USD", usdBuyingPower, usdCashErr)
	finalizePortfolioNativeCoverage(&account)
	enrichPortfolioHoldings(deps.DataRoot, account.Holdings)
	return portfoliomodel.SourceAccount{Identity: fmt.Sprintf("%s:%d", identity.AccountNo, identity.AccountSeq), Account: account}, nil
}

type portfolioCashState string

const (
	portfolioCashActual  portfolioCashState = "actual"
	portfolioCashMissing portfolioCashState = "missing"
	portfolioCashInvalid portfolioCashState = "invalid"
)

func portfolioCashValue(row map[string]any, keys ...string) (float64, portfolioCashState) {
	for _, key := range keys {
		value, exists := row[key]
		if !exists {
			continue
		}
		raw := strings.ReplaceAll(strings.TrimSpace(fmt.Sprintf("%v", value)), ",", "")
		if raw == "" || raw == "<nil>" {
			return 0, portfolioCashMissing
		}
		parsed, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return 0, portfolioCashInvalid
		}
		return parsed, portfolioCashActual
	}
	return 0, portfolioCashMissing
}

func kiwoomPortfolioKRWCash(raw map[string]any) (float64, portfolioCashState) {
	return portfolioCashValue(raw, "d2_entra")
}

// These are the exact liability-bearing fields in the checked-in Kiwoom
// workbook. Missing optional fields are not invented; any observed non-zero
// balance makes the account partial and prevents a snapshot.
var kiwoomKT00001LiabilityFields = []string{
	"ch_uncla_tot", "int_npay_amt_tot", "etc_loan_tot", "nrpy_loan", "loan_sum", "ls_sum",
	"loan_remn_evlt_amt", "dpst_grntl_remn", "sell_grntl_remn", "fc_uncla", "fc_ch_uncla", "dly_amt",
}

func kiwoomPortfolioLiabilities(balance, deposit map[string]any) []string {
	if nested := firstObjectByKeys(balance, "acnt_evlt_remn_tot", "output", "data"); nested != nil {
		balance = nested
	}
	fields := []string{}
	for _, field := range []string{"tot_loan_amt", "tot_crd_loan_amt", "tot_crd_ls_amt"} {
		if amount, ok := portfolioRequiredNumber(balance, field); ok && amount != 0 {
			fields = append(fields, field)
		}
	}
	for _, field := range kiwoomKT00001LiabilityFields {
		if amount, ok := portfolioRequiredNumber(deposit, field); ok && amount != 0 {
			fields = append(fields, field)
		}
	}
	return fields
}

func lsPortfolioBalanceRequest(accountNo, password, charge string) map[string]any {
	return map[string]any{"t0424InBlock": map[string]any{
		"accno": accountNo, "passwd": password, "prcgb": "1", "chegb": "2", "dangb": "0", "charge": charge, "cts_expcode": "",
	}}
}

func lsNormalizePortfolioBalance(gross, projected map[string]any) ([]fiber.Map, fiber.Map, error) {
	holdings, summary, err := lsNormalizeBalance(gross)
	if err != nil {
		return nil, nil, err
	}
	projectedByKey := make(map[string]map[string]any)
	duplicateKeys := make(map[string]struct{})
	for _, row := range firstArrayObjectsByKeys(projected, "t0424OutBlock1", "T0424OutBlock1", "output1", "items") {
		key := fmt.Sprintf("%s\x00%v\x00%v", normalizeStockCode(mapFirstString(row, "expcode", "ExpCode", "stock_code")), mapFirstOptionalInt(row, "janqty", "JanQty", "qty", "quantity"), mapFirstOptionalInt(row, "price", "Price", "current_price"))
		if _, exists := projectedByKey[key]; exists {
			duplicateKeys[key] = struct{}{}
			delete(projectedByKey, key)
			continue
		}
		if _, duplicate := duplicateKeys[key]; duplicate {
			continue
		}
		projectedByKey[key] = row
	}
	for _, holding := range holdings {
		key := fmt.Sprintf("%s\x00%v\x00%v", asString(holding["stock_code"]), holding["quantity"], holding["current_price"])
		row, ok := projectedByKey[key]
		if !ok {
			continue
		}
		// Both amounts must be known; an unknown one yields no projected cost.
		grossAmount, grossOK := holding["eval_amount"].(int)
		netAmount, netOK := mapFirstOptionalInt(row, "appamt", "AppAmt", "eval_amount").(int)
		if grossOK && netOK && grossAmount >= netAmount {
			holding["projected_sale_cost"] = int64(grossAmount - netAmount)
			holding["projected_cost_mode"] = "opaque_total"
		}
	}
	return holdings, summary, nil
}

func lsPortfolioLiabilities(raw map[string]any) []string {
	set := map[string]struct{}{}
	for _, row := range firstArrayObjectsByKeys(raw, "t0424OutBlock1", "T0424OutBlock1", "output1", "items") {
		for _, field := range []string{"sinamt", "sininter"} {
			if amount, ok := portfolioRequiredNumber(row, field); ok && amount != 0 {
				set[field] = struct{}{}
			}
		}
	}
	fields := make([]string, 0, len(set))
	for field := range set {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	return fields
}

func applyTossPortfolioCashPolicy(account *portfoliomodel.Account, currency string, buyingPower float64, cashErr error) {
	if account == nil {
		return
	}
	if cashErr != nil {
		account.ValuationStatus = "partial"
		account.Warnings = append(account.Warnings, currency+" buying power unavailable: "+cashErr.Error())
		return
	}
	account.Cash = append(account.Cash, portfoliomodel.CashBalance{Currency: currency, Amount: buyingPower})
}

func tossPortfolioCommissionRates(raw map[string]any, observedAt time.Time) []portfoliomodel.BrokerCommissionRate {
	rows := asArray(raw["result"])
	out := make([]portfoliomodel.BrokerCommissionRate, 0, len(rows))
	seen := map[string]struct{}{}
	for _, item := range rows {
		row := asMap(item)
		market := strings.ToUpper(mapString(row, "marketCountry"))
		rate := strings.TrimSpace(mapString(row, "commissionRate"))
		if market != "KR" && market != "US" || !validPortfolioDecimal(rate) {
			continue
		}
		start, startOK := optionalPortfolioDate(row["startDate"])
		end, endOK := optionalPortfolioDate(row["endDate"])
		if !startOK || !endOK {
			continue
		}
		key := market + "\x00" + optionalStringValue(start) + "\x00" + optionalStringValue(end)
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, portfoliomodel.BrokerCommissionRate{Market: market, Rate: rate, EffectiveFrom: start, EffectiveTo: end, ObservedAt: observedAt.UTC()})
	}
	return out
}

func validPortfolioDecimal(value string) bool {
	parsed, ok := new(big.Rat).SetString(value)
	return ok && parsed.Sign() >= 0 && !strings.ContainsAny(value, "eE")
}

func optionalPortfolioDate(value any) (*string, bool) {
	if value == nil {
		return nil, true
	}
	text := strings.TrimSpace(fmt.Sprintf("%v", value))
	if text == "" || text == "<nil>" {
		return nil, true
	}
	if _, err := time.Parse("2006-01-02", text); err != nil {
		return nil, false
	}
	return &text, true
}

func optionalStringValue(value *string) string {
	return wireutil.StringValue(value)
}

func portfolioKISUSDCash(raw map[string]any) (float64, bool) {
	amount, gate := portfolioKISUSDCashGate(raw)
	return amount, gate == ""
}

// kisPresentUSDRowAbsent marks a well-formed CTRP6504R output2 that simply has
// no USD row. That absence is not a zero (no official "missing currency = 0"
// rule) and only permits the TTTC2101R lookup below; it is never logged.
const kisPresentUSDRowAbsent = "present_usd_row_absent"

// portfolioKISUSDCashGate returns "" for a confirmed CTRP6504R USD amount,
// otherwise the failing check.
func portfolioKISUSDCashGate(raw map[string]any) (float64, string) {
	rows, ok := raw["output2"].([]any)
	if !ok {
		return 0, "present_output_shape:output2"
	}
	found := false
	var amount float64
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			return 0, "present_output_shape:row"
		}
		currency, ok := row["crcy_cd"].(string)
		if !ok {
			return 0, "present_output_shape:crcy_cd"
		}
		if currency != "USD" {
			continue
		}
		v, gate := portfolioRequiredNumberGate(row, "frcr_dncl_amt_2")
		if gate != "" {
			return 0, "present_" + gate
		}
		if found && amount != v {
			return 0, "present_usd_rows_disagree"
		}
		amount = v
		found = true
	}
	if !found {
		return 0, kisPresentUSDRowAbsent
	}
	return amount, ""
}

// kisForeignMarginUSDCash reads TTTC2101R (해외증거금 통화별조회), whose
// output rows carry frcr_dncl_amt1 (외화예수금액) per currency. Only an explicit
// USD row from a successful, final (tr_cont D/E) response counts; an error,
// an absent USD row, or a pending/unobserved continuation leaves USD cash
// unconfirmed. The returned gate is "" on success, otherwise the failing check.
// The caller invokes it only when CTRP6504R had no USD row.
func (source gatewayPortfolioSource) kisForeignMarginUSDCash(ctx context.Context, userID, accountNo, productCode string, onPage ...func()) (float64, string) {
	raw, headers, err := source.deps.KIS.CallWithHeaders(portfolioReadKISContext(ctx), userID, "prod", http.MethodGet,
		"/uapi/overseas-stock/v1/trading/foreign-margin", "TTTC2101R",
		map[string]string{"CANO": accountNo, "ACNT_PRDT_CD": productCode}, nil, nil)
	if err != nil {
		return 0, "margin_" + kisCallGate(raw, headers, err)
	}
	for _, observe := range onPage {
		observe()
	}
	// TWR-T2-BLANK: TTTC2101R has no cursor parameter (workbook 해외증거금
	// 통화별조회 B30:B31: CANO, ACNT_PRDT_CD only), and production logged
	// "gate=tr_cont=blank" after f6bf98e1 (2026-10-20): the header is present
	// but blank. The official example examples_llm/overseas_stock/
	// foreign_margin/foreign_margin.py fetches the next page only on
	// tr_cont in ["M", "F"] and otherwise ends. So a present-but-blank
	// tr_cont is final here only; absent and other values stay unconfirmed
	// (unobserved), F/M stay pending, and cursor listings keep D/E only.
	if !kisContinuationFinal(headers) && kisTRContForLog(headers) != "blank" {
		return 0, "tr_cont=" + kisTRContForLog(headers)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0, "margin_decode_error"
	}
	return portfolioKISForeignMarginUSDCash(doc)
}

var kisLogCode = regexp.MustCompile(`^[A-Za-z0-9_]{1,16}$`)

// kisCallGate names a failed kis.Client call from what the client returns.
// Without a response: call_context, call_transport (kis.TransportError, the
// business send), call_read (kis.ReadError) or call_not_sent (token, config,
// origin and other pre-send failures). With a response the client sets
// X-MTD-HTTP-Status: non-2xx is call_http:<status>, a non-"0" rt_cd is
// call_rt_cd:<rt_cd>:<msg_cd> (public codes only, never msg1), else call_schema.
func kisCallGate(raw []byte, headers http.Header, err error) string {
	if headers == nil {
		var transportErr *kis.TransportError
		var readErr *kis.ReadError
		switch {
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			return "call_context"
		case errors.As(err, &transportErr):
			return "call_transport"
		case errors.As(err, &readErr):
			return "call_read"
		default:
			return "call_not_sent"
		}
	}
	if status, convErr := strconv.Atoi(headers.Get("X-MTD-HTTP-Status")); convErr == nil && (status < 200 || status >= 300) {
		return "call_http:" + strconv.Itoa(status)
	}
	// Mirrors kis.validateKISBusinessResponse: only a non-empty string rt_cd
	// other than "0" is a business error (a non-string rt_cd is a schema
	// error there too). msg_cd is read separately so its type never changes
	// that class: a non-string or off-pattern msg_cd logs as invalid.
	var envelope map[string]json.RawMessage
	var rtCD string
	if json.Unmarshal(raw, &envelope) != nil || json.Unmarshal(envelope["rt_cd"], &rtCD) != nil {
		return "call_schema"
	}
	rtCD = strings.TrimSpace(rtCD)
	if rtCD == "" || rtCD == "0" {
		return "call_schema"
	}
	if !kisLogCode.MatchString(rtCD) {
		rtCD = "invalid"
	}
	msgCD := "invalid"
	var msgValue any
	if json.Unmarshal(envelope["msg_cd"], &msgValue) == nil {
		if text, ok := msgValue.(string); ok && kisLogCode.MatchString(strings.TrimSpace(text)) {
			msgCD = strings.TrimSpace(text)
		}
	}
	return "call_rt_cd:" + rtCD + ":" + msgCD
}

// kisTRContForLog renders the raw response tr_cont: absent, blank, or quoted.
func kisTRContForLog(headers http.Header) string {
	values := headers.Values("tr_cont")
	if len(values) == 0 {
		return "absent"
	}
	if strings.TrimSpace(values[0]) == "" {
		return "blank"
	}
	return strconv.Quote(values[0])
}

// TTTC2101R repeats one currency under several countries (e.g. USD for 미국,
// 영국, 홍콩). The workbook gives no summing/duplication rule, so repeated USD
// rows confirm only an agreed zero. 외화예수금액 is eligible cash only when the
// same row states 미결제매수·미결제매도·외화미수 as explicit zero; otherwise its
// settlement treatment is unproven.
func portfolioKISForeignMarginUSDCash(raw map[string]any) (float64, string) {
	rows, ok := raw["output"].([]any)
	if !ok {
		return 0, "output_shape:output"
	}
	found := false
	var amount float64
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			return 0, "output_shape:row"
		}
		currency, ok := row["crcy_cd"].(string)
		if !ok {
			return 0, "output_shape:crcy_cd"
		}
		if currency != "USD" {
			continue
		}
		v, gate := portfolioRequiredNumberGate(row, "frcr_dncl_amt1")
		if gate != "" {
			return 0, gate
		}
		if found && v != amount {
			return 0, "usd_rows_disagree"
		}
		if found && v != 0 {
			return 0, "usd_rows_duplicate_nonzero"
		}
		for _, field := range []string{"ustl_buy_amt", "ustl_sll_amt", "frcr_rcvb_amt"} {
			pending, gate := portfolioRequiredNumberGate(row, field)
			if gate != "" {
				return 0, gate
			}
			if pending != 0 {
				return 0, "pending_nonzero:" + field
			}
		}
		amount = v
		found = true
	}
	if !found {
		return 0, "usd_row_missing"
	}
	return amount, ""
}

const kisPortfolioMaxPages = 20

type kisPortfolioPage struct {
	raw []byte
	doc map[string]any
}

// kisPortfolioPages follows the official KIS continuation procedure: on a
// response tr_cont of F/M it resends with the response ctx_area cursors and
// request tr_cont=N. It returns every received page and how the listing ended:
// "final" (D/E) is the only complete outcome; "unobserved", "page_error",
// "cursor_stalled", "page_repeated" and "page_limit" mean the received pages
// are not a complete listing. Only a first-page failure is returned as error.
func (source gatewayPortfolioSource) kisPortfolioPages(ctx context.Context, userID, path, trID string, params map[string]string,
	fkParam, nkParam, fkField, nkField string, onPage ...func()) ([]kisPortfolioPage, string, error) {
	return kisAccountPages(portfolioReadKISContext(ctx), source.deps, userID, "prod", path, trID, params, fkParam, nkParam, fkField, nkField, onPage...)
}

func kisAccountPages(ctx context.Context, deps *Deps, userID, mode, path, trID string, params map[string]string,
	fkParam, nkParam, fkField, nkField string, onPage ...func()) ([]kisPortfolioPage, string, error) {
	query := make(map[string]string, len(params))
	for key, value := range params {
		query[key] = value
	}
	seen := map[string]bool{strings.TrimSpace(query[fkParam]) + "\x00" + strings.TrimSpace(query[nkParam]): true}
	var pages []kisPortfolioPage
	var headers map[string]string
	seenRows := map[string]bool{}
	for len(pages) < kisPortfolioMaxPages {
		raw, responseHeaders, err := deps.KIS.CallWithHeaders(ctx, userID, mode, http.MethodGet, path, trID, query, nil, headers)
		var doc map[string]any
		if err == nil {
			if decodeErr := json.Unmarshal(raw, &doc); decodeErr != nil || doc == nil {
				err = fmt.Errorf("%s page decode failure", trID)
			}
		}
		if err != nil {
			if len(pages) == 0 {
				return nil, "", err
			}
			// Later-page errors otherwise become only "page_error"; retain the
			// bounded broker cause before returning partial coverage.
			logBrokerReadFailure("kis", trID, err)
			return pages, "page_error", nil
		}
		rows, _ := json.Marshal(doc["output1"])
		if len(pages) > 0 && len(firstArrayObjectsByKeys(doc, "output1")) > 0 && seenRows[string(rows)] {
			return pages, "page_repeated", nil
		}
		seenRows[string(rows)] = true
		for _, observe := range onPage {
			observe()
		}
		pages = append(pages, kisPortfolioPage{raw: raw, doc: doc})
		switch kisContinuationClass(responseHeaders) {
		case "final":
			return pages, "final", nil
		case "pending":
		default:
			return pages, "unobserved", nil
		}
		fk, _ := doc[fkField].(string)
		nk, _ := doc[nkField].(string)
		key := strings.TrimSpace(fk) + "\x00" + strings.TrimSpace(nk)
		if seen[key] {
			return pages, "cursor_stalled", nil
		}
		seen[key] = true
		query[fkParam], query[nkParam] = fk, nk
		headers = map[string]string{"tr_cont": "N"}
	}
	return pages, "page_limit", nil
}

// KIS documents response tr_cont F/M as "more data" and D/E as the last page.
// An empty or other value is unobserved, never proof of completeness.
func kisContinuationFinal(headers http.Header) bool {
	switch kisContinuationClass(headers) {
	case "final":
		return true
	default:
		return false
	}
}

func kisContinuationClass(headers http.Header) string {
	value := ""
	if headers != nil {
		value = strings.ToUpper(strings.TrimSpace(headers.Get("tr_cont")))
	}
	switch value {
	case "D", "E":
		return "final"
	case "F", "M":
		return "pending"
	default:
		return "unobserved"
	}
}

// An empty TTTS3012R output1 is a zero holding only when the output2 summary
// states 외화매입금액1 and 총평가손익금액 as explicit zero.
func kisOverseasEmptyHoldingsExplicit(raw map[string]any) bool {
	if rows, ok := raw["output1"].([]any); !ok || len(rows) > 0 {
		return ok
	}
	summary, ok := raw["output2"].(map[string]any)
	if !ok {
		return false
	}
	for _, field := range []string{"frcr_pchs_amt1", "tot_evlu_pfls_amt"} {
		if v, ok := portfolioRequiredNumber(summary, field); !ok || v != 0 {
			return false
		}
	}
	return true
}

// TTTC8434R output2 tot_loan_amt (총대출금액) must be an explicit zero, matching
// the LS/Kiwoom liability guards; a loan or an unreadable value is partial.
func kisPortfolioLiability(raw map[string]any) string {
	rows, ok := raw["output2"].([]any)
	if !ok || len(rows) != 1 {
		return "liability_unverified:tot_loan_amt"
	}
	row, _ := rows[0].(map[string]any)
	amount, ok := portfolioRequiredNumber(row, "tot_loan_amt")
	if !ok {
		return "liability_unverified:tot_loan_amt"
	}
	if amount != 0 {
		return "liability_present:tot_loan_amt"
	}
	return ""
}

func portfolioLSUSDCash(raw map[string]any) (float64, bool) {
	rows, ok := raw["COSOQ00201OutBlock3"].([]any)
	if !ok {
		return 0, false
	}
	found := false
	var amount float64
	for _, value := range rows {
		row, ok := value.(map[string]any)
		if !ok {
			return 0, false
		}
		currency, ok := row["CrcyCode"].(string)
		if !ok {
			return 0, false
		}
		if currency != "USD" {
			continue
		}
		v, ok := portfolioRequiredNumber(row, "FcurrDps")
		if !ok || found && v != amount {
			return 0, false
		}
		found = true
		amount = v
	}
	return amount, found
}

type portfolioLSError struct {
	diagnostic portfoliomodel.SourceDiagnostic
}

func (e portfolioLSError) Error() string                                        { return "LS portfolio " + e.diagnostic.Reason }
func (e portfolioLSError) PortfolioDiagnostic() portfoliomodel.SourceDiagnostic { return e.diagnostic }

var portfolioLSCodePattern = regexp.MustCompile(`^(?:[0-9]{5}|[A-Z]{3}[0-9]{5})$`)

func portfolioLSDiagnostic(tr string, raw map[string]any, cause error) portfoliomodel.SourceDiagnostic {
	d := portfoliomodel.SourceDiagnostic{Broker: "ls", TR: tr, BusinessStatus: "unavailable", Reason: "source_structure_unverified"}
	if code, ok := raw["rsp_cd"].(string); ok && portfolioLSCodePattern.MatchString(code) {
		d.ResponseCode = code
		d.BusinessStatus = "response_received"
	}
	if cause != nil {
		d.Reason = "broker_read_unavailable"
		d.BusinessStatus = "rejected"
		d.Retryable = errors.Is(cause, context.DeadlineExceeded)
	}
	// The documented unopened-overseas-account allowlist remains empty. A client
	// treating IGW40011 as generic no-data cannot promote it to a proven zero NAV.
	if d.ResponseCode == "IGW40011" {
		d.BusinessStatus = "no_data_unverified"
		d.Reason = "unopened_account_unverified"
	}
	return d
}

func portfolioDomesticHoldings(rows []fiber.Map, observedAt time.Time) []portfoliomodel.Holding {
	out := make([]portfoliomodel.Holding, 0, len(rows))
	for _, row := range rows {
		quantity := portfolioNumber(row["quantity"])
		if quantity == 0 {
			continue
		}
		holding := portfoliomodel.Holding{
			Market: "kr", Symbol: normalizeStockCode(asString(row["stock_code"])), Name: asString(row["stock_name"]), Currency: "KRW",
			Quantity: quantity, AveragePrice: portfolioNumber(row["avg_price"]), CurrentPrice: portfolioNumber(row["current_price"]),
			EvaluationAmount: portfolioNumber(row["eval_amount"]), ProfitLoss: portfolioNumber(row["profit_loss"]),
		}
		if cost, state := portfolioCashValue(row, "projected_sale_cost"); state == portfolioCashActual {
			holding.BrokerProjectedCost = strconv.FormatFloat(cost, 'f', -1, 64)
			holding.BrokerProjectionPrice = strconv.FormatFloat(holding.CurrentPrice, 'f', -1, 64)
			holding.BrokerProjectionQuantity = strconv.FormatFloat(holding.Quantity, 'f', -1, 64)
			holding.BrokerProjectionObservedAt = observedAt.UTC()
			holding.BrokerProjectionMode = asString(row["projected_cost_mode"])
		}
		holding.PurchaseAmount = holding.AveragePrice * holding.Quantity
		portfoliomodel.ApplyUnrealizedPriceReturn(&holding)
		out = append(out, holding)
	}
	return out
}

func portfolioOverseasHoldings(rows []map[string]any) []portfoliomodel.Holding {
	out := make([]portfoliomodel.Holding, 0, len(rows))
	for _, row := range rows {
		quantity := portfolioNumber(firstMapValue(row, "ovrs_cblc_qty", "hldg_qty"))
		if quantity == 0 {
			continue
		}
		holding := portfoliomodel.Holding{
			Market: "us", Symbol: strings.ToUpper(mapString(row, "ovrs_pdno", "pdno")), Name: mapString(row, "ovrs_item_name", "prdt_name"),
			Exchange: mapString(row, "ovrs_excg_cd"), Currency: mapString(row, "tr_crcy_cd"),
			Quantity: quantity, AveragePrice: portfolioNumber(firstMapValue(row, "pchs_avg_pric")), CurrentPrice: portfolioNumber(firstMapValue(row, "now_pric2", "ovrs_now_pric1")),
			EvaluationAmount: portfolioNumber(firstMapValue(row, "ovrs_stck_evlu_amt")), ProfitLoss: portfolioNumber(firstMapValue(row, "frcr_evlu_pfls_amt")),
		}
		holding.PurchaseAmount = holding.AveragePrice * holding.Quantity
		portfoliomodel.ApplyUnrealizedPriceReturn(&holding)
		out = append(out, holding)
	}
	return out
}

func portfolioMappedOverseasHoldings(raw map[string]any, blockKey string, mapRow func(map[string]any) map[string]any) []portfoliomodel.Holding {
	rows := firstArrayObjectsByKeys(raw, blockKey)
	mapped := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		mapped = append(mapped, mapRow(row))
	}
	return portfolioOverseasHoldings(mapped)
}

func portfolioKiwoomOverseasHoldings(raw map[string]any) []portfoliomodel.Holding {
	return portfolioMappedOverseasHoldings(raw, "result_list", func(row map[string]any) map[string]any {
		return map[string]any{
			"ovrs_pdno": mapString(row, "stk_cd"), "ovrs_cblc_qty": mapString(row, "poss_qty", "qty"),
			"pchs_avg_pric": mapString(row, "frgn_stk_book_uv"), "now_pric2": mapString(row, "now_pric"),
			"ovrs_stck_evlu_amt": mapString(row, "evlt_amt"), "frcr_evlu_pfls_amt": mapString(row, "pl_amt"),
			"ovrs_excg_cd": kiwoomExchangeNameCode(mapString(row, "stex_nm")), "tr_crcy_cd": mapString(row, "crnc_code"),
		}
	})
}

func portfolioLSOverseasHoldings(raw map[string]any) []portfoliomodel.Holding {
	return portfolioMappedOverseasHoldings(raw, "COSOQ00201OutBlock4", func(row map[string]any) map[string]any {
		return map[string]any{
			"ovrs_pdno": mapString(row, "ShtnIsuNo"), "ovrs_cblc_qty": mapString(row, "AstkBalQty"),
			"pchs_avg_pric": mapString(row, "FcstckUprc"), "now_pric2": mapString(row, "OvrsScrtsCurpri"),
			"ovrs_stck_evlu_amt": mapString(row, "FcurrEvalAmt"), "frcr_evlu_pfls_amt": mapString(row, "FcurrEvalPnlAmt"),
			"ovrs_excg_cd": lsMarketExchange(mapString(row, "FcurrMktCode")), "tr_crcy_cd": mapString(row, "CrcyCode"),
		}
	})
}

func portfolioTossHolding(row map[string]any, observedAt time.Time) portfoliomodel.Holding {
	rawSymbol := mapString(row, "symbol")
	symbol := normalizeStockCode(rawSymbol)
	market := "us"
	currency := firstNonEmptyString(mapString(asMap(row["marketValue"]), "currency"), mapString(row, "currency"))
	if !isTossUSRow(row) {
		market, currency = "kr", "KRW"
		symbol = normalizeDomesticStockCode(rawSymbol)
	}
	quantity := portfolioNumber(row["quantity"])
	holding := portfoliomodel.Holding{
		Market: market, Symbol: symbol, Name: mapString(row, "name"), Currency: currency,
		Quantity: quantity, AveragePrice: portfolioNumber(row["averagePurchasePrice"]), CurrentPrice: portfolioNumber(row["lastPrice"]),
	}
	// An unknown amount stays 0 here only with the account coverage set to partial (caller).
	holding.EvaluationAmount, _ = overseasAmount(asMap(row["marketValue"]))
	holding.ProfitLoss, _ = overseasAmount(asMap(row["profitLoss"]))
	holding.PurchaseAmount = holding.AveragePrice * holding.Quantity
	marketValue := asMap(row["marketValue"])
	if purchase, ok := portfolioRequiredNumber(marketValue, "purchaseAmount"); ok {
		text := strconv.FormatFloat(purchase, 'f', -1, 64)
		holding.BrokerPurchaseAmount = &text
	}
	// US differences match buy + sell costs (STX 1.64 + 1.30 = 2.94;
	// IBM 1.26 + 1.18 = 2.44). The spec leaves deduction scope undefined,
	// and its KR example has inconsistent fee/tax rates (0.2%/1.88%).
	// Use decomposed liquidation costs for both markets, never this difference.
	portfoliomodel.ApplyUnrealizedPriceReturn(&holding)
	return holding
}

func exactDecimalDifference(gross, net, currency string) (string, bool) {
	grossValue, ok := new(big.Rat).SetString(strings.TrimSpace(gross))
	if !ok {
		return "", false
	}
	netValue, ok := new(big.Rat).SetString(strings.TrimSpace(net))
	if !ok || grossValue.Cmp(netValue) < 0 {
		return "", false
	}
	difference := new(big.Rat).Sub(grossValue, netValue)
	if strings.EqualFold(currency, "KRW") {
		return difference.FloatString(0), true
	}
	return difference.FloatString(2), true
}

// Both masters are core-owned shared snapshots. Search seeds and feed subscription
// membership are not classification evidence. Enrich only after both markets have
// been collected, so every broker's overseas holdings reach the same adapter.
// AU-W-COST-F3: both masters come from the shared mtime caches (catalog_stores.go);
// only a list that matches the current file counts, as with a direct read.
func enrichPortfolioHoldings(dataRoot string, holdings []portfoliomodel.Holding) {
	stores := sharedCatalogStores(dataRoot)
	domestic, krErr := stores.kr.loadCurrent()
	kr := make(map[string]Symbol, len(domestic))
	for _, row := range domestic {
		code := normalizeStockCode(row.Code)
		if _, duplicate := kr[code]; duplicate {
			row = Symbol{} // conflicting/duplicate master identity is not evidence
		}
		kr[code] = row
	}
	usRows := stores.us.loadCurrent()
	us := make(map[string]usSymbol, len(usRows))
	for _, row := range usRows {
		code := row.Symbol
		if _, duplicate := us[code]; duplicate {
			row = usSymbol{}
		}
		us[code] = row
	}
	for index := range holdings {
		h := &holdings[index]
		h.ListingBoard, h.InstrumentType = "", ""
		h.ClassificationReason = "instrument_master_unavailable"
		switch h.Market {
		case "kr":
			if krErr != nil || len(domestic) == 0 {
				continue
			}
			row, found := kr[normalizeStockCode(h.Symbol)]
			if !found {
				h.ClassificationReason = "instrument_master_missing"
				continue
			}
			h.ListingBoard, h.InstrumentType = normalizePortfolioCatalogSymbol(row)
		case "us":
			if len(usRows) == 0 {
				continue
			}
			row, found := us[strings.ToUpper(strings.TrimSpace(h.Symbol))]
			if !found {
				h.ClassificationReason = "instrument_master_missing"
				continue
			}
			// KIS US master security_type: 2=stock, 3=ETP; an ETP's [22]
			// classification 001/005 = ETF, 002/006 = ETN (KIS
			// stocks_info/overseas_stock_code.py). ETC, Others, and any other
			// value stay unknown, never default to stock or ETF.
			switch {
			case row.SecurityType == "2":
				h.InstrumentType = "stock"
			case row.SecurityType == "3" && (row.Classification == "001" || row.Classification == "005"):
				h.InstrumentType = "ETF"
			case row.SecurityType == "3" && (row.Classification == "002" || row.Classification == "006"):
				h.InstrumentType = "ETN"
			}
		}
		h.ClassificationReason = "instrument_master_ambiguous"
		if h.InstrumentType != "" {
			h.ClassificationReason = ""
		}
	}
}

func normalizePortfolioCatalogSymbol(symbol Symbol) (string, string) {
	board := strings.ToUpper(strings.TrimSpace(symbol.Market))
	if board != "KOSPI" && board != "KOSDAQ" {
		return "", ""
	}
	switch {
	case symbol.ETFGubun == "1" && symbol.SecurityGroup == "08":
		return board, "ETF"
	case symbol.ETFGubun == "2" && symbol.SecurityGroup == "15":
		return board, "ETN"
	// The current KIS master keeps ST with a blank ETP field for stocks;
	// older LS-compatible snapshots encode the same class as 01/0.
	case symbol.ETFGubun == "0" && symbol.SecurityGroup == "01",
		symbol.SecurityGroup == "ST" && (symbol.ETFGubun == " " || symbol.ETFGubun == "0"):
		return board, "stock"
	default:
		return board, ""
	}
}

func portfolioNumber(value any) float64 {
	return convutil.LooseNumber(value)
}

func portfolioRequiredNumber(row map[string]any, keys ...string) (float64, bool) {
	for _, key := range keys {
		value, exists := row[key]
		if !exists {
			continue
		}
		raw := strings.ReplaceAll(strings.TrimSpace(fmt.Sprintf("%v", value)), ",", "")
		if raw == "" || raw == "<nil>" {
			return 0, false
		}
		parsed, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

// portfolioRequiredNumberGate is portfolioRequiredNumber for one key, naming
// why a value is not a number: number_missing, number_blank or number_parse.
func portfolioRequiredNumberGate(row map[string]any, key string) (float64, string) {
	value, exists := row[key]
	if !exists {
		return 0, "number_missing:" + key
	}
	if value == nil {
		return 0, "number_null:" + key
	}
	if text, ok := value.(string); ok && strings.ReplaceAll(strings.TrimSpace(text), ",", "") == "" {
		return 0, "number_blank:" + key
	}
	parsed, ok := portfolioRequiredNumber(row, key)
	if !ok {
		return 0, "number_parse:" + key
	}
	return parsed, ""
}

func firstMapValue(row map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := row[key]; ok {
			return value
		}
	}
	return nil
}

var _ portfoliomodel.Source = gatewayPortfolioSource{}

func (source gatewayPortfolioSource) observedNow() time.Time {
	if source.now != nil {
		return source.now().UTC()
	}
	return time.Now().UTC()
}
func portfolioHyphenDate(raw string) string {
	if t, e := time.Parse("20060102", raw); e == nil {
		return t.Format("2006-01-02")
	}
	return ""
}
func portfolioNativeCashBasis(broker, currency string) string {
	switch broker {
	case "kis":
		if currency == "KRW" {
			return "kis_prvs_rcdl_excc_amt"
		}
		return "kis_frcr_dncl_amt_2"
	case "kiwoom":
		if currency == "KRW" {
			return "kiwoom_krw_d2"
		}
		return "kiwoom_usd_d0"
	case "ls":
		if currency == "KRW" {
			return "ls_krw_d2"
		}
		return "ls_fcurr_dps"
	case "toss":
		if currency == "KRW" {
			return "toss_krw_buying_power"
		}
		return "toss_usd_buying_power"
	default:
		return "cash_unavailable"
	}
}
func setPortfolioHoldingsCoverage(a *portfoliomodel.Account, currency string, complete bool) {
	for i := range a.NativeCoverage {
		if a.NativeCoverage[i].Currency == currency {
			a.NativeCoverage[i].HoldingsStatus = "partial"
			if complete {
				a.NativeCoverage[i].HoldingsStatus = "complete"
			} else {
				a.ValuationStatus = "partial"
			}
		}
	}
}
func setPortfolioCashBasis(a *portfoliomodel.Account, currency, basis string) {
	for i := range a.NativeCoverage {
		if a.NativeCoverage[i].Currency == currency {
			a.NativeCoverage[i].CashBasis = basis
		}
	}
}
func finalizePortfolioNativeCoverage(a *portfoliomodel.Account) {
	for i := range a.NativeCoverage {
		c := &a.NativeCoverage[i]
		for _, cash := range a.Cash {
			if cash.Currency == c.Currency && !math.IsNaN(cash.Amount) && !math.IsInf(cash.Amount, 0) {
				c.CashStatus = "complete"
			}
		}
		if c.HoldingsStatus != "complete" || c.CashStatus != "complete" {
			a.ValuationStatus = "partial"
		}
	}
}

// portfolioHoldingRowsValid also requires the valuation numbers of each held row:
// an unknown price or evaluation must not enter the NAV as 0.
func portfolioHoldingRowsValid(raw map[string]any, key, quantityKey string, valuationKeys ...string) bool {
	rows, ok := raw[key].([]any)
	if !ok {
		return false
	}
	for _, v := range rows {
		row, ok := v.(map[string]any)
		if !ok {
			return false
		}
		q, ok := portfolioRequiredNumber(row, quantityKey)
		if !ok || q < 0 {
			return false
		}
		for _, valuationKey := range valuationKeys {
			if _, ok := portfolioRequiredNumber(row, valuationKey); q > 0 && !ok {
				return false
			}
		}
	}
	return true
}
func portfolioKISKRWCash(raw map[string]any) (float64, portfolioCashState) {
	rows, ok := raw["output2"].([]any)
	if !ok || len(rows) != 1 {
		return 0, portfolioCashMissing
	}
	row, ok := rows[0].(map[string]any)
	if !ok {
		return 0, portfolioCashInvalid
	}
	// KIS 주식잔고조회 B80/G80: D+2 예수금. G92 defines total valuation
	// as securities valuation + D+2 cash; D+0 dnca_tot_amt is display-only.
	return portfolioCashValue(row, "prvs_rcdl_excc_amt")
}

// The existing normalizer is intentionally permissive for historical display.
// Its zero/date fallbacks cannot prove a complete cash-flow adjustment interval.
func portfolioKiwoomFlowCoverageValid(raw map[string]any) bool {
	rows, ok := raw["trst_ovrl_trde_prps_array"].([]any)
	if !ok {
		return false
	}
	seen := map[string]map[string]any{}
	for _, value := range rows {
		row, ok := value.(map[string]any)
		if !ok {
			return false
		}
		occurrence, ok := row["trde_ocr_tp"].(string)
		if !ok || strings.TrimSpace(occurrence) == "" {
			return false
		}
		description := mapFirstString(row, "rmrk_nm", "trde_kind_nm")
		io := mapFirstString(row, "io_tp_nm")
		kind := kiwoomTransactionKind(description, io, occurrence)
		if occurrence == "1" && kind == "other" {
			return false
		}
		if kiwoomExternalCashFlowDirection(kind, description, io, occurrence) == "" {
			continue
		}
		date, dateOK := row["trde_dt"].(string)
		clock, clockOK := row["proc_tm"].(string)
		compact := strings.ReplaceAll(clock, ":", "")
		if !dateOK || !clockOK || len(compact) != 6 || kiwoomLedgerTime(date, clock).IsZero() {
			return false
		}
		currency, currencyOK := row["crnc_cd"].(string)
		if !currencyOK || (currency != "KRW" && currency != "USD") {
			return false
		}
		if _, ok := portfolioRequiredNumber(row, "exct_amt"); !ok {
			return false
		}
		id, ok := row["trde_no"].(string)
		if !ok || id == "" {
			return false
		}
		key := date + "\x00" + id
		// Repeated rows would double count a transfer even if the source repeated
		// byte-identical content across continuation pages. Do not guess its intent.
		if _, duplicate := seen[key]; duplicate {
			return false
		}
		seen[key] = row
	}
	return true
}

// kisOverseasUSDCash reads CTRP6504R (frcr_dncl_amt_2); only when that response
// is well formed but has no USD row does it fall back to TTTC2101R
// (frcr_dncl_amt1), exactly like the portfolio reader.
func kisOverseasUSDCash(c *fiber.Ctx, d *Deps, account, product string, basis *string) (float64, bool) {
	ctx := portfolioReadKISContext(c.Context())
	raw, _, err := d.KIS.CallWithHeaders(ctx, user(c), "prod", http.MethodGet,
		"/uapi/overseas-stock/v1/trading/inquire-present-balance", "CTRP6504R",
		map[string]string{"CANO": account, "ACNT_PRDT_CD": product, "WCRC_FRCR_DVSN_CD": "02",
			"NATN_CD": "000", "TR_MKET_CD": "00", "INQR_DVSN_CD": "00"}, nil, nil)
	if err != nil {
		return 0, false
	}
	var present map[string]any
	if json.Unmarshal(raw, &present) != nil {
		return 0, false
	}
	amount, gate := portfolioKISUSDCashGate(present)
	if gate == "" {
		return amount, amount >= 0
	}
	if gate != kisPresentUSDRowAbsent {
		return 0, false
	}
	amount, gate = gatewayPortfolioSource{provider: "kis", deps: d}.kisForeignMarginUSDCash(c.Context(), user(c), account, product)
	if gate != "" {
		return 0, false
	}
	*basis = overseasCashBasisKISMargin
	return amount, amount >= 0
}
