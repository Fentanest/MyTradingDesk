package handlers

// Kiwoom US (kiwoom/us) broker-resident STOP LIMIT support for the shared
// watch-bot stop pipeline. Official wire coordinates (no guessing):
//
//	docs/broker-apis/attachments/kiwoom/getApiInfoListAjax-20261111.json
//	  resp_data[299] ust20001  POST /api/us/ordr  new sell; trde_tp "34" = STOP LIMIT,
//	                           stop_pric (USD decimal string), ord_uv (USD decimal string)
//	  resp_data[301] ust20003  POST /api/us/ordr  cancel (orig_ord_no, stex_tp, stk_cd)
//	  resp_data[302] ust21050  POST /api/us/acnt  pending orders (result_list)
//	  resp_data[311] ust21150  POST /api/us/acnt  daily order/fill history
//	notice seqid=70 (23h30m US trading from 2026-12-07; ET 20:00-20:30 settlement gap).
//
// The official text does not say whether trde_tp "34" is accepted outside the US
// regular session. The product decision (2026-12-11) is therefore fail-closed:
// a broker stop is placed only inside the calendar-owned US `regular` window.
//
// ust21150 row key: apiTrIo says `result_list`, apiInfo.rsltData example says
// `result_lsit`. order-reconcile-v1.json keeps kiwoom_us_history
// row_key_status=unverified, so PreservePage fails closed and a history read can
// never confirm a stop until the real response key is verified.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

// kiwoomUSStopRegularOnly is the operator-facing rejection for any stop request
// outside the verified session.
const kiwoomUSStopRegularOnly = "이 증권사·세션에서는 증권사 손절을 걸 수 없습니다"

const usStopPriceScale = 10_000

// parseScaledUSD4 converts a plain decimal USD string to 10_000 fixed point with
// integer arithmetic only. More than four fractional digits are accepted only
// when the surplus digits are zero; signs, exponents and empty parts are rejected.
func parseScaledUSD4(text string) (uint64, bool) {
	text = strings.TrimSpace(text)
	whole, frac, hasDot := strings.Cut(text, ".")
	if whole == "" || strings.Trim(whole, "0123456789") != "" || (hasDot && (frac == "" || strings.Trim(frac, "0123456789") != "")) {
		return 0, false
	}
	if len(frac) > 4 {
		if strings.Trim(frac[4:], "0") != "" {
			return 0, false
		}
		frac = frac[:4]
	}
	frac += strings.Repeat("0", 4-len(frac))
	var value uint64
	for _, digit := range whole + frac {
		next := value*10 + uint64(digit-'0')
		if next/10 != value {
			return 0, false
		}
		value = next
	}
	return value, true
}

// formatScaledUSD4 is the inverse: canonical decimal text without a trailing
// fractional zero ("210.05", "210").
func formatScaledUSD4(value uint64) string {
	whole := value / usStopPriceScale
	frac := value % usStopPriceScale
	text := uitoa(whole)
	if frac == 0 {
		return text
	}
	digits := uitoa(frac + usStopPriceScale)[1:]
	return text + "." + strings.TrimRight(digits, "0")
}

func uitoa(value uint64) string {
	if value == 0 {
		return "0"
	}
	var buffer [20]byte
	i := len(buffer)
	for value > 0 {
		i--
		buffer[i] = byte('0' + value%10)
		value /= 10
	}
	return string(buffer[i:])
}

// normalizeUSStopSymbol accepts upper-case US tickers (1..16 of A-Z 0-9 . -).
func normalizeUSStopSymbol(raw string) string {
	code := strings.ToUpper(strings.TrimSpace(raw))
	if code == "" || len(code) > 16 {
		return ""
	}
	for _, r := range code {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-') {
			return ""
		}
	}
	return code
}

// stopTradingDate is the broker business date a stop scope must carry now.
// KR: KST calendar date. US: the Kiwoom order date (ET 20:30 rollover) from the
// existing ussession broker window contract.
func stopTradingDate(scope stopScope, now time.Time) string {
	if scope.Market == "us" {
		if scope.Provider == "toss" {
			// Conditional orders fire in every open US session, so the stop belongs
			// to the US trading day of the session (daytime from 20:00 ET is the
			// next day), the same day expireDate carries.
			return strings.ReplaceAll(ussession.At(now).TradingDate, "-", "")
		}
		return strings.ReplaceAll(ussession.BrokerOrderDateAt(scope.Provider, now), "-", "")
	}
	return now.In(kstZone).Format("20060102")
}

func (s stopScope) spec() brokerStopSpec { return brokerStopSpecFor(s.Provider, s.Market) }

// symbolOf normalizes a native row symbol for this scope's market.
func (s stopScope) symbolOf(raw string) string {
	if s.Market == "us" {
		return normalizeUSStopSymbol(raw)
	}
	return normalizeDomesticStockCode(raw)
}

// price reads a native price: KR whole won, US USD at 10_000 fixed point.
func (s stopScope) price(r stopFacts, key string) *uint64 {
	if s.Market != "us" {
		return r.number(key)
	}
	value, ok := parseScaledUSD4(r.text(key))
	if !ok {
		return nil
	}
	return &value
}

// qty reads a native share count. US rows may print "10.0000"; only an exact
// whole number is accepted.
func (s stopScope) qty(r stopFacts, key string) *uint64 {
	if s.Market != "us" {
		return r.number(key)
	}
	value, ok := parseScaledUSD4(r.text(key))
	if !ok || value%usStopPriceScale != 0 {
		return nil
	}
	value /= usStopPriceScale
	return &value
}

// usOrderSession maps the calendar instant to the overseas order `session`
// field; "" means no order session is open.
func usOrderSession(now time.Time) string {
	switch ussession.At(now).Code {
	case ussession.Daytime:
		return "daytime"
	case ussession.Premarket:
		return "pre"
	case ussession.Regular:
		return "regular"
	case ussession.After:
		return "after"
	}
	return ""
}

func kiwoomUSStopPages(ctx context.Context, d *Deps, scope stopScope, history bool) ([][]byte, error) {
	if !kiwoomStopAccountMatches(d, scope) || scope.Market != "us" {
		return nil, errors.New("Kiwoom execution account mismatch")
	}
	tr := "ust21050"
	body := map[string]any{"ord_dt": scope.TradingDate, "slby_tp": "1", "stex_tp": "", "stk_cd": scope.Symbol}
	if history {
		tr = "ust21150"
		body = map[string]any{"ord_dt": scope.TradingDate, "query_tp": "2", "slby_tp": "1", "stex_tp": "",
			"stk_cd": scope.Symbol, "oppo_trde_tp": "%", "fr_ord_no": ""}
	}
	seen := map[string]bool{"": true}
	key := ""
	var pages [][]byte
	for len(pages) < kisPortfolioMaxPages {
		raw, _, next, err := d.Kiwoom.CallWithContinuation(ctx, "prod", "/api/us/acnt", tr, body, key)
		if err != nil {
			return pages, err
		}
		pages = append(pages, raw)
		if !next.More {
			return pages, nil
		}
		if seen[next.NextKey] {
			return pages, errors.New("Kiwoom US stop query repeated a cursor")
		}
		key = next.NextKey
		seen[key] = true
	}
	return pages, errors.New("Kiwoom US stop query incomplete")
}
