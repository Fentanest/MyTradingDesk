package main

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

type candleLegacySelector struct {
	mu               sync.RWMutex
	selectCoordinate func(marketdata.RealtimeCoordinate) bool
}

func (r *MinuteRoller) SetLegacyCoordinateSelector(selectCoordinate func(marketdata.RealtimeCoordinate) bool) {
	r.legacySelector.mu.Lock()
	r.legacySelector.selectCoordinate = selectCoordinate
	r.legacySelector.mu.Unlock()
}

func candleCoordinate(code string, receipt WriterReceipt) (marketdata.RealtimeCoordinate, error) {
	c := marketdata.RealtimeCoordinate{Market: receipt.Sink.Market, ListingExchange: receipt.Sink.ListingExchange, Symbol: receipt.Sink.Symbol, FeedAxis: receipt.Sink.FeedAxis}
	if !receipt.valid() || !strings.EqualFold(strings.TrimSpace(code), strings.TrimSpace(receipt.Sink.Symbol)) {
		return c, marketdata.ErrInvalidRealtimeCoordinate
	}
	if _, err := c.Identity(); err != nil {
		return c, err
	}
	return c, nil
}

// Only the old unowned fixture path has no physical identity. It can never
// establish applied-generation coverage. Production authority requires a sink.
func (r *MinuteRoller) rollerStateKey(code string, receipt WriterReceipt) (string, error) {
	if !receipt.valid() {
		if r.authority != nil {
			return "", fmt.Errorf("candle authority coordinate unavailable")
		}
		return code, nil
	}
	c, err := candleCoordinate(code, receipt)
	if err != nil {
		return "", err
	}
	return c.CandleKey()
}

func (r *MinuteRoller) candleDataKeys(code string, receipt WriterReceipt) ([]string, error) {
	if !receipt.valid() {
		if r.authority != nil {
			return nil, fmt.Errorf("candle authority coordinate unavailable")
		}
		return []string{candleKey(code)}, nil
	}
	c, err := candleCoordinate(code, receipt)
	if err != nil {
		return nil, err
	}
	key, err := c.CandleKey()
	if err != nil {
		return nil, err
	}
	keys := []string{key}
	r.legacySelector.mu.RLock()
	selector := r.legacySelector.selectCoordinate
	r.legacySelector.mu.RUnlock()
	if selector != nil && selector(c) {
		keys = append(keys, candleKey(code))
	}
	return keys, nil
}

func (r *MinuteRoller) recordCandleDiscard(owner observationRef, receipt WriterReceipt, at time.Time, reason string) {
	r.drops.Add(1)
	if r.observations != nil {
		r.observations.MarkFrameDiscard(owner, receipt, at, reason)
	}
}

// The only retained failed atom per owner must not be silently overwritten.
func (r *MinuteRoller) rememberClosedLocked(code string, bar minuteBar, accepted bool) {
	id := boundaryIdentity(code, bar.authority)
	old := r.closedMinutes[id]
	if old.bar.Ts != 0 && !old.accepted && old.bar.Ts != bar.Ts {
		r.recordCandleDiscard(old.bar.observation, old.bar.authority, time.Now(), "uncommitted_minute_replaced")
	}
	r.closedMinutes[id] = closedMinute{bar: bar, accepted: accepted}
}
