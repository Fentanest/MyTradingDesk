package handlers

// SPLIT-P3K2: gateway chart consumer of the core-owned §6 LS cache.
// Cache keys require an actual listing axis; an unknown exchange stays empty.
import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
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
	reader, err := NewWTSCalendar(d.DataRoot).sessionSnapshot()
	if err != nil {
		return start, end, "", fmt.Errorf("WTS 거래일 달력 미확보")
	}
	count, slots := 0, 0
	truncated := false
	var oldest, newest time.Time
	for day := end; from == "" || !day.Before(start); day = day.AddDate(0, 0, -1) {
		entry, e := reader.MarketLiveEntry("us", "regular", day.Format("20060102"))
		if e != nil {
			return start, end, "", fmt.Errorf("WTS 거래일 달력 미확보: %s", day.Format("2006-01-02"))
		}
		if entry.State != calendarConfirmedOpen && entry.State != calendarRuleOpen {
			continue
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
		if daySlots == 0 || opening.After(now) {
			continue
		}
		if slots+daySlots > 2048 {
			truncated = true
			break
		}
		if count == 0 {
			newest = day
		}
		oldest = day
		count++
		slots += daySlots
		if wanted > 0 && count == wanted {
			break
		}
	}
	if count == 0 {
		return start, end, "", fmt.Errorf("조회 범위에 시작된 미장 거래일 없음")
	}
	note := ""
	if truncated {
		note = fmt.Sprintf("%s: §6 키당 2,048봉 한도로 과거 범위를 잘라 최근 %d 거래일만 조회", selected, count)
	}
	return oldest, newest, note, nil
}

func readUSCacheMinuteCandles(d *Deps, symbol, exchange, session, from, to, daysRaw string, now time.Time) ([]minuteOutCandle, string, bool) {
	if d == nil || d.RustEngine == "" {
		return nil, "미장 시세 캐시 core-engine 미설정", false
	}
	axis, ok := normalizeDeskChartExchange(exchange)
	if !ok {
		return nil, "미장 시세 캐시는 실제 거래소 NAS/NYS/AMS가 필요합니다", false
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
		input := struct {
			Key     chartCacheKey `json:"key"`
			From    string        `json:"from"`
			To      string        `json:"to"`
			AsOf    string        `json:"as_of"`
			MinBars int           `json:"min_bars"`
		}{key, start.Format("2006-01-02"), end.Format("2006-01-02"), now.UTC().Format(time.RFC3339), 1}
		body, _ := json.Marshal(input)
		req, err := http.NewRequest(http.MethodPost, strings.TrimRight(d.RustEngine, "/")+"/api/history-cache", bytes.NewReader(body))
		if err != nil {
			notes = append(notes, selected+": 요청 생성 실패")
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := httpClientFactory(30 * time.Second).Do(req)
		if err != nil {
			notes = append(notes, selected+": 시세 캐시 조회 실패")
			continue
		}
		var result chartCacheResponse
		decodeErr := json.NewDecoder(resp.Body).Decode(&result)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			notes = append(notes, fmt.Sprintf("%s: 시세 캐시 HTTP %d", selected, resp.StatusCode))
			continue
		}
		if decodeErr != nil || result.Key != key || result.Source != "LS" || result.AsOf != input.AsOf || result.Bars == nil || result.Health == "" {
			notes = append(notes, selected+": 시세 캐시 응답 확인 실패")
			continue
		}
		if !result.Verified || result.Health == "query_failed" || result.Health == "unverified" {
			notes = append(notes, selected+": "+chartCacheNote(result))
			continue
		}
		bars := []minuteOutCandle{}
		previous := int64(0)
		valid := true
		for _, bar := range result.Bars {
			c := bar.Candle
			instant := time.Unix(c.Ts, 0)
			state := ussession.At(instant)
			if c.Ts <= previous || c.Ts > now.Unix() || state.TradingDate < input.From || state.TradingDate > input.To || string(state.Code) != selected || c.Low <= 0 || c.High < c.Open || c.High < c.Close || c.Low > c.Open || c.Low > c.Close || c.Volume < 0 || (bar.State != "Closed" && bar.State != "Forming") || (bar.State == "Closed" && bar.Settlement > now.Unix()) {
				valid = false
				break
			}
			previous = c.Ts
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
		if !valid {
			notes = append(notes, selected+": 시세 캐시 봉 확인 실패")
			continue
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
