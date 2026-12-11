package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeProductGuardCatalog(t *testing.T, root, name string, rows any) {
	t.Helper()
	dir := filepath.Join(root, "shared", "catalog", "kr")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rows)
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o640); err != nil {
		t.Fatal(err)
	}
}

func writeProductGuardSymbols(t *testing.T, root string) {
	t.Helper()
	writeProductGuardCatalog(t, root, "symbols.json", []Symbol{
		{Code: "005930", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"},
		{Code: "0001A0", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"},
		{Code: "58X001", Market: "KOSPI", ETFGubun: "1", SecurityGroup: "02"},
	})
}

// ELW / bond / futures-options codes must be refused with 422 on every domestic
// order entry point before anything reaches the core engine or a broker.
func TestDomesticOrderPathsRejectNonStockProductsWithoutSending(t *testing.T) {
	e := newUOEnv(t)
	root := e.d.DataRoot
	writeProductGuardSymbols(t, root)
	writeELWCatalog(t, root, []DomesticELWMaster{{Code: "57JBHH", StandardCode: "KRA57JBHH000", Name: "테스트ELW"}})
	writeProductGuardCatalog(t, root, "domestic-fo.json", []DomesticFOMaster{
		{Code: "101W09", Name: "테스트선물"}, {Code: "201W09440", Name: "테스트옵션"},
	})
	cases := []struct{ code, want string }{
		{"57JBHH", "ELW 상품은 국내 주식 주문으로 전송할 수 없습니다"},
		{"KRA57JBHH000", "ELW 상품은 국내 주식 주문으로 전송할 수 없습니다"},
		{"A57JBHH", "ELW 상품은 국내 주식 주문으로 전송할 수 없습니다"},
		{"KR2033022D33", "국내 채권 상품은 국내 주식 주문으로 전송할 수 없습니다"},
		{"101W09", "국내 선물·옵션 상품은 국내 주식 주문으로 전송할 수 없습니다"},
		{"201W09440", "국내 선물·옵션 상품은 국내 주식 주문으로 전송할 수 없습니다"},
	}
	for _, tc := range cases {
		requests := []struct {
			name, path string
			body       map[string]any
		}{
			{"legacy execute", "/api/domestic-stock/order/execute", map[string]any{"stock_code": tc.code, "action": "BUY", "order_type": "limit", "price": 1000, "quantity": 1}},
			{"unified execute", "/api/orders/execute", map[string]any{"market": "kr", "stock_code": tc.code, "action": "BUY", "order_type": "limit", "price": 1000, "quantity": 1}},
			{"legacy modify", "/api/domestic-stock/order/cancel", map[string]any{"order_no": "0001", "stock_code": tc.code, "qty": 1, "price": 1000, "rvse_cncl_dvsn_cd": "01", "ord_dvsn": "00", "action": "BUY", "order_type": "limit"}},
			{"unified modify", "/api/orders/modify", map[string]any{"market": "kr", "order_no": "0001", "stock_code": tc.code, "qty": 1, "price": 1000, "ord_dvsn": "00", "action": "BUY", "order_type": "limit"}},
			{"order-cash", "/api/domestic-stock/order/order-cash", map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "PDNO": tc.code, "ORD_DVSN": "00", "ORD_QTY": "1", "ORD_UNPR": "1000", "ord_dv": "buy"}},
		}
		for _, rq := range requests {
			status, _, raw := uoDo(t, e.app, "POST", rq.path, "kis", rq.body)
			if status != 422 || !strings.Contains(string(raw), tc.want) {
				t.Fatalf("%s %s: status=%d body=%s", rq.name, tc.code, status, raw)
			}
		}
	}
	if e.proxyCalls.Load() != 0 || e.kiwoomCalls.Load() != 0 || e.tossCalls.Load() != 0 {
		t.Fatalf("order was transmitted: core=%d kiwoom=%d toss=%d", e.proxyCalls.Load(), e.kiwoomCalls.Load(), e.tossCalls.Load())
	}
}

func TestDomesticOrderPlainCancelStillAllowedForProductCode(t *testing.T) {
	e := newUOEnv(t)
	e.d.OrderAuthority = fixedOrderTestAuthority()
	writeELWCatalog(t, e.d.DataRoot, []DomesticELWMaster{{Code: "57JBHH", Name: "테스트ELW"}})
	status, _, raw := uoDo(t, e.app, "POST", "/api/domestic-stock/order/cancel", "kis",
		map[string]any{"order_no": "0001", "stock_code": "57JBHH", "qty": 1, "price": 1000, "rvse_cncl_dvsn_cd": "02", "dry_run": true})
	if status != 200 {
		t.Fatalf("plain cancel was blocked: %d %s", status, raw)
	}
	// Proxy order-rvsecncl modify ("01") must still block ELW with 422, while
	// plain cancel ("02") and reservation cancel (CTSC0009U) stay allowed.
	status, _, raw = uoDo(t, e.app, "POST", "/api/domestic-stock/order/order-rvsecncl", "kis",
		map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "PDNO": "57JBHH", "RVSE_CNCL_DVSN_CD": "01", "ORD_DVSN": "00", "ORD_QTY": "1", "ORD_UNPR": "1000"})
	if status != 422 || !strings.Contains(string(raw), "ELW 상품은 국내 주식 주문으로 전송할 수 없습니다") {
		t.Fatalf("proxy revise was not blocked: %d %s", status, raw)
	}
	if e.proxyCalls.Load() != 0 {
		t.Fatalf("blocked proxy revise reached core: %d", e.proxyCalls.Load())
	}
	status, _, raw = uoDo(t, e.app, "POST", "/api/domestic-stock/order/order-rvsecncl", "kis",
		map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "PDNO": "57JBHH", "RVSE_CNCL_DVSN_CD": "02", "ORD_DVSN": "00", "ORD_QTY": "1", "ORD_UNPR": "0"})
	if status != 200 {
		t.Fatalf("proxy plain cancel was blocked: %d %s", status, raw)
	}
	status, _, raw = uoDo(t, e.app, "POST", "/api/domestic-stock/order/order-resv-rvsecncl", "kis",
		map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "PDNO": "57JBHH", "ord_type": "cancel"})
	if status != 200 {
		t.Fatalf("proxy reservation cancel was blocked: %d %s", status, raw)
	}
	status, _, raw = uoDo(t, e.app, "POST", "/api/domestic-stock/order/order-resv-rvsecncl", "kis",
		map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "PDNO": "57JBHH", "ord_type": "modify"})
	if status != 422 || !strings.Contains(string(raw), "ELW 상품은 국내 주식 주문으로 전송할 수 없습니다") {
		t.Fatalf("proxy reservation modify was not blocked: %d %s", status, raw)
	}
}

// Without elw.json, ELW-shaped codes fail closed unless the stock master lists them.
func TestRejectUnsupportedDomesticOrderProductFailsClosedWithoutELWMaster(t *testing.T) {
	root := t.TempDir()
	writeProductGuardSymbols(t, root)
	d := &Deps{DataRoot: root}
	for _, code := range []string{"57JBHH", "58J297", "52K577", "a57jbhh"} {
		err := rejectUnsupportedDomesticOrderProduct(d, code)
		if err == nil || !strings.Contains(err.Error(), "ELW 마스터가 확인되지 않아") {
			t.Fatalf("%s: expected fail-closed, got %v", code, err)
		}
	}
	for _, code := range []string{"005930", "069500", "500001", "0001A0", "Q500001", "58X001"} {
		if err := rejectUnsupportedDomesticOrderProduct(d, code); err != nil {
			t.Fatalf("%s: expected pass, got %v", code, err)
		}
	}
	if err := rejectUnsupportedDomesticOrderProduct(d, "KR2033022D33"); err == nil || !strings.Contains(err.Error(), "채권") {
		t.Fatalf("bond pattern must be rejected: %v", err)
	}
}

// A stale elw.json (collected, but missing a newly listed ELW) must still block
// ELW-shaped codes that the stock master does not list, on every order path.
func TestDomesticOrderPathsRejectUnlistedELWWithStaleELWMaster(t *testing.T) {
	e := newUOEnv(t)
	e.d.OrderAuthority = fixedOrderTestAuthority()
	root := e.d.DataRoot
	writeProductGuardSymbols(t, root)
	writeELWCatalog(t, root, []DomesticELWMaster{{Code: "57JBHH", Name: "테스트ELW"}})
	const want = "ELW 형식 종목이 상장 주식 마스터에서 확인되지 않아"
	code := "58J999"
	requests := []struct {
		name, path string
		body       map[string]any
	}{
		{"legacy execute", "/api/domestic-stock/order/execute", map[string]any{"stock_code": code, "action": "BUY", "order_type": "limit", "price": 1000, "quantity": 1}},
		{"unified execute", "/api/orders/execute", map[string]any{"market": "kr", "stock_code": code, "action": "BUY", "order_type": "limit", "price": 1000, "quantity": 1}},
		{"legacy modify", "/api/domestic-stock/order/cancel", map[string]any{"order_no": "0001", "stock_code": code, "qty": 1, "price": 1000, "rvse_cncl_dvsn_cd": "01", "ord_dvsn": "00", "action": "BUY", "order_type": "limit"}},
		{"unified modify", "/api/orders/modify", map[string]any{"market": "kr", "order_no": "0001", "stock_code": code, "qty": 1, "price": 1000, "ord_dvsn": "00", "action": "BUY", "order_type": "limit"}},
		{"order-cash", "/api/domestic-stock/order/order-cash", map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "PDNO": code, "ORD_DVSN": "00", "ORD_QTY": "1", "ORD_UNPR": "1000", "ord_dv": "buy"}},
	}
	for _, rq := range requests {
		status, _, raw := uoDo(t, e.app, "POST", rq.path, "kis", rq.body)
		if status != 422 || !strings.Contains(string(raw), want) {
			t.Fatalf("%s %s: status=%d body=%s", rq.name, code, status, raw)
		}
	}
	if e.proxyCalls.Load() != 0 || e.kiwoomCalls.Load() != 0 || e.tossCalls.Load() != 0 {
		t.Fatalf("order was transmitted: core=%d kiwoom=%d toss=%d", e.proxyCalls.Load(), e.kiwoomCalls.Load(), e.tossCalls.Load())
	}
	d := &Deps{DataRoot: root}
	if err := rejectUnsupportedDomesticOrderProduct(d, code); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: expected stale-master block, got %v", code, err)
	}
	for _, listed := range []string{"58X001", "005930"} {
		if err := rejectUnsupportedDomesticOrderProduct(d, listed); err != nil {
			t.Fatalf("%s: listed stock must pass with stale ELW master, got %v", listed, err)
		}
		status, _, raw := uoDo(t, e.app, "POST", "/api/domestic-stock/order/execute", "kis",
			map[string]any{"stock_code": listed, "action": "BUY", "order_type": "limit", "price": 70000, "quantity": 1, "dry_run": true})
		if status != 200 {
			t.Fatalf("%s: listed stock blocked with stale ELW master: %d %s", listed, status, raw)
		}
	}
}

func TestDomesticExecuteDryRunStillPassesForListedStock(t *testing.T) {
	e := newUOEnv(t)
	e.d.OrderAuthority = fixedOrderTestAuthority()
	writeProductGuardSymbols(t, e.d.DataRoot)
	status, _, raw := uoDo(t, e.app, "POST", "/api/domestic-stock/order/execute", "kis",
		map[string]any{"stock_code": "005930", "action": "BUY", "order_type": "limit", "price": 70000, "quantity": 1, "dry_run": true})
	if status != 200 {
		t.Fatalf("listed stock was blocked: %d %s", status, raw)
	}
}

// Raw domestic proxy non-cancel mutations (new/revise/reserve) without PDNO
// cannot prove the product family and must fail closed with 422 before sending.
// Plain cancels without PDNO stay allowed so existing orders remain cancellable.
func TestDomesticProxyNonCancelWithoutPDNOFailsClosed422(t *testing.T) {
	e := newUOEnv(t)
	e.d.OrderAuthority = fixedOrderTestAuthority()
	const want = "국내 주식 주문 요청에 종목코드(PDNO)가 필요합니다"
	blocked := []struct {
		name, path string
		body       map[string]any
	}{
		{"order-rvsecncl modify", "/api/domestic-stock/order/order-rvsecncl", map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "RVSE_CNCL_DVSN_CD": "01", "ORD_DVSN": "00", "ORD_QTY": "1", "ORD_UNPR": "1000"}},
		{"order-rvsecncl blank PDNO", "/api/domestic-stock/order/order-rvsecncl", map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "PDNO": "   ", "RVSE_CNCL_DVSN_CD": "01", "ORD_DVSN": "00", "ORD_QTY": "1", "ORD_UNPR": "1000"}},
		{"order-cash new", "/api/domestic-stock/order/order-cash", map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "ORD_DVSN": "00", "ORD_QTY": "1", "ORD_UNPR": "1000", "ord_dv": "buy"}},
		{"order-resv reserve", "/api/domestic-stock/order/order-resv", map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "ORD_DVSN": "00", "ORD_QTY": "1", "ORD_UNPR": "1000"}},
		{"order-resv-rvsecncl modify", "/api/domestic-stock/order/order-resv-rvsecncl", map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "ord_type": "modify"}},
	}
	for _, rq := range blocked {
		status, _, raw := uoDo(t, e.app, "POST", rq.path, "kis", rq.body)
		if status != 422 || !strings.Contains(string(raw), want) {
			t.Fatalf("%s: expected 422 fail-closed, got %d %s", rq.name, status, raw)
		}
	}
	if e.proxyCalls.Load() != 0 || e.kiwoomCalls.Load() != 0 || e.tossCalls.Load() != 0 {
		t.Fatalf("missing-PDNO non-cancel reached broker/core: core=%d kiwoom=%d toss=%d", e.proxyCalls.Load(), e.kiwoomCalls.Load(), e.tossCalls.Load())
	}
	allowed := []struct {
		name, path string
		body       map[string]any
	}{
		{"order-rvsecncl cancel", "/api/domestic-stock/order/order-rvsecncl", map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "RVSE_CNCL_DVSN_CD": "02", "ORD_DVSN": "00", "ORD_QTY": "1", "ORD_UNPR": "0"}},
		{"order-resv-rvsecncl cancel", "/api/domestic-stock/order/order-resv-rvsecncl", map[string]any{"CANO": "12345678", "ACNT_PRDT_CD": "01", "ord_type": "cancel"}},
	}
	for _, rq := range allowed {
		status, _, raw := uoDo(t, e.app, "POST", rq.path, "kis", rq.body)
		if status != 200 {
			t.Fatalf("%s: plain cancel without PDNO was blocked: %d %s", rq.name, status, raw)
		}
	}
}
