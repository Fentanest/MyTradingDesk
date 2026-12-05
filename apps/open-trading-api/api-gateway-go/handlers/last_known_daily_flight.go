package handlers

import (
	"context"
	"log"
	"time"
)

const (
	dailyFinalityPending = "daily_finality_pending"
	dailyFinalityFailTTL = 20 * time.Second
)

// dailyFinalityWait bounds one display read's wait for the shared finality
// refresh. The product value stays 50ms: a slower refresh is reported as
// pending. A test that holds the refresh at a gate of its own may take control
// of this budget, so its verdict comes from the gate rather than host speed.
var dailyFinalityWait = 50 * time.Millisecond

var dailyFinalitySlots = make(chan struct{}, 4)

type dailyFinalityFlight struct {
	done  chan struct{}
	entry projectionCloseEntry
}

func awaitDailyFinality(ctx context.Context, cache *projectionCloseCache, key projectionCloseKey, stored chartCacheResponse, now, expires time.Time, refresh func(context.Context) (chartCacheResponse, bool)) projectionCloseEntry {
	entry := projectionCloseEntry{
		bars: stored.Bars, cacheObservedAt: stored.CacheObservedAt,
		staleDailyThrough: stored.staleDailyThrough, observed: now,
		reason: dailyFinalityPending, expires: expires,
	}
	collect := func(lookup context.Context) projectionCloseEntry {
		out := entry
		fresh, ok := refresh(lookup)
		if !ok {
			out.reason = "history_cache_query_failed"
			if fresh.Health == "query_failed" {
				out.reason = "history_provider_query_failed"
			}
			return out
		}
		out.bars, out.cacheObservedAt = fresh.Bars, fresh.CacheObservedAt
		out.reason, out.staleDailyThrough = "", 0
		out.expires, _ = projectionFinalityLimit("kr", fresh.Bars, now, expires)
		return out
	}
	if cache == nil {
		return collect(ctx)
	}
	cache.mu.Lock()
	if cached, ok := cache.entries[key]; ok && !now.Before(cached.observed) && now.Before(cached.expires) {
		cache.mu.Unlock()
		return cached
	}
	flight := cache.finalityFlights[key]
	if flight == nil {
		select {
		case dailyFinalitySlots <- struct{}{}:
		default:
			cache.mu.Unlock()
			return entry
		}
		if cache.finalityFlights == nil {
			cache.finalityFlights = make(map[projectionCloseKey]*dailyFinalityFlight)
		}
		flight = &dailyFinalityFlight{done: make(chan struct{})}
		cache.finalityFlights[key] = flight
		go func() {
			started := time.Now()
			lookup, cancel := context.WithTimeout(context.Background(), chartCoreTimeout)
			defer cancel()
			result := collect(lookup)
			if result.reason != "" {
				result.expires = now.Add(time.Since(started) + dailyFinalityFailTTL)
				log.Printf("last-known daily refresh failed market=%s symbol=%s coordinate=%s reason=%s", key.market, key.symbol, key.axis, result.reason)
			}
			cache.mu.Lock()
			if cache.entries == nil {
				cache.entries = make(map[projectionCloseKey]projectionCloseEntry)
			}
			cache.entries[key] = result
			flight.entry = result
			delete(cache.finalityFlights, key)
			<-dailyFinalitySlots
			close(flight.done)
			cache.mu.Unlock()
		}()
	}
	cache.mu.Unlock()

	timer := time.NewTimer(dailyFinalityWait)
	defer timer.Stop()
	select {
	case <-flight.done:
		return flight.entry
	case <-ctx.Done():
	case <-timer.C:
	}
	select {
	case <-flight.done:
		return flight.entry
	default:
		return entry
	}
}
