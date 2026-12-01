package handlers

import (
	"context"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

const regularClosePending = "regular_close_pending"

// Limit cold card lookups across batches. A full set of slots is retried by
// the next display poll, without creating a queue of detached goroutines.
var regularCloseSlots = make(chan struct{}, 4)

type regularCloseFlight struct {
	done    chan struct{}
	waiters int // Guarded by the projection cache lock.
	price   *float64
	quoted  *string
	reason  string
}

func regularCloseKey(code string, closeAt, local time.Time) projectionCloseKey {
	return projectionCloseKey{market: "kr", symbol: strings.Clone(code), axis: "J:regular-close",
		priceDate: closeAt.UTC().Format(time.RFC3339), day: local.In(kstZone).Format("2006-01-02")}
}

func awaitRegularClose(ctx context.Context, d *Deps, code string, closeAt, now time.Time, collect bool) (*float64, *string, string) {
	cache := d.projectionCloses
	if !collect || cache == nil {
		return lastKnownRegularCloseAt(ctx, d, cache, code, closeAt, now, collect, false)
	}
	key := regularCloseKey(code, closeAt, now)
	flightKey := key
	flightKey.day = ""
	cache.mu.Lock()
	entry, hit := cache.entries[key]
	if hit && !now.Before(entry.observed) && now.Before(entry.expires) {
		cache.mu.Unlock()
		return &entry.close, &key.priceDate, ""
	}
	// A request that already ran out of budget before reaching the close
	// lookup can still report its owned observations and the read failure.
	if ctx.Err() != nil {
		cache.mu.Unlock()
		return nil, nil, "regular_close_query_failed"
	}
	flight := cache.regularFlights[flightKey]
	if flight == nil {
		// Both are completed outcomes. A current flight always takes priority.
		failureKey := marketCacheKey("regular-close-card-failed", d.RustEngine, code, key.priceDate, key.day)
		missingKey := marketCacheKey("regular-close-missing", d.RustEngine, code, key.priceDate, key.day)
		if _, found := loadFreshMarketCache(failureKey); found {
			cache.mu.Unlock()
			return nil, nil, "regular_close_query_failed"
		}
		if entry, found := loadFreshMarketCache(missingKey); found && entry.payload["reason"] == "regular_close_unavailable" {
			cache.mu.Unlock()
			return nil, nil, "regular_close_unavailable"
		}
		select {
		case regularCloseSlots <- struct{}{}:
		default:
			cache.mu.Unlock()
			return nil, nil, regularClosePending
		}
		if cache.regularFlights == nil {
			cache.regularFlights = make(map[projectionCloseKey]*regularCloseFlight)
		}
		flight = &regularCloseFlight{done: make(chan struct{})}
		cache.regularFlights[flightKey] = flight
		go func(code string) {
			// Keep one chart reader attached until the core transport limit,
			// independently of any individual card request's departure.
			lookup, cancel := context.WithTimeout(context.Background(), chartCoreTimeout)
			defer cancel()
			price, quoted, reason := lastKnownRegularCloseAt(lookup, d, cache, code, closeAt, now, true, false)
			cache.mu.Lock()
			defer cache.mu.Unlock()
			flight.price, flight.quoted, flight.reason = price, quoted, reason
			// Report a late failure to the next poll if no caller saw it.
			if flight.waiters == 0 && reason == "regular_close_query_failed" {
				storeMarketCache(failureKey, "", fiber.Map{}, 20*time.Second, 20*time.Second)
			}
			delete(cache.regularFlights, flightKey)
			<-regularCloseSlots
			close(flight.done)
		}(strings.Clone(code))
	}
	flight.waiters++
	cache.mu.Unlock()
	select {
	case <-flight.done:
	case <-ctx.Done():
		cache.mu.Lock()
		select {
		case <-flight.done:
			cache.mu.Unlock()
		default:
			flight.waiters--
			cache.mu.Unlock()
			return nil, nil, regularClosePending
		}
	}
	return flight.price, flight.quoted, flight.reason
}
