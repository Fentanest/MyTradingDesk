package handlers

import "testing"

// The Kiwoom balance/unfilled `stex_nm` only maps the official spec spellings
// (NASDAQ/NYSE/AMEX). Every ambiguous or unobserved value stays unknown ("")
// instead of being guessed from a Korean label.
func TestKiwoomExchangeNameCodeFailClosed(t *testing.T) {
	for raw, want := range map[string]string{
		"NASDAQ":  "NAS",
		" nasdaq": "NAS",
		"NYSE":    "NYS",
		" nyse ":  "NYS",
		"AMEX":    "AMS",
		"amex":    "AMS",
		"미국":      "",
		"나스닥":     "",
		"뉴욕":      "",
		"아멕스":     "",
		"ND":      "",
		"NY":      "",
		"NA":      "",
		"":        "",
		"UNKNOWN": "",
	} {
		if got := kiwoomExchangeNameCode(raw); got != want {
			t.Errorf("kiwoomExchangeNameCode(%q) = %q, want %q", raw, got, want)
		}
	}
}

// The LS COSOQ00201 `FcurrMktCode` only separates NASDAQ ("82"); "81" covers
// both NYSE and AMEX, so it and every text label stay unknown ("").
func TestLSMarketExchangeFailClosed(t *testing.T) {
	for raw, want := range map[string]string{
		"82":     "NAS",
		"81":     "",
		"NASDAQ": "",
		"NYSE":   "",
		"AMEX":   "",
		"뉴욕":     "",
		"":       "",
		"99":     "",
	} {
		if got := lsMarketExchange(raw); got != want {
			t.Errorf("lsMarketExchange(%q) = %q, want %q", raw, got, want)
		}
	}
}

// The portfolio source maps both broker responses through the same exchange
// helpers. Unobserved `stex_nm` / `FcurrMktCode` values must leave the holding
// exchange empty rather than inherit a guessed market.
func TestPortfolioOverseasExchangeFailClosed(t *testing.T) {
	kiwoom := portfolioKiwoomOverseasHoldings(map[string]any{
		"result_list": []any{
			map[string]any{
				"stk_cd": "AAPL", "poss_qty": "1", "stex_nm": "미국", "crnc_code": "USD",
			},
			map[string]any{
				"stk_cd": "MSFT", "poss_qty": "1", "stex_nm": "나스닥", "crnc_code": "USD",
			},
		},
	})
	if len(kiwoom) != 2 || kiwoom[0].Exchange != "" || kiwoom[1].Exchange != "" {
		t.Fatalf("Kiwoom unknown stex_nm produced an exchange: %+v", kiwoom)
	}

	for _, marketName := range []string{"NYSE", "AMEX"} {
		ls := portfolioLSOverseasHoldings(map[string]any{
			"COSOQ00201OutBlock4": []any{
				map[string]any{
					"ShtnIsuNo": "AAPL", "AstkBalQty": "1", "FcurrMktCode": "81",
					"MktTpNm": marketName, "CrcyCode": "USD",
				},
			},
		})
		if len(ls) != 1 || ls[0].Exchange != "" {
			t.Fatalf("LS FcurrMktCode 81 (%s) produced an exchange: %+v", marketName, ls)
		}
	}
}
