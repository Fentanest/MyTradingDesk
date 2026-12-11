package orderguard

import (
	"encoding/json"
	"strings"
	"time"
)

// Gate is owned by a service/client, so barrier tests can advance its clock
// without process-global time overrides or trusting browser-supplied time.
type Gate struct {
	Policy Policy
	Clock  Clock
}

func NewGate() *Gate { return &Gate{DefaultPolicy(), NewClock()} }
func (g *Gate) Now() time.Time {
	if g == nil || g.Clock == nil {
		return time.Now().UTC()
	}
	return g.Clock.Wall()
}
func (g *Gate) Check(m Market, o Operation) error {
	if g == nil {
		return Check(m, o)
	}
	return g.Policy.Check(g.Now(), m, o)
}
func (g *Gate) Wire(provider, method, path, tr string, body []byte, windows ...*ExecutionWindow) error {
	c, e := Classify(provider, method, path, tr, body)
	if e != nil {
		return e
	}
	if err := g.Check(c.Market, c.Operation); err != nil {
		return err
	}
	if c.Operation == Cancel {
		if len(windows) == 1 && windows[0] != nil && windows[0].InputValidityReason == DependentStopCancel {
			kiwoomKRCancel := path == "/api/dostk/ordr" && tr == "kt10003"
			kiwoomUSCancel := path == "/api/us/ordr" && tr == "ust20003"
			tossCancel := provider == "toss" && method == "DELETE" && strings.HasPrefix(path, "/api/v1/conditional-orders/")
			if !(provider == "kiwoom" && (kiwoomKRCancel || kiwoomUSCancel) || tossCancel) || windows[0].InputValidUntilUTC <= 0 {
				return InputUnavailable()
			}
			return windows[0].CheckInput(g.Now())
		}
		return nil
	}
	if len(windows) == 1 && windows[0] != nil && windows[0].InputValidityReason == StopRestore {
		var stop struct {
			Kind  string `json:"trde_tp"`
			Type  string `json:"type"`
			Order string `json:"orderType"`
			First struct {
				Side    string `json:"orderSide"`
				Trigger string `json:"triggerPrice"`
				Price   string `json:"orderPrice"`
			} `json:"first"`
			Second json.RawMessage `json:"second"`
		}
		if json.Unmarshal(body, &stop) != nil {
			return InputUnavailable()
		}
		kiwoomStop := provider == "kiwoom" && ((path == "/api/dostk/ordr" && tr == "kt10001" && stop.Kind == "28") ||
			(path == "/api/us/ordr" && tr == "ust20001" && stop.Kind == "34"))
		// toss: a restored stop is exactly one SINGLE/LIMIT SELL conditional order.
		tossStop := provider == "toss" && method == "POST" && path == "/api/v1/conditional-orders" &&
			stop.Type == "SINGLE" && stop.Order == "LIMIT" && stop.First.Side == "SELL" &&
			stop.First.Trigger != "" && stop.First.Price != "" && len(stop.Second) == 0
		if !kiwoomStop && !tossStop {
			return InputUnavailable()
		}
	}
	if provider == "kis" && ((path == "/uapi/domestic-stock/v1/trading/order-resv" && tr == "CTSC0008U") || (path == "/uapi/domestic-stock/v1/trading/order-resv-rvsecncl" && tr == "CTSC0013U")) {
		ObserveUndefinedWindow(provider, path, tr, "domestic_stock_reservation")
		if len(windows) == 1 {
			return windows[0].CheckInput(g.Now())
		}
		return nil
	}
	if len(windows) != 1 {
		return SessionUnavailable()
	}
	return windows[0].Check(g.Now())
}
