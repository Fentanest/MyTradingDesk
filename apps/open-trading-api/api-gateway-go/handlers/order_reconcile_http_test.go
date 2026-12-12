package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func reconcileHTTPFixture(t *testing.T) (*fiber.App, *Deps, []byte) {
	t.Helper()
	root := t.TempDir()
	key := bytes.Repeat([]byte("k"), 32)
	control, _ := newTestOperatorControl(t)
	d := &Deps{DataRoot: root, FillStream: &FillStreamControl{key: key}, Operator: control}
	d.OrderReconcile = NewOrderReconcileService(root)
	app := fiber.New()
	RegisterOrderReconcileInternal(app, d)
	RegisterSystemOps(app.Group("/api/system/ops", control.RequireOperator), d)
	return app, d, key
}

func signedReconcileRequest(method, url string, key []byte, payload []byte, purposeKey []byte) *http.Request {
	req := httptest.NewRequest(method, url, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	signed := payload
	if method == http.MethodGet {
		signed = []byte(req.URL.RawQuery)
	}
	req.Header.Set(orderInputSignature, orderguard.Sign(purposeKey, orderInputPurpose, signed))
	return req
}

func TestH2AdminRoutesRejectNonOperator(t *testing.T) {
	app, _, _ := reconcileHTTPFixture(t)
	for _, path := range []string{"/api/system/ops/order-reconcile/operations"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		resp, _ := app.Test(req, -1)
		if resp.StatusCode != 401 && resp.StatusCode != 403 {
			t.Fatalf("anonymous %s -> %d", path, resp.StatusCode)
		}
		req = httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer wrong")
		if resp, _ = app.Test(req, -1); resp.StatusCode != 401 && resp.StatusCode != 403 {
			t.Fatalf("wrong token %s -> %d", path, resp.StatusCode)
		}
	}
	for _, path := range []string{"/api/system/ops/order-reconcile/resume", "/api/system/ops/order-reconcile/run", "/api/system/ops/order-reconcile/operations/op1/close"} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		if resp, _ := app.Test(req, -1); resp.StatusCode != 401 && resp.StatusCode != 403 {
			t.Fatalf("anonymous POST %s -> %d", path, resp.StatusCode)
		}
	}
	if resp, _ := operatorJSONRequest(t, app, http.MethodGet, "/api/system/ops/order-reconcile/operations", map[string]any{}, ""); resp.StatusCode != 200 {
		t.Fatalf("operator list -> %d", resp.StatusCode)
	}
}

func TestInternalReconcileHMACPurposeAndPendingWire(t *testing.T) {
	app, d, key := reconcileHTTPFixture(t)
	reg := []byte(`{"operation_id":"op1","root_id":"op1","operation":"new","actor":"watch_bot","user_id":"u1","job_id":"j1","provider":"kis","profile":"prod","account_ref":"a1b2c3d4e5f60708","market":"kr","symbol":"005930","side":"BUY","quantity":"10","price":"70000","trading_date":"20261211"}`)
	resp, _ := app.Test(signedReconcileRequest(http.MethodPost, "/internal/watch-bot/order-reconcile/register", key, reg, bytes.Repeat([]byte("x"), 32)), -1)
	if resp.StatusCode != 403 {
		t.Fatalf("forged signature -> %d", resp.StatusCode)
	}
	resp, _ = app.Test(signedReconcileRequest(http.MethodPost, "/internal/watch-bot/order-reconcile/register", key, reg, key), -1)
	if resp.StatusCode != 200 {
		t.Fatalf("watchbot-input:v1 signature rejected -> %d", resp.StatusCode)
	}
	res := []byte(`{"operation_id":"op1","send_state":"true","c1_outcome":"unknown","c1_code":"","broker_order_no":"100","organization_no":"","evidence_ref":"gateway:x.bin","evidence_sha256":"` + reconcileDigest([]byte("x")) + `","raw_evidence_error":""}`)
	if resp, _ = app.Test(signedReconcileRequest(http.MethodPost, "/internal/watch-bot/order-reconcile/result", key, res, key), -1); resp.StatusCode != 200 {
		t.Fatalf("result -> %d", resp.StatusCode)
	}
	// Decide an operator closure so a decision exists for the pull.
	evDir := filepath.Join(d.DataRoot, "order-reconcile-evidence")
	_ = os.MkdirAll(evDir, 0700)
	_ = os.WriteFile(filepath.Join(evDir, "x.bin"), []byte("x"), 0600)
	ev := []byte(`{"order_no":"100","ordered_qty":"10"}`)
	_ = os.WriteFile(filepath.Join(evDir, "found.json"), ev, 0600)
	if _, err := d.OrderReconcile.CloseOperation(d, "op1", ReconcileCloseInput{Assertion: "order_found_with_number", EvidenceRef: "gateway:found.json", EvidenceSHA256: reconcileDigest(ev), Reason: "확인", OrderNo: "100", Quantity: "10"}); err != nil {
		t.Fatal(err)
	}
	query := "user_id=u1&job_id=j1&provider=kis&profile=prod&market=kr"
	req := signedReconcileRequest(http.MethodGet, "/internal/watch-bot/order-reconcile/pending?"+query, key, nil, key)
	resp, _ = app.Test(req, -1)
	if resp.StatusCode != 200 {
		t.Fatalf("pending -> %d", resp.StatusCode)
	}
	var body struct {
		Operations []map[string]json.RawMessage `json:"operations"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || len(body.Operations) != 1 {
		t.Fatalf("pending body: %v %v", err, body)
	}
	for _, field := range []string{"operation_id", "symbol", "market", "trading_date", "decision_revision", "owner_accounting_revision", "order_no", "input", "decision", "filled_qty", "cumulative_amount"} {
		if _, ok := body.Operations[0][field]; !ok {
			t.Fatalf("pending DTO lacks %s", field)
		}
	}
	// A watch-bot closure is not resumable until the owner ACKs it (D1).
	locks := d.OrderReconcile.SymbolLocks()
	if len(locks) != 1 || locks[0].Resumable {
		t.Fatalf("lock resumable before owner ACK: %+v", locks)
	}
	ack := []byte(`{"operation_id":"op1","decision_revision":` + string(body.Operations[0]["decision_revision"]) + `,"owner_accounting_revision":5,"order_no":"100","cumulative_cursor":"10","cumulative_amount":"700000","applied_at":"2026-12-11T09:00:00Z"}`)
	if resp, _ = app.Test(signedReconcileRequest(http.MethodPost, "/internal/watch-bot/order-reconcile/ack", key, ack, key), -1); resp.StatusCode != 200 {
		t.Fatalf("ack -> %d", resp.StatusCode)
	}
	if locks = d.OrderReconcile.SymbolLocks(); !locks[0].Resumable {
		t.Fatalf("lock must become resumable after ACK: %+v", locks)
	}
	resp, _ = app.Test(signedReconcileRequest(http.MethodGet, "/internal/watch-bot/order-reconcile/pending?"+query, key, nil, key), -1)
	var again struct {
		Operations []map[string]json.RawMessage `json:"operations"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&again)
	if len(again.Operations) != 0 {
		t.Fatal("ACKed operation must not be pulled again")
	}
}

func TestUnregisteredCancelKeepsEvidenceAndActor(t *testing.T) {
	app, d, key := reconcileHTTPFixture(t)
	body := []byte(`{"operation_id":"c1","user_id":"u1","job_id":"j1","provider":"kis","profile":"prod","account_ref":"a1b2c3d4e5f60708","market":"kr","symbol":"005930","trading_date":"20261211","original_order_no":"9","c1_outcome":"unknown","broker_order_no":"","evidence_ref":"n18:` + string(bytes.Repeat([]byte("a"), 64)) + `","evidence_sha256":"` + string(bytes.Repeat([]byte("b"), 64)) + `"}`)
	resp, _ := app.Test(signedReconcileRequest(http.MethodPost, "/internal/watch-bot/order-reconcile/unregistered-cancel", key, body, key), -1)
	if resp.StatusCode != 200 {
		t.Fatalf("unregistered-cancel -> %d", resp.StatusCode)
	}
	op, ok := d.OrderReconcile.Operation("c1")
	if !ok || op.Actor != "watch_bot" || op.EvidenceRef == "" || op.OriginalOrderNo != "9" || op.C1Outcome != "unknown" {
		t.Fatalf("unregistered cancel lost fields: %+v", op)
	}
}

func TestD2SingleSendFailureLocksSymbolOnlyWriteFailureHaltsConnection(t *testing.T) {
	root := t.TempDir()
	d := &Deps{DataRoot: root}
	d.OrderReconcile = NewOrderReconcileService(root)
	t.Cleanup(d.OrderReconcile.Close)
	if err := reconcileReg(t, d.OrderReconcile, "op1", reconcileOperationNew, "005930"); err != nil {
		t.Fatal(err)
	}
	d.recordReconcileTransportFailure("op1")
	var blocked *ReconcileBlocked
	if err := reconcileReg(t, d.OrderReconcile, "op2", reconcileOperationNew, "000660"); err != nil {
		t.Fatalf("other symbol must stay open after a single transport failure: %v", err)
	}
	if err := reconcileReg(t, d.OrderReconcile, "op3", reconcileOperationNew, "005930"); !errors.As(err, &blocked) || blocked.Code != reconcileCodeSymbolLocked {
		t.Fatalf("same symbol must be locked: %v", err)
	}
	// Evidence write failure: make the evidence directory unwritable.
	_ = os.RemoveAll(filepath.Join(root, "order-reconcile-evidence"))
	if err := os.WriteFile(filepath.Join(root, "order-reconcile-evidence"), []byte("not a dir"), 0600); err != nil {
		t.Fatal(err)
	}
	d.recordReconcileTransportFailure("op2")
	if err := reconcileReg(t, d.OrderReconcile, "op4", reconcileOperationNew, "035720"); !errors.As(err, &blocked) || blocked.Code != reconcileCodeConnectionHalt {
		t.Fatalf("evidence write failure must halt the connection: %v", err)
	}
}

type fakeReconcileSource struct {
	calls int
	rows  []map[string]json.RawMessage
	err   error
}

func (f *fakeReconcileSource) Fetch(_ context.Context, provider, profile, accountRef, market string) (ReconcileFetchResult, error) {
	f.calls++
	if f.err != nil {
		return ReconcileFetchResult{ErrorLabel: "내역 확인 실패"}, f.err
	}
	return ReconcileFetchResult{Complete: true, Scope: provider + "|" + profile + "|" + accountRef + "|" + market,
		Pages: []reconcile.Page{{Profile: "kis_kr_history", Rows: f.rows}}}, nil
}

func rowOf(pairs ...string) map[string]json.RawMessage {
	row := map[string]json.RawMessage{}
	for i := 0; i+1 < len(pairs); i += 2 {
		raw, _ := json.Marshal(pairs[i+1])
		row[pairs[i]] = raw
	}
	return row
}

func TestRunnerSingleRoundKeepsUnresolvedOnErrorAndReopensAfterOperatorClose(t *testing.T) {
	root := t.TempDir()
	d := &Deps{DataRoot: root}
	s := NewOrderReconcileService(root)
	d.OrderReconcile = s
	if err := reconcileReg(t, s, "op1", reconcileOperationNew, "005930"); err != nil {
		t.Fatal(err)
	}
	evDir := filepath.Join(root, "order-reconcile-evidence")
	_ = os.MkdirAll(evDir, 0700)
	_ = os.WriteFile(filepath.Join(evDir, "x.bin"), []byte("x"), 0600)
	if _, err := s.RecordResult(ReconcileResultInput{OperationID: "op1", SendState: "unknown", C1Outcome: "unknown", BrokerOrderNo: "100", EvidenceRef: "gateway:x.bin", EvidenceSHA256: reconcileDigest([]byte("x"))}); err != nil {
		t.Fatal(err)
	}
	fake := &fakeReconcileSource{err: errors.New("429")}
	s.SetPageSource(fake)
	_ = s.runner.run(context.Background(), "kis", "prod", "a1b2c3d4e5f60708", "kr")
	op, _ := s.Operation("op1")
	if fake.calls != 1 || op.ReconcileStatus() != reconcileStatusUnresolved || op.QueryStatus != reconcileQueryFailed {
		t.Fatalf("failed round must keep unresolved: calls=%d %s %s", fake.calls, op.ReconcileStatus(), op.QueryStatus)
	}
	// Operator closes "no such order"; a later complete observation shows it.
	none := []byte(`{"complete":true,"candidates":0}`)
	_ = os.WriteFile(filepath.Join(evDir, "none.json"), none, 0600)
	if _, err := s.CloseOperation(d, "op1", ReconcileCloseInput{Assertion: "no_such_order_confirmed", EvidenceRef: "gateway:none.json", EvidenceSHA256: reconcileDigest(none), Reason: "관리자 확인"}); err != nil {
		t.Fatal(err)
	}
	if l := s.SymbolLocks(); len(l) != 1 || !l[0].Resumable {
		t.Fatalf("closed lock should be resumable: %+v", l)
	}
	fake.err = nil
	fake.rows = []map[string]json.RawMessage{rowOf("order_no", "100", "symbol", "005930", "state", "접수", "ordered_qty", "10", "filled_qty", "0", "remaining_qty", "10")}
	if err := s.runner.run(context.Background(), "kis", "prod", "a1b2c3d4e5f60708", "kr"); err != nil {
		t.Fatal(err)
	}
	op, _ = s.Operation("op1")
	if op.ReconcileStatus() != reconcileStatusContradiction || op.ReconcileDecision.LedgerEffect != "reopen" || len(op.Closures) != 1 {
		t.Fatalf("late contradiction must reopen and keep history: %s %+v", op.ReconcileStatus(), op.ReconcileDecision)
	}
	if l := s.SymbolLocks(); !l[0].Locked || l[0].Resumable {
		t.Fatalf("protection must be re-applied: %+v", l)
	}
}

func TestD1TwoUnresolvedKeepLockNonResumableUntilBothDecided(t *testing.T) {
	root := t.TempDir()
	d := &Deps{DataRoot: root}
	s := NewOrderReconcileService(root)
	d.OrderReconcile = s
	evDir := filepath.Join(root, "order-reconcile-evidence")
	_ = os.MkdirAll(evDir, 0700)
	_ = os.WriteFile(filepath.Join(evDir, "x.bin"), []byte("x"), 0600)
	none := []byte(`{"complete":true,"candidates":0}`)
	_ = os.WriteFile(filepath.Join(evDir, "none.json"), none, 0600)
	for _, id := range []string{"op1", "op2"} {
		if id == "op2" {
			// A second unknown on an already locked symbol (cancel is allowed to register).
			if err := reconcileReg(t, s, id, reconcileOperationCancel, "005930"); err != nil {
				t.Fatal(err)
			}
		} else if err := reconcileReg(t, s, id, reconcileOperationNew, "005930"); err != nil {
			t.Fatal(err)
		}
		reconcileUnknown(t, s, id, true)
	}
	closeIn := ReconcileCloseInput{Assertion: "no_such_order_confirmed", EvidenceRef: "gateway:none.json", EvidenceSHA256: reconcileDigest(none), Reason: "확인"}
	if _, err := s.CloseOperation(d, "op1", closeIn); err != nil {
		t.Fatal(err)
	}
	if l := s.SymbolLocks(); l[0].Resumable {
		t.Fatal("one unresolved operation left: lock must not be resumable")
	}
	if _, err := s.CloseOperation(d, "op2", closeIn); err != nil {
		t.Fatal(err)
	}
	if l := s.SymbolLocks(); !l[0].Resumable {
		t.Fatal("all decided: lock should be resumable")
	}
}

func TestEvidenceSupportsRequiresQuantitiesAndF3RejectsExcess(t *testing.T) {
	ev := []byte(`{"order_no":"100","ordered_qty":"10","tot_ccld_qty":"4"}`)
	s := &OrderReconcileService{}
	if ok, _ := s.evidenceSupportsForTest(ev, "filled_qty_confirmed", "100", "4", ""); !ok {
		t.Fatal("matching filled quantity must be supported")
	}
	if ok, _ := s.evidenceSupportsForTest(ev, "filled_qty_confirmed", "100", "5", ""); ok {
		t.Fatal("filled quantity absent from evidence must be rejected")
	}
	if ok, _ := s.evidenceSupportsForTest(ev, "order_found_with_number", "100", "9", ""); ok {
		t.Fatal("ordered quantity mismatch must be rejected")
	}
	// F-3: asserted quantity above the original order becomes a contradiction.
	root := t.TempDir()
	d := &Deps{DataRoot: root}
	svc := NewOrderReconcileService(root)
	_ = reconcileReg(t, svc, "op1", reconcileOperationNew, "005930")
	reconcileUnknown(t, svc, "op1", true)
	evDir := filepath.Join(root, "order-reconcile-evidence")
	_ = os.MkdirAll(evDir, 0700)
	big := []byte(`{"order_no":"100","tot_ccld_qty":"11"}`)
	_ = os.WriteFile(filepath.Join(evDir, "big.json"), big, 0600)
	op, err := svc.CloseOperation(d, "op1", ReconcileCloseInput{Assertion: "filled_qty_confirmed", EvidenceRef: "gateway:big.json", EvidenceSHA256: reconcileDigest(big), Reason: "확인", OrderNo: "100", Quantity: "11"})
	if err == nil && op.ReconcileStatus() != reconcileStatusContradiction {
		t.Fatalf("excess quantity must not close cleanly: %s", op.ReconcileStatus())
	}
}

func TestAdminOperationsDTOContractAndConnectionHaltResumeGuard(t *testing.T) {
	app, d, _ := reconcileHTTPFixture(t)
	if err := reconcileReg(t, d.OrderReconcile, "op-bad", reconcileOperationNew, "005930"); err != nil {
		t.Fatal(err)
	}
	// Damaged evidence halts the entire connection and blocks resume while unresolved.
	if _, err := d.OrderReconcile.RecordResult(ReconcileResultInput{
		OperationID: "op-bad", SendState: "unknown", C1Outcome: "unknown", RawEvidenceError: "evidence_write_failed",
	}); err != nil {
		t.Fatal(err)
	}
	resp, raw := operatorJSONRequest(t, app, http.MethodGet, "/api/system/ops/order-reconcile/operations", map[string]any{}, "")
	if resp.StatusCode != 200 {
		t.Fatalf("admin list -> %d", resp.StatusCode)
	}
	var listed struct {
		ConnectionHalts []ReconcileConnectionHaltDTO `json:"connection_halts"`
		SymbolLocks     []ReconcileSymbolLockDTO     `json:"symbol_locks"`
		Operations      []AdminReconcileOperationDTO `json:"operations"`
	}
	rawBytes, _ := json.Marshal(raw)
	if err := json.Unmarshal(rawBytes, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.ConnectionHalts) != 1 || listed.ConnectionHalts[0].Resumable || listed.ConnectionHalts[0].ReasonLabel == "" || listed.ConnectionHalts[0].ConnectionKey != "kis|prod" {
		t.Fatalf("unresolved damaged-evidence halt must be non-resumable with DTO labels: %+v", listed.ConnectionHalts)
	}
	if len(listed.Operations) != 1 || listed.Operations[0].ReconcileStatus != reconcileStatusUnresolved || listed.Operations[0].StatusLabel == "" {
		t.Fatalf("admin operation DTO missing projected status fields: %+v", listed.Operations)
	}
	if err := d.OrderReconcile.Resume(ReconcileResumeInput{
		Target: "connection_halt", ConnectionKey: "kis|prod", Generation: listed.ConnectionHalts[0].Generation, Reason: "조기 재개 시도",
	}); err == nil {
		t.Fatal("connection halt must not resume while unresolved evidence-damage op exists")
	}
	// Close the damaged-evidence op with verified evidence; then halt becomes resumable.
	evDir := filepath.Join(d.DataRoot, "order-reconcile-evidence")
	_ = os.MkdirAll(evDir, 0700)
	none := []byte(`{"complete":true,"candidates":0}`)
	_ = os.WriteFile(filepath.Join(evDir, "none.json"), none, 0600)
	if _, err := d.OrderReconcile.CloseOperation(d, "op-bad", ReconcileCloseInput{
		Assertion: "no_such_order_confirmed", EvidenceRef: "gateway:none.json", EvidenceSHA256: reconcileDigest(none), Reason: "관리자 확인",
	}); err != nil {
		t.Fatal(err)
	}
	resp, raw = operatorJSONRequest(t, app, http.MethodGet, "/api/system/ops/order-reconcile/operations", map[string]any{}, "")
	listed.ConnectionHalts, listed.Operations = nil, nil
	rawBytes, _ = json.Marshal(raw)
	if err := json.Unmarshal(rawBytes, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.ConnectionHalts) != 1 || !listed.ConnectionHalts[0].Resumable {
		t.Fatalf("resolved halt should become resumable: %+v", listed.ConnectionHalts)
	}
	if len(listed.Operations) != 1 || !listed.Operations[0].OperatorClosed || listed.Operations[0].ReconcileInput == nil || listed.Operations[0].ReconcileDecision == nil || len(listed.Operations[0].Closures) != 1 || listed.Operations[0].Closures[0].ClosedAt == "" || listed.Operations[0].V1ReservationRelease == nil || listed.Operations[0].V1ReservationRelease.Released {
		t.Fatalf("closed admin DTO missing closure/decision/v1 projection: %+v", listed.Operations)
	}
	if err := d.OrderReconcile.Resume(ReconcileResumeInput{
		Target: "connection_halt", ConnectionKey: "kis|prod", Generation: listed.ConnectionHalts[0].Generation, Reason: "원인 확인 뒤 재개",
	}); err != nil {
		t.Fatalf("explicit resume after evidence closure failed: %v", err)
	}
}

func TestConnectionHaltBlocksResumeOnContradictionAndPendingWatchBotAck(t *testing.T) {
	// Scenario 1: watch_bot damaged-evidence op confirmed with fill effect must
	// keep connection halt non-resumable until owner ACK arrives.
	root := t.TempDir()
	d := &Deps{DataRoot: root}
	s := NewOrderReconcileService(root)
	d.OrderReconcile = s
	if _, err := s.Register(ReconcileRegisterInput{
		OperationID: "wb-bad", RootID: "wb-bad", Operation: reconcileOperationNew, Actor: "watch_bot",
		UserID: "u1", JobID: "j1", Provider: "kis", Profile: "prod", AccountRef: "a1b2c3d4e5f60708",
		Market: "kr", Symbol: "005930", Side: "BUY", Quantity: "10", Price: "70000", TradingDate: "20261211",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordResult(ReconcileResultInput{
		OperationID: "wb-bad", SendState: "unknown", C1Outcome: "unknown", RawEvidenceError: "evidence_write_failed",
	}); err != nil {
		t.Fatal(err)
	}
	evDir := filepath.Join(root, "order-reconcile-evidence")
	_ = os.MkdirAll(evDir, 0700)
	fillEv := []byte(`{"order_no":"777","ordered_qty":"10","tot_ccld_qty":"5"}`)
	_ = os.WriteFile(filepath.Join(evDir, "fill.json"), fillEv, 0600)
	if _, err := s.CloseOperation(d, "wb-bad", ReconcileCloseInput{
		Assertion: "filled_qty_confirmed", EvidenceRef: "gateway:fill.json", EvidenceSHA256: reconcileDigest(fillEv),
		Reason: "체결 확인", OrderNo: "777", Quantity: "5",
	}); err != nil {
		t.Fatal(err)
	}
	_, _, halts := s.AdminOperationsDTO("", "", "", "")
	if len(halts) != 1 || halts[0].Resumable {
		t.Fatalf("watch_bot pending ACK must keep connection halt non-resumable: %+v", halts)
	}
	if err := s.Resume(ReconcileResumeInput{
		Target: "connection_halt", ConnectionKey: "kis|prod", Generation: halts[0].Generation, Reason: "조기 재개",
	}); err == nil {
		t.Fatal("connection halt resumed before watch_bot owner ACK")
	}
	op, _ := s.Operation("wb-bad")
	if err := s.Ack(ReconcileOwnerAck{
		DecisionRevision: op.DecisionRevision, OwnerAccountingRevision: 1, OrderNo: "777",
		CumulativeCursor: "5", CumulativeAmount: "350000", AppliedAt: "2026-12-11T00:00:00Z",
	}, "wb-bad"); err != nil {
		t.Fatal(err)
	}
	_, _, halts = s.AdminOperationsDTO("", "", "", "")
	if len(halts) != 1 || !halts[0].Resumable {
		t.Fatalf("connection halt should become resumable after owner ACK: %+v", halts)
	}
	if err := s.Resume(ReconcileResumeInput{
		Target: "connection_halt", ConnectionKey: "kis|prod", Generation: halts[0].Generation, Reason: "ACK 뒤 재개",
	}); err != nil {
		t.Fatalf("resume after watch_bot ACK failed: %v", err)
	}

	// Scenario 2: damaged-evidence op reopened as contradiction must also keep
	// connection halt non-resumable.
	root2 := t.TempDir()
	d2 := &Deps{DataRoot: root2}
	s2 := NewOrderReconcileService(root2)
	d2.OrderReconcile = s2
	if err := reconcileReg(t, s2, "op-contra", reconcileOperationNew, "005930"); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.RecordResult(ReconcileResultInput{
		OperationID: "op-contra", SendState: "unknown", C1Outcome: "unknown", BrokerOrderNo: "100", RawEvidenceError: "evidence_write_failed",
	}); err != nil {
		t.Fatal(err)
	}
	evDir2 := filepath.Join(root2, "order-reconcile-evidence")
	_ = os.MkdirAll(evDir2, 0700)
	none := []byte(`{"complete":true,"candidates":0}`)
	_ = os.WriteFile(filepath.Join(evDir2, "none.json"), none, 0600)
	if _, err := s2.CloseOperation(d2, "op-contra", ReconcileCloseInput{
		Assertion: "no_such_order_confirmed", EvidenceRef: "gateway:none.json", EvidenceSHA256: reconcileDigest(none), Reason: "확인",
	}); err != nil {
		t.Fatal(err)
	}
	// Late complete observation contradicts no_such_order_confirmed -> contradiction!
	fake := &fakeReconcileSource{rows: []map[string]json.RawMessage{
		rowOf("order_no", "100", "symbol", "005930", "state", "접수", "ordered_qty", "10", "filled_qty", "0", "remaining_qty", "10"),
	}}
	s2.SetPageSource(fake)
	if err := s2.runner.run(context.Background(), "kis", "prod", "a1b2c3d4e5f60708", "kr"); err != nil {
		t.Fatal(err)
	}
	op2, _ := s2.Operation("op-contra")
	if op2.ReconcileStatus() != reconcileStatusContradiction {
		t.Fatalf("expected contradiction, got %s", op2.ReconcileStatus())
	}
	_, _, halts2 := s2.AdminOperationsDTO("", "", "", "")
	if len(halts2) != 1 || halts2[0].Resumable {
		t.Fatalf("contradiction on damaged-evidence op must block connection halt resume: %+v", halts2)
	}
	if err := s2.Resume(ReconcileResumeInput{
		Target: "connection_halt", ConnectionKey: "kis|prod", Generation: halts2[0].Generation, Reason: "모순 중 재개 시도",
	}); err == nil {
		t.Fatal("connection halt resumed while damaged-evidence op is in contradiction")
	}
}

func TestNormalizeReconcileStateDoesNotTreatCodeAsReplacement(t *testing.T) {
	if got := normalizeReconcileState("02"); got == "replaced" {
		t.Fatal("02 is a cancel code, never a replacement")
	}
	if got := normalizeReconcileState("01"); got == "replaced" {
		t.Fatal("a bare mutation code never proves replacement")
	}
}

// evidenceSupportsForTest exposes the evidence check without a service lock.
func (s *OrderReconcileService) evidenceSupportsForTest(raw []byte, assertion, orderNo, quantity, filled string) (bool, string) {
	return evidenceSupports(raw, assertion, orderNo, quantity, filled)
}

// reconcileSendFixture wires the real domestic and overseas HTTP handlers to a
// Toss mock upstream. sends counts every mutating (non-auth, non-account) call.
func reconcileSendFixture(t *testing.T, at time.Time, state map[string]string) (*fiber.App, *Deps, *atomic.Int64) {
	t.Helper()
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	sends := &atomic.Int64{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			w.Write([]byte(`{"access_token":"fixture","expires_in":3600}`))
		case "/api/v1/accounts":
			w.Write([]byte(`{"result":[{"accountNo":"fixture","accountSeq":1,"accountType":"BROKERAGE"}]}`))
		default:
			sends.Add(1)
			w.Write([]byte(`{"result":{"orderId":"mock"}}`))
		}
	}))
	t.Cleanup(upstream.Close)
	now := at
	d := &Deps{DataRoot: t.TempDir(), Auth: auth.NewManager(&config.Config{}),
		Toss: toss.NewClient(&config.Config{TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: upstream.URL}),
		OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: state}, Now: func() time.Time { return now },
			Membership: &NxtOrderMembership{snapshot: NxtMembershipSnapshot{MembershipAsOfTradingDate: "20260914", KSPComplete: true, KSDComplete: true, SnapshotRevision: "fixture", Codes: map[string]bool{"005930": true}}}}}
	d.Toss.OrderGuard.Clock = n18OrderTestClock{now: now}
	catalog := filepath.Join(d.DataRoot, "shared/catalog/kr/symbols.json")
	if err := os.MkdirAll(filepath.Dir(catalog), 0755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]Symbol{{Code: "005930", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"}})
	if err := os.WriteFile(catalog, raw, 0600); err != nil {
		t.Fatal(err)
	}
	session, _ := json.Marshal(map[string]any{"krx_phase": "closed", "nxt_phase": "after", "is_trading_day": true, "tradeable": true})
	d.MarketData = f2Bus(t, map[string][]string{"md:session": {string(session)}})
	d.OrderReconcile = NewOrderReconcileService(d.DataRoot)
	app := fiber.New()
	attachTrustedInputFixture(app, d)
	RegisterOrders(app.Group("/kr"), d)
	RegisterOverseasStockOrderGenerated(app.Group("/us"), d)
	return app, d, sends
}

func haltReconcileConnection(svc *OrderReconcileService, provider, profile string) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	key := provider + "|" + profile
	svc.halts[key] = &ReconcileConnectionHalt{ConnectionKey: key, Provider: provider, Profile: profile, Generation: 1, Halted: true, Reason: "test"}
}

func reconcileOpsByKind(svc *OrderReconcileService, kind string) int {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	n := 0
	for _, op := range svc.ops {
		if op.Operation == kind {
			n++
		}
	}
	return n
}

func TestConnectionHaltStillSendsIndependentCancelKRandUS(t *testing.T) {
	krNow := time.Date(2026, 9, 14, 17, 0, 0, 0, kstZone)
	usNow := time.Date(2026, 9, 14, 14, 0, 0, 0, time.UTC)
	krState := map[string]string{"krx": "KnownClosed", "nxt": "KnownOpen"}
	usState := map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen", "regular": "KnownOpen"}
	krNew := map[string]any{"stock_code": "005930", "action": "BUY", "order_type": "market", "quantity": 1, "price": 70000, "venue": "NXT"}
	krModify := map[string]any{"order_no": "17", "stock_code": "005930", "qty": 1, "price": 70000, "action": "BUY", "order_type": "limit", "rvse_cncl_dvsn_cd": "01"}
	krCancel := map[string]any{"order_no": "17", "stock_code": "005930", "qty": 1, "rvse_cncl_dvsn_cd": "02"}
	usBase := func(code string) map[string]any {
		return map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NAS", "ORD_QTY": "1", "OVRS_ORD_UNPR": "100", "ORGN_ODNO": "17", "RVSE_CNCL_DVSN_CD": code}
	}
	usNew := map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NAS", "ORD_QTY": "1", "OVRS_ORD_UNPR": "100", "ord_dv": "buy", "session": "regular"}

	for _, mode := range []string{"halt", "ledger_unwritable", "key_permission"} {
		t.Run(mode, func(t *testing.T) {
			breakLedger := func(d *Deps) {
				if mode == "halt" {
					haltReconcileConnection(d.OrderReconcile, "toss", "prod")
				} else if mode == "key_permission" {
					keyPath := filepath.Join(d.DataRoot, "order-reconcile-ops", "account-scope.key")
					if err := os.Chmod(keyPath, 0644); err != nil {
						t.Fatal(err)
					}
					d.OrderReconcile = NewOrderReconcileService(d.DataRoot)
					if d.OrderReconcile.Writable() {
						t.Fatal("0644 account scope key must make the ledger unwritable")
					}
				} else {
					d.OrderReconcile.writable = false
				}
			}
			// KR
			app, d, sends := reconcileSendFixture(t, krNow, krState)
			breakLedger(d)
			for name, tc := range map[string]map[string]any{"new": krNew, "modify": krModify} {
				path := "/kr/execute-prepared"
				if name == "modify" {
					path = "/kr/cancel"
				}
				status, body := n6Request(t, app, path, "toss", tc)
				if status != 409 && !(mode != "halt" && status == 503) || sends.Load() != 0 {
					t.Fatalf("kr %s %s: status=%d sends=%d body=%s", mode, name, status, sends.Load(), body)
				}
			}
			status, body := n6Request(t, app, "/kr/cancel", "toss", krCancel)
			if status != 200 || sends.Load() != 1 {
				t.Fatalf("kr independent cancel %s: status=%d sends=%d body=%s", mode, status, sends.Load(), body)
			}
			if mode == "halt" && reconcileOpsByKind(d.OrderReconcile, reconcileOperationCancel) != 1 {
				t.Fatalf("kr cancel must be recorded in the ledger")
			}
			// US
			app, d, sends = reconcileSendFixture(t, usNow, usState)
			breakLedger(d)
			for name, tc := range map[string]struct {
				path string
				body map[string]any
			}{"new": {"/us/order", usNew}, "modify": {"/us/order-rvsecncl", usBase("01")}} {
				status, body := n6Request(t, app, tc.path, "toss", tc.body)
				if status != 409 && !(mode != "halt" && status == 503) || sends.Load() != 0 {
					t.Fatalf("us %s %s: status=%d sends=%d body=%s", mode, name, status, sends.Load(), body)
				}
			}
			status, body = n6Request(t, app, "/us/order-rvsecncl", "toss", usBase("02"))
			if status != 200 || sends.Load() != 1 {
				t.Fatalf("us independent cancel %s: status=%d sends=%d body=%s", mode, status, sends.Load(), body)
			}
			if mode == "halt" && reconcileOpsByKind(d.OrderReconcile, reconcileOperationCancel) != 1 {
				t.Fatalf("us cancel must be recorded in the ledger")
			}
		})
	}
}

func TestOrderAccountRefIsolatesAccountsWithinSameProviderProfile(t *testing.T) {
	root := t.TempDir()
	svc := NewOrderReconcileService(root)
	t.Cleanup(svc.Close)
	depsFor := func(account string) *Deps {
		d := &Deps{DataRoot: root, Auth: auth.NewManager(&config.Config{MyAcctStock: account, MyProd: "01"}), OrderReconcile: svc}
		d.OrderAccountRef = DefaultOrderAccountRef(d)
		return d
	}
	a, b := depsFor("11112222"), depsFor("99998888")
	refA, refB := a.reconcileAccountRef("kis", "prod"), b.reconcileAccountRef("kis", "prod")
	hex16 := regexp.MustCompile(`^[0-9a-f]{16}$`)
	if refA == refB || !hex16.MatchString(refA) || !hex16.MatchString(refB) {
		t.Fatalf("account refs must be distinct 16-hex hashes: %q %q", refA, refB)
	}
	for _, ref := range []string{refA, refB} {
		if strings.Contains(ref, "11112222") || strings.Contains(ref, "99998888") {
			t.Fatal("raw account number leaked into account_ref")
		}
	}
	reg := func(d *Deps, id string) error {
		_, err := svc.Register(ReconcileRegisterInput{OperationID: id, RootID: id, Operation: reconcileOperationNew, Provider: "kis", Profile: "prod",
			AccountRef: d.reconcileAccountRef("kis", "prod"), Market: "kr", Symbol: "005930", Side: "BUY", Quantity: "1", Price: "70000"})
		return err
	}
	if err := reg(a, "a1"); err != nil {
		t.Fatal(err)
	}
	a.recordReconcileTransportFailure("a1")
	var blocked *ReconcileBlocked
	if err := reg(a, "a2"); !errors.As(err, &blocked) || blocked.Code != reconcileCodeSymbolLocked {
		t.Fatalf("account A same symbol must be locked: %v", err)
	}
	if err := reg(b, "b1"); err != nil {
		t.Fatalf("account B same symbol must stay open: %v", err)
	}
}
