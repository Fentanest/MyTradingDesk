package orderguard

import (
	"context"
	"log"
	"time"
)

// ExecutionWindow is minted by the calendar-owning admission layer. It never
// comes from public JSON. Inter-service callers include it in their signed body.
// Bounds are absolute UTC seconds and the end is exclusive.
type ExecutionWindow struct {
	StartUTC int64 `json:"start_utc"`
	EndUTC   int64 `json:"end_utc"`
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

func (w *ExecutionWindow) Check(now time.Time) error {
	if w == nil || w.StartUTC <= 0 || w.EndUTC <= w.StartUTC {
		return SessionUnavailable()
	}
	if now.Unix() < w.StartUTC || now.Unix() >= w.EndUTC {
		return &Denial{Code: "order_session_ended", Message: "전송 안 됨(세션 종료)"}
	}
	return nil
}

// SelectExecutionWindow never joins disjoint sessions or extends a permit into
// the next session. For SOR, the earliest active end preserves every route's
// permission through the wait, rather than silently changing the venue.
func SelectExecutionWindow(now time.Time, windows []ExecutionWindow) (*ExecutionWindow, error) {
	var selected *ExecutionWindow
	for _, window := range windows {
		if window.Check(now) != nil {
			continue
		}
		if selected == nil {
			w := window
			selected = &w
			continue
		}
		if window.StartUTC > selected.StartUTC {
			selected.StartUTC = window.StartUTC
		}
		if window.EndUTC < selected.EndUTC {
			selected.EndUTC = window.EndUTC
		}
	}
	if selected == nil {
		return nil, SessionUnavailable()
	}
	return selected, nil
}

// ResponseTiming records a late response without rewriting broker acceptance.
type ResponseTiming struct {
	WindowEndUTC    int64  `json:"window_end_utc"`
	ResponseUTC     int64  `json:"response_utc"`
	AfterSessionEnd bool   `json:"after_session_end"`
	BrokerOutcome   string `json:"broker_outcome"`
}

func ObserveOrderResponse(provider string, window *ExecutionWindow, now time.Time, status int, outcome string) *ResponseTiming {
	if window == nil {
		return nil
	}
	t := &ResponseTiming{WindowEndUTC: window.EndUTC, ResponseUTC: now.Unix(), AfterSessionEnd: now.Unix() >= window.EndUTC, BrokerOutcome: outcome}
	if t.AfterSessionEnd {
		log.Printf("order_session_response provider=%s window_end_utc=%d response_utc=%d http_status=%d broker_outcome=%s", provider, t.WindowEndUTC, t.ResponseUTC, status, outcome)
	}
	return t
}

func ObserveUndefinedWindow(provider, path, tr, reason string) {
	log.Printf("order_session_window_undefined provider=%s path=%s tr=%s reason=%s message=세션_창_미정의_재판정_없음", provider, path, tr, reason)
}
