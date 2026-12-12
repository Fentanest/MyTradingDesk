package handlers

// Default read-only ReconcilePageSource (PLAN.md §3, runner). It reuses the
// existing KIS/Kiwoom domestic page readers: one physical call per page, no
// hidden retry, every page kept as native bytes and preserved through
// reconcile.PreservePage. Providers/markets without a verified reader return an
// explicit incomplete result, so their operations stay unresolved and the
// previous facts are preserved; nothing is guessed from an absence.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type brokerReconcileSource struct {
	d   *Deps
	svc *OrderReconcileService
}

func NewBrokerReconcileSource(d *Deps, svc *OrderReconcileService) ReconcilePageSource {
	return &brokerReconcileSource{d: d, svc: svc}
}

type reconcileTarget struct{ symbol, date string }

const reconcileMaxPages = 20
const reconcileTossMaxPages = 100

var errReconcileMismatch = errors.New("reconcile account mismatch")

// reconcileTargets lists the unresolved/operator-closed (symbol, date) pairs of
// one account scope and whether any broker-resident stop operation is among them.
func (b *brokerReconcileSource) reconcileTargets(provider, profile, accountRef, market string) ([]reconcileTarget, bool) {
	set := map[reconcileTarget]bool{}
	stop := false
	b.svc.mu.Lock()
	for _, op := range b.svc.operationsInScope(provider, profile, accountRef, market) {
		st := op.ReconcileStatus()
		if st != reconcileStatusUnresolved && st != reconcileStatusOperatorClosed {
			continue
		}
		date := op.TradingDate
		if date == "" {
			if market == "us" {
				date = usTradeDate()
			} else {
				date = time.Now().In(kstZone).Format("20060102")
			}
		}
		if op.Operation == reconcileOperationStopNew || op.Operation == reconcileOperationStopCancel {
			stop = true
		}
		set[reconcileTarget{op.Symbol, date}] = true
	}
	b.svc.mu.Unlock()
	ordered := make([]reconcileTarget, 0, len(set))
	for t := range set {
		ordered = append(ordered, t)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].symbol+ordered[i].date < ordered[j].symbol+ordered[j].date })
	return ordered, stop
}

func uniqueReconcileDates(targets []reconcileTarget) []string {
	set := map[string]bool{}
	for _, t := range targets {
		set[t.date] = true
	}
	dates := make([]string, 0, len(set))
	for d := range set {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	return dates
}

type reconcileCollector struct {
	contract reconcile.Contract
	out      *ReconcileFetchResult
	seen     map[string]bool
}

// add preserves native pages of ONE query stream. A repeated page inside the
// same stream is a stalled cursor; identical pages of different streams
// (exchanges, markets, statuses) are legitimate.
func (c *reconcileCollector) add(stream, profileName string, native [][]byte) error {
	for _, raw := range native {
		key := stream + "\x00" + orderguard.Digest(raw)
		if c.seen[key] {
			return errors.New("reconcile query repeated a page")
		}
		c.seen[key] = true
		page, err := reconcile.PreservePage(c.contract, profileName, raw)
		if err != nil {
			return err
		}
		c.out.Pages = append(c.out.Pages, page)
	}
	return nil
}

func (b *brokerReconcileSource) Fetch(ctx context.Context, provider, profile, accountRef, market string) (ReconcileFetchResult, error) {
	unsupported := ReconcileFetchResult{ErrorLabel: "이 증권사 내역 조회 준비 중"}
	if profile != "prod" || b.d == nil || b.svc == nil || accountRef == "" {
		return unsupported, errors.New("reconcile reader unsupported for this provider/market")
	}
	if provider == "kiwoom" && market == "us" {
		// ust21150 row key is unverified (result_list vs result_lsit) and the
		// original order number is unavailable: never guess, never call upstream.
		return ReconcileFetchResult{Scope: provider + "|" + profile + "|" + accountRef + "|" + market, ErrorLabel: "키움 미국 주문이력 명세 미확정"},
			errors.New("reconcile_row_key_unverified: kiwoom_us_history ust21150")
	}
	switch provider + "|" + market {
	case "kis|kr", "kiwoom|kr", "kis|us", "ls|kr", "ls|us", "toss|kr", "toss|us":
	default:
		return unsupported, errors.New("reconcile reader unsupported for this provider/market")
	}
	contract, err := loadReconcileContract()
	if err != nil {
		return ReconcileFetchResult{ErrorLabel: "대사 계약 확인 실패"}, err
	}
	out := ReconcileFetchResult{Scope: provider + "|" + profile + "|" + accountRef + "|" + market}
	col := &reconcileCollector{contract: contract, out: &out, seen: map[string]bool{}}
	fail := func(err error) (ReconcileFetchResult, error) {
		if errors.Is(err, errReconcileMismatch) {
			out.ErrorLabel = "계좌 확인 실패"
		} else {
			out.ErrorLabel = "내역 확인 실패"
		}
		out.Complete = false
		return out, err
	}
	switch provider {
	case "kis", "kiwoom":
		err = b.fetchKISKiwoom(ctx, col, provider, profile, accountRef, market)
	case "ls":
		err = b.fetchLS(ctx, col, profile, accountRef, market)
	case "toss":
		err = b.fetchToss(ctx, col, profile, accountRef, market)
	}
	if err != nil {
		return fail(err)
	}
	out.Complete = len(out.Pages) > 0
	return out, nil
}

func (b *brokerReconcileSource) fetchKISKiwoom(ctx context.Context, col *reconcileCollector, provider, profile, accountRef, market string) error {
	if b.d.Auth == nil || b.d.Auth.Config() == nil {
		return errors.New("reconcile reader unsupported for this provider/market")
	}
	account, product := "", ""
	if provider == "kis" {
		account, product = acctNumbers(b.d.Auth.Config(), "prod")
	} else {
		account, product = b.d.Auth.Config().KiwoomProdAccount, b.d.Auth.Config().KiwoomProductCode
		if product == "" {
			product = "01"
		}
	}
	if account == "" || (accountRef != b.svc.AccountRef(provider, profile, account+"|"+product) &&
		accountRef != b.svc.AccountRef(provider, profile, account) &&
		accountRef != b.d.reconcileAccountRef(provider, profile)) {
		return errReconcileMismatch
	}
	ordered, _ := b.reconcileTargets(provider, profile, accountRef, market)
	kisCtx := authpkg.WithKISOrigin(ctx, "execution")
	if market == "us" {
		return b.fetchKISUS(kisCtx, col, account, product, ordered)
	}
	for _, t := range ordered {
		scope := stopScope{User: "reconcile", Job: "reconcile", Provider: provider, Profile: profile, Account: account, Symbol: t.symbol, TradingDate: t.date}
		base := t.symbol + "|" + t.date
		var err error
		if provider == "kis" {
			var pending, history [][]byte
			if pending, err = kisStopPages(kisCtx, b.d, scope, false, ""); err == nil {
				err = col.add("kis_kr_possible|"+base, "kis_kr_possible", pending)
			}
			for _, venue := range []string{"KRX", "NXT"} {
				if err != nil {
					break
				}
				if history, err = kisStopPages(kisCtx, b.d, scope, true, venue); err == nil {
					err = col.add("kis_kr_history|"+base+"|"+venue, "kis_kr_history", history)
				}
			}
		} else {
			var pending, history [][]byte
			if pending, err = kiwoomStopPages(ctx, b.d, scope, false, ""); err == nil {
				err = col.add("kiwoom_kr_pending|"+base, "kiwoom_kr_pending", pending)
			}
			for _, venue := range []string{"KRX", "NXT"} {
				if err != nil {
					break
				}
				if history, err = kiwoomStopPages(ctx, b.d, scope, true, venue); err == nil {
					err = col.add("kiwoom_kr_history|"+base+"|"+venue, "kiwoom_kr_history", history)
				}
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// KIS US: pending (TTTS3018R, all US markets) once, history (TTTS3035R, all
// symbols/exchanges) once per distinct date. Both are whole-account listings.
func (b *brokerReconcileSource) fetchKISUS(ctx context.Context, col *reconcileCollector, account, product string, ordered []reconcileTarget) error {
	if b.d.KIS == nil {
		return errors.New("KIS overseas reader unavailable")
	}
	if len(ordered) == 0 {
		return nil
	}
	run := func(path, tr string, params map[string]string) ([][]byte, error) {
		pages, end, err := kisAccountPages(ctx, b.d, "reconcile", "prod", path, tr, params,
			"CTX_AREA_FK200", "CTX_AREA_NK200", "ctx_area_fk200", "ctx_area_nk200")
		raw := make([][]byte, 0, len(pages))
		for _, p := range pages {
			raw = append(raw, p.raw)
		}
		if err != nil {
			return raw, err
		}
		if end != "final" {
			return raw, errors.New("KIS overseas query incomplete: " + end)
		}
		return raw, nil
	}
	pending, err := run("/uapi/overseas-stock/v1/trading/inquire-nccs", "TTTS3018R", map[string]string{
		"CANO": account, "ACNT_PRDT_CD": product, "OVRS_EXCG_CD": "NASD", "SORT_SQN": "DS",
		"CTX_AREA_FK200": "", "CTX_AREA_NK200": "",
	})
	if err != nil {
		return err
	}
	if err := col.add("kis_us_pending", "kis_us_pending", pending); err != nil {
		return err
	}
	for _, date := range uniqueReconcileDates(ordered) {
		history, err := run("/uapi/overseas-stock/v1/trading/inquire-ccnl", "TTTS3035R", map[string]string{
			"CANO": account, "ACNT_PRDT_CD": product, "PDNO": "%", "ORD_STRT_DT": date, "ORD_END_DT": date,
			"SLL_BUY_DVSN": "00", "CCLD_NCCS_DVSN": "00", "OVRS_EXCG_CD": "%", "SORT_SQN": "DS",
			"ORD_DT": "", "ORD_GNO_BRNO": "", "ODNO": "", "CTX_AREA_FK200": "", "CTX_AREA_NK200": "",
		})
		if err != nil {
			return err
		}
		if err := col.add("kis_us_history|"+date, "kis_us_history", history); err != nil {
			return err
		}
	}
	return nil
}

// lsPages follows LS continuation with exactly one physical attempt per page.
// Only tr_cont N completes; Y needs a new transport key; anything else is
// unobserved and fail-closed. emptyOK may accept the documented empty first page.
func (b *brokerReconcileSource) lsPages(ctx context.Context, profile, tr string, body func(cursor, key string) map[string]any,
	emptyOK func(parsed map[string]any) bool, next func(parsed map[string]any) string) ([][]byte, error) {
	var pages [][]byte
	seen := map[string]bool{}
	key, cursor := "", ""
	for len(pages) < reconcileMaxPages {
		payload, parsed, err := b.d.LS.CallWithContinuationSingleAttempt(ctx, profile, "/stock/accno", tr, body(cursor, key), key)
		if ctx.Err() != nil {
			return pages, ctx.Err()
		}
		emptyFirst := len(pages) == 0 && key == "" && parsed != nil && emptyOK != nil && emptyOK(parsed)
		if err != nil && !emptyFirst {
			return pages, err
		}
		if len(payload) == 0 || parsed == nil {
			return pages, errors.New("LS page unavailable")
		}
		pages = append(pages, payload)
		if emptyFirst {
			// Documented empty first page (e.g. t0425 with no blocks and no tr_cont header).
			return pages, nil
		}
		transport := asMap(parsed["_ls_transport"])
		switch strings.TrimSpace(asString(transport["tr_cont"])) {
		case "N":
			return pages, nil
		case "Y":
			newKey := strings.TrimSpace(asString(transport["tr_cont_key"]))
			newCursor := ""
			if next != nil {
				newCursor = next(parsed)
			}
			if newKey == "" || seen["key:"+newKey] || (next != nil && (newCursor == "" || seen["cursor:"+newCursor])) {
				return pages, errors.New("LS continuation stalled")
			}
			seen["key:"+newKey] = true
			if next != nil {
				seen["cursor:"+newCursor] = true
			}
			key, cursor = newKey, newCursor
		default:
			return pages, errors.New("LS continuation unobserved")
		}
	}
	return pages, errors.New("LS page limit")
}

func (b *brokerReconcileSource) fetchLS(ctx context.Context, col *reconcileCollector, profile, accountRef, market string) error {
	if b.d.LS == nil || !b.d.LS.Available(profile) || b.d.Auth == nil || b.d.Auth.Config() == nil {
		return errors.New("LS reader unavailable")
	}
	account, _, err := b.d.Auth.Config().LSAccountFor(profile)
	if err != nil || account == "" || (accountRef != b.svc.AccountRef("ls", profile, account) &&
		accountRef != b.d.reconcileAccountRef("ls", profile)) {
		return errReconcileMismatch
	}
	ordered, _ := b.reconcileTargets("ls", profile, accountRef, market)
	if market == "us" {
		for _, date := range uniqueReconcileDates(ordered) {
			for _, mkt := range []string{"82", "81"} {
				pages, err := b.lsPages(ctx, profile, "COSAQ00102", func(string, string) map[string]any {
					return map[string]any{"COSAQ00102InBlock1": map[string]any{"RecCnt": 1, "QryTpCode": "1", "BkseqTpCode": "1",
						"OrdMktCode": mkt, "BnsTpCode": "0", "IsuNo": "", "SrtOrdNo": 999999999, "OrdDt": date,
						"ExecYn": "0", "CrcyCode": "000", "ThdayBnsAppYn": "0", "LoanBalHldYn": "0"}}
				}, func(p map[string]any) bool {
					rows, ok := p["COSAQ00102OutBlock3"].([]any)
					return ok && len(rows) == 0 && asString(p["rsp_cd"]) == "02679" &&
						strings.TrimSpace(asString(asMap(p["_ls_transport"])["tr_cont"])) == "N"
				}, nil)
				if err != nil {
					return err
				}
				if err := col.add("ls_us_history|"+date+"|"+mkt, "ls_us_history", pages); err != nil {
					return err
				}
			}
		}
		return nil
	}
	today := time.Now().In(kstZone).Format("20060102")
	for _, t := range ordered {
		hist, err := b.lsPages(ctx, profile, "CSPAQ13700", func(string, string) map[string]any {
			return map[string]any{"CSPAQ13700InBlock1": map[string]any{"OrdMktCode": "00", "BnsTpCode": "0",
				"IsuNo": "A" + normalizeDomesticStockCode(t.symbol), "ExecYn": "0", "OrdDt": t.date,
				"SrtOrdNo2": 0, "BkseqTpCode": "0", "OrdPtnCode": "00"}}
		}, func(p map[string]any) bool {
			rows, ok := p["CSPAQ13700OutBlock3"].([]any)
			return ok && len(rows) == 0 && asString(p["rsp_cd"]) == "00200" &&
				strings.TrimSpace(asString(asMap(p["_ls_transport"])["tr_cont"])) == "N"
		}, nil)
		if err != nil {
			return err
		}
		if err := col.add("ls_kr_history|"+t.symbol+"|"+t.date, "ls_kr_history", hist); err != nil {
			return err
		}
		if t.date != today {
			continue
		}
		input := map[string]any{"expcode": normalizeDomesticStockCode(t.symbol), "chegb": "0", "medosu": "0", "sortgb": "1", "cts_ordno": ""}
		empty := false
		pend, err := b.lsPages(ctx, profile, "t0425", func(cursor, _ string) map[string]any {
			in := map[string]any{}
			for k, v := range input {
				in[k] = v
			}
			in["cts_ordno"] = cursor
			return map[string]any{"t0425InBlock": in}
		}, func(p map[string]any) bool {
			empty = lsEmptyOrderBook(p, "t0425")
			return empty
		}, func(p map[string]any) string {
			return strings.TrimSpace(asString(asMap(p["t0425OutBlock"])["cts_ordno"]))
		})
		if err != nil {
			return err
		}
		if empty {
			continue
		}
		if err := col.add("ls_kr_pending|"+t.symbol+"|"+t.date, "ls_kr_pending", pend); err != nil {
			return err
		}
	}
	return nil
}

// tossPages follows result.hasNext/nextCursor with one physical call per page.
// requireFlag demands an explicit bool hasNext (CLOSED and conditional lists).
func (b *brokerReconcileSource) tossPages(ctx context.Context, profile, path string, query url.Values, requireFlag bool) ([][]byte, error) {
	var pages [][]byte
	seen := map[string]bool{}
	for len(pages) < reconcileTossMaxPages {
		raw, parsed, err := b.d.Toss.Call(ctx, profile, http.MethodGet, path+"?"+query.Encode(), nil, true)
		if err != nil {
			return pages, err
		}
		if len(raw) == 0 || parsed == nil {
			return pages, errors.New("Toss page unavailable")
		}
		pages = append(pages, raw)
		result := asMap(parsed["result"])
		more, ok := result["hasNext"].(bool)
		if !ok && requireFlag {
			return pages, errors.New("Toss completion flag missing")
		}
		if !more {
			return pages, nil
		}
		next := strings.TrimSpace(asString(result["nextCursor"]))
		if next == "" || seen[next] {
			return pages, errors.New("Toss continuation stalled")
		}
		seen[next] = true
		query.Set("cursor", next)
	}
	return pages, errors.New("Toss page limit")
}

func (b *brokerReconcileSource) fetchToss(ctx context.Context, col *reconcileCollector, profile, accountRef, market string) error {
	if b.d.Toss == nil || !b.d.Toss.Available(profile) || accountRef != b.d.reconcileAccountRef("toss", profile) {
		return errReconcileMismatch
	}
	ordered, stop := b.reconcileTargets("toss", profile, accountRef, market)
	if len(ordered) == 0 {
		return nil
	}
	collect := func(stream, profileName, path string, query url.Values, requireFlag bool) error {
		pages, err := b.tossPages(ctx, profile, path, query, requireFlag)
		if err != nil {
			return err
		}
		return col.add(stream, profileName, pages)
	}
	if err := collect("toss_open", "toss_orders", "/api/v1/orders", url.Values{"status": {"OPEN"}, "limit": {"100"}}, false); err != nil {
		return err
	}
	for _, date := range uniqueReconcileDates(ordered) {
		var from, to string
		if market == "us" {
			first, err := time.ParseInLocation("20060102", date, ussession.Location())
			if err != nil {
				return err
			}
			from = first.In(kstZone).Format("2006-01-02")
			to = first.AddDate(0, 0, 1).Add(-time.Nanosecond).In(kstZone).Format("2006-01-02")
		} else {
			day, err := time.ParseInLocation("20060102", date, kstZone)
			if err != nil {
				return err
			}
			from = day.Format("2006-01-02")
			to = from
		}
		q := url.Values{"status": {"CLOSED"}, "limit": {"100"}, "from": {from}, "to": {to}}
		if err := collect("toss_closed|"+date, "toss_orders", "/api/v1/orders", q, true); err != nil {
			return err
		}
	}
	if stop {
		for _, status := range []string{"OPEN", "CLOSED"} {
			q := url.Values{"status": {status}, "limit": {"100"}}
			if err := collect("toss_conditional|"+status, "toss_conditional", "/api/v1/conditional-orders", q, true); err != nil {
				return err
			}
		}
	}
	return nil
}
