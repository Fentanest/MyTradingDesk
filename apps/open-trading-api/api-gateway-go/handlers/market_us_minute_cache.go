package handlers

// SPLIT-P3K2: gateway chart consumer of the core-owned §6 LS cache.
// Cache keys require an actual listing axis; an unknown exchange stays empty.
import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

// Cache dates are trading dates; the public API still filters ET calendar dates.
// Bound each leg by the WTS date's session windows and §6 2,048-bar capacity.
func usMinuteCacheWindow(d *Deps, selected, from, to, daysRaw string, now time.Time) (time.Time, time.Time, string, error) {
	end, err := chartDate(to, now)
	if to == "" {
		end, err = time.Parse("2006-01-02", now.In(ussession.Location()).Format("2006-01-02"))
	}
	if err != nil {
		return time.Time{}, time.Time{}, "", err
	}
	start, err := chartDate(from, end)
	if err != nil || start.After(end) {
		return start, end, "", fmt.Errorf("조회 날짜 범위 오류")
	}
	minutes := 0
	for _, w := range ussession.Windows {
		if string(w.Code) == selected {
			minutes += w.EndMin - w.StartMin
		}
	}
	if minutes == 0 {
		return start, end, "", fmt.Errorf("미지원 세션")
	}
	if selected == string(ussession.Daytime) {
		end = end.AddDate(0, 0, 1)
	}
	capacityDays := 2048 / minutes
	// A short explicit range already fits even if every date is open.
	if from != "" && int(end.Sub(start).Hours()/24)+1 <= capacityDays {
		return start, end, "", nil
	}
	wanted := 0
	if from == "" && to == "" {
		if n, e := strconv.Atoi(strings.TrimSpace(daysRaw)); e == nil && n > 0 {
			wanted = n
		}
	}
	reader, err := wtsCalendarForDeps(d).sessionSnapshot()
	if err != nil {
		return start, end, "", fmt.Errorf("WTS 거래일 달력 미확보")
	}
	var lower *time.Time
	if from != "" {
		lower = &start
	}
	window, err := planChartWindow(lower, end, wanted, 2048, func(day time.Time) (int, error) {
		entry, e := reader.MarketLiveEntry("us", "regular", day.Format("20060102"))
		if e != nil {
			return 0, fmt.Errorf("WTS 거래일 달력 미확보: %s", day.Format("2006-01-02"))
		}
		if entry.State != calendarConfirmedOpen && entry.State != calendarRuleOpen {
			return 0, nil
		}
		daySlots := 0
		var opening time.Time
		addWindow := func(startSecond, endSecond, offset int) {
			openingDay := day.AddDate(0, 0, offset)
			at := time.Date(openingDay.Year(), openingDay.Month(), openingDay.Day(), startSecond/3600, startSecond/60%60, startSecond%60, 0, ussession.Location())
			if opening.IsZero() || at.Before(opening) {
				opening = at
			}
			// Reserve the whole session date, including a possible forming slot.
			daySlots += (endSecond+59)/60 - startSecond/60
		}
		if entry.BoundaryOverrides != nil {
			// Overrides replace the default windows; omitted sessions stay absent.
			for _, w := range entry.BoundaryOverrides.Windows {
				offset := 0
				if w.WindowCode != selected {
					if selected != string(ussession.Daytime) || (w.WindowCode != "daytime_current" && w.WindowCode != "daytime_previous") {
						continue
					}
					if w.WindowCode == "daytime_previous" {
						offset = -1
					}
				}
				a, _ := boundaryClock(w.Start) // Already validated by sessionSnapshot.
				b, _ := boundaryClock(w.End)
				addWindow(a, b, offset)
			}
		} else {
			for _, w := range ussession.Windows {
				if string(w.Code) != selected {
					continue
				}
				offset := 0
				if selected == string(ussession.Daytime) && w.EndMin == 24*60 {
					offset = -1
				}
				addWindow(w.StartMin*60, w.EndMin*60, offset)
			}
		}
		if opening.After(now) {
			return 0, nil
		}
		return daySlots, nil
	})
	if err != nil {
		return start, end, "", err
	}
	if window.count == 0 {
		return start, end, "", fmt.Errorf("조회 범위에 시작된 미장 거래일 없음")
	}
	note := ""
	if window.truncated {
		note = fmt.Sprintf("%s: 최근 %d거래일만 조회", selected, window.count)
	}
	return window.oldest, window.newest, note, nil
}

func readUSCacheMinuteCandles(d *Deps, symbol, exchange, session, from, to, daysRaw string, now time.Time) ([]minuteOutCandle, string, bool) {
	return readUSCacheMinuteCandlesContext(context.Background(), d, symbol, exchange, session, from, to, daysRaw, now)
}

func readUSCacheMinuteCandlesContext(ctx context.Context, d *Deps, symbol, exchange, session, from, to, daysRaw string, now time.Time) ([]minuteOutCandle, string, bool) {
	if d == nil || d.RustEngine == "" {
		return nil, "미장 분봉 미설정", false
	}
	axis, ok := normalizeDeskChartExchange(exchange)
	if !ok {
		return nil, "거래소 미지정", false
	}
	sessions := []string{session}
	if session == "" {
		sessions = []string{"daytime", "premarket", "regular", "after"}
	}
	out := []minuteOutCandle{}
	notes := []string{}
	available := false
	for _, selected := range sessions {
		start, end, windowNote, err := usMinuteCacheWindow(d, selected, from, to, daysRaw, now)
		if err != nil {
			notes = append(notes, selected+": "+err.Error())
			continue
		}
		if windowNote != "" {
			notes = append(notes, windowNote)
		}
		key := chartCacheKey{"us", axis, symbol, "1m", false, selected}
		input := planChartRequest(ctx, key, start, end, now)
		result, failure := serveChartSeries(ctx, d, input, now)
		if failure != "" {
			notes = append(notes, selected+": "+failure)
			continue
		}
		if !result.Verified || result.Health == "query_failed" || result.Health == "unverified" {
			notes = append(notes, selected+": "+chartCacheNote(result))
			continue
		}
		bars := []minuteOutCandle{}
		for _, bar := range result.Bars {
			c := bar.Candle
			state := ussession.At(time.Unix(c.Ts, 0))
			date := strings.ReplaceAll(state.ETDate, "-", "")
			if from != "" && date < strings.ReplaceAll(from, "-", "") || to != "" && date > strings.ReplaceAll(to, "-", "") {
				continue
			}
			finality := "final"
			if bar.State == "Forming" {
				finality = "forming"
			}
			bars = append(bars, minuteOutCandle{Ts: c.Ts, O: c.Open, H: c.High, L: c.Low, C: c.Close, V: c.Volume, Finality: finality, Source: "history-cache:LS"})
		}
		available = true
		if len(result.Bars) >= 2048 && windowNote == "" {
			notes = append(notes, selected+": §6 키당 2,048봉 한도 도달, 이전 이력은 잘릴 수 있습니다")
		}
		out = append(out, bars...)
		if note := chartCacheNote(result); note != "" {
			notes = append(notes, selected+": "+note)
		}
	}
	// All-session legs may interleave; aggregation needs chronological input.
	sort.Slice(out, func(i, j int) bool { return out[i].Ts < out[j].Ts })
	return out, strings.Join(notes, " / "), available
}
