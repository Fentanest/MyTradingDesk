package handlers

// N17 current-authority withdrawal consumes the existing typed producer failure.
// Retained provider rows are observations, not permission to seed or overlay a
// new current bar. Generic missing/unknown optional metadata remains compatible.
import "github.com/koreainvestment/open-trading-api/api-gateway-go/intraday"

func krCacheExpired(t intraday.Transport) bool {
	return t.Wire == nil && t.Failure != nil && t.Failure.Error == "cache_authority_expired"
}
func krExpiredCurrent(out map[string]any) {
	applyChartExpiry(out)
	out["current_bar_source"] = ""
	out["client_ttl_sec"] = int64(0)
}
