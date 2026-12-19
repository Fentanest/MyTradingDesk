package handlers

// Existing session declarations describe today's display coordinates.
// Calendar evidence is optional and never permits or refuses a data lookup.
import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A confirmed Korean holiday must not query the holiday date itself or start a
// provider continuation for it. Only a positively confirmed closed day with a
// confirmed open prior day is redirected to that prior trading day's window.
func closedTodayPreviousKRTradingDate(d *Deps, session string, now time.Time) string {
	if d == nil {
		return ""
	}
	var reader LiveCalendarReader
	if d.OrderAuthority != nil && d.OrderAuthority.Calendar != nil {
		reader = d.OrderAuthority.Calendar
	} else if d.MarketCalendar != nil {
		reader = d.MarketCalendar
	} else if d.WTSCalendar != nil {
		reader = d.WTSCalendar
	} else {
		reader = wtsCalendarForDeps(d)
	}
	if reader == nil {
		return ""
	}
	real := now.In(kstZone)
	today := real.Format("2006-01-02")
	venues := []string{"krx"}
	switch session {
	case "NX":
		venues = []string{"nxt"}
	case "UN":
		venues = []string{"krx", "nxt"}
	}
	for _, venue := range venues {
		entry, err := reader.MarketLiveEntry("kr", venue, strings.ReplaceAll(today, "-", ""))
		if err != nil {
			return ""
		}
		open, known := projectionEntryOpen(entry)
		if !known || open {
			return ""
		}
	}
	for step := 1; step <= 31; step++ {
		day := real.AddDate(0, 0, -step)
		date := day.Format("2006-01-02")
		allOpen := true
		for _, venue := range venues {
			entry, err := reader.MarketLiveEntry("kr", venue, day.Format("20060102"))
			if err != nil {
				return ""
			}
			open, known := projectionEntryOpen(entry)
			if !known {
				return ""
			}
			if !open {
				allOpen = false
				break
			}
		}
		if allOpen {
			return date
		}
	}
	return ""
}

func cacheTodayWindows(d *Deps, session string, now time.Time) ([]todayWindow, string) {
	contract, err := loadSlotContract()
	if err != nil {
		return nil, "calendar_unavailable"
	}
	var source slotSource
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), contract.Sources["kr"].File))
	if err != nil || json.Unmarshal(raw, &source) != nil {
		return nil, "calendar_unavailable"
	}
	date := now.In(kstZone).Format("20060102")
	day, _ := time.ParseInLocation("20060102", date, kstZone)
	axes := []string{venueForMarket(session)}
	if session == "UN" {
		axes = []string{"krx", "nxt"}
	}
	windows := []todayWindow{}
	for _, axis := range axes {
		var entry marketCalendarLedgerEntry
		if d != nil {
			entry, _ = wtsCalendarForDeps(d).MarketLiveEntry("kr", axis, date)
		}
		for _, w := range contract.Windows[axis] {
			if w.Emission == "None" {
				continue
			}
			start, end := source.Boundaries[w.StartBoundary], source.Boundaries[w.EndBoundary]
			if entry.BoundaryOverrides != nil {
				found := false
				for _, override := range entry.BoundaryOverrides.Windows {
					if override.WindowCode == w.Code {
						start, _ = boundaryClock(override.Start)
						end, _ = boundaryClock(override.End)
						found = true
					}
				}
				if !found {
					continue
				}
			}
			if w.Emission == "SinglePrintAtBoundary" {
				start = end // Auctions emit at their close, not while orders accumulate.
			}
			windows = append(windows, todayWindow{axis, w.Code, day.Add(time.Duration(start) * time.Second).Unix(), day.Add(time.Duration(end) * time.Second).Unix(), w.Emission})
		}
	}
	if len(windows) == 0 {
		return windows, "closed_day"
	}
	return windows, "available"
}

func cacheTodayDisplay(d *Deps, session string, now time.Time, r chartCacheResponse, fetchError string) map[string]any {
	windows, status := cacheTodayWindows(d, session, now)
	return cacheTodayDisplayWindows(windows, status, now, r, fetchError)
}

func cacheTodayDisplayWindows(windows []todayWindow, status string, now time.Time, r chartCacheResponse, fetchError string) map[string]any {
	var start, end *int64
	for _, w := range windows {
		if start == nil || w.Start < *start {
			x := w.Start
			start = &x
		}
		if end == nil || w.End > *end {
			x := w.End
			end = &x
		}
	}
	coverage := "partial"
	if r.Verified && r.Health == "healthy" && fetchError == "" && status == "available" {
		coverage = "complete"
	}
	if status == "available" {
		if fetchError != "" {
			status = "fetch_failed"
		} else if len(r.Bars) == 0 && now.Unix() < *start {
			status = "before_open"
		} else if coverage != "complete" {
			status = "partial"
		} else if len(r.Bars) == 0 {
			status = "no_data"
		}
	}
	return map[string]any{"window": map[string]any{"start_ts": start, "end_ts": end}, "execution_windows": windows, "window_status": status, "coverage_status": coverage}
}

// Received 1m input keeps its own request clock, including an acquisition that
// finishes after midnight. The auxiliary reader may then reject the old day.
func chartSourceTodayContext(d *Deps, r chartCacheResponse, now time.Time, fetchError string) map[string]any {
	observedNow := now
	if at, err := time.Parse(time.RFC3339, r.AsOf); err == nil {
		observedNow = at
	}
	date := observedNow.In(kstZone).Format("2006-01-02")
	today := r
	today.Bars = nil
	for _, bar := range r.Bars {
		if time.Unix(bar.Candle.Ts, 0).In(kstZone).Format("2006-01-02") == date {
			today.Bars = append(today.Bars, bar)
		}
	}
	out := cacheTodayDisplay(d, r.Key.Session, observedNow, today, fetchError)
	out["trading_date"], out["as_of"], out["continuity"] = date, r.AsOf, r.Continuity
	return out
}
