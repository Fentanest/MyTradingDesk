package handlers

// Today display bounds come from the WTS calendar and the existing candle
// emissions. Observed cache rows cannot establish the full trading window.
import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

func cacheTodayWindows(d *Deps, session string, now time.Time) ([]todayWindow, string) {
	reader, err := wtsCalendarForDeps(d).sessionSnapshot()
	if err != nil {
		return nil, "calendar_unavailable"
	}
	projection := ProjectMarketSession(reader, "kr", now)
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
		state := projection.Venues[axis].State
		if state == "KnownClosed" {
			continue
		}
		if state != "KnownOpen" {
			return nil, "calendar_unavailable"
		}
		entry, err := reader.MarketLiveEntry("kr", axis, date)
		if err != nil {
			return nil, "calendar_unavailable"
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
		if now.Unix() < *start {
			status = "before_open"
		} else if fetchError != "" {
			status = "fetch_failed"
		} else if coverage != "complete" {
			status = "partial"
		} else if len(r.Bars) == 0 {
			status = "no_data"
		}
	}
	return map[string]any{"window": map[string]any{"start_ts": start, "end_ts": end}, "execution_windows": windows, "window_status": status, "coverage_status": coverage}
}
