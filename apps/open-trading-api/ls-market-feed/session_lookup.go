package main

import "time"

// Clock windows describe phases only. Calendar authority, holidays and raw-frame
// parsing stay with the caller; a matching window cannot establish KnownOpen.
type sessionWindow struct {
	Start, End        int
	Phase             string
	EffectiveFrom     string // inclusive local date, YYYY-MM-DD; empty is unbounded
	EffectiveUntil    string // exclusive local date
	TradingDateOffset int
}

type sessionWindowTable struct {
	Zone    *time.Location
	Windows []sessionWindow
}

func (table sessionWindowTable) lookupAt(at time.Time) (sessionWindow, bool) {
	if table.Zone == nil {
		return sessionWindow{}, false
	}
	local := at.In(table.Zone)
	return table.lookupLocal(local.Format("2006-01-02"), hms(local.Hour(), local.Minute(), local.Second()))
}

// lookupLocal also accepts already-parsed provider wall clocks. Windows are
// half-open; overnight windows are two rows with their own trading-date offset.
func (table sessionWindowTable) lookupLocal(date string, seconds int) (sessionWindow, bool) {
	for _, window := range table.Windows {
		if window.EffectiveFrom != "" && date < window.EffectiveFrom ||
			window.EffectiveUntil != "" && date >= window.EffectiveUntil {
			continue
		}
		if within(seconds, window.Start, window.End) {
			return window, true
		}
	}
	return sessionWindow{}, false
}
