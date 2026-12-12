package handlers

// PLAN.md §3.1–3.4 persistent, shared order-reconcile ledger for every broker
// and both markets. It records order intent before physical sending, keeps
// broker observations append-only, and separates D1 (explicit, generation-
// guarded resume) from D2 (symbol-only lock for a complete unknown response).
// Nothing here sends an order or releases a lock automatically.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
)

const (
	reconcileOperationNew          = "new"
	reconcileOperationReplace      = "replace"
	reconcileOperationCancel       = "cancel"
	reconcileOperationStopNew      = "stop_new"
	reconcileOperationStopCancel   = "stop_cancel"
	reconcileOperationOrphanCancel = "orphan_cancel"

	reconcileStatePrepared         = "prepared"
	reconcileStateResponseRecorded = "response_recorded"
	reconcileStateObserved         = "observed"
	reconcileStateApplied          = "applied"

	reconcileStatusUnresolved     = "unresolved"
	reconcileStatusConfirmed      = "confirmed"
	reconcileStatusOperatorClosed = "operator_closed"
	reconcileStatusContradiction  = "contradiction"

	reconcileQueryIdle    = "idle"
	reconcileQueryRunning = "running"
	reconcileQueryFailed  = "read_failed"

	reconcileCodeConnectionHalt = "broker_connection_halted"
	reconcileCodeSymbolLocked   = "symbol_reconcile_locked"
)

var (
	ErrReconcileUnavailable = errors.New("order reconcile ledger unavailable")
	ErrReconcileNotFound    = errors.New("order reconcile operation not found")
	ErrReconcileConflict    = errors.New("order reconcile conflict")
)

// ReconcileBlocked is a pre-send policy rejection (not an I/O failure).
type ReconcileBlocked struct {
	Code    string
	Message string
}

func (e *ReconcileBlocked) Error() string { return e.Code + ": " + e.Message }

// ReconcileError is a validation/evidence failure with a public-safe code.
type ReconcileError struct {
	Code    string
	Message string
}

func (e *ReconcileError) Error() string { return e.Code + ": " + e.Message }

type ReconcileObservation struct {
	At          string              `json:"at"`
	Source      string              `json:"source"`
	Reason      string              `json:"reason,omitempty"`
	QueryStatus string              `json:"query_status,omitempty"`
	Decision    *reconcile.Decision `json:"decision,omitempty"`
	Detail      json.RawMessage     `json:"detail,omitempty"`
}

type ReconcileClosure struct {
	Assertion   string              `json:"assertion"`
	EvidenceRef string              `json:"evidence_ref"`
	EvidenceSHA string              `json:"evidence_sha256"`
	Reason      string              `json:"reason"`
	OrderNo     string              `json:"order_no,omitempty"`
	Quantity    string              `json:"quantity,omitempty"`
	Filled      string              `json:"filled,omitempty"`
	Actor       string              `json:"actor"`
	At          string              `json:"at"`
	Decision    *reconcile.Decision `json:"decision,omitempty"`
}

type ReconcileOwnerAck struct {
	DecisionRevision        int64  `json:"decision_revision"`
	OwnerAccountingRevision int64  `json:"owner_accounting_revision"`
	OrderNo                 string `json:"order_no,omitempty"`
	CumulativeCursor        string `json:"cumulative_cursor,omitempty"`
	CumulativeAmount        string `json:"cumulative_amount,omitempty"`
	AppliedAt               string `json:"applied_at"`
}

type ReconcileReservationRelease struct {
	Applied               bool   `json:"applied"`
	StatusLabel           string `json:"status_label"`
	Reason                string `json:"reason,omitempty"`
	SessionEndEvidenceRef string `json:"session_end_evidence_ref,omitempty"`
	DailyZeroEvidenceRef  string `json:"daily_zero_evidence_ref,omitempty"`
	At                    string `json:"at,omitempty"`
}

// ReconcileOperation is durable. revision increments on every append.
type ReconcileOperation struct {
	OperationID          string                       `json:"operation_id"`
	RootID               string                       `json:"root_id,omitempty"`
	Operation            string                       `json:"operation"`
	Actor                string                       `json:"actor"`
	UserID               string                       `json:"user_id,omitempty"`
	JobID                string                       `json:"job_id,omitempty"`
	Provider             string                       `json:"provider"`
	Profile              string                       `json:"profile"`
	AccountRef           string                       `json:"account_ref"`
	Market               string                       `json:"market"`
	Venue                string                       `json:"venue,omitempty"`
	Currency             string                       `json:"currency,omitempty"`
	Symbol               string                       `json:"symbol"`
	Side                 string                       `json:"side,omitempty"`
	Quantity             string                       `json:"quantity,omitempty"`
	Price                string                       `json:"price,omitempty"`
	OrderType            string                       `json:"order_type,omitempty"`
	TradingDate          string                       `json:"trading_date,omitempty"`
	OriginalOrderNo      string                       `json:"original_order_no,omitempty"`
	State                string                       `json:"state"`
	SendState            string                       `json:"send_state"`
	C1Outcome            string                       `json:"c1_outcome"`
	C1Code               string                       `json:"c1_code,omitempty"`
	BrokerOrderNo        string                       `json:"broker_order_no,omitempty"`
	OrganizationNo       string                       `json:"organization_no,omitempty"`
	EvidenceRef          string                       `json:"evidence_ref,omitempty"`
	EvidenceSHA256       string                       `json:"evidence_sha256,omitempty"`
	RawEvidenceError     string                       `json:"raw_evidence_error,omitempty"`
	Revision             int64                        `json:"revision"`
	ReconcileInput       *reconcile.Input             `json:"reconcile_input,omitempty"`
	ReconcileDecision    *reconcile.Decision          `json:"reconcile_decision,omitempty"`
	QueryStatus          string                       `json:"query_status"`
	LastQueryAt          string                       `json:"last_query_at,omitempty"`
	LastSuccessAt        string                       `json:"last_success_at,omitempty"`
	QueryErrorLabel      string                       `json:"query_error_label,omitempty"`
	Observations         []ReconcileObservation       `json:"observations"`
	Closures             []ReconcileClosure           `json:"closures"`
	V1ReservationRelease *ReconcileReservationRelease `json:"v1_reservation_release,omitempty"`
	OwnerAck             *ReconcileOwnerAck           `json:"owner_ack,omitempty"`
	DecisionRevision     int64                        `json:"decision_revision,omitempty"`
	FilledQty            *uint64                      `json:"filled_qty,omitempty"`
	CumulativeAmount     *uint64                      `json:"cumulative_amount,omitempty"`
	CreatedAt            string                       `json:"created_at"`
	UpdatedAt            string                       `json:"updated_at"`
}

func (o *ReconcileOperation) ScopeKey() string {
	return o.Provider + "|" + o.Profile + "|" + o.AccountRef + "|" + o.Market + "|" + strings.ToUpper(o.Symbol)
}

func (o *ReconcileOperation) ConnectionKey() string { return o.Provider + "|" + o.Profile }

type ReconcileSymbolLock struct {
	ScopeKey   string `json:"scope_key"`
	Provider   string `json:"provider"`
	Profile    string `json:"profile"`
	AccountRef string `json:"account_ref"`
	Market     string `json:"market"`
	Symbol     string `json:"symbol"`
	Generation int64  `json:"generation"`
	Locked     bool   `json:"locked"`
	Resumable  bool   `json:"resumable"`
	LockedAt   string `json:"locked_at,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type ReconcileConnectionHalt struct {
	ConnectionKey string `json:"connection_key"`
	Provider      string `json:"provider"`
	Profile       string `json:"profile"`
	Generation    int64  `json:"generation"`
	Halted        bool   `json:"halted"`
	Resumable     bool   `json:"resumable"`
	Reason        string `json:"reason,omitempty"`
	HaltedAt      string `json:"halted_at,omitempty"`
}

type OrderReconcileService struct {
	mu       sync.Mutex
	root     string
	writable bool
	ops      map[string]*ReconcileOperation
	locks    map[string]*ReconcileSymbolLock
	halts    map[string]*ReconcileConnectionHalt
	recovery []map[string]any
	runner   *OrderReconcileRunner
	clock    func() time.Time
	dataRoot string
	// accountScopeKey is the owner-only HMAC key for account_ref, separate from
	// the portfolio HMAC key. Missing/damaged key => not writable.
	accountScopeKey []byte
}

// Close waits for in-flight reconcile rounds; no new rounds start afterwards.
func (s *OrderReconcileService) Close() {
	if s != nil {
		s.runner.Close()
	}
}

func NewOrderReconcileService(dataRoot string) *OrderReconcileService {
	s := &OrderReconcileService{
		writable: dataRoot != "",
		dataRoot: dataRoot,
		ops:      map[string]*ReconcileOperation{},
		locks:    map[string]*ReconcileSymbolLock{},
		halts:    map[string]*ReconcileConnectionHalt{},
		clock:    func() time.Time { return time.Now().UTC() },
	}
	if !s.writable {
		return s
	}
	s.root = filepath.Join(dataRoot, "order-reconcile-ops")
	if err := s.ensureDirs(); err != nil {
		s.writable = false
		return s
	}
	if key, err := orderguard.LoadOrCreateAccountScopeKey(filepath.Join(s.root, "account-scope.key")); err != nil {
		s.writable = false
	} else {
		s.accountScopeKey = key
	}
	s.load()
	s.runner = NewOrderReconcileRunner(s)
	return s
}

// AccountRef is the keyed non-secret account scope; "" when no key is loaded.
func (s *OrderReconcileService) AccountRef(provider, profile, account string) string {
	if s == nil || len(s.accountScopeKey) < 32 {
		return ""
	}
	return orderguard.AccountRefWithKey(s.accountScopeKey, provider, profile, account)
}

func (s *OrderReconcileService) Writable() bool { return s != nil && s.writable }

func (s *OrderReconcileService) dir(parts ...string) string {
	return filepath.Join(append([]string{s.root}, parts...)...)
}

func (s *OrderReconcileService) ensureDirs() error {
	for _, name := range []string{"", "operations", "symbol-locks", "connection-halts", "audit"} {
		path := s.dir(name)
		if err := os.MkdirAll(path, 0700); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			return errors.New("order reconcile directory permissions")
		}
	}
	return nil
}

func reconcileDigest(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func (s *OrderReconcileService) atomicWrite(path string, raw []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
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
	return syncInputDir(dir)
}

func (s *OrderReconcileService) writeObject(dir, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.atomicWrite(filepath.Join(s.dir(dir), reconcileDigest([]byte(key))+".json"), raw)
}

func (s *OrderReconcileService) readDir(dir string, each func([]byte) error) {
	entries, err := os.ReadDir(s.dir(dir))
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := readPrivateReconcileFile(filepath.Join(s.dir(dir), entry.Name()))
		if err != nil {
			continue
		}
		_ = each(raw)
	}
}

func readPrivateReconcileFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 8<<20 {
		return nil, errors.New("order reconcile file invalid")
	}
	return os.ReadFile(path)
}

func (s *OrderReconcileService) load() {
	s.readDir("operations", func(raw []byte) error {
		var op ReconcileOperation
		if json.Unmarshal(raw, &op) == nil && op.OperationID != "" {
			s.ops[op.OperationID] = &op
		}
		return nil
	})
	s.readDir("symbol-locks", func(raw []byte) error {
		var l ReconcileSymbolLock
		if json.Unmarshal(raw, &l) == nil && l.ScopeKey != "" {
			s.locks[l.ScopeKey] = &l
		}
		return nil
	})
	s.readDir("connection-halts", func(raw []byte) error {
		var h ReconcileConnectionHalt
		if json.Unmarshal(raw, &h) == nil && h.ConnectionKey != "" {
			s.halts[h.ConnectionKey] = &h
		}
		return nil
	})
}

// lockedChange serializes ledger mutations in-process and across processes.
func (s *OrderReconcileService) lockedChange(fn func() error) error {
	if !s.Writable() {
		return ErrReconcileUnavailable
	}
	unlock, err := lockInputDir(s.root)
	if err != nil {
		return ErrReconcileUnavailable
	}
	defer unlock()
	return fn()
}

func (s *OrderReconcileService) now() string { return s.clock().UTC().Format(time.RFC3339Nano) }

func validReconcileOperation(op string) bool {
	switch op {
	case reconcileOperationNew, reconcileOperationReplace, reconcileOperationCancel,
		reconcileOperationStopNew, reconcileOperationStopCancel, reconcileOperationOrphanCancel:
		return true
	}
	return false
}

func independentCancel(op string) bool {
	return op == reconcileOperationCancel || op == reconcileOperationOrphanCancel
}

type ReconcileRegisterInput struct {
	OperationID     string `json:"operation_id"`
	RootID          string `json:"root_id"`
	Operation       string `json:"operation"`
	Actor           string `json:"actor"`
	UserID          string `json:"user_id"`
	JobID           string `json:"job_id"`
	Provider        string `json:"provider"`
	Profile         string `json:"profile"`
	AccountRef      string `json:"account_ref"`
	Market          string `json:"market"`
	Venue           string `json:"venue"`
	Currency        string `json:"currency"`
	Symbol          string `json:"symbol"`
	Side            string `json:"side"`
	Quantity        string `json:"quantity"`
	Price           string `json:"price"`
	OrderType       string `json:"order_type"`
	TradingDate     string `json:"trading_date"`
	OriginalOrderNo string `json:"original_order_no"`
}

func (s *OrderReconcileService) Register(in ReconcileRegisterInput) (*ReconcileOperation, error) {
	if in.OperationID == "" || !validReconcileOperation(in.Operation) || in.Provider == "" || in.Profile == "" || in.AccountRef == "" || (in.Market != "kr" && in.Market != "us") || in.Symbol == "" {
		return nil, &ReconcileError{Code: "invalid_reconcile_register", Message: "대사 사전 등록 입력이 올바르지 않습니다"}
	}
	if in.Actor == "" {
		in.Actor = "manual"
	}
	var out *ReconcileOperation
	err := s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if old := s.ops[in.OperationID]; old != nil {
			return nil
		}
		if h := s.halts[in.Provider+"|"+in.Profile]; h != nil && h.Halted && !independentCancel(in.Operation) {
			return &ReconcileBlocked{Code: reconcileCodeConnectionHalt, Message: "증권사 연결이 대사 확인 전까지 정지되어 있습니다"}
		}
		scope := in.Provider + "|" + in.Profile + "|" + in.AccountRef + "|" + in.Market + "|" + strings.ToUpper(in.Symbol)
		if l := s.locks[scope]; l != nil && l.Locked && !independentCancel(in.Operation) {
			return &ReconcileBlocked{Code: reconcileCodeSymbolLocked, Message: "이 종목은 주문 결과 대사 확인 전까지 신규 주문이 정지되어 있습니다"}
		}
		now := s.now()
		op := &ReconcileOperation{
			OperationID: in.OperationID, RootID: in.RootID, Operation: in.Operation, Actor: in.Actor,
			UserID: in.UserID, JobID: in.JobID, Provider: in.Provider, Profile: in.Profile, AccountRef: in.AccountRef,
			Market: in.Market, Venue: in.Venue, Currency: in.Currency, Symbol: strings.ToUpper(in.Symbol),
			Side: in.Side, Quantity: in.Quantity, Price: in.Price, OrderType: in.OrderType, TradingDate: in.TradingDate,
			OriginalOrderNo: in.OriginalOrderNo, State: reconcileStatePrepared, SendState: "false", C1Outcome: "not_sent",
			QueryStatus: reconcileQueryIdle, Revision: 1, CreatedAt: now, UpdatedAt: now,
			Observations: []ReconcileObservation{}, Closures: []ReconcileClosure{},
		}
		if err := s.writeObject("operations", op.OperationID, op); err != nil {
			return ErrReconcileUnavailable
		}
		s.ops[op.OperationID] = op
		out = cloneOperation(op) // clone under s.mu: the runner mutates live ops
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		s.mu.Lock()
		out = cloneOperation(s.ops[in.OperationID])
		s.mu.Unlock()
	}
	return out, nil
}

func cloneOperation(op *ReconcileOperation) *ReconcileOperation {
	if op == nil {
		return nil
	}
	raw, _ := json.Marshal(op)
	var copy ReconcileOperation
	_ = json.Unmarshal(raw, &copy)
	return &copy
}

type ReconcileResultInput struct {
	OperationID      string `json:"operation_id"`
	SendState        string `json:"send_state"`
	C1Outcome        string `json:"c1_outcome"`
	C1Code           string `json:"c1_code"`
	BrokerOrderNo    string `json:"broker_order_no"`
	OrganizationNo   string `json:"organization_no"`
	EvidenceRef      string `json:"evidence_ref"`
	EvidenceSHA256   string `json:"evidence_sha256"`
	RawEvidenceError string `json:"raw_evidence_error"`
}

func normalizeSendState(v string) string {
	switch v {
	case "true", "false", "unknown":
		return v
	}
	return "unknown"
}

func (s *OrderReconcileService) RecordResult(in ReconcileResultInput) (*ReconcileOperation, error) {
	var out *ReconcileOperation
	err := s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		op := s.ops[in.OperationID]
		if op == nil {
			return ErrReconcileNotFound
		}
		now := s.now()
		op.SendState = normalizeSendState(in.SendState)
		op.C1Outcome = in.C1Outcome
		op.C1Code = in.C1Code
		op.BrokerOrderNo = in.BrokerOrderNo
		op.OrganizationNo = in.OrganizationNo
		op.EvidenceRef = in.EvidenceRef
		op.EvidenceSHA256 = in.EvidenceSHA256
		op.RawEvidenceError = in.RawEvidenceError
		op.State = reconcileStateResponseRecorded
		op.Revision++
		op.UpdatedAt = now
		unknown := in.C1Outcome == "unknown" || op.SendState == "unknown"
		if unknown {
			evidenceOK := in.EvidenceRef != "" && in.EvidenceSHA256 != "" && in.RawEvidenceError == ""
			if evidenceOK {
				// D2: complete evidence locks only this symbol.
				if err := s.lockSymbolLocked(op, "주문 결과 미확인", now); err != nil {
					return ErrReconcileUnavailable
				}
				op.QueryStatus = reconcileQueryIdle
			} else {
				// Damaged/absent evidence halts the whole connection.
				if err := s.haltConnectionLocked(op, "증거 기록 손상", now); err != nil {
					return ErrReconcileUnavailable
				}
			}
		} else if in.C1Outcome == "accepted" && in.BrokerOrderNo != "" {
			op.State = reconcileStateObserved
		}
		if err := s.writeObject("operations", op.OperationID, op); err != nil {
			return ErrReconcileUnavailable
		}
		out = cloneOperation(op) // clone while s.mu is held: the runner mutates live ops
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *OrderReconcileService) lockSymbolLocked(op *ReconcileOperation, reason, now string) error {
	scope := op.ScopeKey()
	l := s.locks[scope]
	if l != nil && l.Locked {
		// A new unknown or contradiction during a pending resume must not be
		// resumable and must invalidate the generation the operator saw.
		if l.Resumable {
			l.Resumable = false
			l.Generation++
			return s.writeObject("symbol-locks", scope, l)
		}
		return nil
	}
	generation := int64(1)
	if l != nil {
		generation = l.Generation + 1
	}
	l = &ReconcileSymbolLock{
		ScopeKey: scope, Provider: op.Provider, Profile: op.Profile, AccountRef: op.AccountRef,
		Market: op.Market, Symbol: op.Symbol, Generation: generation, Locked: true, Resumable: false,
		LockedAt: now, Reason: reason,
	}
	if err := s.writeObject("symbol-locks", scope, l); err != nil {
		return err
	}
	s.locks[scope] = l
	return nil
}

func (s *OrderReconcileService) haltConnectionLocked(op *ReconcileOperation, reason, now string) error {
	key := op.ConnectionKey()
	h := s.halts[key]
	generation := int64(1)
	if h != nil {
		generation = h.Generation + 1
	}
	h = &ReconcileConnectionHalt{
		ConnectionKey: key, Provider: op.Provider, Profile: op.Profile, Generation: generation,
		Halted: true, Resumable: false, Reason: reason, HaltedAt: now,
	}
	if err := s.writeObject("connection-halts", key, h); err != nil {
		return err
	}
	s.halts[key] = h
	return nil
}

// MarkSymbolResumable is D1's projection only: reconciliation confirmation
// never unlocks. The lock stays active until an explicit operator resume.
func (s *OrderReconcileService) MarkSymbolResumable(scopeKey string) error {
	return s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		l := s.locks[scopeKey]
		if l == nil || !l.Locked {
			return nil
		}
		l.Resumable = true
		return s.writeObject("symbol-locks", scopeKey, l)
	})
}

func (s *OrderReconcileService) Operation(id string) (*ReconcileOperation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op := s.ops[id]
	return cloneOperation(op), op != nil
}

// Unresolved returns operations still lacking a decision (desk projections).
func (s *OrderReconcileService) Unresolved(userID, jobID, provider, profile, market string) []ReconcileOperation {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []ReconcileOperation{}
	for _, op := range s.ops {
		if !pendingFilter(op, userID, jobID, provider, profile, market) {
			continue
		}
		if op.ReconcileStatus() == reconcileStatusUnresolved {
			out = append(out, *cloneOperation(op))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

func pendingFilter(op *ReconcileOperation, userID, jobID, provider, profile, market string) bool {
	return (userID == "" || op.UserID == userID) && (jobID == "" || op.JobID == jobID) &&
		(provider == "" || op.Provider == provider) && (profile == "" || op.Profile == profile) &&
		(market == "" || op.Market == market)
}

// ReconcilePendingDTO is the watch-bot pull contract (Rust PendingOperation).
type ReconcilePendingDTO struct {
	OperationID             string             `json:"operation_id"`
	Symbol                  string             `json:"symbol"`
	Market                  string             `json:"market"`
	TradingDate             string             `json:"trading_date"`
	DecisionRevision        int64              `json:"decision_revision"`
	OwnerAccountingRevision int64              `json:"owner_accounting_revision"`
	OrderNo                 string             `json:"order_no"`
	Input                   reconcile.Input    `json:"input"`
	Decision                reconcile.Decision `json:"decision"`
	FilledQty               *uint64            `json:"filled_qty"`
	CumulativeAmount        *uint64            `json:"cumulative_amount"`
}

func ownerAckPending(op *ReconcileOperation) bool {
	return op.OwnerAck == nil || op.OwnerAck.DecisionRevision < op.DecisionRevision
}

// Pending returns decided operations whose owner has not ACKed the current
// decision revision, in the shape the core engine re-verifies and applies.
func (s *OrderReconcileService) Pending(userID, jobID, provider, profile, market string) []ReconcilePendingDTO {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []ReconcilePendingDTO{}
	for _, op := range s.ops {
		if !pendingFilter(op, userID, jobID, provider, profile, market) || op.ReconcileDecision == nil || op.ReconcileInput == nil || !ownerAckPending(op) {
			continue
		}
		orderNo := op.BrokerOrderNo
		if r := op.ReconcileInput.Resolution; r != nil && strings.TrimSpace(r.OrderNo) != "" {
			orderNo = r.OrderNo
		}
		var ownerRev int64
		if op.OwnerAck != nil {
			ownerRev = op.OwnerAck.OwnerAccountingRevision
		}
		out = append(out, ReconcilePendingDTO{
			OperationID: op.OperationID, Symbol: op.Symbol, Market: op.Market, TradingDate: op.TradingDate,
			DecisionRevision: op.DecisionRevision, OwnerAccountingRevision: ownerRev, OrderNo: orderNo,
			Input: *op.ReconcileInput, Decision: *op.ReconcileDecision, FilledQty: op.FilledQty, CumulativeAmount: op.CumulativeAmount,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OperationID < out[j].OperationID })
	return out
}

func opNeedsOwnerAck(op *ReconcileOperation) bool {
	if op.Actor != "watch_bot" || op.ReconcileDecision == nil {
		return false
	}
	switch op.ReconcileDecision.LedgerEffect {
	case "", "none", "reopen", "close_keep_reservation":
		return false
	}
	return ownerAckPending(op)
}

// pendingOwnerAckInScope counts watch-bot decisions that change the owner
// ledger and are not yet ACKed. Resume is refused while any exist.
func (s *OrderReconcileService) pendingOwnerAckInScope(scopeKey string) int {
	n := 0
	for _, op := range s.ops {
		if op.ScopeKey() == scopeKey && opNeedsOwnerAck(op) {
			n++
		}
	}
	return n
}

// refreshResumableLocked is the single D1 rule: a lock becomes resumable only
// when nothing is unresolved, no owner ACK is pending and evidence verifies.
func (s *OrderReconcileService) refreshResumableLocked(scopeKey string) error {
	l := s.locks[scopeKey]
	if l == nil || !l.Locked {
		return nil
	}
	want := s.unresolvedInScope(scopeKey) == 0 && s.pendingOwnerAckInScope(scopeKey) == 0 && s.verifyEvidenceLocked(scopeKey) == nil
	if l.Resumable == want {
		return nil
	}
	l.Resumable = want
	return s.writeObject("symbol-locks", scopeKey, l)
}

func (o *ReconcileOperation) ReconcileStatus() string {
	if o.ReconcileDecision != nil && o.ReconcileDecision.Status != "" {
		return o.ReconcileDecision.Status
	}
	if o.State == reconcileStatePrepared {
		return reconcileStatusUnresolved
	}
	return reconcileStatusUnresolved
}

func (s *OrderReconcileService) Ack(in ReconcileOwnerAck, operationID string) error {
	return s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		op := s.ops[operationID]
		if op == nil {
			return ErrReconcileNotFound
		}
		if op.OwnerAck != nil && op.OwnerAck.DecisionRevision == in.DecisionRevision {
			return nil
		}
		in.AppliedAt = s.now()
		op.OwnerAck = &in
		op.Revision++
		op.UpdatedAt = in.AppliedAt
		if err := s.writeObject("operations", op.OperationID, op); err != nil {
			return err
		}
		return s.refreshResumableLocked(op.ScopeKey())
	})
}

// ApplyDecision records the runner's read-only decision. A confirmed or
// operator-closed result marks the symbol lock resumable but never releases it.
func (s *OrderReconcileService) ApplyDecision(operationID string, input reconcile.Input, decision reconcile.Decision, queryStatus string) error {
	return s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		op := s.ops[operationID]
		if op == nil {
			return ErrReconcileNotFound
		}
		now := s.now()
		op.ReconcileInput = &input
		op.ReconcileDecision = &decision
		op.Revision++
		op.DecisionRevision = op.Revision
		op.UpdatedAt = now
		op.LastQueryAt = now
		if q, ok := parseReconcileQty(input.Filled); ok && (decision.Status == reconcileStatusConfirmed || decision.Status == reconcileStatusContradiction) {
			op.FilledQty = &q
		}
		op.QueryStatus = queryStatus
		if queryStatus == reconcileQueryIdle {
			op.LastSuccessAt = now
			op.QueryErrorLabel = ""
		}
		op.Observations = append(op.Observations, ReconcileObservation{At: now, Source: "reconcile_runner", QueryStatus: queryStatus, Decision: &decision})
		switch decision.Status {
		case reconcileStatusContradiction:
			op.State = reconcileStateObserved
			// Later contradiction reopens protection (F-3).
			if err := s.lockSymbolLocked(op, "대사 모순 재개방", now); err != nil {
				return ErrReconcileUnavailable
			}
		case reconcileStatusConfirmed:
			if op.State != reconcileStateApplied {
				op.State = reconcileStateObserved
			}
		}
		if err := s.writeObject("operations", op.OperationID, op); err != nil {
			return ErrReconcileUnavailable
		}
		if err := s.refreshResumableLocked(op.ScopeKey()); err != nil {
			return ErrReconcileUnavailable
		}
		return nil
	})
}

func (s *OrderReconcileService) setQueryFailed(operationID, label string) {
	_ = s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		op := s.ops[operationID]
		if op == nil {
			return nil
		}
		op.QueryStatus = reconcileQueryFailed
		op.QueryErrorLabel = label
		op.LastQueryAt = s.now()
		op.Revision++
		op.UpdatedAt = op.LastQueryAt
		op.Observations = append(op.Observations, ReconcileObservation{At: op.LastQueryAt, Source: "reconcile_runner", QueryStatus: reconcileQueryFailed, Reason: label})
		return s.writeObject("operations", op.OperationID, op)
	})
}

func (s *OrderReconcileService) operationsInScope(provider, profile, accountRef, market string) []*ReconcileOperation {
	out := []*ReconcileOperation{}
	for _, op := range s.ops {
		if op.Provider != provider || op.Profile != profile || op.Market != market {
			continue
		}
		if accountRef != "" && op.AccountRef != accountRef {
			continue
		}
		out = append(out, op)
	}
	return out
}

func (s *OrderReconcileService) unresolvedInScope(scopeKey string) int {
	n := 0
	for _, op := range s.ops {
		if op.ScopeKey() != scopeKey {
			continue
		}
		if st := op.ReconcileStatus(); st == reconcileStatusUnresolved || st == reconcileStatusContradiction {
			n++
		}
	}
	return n
}

func (s *OrderReconcileService) appendRecovery(entry map[string]any) error {
	entry["at"] = s.now()
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.dir("audit", "recovery.log.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(raw, '\n')); err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	return err
}

var reconcileContractOnce sync.Once
var reconcileContract reconcile.Contract
var reconcileContractErr error

func loadReconcileContract() (reconcile.Contract, error) {
	reconcileContractOnce.Do(func() {
		paths := []string{"/app/contracts/order-reconcile-v1.json"}
		dir, _ := os.Getwd()
		for i := 0; i < 8; i++ {
			paths = append(paths, filepath.Join(dir, "contracts/order-reconcile-v1.json"))
			dir = filepath.Dir(dir)
		}
		for _, path := range paths {
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			c, err := reconcile.DecodeContract(raw)
			if err == nil && c.Version == 1 {
				reconcileContract = c
				return
			}
			reconcileContractErr = fmt.Errorf("order reconcile contract %s: %v", path, err)
			return
		}
		reconcileContractErr = errors.New("order reconcile contract is not installed")
	})
	return reconcileContract, reconcileContractErr
}

// ReconcileContract exposes the loaded contract for tests and the runner.
func ReconcileContract() (reconcile.Contract, error) { return loadReconcileContract() }

func sha256Hex(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func readBounded(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 8<<20 {
		return nil, errors.New("evidence_unavailable")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(info, after) || after.Mode().Perm() != 0600 {
		return nil, errors.New("evidence_changed")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20+1))
	if err != nil || len(raw) > 8<<20 {
		return nil, errors.New("evidence_unavailable")
	}
	return raw, nil
}

// resolveEvidenceRef maps an operator reference onto an existing private file.
func (s *OrderReconcileService) resolveEvidenceRef(d *Deps, ref string) (string, error) {
	if d == nil && s.dataRoot != "" {
		// Resume/integrity checks have no request Deps; the service already
		// knows the data root its ledger lives under.
		d = &Deps{DataRoot: s.dataRoot}
	}
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.Contains(ref, "..") {
		return "", &ReconcileError{Code: "operator_evidence_invalid", Message: "근거 원문을 확인할 수 없습니다"}
	}
	switch {
	case strings.HasPrefix(ref, "n18:"):
		id := strings.TrimPrefix(ref, "n18:")
		if len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "" || d == nil || d.DataRoot == "" {
			return "", &ReconcileError{Code: "operator_evidence_invalid", Message: "근거 원문을 확인할 수 없습니다"}
		}
		return filepath.Join(d.DataRoot, "n18-supervised-evidence", id, "result.json"), nil
	case strings.HasPrefix(ref, "gateway:"):
		name := strings.TrimPrefix(ref, "gateway:")
		if name == "" || strings.ContainsAny(name, `/\`) {
			return "", &ReconcileError{Code: "operator_evidence_invalid", Message: "근거 원문을 확인할 수 없습니다"}
		}
		root := "/app/order-reconcile-evidence"
		if d != nil && d.DataRoot != "" {
			root = filepath.Join(d.DataRoot, "order-reconcile-evidence")
		}
		return filepath.Join(root, name), nil
	case strings.HasPrefix(ref, "op:"):
		id := strings.TrimPrefix(ref, "op:")
		op := s.ops[id]
		if op == nil || op.EvidenceRef == "" {
			return "", &ReconcileError{Code: "operator_evidence_invalid", Message: "근거 원문을 확인할 수 없습니다"}
		}
		return s.resolveEvidenceRef(d, op.EvidenceRef)
	}
	return "", &ReconcileError{Code: "operator_evidence_invalid", Message: "근거 원문을 확인할 수 없습니다"}
}

// evidenceSupports checks that decoded evidence records the exact assertion
// values. A syntactically valid reference or hash is never enough.
func evidenceSupports(raw []byte, assertion, orderNo, quantity, filled string) (bool, string) {
	var body map[string]any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if dec.Decode(&body) != nil || body == nil {
		return false, "operator_evidence_invalid"
	}
	field := func(keys ...string) string {
		for _, key := range keys {
			if v, ok := body[key]; ok {
				switch x := v.(type) {
				case string:
					if strings.TrimSpace(x) != "" {
						return x
					}
				case json.Number:
					return x.String()
				}
			}
		}
		return ""
	}
	switch assertion {
	case "no_such_order_confirmed":
		if orderNo != "" || quantity != "" || filled != "" {
			return false, "operator_values_invalid"
		}
		complete, _ := body["complete"].(bool)
		candidates, ok := body["candidates"].(json.Number)
		if !complete || !ok || candidates.String() != "0" {
			return false, "operator_evidence_invalid"
		}
		return true, ""
	case "order_found_with_number", "cancel_confirmed", "filled_qty_confirmed":
		evidenceOrder := field("order_no", "ord_no", "OrderNo", "odno", "ordNo")
		if evidenceOrder == "" || orderNo == "" || strings.TrimLeft(evidenceOrder, "0") != strings.TrimLeft(orderNo, "0") {
			return false, "operator_values_invalid"
		}
		// The evidence must itself carry the asserted quantities; a matching
		// order number alone never supports a quantity claim.
		same := func(want string, keys ...string) bool {
			w, wok := parseReconcileQty(want)
			g, gok := parseReconcileQty(field(keys...))
			return wok && gok && w == g
		}
		orderedKeys := []string{"ordered_qty", "ord_qty", "qty", "quantity"}
		cancelledKeys := []string{"cancelled_qty", "cncl_cfrm_qty", "cncl_qty"}
		filledKeys := []string{"filled_qty", "tot_ccld_qty", "ccld_qty", "cntr_qty"}
		switch assertion {
		case "order_found_with_number":
			if quantity == "" || !same(quantity, orderedKeys...) {
				return false, "operator_values_invalid"
			}
			return true, ""
		case "cancel_confirmed":
			if quantity == "" || filled == "" || !same(quantity, cancelledKeys...) || !same(filled, filledKeys...) {
				return false, "operator_values_invalid"
			}
			return true, ""
		}
		if quantity == "" || !same(quantity, filledKeys...) {
			return false, "operator_values_invalid"
		}
		return true, ""
	}
	return false, "operator_evidence_invalid"
}

type ReconcileCloseInput struct {
	Assertion      string `json:"assertion"`
	EvidenceRef    string `json:"evidence_ref"`
	EvidenceSHA256 string `json:"evidence_sha256"`
	Reason         string `json:"reason"`
	OrderNo        string `json:"order_no"`
	Quantity       string `json:"quantity"`
	Filled         string `json:"filled"`
}

func validAssertion(a string) bool {
	switch a {
	case "order_found_with_number", "no_such_order_confirmed", "cancel_confirmed", "filled_qty_confirmed":
		return true
	}
	return false
}

func (s *OrderReconcileService) CloseOperation(d *Deps, operationID string, in ReconcileCloseInput) (*ReconcileOperation, error) {
	contract, err := loadReconcileContract()
	if err != nil {
		return nil, &ReconcileError{Code: "reconcile_contract_unavailable", Message: "대사 계약을 사용할 수 없습니다"}
	}
	if !validAssertion(in.Assertion) || strings.TrimSpace(in.Reason) == "" || len(in.EvidenceSHA256) != 64 || strings.Trim(in.EvidenceSHA256, "0123456789abcdef") != "" {
		return nil, &ReconcileError{Code: "operator_evidence_invalid", Message: "관리자 종결 근거를 확인할 수 없습니다"}
	}
	path, err := s.resolveEvidenceRef(d, in.EvidenceRef)
	if err != nil {
		return nil, err
	}
	raw, err := readBounded(path)
	if err != nil || reconcileDigest(raw) != in.EvidenceSHA256 {
		return nil, &ReconcileError{Code: "operator_evidence_invalid", Message: "근거 원문 해시가 일치하지 않습니다"}
	}
	if ok, code := evidenceSupports(raw, in.Assertion, in.OrderNo, in.Quantity, in.Filled); !ok {
		return nil, &ReconcileError{Code: code, Message: "근거 원문이 단언 내용을 지지하지 않습니다"}
	}

	var out *ReconcileOperation
	changeErr := s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		op := s.ops[operationID]
		if op == nil {
			return ErrReconcileNotFound
		}
		// F-3: a new assertion cannot overwrite a different stored order number.
		conflicting := false
		if in.OrderNo != "" {
			if op.OriginalOrderNo != "" && op.OriginalOrderNo != in.OrderNo {
				conflicting = op.Operation == reconcileOperationReplace || op.Operation == reconcileOperationCancel
			}
			if op.BrokerOrderNo != "" && op.BrokerOrderNo != in.OrderNo && in.Assertion != "cancel_confirmed" {
				conflicting = true
			}
		}
		// F-3: the asserted quantities must not exceed the original order nor
		// fall below what the owner ledger already applied.
		if ordered, ok := parseReconcileQty(op.Quantity); ok {
			for _, v := range []string{in.Quantity, in.Filled} {
				if q, qok := parseReconcileQty(v); qok && q > ordered {
					conflicting = true
				}
			}
		}
		assertedFilled := in.Filled
		if in.Assertion == "filled_qty_confirmed" {
			assertedFilled = in.Quantity
		}
		if filled, fok := parseReconcileQty(assertedFilled); fok {
			if op.OwnerAck != nil {
				if cursor, ok := parseReconcileQty(op.OwnerAck.CumulativeCursor); ok && filled < cursor {
					conflicting = true
				}
			}
			if op.FilledQty != nil && filled < *op.FilledQty {
				conflicting = true
			}
		}
		now := s.now()
		scope := op.ScopeKey()
		input := reconcile.Input{
			OperationID: op.OperationID, Version: contract.Version, Operation: op.Operation,
			ExpectedScope: scope, ObservedScope: scope, ExpectedOrderNo: op.BrokerOrderNo,
			OrderNo: in.OrderNo, OriginalOrderNo: op.OriginalOrderNo, ReadOK: true, Complete: true, Candidates: 1,
			Identity: "order_number", State: "live", Ordered: op.Quantity, Filled: in.Filled, Remaining: "0",
			Conflicting: conflicting,
			Resolution: &reconcile.Resolution{
				OperationID: op.OperationID, Scope: scope, Actor: "admin_session", Explicit: true, Verified: true,
				EvidenceRef: in.EvidenceRef, EvidenceSHA: in.EvidenceSHA256, Reason: in.Reason,
				At: s.clock().UTC().Format("2006-01-02T15:04:05Z"), Assertion: in.Assertion,
				OrderNo: in.OrderNo, Quantity: in.Quantity, Filled: in.Filled,
			},
		}
		decision := reconcile.Decide(contract, input)
		op.ReconcileInput = &input
		op.ReconcileDecision = &decision
		op.Revision++
		op.DecisionRevision = op.Revision
		op.UpdatedAt = now
		filledValue := in.Filled
		if in.Assertion == "filled_qty_confirmed" {
			filledValue = in.Quantity
		}
		if q, ok := parseReconcileQty(filledValue); ok && decision.Status == reconcileStatusOperatorClosed {
			op.FilledQty = &q
		}
		op.Closures = append(op.Closures, ReconcileClosure{
			Assertion: in.Assertion, EvidenceRef: in.EvidenceRef, EvidenceSHA: in.EvidenceSHA256,
			Reason: in.Reason, OrderNo: in.OrderNo, Quantity: in.Quantity, Filled: in.Filled,
			Actor: "admin_session", At: now, Decision: &decision,
		})
		switch decision.Status {
		case reconcileStatusContradiction:
			op.State = reconcileStateObserved
			if err := s.lockSymbolLocked(op, "대사 모순 재개방", now); err != nil {
				return ErrReconcileUnavailable
			}
		case reconcileStatusOperatorClosed:
			op.State = reconcileStateApplied
			if in.Assertion == "order_found_with_number" {
				op.BrokerOrderNo = in.OrderNo
			}
			if in.Assertion == "filled_qty_confirmed" {
				op.BrokerOrderNo = in.OrderNo
			}
			if in.Assertion == "cancel_confirmed" {
				op.BrokerOrderNo = in.OrderNo
			}
			// V-1: no_such keeps the reservation; a separate release needs the
			// session-end and complete-daily-zero evidence (not supplied here).
			if in.Assertion == "no_such_order_confirmed" {
				op.V1ReservationRelease = &ReconcileReservationRelease{
					Applied: false, StatusLabel: "종결됨 · 예약 유지 중(해제 조건 미충족)",
					Reason: "세션 종료·완주 일별 후보 0건 근거가 별도로 확인되지 않았습니다", At: now,
				}
			}
		default:
			return &ReconcileError{Code: decision.Reason, Message: "관리자 종결이 거부되었습니다"}
		}
		if err := s.writeObject("operations", op.OperationID, op); err != nil {
			return ErrReconcileUnavailable
		}
		if err := s.refreshResumableLocked(scope); err != nil {
			return ErrReconcileUnavailable
		}
		if err := s.appendRecovery(map[string]any{"event": "operation_close", "operation_id": op.OperationID, "assertion": in.Assertion, "status": decision.Status, "evidence_ref": in.EvidenceRef}); err != nil {
			return ErrReconcileUnavailable
		}
		out = cloneOperation(op) // clone under s.mu: the runner mutates live ops
		return nil
	})
	if changeErr != nil {
		return nil, changeErr
	}
	return out, nil
}

type ReconcileResumeInput struct {
	Target        string `json:"target"`
	ScopeKey      string `json:"scope_key"`
	ConnectionKey string `json:"connection_key"`
	Generation    int64  `json:"generation"`
	Reason        string `json:"reason"`
}

func (s *OrderReconcileService) Resume(in ReconcileResumeInput) error {
	if strings.TrimSpace(in.Reason) == "" {
		return &ReconcileError{Code: "resume_reason_required", Message: "재개 사유가 필요합니다"}
	}
	return s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch in.Target {
		case "symbol_lock":
			l := s.locks[in.ScopeKey]
			if l == nil || !l.Locked {
				return &ReconcileError{Code: "symbol_lock_absent", Message: "해당 종목 잠금이 없습니다"}
			}
			if in.Generation != l.Generation {
				return ErrReconcileConflict
			}
			if n := s.unresolvedInScope(in.ScopeKey); n > 0 {
				return &ReconcileError{Code: "symbol_lock_unresolved", Message: "미해소 동작이 남아 있어 재개할 수 없습니다"}
			}
			if s.pendingOwnerAckInScope(in.ScopeKey) > 0 {
				return &ReconcileError{Code: "owner_ack_pending", Message: "워치봇 장부 반영 확인이 끝나지 않아 재개할 수 없습니다"}
			}
			if err := s.verifyEvidenceLocked(in.ScopeKey); err != nil {
				return err
			}
			l.Locked = false
			l.Resumable = false
			l.Generation++
			if err := s.writeObject("symbol-locks", in.ScopeKey, l); err != nil {
				return ErrReconcileUnavailable
			}
			return s.appendRecovery(map[string]any{"event": "symbol_lock_resume", "scope_key": in.ScopeKey, "generation": in.Generation, "reason": in.Reason})
		case "connection_halt":
			h := s.halts[in.ConnectionKey]
			if h == nil || !h.Halted {
				return &ReconcileError{Code: "connection_halt_absent", Message: "해당 연결 정지가 없습니다"}
			}
			if in.Generation != h.Generation {
				return ErrReconcileConflict
			}
			if err := s.verifyConnectionEvidenceLocked(in.ConnectionKey); err != nil {
				return err
			}
			h.Halted = false
			h.Resumable = false
			h.Generation++
			if err := s.writeObject("connection-halts", in.ConnectionKey, h); err != nil {
				return ErrReconcileUnavailable
			}
			return s.appendRecovery(map[string]any{"event": "connection_halt_resume", "connection_key": in.ConnectionKey, "generation": in.Generation, "reason": in.Reason})
		}
		return &ReconcileError{Code: "resume_target_invalid", Message: "재개 대상이 올바르지 않습니다"}
	})
}

func (s *OrderReconcileService) verifyConnectionEvidenceLocked(connectionKey string) error {
	for _, op := range s.ops {
		if op.ConnectionKey() != connectionKey {
			continue
		}
		if op.RawEvidenceError != "" {
			st := op.ReconcileStatus()
			if st != reconcileStatusConfirmed && st != reconcileStatusOperatorClosed {
				return &ReconcileError{Code: "evidence_integrity_failed", Message: "증거 손상 건이 해소되지 않아 재개할 수 없습니다"}
			}
			if opNeedsOwnerAck(op) {
				return &ReconcileError{Code: "owner_ack_pending", Message: "워치봇 장부 반영 확인이 끝나지 않아 재개할 수 없습니다"}
			}
		}
		if err := s.verifyOperationEvidenceLocked(op); err != nil {
			return &ReconcileError{Code: "evidence_integrity_failed", Message: "증거 무결성 검사에 실패해 재개할 수 없습니다"}
		}
	}
	return nil
}

func (s *OrderReconcileService) connectionHaltResumableLocked(connectionKey string) bool {
	h := s.halts[connectionKey]
	if h == nil || !h.Halted {
		return false
	}
	return s.verifyConnectionEvidenceLocked(connectionKey) == nil
}

func (s *OrderReconcileService) verifyEvidenceLocked(scopeKey string) error {
	for _, op := range s.ops {
		if op.ScopeKey() != scopeKey {
			continue
		}
		if err := s.verifyOperationEvidenceLocked(op); err != nil {
			return err
		}
	}
	return nil
}

func (s *OrderReconcileService) verifyOperationEvidenceLocked(op *ReconcileOperation) error {
	if op.EvidenceRef == "" {
		return nil
	}
	path, err := s.resolveEvidenceRef(nil, op.EvidenceRef)
	if err != nil {
		return &ReconcileError{Code: "evidence_integrity_failed", Message: "증거 원문을 확인할 수 없습니다"}
	}
	raw, err := readBounded(path)
	if err != nil {
		return &ReconcileError{Code: "evidence_integrity_failed", Message: "증거 원문을 확인할 수 없습니다"}
	}
	if op.EvidenceSHA256 != "" && reconcileDigest(raw) != op.EvidenceSHA256 {
		return &ReconcileError{Code: "evidence_integrity_failed", Message: "증거 해시가 일치하지 않습니다"}
	}
	return nil
}

// ---------------- read-only projections ----------------

type ReconcileStatusLabel struct {
	Label string
}

func operationStatusLabel(op *ReconcileOperation) string {
	if op.ReconcileDecision != nil {
		switch op.ReconcileDecision.Status {
		case reconcileStatusContradiction:
			return "대사 모순 재개방"
		case reconcileStatusOperatorClosed:
			if op.V1ReservationRelease != nil && !op.V1ReservationRelease.Applied {
				return op.V1ReservationRelease.StatusLabel
			}
			return "관리자 종결 · 재개 대기"
		case reconcileStatusConfirmed:
			return "확정 · 재개 가능"
		}
	}
	if op.State == reconcileStatePrepared && op.SendState == "false" {
		return "전송 준비"
	}
	if op.C1Outcome == "unknown" || op.SendState == "unknown" {
		return "주문 결과 미확인"
	}
	if op.C1Outcome == "accepted" {
		return "접수됨 · 잔량 확인 중"
	}
	if op.C1Outcome == "rejected" {
		return "증권사 거절"
	}
	if op.C1Outcome == "not_sent" {
		return "전송 안 됨"
	}
	return "주문 결과 미확인"
}

type ReconcileOperationDTO struct {
	OperationID            string `json:"operation_id"`
	Operation              string `json:"operation"`
	Actor                  string `json:"actor"`
	Symbol                 string `json:"symbol"`
	Side                   string `json:"side"`
	Quantity               string `json:"quantity"`
	Price                  string `json:"price"`
	OrderNo                string `json:"order_no"`
	OriginalOrderNo        string `json:"original_order_no"`
	State                  string `json:"state"`
	ReconcileStatus        string `json:"reconcile_status"`
	OrderState             string `json:"order_state"`
	StatusLabel            string `json:"status_label"`
	QueryStatus            string `json:"query_status"`
	Resumable              bool   `json:"resumable"`
	OperatorClosed         bool   `json:"operator_closed"`
	ReservationStatusLabel string `json:"reservation_status_label"`
	CreatedAt              string `json:"created_at"`
	LastQueryAt            string `json:"last_query_at"`
	LastSuccessAt          string `json:"last_success_at"`
	Revision               int64  `json:"revision"`
}

type ReconcileSymbolLockDTO struct {
	ScopeKey        string `json:"scope_key"`
	Symbol          string `json:"symbol"`
	Locked          bool   `json:"locked"`
	Resumable       bool   `json:"resumable"`
	Generation      int64  `json:"generation"`
	StatusLabel     string `json:"status_label"`
	LockedAt        string `json:"locked_at"`
	UnresolvedCount int    `json:"unresolved_count"`
}

type ReconcileConnectionHaltDTO struct {
	ConnectionKey string `json:"connection_key,omitempty"`
	Provider      string `json:"provider,omitempty"`
	Profile       string `json:"profile,omitempty"`
	Halted        bool   `json:"halted"`
	Generation    int64  `json:"generation"`
	ReasonLabel   string `json:"reason_label"`
	Resumable     bool   `json:"resumable"`
	HaltedAt      string `json:"halted_at"`
}

type ReconcileStatusDTO struct {
	Status          string                     `json:"status"`
	Market          string                     `json:"market"`
	Provider        string                     `json:"provider"`
	Profile         string                     `json:"profile"`
	AccountRef      string                     `json:"account_ref"`
	ServerTime      string                     `json:"server_time"`
	QueryStatus     string                     `json:"query_status"`
	LastQueryAt     string                     `json:"last_query_at"`
	LastSuccessAt   string                     `json:"last_success_at"`
	QueryErrorLabel any                        `json:"query_error_label"`
	ConnectionHalt  ReconcileConnectionHaltDTO `json:"connection_halt"`
	SymbolLocks     []ReconcileSymbolLockDTO   `json:"symbol_locks"`
	Operations      []ReconcileOperationDTO    `json:"operations"`
}

func operationDTO(op *ReconcileOperation) ReconcileOperationDTO {
	orderState := "unknown"
	if op.C1Outcome == "accepted" {
		orderState = "accepted"
	} else if op.C1Outcome == "rejected" {
		orderState = "rejected"
	}
	reservation := ""
	if op.V1ReservationRelease != nil {
		reservation = op.V1ReservationRelease.StatusLabel
	}
	resumable := false
	opClosed := op.ReconcileDecision != nil && op.ReconcileDecision.Status == reconcileStatusOperatorClosed
	return ReconcileOperationDTO{
		OperationID: op.OperationID, Operation: op.Operation, Actor: op.Actor, Symbol: op.Symbol,
		Side: op.Side, Quantity: op.Quantity, Price: op.Price, OrderNo: op.BrokerOrderNo,
		OriginalOrderNo: op.OriginalOrderNo, State: op.State, ReconcileStatus: op.ReconcileStatus(),
		OrderState: orderState, StatusLabel: operationStatusLabel(op), QueryStatus: op.QueryStatus,
		Resumable: resumable, OperatorClosed: opClosed, ReservationStatusLabel: reservation,
		CreatedAt: op.CreatedAt, LastQueryAt: op.LastQueryAt, LastSuccessAt: op.LastSuccessAt, Revision: op.Revision,
	}
}

func (s *OrderReconcileService) SymbolLocks() []ReconcileSymbolLock {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []ReconcileSymbolLock{}
	for _, l := range s.locks {
		if l.Locked {
			out = append(out, *l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ScopeKey < out[j].ScopeKey })
	return out
}

func (s *OrderReconcileService) ConnectionHalt(provider, profile string) ReconcileConnectionHalt {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.halts[provider+"|"+profile]; h != nil {
		return *h
	}
	return ReconcileConnectionHalt{ConnectionKey: provider + "|" + profile, Provider: provider, Profile: profile}
}

func (s *OrderReconcileService) Status(provider, profile, accountRef, market string) ReconcileStatusDTO {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	dto := ReconcileStatusDTO{
		Status: "success", Market: market, Provider: provider, Profile: profile, AccountRef: accountRef,
		ServerTime: now, QueryStatus: reconcileQueryIdle,
		SymbolLocks: []ReconcileSymbolLockDTO{}, Operations: []ReconcileOperationDTO{},
	}
	h := s.halts[provider+"|"+profile]
	if h != nil {
		reason := ""
		if h.Halted {
			reason = "증거 기록 손상 · 대사 확인 필요"
		}
		resumable := s.connectionHaltResumableLocked(provider + "|" + profile)
		dto.ConnectionHalt = ReconcileConnectionHaltDTO{ConnectionKey: provider + "|" + profile, Provider: provider, Profile: profile, Halted: h.Halted, Generation: h.Generation, ReasonLabel: reason, Resumable: resumable, HaltedAt: h.HaltedAt}
	}
	for _, l := range s.locks {
		if !l.Locked || l.Provider != provider || l.Profile != profile || l.Market != market || (accountRef != "" && l.AccountRef != accountRef) {
			continue
		}
		lockLabel := "주문 결과 미확인"
		if l.Resumable {
			lockLabel = "확정 · 재개 가능"
		}
		dto.SymbolLocks = append(dto.SymbolLocks, ReconcileSymbolLockDTO{
			ScopeKey: l.ScopeKey, Symbol: l.Symbol, Locked: l.Locked, Resumable: l.Resumable, Generation: l.Generation,
			StatusLabel: lockLabel, LockedAt: l.LockedAt, UnresolvedCount: s.unresolvedInScope(l.ScopeKey),
		})
	}
	sort.Slice(dto.SymbolLocks, func(i, j int) bool { return dto.SymbolLocks[i].ScopeKey < dto.SymbolLocks[j].ScopeKey })
	for _, op := range s.operationsInScope(provider, profile, accountRef, market) {
		opDTO := operationDTO(op)
		if l := s.locks[op.ScopeKey()]; l != nil && l.Locked {
			opDTO.Resumable = l.Resumable && opDTO.ReconcileStatus != reconcileStatusUnresolved
		}
		dto.Operations = append(dto.Operations, opDTO)
		if op.QueryStatus == reconcileQueryRunning {
			dto.QueryStatus = reconcileQueryRunning
		} else if op.QueryStatus == reconcileQueryFailed && dto.QueryStatus == reconcileQueryIdle {
			dto.QueryStatus = reconcileQueryFailed
			dto.QueryErrorLabel = "내역 확인 실패"
		}
		if op.LastQueryAt > dto.LastQueryAt {
			dto.LastQueryAt = op.LastQueryAt
		}
		if op.LastSuccessAt > dto.LastSuccessAt {
			dto.LastSuccessAt = op.LastSuccessAt
		}
	}
	sort.Slice(dto.Operations, func(i, j int) bool { return dto.Operations[i].CreatedAt < dto.Operations[j].CreatedAt })
	return dto
}

type AdminReconcileClosureDTO struct {
	Assertion      string `json:"assertion"`
	Reason         string `json:"reason"`
	EvidenceRef    string `json:"evidence_ref"`
	EvidenceSHA256 string `json:"evidence_sha256"`
	ClosedAt       string `json:"closed_at"`
}

type AdminReconcileReservationReleaseDTO struct {
	StatusLabel string `json:"status_label"`
	Released    bool   `json:"released"`
	Reason      string `json:"reason"`
}

type AdminReconcileOperationDTO struct {
	ReconcileOperationDTO
	Provider             string                               `json:"provider"`
	Profile              string                               `json:"profile"`
	Market               string                               `json:"market"`
	EvidenceRef          string                               `json:"evidence_ref,omitempty"`
	EvidenceSHA256       string                               `json:"evidence_sha256,omitempty"`
	ReconcileInput       *reconcile.Input                     `json:"reconcile_input,omitempty"`
	ReconcileDecision    *reconcile.Decision                  `json:"reconcile_decision,omitempty"`
	Closures             []AdminReconcileClosureDTO           `json:"closures"`
	V1ReservationRelease *AdminReconcileReservationReleaseDTO `json:"v1_reservation_release,omitempty"`
}

// AdminOperationsDTO projects the admin list into PLAN.md §3.3–3.4 wire DTOs
// matching the frontend OrderReconcilePanel contract.
func (s *OrderReconcileService) AdminOperationsDTO(filterProvider, filterProfile, filterMarket, filterStatus string) ([]AdminReconcileOperationDTO, []ReconcileSymbolLockDTO, []ReconcileConnectionHaltDTO) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ops := []AdminReconcileOperationDTO{}
	for _, op := range s.ops {
		if filterProvider != "" && op.Provider != filterProvider {
			continue
		}
		if filterProfile != "" && op.Profile != filterProfile {
			continue
		}
		if filterMarket != "" && op.Market != filterMarket {
			continue
		}
		if filterStatus != "" && filterStatus != "all" && op.ReconcileStatus() != filterStatus {
			continue
		}
		base := operationDTO(op)
		if l := s.locks[op.ScopeKey()]; l != nil && l.Locked {
			base.Resumable = l.Resumable && base.ReconcileStatus != reconcileStatusUnresolved
		}
		closures := make([]AdminReconcileClosureDTO, 0, len(op.Closures))
		for _, cl := range op.Closures {
			closures = append(closures, AdminReconcileClosureDTO{
				Assertion: cl.Assertion, Reason: cl.Reason,
				EvidenceRef: cl.EvidenceRef, EvidenceSHA256: cl.EvidenceSHA, ClosedAt: cl.At,
			})
		}
		var v1 *AdminReconcileReservationReleaseDTO
		if op.V1ReservationRelease != nil {
			v1 = &AdminReconcileReservationReleaseDTO{
				StatusLabel: op.V1ReservationRelease.StatusLabel,
				Released:    op.V1ReservationRelease.Applied,
				Reason:      op.V1ReservationRelease.Reason,
			}
		}
		ops = append(ops, AdminReconcileOperationDTO{
			ReconcileOperationDTO: base,
			Provider:              op.Provider,
			Profile:               op.Profile,
			Market:                op.Market,
			EvidenceRef:           op.EvidenceRef,
			EvidenceSHA256:        op.EvidenceSHA256,
			ReconcileInput:        op.ReconcileInput,
			ReconcileDecision:     op.ReconcileDecision,
			Closures:              closures,
			V1ReservationRelease:  v1,
		})
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i].CreatedAt < ops[j].CreatedAt })
	locks := []ReconcileSymbolLockDTO{}
	for _, l := range s.locks {
		if !l.Locked {
			continue
		}
		lockLabel := "주문 결과 미확인"
		if l.Resumable {
			lockLabel = "확정 · 재개 가능"
		}
		locks = append(locks, ReconcileSymbolLockDTO{
			ScopeKey: l.ScopeKey, Symbol: l.Symbol, Locked: l.Locked, Resumable: l.Resumable,
			Generation: l.Generation, StatusLabel: lockLabel, LockedAt: l.LockedAt,
			UnresolvedCount: s.unresolvedInScope(l.ScopeKey),
		})
	}
	sort.Slice(locks, func(i, j int) bool { return locks[i].ScopeKey < locks[j].ScopeKey })
	halts := []ReconcileConnectionHaltDTO{}
	for _, h := range s.halts {
		if !h.Halted {
			continue
		}
		reason := h.Reason
		if reason == "" {
			reason = "증거 기록 손상 · 대사 확인 필요"
		}
		halts = append(halts, ReconcileConnectionHaltDTO{
			ConnectionKey: h.ConnectionKey, Provider: h.Provider, Profile: h.Profile,
			Halted: h.Halted, Generation: h.Generation, ReasonLabel: reason,
			Resumable: s.connectionHaltResumableLocked(h.ConnectionKey), HaltedAt: h.HaltedAt,
		})
	}
	sort.Slice(halts, func(i, j int) bool { return halts[i].ConnectionKey < halts[j].ConnectionKey })
	return ops, locks, halts
}

func (s *OrderReconcileService) AdminOperations(filterProvider, filterProfile, filterMarket, filterStatus string) ([]ReconcileOperation, []ReconcileSymbolLock, []ReconcileConnectionHalt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ops := []ReconcileOperation{}
	for _, op := range s.ops {
		if filterProvider != "" && op.Provider != filterProvider {
			continue
		}
		if filterProfile != "" && op.Profile != filterProfile {
			continue
		}
		if filterMarket != "" && op.Market != filterMarket {
			continue
		}
		if filterStatus != "" && filterStatus != "all" && op.ReconcileStatus() != filterStatus {
			continue
		}
		ops = append(ops, *cloneOperation(op))
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i].CreatedAt < ops[j].CreatedAt })
	locks := []ReconcileSymbolLock{}
	for _, l := range s.locks {
		if l.Locked {
			locks = append(locks, *l)
		}
	}
	sort.Slice(locks, func(i, j int) bool { return locks[i].ScopeKey < locks[j].ScopeKey })
	halts := []ReconcileConnectionHalt{}
	for _, h := range s.halts {
		if h.Halted {
			halts = append(halts, *h)
		}
	}
	sort.Slice(halts, func(i, j int) bool { return halts[i].ConnectionKey < halts[j].ConnectionKey })
	return ops, locks, halts
}

// EnforceStoreConsistency reconciles the order-guard evidence store's D2 view
// into the gateway ledger on startup so a symbol lock or connection halt
// survives restart even when the sender is a separate process.
func (s *OrderReconcileService) EnforceEvidenceStatus(provider, profile, accountRef, market string, status orderguard.StoreStatus) error {
	if !s.Writable() {
		return ErrReconcileUnavailable
	}
	return s.lockedChange(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		now := s.now()
		if status.Halted {
			key := provider + "|" + profile
			if h := s.halts[key]; h == nil || !h.Halted {
				h = &ReconcileConnectionHalt{ConnectionKey: key, Provider: provider, Profile: profile, Generation: 1, Halted: true, Reason: "증거 기록 손상", HaltedAt: now}
				if err := s.writeObject("connection-halts", key, h); err != nil {
					return ErrReconcileUnavailable
				}
				s.halts[key] = h
			}
		}
		for _, lock := range status.SymbolLocks {
			if !lock.Locked || lock.Provider != provider || lock.Profile != profile || lock.Market != market {
				continue
			}
			scope := lock.ScopeKey
			if existing := s.locks[scope]; existing != nil && existing.Locked {
				continue
			}
			l := &ReconcileSymbolLock{
				ScopeKey: scope, Provider: lock.Provider, Profile: lock.Profile, AccountRef: lock.AccountRef,
				Market: lock.Market, Symbol: strings.ToUpper(lock.Symbol), Generation: 1, Locked: true,
				Resumable: lock.Resumable, LockedAt: lock.LockedAt, Reason: "주문 결과 미확인",
			}
			if err := s.writeObject("symbol-locks", scope, l); err != nil {
				return ErrReconcileUnavailable
			}
			s.locks[scope] = l
		}
		return nil
	})
}

// parseReconcileQty accepts only bounded non-negative whole numbers.
func parseReconcileQty(v string) (uint64, bool) {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 18 || strings.Trim(v, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseUint(v, 10, 64)
	return n, err == nil
}
