package orderguard

import (
	"context"
	"log"
	"sort"
	"sync/atomic"
	"time"
)

const (
	DecisionInput       = "decision_input"
	DependentStopCancel = "dependent_stop_cancel"
	StopRestore         = "stop_restore"
)

// ExecutionWindow is minted by the calendar-owning admission layer. It never
// comes from public JSON. Inter-service callers include it in their signed body.
// Bounds are absolute UTC seconds and the end is exclusive.
type ExecutionWindow struct {
	StartUTC            int64  `json:"start_utc"`
	EndUTC              int64  `json:"end_utc"`
	InputValidUntilUTC  int64  `json:"input_valid_until_utc,omitempty"`
	InputValidityReason string `json:"input_validity_reason,omitempty"`
}

type executionWindowKey struct{}

func WithExecutionWindow(ctx context.Context, window ExecutionWindow) context.Context {
	return context.WithValue(ctx, executionWindowKey{}, window)
}

func WindowFromContext(ctx context.Context) *ExecutionWindow {
	window, ok := ctx.Value(executionWindowKey{}).(ExecutionWindow)
	if !ok {
		return nil
	}
	return &window
}

func SessionUnavailable() error {
	return &Denial{Code: "order_session_unavailable", Message: "주문 세션을 확인할 수 없어 전송하지 않았습니다"}
}

func (w ExecutionWindow) WithInputValidity(until int64) ExecutionWindow {
	if w.InputValidUntilUTC == 0 || until < w.InputValidUntilUTC {
		w.InputValidUntilUTC = until
		w.InputValidityReason = DecisionInput
	}
	return w
}
func (w *ExecutionWindow) Check(now time.Time) error {
	if w == nil || w.StartUTC <= 0 || w.EndUTC <= w.StartUTC {
		return SessionUnavailable()
	}
	if w.InputValidityReason == StopRestore {
		if w.InputValidUntilUTC != 0 {
			return InputUnavailable()
		}
	} else if (w.InputValidUntilUTC != 0 || w.InputValidityReason != "") && (w.InputValidUntilUTC <= 0 || w.InputValidityReason != DecisionInput) {
		return InputUnavailable()
	}
	if w.InputValidUntilUTC > 0 && w.InputValidUntilUTC < w.EndUTC && now.Unix() >= w.InputValidUntilUTC {
		return &Denial{Code: "order_input_expired", Message: "전송 안 됨(판정 입력 만료)"}
	}
	if now.Unix() < w.StartUTC || now.Unix() >= w.EndUTC {
		return &Denial{Code: "order_session_ended", Message: "전송 안 됨(세션 종료)"}
	}
	return nil
}
func (w *ExecutionWindow) ExpiredDenial(now time.Time) *Denial {
	if w == nil {
		return nil
	}
	end := w.EndUTC
	if w.InputValidUntilUTC > 0 && w.InputValidUntilUTC < end {
		end = w.InputValidUntilUTC
	}
	if now.Unix() < end {
		return nil
	}
	d, _ := w.Check(now).(*Denial)
	if d != nil && (d.Code == "order_session_ended" || d.Code == "order_input_expired") {
		return d
	}
	return nil
}

// SelectExecutionWindow preserves gaps and merges only overlapping/touching
// intervals already admitted for this exact command. Admission filters distinct
// US sessions before calling this function; no route or order code is changed.
func SelectExecutionWindow(now time.Time, windows []ExecutionWindow) (*ExecutionWindow, error) {
	sorted := append([]ExecutionWindow(nil), windows...)
	for _, w := range sorted {
		if w.StartUTC <= 0 || w.EndUTC <= w.StartUTC {
			return nil, SessionUnavailable()
		}
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].StartUTC < sorted[j].StartUTC })
	merged := []ExecutionWindow{}
	for _, w := range sorted {
		n := len(merged)
		if n > 0 && w.StartUTC <= merged[n-1].EndUTC {
			if w.EndUTC > merged[n-1].EndUTC {
				merged[n-1].EndUTC = w.EndUTC
			}
			continue
		}
		merged = append(merged, w)
	}
	for _, w := range merged {
		if w.Check(now) == nil {
			return &w, nil
		}
	}
	return nil, SessionUnavailable()
}

// ResponseTiming records a late response without rewriting broker acceptance.
type ResponseTiming struct {
	InputValidUntilUTC int64  `json:"input_valid_until_utc,omitempty"`
	AfterInputExpiry   bool   `json:"after_input_expiry,omitempty"`
	WindowEndUTC       int64  `json:"window_end_utc"`
	ResponseUTC        int64  `json:"response_utc"`
	AfterSessionEnd    bool   `json:"after_session_end"`
	BrokerOutcome      string `json:"broker_outcome"`
}

func ObserveOrderResponse(provider string, window *ExecutionWindow, now time.Time, status int, outcome string) *ResponseTiming {
	if window == nil {
		return nil
	}
	t := &ResponseTiming{InputValidUntilUTC: window.InputValidUntilUTC, AfterInputExpiry: window.InputValidUntilUTC > 0 && now.Unix() >= window.InputValidUntilUTC, WindowEndUTC: window.EndUTC, ResponseUTC: now.Unix(), AfterSessionEnd: window.EndUTC > 0 && now.Unix() >= window.EndUTC, BrokerOutcome: outcome}
	if t.AfterSessionEnd || t.AfterInputExpiry {
		log.Printf("order_session_response provider=%s window_end_utc=%d response_utc=%d http_status=%d broker_outcome=%s input_valid_until_utc=%d after_input_expiry=%t", provider, t.WindowEndUTC, t.ResponseUTC, status, outcome, t.InputValidUntilUTC, t.AfterInputExpiry)
	}
	return t
}

func ObserveUndefinedWindow(provider, path, tr, reason string) {
	log.Printf("order_session_window_undefined provider=%s path=%s tr=%s reason=%s message=세션_창_미정의_재판정_없음", provider, path, tr, reason)
}

// The signed receiver tracks forwarding separately from per-socket outcome.
// A coordinator response may subsequently prove that no physical send occurred.
type SubmissionState struct {
	Dispatched atomic.Bool
	// PersistAttempt is installed only for a verified, registered stop operation.
	PersistAttempt func() error
}
type submissionStateKey struct{}
type submissionIDKey struct{}

func WithSubmissionState(ctx context.Context, state *SubmissionState) context.Context {
	return context.WithValue(ctx, submissionStateKey{}, state)
}
func MarkSubmissionDispatched(ctx context.Context) {
	if state, ok := ctx.Value(submissionStateKey{}).(*SubmissionState); ok {
		state.Dispatched.Store(true)
	}
}
func SubmissionEvidence(ctx context.Context) func() error {
	if state, ok := ctx.Value(submissionStateKey{}).(*SubmissionState); ok {
		return state.PersistAttempt
	}
	return nil
}
func WithSubmissionID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, submissionIDKey{}, id)
}
func SubmissionID(ctx context.Context) string {
	id, _ := ctx.Value(submissionIDKey{}).(string)
	return id
}

func (w *ExecutionWindow) CheckInput(now time.Time) error {
	if w == nil {
		return nil
	}
	if w.InputValidUntilUTC == 0 && w.InputValidityReason == "" {
		return nil
	}
	if w.InputValidUntilUTC <= 0 || (w.InputValidityReason != DecisionInput && w.InputValidityReason != DependentStopCancel) {
		return InputUnavailable()
	}
	if now.Unix() >= w.InputValidUntilUTC {
		return &Denial{Code: "order_input_expired", Message: "전송 안 됨(판정 입력 만료)"}
	}
	return nil
}

func InputUnavailable() error {
	return &Denial{Code: "order_input_unavailable", Message: "주문 판정 입력의 유효 시각을 확인할 수 없어 전송하지 않았습니다"}
}
