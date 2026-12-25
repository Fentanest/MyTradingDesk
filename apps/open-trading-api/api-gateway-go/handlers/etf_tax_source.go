package handlers

// AU-W-COST-F4 (user decision 13): domestic ETF sell-tax facts.
//
//   - Tax type: KIS 주식기본조회 CTPF1002R etf_txtn_type_cd, read through the
//     gateway's KIS client only. The code meaning comes from
//     contracts/kr-etf-tax-type-codes.json, a sample-based mapping measured
//     against operators' public tax types. Unlisted codes and ETNs are unknown.
//   - 과표기준가: 금융투자협회 전자공시 public XML service. The date list
//     (FS-DIS2^DISFundStdPriceSO^select, funds named 상장지수) is fetched once
//     per 기준일자 and stored; a fund's history (DISFundStdPrcStutSO, at most
//     three years) fills dates before collection started. KOFIA 기준일자 D is
//     the price applied on D (it equals the operator's evaluation of the
//     previous business day: 20 KODEX funds, raw 2026-10-21 vs EVAL_D
//     2026-10-20), so a trade on civil date D uses 기준일자 D.
//   - The fund is matched to the listed ETF by its legal name: KIS
//     prdt_name120 and the KOFIA 펀드명 compared after removing whitespace,
//     upper-casing and treating () as []; only an exact single match counts.
//
// Anything not established this way is unknown, never 0. A response whose row
// count disagrees with its total, or whose rows carry another date/fund, is
// discarded and retried later (at most once per 30 minutes per key).

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/atomicfile"
	"github.com/fentanest/mytradingdesk/pkg/svckit/netdial"
)

const (
	kofiaEndpoint      = "https://dis.kofia.or.kr/proframeWeb/XMLSERVICES/"
	etfTaxRetryAfter   = 30 * time.Minute
	etfTaxHistoryLimit = 3 * 365 * 24 * time.Hour
)

type etfTaxFacts struct {
	// exempt | holding_period | unknown
	TaxType  string `json:"tax_type"`
	Code     string `json:"code,omitempty"`
	Reason   string `json:"reason,omitempty"`
	FundCode string `json:"fund_code,omitempty"`
	// KOFIA 기준일자 (YYYYMMDD) -> 과표기준가 for the requested dates found.
	BasisByDate map[string]string `json:"basis_by_date,omitempty"`
	// Withholding rate of the holding-period tax (decimal string).
	Rate string `json:"rate,omitempty"`
}

type etfSymbolInfo struct {
	TaxCode   string
	NameKey   string
	FetchedOn string
}

type kofiaFund struct {
	Code  string `json:"code"`
	Name  string `json:"name"`
	Basis string `json:"basis"`
}

type etfTaxCodeTable struct {
	Codes []struct {
		Code    string `json:"code"`
		TaxType string `json:"tax_type"`
		Rate    string `json:"withholding_rate"`
	} `json:"codes"`
}

type etfTaxSource struct {
	root     string
	codes    map[string]string
	rate     string
	kisInfo  func(ctx context.Context, symbol string) (etfSymbolInfo, error)
	kofia    func(ctx context.Context, body []byte) ([]byte, error)
	now      func() time.Time
	mu       sync.Mutex
	symbols  map[string]etfSymbolInfo
	attempts map[string]time.Time
}

var etfTaxSources sync.Map // data root -> *etfTaxSource

func sharedETFTaxSource(deps *Deps) *etfTaxSource {
	if deps == nil {
		return nil
	}
	if source, ok := etfTaxSources.Load(deps.DataRoot); ok {
		return source.(*etfTaxSource)
	}
	source := newETFTaxSource(deps.DataRoot, etfTaxCodesPath(), func(ctx context.Context, symbol string) (etfSymbolInfo, error) {
		return kisETFSymbolInfo(ctx, deps, symbol)
	}, postKOFIA)
	actual, _ := etfTaxSources.LoadOrStore(deps.DataRoot, source)
	return actual.(*etfTaxSource)
}

func newETFTaxSource(root, codesPath string, kisInfo func(context.Context, string) (etfSymbolInfo, error), kofia func(context.Context, []byte) ([]byte, error)) *etfTaxSource {
	source := &etfTaxSource{root: filepath.Join(root, "portfolio", "etf-tax"), codes: map[string]string{}, kisInfo: kisInfo, kofia: kofia,
		now: time.Now, symbols: map[string]etfSymbolInfo{}, attempts: map[string]time.Time{}}
	var table etfTaxCodeTable
	if raw, err := os.ReadFile(codesPath); err == nil && json.Unmarshal(raw, &table) == nil {
		for _, row := range table.Codes {
			source.codes[row.Code] = row.TaxType
			if row.Rate != "" {
				source.rate = row.Rate
			}
		}
	}
	return source
}

func etfTaxCodesPath() string {
	for _, candidate := range []string{"/app/contracts/kr-etf-tax-type-codes.json", "../contracts/kr-etf-tax-type-codes.json", "contracts/kr-etf-tax-type-codes.json"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return "/app/contracts/kr-etf-tax-type-codes.json"
}

var fundNameSpace = regexp.MustCompile(`\s+`)

func etfNameKey(name string) string {
	name = strings.ToUpper(fundNameSpace.ReplaceAllString(html.UnescapeString(name), ""))
	return strings.NewReplacer("(", "[", ")", "]").Replace(name)
}

func kisETFSymbolInfo(ctx context.Context, deps *Deps, symbol string) (etfSymbolInfo, error) {
	if deps.KIS == nil {
		return etfSymbolInfo{}, fmt.Errorf("kis client unavailable")
	}
	raw, err := deps.KIS.Call(marketDataKISContext(ctx), "default", "prod", http.MethodGet, "/uapi/domestic-stock/v1/quotations/search-stock-info", "CTPF1002R",
		map[string]string{"PRDT_TYPE_CD": "300", "PDNO": symbol}, nil)
	if err != nil {
		return etfSymbolInfo{}, err
	}
	var doc struct {
		Output struct {
			TaxCode string `json:"etf_txtn_type_cd"`
			Name    string `json:"prdt_name"`
			Name120 string `json:"prdt_name120"`
		} `json:"output"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return etfSymbolInfo{}, err
	}
	name := firstNonEmptyString(doc.Output.Name120, doc.Output.Name)
	if strings.TrimSpace(name) == "" {
		return etfSymbolInfo{}, fmt.Errorf("kis product name missing")
	}
	return etfSymbolInfo{TaxCode: strings.TrimSpace(doc.Output.TaxCode), NameKey: etfNameKey(name)}, nil
}

func postKOFIA(ctx context.Context, body []byte) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, kofiaEndpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "text/xml")
	// curl's default agent is dropped by the service; identify plainly.
	request.Header.Set("User-Agent", "mytradingdesk-gateway/1.0")
	client := &http.Client{Timeout: 15 * time.Second, Transport: netdial.IPv4Transport()}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("kofia status %d", response.StatusCode)
	}
	return payload, nil
}

func kofiaRequest(service string, fields [][2]string) []byte {
	var buffer bytes.Buffer
	buffer.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<message>\n  <proframeHeader>\n    <pfmAppName>FS-DIS2</pfmAppName>\n")
	buffer.WriteString("    <pfmSvcName>" + service + "</pfmSvcName>\n    <pfmFnName>select</pfmFnName>\n  </proframeHeader>\n  <systemHeader></systemHeader>\n  <DISCondFuncDTO>\n")
	for _, field := range fields {
		var escaped bytes.Buffer
		_ = xml.EscapeText(&escaped, []byte(field[1]))
		buffer.WriteString("    <" + field[0] + ">" + escaped.String() + "</" + field[0] + ">\n")
	}
	buffer.WriteString("  </DISCondFuncDTO>\n</message>\n")
	return buffer.Bytes()
}

type kofiaRow struct {
	V1  string `xml:"tmpV1"`
	V2  string `xml:"tmpV2"`
	V4  string `xml:"tmpV4"`
	V7  string `xml:"tmpV7"`
	V12 string `xml:"tmpV12"`
	V14 string `xml:"tmpV14"`
}

type kofiaResponse struct {
	List struct {
		Total int        `xml:"dbio_total_count_"`
		Rows  []kofiaRow `xml:"selectMeta"`
	} `xml:"message>DISCondFuncListDTO"`
}

func parseKOFIA(payload []byte) (kofiaResponse, error) {
	var response kofiaResponse
	if err := xml.Unmarshal(payload, &response); err != nil {
		return kofiaResponse{}, err
	}
	if response.List.Total != len(response.List.Rows) {
		return kofiaResponse{}, fmt.Errorf("kofia partial response %d/%d", len(response.List.Rows), response.List.Total)
	}
	return response, nil
}

var kofiaDecimal = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

func validBasis(value string) bool {
	return kofiaDecimal.MatchString(strings.TrimSpace(value))
}

// daily returns the stored list for one 기준일자, fetching it when absent.
func (s *etfTaxSource) daily(ctx context.Context, date string, fetch bool) (map[string]kofiaFund, bool) {
	path := filepath.Join(s.root, "daily", date+".json")
	var funds map[string]kofiaFund
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &funds) == nil && len(funds) > 0 {
		return funds, true
	}
	if !fetch || !s.attempt("daily:"+date) {
		return nil, false
	}
	payload, err := s.kofia(ctx, kofiaRequest("DISFundStdPriceSO", [][2]string{{"tmpV30", date}, {"tmpV12", "상장지수"}}))
	if err != nil {
		return nil, false
	}
	response, err := parseKOFIA(payload)
	if err != nil || len(response.List.Rows) == 0 {
		return nil, false
	}
	funds = map[string]kofiaFund{}
	for _, row := range response.List.Rows {
		if row.V14 != date {
			return nil, false // another date: not this 기준일자's list
		}
		key := etfNameKey(row.V2)
		if _, duplicate := funds[key]; duplicate {
			funds[key] = kofiaFund{} // ambiguous legal name: unusable
			continue
		}
		if validBasis(row.V7) {
			funds[key] = kofiaFund{Code: strings.TrimSpace(row.V12), Name: html.UnescapeString(row.V2), Basis: strings.TrimSpace(row.V7)}
		}
	}
	_ = writeJSONFile(path, funds)
	return funds, true
}

// history returns the stored per-fund history, fetching [from, to] when a
// needed date is absent.
func (s *etfTaxSource) fundHistory(ctx context.Context, code, from, to string, needed []string, fetch bool) map[string]string {
	path := filepath.Join(s.root, "fund", code+".json")
	stored := map[string]string{}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &stored)
	}
	missing := false
	for _, date := range needed {
		if _, ok := stored[date]; !ok {
			missing = true
		}
	}
	if !missing || !fetch || !s.attempt("fund:"+code+":"+from+":"+to) {
		return stored
	}
	payload, err := s.kofia(ctx, kofiaRequest("DISFundStdPrcStutSO", [][2]string{{"tmpV30", from}, {"tmpV31", to}, {"tmpV10", "0"}, {"tmpV12", code}}))
	if err != nil {
		return stored
	}
	response, err := parseKOFIA(payload)
	if err != nil {
		return stored
	}
	for _, row := range response.List.Rows {
		if strings.TrimSpace(row.V12) != code || row.V1 < from || row.V1 > to {
			return stored // a row of another fund or range: discard the response
		}
	}
	for _, row := range response.List.Rows {
		if validBasis(row.V4) {
			stored[row.V1] = strings.TrimSpace(row.V4)
		}
	}
	_ = writeJSONFile(path, stored)
	return stored
}

func (s *etfTaxSource) attempt(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if last, ok := s.attempts[key]; ok && s.now().Sub(last) < etfTaxRetryAfter {
		return false
	}
	s.attempts[key] = s.now()
	return true
}

func (s *etfTaxSource) symbolInfo(ctx context.Context, symbol string, fetch bool) (etfSymbolInfo, bool) {
	today := s.now().In(kstZone).Format("20060102")
	s.mu.Lock()
	info, ok := s.symbols[symbol]
	s.mu.Unlock()
	if ok && info.FetchedOn == today {
		return info, true
	}
	if !fetch || !s.attempt("kis:"+symbol) {
		return info, ok // a previous day's answer is better than nothing for display reads
	}
	fresh, err := s.kisInfo(ctx, symbol)
	if err != nil {
		return info, ok
	}
	fresh.FetchedOn = today
	s.mu.Lock()
	s.symbols[symbol] = fresh
	s.mu.Unlock()
	return fresh, true
}

// TaxTypeOnly answers the domestic ETF tax type from the KIS stock-info code
// only. It never calls KOFIA: the desk product card does not need 과표기준가,
// so this path reuses the same once-per-KST-day KIS cache and 30-minute retry.
func (s *etfTaxSource) TaxTypeOnly(ctx context.Context, symbol string, fetch bool) etfTaxFacts {
	if s == nil {
		return etfTaxFacts{TaxType: "unknown", Reason: "etf_tax_source_unavailable"}
	}
	info, ok := s.symbolInfo(ctx, symbol, fetch)
	if !ok {
		return etfTaxFacts{TaxType: "unknown", Reason: "kis_product_info_unavailable"}
	}
	taxType, mapped := s.codes[info.TaxCode]
	if !mapped {
		return etfTaxFacts{TaxType: "unknown", Code: info.TaxCode, Reason: "tax_code_unmapped"}
	}
	return etfTaxFacts{TaxType: taxType, Code: info.TaxCode}
}

// Facts answers one listed ETF. dates are civil trade dates (YYYYMMDD); fetch
// false reads only stored/cached facts (portfolio projections never call out).
func (s *etfTaxSource) Facts(ctx context.Context, symbol string, dates []string, fetch bool) etfTaxFacts {
	if s == nil {
		return etfTaxFacts{TaxType: "unknown", Reason: "etf_tax_source_unavailable"}
	}
	info, ok := s.symbolInfo(ctx, symbol, fetch)
	if !ok {
		return etfTaxFacts{TaxType: "unknown", Reason: "kis_product_info_unavailable"}
	}
	taxType, mapped := s.codes[info.TaxCode]
	if !mapped {
		return etfTaxFacts{TaxType: "unknown", Code: info.TaxCode, Reason: "tax_code_unmapped"}
	}
	facts := etfTaxFacts{TaxType: taxType, Code: info.TaxCode}
	if taxType != "holding_period" {
		return facts
	}
	facts.Rate = s.rate
	today := s.now().In(kstZone).Format("20060102")
	fundCode := ""
	for _, date := range append([]string{today}, dates...) {
		if funds, found := s.daily(ctx, date, fetch); found {
			if fund, ok := funds[info.NameKey]; ok && fund.Code != "" {
				fundCode = fund.Code
				break
			}
		}
	}
	if fundCode == "" {
		facts.Reason = "kofia_fund_unmatched"
		return facts
	}
	facts.FundCode = fundCode
	facts.BasisByDate = map[string]string{}
	missing := []string{}
	for _, date := range dates {
		if funds, found := s.daily(ctx, date, fetch); found {
			if fund, ok := funds[info.NameKey]; ok && fund.Code == fundCode && fund.Basis != "" {
				facts.BasisByDate[date] = fund.Basis
				continue
			}
		}
		missing = append(missing, date)
	}
	if len(missing) > 0 {
		from, to := missing[0], missing[0]
		for _, date := range missing {
			from, to = min(from, date), max(to, date)
		}
		if limit := s.now().Add(-etfTaxHistoryLimit).In(kstZone).Format("20060102"); from < limit {
			from = limit
		}
		history := s.fundHistory(ctx, fundCode, from, to, missing, fetch)
		for _, date := range missing {
			if basis, ok := history[date]; ok {
				facts.BasisByDate[date] = basis
			}
		}
	}
	return facts
}

func writeJSONFile(path string, value any) error {
	return atomicfile.WriteJSON(path, value, atomicfile.Options{
		MkdirAll:    true,
		DirMode:     0o750,
		Mode:        0o640,
		TempPattern: ".etf-tax-*.tmp",
		SyncDir:     true,
	})
}
