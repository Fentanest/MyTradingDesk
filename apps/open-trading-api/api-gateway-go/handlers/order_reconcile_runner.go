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
	f := &reconcileFlight{done: make(chan struct{})}
	r.flights[key] = f
	r.mu.Unlock()
	go func() {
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
	if r.flights[key] != nil {
		r.mu.Unlock()
		return
	}
	f := &reconcileFlight{done: make(chan struct{})}
	r.flights[key] = f
	r.mu.Unlock()
	go func() {
		f.err = r.run(context.Background(), provider, profile, accountRef, market)
		r.mu.Lock()
		delete(r.flights, key)
		r.mu.Unlock()
		close(f.done)
	}()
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
	ops := append([]*ReconcileOperation(nil), r.svc.operationsInScope(provider, profile, accountRef, market)...)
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
		if op.ReconcileStatus() != reconcileStatusUnresolved && op.QueryStatus != reconcileQueryFailed {
			continue
		}
		input := buildReconcileInput(contract, op, result)
		input.OperationID = op.OperationID
		decision := reconcile.Decide(contract, input)
		queryStatus := reconcileQueryIdle
		if err := r.svc.ApplyDecision(op.OperationID, input, decision, queryStatus); err != nil {
			return err
		}
	}
	return nil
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
		if state := rawFact(row, "state", "mutation_kind_name"); state != "" {
			input.State = normalizeReconcileState(state)
		} else if mutation := rawFact(row, "mutation_kind"); mutation != "" {
			input.State = normalizeReconcileState(mutation)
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
			if state := rawFact(row, "mutation_kind"); state != "" && input.State == "replaced" {
				input.MutationConfirmed = true
			}
			if input.ReplacementOrderNo != "" && normalizedOrderNo(input.OriginalOrderNo) == normalizedOrderNo(op.BrokerOrderNo) && input.State == "replaced" {
				input.MutationConfirmed = true
			}
		}
		if op.Operation == reconcileOperationStopNew {
			if rawFact(row, "stop_price") != "" && rawFact(row, "order_type") != "" {
				input.StopVerified = true
			}
		}
		if input.State == "cancelled" {
			input.CancelConfirmed = true
		}
	}
	if result.Scope == "" {
		input.ObservedScope = ""
	}
	return input
}

func normalizeReconcileState(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(lower, "취소") && !strings.Contains(lower, "정정"):
		return "cancelled"
	case strings.Contains(lower, "정정"), strings.Contains(lower, "replace"), lower == "01", lower == "02":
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

// RegisterUnregisteredCancel records an independent cancel that was sent even
// though pre-registration failed, so the runner can recover its original order.
func (s *OrderReconcileService) RegisterUnregisteredCancel(in ReconcileRegisterInput) error {
	in.Actor = "manual"
	if in.Operation == "" {
		in.Operation = reconcileOperationOrphanCancel
	}
	if in.OperationID == "" || !validReconcileOperation(in.Operation) || in.Provider == "" || in.Profile == "" || in.AccountRef == "" || in.Symbol == "" {
		return &ReconcileError{Code: "invalid_reconcile_register", Message: "미등록 취소 증거가 올바르지 않습니다"}
	}
	return s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if old := s.ops[in.OperationID]; old != nil {
			return nil
		}
		now := s.now()
		op := &ReconcileOperation{
			OperationID: in.OperationID, Operation: in.Operation, Actor: in.Actor, UserID: in.UserID, JobID: in.JobID,
			Provider: in.Provider, Profile: in.Profile, AccountRef: in.AccountRef, Market: in.Market, Symbol: strings.ToUpper(in.Symbol),
			OriginalOrderNo: in.OriginalOrderNo, TradingDate: in.TradingDate, State: reconcileStatePrepared,
			SendState: "unknown", C1Outcome: "unknown", QueryStatus: reconcileQueryIdle, Revision: 1, CreatedAt: now, UpdatedAt: now,
			Observations: []ReconcileObservation{}, Closures: []ReconcileClosure{},
		}
		if err := s.lockSymbolLocked(op, "주문 결과 미확인", now); err != nil {
			return ErrReconcileUnavailable
		}
		if err := s.writeObject("operations", op.OperationID, op); err != nil {
			return ErrReconcileUnavailable
		}
		s.ops[op.OperationID] = op
		return nil
	})
}
