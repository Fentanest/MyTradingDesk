package handlers

// Display-only, verified adjusted previous closes. No lock is held during core
// I/O. A failed lookup is never cached; a successful close expires at the next
// midnight in its market, independently of the gateway/container timezone.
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
}

type projectionCloseEntry struct {
	close             float64
	observed, expires time.Time
}

type projectionCloseCache struct {
	mu      sync.Mutex
	entries map[projectionCloseKey]projectionCloseEntry
}

func (cache *projectionCloseCache) previous(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, priceDate string, at time.Time) (float64, string) {
	if ctx.Err() != nil {
		return 0, "history_request_cancelled"
	}
	zone := kstZone
	market := strings.ToLower(holding.Market)
	if market == "us" {
		zone = ussession.Location()
	}
	local := at.In(zone)
	key := projectionCloseKey{market, holding.Symbol, holding.Exchange, axis, priceDate, local.Format("2006-01-02")}
	cache.mu.Lock()
	entry, hit := cache.entries[key]
	for k, v := range cache.entries {
		if !at.Before(v.expires) {
			delete(cache.entries, k)
		}
	}
	cache.mu.Unlock()
	if hit && !at.Before(entry.observed) && at.Before(entry.expires) {
		return entry.close, ""
	}
	_, close, _, reason := projectionConfirmedClose(ctx, deps, holding, axis, priceDate, "", true, at)
	if reason == "" && ctx.Err() == nil {
		expires := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, zone)
		cache.mu.Lock()
		if cache.entries == nil {
			cache.entries = make(map[projectionCloseKey]projectionCloseEntry)
		}
		cache.entries[key] = projectionCloseEntry{close, at, expires}
		cache.mu.Unlock()
	}
	return close, reason
}
