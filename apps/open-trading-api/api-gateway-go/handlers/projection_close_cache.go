package handlers

// Verified valuation closes and the latest display observations share bounded core reads.
// No lock is held during I/O and failures are never cached (a completed, healthy
// search without a candidate is kept like a found close). Confirmed closes expire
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
	reason            string // "" or a completed, healthy search without a candidate
	observed, expires time.Time
}

type projectionCloseCache struct {
	mu              sync.Mutex
	entries         map[projectionCloseKey]projectionCloseEntry
	retainedFlights map[projectionCloseKey]*retainedReadFlight
	regularFlights  map[projectionCloseKey]*regularCloseFlight
}

func (cache *projectionCloseCache) previous(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, priceDate string, at time.Time) (float64, string) {
	_, close, _, reason := cache.confirmed(ctx, deps, holding, axis, priceDate, "", true, at)
	return close, reason
}

func (cache *projectionCloseCache) confirmed(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, priceDate, requireDate string, before bool, at time.Time) (string, float64, []chartCacheBar, string) {
	return cache.daily(ctx, deps, holding, axis, priceDate, requireDate, before, at, false)
}

func (cache *projectionCloseCache) daily(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, priceDate, requireDate string, before bool, at time.Time, observation bool) (string, float64, []chartCacheBar, string) {
	date, close, bars, _, reason, _ := cache.dailyObserved(ctx, deps, holding, axis, priceDate, requireDate, before, at, observation)
	return date, close, bars, reason
}

// Display observations (observation=true) can advance while the official close
// is still forming: they reuse one polling interval, separately from confirmed
// valuation/date policies. dailyObserved also returns when the answer was
// obtained (the lookup time of a reused entry), so a later-obtained source can
// be ranked against it, and whether the core reported that it could not ask the
// provider (health=query_failed on a searched page). Such a lookup is a failure:
// it is never kept, a search left without a candidate says so, and rows it did
// carry stay usable by the existing value rules while the caller reports it.
func (cache *projectionCloseCache) dailyObserved(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, priceDate, requireDate string, before bool, at time.Time, observation bool) (string, float64, []chartCacheBar, time.Time, string, bool) {
	if ctx.Err() != nil {
		return "", 0, nil, time.Time{}, "history_request_cancelled", false
	}
	if cache == nil {
		date, close, bars, reason, degraded := projectionDailySearch(ctx, deps, holding, axis, priceDate, requireDate, before, at, observation)
		reason, providerFailed := projectionProviderFailure(reason, degraded)
		return date, close, bars, at, reason, providerFailed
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
		return entry.date, entry.close, entry.bars, entry.observed, entry.reason, false
	}
	date, close, bars, reason, degraded := projectionDailySearch(ctx, deps, holding, axis, priceDate, requireDate, before, at, observation)
	// Only a healthy completed search is an observation and is kept for the
	// lifetime: a found close, or no candidate. Failures (transport/HTTP,
	// deadline, cancellation, provider-failure health) and unverified answers,
	// with or without rows, are never kept, so the next poll asks again.
	if degraded == "" && (reason == "" || reason == "history_search_call_budget_exhausted") && ctx.Err() == nil {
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
		if expires, final := projectionFinalityLimit(market, bars, at, expires); final {
			cache.mu.Lock()
			if cache.entries == nil {
				cache.entries = make(map[projectionCloseKey]projectionCloseEntry)
			}
			cache.entries[key] = projectionCloseEntry{close: close, date: date, bars: bars, reason: reason, observed: at, expires: expires}
			cache.mu.Unlock()
		}
	}
	reason, providerFailed := projectionProviderFailure(reason, degraded)
	return date, close, bars, at, reason, providerFailed
}

// KR daily finality, the rule the stored-read cache follows
// (lastKnownTradedSnapshotAcquired): the core marks a row Closed only once it is
// received after its settlement boundary. An answer whose newest settled row is
// not final yet is not kept (the next request asks again, as a stored read whose
// finality refresh has not succeeded), and a kept answer expires no later than
// the boundary of a row that was still unsettled when it was obtained.
func projectionFinalityLimit(market string, bars []chartCacheBar, at, expires time.Time) (time.Time, bool) {
	if market != "kr" {
		return expires, true
	}
	var newestSettled *chartCacheBar
	for i := range bars {
		bar := &bars[i]
		if bar.Settlement <= 0 {
			continue
		}
		if boundary := time.Unix(bar.Settlement, 0); at.Before(boundary) {
			if boundary.Before(expires) {
				expires = boundary
			}
		} else if newestSettled == nil || bar.Candle.Ts > newestSettled.Candle.Ts {
			newestSettled = bar
		}
	}
	return expires, newestSettled == nil || newestSettled.State == "Closed"
}

// A completed search (a close found, none at all, or not the required date)
// that a provider-failure health answered is a failed lookup: the failure is
// reported ahead of "no data" or "required date missing". An unverified answer
// is not kept but is not a failure (chart paths alike).
func projectionProviderFailure(reason, degraded string) (string, bool) {
	failed := degraded == "query_failed" && (reason == "" || reason == "history_search_call_budget_exhausted" || reason == "required_daily_close_unavailable")
	if failed && reason != "" {
		reason = "history_provider_query_failed"
	}
	return reason, failed
}
