// U9 is a display object only. Official J cache bars remain unchanged.
package handlers

import (
	"context"
	"math"
	"time"
)

// Optional display enrichment must not consume the official daily response's
// 30s transport budget. This also bounds waiting behind an in-flight minute read.
const dailyU9LookupBudget = time.Second

type dailyU9 struct {
	RegularClose *float64 `json:"regular_close"`
	AfterHigh    *float64 `json:"after_high"`
	AfterLow     *float64 `json:"after_low"`
	AfterClose   *float64 `json:"after_close"`
	Reason       string   `json:"reason"`
	QuotedAt     *string  `json:"quoted_at"`
	DisplayOnly  bool     `json:"display_only"`
}

// 30m cache bars are complete aggregates of KIS 1m, and 16:00/20:00
// are exact grid boundaries. Only after-window prices contribute. The daily V
// is already the whole trading day (2026-10-22) and the official KIS spec has
// no regular-only volume, so no volume is derived here.
func dailyU9FromMinutes(b dailyLiveCandle, r chartCacheResponse, fetchError string) *dailyU9 {
	out := &dailyU9{Reason: fetchError, DisplayOnly: true}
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
	out.RegularClose, _ = regularCloseFromMinutes(b.Date, r)
	start := day.Add(16 * time.Hour).Unix()
	end := day.Add(20 * time.Hour).Unix()
	asof, err := time.Parse(time.RFC3339, r.AsOf)
	if err != nil {
		out.Reason = "애프터 조회 시각 확인 실패"
		return out
	}
	h, l, c := b.H, b.L, b.C
	count := 0
	var quoted *string
	for _, bar := range r.Bars {
		m := bar.Candle
		if m.Ts < start || m.Ts >= end || m.Ts > asof.Unix() {
			continue
		}
		h = math.Max(h, m.High)
		l = math.Min(l, m.Low)
		c = m.Close
		count++
		quoted = bar.QuotedAt
	}
	// A healthy cache proves its selected window; missing after rows during
	// elapsed trading time are not evidence of an after-market price.
	if count == 0 {
		out.Reason = "데이터 없음"
		return out
	}
	out.AfterHigh = &h
	out.AfterLow = &l
	out.AfterClose = &c
	out.QuotedAt = quoted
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
	ctx, cancel := context.WithTimeout(context.Background(), dailyU9LookupBudget)
	defer cancel()
	r, fetchError := fetchChartCacheContext(ctx, d, code, "krx", "30m", bars[0].Date, bars[len(bars)-1].Date, false, asof)
	for i := range bars {
		bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], r, fetchError)
	}
}

// The cache preserves the 15:30 closing-auction label. A 15:00 aggregate,
// a 15:00 aggregate or an incomplete auction is no substitute.
func regularCloseFromMinutes(date string, r chartCacheResponse) (*float64, *string) {
	day, err := time.ParseInLocation("20060102", date, kstZone)
	asof, asofErr := time.Parse(time.RFC3339, r.AsOf)
	if err != nil || asofErr != nil || !r.Verified || r.Health != "healthy" || r.Key.Axis != "J" {
		return nil, nil
	}
	closeAt := day.Add(15*time.Hour + 30*time.Minute)
	for _, bar := range r.Bars {
		if bar.Candle.Ts == closeAt.Unix() && bar.State == "Closed" && bar.Settlement > 0 && bar.Settlement <= asof.Unix() && !closeAt.After(asof) && finiteQuoteNumber(bar.Candle.Close) && bar.Candle.Close > 0 {
			price := bar.Candle.Close
			quoted := closeAt.UTC().Format(time.RFC3339)
			return &price, &quoted
		}
	}
	return nil, nil
}
