package main

// Supervised LS requests stay inside the sole central egress. The existing
// Acquire, order journal and transport ledger precede the one physical send;
// bypass clients and gateway-side copies of broker responses were rejected.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type n18ExecutionKey struct{}
type n18Execution struct {
	attempt *orderguard.EvidenceAttempt
	request *http.Request
	result  orderguard.Result
}

func (e *Egress) initN18(dataRoot string) {
	store, err := orderguard.NewEvidenceStore(filepath.Join(dataRoot, "n18-supervised-evidence"), nil)
	if err == nil {
		e.n18Book = orderguard.NewPreparedBook(store)
	}
}
func (e *Egress) n18Readiness() map[string]any {
	return map[string]any{"available": e.n18Book.Available() && len(e.authSecrets["api-gateway"]) >= 32}
}
func (e *Egress) n18Prepare(ctx context.Context, p orderguard.LSPreparation) (orderguard.Prepared, error) {
	if !e.n18Book.Available() {
		return orderguard.Prepared{}, errors.New("n18_evidence_unavailable")
	}
	wantTR := map[orderguard.Operation]string{orderguard.New: "CSPAT00601", orderguard.Revise: "CSPAT00701", orderguard.Cancel: "CSPAT00801"}[p.Draft.Operation]
	if p.Draft.Validate() != nil || p.Draft.Provider != "ls" || p.TR != wantTR || orderguard.StrictJSON(p.Body) != nil {
		return orderguard.Prepared{}, orderguard.Invalid()
	}
	var body map[string]map[string]any
	if json.Unmarshal(p.Body, &body) != nil || len(body) != 1 {
		return orderguard.Prepared{}, orderguard.Invalid()
	}
	b := body[p.TR+"InBlock1"]
	account, _ := b["AcntNo"].(string)
	password, _ := b["InptPwd"].(string)
	side := "2"
	if p.Draft.Side == "SELL" {
		side = "1"
	}
	if account == "" || password == "" || b["IsuNo"] != "A"+p.Draft.Symbol || b["OrdQty"] != float64(p.Draft.Quantity) {
		return orderguard.Prepared{}, orderguard.Invalid()
	}
	allowed := map[string]bool{"AcntNo": true, "InptPwd": true, "IsuNo": true, "OrdQty": true}
	if p.Draft.Operation != orderguard.Cancel {
		if b["OrdPrc"] != float64(p.Draft.Price) || b["OrdprcPtnCode"] != p.Draft.OrderType || b["OrdCndiTpCode"] != "0" {
			return orderguard.Prepared{}, orderguard.Invalid()
		}
		for _, k := range []string{"OrdPrc", "OrdprcPtnCode", "OrdCndiTpCode"} {
			allowed[k] = true
		}
	}
	if p.Draft.Operation == orderguard.New {
		if b["BnsTpCode"] != side || b["MbrNo"] != p.Draft.Venue || b["MgntrnCode"] != "000" || b["LoanDt"] != "" {
			return orderguard.Prepared{}, orderguard.Invalid()
		}
		for _, k := range []string{"BnsTpCode", "MbrNo", "MgntrnCode", "LoanDt"} {
			allowed[k] = true
		}
	} else {
		if b["OrgOrdNo"] != p.Draft.OriginalOrder {
			return orderguard.Prepared{}, orderguard.Invalid()
		}
		allowed["OrgOrdNo"] = true
	}
	if len(allowed) != len(b) {
		return orderguard.Prepared{}, orderguard.Invalid()
	}
	for k := range b {
		if !allowed[k] {
			return orderguard.Prepared{}, orderguard.Invalid()
		}
	}
	if p.Draft.Operation != orderguard.Cancel {
		if err := p.ExecutionWindow.Check(e.orderGuard.Now()); err != nil {
			return orderguard.Prepared{}, err
		}
	}
	if err := e.Ready(); err != nil {
		return orderguard.Prepared{}, err
	}
	token, err := e.token(ctx, p.Draft.Profile)
	if err != nil {
		return orderguard.Prepared{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/stock/order", bytes.NewReader(p.Body))
	if err != nil {
		return orderguard.Prepared{}, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("authorization", "Bearer "+token)
	req.Header.Set("tr_cd", p.TR)
	req.Header.Set("tr_cont", "N")
	req.Header.Set("tr_cont_key", "")
	if p.ExecutionWindow != nil {
		req = req.WithContext(orderguard.WithExecutionWindow(ctx, *p.ExecutionWindow))
	}
	return e.n18Book.Prepare(p.Draft.Command(account, "/stock/order", p.TR), req)
}
func (e *Egress) n18Submit(ctx context.Context, s orderguard.Submission) (orderguard.Result, error) {
	if e.n18Book == nil {
		return orderguard.Result{}, errors.New("n18_evidence_unavailable")
	}
	attempt, req, err := e.n18Book.Claim(ctx, s)
	if err != nil {
		return orderguard.Result{}, err
	}
	reader, err := req.GetBody()
	if err != nil {
		return orderguard.Result{}, err
	}
	body, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		return orderguard.Result{}, err
	}
	execution := &n18Execution{attempt: attempt, request: req}
	request := ExecuteRequest{RequestID: s.Command.ID, Caller: "api-gateway", TR: s.Command.TR, Lane: "execution/account-critical", LogicalWorkID: s.Command.Digest(), Profile: s.Command.Profile, Body: body, ExecutionWindow: s.Command.ExecutionWindow}
	_, err = e.Execute(context.WithValue(ctx, n18ExecutionKey{}, execution), request)
	return execution.result, err
}
func (e *Egress) n18ExecuteOwned(ctx context.Context, req ExecuteRequest, fingerprint [sha256.Size]byte, x *n18Execution) (ExecuteResponse, error) {
	permit, err := e.coordinator.Acquire(ctx, AcquireRequest{Caller: req.Caller, TR: req.TR, Lane: req.Lane, WorkUnit: req.LogicalWorkID, hold: true})
	if err != nil {
		return ExecuteResponse{}, err
	}
	defer e.coordinator.Release(permit)
	if err = e.orderJournal.appendStarted(req, fingerprint); err != nil {
		return ExecuteResponse{}, err
	}
	if err = e.coordinator.AppendTransportEvent(permit, "send_started", time.Now().UTC(), req.RequestID, req.Caller); err != nil {
		return ExecuteResponse{}, err
	}
	base := os.Getenv("N18_ISSUER_URL")
	if base == "" {
		base = "http://api-gateway:2997"
	}
	consume := func(q orderguard.Claim) error {
		return orderguard.CallRPC(ctx, e.http, base, "consume", e.authSecrets["api-gateway"], q, nil)
	}
	beforeSend := func() error {
		e.mu.Lock()
		entry := e.tokens[keyFingerprint(e.appKey)]
		e.mu.Unlock()
		return e.checkCredentialBoundary(permit, entry, x.request)
	}
	result, sendErr := x.attempt.Send(e.http, x.request, consume, beforeSend)
	if result.Status == 401 || result.Status == 403 || lsInvalidToken(result.Raw) {
		e.coordinator.quarantine(permit.KeyID)
	}
	x.result = result
	out := ExecuteResponse{Decision: result.Decision, Session: result.Session, KeyID: permit.KeyID, RequestID: req.RequestID, TR: req.TR, Status: result.Status, Headers: map[string]string{}, Payload: result.Raw, SentAt: result.SentAt, Result: "outcome_unknown", OutcomeUnknown: true, Retryable: false, QueueWaitMS: permit.WaitMS}
	if result.Decision != nil && sendErr == nil {
		out.Code = result.Decision.Code
		switch result.Decision.Outcome {
		case orderguard.ResponseAccepted:
			out.Result = "success"
			out.OutcomeUnknown = false
		case orderguard.ResponseRejected:
			out.Result = "broker_rejected"
			out.OutcomeUnknown = false
		}
	}
	if result.Sent {
		yes := true
		out.Sent = &yes
	}
	policyResult := out.Result
	if out.Decision != nil && out.Decision.Outcome == orderguard.ResponseRejected && out.Decision.Category == "quota" {
		policyResult = "throttle"
	}
	if result.Sent {
		out.Attempts = 1
	}
	if result.Outcome == "not_sent" && !result.Sent && (result.Phase == "pre_send_rejected" || result.Phase == "admission_rejected") {
		out = sessionBlocked(req, &orderguard.Denial{Code: result.Code, Message: result.Message})
	}

	if sendErr != nil {
		out.Error = "supervised order outcome or evidence is unavailable"
	}
	normalized, err := normalizeOrderTerminalResponse(out)
	if err != nil {
		normalized = orderProjectionFailure(out)
	}
	out = normalized
	if policyResult != "throttle" {
		policyResult = out.Result
	}
	e.coordinator.ReportTransport(ctx, sendErr, Report{KeyID: permit.KeyID, ID: permit.ID, Caller: req.Caller, TR: req.TR, Lane: permit.Lane, WorkUnit: req.LogicalWorkID, Sent: result.Sent, Result: policyResult, Done: true, Progress: out.Result == "success"})
	if err = e.orderJournal.appendTerminal(req, fingerprint, out); err != nil {
		out.OutcomeUnknown = true
		out.Result = "outcome_unknown"
		if out.Decision != nil {
			d := out.Decision.Unproven()
			out.Decision = &d
		}
		x.attempt.MarkUnknown()
		x.result.Outcome = "outcome_unknown"
		x.result.Decision = out.Decision
	}
	if err = e.coordinator.AppendTransportTerminal(permit, time.Now().UTC(), req.RequestID, req.Caller, out); err != nil {
		out.OutcomeUnknown = true
		out.Result = "outcome_unknown"
		if out.Decision != nil {
			d := out.Decision.Unproven()
			out.Decision = &d
		}
		x.attempt.MarkUnknown()
		x.result.Outcome = "outcome_unknown"
		x.result.Decision = out.Decision
	}
	return out, nil
}
func (e *Egress) registerN18(mux *http.ServeMux) {
	for _, purpose := range []string{"prepare", "submit"} {
		purpose := purpose
		mux.HandleFunc("POST /internal/n18/"+purpose, func(w http.ResponseWriter, r *http.Request) {
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, orderguard.MaxCommandBytes))
			key := e.authSecrets["api-gateway"]
			if err != nil || !orderguard.Verify(key, purpose, raw, r.Header.Get("X-N18-Signature")) {
				w.WriteHeader(403)
				return
			}
			var out any
			if purpose == "prepare" {
				var p orderguard.LSPreparation
				err = orderguard.StrictDecode(raw, &p)
				if err == nil {
					out, err = e.n18Prepare(r.Context(), p)
				}
			} else {
				var s orderguard.Submission
				err = orderguard.StrictDecode(raw, &s)
				if err == nil {
					out, err = e.n18Submit(r.Context(), s)
				}
			}
			payload, sig := orderguard.RPCResponse(key, purpose, raw, out, err)
			w.Header().Set("X-N18-Signature", sig)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(payload)
		})
	}
}
