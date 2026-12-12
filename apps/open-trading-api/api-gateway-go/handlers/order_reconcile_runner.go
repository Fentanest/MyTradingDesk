package handlers

// PLAN.md §3 runner: one read-only reconciliation round per account scope.
// Concurrent requests for the same scope join the in-flight round. A round
// performs no order resend, no hidden immediate retry, and treats any transport
// error/partial page/cursor loop as incomplete (previous facts preserved).

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
)

type ReconcileFetchResult struct {
	Complete   bool
	Scope      string
	Pages      []reconcile.Page
	ErrorLabel string
}

// ReconcilePageSource is the broker adapter seam. A real adapter returns only
// physically fetched pages; the runner alone calls reconcile.Decide.
type ReconcilePageSource interface {
	Fetch(ctx context.Context, provider, profile, accountRef, market string) (ReconcileFetchResult, error)
}

type unavailablePageSource struct{}

func (unavailablePageSource) Fetch(context.Context, string, string, string, string) (ReconcileFetchResult, error) {
	return ReconcileFetchResult{}, errors.New("reconcile broker adapter unavailable")
}

type reconcileFlight struct {
	done chan struct{}
	err  error
}

type OrderReconcileRunner struct {
	svc     *OrderReconcileService
	mu      sync.Mutex
	source  ReconcilePageSource
	flights map[string]*reconcileFlight
	closed  bool
	wg      sync.WaitGroup
}

func NewOrderReconcileRunner(svc *OrderReconcileService) *OrderReconcileRunner {
	return &OrderReconcileRunner{svc: svc, source: unavailablePageSource{}, flights: map[string]*reconcileFlight{}}
}

func (r *OrderReconcileRunner) SetSource(source ReconcilePageSource) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if source == nil {
		source = unavailablePageSource{}
	}
	r.source = source
}

func (r *OrderReconcileRunner) sourceSnapshot() ReconcilePageSource {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.source
}

func reconcileFlightKey(provider, profile, accountRef, market string) string {
	return provider + "|" + profile + "|" + accountRef + "|" + market
}

// Trigger joins an in-flight round for the same account scope and returns when
// that round completes. This is used by the explicit desk refresh.
func (r *OrderReconcileRunner) Trigger(ctx context.Context, provider, profile, accountRef, market string) error {
	key := reconcileFlightKey(provider, profile, accountRef, market)
	r.mu.Lock()
	if f := r.flights[key]; f != nil {
		r.mu.Unlock()
		select {
		case <-f.done:
			return f.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if r.closed {
		r.mu.Unlock()
		return errReconcileRunnerClosed
	}
	f := &reconcileFlight{done: make(chan struct{})}
	r.flights[key] = f
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		f.err = r.run(context.Background(), provider, profile, accountRef, market)
		r.mu.Lock()
		delete(r.flights, key)
		r.mu.Unlock()
		close(f.done)
	}()
	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TriggerAsync never blocks the sender on query completion.
func (r *OrderReconcileRunner) TriggerAsync(provider, profile, accountRef, market string) {
	r.mu.Lock()
	key := reconcileFlightKey(provider, profile, accountRef, market)
	if r.closed || r.flights[key] != nil {
		r.mu.Unlock()
		return
	}
	f := &reconcileFlight{done: make(chan struct{})}
	r.flights[key] = f
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		f.err = r.run(context.Background(), provider, profile, accountRef, market)
		r.mu.Lock()
		delete(r.flights, key)
		r.mu.Unlock()
		close(f.done)
	}()
}

var errReconcileRunnerClosed = errors.New("reconcile runner closed")

// Close stops accepting new rounds and waits for in-flight rounds (and their
// ledger writes) to finish. Idempotent and nil-safe.
func (r *OrderReconcileRunner) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *OrderReconcileRunner) run(ctx context.Context, provider, profile, accountRef, market string) error {
	source := r.sourceSnapshot()
	result, err := source.Fetch(ctx, provider, profile, accountRef, market)
	contract, contractErr := loadReconcileContract()
	if contractErr != nil {
		return contractErr
	}
	// Mark the affected operations' query axis without touching prior facts.
	r.svc.mu.Lock()
	// Snapshot under s.mu: live pointers must not leak past the lock (WTS #144).
	var ops []*ReconcileOperation
	for _, op := range r.svc.operationsInScope(provider, profile, accountRef, market) {
		ops = append(ops, cloneOperation(op))
	}
	r.svc.mu.Unlock()
	for _, op := range ops {
		_ = r.svc.markQuery(op.OperationID, reconcileQueryRunning, "")
	}
	complete := err == nil && result.Complete && len(result.Pages) > 0
	if !complete {
		label := result.ErrorLabel
		if label == "" {
			if err != nil {
				label = "내역 확인 실패"
			} else {
				label = "조회 미완료"
			}
		}
		for _, op := range ops {
			r.svc.setQueryFailed(op.OperationID, label)
		}
		return err
	}
	for _, op := range ops {
		status := op.ReconcileStatus()
		if status != reconcileStatusUnresolved && status != reconcileStatusOperatorClosed {
			continue
		}
		input := buildReconcileInput(contract, op, result)
		input.OperationID = op.OperationID
		if status == reconcileStatusOperatorClosed {
			// F-3: a later broker observation that contradicts the operator's
			// closure reopens the operation; otherwise the closure stands.
			if !closureContradicted(op, input) || op.ReconcileInput == nil {
				continue
			}
			base := *op.ReconcileInput
			base.Conflicting = true
			input = base
		}
		decision := reconcile.Decide(contract, input)
		queryStatus := reconcileQueryIdle
		if err := r.svc.ApplyDecision(op.OperationID, input, decision, queryStatus); err != nil {
			return err
		}
	}
	return nil
}

// closureContradicted compares a complete later observation with the latest
// operator closure assertion.
func closureContradicted(op *ReconcileOperation, observed reconcile.Input) bool {
	if len(op.Closures) == 0 {
		return false
	}
	closure := op.Closures[len(op.Closures)-1]
	exact := observed.Identity == "order_number" && observed.Candidates == 1
	if closure.Assertion == "no_such_order_confirmed" {
		return observed.Candidates > 0 && observed.Identity == "order_number" || observed.Candidates > 1
	}
	if !exact {
		return false
	}
	if normalizedOrderNo(observed.OrderNo) != normalizedOrderNo(closure.OrderNo) {
		return true
	}
	num := func(v string) (uint64, bool) { return parseReconcileQty(v) }
	switch closure.Assertion {
	case "order_found_with_number":
		if want, ok := num(closure.Quantity); ok {
			if got, gok := num(observed.Ordered); gok && got != want {
				return true
			}
		}
	case "filled_qty_confirmed":
		if want, ok := num(closure.Quantity); ok {
			if got, gok := num(observed.Filled); gok && got != want {
				return true
			}
		}
	case "cancel_confirmed":
		if observed.State == "live" || observed.State == "filled" {
			return true
		}
		if want, ok := num(closure.Filled); ok {
			if got, gok := num(observed.Filled); gok && got != want {
				return true
			}
		}
	}
	return false
}

func (s *OrderReconcileService) markQuery(operationID, status, label string) error {
	return s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		op := s.ops[operationID]
		if op == nil {
			return nil
		}
		op.QueryStatus = status
		if status == reconcileQueryRunning {
			op.LastQueryAt = s.now()
		}
		if label != "" {
			op.QueryErrorLabel = label
		}
		op.Revision++
		op.UpdatedAt = s.now()
		return s.writeObject("operations", op.OperationID, op)
	})
}

func rawFact(row map[string]json.RawMessage, names ...string) string {
	for _, name := range names {
		if raw, ok := row[name]; ok {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				return s
			}
			var n json.Number
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.UseNumber()
			if dec.Decode(&n) == nil {
				return n.String()
			}
		}
	}
	return ""
}

func normalizedOrderNo(s string) string {
	return strings.TrimLeft(strings.TrimSpace(s), "0")
}

// buildReconcileInput maps the preserved pages onto the single Go decision
// function. Only an exact broker order number is an identity; a lone similar
// row stays heuristic and cannot bind ownership.
func buildReconcileInput(contract reconcile.Contract, op *ReconcileOperation, result ReconcileFetchResult) reconcile.Input {
	input := reconcile.Input{
		Version: contract.Version, Operation: op.Operation,
		ExpectedScope: op.ScopeKey(), ObservedScope: result.Scope,
		ExpectedOrderNo: op.BrokerOrderNo, ReadOK: true, Complete: result.Complete,
		Identity: "heuristic", State: "unknown", Ordered: op.Quantity, Filled: "0", Remaining: op.Quantity,
	}
	if op.OriginalOrderNo != "" {
		input.OriginalOrderNo = op.OriginalOrderNo
	}
	type candidate struct {
		row    map[string]json.RawMessage
		exact  bool
		byOrig bool
	}
	candidates := []candidate{}
	for _, page := range result.Pages {
		if page.Profile == "" {
			continue
		}
		for _, row := range page.Rows {
			orderNo := rawFact(row, "order_no")
			origNo := rawFact(row, "original_order_no")
			symbol := strings.ToUpper(rawFact(row, "symbol"))
			exact := op.BrokerOrderNo != "" && normalizedOrderNo(orderNo) == normalizedOrderNo(op.BrokerOrderNo)
			byOrig := op.BrokerOrderNo == "" && op.OriginalOrderNo != "" && normalizedOrderNo(origNo) == normalizedOrderNo(op.OriginalOrderNo)
			similar := false
			if op.BrokerOrderNo == "" && op.OriginalOrderNo == "" {
				similar = symbol != "" && symbol == strings.ToUpper(op.Symbol)
			}
			if exact || byOrig || similar {
				candidates = append(candidates, candidate{row: row, exact: exact, byOrig: byOrig})
			}
		}
	}
	input.Candidates = len(candidates)
	if len(candidates) == 1 {
		row := candidates[0].row
		orderNo := rawFact(row, "order_no")
		origNo := rawFact(row, "original_order_no")
		if candidates[0].exact {
			input.Identity = "order_number"
			input.OrderNo = orderNo
			input.ExpectedOrderNo = op.BrokerOrderNo
		} else {
			input.Identity = "heuristic"
			input.OrderNo = orderNo
		}
		if origNo != "" && input.OriginalOrderNo == "" {
			input.OriginalOrderNo = origNo
		}
		// F-5: a mutation-kind name/code alone (e.g. LS MrcTpNm, KIS 01/02) never
		// proves a replacement; only the order state text is mapped.
		if state := rawFact(row, "state"); state != "" {
			input.State = normalizeReconcileState(state)
		}
		if v := rawFact(row, "ordered_qty"); v != "" {
			input.Ordered = v
		}
		if v := rawFact(row, "filled_qty"); v != "" {
			input.Filled = v
		}
		if v := rawFact(row, "remaining_qty"); v != "" {
			input.Remaining = v
		}
		if v := rawFact(row, "cancelled_qty"); v != "" {
			input.Cancelled = v
		}
		if op.Operation == reconcileOperationReplace {
			input.ReplacementOrderNo = orderNo
			if input.ReplacementOrderNo != "" && normalizedOrderNo(input.OriginalOrderNo) == normalizedOrderNo(op.BrokerOrderNo) && input.State == "replaced" {
				input.MutationConfirmed = true
			}
		}
		if op.Operation == reconcileOperationStopNew {
			if stop, ok := parseReconcileQty(rawFact(row, "stop_price")); ok && stop > 0 &&
				brokerStopSpecFor(op.Provider, op.Market).matchesOpenOrderType(rawFact(row, "order_type")) {
				input.StopVerified = true
			}
		}
		if input.State == "cancelled" {
			input.CancelConfirmed = true
		}
	}
	if result.Scope == "" {
		input.ObservedScope = ""
	} else if result.Scope == op.Provider+"|"+op.Profile+"|"+op.AccountRef+"|"+op.Market {
		// The account-level read covers this operation's symbol scope.
		input.ObservedScope = op.ScopeKey()
	}
	return input
}

func normalizeReconcileState(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(lower, "취소") && !strings.Contains(lower, "정정"):
		return "cancelled"
	case strings.Contains(lower, "정정"), strings.Contains(lower, "replace"):
		return "replaced"
	case strings.Contains(lower, "완료"), strings.Contains(lower, "filled"), strings.Contains(lower, "체결"):
		if strings.Contains(lower, "부분") || strings.Contains(lower, "partial") {
			return "live"
		}
		return "filled"
	case lower == "live", lower == "접수", lower == "open", lower == "pending":
		return "live"
	}
	return raw
}

// ReconcileUnregisteredCancelInput is the post-send evidence of an independent
// cancel (PLAN.md §3.2 item 3).
type ReconcileUnregisteredCancelInput struct {
	OperationID     string `json:"operation_id"`
	UserID          string `json:"user_id"`
	JobID           string `json:"job_id"`
	Provider        string `json:"provider"`
	Profile         string `json:"profile"`
	AccountRef      string `json:"account_ref"`
	Market          string `json:"market"`
	Symbol          string `json:"symbol"`
	TradingDate     string `json:"trading_date"`
	OriginalOrderNo string `json:"original_order_no"`
	C1Outcome       string `json:"c1_outcome"`
	BrokerOrderNo   string `json:"broker_order_no"`
	EvidenceRef     string `json:"evidence_ref"`
	EvidenceSHA256  string `json:"evidence_sha256"`
}

// RegisterUnregisteredCancel records an independent cancel that was sent even
// though pre-registration failed, so the runner can recover its original order.
func (s *OrderReconcileService) RegisterUnregisteredCancel(in ReconcileUnregisteredCancelInput) error {
	actor := "manual"
	if in.JobID != "" {
		actor = "watch_bot"
	}
	if in.OperationID == "" || in.Provider == "" || in.Profile == "" || in.AccountRef == "" || in.Symbol == "" || (in.Market != "kr" && in.Market != "us") || in.OriginalOrderNo == "" {
		return &ReconcileError{Code: "invalid_reconcile_register", Message: "미등록 취소 증거가 올바르지 않습니다"}
	}
	outcome := in.C1Outcome
	if outcome != "accepted" && outcome != "rejected" {
		outcome = "unknown"
	}
	return s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if old := s.ops[in.OperationID]; old != nil {
			return nil
		}
		now := s.now()
		op := &ReconcileOperation{
			OperationID: in.OperationID, RootID: in.OperationID, Operation: reconcileOperationOrphanCancel, Actor: actor, UserID: in.UserID, JobID: in.JobID,
			Provider: in.Provider, Profile: in.Profile, AccountRef: in.AccountRef, Market: in.Market, Symbol: strings.ToUpper(in.Symbol),
			OriginalOrderNo: in.OriginalOrderNo, TradingDate: in.TradingDate, State: reconcileStateResponseRecorded,
			SendState: "true", C1Outcome: outcome, BrokerOrderNo: in.BrokerOrderNo, EvidenceRef: in.EvidenceRef, EvidenceSHA256: in.EvidenceSHA256,
			QueryStatus: reconcileQueryIdle, Revision: 1, CreatedAt: now, UpdatedAt: now,
			Observations: []ReconcileObservation{}, Closures: []ReconcileClosure{},
		}
		if outcome == "unknown" {
			if err := s.lockSymbolLocked(op, "주문 결과 미확인", now); err != nil {
				return ErrReconcileUnavailable
			}
		}
		if err := s.writeObject("operations", op.OperationID, op); err != nil {
			return ErrReconcileUnavailable
		}
		s.ops[op.OperationID] = op
		return nil
	})
}

// SetPageSource wires the broker read adapter used by every reconcile round.
func (s *OrderReconcileService) SetPageSource(source ReconcilePageSource) {
	if s != nil && s.runner != nil {
		s.runner.SetSource(source)
	}
}
