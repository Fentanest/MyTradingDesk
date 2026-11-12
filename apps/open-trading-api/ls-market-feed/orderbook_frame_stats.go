package main

// Existing feed health/status counters, bounded by known quote TRs/markets.
// Diagnostic rejection is distinct from a frame actually discarded or published.
import (
	"encoding/json"
	"sync"
)

type orderbookFrameCounters struct {
	mu     sync.Mutex
	counts map[string]map[string]uint64
}

func (c *orderbookFrameCounters) add(tr, market, reason string) {
	if tr != "unknown" && !quoteTRs[tr] {
		return
	}
	switch market {
	case "kospi", "kosdaq", "us-nasdaq", "us-nyse", "us-amex":
	default:
		market = "unknown"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counts == nil {
		c.counts = map[string]map[string]uint64{}
	}
	key := tr + ":" + market
	if c.counts[key] == nil {
		c.counts[key] = map[string]uint64{}
	}
	c.counts[key][reason]++
}
func orderbookFrameStats(shards []*Shard) map[string]map[string]uint64 {
	out := map[string]map[string]uint64{}
	for _, s := range shards {
		if s == nil {
			continue
		}
		s.bookFrames.mu.Lock()
		for key, reasons := range s.bookFrames.counts {
			if out[key] == nil {
				out[key] = map[string]uint64{}
			}
			for reason, count := range reasons {
				out[key][reason] += count
			}
		}
		s.bookFrames.mu.Unlock()
	}
	return out
}

func orderbookFrameStatsJSON(shards []*Shard) string {
	raw, _ := json.Marshal(orderbookFrameStats(shards))
	return string(raw)
}
