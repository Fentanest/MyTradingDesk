package handlers

import "testing"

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
	if realTRID != "OTFM3003U" || paperTRID != "OTFM3003U" {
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
