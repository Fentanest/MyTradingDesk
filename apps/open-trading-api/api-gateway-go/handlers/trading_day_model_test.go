package handlers

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

func krDayMap(states map[string]string) wtsCalendarSnapshot {
	out := wtsCalendarSnapshot{}
	for date, state := range states {
		out[[3]string{"kr", "krx", date}] = marketCalendarLedgerEntry{
			Market: "kr", Venue: "krx", Date: date, State: state, Basis: "confirmed",
			Proof: marketCalendarProof{ProofID: "proof-" + date},
		}
	}
	return out
}

func kstAt(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, kstZone)
}

func etAt(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, ussession.Location())
}

// The daily-close reader needs the most recent confirmed daily row. Before the
// 08:00 boundary, on weekends and on holidays that is the previous verified
// open day — this is separate from the live snapshot gate.
func TestConfirmedKRTradingDayForDailyClose(t *testing.T) {
	days := krDayMap(map[string]string{
		"20260803": calendarConfirmedOpen,   // Mon
		"20260804": calendarConfirmedOpen,   // Tue
		"20260807": calendarConfirmedOpen,   // Fri
		"20260808": calendarConfirmedClosed, // Sat
		"20260809": calendarConfirmedClosed, // Sun
		"20260810": calendarConfirmedOpen,   // Mon
		"20260811": calendarConfirmedClosed, // Tue holiday
		"20260812": calendarConfirmedOpen,   // Wed
	})
	cases := []struct {
		name string
		now  time.Time
		want string
		ok   bool
	}{
		{"midnight before first boundary", kstAt(2026, 8, 4, 0, 5), "2026-08-03", true},
		{"one minute before first boundary", kstAt(2026, 8, 4, 7, 59), "2026-08-03", true},
		{"first boundary uses today's daily row", kstAt(2026, 8, 4, 8, 0), "2026-08-04", true},
		{"after the closing session", kstAt(2026, 8, 4, 20, 30), "2026-08-04", true},
		{"saturday uses friday", kstAt(2026, 8, 8, 12, 0), "2026-08-07", true},
		{"monday before open uses friday", kstAt(2026, 8, 10, 0, 5), "2026-08-07", true},
		{"weekday holiday uses previous open day", kstAt(2026, 8, 11, 12, 0), "2026-08-10", true},
		{"unknown date is not guessed", kstAt(2026, 8, 6, 12, 0), "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := confirmedKRTradingDay(days, tc.now)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("confirmedKRTradingDay(%s) = %q,%v want %q,%v", tc.now, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// B4: walking backwards must stop at the first missing/unverified day instead of
// treating it as a holiday and falling through to an older close.
func TestLatestKROpenDayStopsAtUnknownInterveningDay(t *testing.T) {
	cases := []struct {
		name string
		days wtsCalendarSnapshot
		now  time.Time
		want string
		ok   bool
	}{
		{
			name: "monday unverified stops before friday",
			days: krDayMap(map[string]string{
				"20260807": calendarConfirmedOpen,
				"20260810": calendarUnverified,
				"20260811": calendarConfirmedClosed,
			}),
			now: kstAt(2026, 8, 11, 0, 5), want: "", ok: false,
		},
		{
			name: "sunday missing stops the walk",
			days: krDayMap(map[string]string{
				"20260807": calendarConfirmedOpen,
				"20260808": calendarConfirmedClosed,
				"20260810": calendarConfirmedOpen,
			}),
			now: kstAt(2026, 8, 10, 0, 5), want: "", ok: false,
		},
		{
			name: "verified closed weekend reaches thursday",
			days: krDayMap(map[string]string{
				"20260806": calendarConfirmedOpen,
				"20260807": calendarConfirmedClosed,
				"20260808": calendarConfirmedClosed,
				"20260809": calendarConfirmedClosed,
				"20260810": calendarConfirmedOpen,
			}),
			now: kstAt(2026, 8, 10, 0, 5), want: "2026-08-06", ok: true,
		},
		{
			name: "unadmitted official closed is not a verified holiday",
			days: func() wtsCalendarSnapshot {
				days := krDayMap(map[string]string{
					"20260807": calendarConfirmedOpen,
					"20260808": calendarConfirmedClosed,
					"20260810": calendarConfirmedOpen,
				})
				entry := days[[3]string{"kr", "krx", "20260809"}]
				entry.State = calendarConfirmedClosed
				entry.Source = "official:published_schedule"
				entry.Proof.Official = &officialEvidence{verified: false, Entry: officialObject{}}
				days[[3]string{"kr", "krx", "20260809"}] = entry
				return days
			}(),
			now: kstAt(2026, 8, 10, 0, 5), want: "", ok: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := confirmedKRTradingDay(tc.days, tc.now)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("confirmedKRTradingDay = %q,%v want %q,%v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

// B3: a daily seed must first be the current live session's snapshot, then match
// the engine facts' trading date. A previous-day snapshot after midnight must not
// seed the new day's bar.
func TestDomesticDailySeedRequiresCurrentSessionSnapshot(t *testing.T) {
	now := kstAt(2026, 8, 11, 0, 5)
	status := map[string]string{
		"feed_mode": "nxt", "startup_state": "streaming", "shards": "1",
		"connected_shards": "1", "subscribed": "1",
		"observed_at_unix_ms": strconv.FormatInt(now.UnixMilli(), 10),
	}
	previousDay := marketdata.Quote{
		Present: true, FeedMode: "nxt", Date: "20260810", TradeTime: "195900", TZ: "Asia/Seoul",
		RecvTs: now.Add(-time.Hour).UnixMilli(), Open: 70000, High: 72000, Low: 69000, Price: 71000, AccVolume: 100,
	}
	previousFacts := engineSeriesFacts{
		CurrentBarState: "missing_retryable", TradingDate: "2026-08-10",
		ExpectedSourceAxis: "N", LiveLegOutcome: "no_row",
	}
	if _, _, _, ok := seedDomesticDailyFromSnapshot(nil, previousDay, status, "nxt", "D", 10, previousFacts, now); ok {
		t.Fatal("previous-day snapshot seeded the new day's daily bar")
	}
	sameDay := previousDay
	sameDay.Date, sameDay.RecvTs = "20260811", now.Add(-time.Minute).UnixMilli()
	sameDayFacts := previousFacts
	sameDayFacts.TradingDate = "2026-08-11"
	if _, _, _, ok := seedDomesticDailyFromSnapshot(nil, sameDay, status, "nxt", "D", 10, sameDayFacts, now); !ok {
		t.Fatal("current-day snapshot should still seed")
	}
}

// B1: the rejected previous session value is still shown through the last-known
// path with its own date and last_observation marker.
func TestPreviousSessionValueIsLastObservation(t *testing.T) {
	now := kstAt(2026, 8, 8, 12, 0) // Saturday
	live := marketdata.Quote{
		Code: "005930", Market: "kospi", FeedMode: "krx", Present: true, Price: 70000,
		Date: "20260807", TradeTime: "153000", TZ: "Asia/Seoul",
		RecvTs: kstAt(2026, 8, 7, 15, 30).UnixMilli(),
	}
	d := &Deps{LastKnownQuotes: n14BWriteRecords(t)}
	got := selectLastKnownPrice(context.Background(), d, "kr", "krx", "005930", live, now)
	if got.Kind != "snapshot" || got.StaleReason != "last_observation" || got.Price == nil || *got.Price != 70000 ||
		got.PriceDate != "2026-08-07" || !got.DisplayOnly || got.QuoteAxis != "krx" {
		t.Fatalf("previous session must remain as a dated last observation: %+v", got)
	}
}

// B1: the trend recorder must not write a previous price into a holiday's series
// file. The live gate rejects it before appendSeriesPoint.
func TestTrendRecorderDoesNotWritePreviousPriceOnHoliday(t *testing.T) {
	at := kstAt(2026, 8, 11, 10, 0) // Tue holiday
	previous := marketdata.Quote{
		Present: true, TZ: "Asia/Seoul", Date: "20260810", TradeTime: "153000",
		Price: 70000, RecvTs: kstAt(2026, 8, 10, 15, 30).UnixMilli(),
	}
	r := &MarketTrendRecorder{root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{}, cache: map[string]marketTrendSeriesFile{}}
	batchCache := map[string]trendBatchResult{
		"domestic|005930": {quotes: map[string]marketdata.Quote{"005930": previous}},
	}
	entries := map[string]trendSeriesEntry{"005930": {symbol: "A005930"}}
	if err := r.recordTrendBatch(at, "u", "prod", "domestic", "regular", "domestic|005930",
		[]string{"005930"}, entries, []trendRecordTarget{{session: "regular", date: "2026-08-11"}}, "", nil, batchCache); err != nil {
		t.Fatal(err)
	}
	if reason := r.trendSkipReason(trendSkipKey("u", "prod", "domestic", "regular", "A005930")); reason != "bus_quote_not_from_trading_day" {
		t.Fatalf("skip reason = %q", reason)
	}
	if _, ok := r.loadSeriesFile("u", "prod", "domestic", "regular", "", "A005930", "2026-08-11"); ok {
		t.Fatal("holiday series file was written with a previous-day price")
	}
}

// B2: the model is chosen by the snapshot's own zone, not the request's market
// string. A market-less US quote must still use the ET session day.
func TestMarketlessUSSnapshotUsesItsOwnZone(t *testing.T) {
	now := etAt(2026, 8, 8, 12, 0)
	// A fresh recv_ts makes this a real discriminator: a wrong KR model would fall
	// to the 12-hour recv_ts fallback and pass, while the US model rejects Friday.
	friday := marketdata.Quote{
		Present: true, TZ: ussession.ZoneName, Date: "20260807", TradeTime: "195900",
		RecvTs: now.Add(-6 * time.Hour).UnixMilli(),
	}
	if friday.FromTradingDay(now) {
		t.Fatal("market-less US friday snapshot passed on saturday")
	}
}
