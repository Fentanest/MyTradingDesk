package handlers

// Pre-send registration wiring (PLAN.md §2.2, 11/13 finding). New/replace/stop
// intents must be durably prepared before physical sending; an independent
// cancel proceeds through its existing egress boundary even when preparation
// itself fails, so reconciliation can recover it by original order number.

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
)

type reconcileOpKey struct{}
type reconcileRecordedKey struct{}

func (d *Deps) reconcileIntentID(traceID, kind string) string {
	return "op-" + reconcileDigest([]byte(kind + "|" + traceID + "|" + time.Now().UTC().Format(time.RFC3339Nano)))[:32]
}

func reconcileNumberString(v any) string {
	switch x := v.(type) {
	case int:
		if x == 0 {
			return ""
		}
		return reconcileJSONNumber(int64(x))
	case int64:
		if x == 0 {
			return ""
		}
		return reconcileJSONNumber(int64(x))
	case float64:
		if x == 0 {
			return ""
		}
		return reconcileJSONNumber(int64(x))
	case string:
		if x == "" || x == "0" {
			return ""
		}
		return x
	}
	return ""
}

func reconcileJSONNumber(v int64) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// watchBotOrder marks requests that entered through /internal/watch-bot/order
// so the ledger records the watch-bot actor and owner.
type watchBotOrderKey struct{}
type watchBotOrder struct{ UserID string }

// preRegisterReconcile returns (operationID, error). A nil service keeps the
// legacy path. Callers must treat a ReconcileBlocked as sent:false/blocked.
func (d *Deps) preRegisterReconcile(c *fiber.Ctx, operation, provider, profile, market, symbol, side string, quantity, price any, originalOrderNo, traceID string, stop bool) (string, error) {
	if d == nil || d.OrderReconcile == nil {
		return "", nil
	}
	if !d.OrderReconcile.Writable() {
		// Explicitly injected but unwritable: fail closed for non-cancel.
		if independentCancel(operation) {
			return "", nil
		}
		return "", &ReconcileError{Code: "reconcile_unavailable", Message: "대사 원장을 사용할 수 없어 주문을 전송하지 않았습니다"}
	}
	if stop && operation == reconcileOperationNew {
		operation = reconcileOperationStopNew
	}
	actor, userID := "manual", ""
	if c != nil {
		if w, ok := c.Locals(watchBotOrderKey{}).(watchBotOrder); ok {
			actor, userID = "watch_bot", w.UserID
		}
	}
	opID := d.reconcileIntentID(traceID, operation)
	_, err := d.OrderReconcile.Register(ReconcileRegisterInput{
		OperationID: opID, RootID: opID, Operation: operation, Actor: actor, UserID: userID, JobID: "",
		Provider: provider, Profile: profile, AccountRef: d.reconcileAccountRef(provider, profile),
		Market: market, Symbol: symbol, Side: side,
		Quantity: reconcileNumberString(quantity), Price: reconcileNumberString(price),
		OriginalOrderNo: originalOrderNo,
	})
	if err != nil {
		return opID, err
	}
	return opID, nil
}

func reconcileBlockedResponse(c *fiber.Ctx, err error) error {
	var blocked *ReconcileBlocked
	if errors.As(err, &blocked) {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"status": "blocked", "sent": false, "blocked": true, "code": blocked.Code, "message": blocked.Message,
		})
	}
	return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
		"status": "error", "sent": false, "blocked": true,
		"code": "reconcile_unavailable", "message": "대사 원장 준비에 실패해 주문을 전송하지 않았습니다",
	})
}

// preserveReconcileEvidence stores the raw broker response under the gateway's
// private reconcile evidence root and returns its reference and hash.
func (d *Deps) preserveReconcileEvidence(operationID string, raw []byte) (string, string, error) {
	if d == nil || d.DataRoot == "" || operationID == "" {
		return "", "", errors.New("reconcile evidence root unavailable")
	}
	dir := filepath.Join(d.DataRoot, "order-reconcile-evidence")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	name := reconcileDigest([]byte(operationID)) + ".bin"
	path := filepath.Join(dir, name)
	if err := writeReconcilePrivate(path, raw); err != nil {
		return "", "", err
	}
	return "gateway:" + name, reconcileDigest(raw), nil
}

func writeReconcilePrivate(path string, raw []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err = tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	return syncInputDir(filepath.Dir(path))
}

// recordHttpOutcome maps a gateway HTTP result onto the C1 classification the
// way the shared order-response contract does, then records it. Absent/opaque
// responses stay unknown; they never become "not_sent".
func (d *Deps) recordReconcileHttpOutcome(operationID string, provider, path, tr string, status int, raw []byte) {
	if d == nil || d.OrderReconcile == nil || operationID == "" {
		return
	}
	decision := orderguard.ClassifyOrderResponse(provider, path, tr, status, raw, true)
	d.recordReconcileDecision(operationID, decision, raw)
}

func (d *Deps) recordReconcileDecision(operationID string, decision orderguard.ResponseDecision, raw []byte) {
	if d == nil || d.OrderReconcile == nil || operationID == "" {
		return
	}
	ref, sha, evidenceErr := d.preserveReconcileEvidence(operationID, raw)
	in := ReconcileResultInput{OperationID: operationID, SendState: "true", C1Outcome: decision.Outcome, C1Code: decision.Code, BrokerOrderNo: decision.OrderID, EvidenceRef: ref, EvidenceSHA256: sha}
	if evidenceErr != nil {
		in.RawEvidenceError = "evidence_write_failed"
		in.EvidenceRef, in.EvidenceSHA256 = "", ""
	}
	if decision.Outcome == orderguard.ResponseUnknown && evidenceErr != nil {
		in.C1Outcome = "unknown"
	}
	op, err := d.OrderReconcile.RecordResult(in)
	if err == nil && op != nil && op.C1Outcome == "unknown" && d.OrderReconcile.runner != nil {
		d.OrderReconcile.runner.TriggerAsync(op.Provider, op.Profile, op.AccountRef, op.Market)
	}
}

func reconcileResponsePathTR(provider, operation string) (string, string) {
	switch provider {
	case "ls":
		switch operation {
		case reconcileOperationReplace:
			return "/stock/order", "CSPAT00701"
		case reconcileOperationCancel, reconcileOperationOrphanCancel, reconcileOperationStopCancel:
			return "/stock/order", "CSPAT00801"
		}
		return "/stock/order", "CSPAT00601"
	case "kiwoom":
		switch operation {
		case reconcileOperationReplace:
			return "", "kt10002"
		case reconcileOperationCancel, reconcileOperationOrphanCancel, reconcileOperationStopCancel:
			return "", "kt10003"
		}
		return "", "kt10000"
	case "toss":
		return "/api/v1/orders", ""
	case "kis":
		if operation == reconcileOperationNew {
			return "/uapi/domestic-stock/v1/trading/order-cash", ""
		}
		return "/uapi/domestic-stock/v1/trading/order-rvsecncl", ""
	}
	return "", ""
}

func (d *Deps) recordReconcileNoSend(operationID, code string) {
	if d == nil || d.OrderReconcile == nil || operationID == "" {
		return
	}
	_, _ = d.OrderReconcile.RecordResult(ReconcileResultInput{
		OperationID: operationID, SendState: "false", C1Outcome: "not_sent", C1Code: code,
	})
}

// recordReconcileTransportFailure records a single send whose result could not
// be observed (timeout, connection error). D2: a local transport-error evidence
// file is preserved and only this account/symbol is locked. Only a real
// evidence/ledger write failure sets RawEvidenceError, which halts the
// whole connection.
func (d *Deps) recordReconcileTransportFailure(operationID string) {
	if d == nil || d.OrderReconcile == nil || operationID == "" {
		return
	}
	raw, _ := json.Marshal(map[string]string{"kind": "local_transport_error", "operation_id": operationID, "send_state": "unknown"})
	ref, sha, err := d.preserveReconcileEvidence(operationID, raw)
	in := ReconcileResultInput{OperationID: operationID, SendState: "unknown", C1Outcome: "unknown", C1Code: "transport_unknown", EvidenceRef: ref, EvidenceSHA256: sha}
	if err != nil {
		in.EvidenceRef, in.EvidenceSHA256, in.RawEvidenceError = "", "", "evidence_write_failed"
	}
	op, recErr := d.OrderReconcile.RecordResult(in)
	if recErr == nil && op != nil && err == nil && d.OrderReconcile.runner != nil {
		d.OrderReconcile.runner.TriggerAsync(op.Provider, op.Profile, op.AccountRef, op.Market)
	}
}

// preRegisterProxyOrder registers a KIS order sent through the generated order
// proxy (domestic and overseas). Non-order proxy routes return an empty id.
// A failed registration stops new/replace; an independent cancel proceeds to
// the existing egress boundary and is recovered later from its evidence.
func (d *Deps) preRegisterProxyOrder(c *fiber.Ctx, apiURL, trID string, payload map[string]any, traceID string) (string, error) {
	market := ""
	switch {
	case strings.HasPrefix(apiURL, "/uapi/domestic-stock/v1/trading/order-cash"), strings.HasPrefix(apiURL, "/uapi/domestic-stock/v1/trading/order-rvsecncl"):
		market = "kr"
	case strings.HasPrefix(apiURL, "/uapi/overseas-stock/v1/trading/order"), strings.HasPrefix(apiURL, "/uapi/overseas-stock/v1/trading/daytime-order"):
		market = "us"
	default:
		return "", nil
	}
	if strings.HasSuffix(apiURL, "-resv") || strings.HasSuffix(apiURL, "-resv-ccnl") {
		return "", nil
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v := reconcileNumberString(payload[k]); v != "" {
				return v
			}
		}
		return ""
	}
	operation := reconcileOperationNew
	if strings.Contains(apiURL, "rvsecncl") {
		operation = reconcileOperationReplace
		if str("RVSE_CNCL_DVSN_CD") == "02" {
			operation = reconcileOperationCancel
		}
	}
	side := "BUY"
	if strings.Contains(strings.ToUpper(trID), "T1006U") || strings.Contains(strings.ToUpper(trID), "T1001U") || strings.HasSuffix(strings.ToUpper(trID), "0011U") {
		side = "SELL"
	}
	opID, err := d.preRegisterReconcile(c, operation, "kis", executionProfile(c, d), market,
		strings.ToUpper(str("PDNO")), side, str("ORD_QTY", "FT_ORD_QTY"), str("ORD_UNPR", "OVRS_ORD_UNPR", "FT_ORD_UNPR3"),
		str("ORGN_ODNO"), traceID, false)
	if err != nil {
		if independentCancel(operation) {
			log.Printf("reconcile pre-register failed for independent cancel (sent anyway): trace=%s provider=kis err=%v", traceID, err)
			return "", nil
		}
		return "", err
	}
	return opID, nil
}
