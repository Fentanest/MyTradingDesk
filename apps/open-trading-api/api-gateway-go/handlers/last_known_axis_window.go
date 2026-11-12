package handlers

// Display session bounds reuse the existing contract and date overrides.
// The closing-print gap ends at the next possible execution, never a freshness timeout.
import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type lastKnownSessionWindow struct {
	axis       string
	start, end time.Time
}

func lastKnownSessionWindows(d *Deps, market, date string) ([]lastKnownSessionWindow, []lastKnownSessionWindow) {
	zone := kstZone
	if market == "us" {
		zone = ussession.Location()
	}
	day, err := time.ParseInLocation("2006-01-02", date, zone)
	if err != nil {
		return nil, nil
	}
	reader := projectionCalendarReader(d)
	if reader == nil {
		return nil, nil
	}
	var obj officialObject
	if market == "kr" {
		contract, e := loadSlotContract()
		if e != nil {
			return nil, nil
		}
		raw, e := os.ReadFile(filepath.Join(slotContractDir(), contract.Sources["kr"].File))
		if e != nil || json.Unmarshal(raw, &obj) != nil {
			return nil, nil
		}
	}
	bounds, execution := []lastKnownSessionWindow{}, []lastKnownSessionWindow{}
	venues := []string{"krx", "nxt"}
	if market == "us" {
		venues = []string{"regular"}
	}
	for _, venue := range venues {
		entry, e := reader.MarketLiveEntry(market, venue, day.Format("20060102"))
		if e != nil {
			continue
		}
		open, known := projectionEntryOpen(entry)
		if !known || !open {
			continue
		}
		windows := entry.BoundaryOverrides
		list := []boundaryWindow{}
		if windows != nil {
			list = windows.Windows
		} else if market == "kr" {
			list = wtsOrdinaryWindows(obj, venue, day.Format("20060102"))
			if venue == "krx" {
				for _, v := range oa(oo(obj["official_windows"])[venue]) {
					w := oo(v)
					if osText(w["code"]) == "pre_offhours_close" {
						b := oo(obj["boundaries"])
						clock := func(k string) string { n, _ := b[k].(float64); return mcalClock(int(n)) }
						list = append(list, boundaryWindow{"pre_offhours_close", clock(osText(w["start_boundary"])), clock(osText(w["end_boundary"]))})
					}
				}
			}
		} else {
			for _, w := range ussession.Windows {
				list = append(list, boundaryWindow{string(w.Code), mcalClock(w.StartMin * 60), mcalClock(w.EndMin * 60)})
			}
		}
		var first, last time.Time
		for _, w := range list {
			a, ea := boundaryClock(w.Start)
			b, eb := boundaryClock(w.End)
			if ea != nil || eb != nil || a >= b {
				continue
			}
			start, end := day.Add(time.Duration(a)*time.Second), day.Add(time.Duration(b)*time.Second)
			code := w.WindowCode
			if code == "pre" && market == "us" {
				code = "premarket"
			}
			axis := venue
			if market == "us" {
				axis = code
				if code == "daytime" && a > 0 {
					start, end = start.AddDate(0, 0, -1), end.AddDate(0, 0, -1)
				}
			}
			trade := market == "us"
			if market == "kr" {
				switch code {
				case "regular", "pre", "main", "after_execution", "post_offhours_close", "post_offhours_single", "pre_offhours_close", "krx_aftermarket":
					trade = true
				}
			}
			if trade {
				execution = append(execution, lastKnownSessionWindow{axis, start, end})
			}
			target := market == "us" || venue == "krx" && (code == "regular" || code == "closing_auction") || venue == "nxt" && (code == "pre" || code == "main" || code == "after_execution")
			if !target {
				continue
			}
			if market == "us" {
				found := false
				for i := range bounds {
					if bounds[i].axis == axis {
						if start.Before(bounds[i].start) {
							bounds[i].start = start
						}
						if end.After(bounds[i].end) {
							bounds[i].end = end
						}
						found = true
						break
					}
				}
				if !found {
					bounds = append(bounds, lastKnownSessionWindow{axis, start, end})
				}
			} else if venue == "nxt" {
				bounds = append(bounds, lastKnownSessionWindow{venue, start, end})
			} else {
				if first.IsZero() || start.Before(first) {
					first = start
				}
				if end.After(last) {
					last = end
				}
			}
		}
		if market == "kr" && !first.IsZero() {
			bounds = append(bounds, lastKnownSessionWindow{venue, first, last})
		}
	}
	return bounds, execution
}

func lastKnownClosedWindow(ctx context.Context, d *Deps, market, axis, oldest string, now time.Time) (time.Time, time.Time, bool) {
	zone := kstZone
	if market == "us" {
		zone = ussession.Location()
	}
	day := now.In(zone)
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, zone)
	lower, err := time.ParseInLocation("2006-01-02", oldest, zone)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	var end time.Time
	for date := day; !date.Before(lower) && ctx.Err() == nil; date = date.AddDate(0, 0, -1) {
		bounds, _ := lastKnownSessionWindows(d, market, date.Format("2006-01-02"))
		for _, w := range bounds {
			if w.axis == axis && !w.end.After(now) && (end.IsZero() || w.end.After(end)) {
				end = w.end
			}
		}
		if !end.IsZero() {
			break
		}
	}
	if end.IsZero() {
		return end, end, false
	}
	var cutoff time.Time
	for date := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, zone); !date.After(day.AddDate(0, 0, 1)) && ctx.Err() == nil; date = date.AddDate(0, 0, 1) {
		_, windows := lastKnownSessionWindows(d, market, date.Format("2006-01-02"))
		for _, w := range windows {
			if !end.Before(w.start) && end.Before(w.end) {
				cutoff = end
				continue
			}
			if !w.start.Before(end) && (cutoff.IsZero() || w.start.Before(cutoff)) {
				cutoff = w.start
			}
		}
	}
	if cutoff.IsZero() {
		cutoff = now.Add(time.Nanosecond)
	}
	return end, cutoff, ctx.Err() == nil
}

// No new threshold: the source's existing polling cadence and freshness margin
// decide whether its last observation reached the requested session end.
func lastKnownFollowedClose(q lastKnownPriceDTO, end time.Time, poll time.Duration) bool {
	zone := kstZone
	if q.Market == "us" {
		zone = ussession.Location()
	}
	if q.PriceDate < end.In(zone).Format("2006-01-02") {
		return false
	}
	stamp := lastKnownDisplayStamp(q)
	if stamp.IsZero() && q.CacheObservedAt != nil {
		stamp, _ = time.Parse(time.RFC3339Nano, *q.CacheObservedAt)
	}
	if stamp.IsZero() {
		return false
	}
	window := domesticFeedStatusFreshness
	if q.BasisStart != nil || q.Source == "daily_observation" {
		if q.PollIntervalMs > 0 {
			poll = time.Duration(q.PollIntervalMs) * time.Millisecond
		}
		window += poll
	}
	return !stamp.Before(end.Add(-window))
}

func lastKnownClosedFallback(ctx context.Context, d *Deps, market, axis, code string, selected lastKnownPriceDTO, now time.Time) (lastKnownPriceDTO, bool) {
	if selected.Price == nil || selected.QuoteAxis != axis || axis == "unified" || d == nil || d.LastKnownQuotes == nil {
		return selected, false
	}
	open, known := lastKnownAxisContinuousState(d, market, axis, now)
	if !known || open {
		return selected, false
	}
	end, cutoff, ok := lastKnownClosedWindow(ctx, d, market, axis, selected.PriceDate, now)
	if ok && lastKnownDisplayStamp(selected).IsZero() && (selected.Source == "daily_close" || selected.Source == "daily_observation") {
		for _, adjusted := range []bool{false, true} {
			rows, found := lastKnownTradedSnapshotAdjusted(ctx, d, market, axis, code, "D", "", now, adjusted)
			if found && rows.CacheObservedAt != nil {
				selected.CacheObservedAt = rows.CacheObservedAt
				break
			}
		}
	}
	if !ok || lastKnownFollowedClose(selected, end, lastKnownPollInterval(ctx)) {
		return selected, false
	}
	axes := lastKnownPriceAxes(market)
	if market == "kr" {
		axes = []string{"unified"}
	}
	records, err := lastKnownClosingRecords(ctx, d, market, code, axes, cutoff)
	var candidates []lastKnownPriceDTO
	if err == nil {
		for _, r := range records[strings.ToUpper(code)] {
			if q, valid := lastKnownRecordDTO(r); valid && q.Price != nil {
				candidates = append(candidates, q)
			}
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return lastKnownDTOAfter(candidates[i], candidates[j]) })
	historical := len(candidates) > 0
	if historical {
		selected = candidates[0]
	} else {
		latest, e := d.LastKnownQuotes.ReadMany("equity", market, []string{code}, axes, "trade")
		if e != nil {
			return selected, false
		}
		for _, r := range latest[strings.ToUpper(code)] {
			if q, valid := lastKnownRecordDTO(r); valid && q.Price != nil && (len(candidates) == 0 || lastKnownDTOAfter(q, selected)) {
				selected = q
				candidates = append(candidates, q)
			}
		}
		if len(candidates) == 0 {
			return selected, false
		}
	}
	selected.RequestedAxisIncomplete = true
	value := end.UTC().Format(time.RFC3339Nano)
	selected.RequestedAxisEnd = &value
	if historical {
		v := cutoff.UTC().Format(time.RFC3339Nano)
		selected.RequestedAxisFallbackBefore = &v
	}
	selected.QueryFailed = err != nil
	selected.StaleReason = "axis_source_stopped_before_close"
	selected.Kind = "snapshot"
	selected.DisplayOnly = true
	return selected, true
}

// One historical scan for all watchlist rows with the same session boundary.
type lastKnownClosingReadsKey struct{}
type lastKnownClosingReads struct {
	codes   []string
	records map[int64]map[string]map[string]marketdata.LastKnownRecord
	errors  map[int64]error
}

func lastKnownClosingRecords(ctx context.Context, d *Deps, market, code string, axes []string, cutoff time.Time) (map[string]map[string]marketdata.LastKnownRecord, error) {
	cache, _ := ctx.Value(lastKnownClosingReadsKey{}).(*lastKnownClosingReads)
	if cache == nil {
		return d.LastKnownQuotes.ReadManyBefore("equity", market, []string{code}, axes, "trade", cutoff)
	}
	key := cutoff.UnixNano()
	if records, ok := cache.records[key]; ok {
		return records, cache.errors[key]
	}
	records, err := d.LastKnownQuotes.ReadManyBefore("equity", market, cache.codes, axes, "trade", cutoff)
	cache.records[key], cache.errors[key] = records, err
	return records, err
}
