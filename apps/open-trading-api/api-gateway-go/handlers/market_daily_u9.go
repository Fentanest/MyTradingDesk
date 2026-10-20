// U9 is a display object only. Official J cache bars remain unchanged.
package handlers

import (
	"math"
	"time"
)

type dailyU9 struct {
	RegularClose  float64  `json:"regular_close"`
	RegularVolume *float64 `json:"regular_volume"`
	AfterHigh     *float64 `json:"after_high"`
	AfterLow      *float64 `json:"after_low"`
	AfterClose    *float64 `json:"after_close"`
	Reason        string   `json:"reason"`
	QuotedAt      *string  `json:"quoted_at"`
	DisplayOnly   bool     `json:"display_only"`
}

// 30m cache bars are complete aggregates of KIS 1m, and 16:00/20:00
// are exact grid boundaries. Only the after window contributes; never add V.
func dailyU9FromMinutes(b dailyLiveCandle, r chartCacheResponse, fetchError string) *dailyU9 {
	out := &dailyU9{RegularClose: b.C, Reason: fetchError, DisplayOnly: true}
	if out.Reason == "" {
		out.Reason = chartCacheNote(r)
	}
	if out.Reason != "" {
		out.Reason = "조회 실패"
		return out
	}
	day, err := time.ParseInLocation("20060102", b.Date, kstZone)
	if err != nil {
		out.Reason = "애프터 거래일 확인 실패"
		return out
	}
	start := day.Add(16 * time.Hour).Unix()
	end := day.Add(20 * time.Hour).Unix()
	asof, err := time.Parse(time.RFC3339, r.AsOf)
	if err != nil {
		out.Reason = "애프터 조회 시각 확인 실패"
		return out
	}
	h, l, c, v := b.H, b.L, b.C, 0.0
	count := 0
	var last int64
	for _, bar := range r.Bars {
		m := bar.Candle
		if m.Ts < start || m.Ts >= end || m.Ts > asof.Unix() {
			continue
		}
		h = math.Max(h, m.High)
		l = math.Min(l, m.Low)
		c = m.Close
		v += m.Volume
		count++
		last = m.Ts
	}
	// A healthy cache proves its selected window; missing after rows during
	// elapsed trading time must still not be interpreted as zero volume.
	if count == 0 {
		out.Reason = "데이터 없음"
		return out
	}
	if v > b.V {
		out.Reason = "조회 실패"
		return out
	}
	regular := b.V - v
	out.RegularVolume = &regular
	out.AfterHigh = &h
	out.AfterLow = &l
	out.AfterClose = &c
	quoted := time.Unix(last, 0).UTC().Format(time.RFC3339)
	out.QuotedAt = &quoted
	return out
}
func applyDailyU9(d *Deps, code string, bars []dailyLiveCandle, now time.Time) {
	if len(bars) == 0 {
		return
	}
	// Historical display is evaluated through that date's completed session;
	// a forming day always uses the current request instant.
	last, err := time.ParseInLocation("20060102", bars[len(bars)-1].Date, kstZone)
	if err != nil {
		return
	}
	asof := now
	if cutoff := last.Add(20*time.Hour + 30*time.Minute); cutoff.Before(now) {
		asof = cutoff
	}
	// KRX aftermarket is a separate market from NXT. If the J cache cannot
	// supply its after minutes, leave regular volume unavailable; never use NX.
	r, fetchError := fetchChartCache(d, code, "krx", "30m", bars[0].Date, bars[len(bars)-1].Date, false, asof)
	for i := range bars {
		bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], r, fetchError)
	}
}
