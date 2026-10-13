package main

// SPLIT P2: the gateway projects shared/wts-calendar.json through the existing
// session contract. This HTTP input and its Redis publication remain unchanged.
// Publishing DetectSession(..., nil) as holiday authority was rejected: a
// weekday holiday looked open. Failure is published as Unknown, never stale.
import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

type orderSessionProjection struct {
	AuctionWindows      map[string][]auctionWindow `json:"auction_windows,omitempty"`
	NextBoundary        map[string]time.Time       `json:"next_boundary,omitempty"`
	Basis               string                     `json:"basis"`
	MarketTradingDate   string                     `json:"market_trading_date"`
	CalendarState       string                     `json:"calendar_state"`
	ConfirmationScopeID string                     `json:"confirmation_scope_id"`
	Venues              map[string]struct {
		State string `json:"state"`
		Phase string `json:"phase"`
	} `json:"venues"`
}

func readOrderSession(ctx context.Context, client *http.Client, url string, now time.Time, kst *time.Location) SessionState {
	n := now.In(kst)
	state := SessionState{TsKST: n.Format(time.RFC3339), Weekday: (int(n.Weekday()) + 6) % 7, KrxPhase: KrxClosed, NxtPhase: NxtClosed, Label: "세션 확인 불가", CalendarState: "Unknown"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return state
	}
	resp, err := client.Do(req)
	if err != nil {
		return state
	}
	defer resp.Body.Close()
	var p orderSessionProjection
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&p) != nil || p.MarketTradingDate != n.Format("20060102") {
		return state
	}
	state.AuctionWindows = p.AuctionWindows
	state.NextBoundary = p.NextBoundary
	state.CalendarState = p.CalendarState
	state.Basis = p.Basis
	state.MarketTradingDate = p.MarketTradingDate
	state.ConfirmationScopeID = p.ConfirmationScopeID
	krx, nxt := p.Venues["krx"], p.Venues["nxt"]
	if krx.State == "KnownOpen" {
		state.KrxPhase = krx.Phase
		state.IsTradingDay = true
	}
	if nxt.State == "KnownOpen" {
		state.NxtPhase = nxt.Phase
		state.IsTradingDay = true
	}
	state.RegularOpen = state.KrxPhase == KrxRegular || state.NxtPhase == NxtMain
	state.InAuction = state.KrxPhase == KrxOpeningAuction || state.KrxPhase == KrxClosingAuction
	state.Offhours = state.KrxPhase == KrxPostOffhoursClose || state.KrxPhase == KrxAftermarket
	state.ExecutionOpen = state.RegularOpen || state.NxtPhase == NxtPre || state.NxtPhase == NxtAfter || state.Offhours
	state.OrderEntryOnly = state.InAuction && !state.ExecutionOpen
	state.Tradeable = state.ExecutionOpen || state.OrderEntryOnly
	state.Label = sessionLabel(state.KrxPhase, state.NxtPhase, hms(n.Hour(), n.Minute(), n.Second()))
	if p.CalendarState == "KnownClosed" {
		state.Label = "휴장"
	} else if p.CalendarState == "Unknown" {
		state.Label = "세션 일부 확인 불가"
	}
	return state
}

// Keep the periodic refresh, but wake at the authority's next boundary too.
// An edge crossed during HTTP/Redis I/O is retried immediately. A stale edge
// already behind the response's as-of time retries in one second, without spin.
func sessionBoundaryDelay(state SessionState, now time.Time) time.Duration {
	delay := sessionPublishInterval
	asOf, _ := time.Parse(time.RFC3339, state.TsKST)
	for _, edge := range state.NextBoundary {
		d := edge.Sub(now)
		if d <= 0 {
			if edge.After(asOf) {
				return 0
			}
			d = time.Second
		}
		if d < delay {
			delay = d
		}
	}
	return delay
}
