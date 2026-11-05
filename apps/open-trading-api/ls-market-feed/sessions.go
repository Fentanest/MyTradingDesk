package main

import (
	_ "embed"
	"encoding/json"
	"sync"
	"time"
)

// Korean equity market session detection (KRX 정규거래소 + NXT 넥스트레이드).
// Pure, time-driven model of the trading day so every tick can be labeled with the
// active session phase. All times are KST. Track A binds this second-level model
// to contracts/domestic-session-contract.json together with Rust session.rs and
// the desk. The former 09:00 backend/09:00:30 desk split was rejected after the
// official NXT boundary was confirmed; all three projections now share one fact.

// KRX phases.
const (
	KrxClosed             = "closed"
	KrxPreOffhours        = "pre_offhours"         // 장전 시간외 종가 (08:30–08:40)
	KrxOpeningAuction     = "opening_auction"      // 장 시작 동시호가 (08:30–09:00)
	KrxRegular            = "regular"              // 정규장 연속매매 (09:00–15:20)
	KrxClosingAuction     = "closing_auction"      // 장 마감 동시호가 (15:20–15:30)
	KrxPostOffhoursClose  = "post_offhours_close"  // 장후 시간외 종가 (15:40–16:00)
	KrxPostOffhoursSingle = "post_offhours_single" // 시행일 전 시간외 단일가 (16:00–18:00)
	KrxAftermarket        = "krx_aftermarket"      // KRX 애프터마켓 (시행일 이후 16:00–20:00)
)

// NXT phases.
const (
	NxtClosed               = "closed"
	NxtPre                  = "pre"                    // 프리마켓 체결 (08:00–08:50)
	NxtMain                 = "main"                   // 메인마켓 체결 (09:00:30–15:20)
	NxtRestrictedOrderEntry = "restricted_order_entry" // 접수 제한 (15:20–15:30)
	NxtAfter                = "after"                  // 애프터 호가 (15:30–20:00), 체결은 15:40부터
)

// hms is seconds-since-midnight for an h:m:s window bound.
func hms(h, m, s int) int { return h*3600 + m*60 + s }

func within(seconds, start, end int) bool { return start <= seconds && seconds < end }

type domesticSessionProjection struct {
	Version     int            `json:"version"`
	Timezone    string         `json:"timezone"`
	Boundaries  map[string]int `json:"boundaries"`
	Projections struct {
		VenuePhaseWindows struct {
			Krx []sessionBoundaryWindow `json:"krx"`
			Nxt []sessionBoundaryWindow `json:"nxt"`
		} `json:"venue_phase_windows"`
	} `json:"projections"`
	EffectiveSelector struct {
		Rules []struct {
			EffectiveFrom string `json:"effective_from"`
		} `json:"rules"`
		LegacyOverrides struct {
			Boundaries map[string]int        `json:"boundaries"`
			KrxPhase   sessionBoundaryWindow `json:"krx_phase"`
		} `json:"legacy_overrides"`
	} `json:"effective_selector"`
}

type sessionBoundaryWindow struct {
	Phase         string `json:"phase"`
	StartBoundary string `json:"start_boundary"`
	EndBoundary   string `json:"end_boundary"`
}

var domesticProjectionOnce sync.Once
var domesticProjection domesticSessionProjection
var krxWindows, nxtWindows sessionWindowTable

//go:embed generated/domestic-session-contract.json
var domesticSessionContractJSON []byte

func sharedDomesticProjection() domesticSessionProjection {
	domesticProjectionOnce.Do(func() {
		if json.Unmarshal(domesticSessionContractJSON, &domesticProjection) != nil || domesticProjection.Version != 3 || len(domesticProjection.EffectiveSelector.Rules) != 1 {
			panic("domestic session contract projection unavailable")
		}
		zone, err := time.LoadLocation(domesticProjection.Timezone)
		if err != nil {
			panic("domestic session timezone unavailable")
		}
		boundary := func(name string) int {
			value, ok := domesticProjection.Boundaries[name]
			if !ok {
				value, ok = domesticProjection.EffectiveSelector.LegacyOverrides.Boundaries[name]
			}
			if !ok {
				panic("missing domestic boundary: " + name)
			}
			return value
		}
		convert := func(rows []sessionBoundaryWindow) sessionWindowTable {
			table := sessionWindowTable{Zone: zone}
			for _, row := range rows {
				table.Windows = append(table.Windows, sessionWindow{Start: boundary(row.StartBoundary), End: boundary(row.EndBoundary), Phase: row.Phase})
			}
			return table
		}
		krxWindows = convert(domesticProjection.Projections.VenuePhaseWindows.Krx)
		nxtWindows = convert(domesticProjection.Projections.VenuePhaseWindows.Nxt)
		effective := domesticProjection.EffectiveSelector.Rules[0].EffectiveFrom
		for i := range krxWindows.Windows {
			if krxWindows.Windows[i].Phase == KrxAftermarket {
				krxWindows.Windows[i].EffectiveFrom = effective
			}
		}
		legacy := convert([]sessionBoundaryWindow{domesticProjection.EffectiveSelector.LegacyOverrides.KrxPhase}).Windows[0]
		legacy.EffectiveUntil = effective
		krxWindows.Windows = append(krxWindows.Windows, legacy)
	})
	return domesticProjection
}

func domesticBoundary(name string) int {
	value, ok := sharedDomesticProjection().Boundaries[name]
	if !ok {
		panic("missing domestic boundary: " + name)
	}
	return value
}

// SessionState is the resolved session state at a KST instant.
type SessionState struct {
	AuctionWindows      map[string][]auctionWindow `json:"auction_windows,omitempty"`
	NextBoundary        map[string]time.Time       `json:"next_boundary,omitempty"`
	Basis               string                     `json:"basis,omitempty"`
	CalendarState       string                     `json:"calendar_state,omitempty"`
	MarketTradingDate   string                     `json:"market_trading_date,omitempty"`
	ConfirmationScopeID string                     `json:"confirmation_scope_id,omitempty"`
	TsKST               string                     `json:"ts_kst"`
	Weekday             int                        `json:"weekday"`
	IsTradingDay        bool                       `json:"is_trading_day"`
	KrxPhase            string                     `json:"krx_phase"`
	NxtPhase            string                     `json:"nxt_phase"`
	RegularOpen         bool                       `json:"regular_open"`
	InAuction           bool                       `json:"in_auction"`
	Offhours            bool                       `json:"offhours"`
	Tradeable           bool                       `json:"tradeable"`
	OrderEntryOnly      bool                       `json:"order_entry_only"`
	ExecutionOpen       bool                       `json:"execution_open"`
	Label               string                     `json:"label"`
}

func sessionLabel(krx, nxt string, seconds int) string {
	switch {
	case krx == KrxRegular || nxt == NxtMain:
		return "본장"
	case krx == KrxOpeningAuction || krx == KrxClosingAuction:
		return "동시호가"
	case nxt == NxtPre:
		return "프리장"
	case krx == KrxPostOffhoursClose || krx == KrxPostOffhoursSingle:
		return "장후시간외"
	case krx == KrxAftermarket:
		return "KRX + NXT 애프터마켓"
	case nxt == NxtRestrictedOrderEntry:
		return "접수제한"
	case nxt == NxtAfter && within(seconds, domesticBoundary("nxt_after_order_open"), domesticBoundary("nxt_after_execution_open")):
		return "종가매매·애프터접수"
	case nxt == NxtAfter && within(seconds, domesticBoundary("nxt_after_execution_open"), domesticBoundary("closing_price_end")):
		return "종가매매·애프터장"
	case nxt == NxtAfter:
		return "애프터장"
	default:
		return "장마감"
	}
}

// DetectSession resolves the session state for the given instant (converted to KST).
// holidays is a set of KRX non-trading dates (YYYY-MM-DD); weekends/holidays close
// all venues regardless of time.
func DetectSession(now time.Time, kst *time.Location, holidays map[string]bool) SessionState {
	n := now.In(kst)
	seconds := hms(n.Hour(), n.Minute(), n.Second())
	wd := int(n.Weekday()) // Go: 0=Sun..6=Sat
	// Normalize to 0=Mon..6=Sun to match the Python model's weekday().
	pyWeekday := (wd + 6) % 7
	dateStr := n.Format("2006-01-02")
	isTradingDay := pyWeekday < 5 && !holidays[dateStr]

	var krx, nxt, label string
	if !isTradingDay {
		krx, nxt, label = KrxClosed, NxtClosed, "휴장"
	} else {
		sharedDomesticProjection()
		krx, nxt = KrxClosed, NxtClosed
		if window, ok := krxWindows.lookupAt(n); ok {
			krx = window.Phase
		}
		if window, ok := nxtWindows.lookupAt(n); ok {
			nxt = window.Phase
		}
		label = sessionLabel(krx, nxt, seconds)
	}

	preOffhours := isTradingDay && within(seconds, domesticBoundary("krx_opening_auction_open"), domesticBoundary("krx_pre_offhours_close"))
	regularOpen := krx == KrxRegular || nxt == NxtMain
	inAuction := krx == KrxOpeningAuction || krx == KrxClosingAuction
	offhours := preOffhours || krx == KrxPostOffhoursClose || krx == KrxPostOffhoursSingle || krx == KrxAftermarket
	orderEntryOnly := isTradingDay && (within(seconds, domesticBoundary("nxt_pre_close"), domesticBoundary("krx_regular_open")) ||
		within(seconds, domesticBoundary("nxt_close_restriction_open"), domesticBoundary("nxt_after_execution_open")))
	executionOpen := isTradingDay && (nxt == NxtPre || krx == KrxRegular || nxt == NxtMain ||
		within(seconds, domesticBoundary("nxt_after_order_open"), domesticBoundary("closing_price_end")) ||
		within(seconds, domesticBoundary("nxt_after_execution_open"), domesticBoundary("nxt_after_close")))
	tradeable := executionOpen || orderEntryOnly || offhours

	return SessionState{
		TsKST:          n.Format(time.RFC3339),
		Weekday:        pyWeekday,
		IsTradingDay:   isTradingDay,
		KrxPhase:       krx,
		NxtPhase:       nxt,
		RegularOpen:    regularOpen,
		InAuction:      inAuction,
		Offhours:       offhours,
		Tradeable:      tradeable,
		OrderEntryOnly: orderEntryOnly,
		ExecutionOpen:  executionOpen,
		Label:          label,
	}
}
