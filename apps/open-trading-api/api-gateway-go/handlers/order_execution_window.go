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

// orderWindowContext is the calendar-owning admission boundary, shared by all
// gateway adapters. The browser supplies order intent, never window timestamps.
func orderWindowContext(c *fiber.Ctx, d *Deps, provider, market, venue, kind string, op orderguard.Operation) (context.Context, error) {
	if op == orderguard.Cancel {
		return c.UserContext(), nil
	}
	if d == nil || d.OrderAuthority == nil {
		return nil, orderguard.SessionUnavailable()
	}
	w, err := d.OrderAuthority.executionWindow(provider, market, venue, kind, op, n18Now(d))
	if err != nil {
		return nil, err
	}
	return orderguard.WithExecutionWindow(c.UserContext(), *w), nil
}

func (a *OrderAuthority) executionWindow(provider, market, venue, kind string, op orderguard.Operation, now time.Time) (*orderguard.ExecutionWindow, error) {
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
	var windows []orderguard.ExecutionWindow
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
			if orderWindowPhaseAllowed(provider, market, axis, kind, code) {
				windows = append(windows, orderguard.ExecutionWindow{StartUTC: start.Unix(), EndUTC: end.Unix()})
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
				add(w.WindowCode, day.Add(time.Duration(start)*time.Second), day.Add(time.Duration(end)*time.Second))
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
				add(code, date.AddDate(0, 0, w.OpenDay).Add(time.Duration(w.Open)*time.Minute), date.AddDate(0, 0, w.CloseDay).Add(time.Duration(w.Close)*time.Minute))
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
			add(w.Code, date.Add(time.Duration(start)*time.Second), date.Add(time.Duration(end)*time.Second))
		}
	}
	return orderguard.SelectExecutionWindow(now, windows)
}

// Broker codes select existing contract windows; this table contains no times.
func orderWindowPhaseAllowed(provider, market, axis, kind, phase string) bool {
	if market == "us" {
		if strings.HasPrefix(phase, "daytime_") {
			phase = "daytime"
		}
		if !overseasPolicy(provider, phase).Enabled {
			return false
		}
		return phase == "daytime" || phase == "premarket" || phase == "regular" || phase == "after"
	}
	switch provider {
	case "kiwoom":
		switch kind {
		case "61":
			return axis == "krx" && phase == "pre_offhours_close"
		case "81":
			return axis == "krx" && phase == "post_offhours_close"
		case "40", "46", "47":
			return axis == "nxt" && phase == "pre"
		case "0", "3", "5", "6", "7", "28":
		default:
			return false
		}
	case "ls":
		switch kind {
		case "61":
			return axis == "krx" && phase == "pre_offhours_close"
		case "81":
			return axis == "krx" && phase == "post_offhours_close"
		case "00", "03", "05", "06", "07", "12":
		default:
			return false
		}
	case "toss":
		if kind != "LIMIT" && kind != "MARKET" {
			return false
		}
	default:
		return false
	}
	if axis == "krx" {
		return phase == "opening_auction" || phase == "regular" || phase == "closing_auction"
	}
	return axis == "nxt" && (phase == "pre" || phase == "main" || phase == "after_execution")
}
