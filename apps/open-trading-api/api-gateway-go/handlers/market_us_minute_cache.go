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

// normalizeUSMinuteSessionToken: 미장 분봉 세션 토큰을 K2-5 시간순 축으로 접는다.
//
// K2-5(2026-12-02 D14-c) 이후 분봉은 프리·정규·애프터를 장 구분 없이 한 줄로
// 보여주고 주간거래(daytime)만 별도 표시한다. 그래서 폐지된 단일 세션 토큰
// (`pre`/`premarket`/`regular`/`after`/`aftermarket`)은 조회·피드 필터·보정 조회
// 어디서든 `"all"` 과 같은 결과여야 하고, 캐시 키도 `"all"` 하나를 공유해야 한다.
//
// 해석기는 계약본 `ussession.Parse` 하나만 쓴다. 빈 값·`all`·미상·`closed` 는
// 단일 세션 축이 없으므로 false 를 돌려주고, 호출부가 기존 폴백(빈 세션은 응답
// `session` 을 `""` 로 유지 — N-f)을 정한다.
func normalizeUSMinuteSessionToken(raw string) (string, bool) {
	code, ok := ussession.Parse(raw)
	if !ok {
		return "", false
	}
	switch code {
	case ussession.Premarket, ussession.Regular, ussession.After:
		return "all", true
	case ussession.Daytime:
		return string(code), true
	}
	return "", false
}

// Cache dates are trading dates; the public API still filters ET calendar dates.
// Calendar admission does not bound the requested source range.
func usMinuteCacheWindow(selected, from, to, daysRaw string, now time.Time) (time.Time, time.Time, error) {
	// 폐지된 단일 세션 토큰이 직접 들어와도 캐시 창·키는 시간순 축과 같아야 한다.
	if token, ok := normalizeUSMinuteSessionToken(selected); ok {
		selected = token
	}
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
		start = usMinuteLookbackStart(anchor, lookback)
	}
	return start, end, nil
}

// usMinuteLookbackStart: lookback 은 **거래일 수**다(2048봉 / 세션 분). 주말은
// 봉이 없으므로 달력일로 되짚으면 최근 거래일이 창 밖으로 밀려난다 — 일요일
// days=1 요청이 금요일 봉을 잃던 실측(P3K2 회귀). 주말을 건너뛰고 거래일만 센다.
// 휴장일은 달력이 없어 알 수 없지만 하루 손실은 상한(2048봉) 안이다.
func usMinuteLookbackStart(anchor time.Time, lookback int) time.Time {
	if lookback <= 1 {
		return anchor
	}
	start := anchor
	counted := 0
	if wd := start.Weekday(); wd != time.Saturday && wd != time.Sunday {
		counted++
	}
	for counted < lookback {
		start = start.AddDate(0, 0, -1)
		if wd := start.Weekday(); wd != time.Saturday && wd != time.Sunday {
			counted++
		}
	}
	return start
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
	selected := "all"
	if token, ok := normalizeUSMinuteSessionToken(session); ok {
		selected = token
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
