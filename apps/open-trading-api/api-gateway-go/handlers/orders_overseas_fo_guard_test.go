package handlers

import (
	"strings"
	"testing"
)

func newOverseasFOGuardEnv(t *testing.T) *uoEnv {
	t.Helper()
	e := newUOEnv(t)
	RegisterOverseasStockOrderGenerated(e.app.Group("/api/overseas-stock/order", RequireExecutionProvider(e.d)), e.d)
	return e
}

const overseasFOGuardMessage = "해외 선물·옵션 상품은 해외 주식 주문으로 전송할 수 없습니다"

// Overseas futures master codes must be refused with 422 on every overseas stock
// order entry point, for every broker, before anything is transmitted.
func TestOverseasStockOrderPathsRejectOverseasFOWithoutSending(t *testing.T) {
	e := newOverseasFOGuardEnv(t)
	writeOverseasFOMaster(t, e.d.DataRoot, []OverseasFOMaster{{Symbol: "NQZ26"}, {Symbol: "CUSN23"}, {Symbol: "6EZ26"}})
	for _, provider := range []string{"kis", "kiwoom", "ls", "toss"} {
		for _, code := range []string{"NQZ26", "CUSN23", "6EZ26"} {
			requests := []struct {
				name, path string
				body       map[string]any
			}{
				{"unified execute", "/api/orders/execute", uoUSExecute(map[string]any{"stock_code": code})},
				{"unified modify", "/api/orders/modify", map[string]any{"market": "us", "order_no": "0001", "stock_code": code, "qty": 1, "price": 10.5, "venue": "NASD", "action": "BUY"}},
				{"order", "/api/overseas-stock/order/order", map[string]any{"PDNO": code, "OVRS_EXCG_CD": "NASD", "ORD_QTY": "1", "OVRS_ORD_UNPR": "10", "ORD_DVSN": "00", "ord_dv": "buy"}},
				{"daytime-order", "/api/overseas-stock/order/daytime-order", map[string]any{"pdno": code, "OVRS_EXCG_CD": "NASD", "ORD_QTY": "1", "OVRS_ORD_UNPR": "10", "ORD_DVSN": "00", "order_dv": "buy"}},
				{"order-resv", "/api/overseas-stock/order/order-resv", map[string]any{"PDNO": code, "OVRS_EXCG_CD": "NASD", "FT_ORD_QTY": "1", "FT_ORD_UNPR3": "10", "ORD_DVSN": "00", "ord_dv": "usBuy"}},
				{"order-rvsecncl modify", "/api/overseas-stock/order/order-rvsecncl", map[string]any{"PDNO": code, "OVRS_EXCG_CD": "NASD", "ORGN_ODNO": "0001", "RVSE_CNCL_DVSN_CD": "01", "ORD_QTY": "1", "OVRS_ORD_UNPR": "10"}},
			}
			for _, rq := range requests {
				status, _, raw := uoDo(t, e.app, "POST", rq.path, provider, rq.body)
				if status != 422 || !strings.Contains(string(raw), overseasFOGuardMessage) {
					t.Fatalf("%s %s %s: status=%d body=%s", provider, rq.name, code, status, raw)
				}
			}
		}
	}
	if e.proxyCalls.Load() != 0 || e.kiwoomCalls.Load() != 0 || e.tossCalls.Load() != 0 {
		t.Fatalf("order was transmitted: core=%d kiwoom=%d toss=%d", e.proxyCalls.Load(), e.kiwoomCalls.Load(), e.tossCalls.Load())
	}
}

// Plain cancels and reservation cancels are not blocked for an overseas futures code.
func TestOverseasStockPlainCancelNotBlockedForOverseasFOCode(t *testing.T) {
	e := newOverseasFOGuardEnv(t)
	writeOverseasFOMaster(t, e.d.DataRoot, []OverseasFOMaster{{Symbol: "NQZ26"}})
	body := map[string]any{"PDNO": "NQZ26", "OVRS_EXCG_CD": "NASD", "ORGN_ODNO": "0001", "RVSE_CNCL_DVSN_CD": "02", "ORD_QTY": "1", "OVRS_ORD_UNPR": "0"}
	if status, _, raw := uoDo(t, e.app, "POST", "/api/overseas-stock/order/order-rvsecncl", "kis", body); status == 422 && strings.Contains(string(raw), overseasFOGuardMessage) {
		t.Fatalf("plain cancel was blocked: %s", raw)
	}
	resv := map[string]any{"PDNO": "NQZ26", "OVRS_EXCG_CD": "NASD", "RSVN_ORD_RCIT_DT": "20261211", "OVRS_RSVN_ODNO": "1"}
	if status, _, raw := uoDo(t, e.app, "POST", "/api/overseas-stock/order/order-resv-ccnl", "kis", resv); status == 422 && strings.Contains(string(raw), overseasFOGuardMessage) {
		t.Fatalf("reservation cancel was blocked: %s", raw)
	}
	cancel := map[string]any{"market": "us", "order_no": "0001", "stock_code": "NQZ26", "venue": "NASD", "qty": 1, "action": "BUY", "dry_run": true}
	if status, _, raw := uoDo(t, e.app, "POST", "/api/orders/cancel", "kis", cancel); status == 422 && strings.Contains(string(raw), overseasFOGuardMessage) {
		t.Fatalf("unified cancel was blocked: %s", raw)
	}
}

// Mixed symbol keys must never let a stock code hide a futures code (map order is random).
func TestOverseasStockOrderGuardChecksEverySymbolKeyAndDaytimeRevise(t *testing.T) {
	e := newOverseasFOGuardEnv(t)
	writeOverseasFOMaster(t, e.d.DataRoot, []OverseasFOMaster{{Symbol: "NQZ26"}})
	for i := 0; i < 20; i++ {
		for _, provider := range []string{"kis", "kiwoom", "ls", "toss"} {
			body := map[string]any{"PDNO": "NQZ26", "symbol": "AAPL", "stock_code": "MSFT", "OVRS_EXCG_CD": "NASD", "ORD_QTY": "1", "OVRS_ORD_UNPR": "10", "ORD_DVSN": "00", "ord_dv": "buy"}
			status, _, raw := uoDo(t, e.app, "POST", "/api/overseas-stock/order/order", provider, body)
			if status != 422 || !strings.Contains(string(raw), overseasFOGuardMessage) {
				t.Fatalf("%s mixed keys: status=%d body=%s", provider, status, raw)
			}
		}
	}
	for _, provider := range []string{"kis", "kiwoom", "ls", "toss"} {
		modify := map[string]any{"PDNO": "NQZ26", "OVRS_EXCG_CD": "NASD", "ORGN_ODNO": "0001", "RVSE_CNCL_DVSN_CD": "01", "ORD_QTY": "1", "OVRS_ORD_UNPR": "10"}
		status, _, raw := uoDo(t, e.app, "POST", "/api/overseas-stock/order/daytime-order-rvsecncl", provider, modify)
		if status != 422 || !strings.Contains(string(raw), overseasFOGuardMessage) {
			t.Fatalf("%s daytime revise: status=%d body=%s", provider, status, raw)
		}
	}
	if e.proxyCalls.Load() != 0 || e.kiwoomCalls.Load() != 0 || e.tossCalls.Load() != 0 {
		t.Fatalf("order was transmitted: core=%d kiwoom=%d toss=%d", e.proxyCalls.Load(), e.kiwoomCalls.Load(), e.tossCalls.Load())
	}
	cancel := map[string]any{"PDNO": "NQZ26", "OVRS_EXCG_CD": "NASD", "ORGN_ODNO": "0001", "RVSE_CNCL_DVSN_CD": "02", "ORD_QTY": "1", "OVRS_ORD_UNPR": "0"}
	if status, _, raw := uoDo(t, e.app, "POST", "/api/overseas-stock/order/daytime-order-rvsecncl", "kis", cancel); status == 422 && strings.Contains(string(raw), overseasFOGuardMessage) {
		t.Fatalf("daytime cancel was blocked: %s", raw)
	}
}

// KIS proxies flatten a {"request": {...}} wrapper, and a non-string
// RVSE_CNCL_DVSN_CD must never be read as a plain cancel.
func TestOverseasStockOrderGuardBlocksWrappedRequestAndNonStringCancel(t *testing.T) {
	e := newOverseasFOGuardEnv(t)
	writeOverseasFOMaster(t, e.d.DataRoot, []OverseasFOMaster{{Symbol: "NQZ26"}})
	post := func(op string, body map[string]any) (int, string) {
		status, _, raw := uoDo(t, e.app, "POST", "/api/overseas-stock/order/"+op, "kis", body)
		return status, string(raw)
	}
	inner := func(extra map[string]any) map[string]any {
		m := map[string]any{"PDNO": "NQZ26", "OVRS_EXCG_CD": "NASD", "ORD_QTY": "1", "OVRS_ORD_UNPR": "10", "ORGN_ODNO": "0001"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	blocked := func(label, op string, body map[string]any) {
		t.Helper()
		if status, raw := post(op, body); status != 422 || !strings.Contains(raw, overseasFOGuardMessage) {
			t.Fatalf("%s %s: status=%d body=%s", label, op, status, raw)
		}
	}
	for _, op := range []string{"order", "daytime-order", "order-resv"} {
		blocked("wrapped", op, map[string]any{"request": inner(nil)})
	}
	for _, op := range []string{"order-rvsecncl", "daytime-order-rvsecncl"} {
		blocked("wrapped revise", op, map[string]any{"request": inner(map[string]any{"RVSE_CNCL_DVSN_CD": "01"})})
		blocked("mixed non-string", op, inner(map[string]any{"RVSE_CNCL_DVSN_CD": "02", "rvse_cncl_dvsn_cd": 1}))
	}
	blocked("numeric cancel code", "order-rvsecncl", inner(map[string]any{"RVSE_CNCL_DVSN_CD": 2}))
	blocked("numeric cancel code", "daytime-order-rvsecncl", inner(map[string]any{"RVSE_CNCL_DVSN_CD": 2}))
	if e.proxyCalls.Load() != 0 || e.kiwoomCalls.Load() != 0 || e.tossCalls.Load() != 0 {
		t.Fatalf("order was transmitted: core=%d kiwoom=%d toss=%d", e.proxyCalls.Load(), e.kiwoomCalls.Load(), e.tossCalls.Load())
	}
	for _, op := range []string{"order-rvsecncl", "daytime-order-rvsecncl"} {
		if status, raw := post(op, map[string]any{"request": inner(map[string]any{"RVSE_CNCL_DVSN_CD": "02"})}); status == 422 && strings.Contains(raw, overseasFOGuardMessage) {
			t.Fatalf("wrapped plain cancel blocked on %s: %s", op, raw)
		}
	}
	resv := map[string]any{"request": map[string]any{"PDNO": "NQZ26", "OVRS_EXCG_CD": "NASD", "RSVN_ORD_RCIT_DT": "20261211", "OVRS_RSVN_ODNO": "1"}}
	if status, raw := post("order-resv-ccnl", resv); status == 422 && strings.Contains(raw, overseasFOGuardMessage) {
		t.Fatalf("wrapped reservation cancel blocked: %s", raw)
	}
}
