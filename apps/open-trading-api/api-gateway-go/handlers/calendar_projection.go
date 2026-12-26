package handlers

// N2 live session projection consumes the N1 evidence grade and the shared
// order/session declaration. Candle overrides replace active windows; omitted
// special-day premarket and unproved order-only gaps never regain normal hours.
// The confirmed-only candle reader is deliberately a separate N1 seam.
import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/hashutil"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type LiveCalendarReader interface {
	MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error)
}
type SessionVenueProjection struct {
	State            string         `json:"state"`
	Basis            string         `json:"basis"`
	Phase            string         `json:"phase"`
	ProofID          string         `json:"proof_id"`
	Reason           string         `json:"reason,omitempty"`
	OfficialSchedule officialObject `json:"official_schedule,omitempty"`
}
type AuctionWindow = marketdata.AuctionWindow

type MarketSessionProjection struct {
	AuctionWindows       map[string][]AuctionWindow        `json:"auction_windows,omitempty"`
	NextBoundary         map[string]time.Time              `json:"next_boundary,omitempty"`
	Market               string                            `json:"market"`
	MarketTradingDate    string                            `json:"market_trading_date"`
	ConfirmationScopeID  string                            `json:"confirmation_scope_id"`
	CalendarState        string                            `json:"calendar_state"`
	Basis                string                            `json:"basis"`
	Venues               map[string]SessionVenueProjection `json:"venues"`
	KrxPreOffhoursActive bool                              `json:"krx_pre_offhours_active,omitempty"`
	Revision             string                            `json:"revision"`
}
type sessionDeclaration struct {
	Boundaries        map[string]int `json:"boundaries"`
	EffectiveSelector struct {
		Rules []struct {
			EffectiveFrom string `json:"effective_from"`
		} `json:"rules"`
		LegacyOverrides struct {
			Boundaries map[string]int `json:"boundaries"`
			KrxPhase   struct {
				Phase string `json:"phase"`
				Start string `json:"start_boundary"`
				End   string `json:"end_boundary"`
			} `json:"krx_phase"`
		} `json:"legacy_overrides"`
	} `json:"effective_selector"`
	Projections struct {
		Venues map[string][]struct {
			Phase string `json:"phase"`
			Start string `json:"start_boundary"`
			End   string `json:"end_boundary"`
		} `json:"venue_phase_windows"`
		KrxPreOffhoursWindow struct {
			Start string `json:"start_boundary"`
			End   string `json:"end_boundary"`
		} `json:"krx_pre_offhours_window"`
	} `json:"projections"`
}

func calendarProjectionDigest(value any) string {
	digest, err := hashutil.SHA256JSON(value)
	if err != nil {
		return ""
	}
	return digest
}
func confirmationScopeAt(now time.Time, zone *time.Location, boundary int) string {
	n := now.In(zone)
	date := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, zone)
	if n.Hour()*3600+n.Minute()*60+n.Second() < boundary {
		date = date.AddDate(0, 0, -1)
	}
	return date.Format("20060102")
}

func ProjectMarketSession(reader LiveCalendarReader, market string, now time.Time) MarketSessionProjection {
	// Capture one file generation for all axes in this decision.
	if source, ok := reader.(interface {
		sessionSnapshot() (LiveCalendarReader, error)
	}); ok {
		snapshot, err := source.sessionSnapshot()
		if err != nil {
			reader = nil
		} else {
			reader = snapshot
		}
	}
	p := MarketSessionProjection{Market: market, CalendarState: "Unknown", Basis: "unverified", Venues: map[string]SessionVenueProjection{}}
	zone := kstZone
	date := now.In(zone).Format("20060102")
	axes := []string{"krx", "nxt"}
	if market == "us" {
		zone = ussession.Location()
		date = strings.ReplaceAll(ussession.TradingDateAt(now), "-", "")
		axes = []string{"regular"}
	} else if market != "kr" {
		return p
	}
	p.MarketTradingDate = date
	contract, err := loadSlotContract()
	if err != nil || reader == nil {
		return p
	}
	var declaration sessionDeclaration
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), contract.Sources["kr"].File))
	if err != nil || json.Unmarshal(raw, &declaration) != nil || len(declaration.EffectiveSelector.Rules) != 1 {
		return p
	}
	effectiveDate := strings.ReplaceAll(declaration.EffectiveSelector.Rules[0].EffectiveFrom, "-", "")
	boundarySecond := func(name string) int {
		if date < effectiveDate {
			if value, ok := declaration.EffectiveSelector.LegacyOverrides.Boundaries[name]; ok {
				return value
			}
		}
		return declaration.Boundaries[name]
	}
	boundary := declaration.Boundaries["nxt_pre_open"]
	if market == "us" {
		for _, window := range ussession.Windows {
			if window.Code == ussession.Premarket {
				boundary = window.StartMin * 60
			}
		}
	}
	anyOpen, allClosed, projected := false, true, false
	scopeKnown := false
	for _, axis := range axes {
		v := SessionVenueProjection{State: "Unknown", Basis: "unverified", Phase: "unknown"}
		e, err := reader.MarketLiveEntry(market, axis, date)
		if err != nil {
			v.Reason = err.Error()
			allClosed = false
			p.Venues[axis] = v
			continue
		}
		if e.Market != market || e.Venue != axis || e.Date != date || e.Proof.ProofID == "" {
			v.Reason = "calendar_coordinate_or_proof_mismatch"
			allClosed = false
			p.Venues[axis] = v
			continue
		}
		basis := "confirmed"
		if e.State == calendarRuleOpen || e.State == calendarRuleClosed {
			basis = "rule_projected"
		}
		if e.State != calendarConfirmedOpen && e.State != calendarConfirmedClosed && e.State != calendarRuleOpen && e.State != calendarRuleClosed || e.Basis != "" && e.Basis != basis || basis == "rule_projected" && e.Basis != basis {
			v.Reason = "calendar_unverified"
			allClosed = false
			p.Venues[axis] = v
			continue
		}
		if officialTagged(e) {
			if !officialAdmitted(e) {
				v.Reason = "official_schedule_unverified"
				allClosed = false
				p.Venues[axis] = v
				continue
			}
			v.OfficialSchedule = wtsOfficialHealth(e, now)
			if (e.State == calendarConfirmedOpen || e.State == calendarRuleOpen) && !wtsOfficialOrdinary(e) && e.BoundaryOverrides == nil {
				v.Reason = "official_schedule_unverified"
				allClosed = false
				p.Venues[axis] = v
				continue
			}
		}
		if mcalAdmitted(e) {
			v.OfficialSchedule = mcalHealth(e, now)
			// Warning age remains in the public query. A continuously changing
			// diagnostic must not invalidate an unchanged order confirmation.
			delete(v.OfficialSchedule, "age_seconds")
		}
		v.Basis = basis
		v.ProofID = calendarProjectionDigest(e)
		v.State = "KnownClosed"
		v.Phase = "closed"
		if e.State == calendarConfirmedOpen || e.State == calendarRuleOpen {
			// A confirmed date without boundary history is insufficient for KRX/US
			// order phases. Verified rule projection explicitly authorizes normal
			// future KRX hours; NXT ordinary dates already have this N1 contract.
			if basis == "confirmed" && e.BoundaryOverrides == nil && !(market == "kr" && axis == "nxt") && !wtsOrdinaryKR(e) && !mcalOrdinary(e) {
				v.State, v.Basis, v.Phase, v.Reason = "Unknown", "unverified", "unknown", "boundary_history_unverified"
				allClosed = false
				p.Venues[axis] = v
				continue
			}
			v.State = "KnownOpen"
			allClosed = false
			n := now.In(zone)
			seconds := n.Hour()*3600 + n.Minute()*60 + n.Second()
			if e.BoundaryOverrides == nil {
				if market == "kr" {
					windows := declaration.Projections.Venues[axis]
					if axis == "krx" && date < effectiveDate {
						legacy := declaration.EffectiveSelector.LegacyOverrides.KrxPhase
						for i := range windows {
							if windows[i].Phase == "krx_aftermarket" {
								windows[i].Phase, windows[i].Start, windows[i].End = legacy.Phase, legacy.Start, legacy.End
							}
						}
					}
					for _, window := range windows {
						if boundarySecond(window.Start) <= seconds && seconds < boundarySecond(window.End) {
							v.Phase = window.Phase
							break
						}
					}
					if axis == "krx" {
						preStart := boundarySecond(declaration.Projections.KrxPreOffhoursWindow.Start)
						preEnd := boundarySecond(declaration.Projections.KrxPreOffhoursWindow.End)
						if preStart < preEnd && preStart <= seconds && seconds < preEnd {
							p.KrxPreOffhoursActive = true
						}
					}
				} else {
					v.Phase = string(ussession.At(now).Code)
				}
				if axis == "nxt" || market == "us" {
					scopeKnown = true
				}
			} else {
				regularEnded := false
				boundaryInvalid := false
				for _, window := range e.BoundaryOverrides.Windows {
					// Suppression is keyed by the declared window code. Compare it
					// before the after_execution/after_order_entry/daytime rename below,
					// otherwise a suppressed window re-appears under its renamed phase.
					if containsVenue(e.BoundaryOverrides.SuppressedWindows, window.WindowCode) {
						continue
					}
					start, err1 := boundaryClock(window.Start)
					end, err2 := boundaryClock(window.End)
					if err1 != nil || err2 != nil {
						boundaryInvalid = true
						break
					}
					regularEnded = regularEnded || (window.WindowCode == "regular" && seconds >= end)
					if axis == "nxt" && window.WindowCode == "pre" || market == "us" && window.WindowCode == "premarket" {
						boundary = start
						scopeKnown = true
					}
					if start <= seconds && seconds < end {
						if market == "kr" && axis == "krx" {
							if window.WindowCode == "pre_offhours_close" {
								p.KrxPreOffhoursActive = true
								// Never overwrite a primary auction/regular phase with pre_offhours_close.
								if v.Phase == "closed" {
									v.Phase = "pre_offhours_close"
								}
							} else {
								v.Phase = window.WindowCode
							}
						} else if market == "kr" && axis == "nxt" {
							switch window.WindowCode {
							case "after_order_entry", "after_execution":
								v.Phase = "after"
							case "closing_price":
								// closing_price must never overwrite an already-open NXT after phase.
								if v.Phase != "after" {
									v.Phase = window.WindowCode
								}
							case "restricted_order_entry":
								if v.Phase != "after" {
									v.Phase = "restricted_order_entry"
								}
							default:
								v.Phase = window.WindowCode
							}
						} else {
							v.Phase = window.WindowCode
							if strings.HasPrefix(window.WindowCode, "daytime_") {
								v.Phase = "daytime"
							}
						}
					}
				}
				if boundaryInvalid {
					// A corrupt clock string cannot prove any phase. Fail closed on
					// this axis rather than treating it as midnight (start of day).
					if market == "kr" && axis == "krx" {
						p.KrxPreOffhoursActive = false
					}
					v.State, v.Basis, v.Phase, v.Reason = "Unknown", "unverified", "unknown", "boundary_history_unverified"
					allClosed = false
					p.Venues[axis] = v
					continue
				}
				if market == "us" && (e.Source == "wts:official-calendar" || mcalAdmitted(e)) && v.Phase == "closed" {
					code := string(ussession.At(now).Code)
					// After the explicit regular close, an ended window cannot establish
					// whether the rest of the standard regular interval traded.
					if code == "regular" && regularEnded {
						code = "after"
					}
					if code == "daytime" {
						code = "daytime_current"
						if seconds >= 20*3600 {
							code = "daytime_previous"
						}
					}
					known := code == "closed"
					for _, window := range e.BoundaryOverrides.Windows {
						known = known || window.WindowCode == code
					}
					for _, suppressed := range e.BoundaryOverrides.SuppressedWindows {
						known = known || suppressed == code
					}
					if !known {
						v.State, v.Basis, v.Phase, v.Reason = "Unknown", "unverified", "unknown", "boundary_history_unverified"
					}
				}
				for _, code := range e.BoundaryOverrides.SuppressedWindows {
					if v.Phase == code {
						v.Phase = "closed"
					}
				}
			}
		}
		if market == "kr" && v.State != "Unknown" {
			if p.AuctionWindows == nil {
				p.AuctionWindows = map[string][]AuctionWindow{}
				p.NextBoundary = map[string]time.Time{}
			}
			windows := []AuctionWindow{}
			midnight, _ := time.ParseInLocation("20060102", date, kstZone)
			add := func(phase string, start, end int) {
				if phase != "opening_auction" && phase != "closing_auction" {
					return
				}
				if start >= end {
					return
				}
				w := AuctionWindow{Phase: phase, Start: midnight.Add(time.Duration(start) * time.Second), End: midnight.Add(time.Duration(end) * time.Second)}
				windows = append(windows, w)
				for _, edge := range []time.Time{w.Start, w.End} {
					if edge.After(now) && (p.NextBoundary[axis].IsZero() || edge.Before(p.NextBoundary[axis])) {
						p.NextBoundary[axis] = edge
					}
				}
			}
			if v.State == "KnownOpen" {
				if e.BoundaryOverrides == nil {
					for _, w := range declaration.Projections.Venues[axis] {
						add(w.Phase, boundarySecond(w.Start), boundarySecond(w.End))
					}
				} else {
					for _, w := range e.BoundaryOverrides.Windows {
						suppressed := false
						for _, phase := range e.BoundaryOverrides.SuppressedWindows {
							if phase == w.WindowCode {
								suppressed = true
							}
						}
						start, e1 := boundaryClock(w.Start)
						end, e2 := boundaryClock(w.End)
						if !suppressed && e1 == nil && e2 == nil {
							add(w.WindowCode, start, end)
						}
					}
				}
			}
			p.AuctionWindows[axis] = windows
			// UYS uses the same authoritative KRX auction windows; values are never copied across venues.
			if axis == "krx" {
				p.AuctionWindows["unified"] = windows
				if edge, ok := p.NextBoundary[axis]; ok {
					p.NextBoundary["unified"] = edge
				}
			}
		}
		anyOpen = anyOpen || v.State == "KnownOpen"
		if v.Basis == "rule_projected" {
			projected = true
		}
		p.Venues[axis] = v
	}
	if anyOpen {
		p.CalendarState = "KnownOpen"
	} else if allClosed {
		p.CalendarState = "KnownClosed"
	}
	if p.CalendarState != "Unknown" {
		p.Basis = "confirmed"
		if projected {
			p.Basis = "rule_projected"
		}
	}
	if anyOpen && scopeKnown {
		p.ConfirmationScopeID = market + ":" + confirmationScopeAt(now, zone, boundary)
	}
	// An unverified date never grants a venue. Its clock window may still
	// invalidate a pending confirmation at the shared US routing boundary.
	clockWindow := ""
	if market == "us" {
		clockWindow = string(ussession.At(now).Code)
	}
	p.Revision = calendarProjectionDigest([]any{contract.hash, p, clockWindow})
	return p
}
