package handlers

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func kofiaFixture(service string, total int, rows ...map[string]string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><root><message><proframeHeader><pfmSvcName>` + service + `</pfmSvcName></proframeHeader><DISCondFuncListDTO>`)
	fmt.Fprintf(&b, "<dbio_total_count_>%d</dbio_total_count_>", total)
	for _, row := range rows {
		b.WriteString("<selectMeta>")
		for k, v := range row {
			b.WriteString("<" + k + ">" + v + "</" + k + ">")
		}
		b.WriteString("</selectMeta>")
	}
	b.WriteString("</DISCondFuncListDTO></message></root>")
	return []byte(b.String())
}

// AU-W-COST-F4: tax type from the code table, 과표기준가 from the KOFIA date
// list (fund matched by legal name) and the fund history for earlier dates;
// partial responses and unmapped codes stay unknown.
func TestETFTaxFactsFromCodeTableAndKOFIA(t *testing.T) {
	now := time.Date(2026, 10, 21, 1, 0, 0, 0, time.UTC) // 10:00 KST
	infos := map[string]etfSymbolInfo{
		"069500": {TaxCode: "01", NameKey: etfNameKey("삼성 KODEX200 증권상장지수투자신탁[주식]")},
		"379800": {TaxCode: "02", NameKey: etfNameKey("삼성 KODEX 미국S&P500 증권상장지수투자신탁[주식]")},
		"999990": {TaxCode: "03", NameKey: "X"},
	}
	calls := []string{}
	partial := true
	kofia := func(_ context.Context, body []byte) ([]byte, error) {
		request := string(body)
		calls = append(calls, request)
		switch {
		case strings.Contains(request, "DISFundStdPriceSO") && strings.Contains(request, "<tmpV30>20261021</tmpV30>"):
			if partial { // first answer is truncated: never stored
				return kofiaFixture("DISFundStdPriceSO", 2, map[string]string{"tmpV2": "x", "tmpV7": "1", "tmpV12": "K1", "tmpV14": "20261021"}), nil
			}
			return kofiaFixture("DISFundStdPriceSO", 2,
				map[string]string{"tmpV2": "삼성KODEX200증권상장지수투자신탁[주식]", "tmpV7": "8492.02", "tmpV12": "KR5105352888", "tmpV14": "20261021"},
				map[string]string{"tmpV2": "삼성KODEX미국S&amp;P500증권상장지수투자신탁[주식]", "tmpV7": "23047.95", "tmpV12": "K55105DF7264", "tmpV14": "20261021"}), nil
		case strings.Contains(request, "DISFundStdPrcStutSO"):
			return kofiaFixture("DISFundStdPrcStutSO", 1, map[string]string{"tmpV1": "20261014", "tmpV4": "23569.82", "tmpV12": "K55105DF7264"}), nil
		}
		return kofiaFixture("DISFundStdPriceSO", 0), nil
	}
	source := newETFTaxSource(t.TempDir(), "../../contracts/kr-etf-tax-type-codes.json", func(_ context.Context, symbol string) (etfSymbolInfo, error) {
		return infos[symbol], nil
	}, kofia)
	source.now = func() time.Time { return now }

	if facts := source.Facts(context.Background(), "069500", nil, true); facts.TaxType != "exempt" || facts.Code != "01" {
		t.Fatalf("exempt=%#v", facts)
	}
	if facts := source.Facts(context.Background(), "999990", nil, true); facts.TaxType != "unknown" || facts.Reason != "tax_code_unmapped" {
		t.Fatalf("unmapped=%#v", facts)
	}
	if facts := source.Facts(context.Background(), "379800", []string{"20261021"}, true); facts.Reason != "kofia_fund_unmatched" || facts.BasisByDate != nil {
		t.Fatalf("partial KOFIA list must not be used: %#v", facts)
	}
	partial = false
	source.now = func() time.Time { return now.Add(time.Hour) } // retry window passed
	facts := source.Facts(context.Background(), "379800", []string{"20261021", "20261014"}, true)
	if facts.TaxType != "holding_period" || facts.FundCode != "K55105DF7264" || facts.Rate != "0.154" ||
		facts.BasisByDate["20261021"] != "23047.95" || facts.BasisByDate["20261014"] != "23569.82" {
		t.Fatalf("holding period=%#v", facts)
	}
	// Stored: a cache-only read answers without calling out again.
	before := len(calls)
	if again := source.Facts(context.Background(), "379800", []string{"20261021"}, false); again.BasisByDate["20261021"] != "23047.95" || len(calls) != before {
		t.Fatalf("stored read=%#v calls=%d->%d", again, before, len(calls))
	}
}
