package handlers

import "time"

func selectIndexHistoryBars(cached indexDisplayCache) ([]chartCacheBar, bool) {
	if len(cached.Bars) == 0 && len(cached.DisplayBars) > 0 {
		return cached.DisplayBars, true
	}
	return cached.Bars, false
}

func indexHistoryPartialYears(cached chartCacheResponse, period string) []string {
	if period != "Y" {
		return nil
	}
	var partial []string
	for _, slot := range cached.Continuity {
		if slot.State != "healthy" {
			partial = append(partial, time.Unix(slot.Ts, 0).UTC().Format("2006"))
		}
	}
	return partial
}

func indexHistoryIsStale(cached chartCacheResponse, displayOnly, allowProviderNotProvided bool) bool {
	return displayOnly || !cached.Verified ||
		(cached.Health != "healthy" && !(allowProviderNotProvided && cached.Health == "provider_not_provided"))
}
