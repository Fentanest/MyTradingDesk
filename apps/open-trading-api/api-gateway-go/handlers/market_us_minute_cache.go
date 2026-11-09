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
// Calendar admission does not bound the requested source range.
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
	// The key's existing capacity bounds the default query window. Calendar
	// admission and expected slots do not decide which provider rows may be read.
	if from == "" {
		lookback := 2048 / minutes
		if wanted, err := strconv.Atoi(strings.TrimSpace(daysRaw)); err == nil && wanted > lookback {
			lookback = wanted
		}
		opening := 0
		for _, w := range ussession.Windows {
			if w.Code == ussession.Regular {
				opening = w.StartMin
			}
		}
		anchor := chartObservedDate(now, ussession.Location(), opening)
		if to != "" {
			anchor = end
		}
		start = anchor.AddDate(0, 0, 1-lookback)
	}
	return start, end, "", nil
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
			notes = append(notes, ussession.LabelFor(ussession.Code(selected))+": "+err.Error())
			continue
		}
		if windowNote != "" {
			notes = append(notes, windowNote)
		}
		key := chartCacheKey{"us", axis, symbol, "1m", false, selected}
		input := planChartRequest(ctx, key, start, end, now)
		result, failure := serveChartSeries(ctx, d, input, now)
		if failure != "" {
			notes = append(notes, ussession.LabelFor(ussession.Code(selected))+": "+failure)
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
		if from == "" && to == "" {
			if wanted, err := strconv.Atoi(strings.TrimSpace(daysRaw)); err == nil && wanted > 0 {
				date, dates, first := "", 0, len(bars)
				for i := len(bars) - 1; i >= 0; i-- {
					day := ussession.At(time.Unix(bars[i].Ts, 0)).TradingDate
					if day != date {
						dates++
						date = day
					}
					if dates > wanted {
						break
					}
					first = i
				}
				bars = bars[first:]
			}
		}
		available = true
		if len(result.Bars) >= 2048 && windowNote == "" {
			notes = append(notes, "최근 2,048봉을 받았습니다")
		}
		out = append(out, bars...)
		if note := chartCacheDisplayNote(result); note != "" {
			notes = append(notes, ussession.LabelFor(ussession.Code(selected))+": "+note)
		}
	}
	// All-session legs may interleave; aggregation needs chronological input.
	sort.Slice(out, func(i, j int) bool { return out[i].Ts < out[j].Ts })
	return out, strings.Join(notes, " / "), available
}
