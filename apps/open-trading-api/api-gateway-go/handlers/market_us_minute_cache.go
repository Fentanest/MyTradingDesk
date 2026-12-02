package handlers

// SPLIT-P3K2: gateway chart consumer of the core-owned §6 LS cache.
// Cache keys require an actual listing axis; an unknown exchange stays empty.
import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

// Cache dates are trading dates; the public API still filters ET calendar dates.
// Calendar admission does not bound the requested source range.
func usMinuteCacheWindow(selected, from, to, daysRaw string, now time.Time) (time.Time, time.Time, error) {
	end, err := chartDate(to, now)
	if to == "" {
		end, err = time.Parse("2006-01-02", now.In(ussession.Location()).Format("2006-01-02"))
	}
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	start, err := chartDate(from, end)
	if err != nil || start.After(end) {
		return start, end, fmt.Errorf("조회 날짜 범위 오류")
	}
	minutes := 0
	for _, w := range ussession.Windows {
		if string(w.Code) == selected || (selected == "all" && w.Code != ussession.Daytime) {
			minutes += w.EndMin - w.StartMin
		}
	}
	if minutes == 0 {
		return start, end, fmt.Errorf("미지원 세션")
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
	return start, end, nil
}

func readUSCacheMinuteCandles(d *Deps, symbol, exchange, session, from, to, daysRaw string, now time.Time) ([]minuteOutCandle, string, bool) {
	return readUSCacheMinuteCandlesContext(context.Background(), d, symbol, exchange, "1m", session, from, to, daysRaw, now)
}

func isUSDaytimeMinute(at time.Time) bool {
	et := at.In(ussession.Location())
	minute := et.Hour()*60 + et.Minute()
	for _, w := range ussession.Windows {
		if w.Code == ussession.Daytime && minute >= w.StartMin && minute < w.EndMin {
			return true
		}
	}
	return false
}

func readUSCacheMinuteCandlesContext(ctx context.Context, d *Deps, symbol, exchange, period, session, from, to, daysRaw string, now time.Time) ([]minuteOutCandle, string, bool) {
	if d == nil || d.RustEngine == "" {
		return nil, "미장 분봉 미설정", false
	}
	axis, ok := normalizeDeskChartExchange(exchange)
	if !ok {
		return nil, "거래소 미지정", false
	}
	if period == "" {
		period = "1m"
	}
	selected := session
	if selected == "" {
		selected = "all"
	}
	start, end, err := usMinuteCacheWindow(selected, from, to, daysRaw, now)
	if err != nil {
		return nil, err.Error(), false
	}
	key := chartCacheKey{"us", axis, symbol, period, false, selected}
	input := planChartRequest(ctx, key, start, end, now)
	result, failure := serveChartSeriesCached(ctx, d, input, now)
	if failure != "" {
		return nil, failure, false
	}

	from, to = strings.ReplaceAll(from, "-", ""), strings.ReplaceAll(to, "-", "")
	bars := make([]minuteOutCandle, 0, len(result.Bars))
	for _, bar := range result.Bars {
		c := bar.Candle
		at := time.Unix(c.Ts, 0)
		if selected == "all" && isUSDaytimeMinute(at) {
			continue
		}
		date := at.In(ussession.Location()).Format("20060102")
		if from != "" && date < from || to != "" && date > to {
			continue
		}
		finality := "final"
		if bar.State == "Forming" {
			finality = "forming"
		}
		bars = append(bars, minuteOutCandle{Ts: c.Ts, O: c.Open, H: c.High, L: c.Low, C: c.Close, V: c.Volume, Finality: finality, Source: "history-cache:LS"})
	}
	if from == "" && to == "" {
		bars = usMinuteTradingDayTail(bars, daysRaw)
	}

	notes := []string{}
	if len(result.Bars) >= 2048 {
		notes = append(notes, "최근 2,048봉을 받았습니다")
	}
	if note := chartCacheDisplayNote(result); note != "" {
		notes = append(notes, note)
	}
	return bars, strings.Join(notes, " / "), true
}
