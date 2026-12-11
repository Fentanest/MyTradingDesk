package handlers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

// This is the signed upper bound before the adapter resolves its exact venue.
// The transport must still check the narrower, calendar-owned window.
func (b trustedInputBounds) checkDecision(now time.Time) error {
	if b.Reason != orderguard.DecisionInput || b.SessionEnd <= 0 || b.InputEnd <= 0 {
		return orderguard.InputUnavailable()
	}
	window := orderguard.ExecutionWindow{StartUTC: 1, EndUTC: b.SessionEnd}.WithInputValidity(b.InputEnd)
	return window.Check(now)
}

// orderWindowContext is the calendar-owning admission boundary, shared by all
// gateway adapters. The browser supplies order intent, never window timestamps.
func orderWindowContext(c *fiber.Ctx, d *Deps, provider, market, venue, kind string, op orderguard.Operation) (context.Context, error) {
	bounds, bounded := c.Locals(orderInputKey{}).(trustedInputBounds)
	if op == orderguard.Cancel {
		if bounded && bounds.Reason == orderguard.DependentStopCancel {
			if (provider != "kiwoom" && provider != "toss") || (market != "kr" && market != "us") ||
				!brokerStopSpecFor(provider, market).Supported || bounds.InputEnd <= 0 {
				return nil, orderguard.InputUnavailable()
			}
			w := orderguard.ExecutionWindow{InputValidUntilUTC: bounds.InputEnd, InputValidityReason: bounds.Reason}
			if err := w.CheckInput(n18Now(d)); err != nil {
				return nil, err
			}
			return orderguard.WithExecutionWindow(c.UserContext(), w), nil
		}
		return c.UserContext(), nil
	}
	if d == nil || d.OrderAuthority == nil {
		return nil, orderguard.SessionUnavailable()
	}
	if bounded && bounds.Reason == orderguard.DecisionInput {
		if err := bounds.checkDecision(n18Now(d)); err != nil {
			return nil, err
		}
	}
	w, err := d.OrderAuthority.executionWindow(provider, market, venue, kind, op, n18Now(d))
	if err != nil {
		return nil, err
	}
	if bounded {
		if bounds.SessionEnd < w.EndUTC {
			w.EndUTC = bounds.SessionEnd
		}
		if bounds.Reason == orderguard.StopRestore {
			if (provider != "kiwoom" && provider != "toss") || brokerStopSpecFor(provider, market).OrderTypeCode != kind || !brokerStopSpecFor(provider, market).Supported ||
				bounds.InputEnd != 0 || op != orderguard.New {
				return nil, orderguard.InputUnavailable()
			}
			w.InputValidityReason = orderguard.StopRestore
		} else if bounds.Reason == orderguard.DecisionInput {
			boundedWindow := w.WithInputValidity(bounds.InputEnd)
			w = &boundedWindow
		} else {
			return nil, orderguard.InputUnavailable()
		}
		if err := w.Check(n18Now(d)); err != nil {
			return nil, err
		}
	}
	return orderguard.WithExecutionWindow(c.UserContext(), *w), nil
}

func (a *OrderAuthority) executionWindow(provider, market, venue, kind string, op orderguard.Operation, now time.Time) (*orderguard.ExecutionWindow, error) {
	// 시장 세션과 브로커 주문창은 다른 축이다. 미등록 브로커는 fail-closed.
	var usPolicy ussession.BrokerOrderPolicy
	if market == "us" {
		p, ok := ussession.BrokerOrderPolicyFor(provider)
		if !ok {
			return nil, orderguard.SessionUnavailable()
		}
		usPolicy = p
	}
	reader := a.Calendar
	if source, ok := reader.(interface {
		sessionSnapshot() (LiveCalendarReader, error)
	}); ok {
		var err error
		reader, err = source.sessionSnapshot()
		if err != nil {
			return nil, orderguard.SessionUnavailable()
		}
	}
	p := ProjectMarketSession(reader, market, now)
	if p.CalendarState != "KnownOpen" || op == orderguard.Reserve {
		return nil, orderguard.SessionUnavailable()
	}
	contract, err := loadSlotContract()
	if err != nil {
		return nil, orderguard.SessionUnavailable()
	}
	// D517: KIS·키움의 wire SOR 는 krx regular ∩ nxt main 에서만, 양축이 모두
	// 활성일 때만 허용한다. 토스는 wire SOR 가 아니라 축별 독립 병합을 쓴다.
	wireSOR := venue == "SOR" && provider != "toss"
	zone, axes := kstZone, []string{strings.ToLower(venue)}
	if venue == "SOR" {
		axes = []string{"krx", "nxt"}
	}
	if market == "us" {
		zone, axes = ussession.Location(), []string{"regular"}
	}
	date, err := time.ParseInLocation("20060102", p.MarketTradingDate, zone)
	if err != nil {
		return nil, orderguard.SessionUnavailable()
	}
	var perAxis = map[string][]orderguard.ExecutionWindow{}
	for _, axis := range axes {
		v := p.Venues[axis]
		if v.State == "Unknown" || v.State == "" {
			return nil, orderguard.SessionUnavailable()
		}
		if v.State != "KnownOpen" {
			continue
		}
		e, err := reader.MarketLiveEntry(market, axis, p.MarketTradingDate)
		if err != nil {
			return nil, orderguard.SessionUnavailable()
		}
		add := func(code string, start, end time.Time) {
			phase := code
			if strings.HasPrefix(phase, "daytime_") {
				phase = "daytime"
			}
			if market == "us" && phase != v.Phase {
				return
			}
			// 브로커 주간거래 시작(키움 20:30 ET 등)으로 후보 창을 클리핑한다.
			// 클리핑 후 빈 창이면 버린다 — SelectExecutionWindow 가 닫힌 구간에서
			// SessionUnavailable 을 내 fail-closed 로 막힌다.
			if market == "us" && strings.HasPrefix(code, "daytime") {
				if !usPolicy.DaytimeEnabled {
					return
				}
				brokerStart, ok := ussession.BrokerDaytimeStart(provider, p.MarketTradingDate)
				if !ok {
					return
				}
				if start.Before(brokerStart) {
					start = brokerStart
				}
				if !start.Before(end) {
					return
				}
			}
			// D518: LS "82" 시간외 단일가는 시행일 전에만 존재한다(경계 재정의 창 포함).
			if market != "us" && code == "post_offhours_single" && p.MarketTradingDate >= contract.domesticEffectiveFrom {
				return
			}
			if wireSOR && market != "us" && !(axis == "krx" && code == "regular") && !(axis == "nxt" && code == "main") {
				return
			}
			if orderWindowPhaseAllowed(provider, market, axis, kind, code) {
				perAxis[axis] = append(perAxis[axis], orderguard.ExecutionWindow{StartUTC: start.Unix(), EndUTC: end.Unix()})
			}
		}
		if e.BoundaryOverrides != nil {
			for _, w := range e.BoundaryOverrides.Windows {
				if containsVenue(e.BoundaryOverrides.SuppressedWindows, w.WindowCode) {
					continue
				}
				start, e1 := boundaryClock(w.Start)
				end, e2 := boundaryClock(w.End)
				if e1 != nil || e2 != nil {
					return nil, orderguard.SessionUnavailable()
				}
				day := date
				if w.WindowCode == "daytime_previous" {
					day = day.AddDate(0, 0, -1)
				}
				add(w.WindowCode, orderWindowAt(day, start), orderWindowAt(day, end))
			}
			continue
		}
		if market == "us" {
			// ET local dates (including DST) come from the existing session contract.
			var doc struct {
				Projections struct {
					Sessions map[string]struct {
						Open     int `json:"open_min"`
						Close    int `json:"close_min"`
						OpenDay  int `json:"open_trading_date_offset_days"`
						CloseDay int `json:"close_trading_date_offset_days"`
					} `json:"evaluation_sessions"`
				} `json:"projections"`
			}
			raw, err := os.ReadFile(filepath.Join(slotContractDir(), contract.Sources["us"].File))
			if err != nil || json.Unmarshal(raw, &doc) != nil {
				return nil, orderguard.SessionUnavailable()
			}
			for code, w := range doc.Projections.Sessions {
				add(code, orderWindowAt(date.AddDate(0, 0, w.OpenDay), w.Open*60), orderWindowAt(date.AddDate(0, 0, w.CloseDay), w.Close*60))
			}
			continue
		}
		var doc struct {
			Boundaries map[string]int `json:"boundaries"`
			Official   map[string][]struct {
				Code  string `json:"code"`
				Start string `json:"start_boundary"`
				End   string `json:"end_boundary"`
			} `json:"official_windows"`
		}
		raw, err := os.ReadFile(filepath.Join(slotContractDir(), contract.Sources["kr"].File))
		if err != nil || json.Unmarshal(raw, &doc) != nil {
			return nil, orderguard.SessionUnavailable()
		}
		for _, w := range doc.Official[axis] {
			// Legacy single-price orders have no current approved wire code.
			if w.Code == "krx_aftermarket" && p.MarketTradingDate < contract.domesticEffectiveFrom {
				continue
			}
			start, ok1 := doc.Boundaries[w.Start]
			end, ok2 := doc.Boundaries[w.End]
			if !ok1 || !ok2 {
				return nil, orderguard.SessionUnavailable()
			}
			add(w.Code, orderWindowAt(date, start), orderWindowAt(date, end))
		}
	}
	if len(axes) == 1 {
		return orderguard.SelectExecutionWindow(now, perAxis[axes[0]])
	}
	return combineAxisExecutionWindows(axes, perAxis, now, wireSOR)
}

// combineAxisExecutionWindows는 서로 다른 거래소 축의 창을 절대 교차 병합하지
// 않는다. 축별로 독립 창을 고른 뒤 활성 축이 하나면 그 창을, 둘이면 보수적
// 교집합을 돌려준다. 활성 축이 없거나 교집합이 비면 fail-closed 다.
func combineAxisExecutionWindows(axes []string, perAxis map[string][]orderguard.ExecutionWindow, now time.Time, requireAll bool) (*orderguard.ExecutionWindow, error) {
	active := make([]orderguard.ExecutionWindow, 0, len(axes))
	for _, axis := range axes {
		for _, w := range perAxis[axis] {
			if w.StartUTC <= 0 || w.EndUTC <= w.StartUTC {
				return nil, orderguard.SessionUnavailable()
			}
		}
		w, err := orderguard.SelectExecutionWindow(now, perAxis[axis])
		if err != nil {
			// 이 축에는 지금 활성 창이 없다는 뜻이다. 다른 축이 열려 있으면
			// 그 축으로 진행하고, 모두 닫혔으면 아래에서 fail-closed 한다.
			continue
		}
		active = append(active, *w)
	}
	if requireAll && len(active) != len(axes) {
		return nil, orderguard.SessionUnavailable()
	}
	switch len(active) {
	case 0:
		return nil, orderguard.SessionUnavailable()
	case 1:
		return &active[0], nil
	}
	window := active[0]
	for _, w := range active[1:] {
		if w.StartUTC > window.StartUTC {
			window.StartUTC = w.StartUTC
		}
		if w.EndUTC < window.EndUTC {
			window.EndUTC = w.EndUTC
		}
	}
	if err := window.Check(now); err != nil {
		return nil, err
	}
	return &window, nil
}

// Broker codes select existing contract windows; this table contains no times.
func orderWindowPhaseAllowed(provider, market, axis, kind, phase string) bool {
	if market == "us" {
		if strings.HasPrefix(phase, "daytime_") {
			phase = "daytime"
		}
		// A3: 정규화된 세션 종류와 실제 활성 시장 창이 다르면 차단한다.
		// kind가 비어 있거나 레거시 코드("00"/"LIMIT" 등)면 기존 정책 판정을 쓴다.
		switch kind {
		case "34":
			// kiwoom ust20001 STOP LIMIT: the official spec (resp_data[299],
			// notice seqid=70) never says it is accepted outside the regular
			// session, so only the calendar `regular` window may open (fail-closed).
			if provider != "kiwoom" || phase != "regular" {
				return false
			}
		case "STOP":
			// toss_openapi.json POST /api/v1/conditional-orders: "해외 주식: 장 구분과
			// 상관없이, 거래 가능한 모든 시간대에 발동됩니다." Every calendar-open US
			// session opens (the broker policy below still gates each one); a closed
			// or unknown calendar never reaches here (fail-closed in executionWindow).
			if provider != "toss" || (phase != "daytime" && phase != "premarket" && phase != "regular" && phase != "after") {
				return false
			}
		case "daytime":
			if phase != "daytime" {
				return false
			}
		case "non_daytime":
			if phase != "premarket" && phase != "regular" && phase != "after" {
				return false
			}
		}
		policy, ok := ussession.BrokerOrderPolicyFor(provider)
		if !ok {
			return false
		}
		switch phase {
		case "daytime":
			return policy.DaytimeEnabled
		case "premarket":
			return policy.PremarketEnabled
		case "regular":
			return policy.RegularEnabled
		case "after":
			return policy.AfterEnabled
		default:
			return false
		}
	}
	switch provider {
	case "kis":
		switch kind {
		case "22":
			return axis == "krx" && phase == "regular"
		case "00", "01":
			if axis == "krx" {
				return phase == "opening_auction" || phase == "regular" || phase == "closing_auction"
			}
			return axis == "nxt" && (phase == "pre" || phase == "main" || phase == "after_order_entry" || phase == "after_execution")
		case "05":
			return axis == "krx" && phase == "pre_offhours_close"
		case "06":
			return axis == "krx" && phase == "post_offhours_close"
		case "41", "42", "43", "44", "45", "46", "47":
			return axis == "krx" && phase == "krx_aftermarket"
		default:
			return false
		}
	case "kiwoom":
		switch kind {
		case "61":
			return axis == "krx" && phase == "pre_offhours_close"
		case "81":
			return axis == "krx" && phase == "post_offhours_close"
		case "40", "46", "47":
			return axis == "nxt" && phase == "pre"
		case "0", "3", "5", "6", "7", "10", "13", "16", "20", "23", "26", "28", "29", "30", "31":
		default:
			return false
		}
	case "ls":
		switch kind {
		case "61":
			return axis == "krx" && phase == "pre_offhours_close"
		case "81":
			return axis == "krx" && phase == "post_offhours_close"
		case "82":
			return axis == "krx" && phase == "post_offhours_single"
		case "00", "03", "05", "06", "07", "12":
		default:
			return false
		}
	case "toss":
		switch kind {
		case "LIMIT", "MARKET":
		case "STOP":
			// toss_openapi.json POST /api/v1/conditional-orders: domestic
			// conditional orders trigger only in the KRX regular session, so the
			// stop window opens for no other phase or exchange (fail-closed).
			return axis == "krx" && phase == "regular"
		default:
			return false
		}
	default:
		return false
	}
	if axis == "krx" {
		return phase == "opening_auction" || phase == "regular" || phase == "closing_auction"
	}
	return axis == "nxt" && (phase == "pre" || phase == "main" || phase == "after_order_entry" || phase == "after_execution")
}

// Construct ET wall-clock endpoints instead of adding elapsed hours across DST.
func orderWindowAt(day time.Time, seconds int) time.Time {
	offset := seconds / 86400
	clock := seconds % 86400
	if clock < 0 {
		offset--
		clock += 86400
	}
	day = day.AddDate(0, 0, offset)
	return time.Date(day.Year(), day.Month(), day.Day(), clock/3600, clock%3600/60, clock%60, 0, day.Location())
}
