package handlers

// Verified valuation closes and the latest display observations share bounded core reads.
// No lock is held during I/O and failures are never cached. Confirmed closes expire
// at market midnight (KR/J also at 20:10); display observations reuse at most five
// seconds so an unconfirmed daily row or delayed history can advance.
import (
	"context"
	"strings"
	"sync"
	"time"

	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type projectionCloseKey struct {
	market, symbol, exchange, axis, priceDate, day string
	requiredDate                                   string
	previous                                       bool
	observation                                    bool
}

type projectionCloseEntry struct {
	lastKnown         *lastKnownPriceDTO // last-known closed-value projection only; same cache lifecycle
	cacheObservedAt   *string
	close             float64
	date              string
	bars              []chartCacheBar
	observed, expires time.Time
}

type projectionCloseCache struct {
	mu      sync.Mutex
	entries map[projectionCloseKey]projectionCloseEntry
}

func (cache *projectionCloseCache) previous(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, priceDate string, at time.Time) (float64, string) {
	_, close, _, reason := cache.confirmed(ctx, deps, holding, axis, priceDate, "", true, at)
	return close, reason
}

func (cache *projectionCloseCache) confirmed(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, priceDate, requireDate string, before bool, at time.Time) (string, float64, []chartCacheBar, string) {
	return cache.daily(ctx, deps, holding, axis, priceDate, requireDate, before, at, false)
}

// Display observations can advance while the official close is still forming.
// Reuse one polling interval, separately from confirmed valuation/date policies.
func (cache *projectionCloseCache) observation(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, priceDate, requireDate string, at time.Time) (string, float64, []chartCacheBar, string) {
	return cache.daily(ctx, deps, holding, axis, priceDate, requireDate, false, at, true)
}

func (cache *projectionCloseCache) daily(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, priceDate, requireDate string, before bool, at time.Time, observation bool) (string, float64, []chartCacheBar, string) {
	date, close, bars, _, reason := cache.dailyObserved(ctx, deps, holding, axis, priceDate, requireDate, before, at, observation)
	return date, close, bars, reason
}

// dailyObserved also returns when the answer was obtained (the lookup time of a
// reused entry), so a later-obtained source can be ranked against it.
func (cache *projectionCloseCache) dailyObserved(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, priceDate, requireDate string, before bool, at time.Time, observation bool) (string, float64, []chartCacheBar, time.Time, string) {
	if ctx.Err() != nil {
		return "", 0, nil, time.Time{}, "history_request_cancelled"
	}
	if cache == nil {
		date, close, bars, reason := projectionDailyValue(ctx, deps, holding, axis, priceDate, requireDate, before, at, observation)
		return date, close, bars, at, reason
	}
	zone := kstZone
	market := strings.ToLower(holding.Market)
	if market == "us" {
		zone = ussession.Location()
	}
	local := at.In(zone)
	key := projectionCloseKey{market: market, symbol: holding.Symbol, exchange: holding.Exchange, axis: axis, priceDate: priceDate, day: local.Format("2006-01-02"), requiredDate: requireDate, previous: before, observation: observation}
	cache.mu.Lock()
	entry, hit := cache.entries[key]
	for k, v := range cache.entries {
		if !at.Before(v.expires) {
			delete(cache.entries, k)
		}
	}
	cache.mu.Unlock()
	if hit && !at.Before(entry.observed) && at.Before(entry.expires) {
		return entry.date, entry.close, entry.bars, entry.observed, ""
	}
	date, close, bars, reason := projectionDailyValue(ctx, deps, holding, axis, priceDate, requireDate, before, at, observation)
	if reason == "" && ctx.Err() == nil {
		expires := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, zone)
		if market == "kr" && axis == "J" {
			boundary := time.Date(local.Year(), local.Month(), local.Day(), 20, 10, 0, 0, kstZone)
			if at.Before(boundary) {
				expires = boundary
			}
		}
		if observation && expires.After(at.Add(5*time.Second)) {
			expires = at.Add(5 * time.Second)
		}
		cache.mu.Lock()
		if cache.entries == nil {
			cache.entries = make(map[projectionCloseKey]projectionCloseEntry)
		}
		cache.entries[key] = projectionCloseEntry{close: close, date: date, bars: bars, observed: at, expires: expires}
		cache.mu.Unlock()
	}
	return date, close, bars, at, reason
}
