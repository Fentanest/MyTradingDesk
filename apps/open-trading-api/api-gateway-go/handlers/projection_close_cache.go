package handlers

// Display-only, verified adjusted previous and closed-axis closes. No lock is held during core
// I/O. A failed lookup is never cached; a successful close expires at the next
// midnight in its market (KR/J also expires at 20:10), independently of the gateway/container timezone.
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
}

type projectionCloseEntry struct {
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
	if ctx.Err() != nil {
		return "", 0, nil, "history_request_cancelled"
	}
	if cache == nil {
		return projectionConfirmedClose(ctx, deps, holding, axis, priceDate, requireDate, before, at)
	}
	zone := kstZone
	market := strings.ToLower(holding.Market)
	if market == "us" {
		zone = ussession.Location()
	}
	local := at.In(zone)
	key := projectionCloseKey{market, holding.Symbol, holding.Exchange, axis, priceDate, local.Format("2006-01-02"), requireDate, before}
	cache.mu.Lock()
	entry, hit := cache.entries[key]
	for k, v := range cache.entries {
		if !at.Before(v.expires) {
			delete(cache.entries, k)
		}
	}
	cache.mu.Unlock()
	if hit && !at.Before(entry.observed) && at.Before(entry.expires) {
		return entry.date, entry.close, entry.bars, ""
	}
	date, close, bars, reason := projectionConfirmedClose(ctx, deps, holding, axis, priceDate, requireDate, before, at)
	if reason == "" && ctx.Err() == nil {
		expires := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, zone)
		if market == "kr" && axis == "J" {
			boundary := time.Date(local.Year(), local.Month(), local.Day(), 20, 10, 0, 0, kstZone)
			if at.Before(boundary) {
				expires = boundary
			}
		}
		cache.mu.Lock()
		if cache.entries == nil {
			cache.entries = make(map[projectionCloseKey]projectionCloseEntry)
		}
		cache.entries[key] = projectionCloseEntry{close: close, date: date, bars: bars, observed: at, expires: expires}
		cache.mu.Unlock()
	}
	return date, close, bars, reason
}
