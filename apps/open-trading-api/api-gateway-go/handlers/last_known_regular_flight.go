package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

const regularClosePending = "regular_close_pending"

// Limit cold card lookups across batches. Callers wait for capacity within
// their request budget.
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
	var flight *regularCloseFlight
	var failureKey string
	haveSlot := false
	for {
		cache.mu.Lock()
		entry, hit := cache.entries[key]
		if hit && !now.Before(entry.observed) && now.Before(entry.expires) {
			if haveSlot {
				<-regularCloseSlots
			}
			cache.mu.Unlock()
			return &entry.close, &key.priceDate, ""
		}
		if ctx.Err() != nil {
			cache.mu.Unlock()
			if haveSlot {
				<-regularCloseSlots
				return nil, nil, regularClosePending
			}
			// An expired request arriving at the close lookup reports a read failure.
			return nil, nil, "regular_close_query_failed"
		}
		flight = cache.regularFlights[flightKey]
		if flight != nil {
			if haveSlot {
				<-regularCloseSlots
			}
			break
		}
		// Both are completed outcomes. A current flight always takes priority.
		failureKey = marketCacheKey("regular-close-card-failed", d.RustEngine, code, key.priceDate, key.day)
		missingKey := marketCacheKey("regular-close-missing", d.RustEngine, code, key.priceDate, key.day)
		reason := ""
		if _, found := loadFreshMarketCache(failureKey); found {
			reason = "regular_close_query_failed"
		} else if entry, found := loadFreshMarketCache(missingKey); found && entry.payload["reason"] == "regular_close_unavailable" {
			reason = "regular_close_unavailable"
		}
		if reason != "" {
			if haveSlot {
				<-regularCloseSlots
			}
			cache.mu.Unlock()
			return nil, nil, reason
		}
		if haveSlot {
			break
		}

		select {
		case regularCloseSlots <- struct{}{}:
		default:
			// The finishing flight needs this lock to publish its result and release a slot.
			cache.mu.Unlock()
			select {
			case regularCloseSlots <- struct{}{}:
				haveSlot = true
				continue // Recheck the cache and flight after waiting outside the lock.
			case <-ctx.Done():
				return nil, nil, regularClosePending
			}
		}
		break
	}
	if flight == nil {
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

// The 15:30 closing-auction print is a single 30m bar window, not a whole-day
// 1m backfill. The core bounds this lightweight read to three provider pages
// and 1.5s, retries one transient KIS 503, and does not publish it as an
// after-hours window observation.
func fetchRegularCloseWindow(ctx context.Context, d *Deps, code, date string, now time.Time) (out chartCacheResponse, failure string) {
	if d == nil || d.RustEngine == "" {
		return out, "core-engine 미설정"
	}
	key := chartCacheKey{"kr", "J", code, "30m", false, "J"}
	asOf := now.UTC().Format(time.RFC3339)
	body, err := json.Marshal(chartSeriesRequest{Key: key, From: date, To: date, AsOf: asOf, MinBars: 1})
	if err != nil {
		return out, "조회 실패"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(d.RustEngine, "/")+"/api/history-cache", bytes.NewReader(body))
	if err != nil {
		return out, "조회 실패"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-MTD-Window-Purpose", "regular-close")
	req.Header.Set("X-MTD-Window-Max-Pages", "3")
	req.Header.Set("X-MTD-Window-Budget-Ms", "1500")
	resp, err := httpClientFactory(chartCoreTimeout).Do(req)
	if err != nil {
		return out, "조회 실패"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, "조회 실패"
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, "조회 실패"
	}
	if out.Key != key || out.Source != "KIS" || out.AsOf != asOf || out.Bars == nil || out.Health == "" {
		return out, "시세 응답 확인 실패"
	}
	return out, ""
}
