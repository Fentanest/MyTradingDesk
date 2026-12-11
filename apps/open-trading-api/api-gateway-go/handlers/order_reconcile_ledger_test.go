package handlers

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func reconcileReg(t *testing.T, s *OrderReconcileService, id, op, symbol string) error {
	t.Helper()
	_, err := s.Register(ReconcileRegisterInput{OperationID: id, RootID: id, Operation: op, Provider: "kis", Profile: "prod", AccountRef: "a1b2c3d4e5f60708", Market: "kr", Symbol: symbol, Side: "BUY", Quantity: "10", Price: "70000", UserID: "u1"})
	return err
}

func reconcileUnknown(t *testing.T, s *OrderReconcileService, id string, evidence bool) {
	t.Helper()
	in := ReconcileResultInput{OperationID: id, SendState: "unknown", C1Outcome: "unknown"}
	if evidence {
		in.EvidenceRef, in.EvidenceSHA256 = "gateway:x.bin", reconcileDigest([]byte("x"))
	} else {
		in.RawEvidenceError = "evidence_write_failed"
	}
	if _, err := s.RecordResult(in); err != nil {
		t.Fatal(err)
	}
}

func TestD2SymbolLockOnlyAndDamagedEvidenceHaltsConnection(t *testing.T) {
	s := NewOrderReconcileService(t.TempDir())
	if err := reconcileReg(t, s, "op1", reconcileOperationNew, "005930"); err != nil {
		t.Fatal(err)
	}
	reconcileUnknown(t, s, "op1", true)
	var blocked *ReconcileBlocked
	if err := reconcileReg(t, s, "op2", reconcileOperationNew, "005930"); !errors.As(err, &blocked) || blocked.Code != reconcileCodeSymbolLocked {
		t.Fatalf("same symbol new not locked: %v", err)
	}
	if err := reconcileReg(t, s, "op3", reconcileOperationNew, "000660"); err != nil {
		t.Fatalf("other symbol must pass: %v", err)
	}
	if err := reconcileReg(t, s, "op4", reconcileOperationCancel, "005930"); err != nil {
		t.Fatalf("independent cancel must pass: %v", err)
	}
	reconcileUnknown(t, s, "op3", false)
	if err := reconcileReg(t, s, "op5", reconcileOperationNew, "035720"); !errors.As(err, &blocked) || blocked.Code != reconcileCodeConnectionHalt {
		t.Fatalf("damaged evidence must halt connection: %v", err)
	}
}

func TestD1CloseOnlyMarksResumableAndResumeIsExplicit(t *testing.T) {
	root := t.TempDir()
	d := &Deps{DataRoot: root}
	s := NewOrderReconcileService(root)
	d.OrderReconcile = s
	if err := reconcileReg(t, s, "op1", reconcileOperationNew, "005930"); err != nil {
		t.Fatal(err)
	}
	reconcileUnknown(t, s, "op1", true)
	evDir := filepath.Join(root, "order-reconcile-evidence")
	if err := os.MkdirAll(evDir, 0700); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"complete":true,"candidates":0}`)
	if err := os.WriteFile(filepath.Join(evDir, "none.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evDir, "x.bin"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseOperation(d, "op1", ReconcileCloseInput{Assertion: "no_such_order_confirmed", EvidenceRef: "gateway:none.json", EvidenceSHA256: reconcileDigest(raw), Reason: "관리자 확인"}); err != nil {
		t.Fatal(err)
	}
	op, _ := s.Operation("op1")
	if op.V1ReservationRelease == nil || op.V1ReservationRelease.Applied {
		t.Fatalf("V-1: reservation must be kept: %+v", op.V1ReservationRelease)
	}
	if len(op.Closures) != 1 {
		t.Fatal("closure must be appended")
	}
	locks := s.SymbolLocks()
	if len(locks) != 1 || !locks[0].Locked || !locks[0].Resumable {
		t.Fatalf("D1: lock must stay and become resumable only: %+v", locks)
	}
	scope := locks[0].ScopeKey
	if err := s.Resume(ReconcileResumeInput{Target: "symbol_lock", ScopeKey: scope, Generation: locks[0].Generation + 1, Reason: "x"}); !errors.Is(err, ErrReconcileConflict) {
		t.Fatalf("generation mismatch must be rejected: %v", err)
	}
	if err := s.Resume(ReconcileResumeInput{Target: "symbol_lock", ScopeKey: scope, Generation: locks[0].Generation, Reason: "관리자 재개"}); err != nil {
		t.Fatal(err)
	}
	if err := reconcileReg(t, s, "op2", reconcileOperationNew, "005930"); err != nil {
		t.Fatalf("after explicit resume new order must pass: %v", err)
	}
}

func TestCloseRejectsHashMismatchAndConflictingOrderNo(t *testing.T) {
	root := t.TempDir()
	d := &Deps{DataRoot: root}
	s := NewOrderReconcileService(root)
	if err := reconcileReg(t, s, "op1", reconcileOperationNew, "005930"); err != nil {
		t.Fatal(err)
	}
	reconcileUnknown(t, s, "op1", true)
	evDir := filepath.Join(root, "order-reconcile-evidence")
	_ = os.MkdirAll(evDir, 0700)
	raw := []byte(`{"complete":true,"candidates":0}`)
	_ = os.WriteFile(filepath.Join(evDir, "none.json"), raw, 0600)
	if _, err := s.CloseOperation(d, "op1", ReconcileCloseInput{Assertion: "no_such_order_confirmed", EvidenceRef: "gateway:none.json", EvidenceSHA256: reconcileDigest([]byte("other")), Reason: "r"}); err == nil {
		t.Fatal("hash mismatch must be rejected")
	}
	if _, err := s.CloseOperation(d, "op1", ReconcileCloseInput{Assertion: "no_such_order_confirmed", EvidenceRef: "gateway:missing.json", EvidenceSHA256: reconcileDigest(raw), Reason: "r"}); err == nil {
		t.Fatal("missing evidence must be rejected")
	}
	op, _ := s.Operation("op1")
	if len(op.Closures) != 0 {
		t.Fatal("rejected close must not append")
	}
}

func TestH3RegistrationFailureBlocksNewButNotIndependentCancel(t *testing.T) {
	d := &Deps{OrderReconcile: NewOrderReconcileService("")}
	if _, err := d.preRegisterReconcile(nil, reconcileOperationNew, "kis", "prod", "kr", "005930", "BUY", 1, 1, "", "t1", false); err == nil {
		t.Fatal("new order must not be sent when registration is impossible")
	}
	if _, err := d.preRegisterReconcile(nil, reconcileOperationReplace, "kis", "prod", "kr", "005930", "BUY", 1, 1, "9", "t2", false); err == nil {
		t.Fatal("replace must not be sent when registration is impossible")
	}
	if id, err := d.preRegisterReconcile(nil, reconcileOperationCancel, "kis", "prod", "kr", "005930", "BUY", 1, 1, "9", "t3", false); err != nil || id != "" {
		t.Fatalf("independent cancel must proceed: %q %v", id, err)
	}
}

func TestE07UnresolvedRowSurvivesPastFifteenSeconds(t *testing.T) {
	root := t.TempDir()
	d := &Deps{DataRoot: root}
	s := NewOrderReconcileService(root)
	d.OrderReconcile = s
	base := time.Now()
	s.clock = func() time.Time { return base.Add(-time.Minute) }
	if err := reconcileReg(t, s, "op1", reconcileOperationNew, "005930"); err != nil {
		t.Fatal(err)
	}
	reconcileUnknown(t, s, "op1", true)
	s.clock = func() time.Time { return base }
	payload := successEnvelope("X", fiber.Map{"orders": []fiber.Map{}, "total_count": 0})
	rows := asArray(asMap(mergeOptimisticPending("u1", "m", payload, reconcileMergeContext{d, "kis", "prod", "kr"})["data"])["orders"])
	if len(rows) != 1 {
		t.Fatalf("unresolved row missing: %d", len(rows))
	}
	if flag, _ := asMap(rows[0])["synthetic_reconcile_row"].(bool); !flag {
		t.Fatal("synthetic flag missing")
	}
	other := successEnvelope("X", fiber.Map{"orders": []fiber.Map{}, "total_count": 0})
	if n := len(asArray(asMap(mergeOptimisticPending("u1", "m", other, reconcileMergeContext{d, "kiwoom", "prod", "kr"})["data"])["orders"])); n != 0 {
		t.Fatalf("provider context must be separated: %d", n)
	}
}

func TestE08KiwoomCancelledZeroRemainderStaysZero(t *testing.T) {
	orders, err := kiwoomNormalizeOrderHistory(map[string]any{"ccld": []any{map[string]any{
		"ord_no": "2", "ori_ord": "1", "stk_cd": "005930", "stk_nm": "x", "ccld_qty": "0", "ord_qty": "10", "oso_qty": "0",
		"ord_pric": "70000", "ccld_pric": "70000", "io_tp_nm": "매수취소", "tm": "090000",
	}}})
	if err != nil || len(orders) != 1 {
		t.Fatalf("%v %v", orders, err)
	}
	if got := asInt(orders[0]["unfilled_qty"]); got != 0 {
		t.Fatalf("cancelled remainder resurrected: %d", got)
	}
	if orders[0]["original_order_no"] != "1" {
		t.Fatalf("original order no lost: %v", orders[0]["original_order_no"])
	}
}
