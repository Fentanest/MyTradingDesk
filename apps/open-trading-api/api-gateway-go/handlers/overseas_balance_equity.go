package handlers

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

// WTS #145: every broker's /api/overseas-stock/account/inquire-balance output2
// carries the same confirmed-equity contract:
//
//	tot_evlu_amt    USD holdings valuation (nil unless every row/page is confirmed)
//	cash_amount     USD cash (nil unless the broker explicitly stated it)
//	total_eval      tot_evlu_amt + cash_amount (nil unless both are confirmed)
//	valuation_status "complete" only when total_eval is confirmed, else "partial"
//	cash_state      "actual" only for an explicit USD cash, else "unavailable"
//	cash_basis      official source id of the cash figure
//	cached_at       EARLIEST broker observation time (RFC3339Nano, UTC)
//
// An unconfirmed side is never guessed or replaced with a buying-power sum; the
// holdings list (output1) is still returned so sells/protection keep working.
const (
	overseasCashBasisKIS       = "kis_frcr_dncl_amt_2"
	overseasCashBasisKISMargin = "kis_frcr_dncl_amt1"
	overseasCashBasisKiwoom    = "kiwoom_usd_d0_fx_entr"
	overseasCashBasisLS        = "ls_cosoq00201_fcurr_dps"
	overseasCashBasisToss      = "toss_usd_buying_power"
)

func overseasConfirmedAmount(p *float64) bool {
	return p != nil && !math.IsNaN(*p) && !math.IsInf(*p, 0) && *p >= 0
}

// overseasEquityFields writes the shared output2 equity contract. A nil or
// invalid (negative, NaN, Inf) side leaves its field nil and the status partial.
func overseasEquityFields(summary map[string]any, evalTotal, cash *float64, basis string, observed time.Time) {
	evalOK, cashOK := overseasConfirmedAmount(evalTotal), overseasConfirmedAmount(cash)
	summary["tot_evlu_amt"], summary["cash_amount"], summary["total_eval"] = nil, nil, nil
	summary["valuation_status"], summary["cash_state"] = "partial", "unavailable"
	summary["cash_basis"] = basis
	if observed.IsZero() {
		observed = time.Now()
	}
	summary["cached_at"] = observed.UTC().Format(time.RFC3339Nano)
	if evalOK {
		summary["tot_evlu_amt"] = *evalTotal
	}
	if cashOK {
		summary["cash_amount"], summary["cash_state"] = *cash, "actual"
	}
	if evalOK && cashOK {
		summary["total_eval"], summary["valuation_status"] = *evalTotal+*cash, "complete"
	}
}

// kisOverseasBalance serves KIS /inquire-balance. The confirmed-equity path is
// used only for the real account, USD, OVRS_EXCG_CD=NASD (official TTTS3012R:
// NASD = whole US market) and no manual cursor. Anything else is the original
// single-page passthrough with the output2 equity left explicitly unconfirmed.
func kisOverseasBalance(c *fiber.Ctx, d *Deps) error {
	params := map[string]string{}
	for _, item := range []struct {
		key      string
		resolver ParamResolver
	}{
		{"CANO", ConfiguredAccountParam("CANO", "cano")},
		{"ACNT_PRDT_CD", ConfiguredProductParam("ACNT_PRDT_CD", "acnt_prdt_cd")},
		{"OVRS_EXCG_CD", RequiredQueryParam("OVRS_EXCG_CD", "ovrs_excg_cd")},
		{"TR_CRCY_CD", RequiredQueryParam("TR_CRCY_CD", "tr_crcy_cd")},
		{"CTX_AREA_FK200", AnyQueryParam("", "CTX_AREA_FK200", "FK200")},
		{"CTX_AREA_NK200", AnyQueryParam("", "CTX_AREA_NK200", "NK200")},
	} {
		value, err := item.resolver(c, d)
		if err != nil {
			return errJSON(c, fiber.StatusBadRequest, err.Error())
		}
		params[item.key] = value
	}
	tradeMode := executionTradeMode(c, d)
	cfgAccount, cfgProduct := "", ""
	if cfg := d.Auth.Config(); cfg != nil {
		cfgAccount, cfgProduct = acctNumbers(cfg, "prod")
	}
	confirmable := tradeMode == "prod" && strings.EqualFold(params["TR_CRCY_CD"], "USD") &&
		strings.EqualFold(params["OVRS_EXCG_CD"], "NASD") &&
		strings.TrimSpace(params["CTX_AREA_FK200"]) == "" && strings.TrimSpace(params["CTX_AREA_NK200"]) == "" &&
		cfgAccount != "" && params["CANO"] == cfgAccount && params["ACNT_PRDT_CD"] == cfgProduct
	if !confirmable {
		return kisOverseasBalancePassthrough(c, d, params)
	}

	ctx := portfolioReadKISContext(c.Context())
	observed := time.Now() // taken before the first TR: the earliest observation time
	pages, end, err := kisAccountPages(ctx, d, user(c), "prod", "/uapi/overseas-stock/v1/trading/inquire-balance", "TTTS3012R", params,
		"CTX_AREA_FK200", "CTX_AREA_NK200", "ctx_area_fk200", "ctx_area_nk200")
	if err != nil || len(pages) == 0 {
		message := "TTTS3012R no page"
		if err != nil {
			message = err.Error()
		}
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{"status": "error", "tr_id": "TTTS3012R", "message": message})
	}

	rows := make([]any, 0)
	evalSum, evalValid := 0.0, end == "final"
	for _, page := range pages {
		items, ok := page.doc["output1"].([]any)
		if !ok {
			evalValid = false
			continue
		}
		for _, item := range items {
			rows = append(rows, item)
			row := asMap(item)
			amount, amountOK := portfolioRequiredNumber(row, "ovrs_stck_evlu_amt")
			currency := strings.TrimSpace(asString(row["tr_crcy_cd"]))
			if row == nil || !amountOK || amount < 0 || (currency != "" && !strings.EqualFold(currency, "USD")) {
				evalValid = false
				continue
			}
			evalSum += amount
		}
	}
	last := pages[len(pages)-1].doc
	if len(rows) == 0 && !kisOverseasEmptyHoldingsExplicit(last) {
		evalValid = false
	}
	var evalTotal, cash *float64
	if evalValid {
		evalTotal = &evalSum
	}
	basis := overseasCashBasisKIS
	if amount, ok := kisOverseasUSDCash(c, d, params["CANO"], params["ACNT_PRDT_CD"], &basis); ok {
		cash = &amount
	}

	out := map[string]any{}
	for key, value := range pages[0].doc {
		out[key] = value
	}
	out["output1"] = rows
	if end == "final" {
		out["ctx_area_fk200"] = ""
		out["ctx_area_nk200"] = ""
	} else {
		out["ctx_area_fk200"] = last["ctx_area_fk200"]
		out["ctx_area_nk200"] = last["ctx_area_nk200"]
	}
	summary := map[string]any{}
	for key, value := range asMap(pages[0].doc["output2"]) {
		summary[key] = value
	}
	overseasEquityFields(summary, evalTotal, cash, basis, observed)
	out["output2"] = summary
	return c.JSON(out)
}

const kiwoomOverseasMaxPages = 10

// kiwoomOverseasHoldings walks ust21070 (stex_tp "" = every US exchange) over
// the official continuation and returns every row, the first page (account
// summary), the confirmed USD valuation sum (nil unless the walk completed and
// every row is a valid non-negative USD amount) and the first response time.
// Only a first-page failure is an error; a later failure keeps the rows read
// so far but leaves the valuation unconfirmed.
func kiwoomOverseasHoldings(ctx context.Context, d *Deps, profile string) ([]map[string]any, map[string]any, *float64, time.Time, error) {
	var first map[string]any
	var rows []map[string]any
	var observed time.Time
	valid, key := true, ""
	seen := map[string]bool{}
	for page := 0; ; page++ {
		_, raw, cont, err := d.Kiwoom.CallWithContinuation(ctx, profile, "/api/us/acnt", "ust21070", map[string]any{"stex_tp": "", "stk_cd": ""}, key)
		if err != nil {
			if page == 0 {
				return nil, nil, nil, time.Time{}, err
			}
			valid = false
			break
		}
		if page == 0 {
			first, observed = raw, time.Now()
		}
		if _, ok := raw["result_list"].([]any); !ok {
			valid = false
		}
		rows = append(rows, firstArrayObjectsByKeys(raw, "result_list")...)
		if !cont.More {
			break
		}
		if cont.NextKey == "" || seen[cont.NextKey] || page+1 >= kiwoomOverseasMaxPages || ctx.Err() != nil {
			valid = false
			break
		}
		seen[cont.NextKey], key = true, cont.NextKey
	}
	sum := 0.0
	for _, row := range rows {
		amount, ok := portfolioRequiredNumber(row, "evlt_amt")
		if !ok || amount < 0 || !strings.EqualFold(mapString(row, "crnc_code"), "USD") {
			valid = false
			break
		}
		sum += amount
	}
	if !valid {
		return rows, first, nil, observed, nil
	}
	return rows, first, &sum, observed, nil
}
