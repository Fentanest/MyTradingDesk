package main

import (
	"strings"
	"sync/atomic"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

type realtimeDefault struct{ axis atomic.Value }

// IsDefaultRealtimeCoordinate selects only the configured legacy physical
// stream. Logical US sessions share their verified listing's physical stream.
// Neither a missing coordinate nor a bad/empty KR mode implies unified.
func (b *RedisBus) IsDefaultRealtimeCoordinate(c marketdata.RealtimeCoordinate) bool {
	if b == nil {
		return false
	}
	if _, err := c.Identity(); err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(c.Market)) {
	case "us":
		return true // Identity verified listing_exchange == physical feed_axis.
	case "kr":
		axis, _ := b.defaultRealtime.axis.Load().(string)
		return axis != "" && strings.EqualFold(strings.TrimSpace(c.FeedAxis), axis)
	default:
		return false
	}
}

// Called once from newFeed, before its registration/clock goroutines start.
func (b *RedisBus) configureDefaultRealtimeCoordinate(feedMode string) {
	if b == nil {
		return
	}
	b.defaultRealtime.axis.Store(feedModeAxis(feedMode))
	if b.roller != nil {
		b.roller.SetLegacyCoordinateSelector(b.IsDefaultRealtimeCoordinate)
	}
}
