package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fentanest/mytradingdesk/pkg/svckit/envx"
)

// Realtime TR codes by feed mode (confirmed from the LS apiservice realtime list):
//
//	KRX 정규장: split by listing exchange — S3_(KOSPI체결)/K3_(KOSDAQ체결),
//	            H1_(KOSPI호가)/HA_(KOSDAQ호가).
//	NXT 넥스트레이드: single code — NS3((NXT)체결)/NH1((NXT)호가).
//	통합 unified (KRX+NXT): single code — US3((통합)체결)/UH1((통합)호가).
var (
	tradeTRKRX = map[string]string{"kospi": "S3_", "kosdaq": "K3_"}
	quoteTRKRX = map[string]string{"kospi": "H1_", "kosdaq": "HA_"}
)

const (
	nxtTradeTR      = "NS3"
	nxtQuoteTR      = "NH1"
	unifiedTradeTR  = "US3"
	unifiedQuoteTR  = "UH1"
	overseasTradeTR = "GSC"
	overseasQuoteTR = "GSH"
)

// tradeTRs / quoteTRs classify inbound realtime frames. LS VI(VI_/NVI/UVI)와
// 장운영(JIF)은 등록하지 않는다(U21) — 시장 단위 VI·장운영은 한투
// H0STVIC0·H0STMKO0 하나만 기록한다(kis_entry_gate.go).
// KIS realtime TRs (F1 B, kis_ws.go) share the classes: their frames are
// translated to LS body names before classification.
var tradeTRs = map[string]bool{"S3_": true, "K3_": true, nxtTradeTR: true, unifiedTradeTR: true, overseasTradeTR: true,
	kisKRXTradeTR: true, kisNXTTradeTR: true, kisDomesticTradeTR: true, kisOverseasTradeTR: true}
var quoteTRs = map[string]bool{"H1_": true, "HA_": true, nxtQuoteTR: true, unifiedQuoteTR: true, overseasQuoteTR: true,
	kisKRXQuoteTR: true, kisNXTQuoteTR: true, kisDomesticQuoteTR: true, kisOverseasQuoteTR: true}

// gubunMarket maps the t8436 row-level gubun field to a market name.
var gubunMarket = map[string]string{"1": "kospi", "2": "kosdaq"}

func tradeTR(mode, market string) string {
	switch mode {
	case "nxt":
		return nxtTradeTR
	case "unified":
		return unifiedTradeTR
	default:
		return tradeTRKRX[market]
	}
}

func quoteTR(mode, market string) string {
	switch mode {
	case "nxt":
		return nxtQuoteTR
	case "unified":
		return unifiedQuoteTR
	default:
		return quoteTRKRX[market]
	}
}

// isOverseasMarket reports whether a market name is a US/overseas board.
func isOverseasMarket(market string) bool {
	return strings.HasPrefix(strings.ToLower(market), "us")
}

// realtimeKey builds the tr_key for realtime registration. KRX uses the bare 6-digit
// code; NXT and 통합 use a market-prefixed key padded to 10 chars (LS guide reqExample:
// KRX "005930", NXT "N005930   ", 통합 "U005930   ").
func realtimeKey(mode, shcode string) string {
	switch mode {
	case "nxt":
		return pad10("N" + shcode)
	case "unified":
		return pad10("U" + shcode)
	default:
		return shcode
	}
}

func pad10(s string) string {
	for len(s) < 10 {
		s += " "
	}
	return s
}

// Symbol is one tradeable instrument from the master.
type Symbol struct {
	Shcode        string // 단축코드 (domestic) or ticker symbol (overseas)
	Name          string // 종목명
	Market        string // "kospi" | "kosdaq" | "us-nasdaq" | "us-nyse" | "us-amex"
	ETFGubun      string // "0"=일반 "1"=ETF "2"=ETN
	SecurityGroup string // t8436 bu12gubun (증권그룹)
	IsSpac        bool   // t8436 spac_gubun
	RealtimeKey   string // optional raw LS realtime tr_key
	TradeTR       string // optional raw LS trade TR
	QuoteTR       string // optional raw LS quote TR
}

// isSubscribable reports whether a listing belongs in the realtime universe.
//
// **보통주 판정과 다르다.** 우선주는 보통주가 아니지만 **거래되는 종목**이고
// 전략이 감시하고 싶어 할 수 있으므로 구독한다(2026-08-18 사용자 결정 — 종전에는
// 111~114종이 통째로 빠져 있었다). 제외는 ETF/ETN 과 스팩뿐이다.
//
// 종전 권고(문서 §11.6 "ETF/ETN/우선주/스팩 제외 시 ~2,000–2,500 으로 축소, 틱
// 부하↓")는 Redis 512MB·소켓 여유가 불분명하던 시절 것이다. 지금은 3GB 이고
// 소켓도 페이싱으로 여유를 확인했다.
//
// **우선주 판별 코드는 통째로 없앴다.** 종전에는 `isPreferred`(종목명이 "우"로
// 끝나는지)와 `IsCommonStock` 이 있었는데, 우선주를 구독하기로 한 이상 아무도
// 그 답을 쓰지 않는다 — 실제로 `Symbol.IsCommon` 은 쓰기만 하고 읽는 곳이
// 없었다. 쓰지 않는 판정을 남겨 두면 "우선주를 구분하고 있다"는 착각만 남고,
// 그 판정에 오탐(보통주 에코글로우·이오플로우·성우를 우선주로 오인)이 있어도
// 아무도 모른다. 우선주 구분이 다시 필요해지면 **종목코드 끝자리**로 판정할
// 것 — 이름은 못 믿는다(실측: 4,368종 중 끝자리 `0` 3,843종이 보통주).
func isSubscribable(s Symbol) bool {
	// **알려진 ETF/ETN 표식일 때만 제외한다.** `!= "0"` 으로 쓰면 이 필드를 채우지
	// 않는 경로(해외 심볼, 수기 구성)에서 전부 제외돼 유니버스가 통째로 비는데,
	// 그 실패는 "구독이 0건"이라 조용하지 않지만 원인이 안 보인다.
	switch strings.TrimSpace(s.ETFGubun) {
	case "1", "2": // 1=ETF 2=ETN
		return false
	}
	return !s.IsSpac && !strings.Contains(s.Name, "스팩")
}

type t8436Row struct {
	Shcode        string `json:"shcode"`
	Hname         string `json:"hname"`
	ETFGubun      string `json:"etfgubun"`
	Gubun         string `json:"gubun"`
	SecurityGroup string `json:"bu12gubun"`
	SpacGubun     string `json:"spac_gubun"`
}

// ParseT8436 converts the API master snapshot into realtime symbols. t8436 is
// the canonical domestic master because it carries ETF/ETN, security-group and
// SPAC flags that t8430 cannot preserve.
func ParseT8436(rows []t8436Row) []Symbol {
	out := make([]Symbol, 0, len(rows))
	for _, r := range rows {
		shcode := strings.TrimSpace(r.Shcode)
		market := gubunMarket[strings.TrimSpace(r.Gubun)]
		if shcode == "" || market == "" {
			continue
		}
		name := strings.TrimSpace(r.Hname)
		etf := strings.TrimSpace(r.ETFGubun)
		if etf == "" {
			etf = "0"
		}
		out = append(out, Symbol{
			Shcode:        shcode,
			Name:          name,
			Market:        market,
			ETFGubun:      etf,
			SecurityGroup: strings.TrimSpace(r.SecurityGroup),
			IsSpac:        strings.EqualFold(strings.TrimSpace(r.SpacGubun), "Y"),
		})
	}
	return out
}

// SelectUniverse filters symbols by market and common-stock flag.
func SelectUniverse(symbols []Symbol, markets []string, includeNoncommon bool) []Symbol {
	mset := map[string]bool{}
	for _, m := range markets {
		m = strings.ToLower(strings.TrimSpace(m))
		if m != "" {
			mset[m] = true
		}
	}
	out := []Symbol{}
	for _, s := range symbols {
		if !mset[s.Market] {
			continue
		}
		// 우선주는 보통주가 아니지만 구독한다(isSubscribable 주석).
		if !includeNoncommon && !isSubscribable(s) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// Sub is a (tr_cd, tr_key) registration pair.
type Sub struct {
	TrCd  string
	TrKey string
}

// SubscriptionsFor returns the registrations for one symbol given kinds and mode.
func SubscriptionsFor(s Symbol, kinds []string, mode string) []Sub {
	key := realtimeKey(mode, s.Shcode)
	if s.RealtimeKey != "" {
		key = s.RealtimeKey
	}
	out := []Sub{}
	for _, kind := range kinds {
		switch kind {
		case "trade":
			tr := s.TradeTR
			if tr == "" {
				tr = tradeTR(mode, s.Market)
			}
			out = append(out, Sub{tr, key})
		case "quote":
			tr := s.QuoteTR
			if tr == "" {
				tr = quoteTR(mode, s.Market)
			}
			out = append(out, Sub{tr, key})
		}
	}
	return out
}

func pad18(s string) string {
	for len(s) < 18 {
		s += " "
	}
	return s
}

// overseasExchange maps a known exchange spelling to its LS exchcd and market.
// An empty or unrecognized value is not guessed: ok is false.
func overseasExchange(input string) (code string, market string, ok bool) {
	switch strings.ToUpper(strings.TrimSpace(input)) {
	case "82", "NAS", "NASD", "NASDAQ":
		return "82", "us-nasdaq", true
	case "81", "NYS", "NYSE":
		return "81", "us-nyse", true
	case "AMS", "AMEX":
		return "81", "us-amex", true
	}
	return "", "", false
}

// splitOverseasEntry splits "EXCH:SYMBOL" or "82SYMBOL" into the stored exchange
// text (empty when the entry carries none) and the upper-cased ticker.
func splitOverseasEntry(item string) (exchange, symbol string) {
	item = strings.ToUpper(strings.TrimSpace(item))
	if parts := strings.SplitN(item, ":", 2); len(parts) == 2 {
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	}
	if len(item) > 2 && (strings.HasPrefix(item, "81") || strings.HasPrefix(item, "82")) {
		return item[:2], strings.TrimSpace(item[2:])
	}
	return "", item
}

// ParseOverseasSymbols parses entries that carry a recognized exchange. An entry
// without one (bare ticker, unknown exchange text) is skipped, never guessed.
func ParseOverseasSymbols(raw []string) []Symbol {
	out := make([]Symbol, 0, len(raw))
	seen := map[string]bool{}
	for _, item := range raw {
		exchange, symbol := splitOverseasEntry(item)
		if symbol == "" {
			continue
		}
		code, market, ok := overseasExchange(exchange)
		if !ok {
			continue
		}
		key := code + symbol
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Symbol{
			Shcode:      symbol,
			Name:        symbol,
			Market:      market,
			RealtimeKey: pad18(key),
			TradeTR:     overseasTradeTR,
			QuoteTR:     overseasQuoteTR,
		})
	}
	return out
}

// FetchUniverse reads the KIS catalog produced by the existing core collector.
// It never downloads a second copy or spends an LS REST call.
func FetchUniverse(ctx context.Context) ([]Symbol, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root := envx.Default("LS_FEED_DATA_ROOT", "/app/data/shared/catalog/us")
	path := filepath.Join(filepath.Dir(root), "kr", "symbols.json")
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "kis-master-date.txt")); err != nil {
		return nil, fmt.Errorf("KIS domestic master has not been refreshed: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Code   string `json:"code"`
		Name   string `json:"name"`
		Market string `json:"market"`
		ETF    string `json:"etf_gubun"`
		Group  string `json:"security_group"`
		Spac   bool   `json:"is_spac"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]Symbol, 0, len(rows))
	for _, row := range rows {
		market := strings.ToLower(row.Market)
		if len(row.Code) != 6 || (market != "kospi" && market != "kosdaq") {
			continue
		}
		out = append(out, Symbol{Shcode: row.Code, Name: row.Name, Market: market, ETFGubun: row.ETF, SecurityGroup: row.Group, IsSpac: row.Spac})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("KIS domestic master returned no valid symbols")
	}
	return out, nil
}
