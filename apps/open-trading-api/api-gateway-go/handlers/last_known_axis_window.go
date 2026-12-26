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
	"sync"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type lastKnownSessionWindow struct {
	axis       string
	start, end time.Time
	phase      string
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
						list = append(list, boundaryWindow{WindowCode: "pre_offhours_close", Start: clock(osText(w["start_boundary"])), End: clock(osText(w["end_boundary"]))})
					}
				}
			}
		} else {
			for _, w := range ussession.Windows {
				list = append(list, boundaryWindow{WindowCode: string(w.Code), Start: mcalClock(w.StartMin * 60), End: mcalClock(w.EndMin * 60)})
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
				execution = append(execution, lastKnownSessionWindow{axis: axis, start: start, end: end, phase: code})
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
					bounds = append(bounds, lastKnownSessionWindow{axis: axis, start: start, end: end})
				}
			} else if venue == "nxt" {
				bounds = append(bounds, lastKnownSessionWindow{axis: venue, start: start, end: end})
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
			bounds = append(bounds, lastKnownSessionWindow{axis: venue, start: first, end: last})
		}
	}

	if market == "kr" {
		merged := []lastKnownSessionWindow{}
		var nx, un lastKnownSessionWindow
		nx.axis = "nxt"
		un.axis = "unified"
		for _, w := range bounds {
			if un.start.IsZero() || w.start.Before(un.start) {
				un.start = w.start
			}
			if w.end.After(un.end) {
				un.end = w.end
			}
			if w.axis == "nxt" {
				if nx.start.IsZero() || w.start.Before(nx.start) {
					nx.start = w.start
				}
				if w.end.After(nx.end) {
					nx.end = w.end
				}
			} else {
				merged = append(merged, w)
			}
		}
		if !nx.start.IsZero() {
			merged = append(merged, nx)
		}
		if !un.start.IsZero() {
			merged = append(merged, un)
		}
		bounds = merged
	}
	return bounds, execution
}

func lastKnownClosedWindow(_ context.Context, d *Deps, market, axis, oldest string, now time.Time) (time.Time, time.Time, bool) {
	_, end, cutoff, ok := lastKnownClosedWindowBounds(d, market, axis, oldest, now)
	return end, cutoff, ok
}

// Pure owned calendar facts must remain usable after an optional query's deadline.
func lastKnownClosedWindowBounds(d *Deps, market, axis, oldest string, now time.Time) (time.Time, time.Time, time.Time, bool) {
	zone := kstZone
	if market == "us" {
		zone = ussession.Location()
	}
	day := now.In(zone)
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, zone)
	lower, err := time.ParseInLocation("2006-01-02", oldest, zone)
	if err != nil {
		return time.Time{}, time.Time{}, time.Time{}, false
	}
	var start, end time.Time
	for date := day; !date.Before(lower); date = date.AddDate(0, 0, -1) {
		bounds, _ := lastKnownSessionWindows(d, market, date.Format("2006-01-02"))
		for _, w := range bounds {
			if w.axis == axis && !w.end.After(now) && (end.IsZero() || w.end.After(end)) {
				start, end = w.start, w.end
			}
		}
		if !end.IsZero() {
			break
		}
	}
	if end.IsZero() {
		return start, end, end, false
	}
	var cutoff time.Time
	for date := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, zone); !date.After(day.AddDate(0, 0, 1)); date = date.AddDate(0, 0, 1) {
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
	return start, end, cutoff, true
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
	if q.Market == "us" && q.QuoteAxis == "regular" && q.Source == "daily_close" {
		return true
	}
	// Post-boundary provider D observations retain their own display authority
	// during confirmation retries; they do not claim a native trade timestamp.
	if q.Market == "kr" && q.dailyAfterFinality {
		return true
	}
	if q.Market == "kr" && q.QuotedAt == nil && q.BasisStart == nil {
		return false
	}
	stamp := lastKnownDisplayStamp(q)
	if q.BasisStart != nil {
		stamp, _ = time.Parse(time.RFC3339Nano, *q.BasisStart)
		if q.BasisEnd != nil && q.CacheObservedAt != nil {
			barEnd, e := time.Parse(time.RFC3339Nano, *q.BasisEnd)
			observed, oe := time.Parse(time.RFC3339Nano, *q.CacheObservedAt)
			if e == nil && oe == nil {
				stamp = barEnd
				if observed.Before(stamp) {
					stamp = observed
				}
			}
		}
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
	if axis == "unified" || d == nil || d.LastKnownQuotes == nil {
		return selected, false
	}
	scope, ok := lastKnownClosedSessionAt(d, market, axis, now)
	if !ok {
		return selected, false
	}
	ownValid := lastKnownOwnClosedValue(selected, market, axis, scope)
	if ownValid && lastKnownFollowedClose(selected, scope.end, lastKnownPollInterval(ctx)) {
		lastKnownReportAxisStop(d, market, axis, code, selected, scope.end, false)
		return selected, false
	}
	original := selected
	if original.QuoteAxis != axis {
		original = lastKnownPriceDTO{}
	}
	axes := lastKnownPriceAxes(market)
	if market == "kr" {
		axes = []string{"unified"}
	}
	records, err := lastKnownClosingRecords(ctx, d, market, code, axes, scope.cutoff)
	var candidates []lastKnownPriceDTO
	if err == nil {
		for _, record := range records[strings.ToUpper(code)] {
			q, valid := lastKnownRecordDTO(record)
			if !valid || q.Price == nil || q.QuotedAt == nil {
				continue
			}
			at, e := time.Parse(time.RFC3339Nano, *q.QuotedAt)
			if e == nil && !at.Before(scope.start) && at.Before(scope.cutoff) {
				candidates = append(candidates, q)
			}
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return lastKnownDTOAfter(candidates[i], candidates[j]) })
	if len(candidates) == 0 {
		if err != nil {
			selected.QueryFailed = true
		}
		if !ownValid {
			none := lastKnownUnavailableDTO(market, code, axis, "session_observation_unavailable")
			none.QueryFailed = selected.QueryFailed
			return none, false
		}
		return selected, false
	}
	selected = candidates[0]
	selected.RequestedAxisIncomplete = true
	end, before := scope.end.UTC().Format(time.RFC3339Nano), scope.cutoff.UTC().Format(time.RFC3339Nano)
	selected.RequestedAxisEnd = &end
	selected.RequestedAxisFallbackBefore = &before
	selected.QueryFailed = err != nil
	selected.StaleReason = "axis_source_stopped_before_close"
	selected.Kind = "snapshot"
	selected.DisplayOnly = true
	lastKnownReportAxisStop(d, market, axis, code, original, scope.end, true)
	return selected, true
}

// One historical scan for all watchlist rows with the same session boundary.
type lastKnownClosingReadsKey struct{}
type lastKnownClosingReads struct {
	mu      sync.Mutex
	codes   []string
	records map[int64]map[string]map[string]marketdata.LastKnownRecord
	errors  map[int64]error
}

func lastKnownClosingRecords(ctx context.Context, d *Deps, market, code string, axes []string, cutoff time.Time) (map[string]map[string]marketdata.LastKnownRecord, error) {
	cache, _ := ctx.Value(lastKnownClosingReadsKey{}).(*lastKnownClosingReads)
	if cache == nil {
		return d.LastKnownQuotes.ReadManyBefore("equity", market, []string{code}, axes, "trade", cutoff)
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	key := cutoff.UnixNano()
	if records, ok := cache.records[key]; ok {
		return records, cache.errors[key]
	}
	records, err := d.LastKnownQuotes.ReadManyBefore("equity", market, cache.codes, axes, "trade", cutoff)
	cache.records[key], cache.errors[key] = records, err
	return records, err
}
