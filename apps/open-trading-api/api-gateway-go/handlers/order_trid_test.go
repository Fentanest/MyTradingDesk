package handlers

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestPrepareOrderProxyPayloadDomesticStockOrderCashBuy(t *testing.T) {
	t.Parallel()

	payload, realTRID, paperTRID, err := prepareOrderProxyPayload(
		[]byte(`{"ord_dv":"buy","PDNO":"005930"}`),
		"/uapi/domestic-stock/v1/trading/order-cash",
		"prod",
		TRID{},
	)
	if err != nil {
		t.Fatalf("prepareOrderProxyPayload returned error: %v", err)
	}
	if realTRID != "TTTC0012U" || paperTRID != "VTTC0012U" {
		t.Fatalf("unexpected TRIDs: real=%s paper=%s", realTRID, paperTRID)
	}
	if _, ok := payload["ord_dv"]; ok {
		t.Fatal("expected ord_dv helper field to be removed")
	}
	if payload["PDNO"] != "005930" {
		t.Fatalf("expected KIS payload fields to be preserved, got %#v", payload["PDNO"])
	}
}

func TestPrepareOrderProxyPayloadOverseasStockOrderHongKongSell(t *testing.T) {
	t.Parallel()

	payload, realTRID, paperTRID, err := prepareOrderProxyPayload(
		[]byte(`{"ord_dv":"sell","OVRS_EXCG_CD":"SEHK","PDNO":"00700"}`),
		"/uapi/overseas-stock/v1/trading/order",
		"prod",
		TRID{},
	)
	if err != nil {
		t.Fatalf("prepareOrderProxyPayload returned error: %v", err)
	}
	if realTRID != "TTTS1001U" || paperTRID != "VTTS1001U" {
		t.Fatalf("unexpected TRIDs: real=%s paper=%s", realTRID, paperTRID)
	}
	if _, ok := payload["ord_dv"]; ok {
		t.Fatal("expected ord_dv helper field to be removed")
	}
}

func TestPrepareOrderProxyPayloadOverseasStockOrderUSSellUsesExplicitPaperTRID(t *testing.T) {
	t.Parallel()

	_, realTRID, paperTRID, err := prepareOrderProxyPayload(
		[]byte(`{"ord_dv":"sell","OVRS_EXCG_CD":"NASD","PDNO":"AAPL"}`),
		"/uapi/overseas-stock/v1/trading/order",
		"vps",
		TRID{},
	)
	if err != nil {
		t.Fatalf("prepareOrderProxyPayload returned error: %v", err)
	}
	if realTRID != "TTTT1006U" || paperTRID != "VTTT1001U" {
		t.Fatalf("unexpected US sell TRIDs: real=%s paper=%s", realTRID, paperTRID)
	}
}

func TestPrepareOrderProxyPayloadDomesticFutureOptionNightPaperRejected(t *testing.T) {
	t.Parallel()

	_, _, _, err := prepareOrderProxyPayload(
		[]byte(`{"ord_dv":"night"}`),
		"/uapi/domestic-futureoption/v1/trading/order",
		"vps",
		TRID{},
	)
	if err == nil {
		t.Fatal("expected error for unsupported night order in vps mode")
	}
}

func TestPrepareOrderProxyPayloadOverseasFutureOptionCancelUsesOrdDv(t *testing.T) {
	t.Parallel()

	_, realTRID, paperTRID, err := prepareOrderProxyPayload(
		[]byte(`{"ord_dv":"1"}`),
		"/uapi/overseas-futureoption/v1/trading/order-rvsecncl",
		"prod",
		TRID{},
	)
	if err != nil {
		t.Fatalf("prepareOrderProxyPayload returned error: %v", err)
	}
	if realTRID != "OTFM3003U" || paperTRID != "" {
		t.Fatalf("unexpected TRIDs: real=%s paper=%s", realTRID, paperTRID)
	}
}

func TestPrepareOrderProxyPayloadDomesticTRMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, path, selector, mode string
		real, paper, wantError     string
	}{
		{"cash sell", "/uapi/domestic-stock/v1/trading/order-cash", "sell", "prod", "TTTC0011U", "VTTC0011U", ""},
		{"credit buy", "/uapi/domestic-stock/v1/trading/order-credit", "buy", "prod", "TTTC0052U", "", ""},
		{"credit sell", "/uapi/domestic-stock/v1/trading/order-credit", "sell", "prod", "TTTC0051U", "", ""},
		{"credit paper", "/uapi/domestic-stock/v1/trading/order-credit", "buy", "vps", "", "", "domestic stock credit orders are not supported in vps mode"},
		{"night futures revise", "/uapi/domestic-futureoption/v1/trading/order-rvsecncl", "night", "prod", "STTN1103U", "", ""},
		{"night futures revise paper", "/uapi/domestic-futureoption/v1/trading/order-rvsecncl", "night", "vps", "", "", "night domestic futureoption cancel/modify is not supported in vps mode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, real, paper, err := prepareOrderProxyPayload(
				[]byte(`{"ord_dv":"`+tc.selector+`"}`), tc.path, tc.mode,
				TRID{Real: "fixture-default-real", Paper: "fixture-default-paper"},
			)
			if tc.wantError != "" {
				if err == nil || err.Error() != tc.wantError {
					t.Fatalf("got error %v, want %q", err, tc.wantError)
				}
				return
			}
			if err != nil || real != tc.real || paper != tc.paper {
				t.Fatalf("got %q/%q (%v), want %q/%q", real, paper, err, tc.real, tc.paper)
			}
		})
	}
}

// Static TR metadata guard: KIS (xlsx 20261201) publishes no paper TR for these
// APIs, so vps must be rejected and the real TR must never appear as paper.
func TestPrepareOrderProxyPayloadPaperUnsupportedRejectedInVps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ path, body, real string }{
		{"/uapi/domestic-stock/v1/trading/order-resv-rvsecncl", `{"ord_type":"cancel"}`, "CTSC0009U"},
		{"/uapi/domestic-stock/v1/trading/order-resv-rvsecncl", `{"ord_type":"modify"}`, "CTSC0013U"},
		{"/uapi/overseas-futureoption/v1/trading/order-rvsecncl", `{"ord_dv":"0"}`, "OTFM3002U"},
		{"/uapi/overseas-futureoption/v1/trading/order-rvsecncl", `{"ord_dv":"1"}`, "OTFM3003U"},
		{"/uapi/overseas-stock/v1/trading/daytime-order", `{"ord_dv":"buy","OVRS_EXCG_CD":"NASD"}`, "TTTS6036U"},
		{"/uapi/overseas-stock/v1/trading/daytime-order", `{"ord_dv":"sell","OVRS_EXCG_CD":"NASD"}`, "TTTS6037U"},
	} {
		_, real, paper, err := prepareOrderProxyPayload([]byte(tc.body), tc.path, "prod", TRID{})
		if err != nil || real != tc.real || paper != "" {
			t.Fatalf("%s %s prod: real=%s paper=%q err=%v", tc.path, tc.body, real, paper, err)
		}
		if _, _, _, err := prepareOrderProxyPayload([]byte(tc.body), tc.path, "vps", TRID{}); err == nil {
			t.Fatalf("%s %s: vps must be rejected", tc.path, tc.body)
		}
	}
	// Non-dynamic default with empty paper (daytime-order-rvsecncl) is rejected too.
	if _, _, _, err := prepareOrderProxyPayload([]byte(`{}`), "/uapi/overseas-stock/v1/trading/daytime-order-rvsecncl", "vps", TRID{Real: "TTTS6038U"}); err == nil {
		t.Fatal("daytime-order-rvsecncl vps must be rejected")
	}
}

// Registry (tr_registry.json) and order_trid.go must agree, and a paper column
// must never hold a real-mode TR.
func TestTRRegistryMatchesOrderTRIDResolver(t *testing.T) {
	raw, err := os.ReadFile("../../tr_registry.json")
	if err != nil {
		t.Fatal(err)
	}
	var reg struct {
		Entries map[string]struct {
			APIURL  string                       `json:"api_url"`
			TRID    struct{ Real, Paper string } `json:"tr_id"`
			Routing *struct {
				Matrix map[string]json.RawMessage `json:"tr_id_matrix"`
			} `json:"routing"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatal(err)
	}
	realPrefix := regexp.MustCompile(`^(TTT[CTSO]|CTSC|OTFM|STTN|TTTO|JTT|CTT)`)
	check := func(where, paper string) {
		if paper != "" && realPrefix.MatchString(paper) {
			t.Errorf("%s: paper column holds a real-mode TR %q", where, paper)
		}
	}
	type row struct{ Real, Paper string }
	for key, e := range reg.Entries {
		if !strings.Contains(e.APIURL, "/trading/order") && !strings.Contains(e.APIURL, "/trading/daytime-order") {
			continue
		}
		check(key, e.TRID.Paper)
		if e.Routing == nil {
			continue
		}
		for sel, m := range e.Routing.Matrix {
			var r row
			if json.Unmarshal(m, &r) == nil && r.Real != "" {
				check(key+"."+sel, r.Paper)
				continue
			}
			var sub map[string]row
			if json.Unmarshal(m, &sub) == nil {
				for side, rr := range sub {
					check(key+"."+sel+"."+side, rr.Paper)
				}
			}
		}
	}
	for _, tc := range []struct{ key, body, real, paper string }{
		{"domestic_stock.order_resv_rvsecncl", `{"ord_type":"cancel"}`, "CTSC0009U", ""},
		{"domestic_stock.order_resv_rvsecncl", `{"ord_type":"modify"}`, "CTSC0013U", ""},
		{"overseas_futureoption.order_rvsecncl", `{"ord_dv":"0"}`, "OTFM3002U", ""},
		{"overseas_futureoption.order_rvsecncl", `{"ord_dv":"1"}`, "OTFM3003U", ""},
		{"overseas_stock.daytime_order", `{"ord_dv":"buy"}`, "TTTS6036U", ""},
		{"overseas_stock.daytime_order", `{"ord_dv":"sell"}`, "TTTS6037U", ""},
		{"overseas_stock.order_resv", `{"ord_dv":"usBuy"}`, "TTTT3014U", "VTTT3014U"},
		{"overseas_stock.order_resv", `{"ord_dv":"usSell"}`, "TTTT3016U", "VTTT3016U"},
		{"overseas_stock.order_resv", `{"ord_dv":"asia"}`, "TTTS3013U", "VTTS3013U"},
		{"overseas_stock.order_resv_ccnl", `{"nat_dv":"us"}`, "TTTT3017U", "VTTT3017U"},
	} {
		e := reg.Entries[tc.key]
		_, real, paper, err := prepareOrderProxyPayload([]byte(tc.body), e.APIURL, "prod", TRID{})
		if err != nil || real != tc.real || paper != tc.paper {
			t.Errorf("%s %s resolver real=%s paper=%q err=%v", tc.key, tc.body, real, paper, err)
		}
		if e.Routing == nil || len(e.Routing.Matrix) == 0 {
			t.Errorf("%s: registry has no tr_id_matrix", tc.key)
		}
	}
	for key, want := range map[string]struct{ real, paper string }{
		"domestic_stock.order_resv_rvsecncl":    {"CTSC0009U", ""},
		"overseas_futureoption.order_rvsecncl":  {"OTFM3002U", ""},
		"overseas_stock.daytime_order":          {"TTTS6036U", ""},
		"overseas_stock.daytime_order_rvsecncl": {"TTTS6038U", ""},
		"overseas_stock.order":                  {"TTTT1002U", "VTTT1002U"},
	} {
		got := reg.Entries[key].TRID
		if got.Real != want.real || got.Paper != want.paper {
			t.Errorf("%s registry tr_id=%+v want %+v", key, got, want)
		}
	}
}

func TestOverseasCancelRequiresPositiveQuantity(t *testing.T) {
	t.Parallel()
	for _, path := range []string{
		"/uapi/overseas-stock/v1/trading/order-rvsecncl",
		"/uapi/overseas-stock/v1/trading/daytime-order-rvsecncl",
	} {
		for _, tc := range []struct {
			body string
			ok   bool
		}{
			{`{"RVSE_CNCL_DVSN_CD":"02","ORD_QTY":"0"}`, false},
			{`{"RVSE_CNCL_DVSN_CD":"02"}`, false},
			{`{"RVSE_CNCL_DVSN_CD":"02","ORD_QTY":""}`, false},
			{`{"RVSE_CNCL_DVSN_CD":"02","ORD_QTY":"-3"}`, false},
			{`{"RVSE_CNCL_DVSN_CD":"02","ORD_QTY":"abc"}`, false},
			{`{"rvse_cncl_dvsn_cd":"02","ord_qty":"0"}`, false},
			{`{"RVSE_CNCL_DVSN_CD":"02","ORD_QTY":"5"}`, true},
			{`{"rvse_cncl_dvsn_cd":"02","ord_qty":"5"}`, true},
			{`{"RVSE_CNCL_DVSN_CD":"01","ORD_QTY":"0"}`, false},
			{`{"RVSE_CNCL_DVSN_CD":"01","ORD_QTY":""}`, false},
			{`{"RVSE_CNCL_DVSN_CD":"01","ORD_QTY":"-3"}`, false},
			{`{"rvse_cncl_dvsn_cd":"01","ord_qty":"0"}`, false},
			{`{"RVSE_CNCL_DVSN_CD":"01","ORD_QTY":"5"}`, true},
			{`{"rvse_cncl_dvsn_cd":"01","ord_qty":"5"}`, true},
		} {
			_, _, _, err := prepareOrderProxyPayload([]byte(tc.body), path, "prod", TRID{Real: "TTTT1004U"})
			if (err == nil) != tc.ok {
				t.Errorf("%s %s: ok=%v err=%v", path, tc.body, tc.ok, err)
			}
		}
	}
	// vps unsupported check still takes precedence for the daytime API.
	_, _, _, err := prepareOrderProxyPayload([]byte(`{"RVSE_CNCL_DVSN_CD":"02","ORD_QTY":"5"}`), "/uapi/overseas-stock/v1/trading/daytime-order-rvsecncl", "vps", TRID{Real: "TTTS6038U"})
	if err == nil || !strings.Contains(err.Error(), "vps") {
		t.Errorf("daytime cancel vps must be rejected as unsupported, got %v", err)
	}
}
