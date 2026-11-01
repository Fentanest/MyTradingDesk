package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func f1Bar(at time.Time, price float64) chartCacheBar {
	b := p3cBar(at.Unix(), 1, "Closed")
	b.Candle.Open, b.Candle.High, b.Candle.Low, b.Candle.Close = price, price, price, price
	b.Settlement = at.Unix()
	return b
}

func TestSWP12F1RegularCloseAndTradeTime(t *testing.T) {
	day := time.Date(2026, 10, 20, 0, 0, 0, 0, kstZone)
	regular := f1Bar(day.Add(15*time.Hour+30*time.Minute), 1155000)
	after := f1Bar(day.Add(19*time.Hour+30*time.Minute), 1125000)
	actual := "2026-10-20T10:59:00Z"
	after.QuotedAt = &actual
	r := chartCacheResponse{Key: chartCacheKey{Axis: "J", Timeframe: "30m"}, Health: "healthy", Verified: true, AsOf: day.Add(23 * time.Hour).UTC().Format(time.RFC3339), Bars: []chartCacheBar{regular, after}}
	daily := dailyLiveCandle{Date: "20261020", C: 1125000, H: 1206000, L: 1123000, V: 100}
	got := dailyU9FromMinutes(daily, r, "")
	if got.RegularClose == nil || *got.RegularClose != 1155000 || got.AfterClose == nil || *got.AfterClose != 1125000 || got.QuotedAt == nil || *got.QuotedAt != actual || daily.C != 1125000 {
		t.Fatalf("%+v", got)
	}
	// Settled day control; same daily and regular values still have minute evidence.
	daily.C, r.Bars[0].Candle.Close = 1170000, 1170000
	if got := dailyU9FromMinutes(daily, r, ""); got.RegularClose == nil || *got.RegularClose != 1170000 {
		t.Fatal(got)
	}
	r.Bars = []chartCacheBar{after}
	r.Bars[0].QuotedAt = nil
	if got := dailyU9FromMinutes(daily, r, ""); got.RegularClose != nil || got.QuotedAt != nil || got.AfterClose == nil {
		t.Fatal("absent evidence fabricated", got)
	}
}

func TestSWP12F1DailyCloseAxesAndBoundaries(t *testing.T) {
	day := time.Date(2026, 10, 20, 0, 0, 0, 0, kstZone)
	missing := false
	minuteCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		bars := []chartCacheBar{f1Bar(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC), 1125000)}
		if in.Key.Timeframe == "30m" {
			minuteCalls++
			if in.Key.Axis != "J" {
				t.Error("wrong minute axis", in.Key)
			}
			bars = []chartCacheBar{f1Bar(day.Add(15*time.Hour+30*time.Minute), 1155000)}
			if missing {
				bars = []chartCacheBar{}
			}
		}
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: bars})
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}}}
	for _, minutes := range []int{600, 931, 1080, 1230, 1450, 1860} {
		for _, axis := range []string{"krx", "nxt", "unified"} {
			now := day.Add(time.Duration(minutes) * time.Minute)
			eligible, required, known := lastKnownDailyClosePolicy(deps, "kr", axis, now)
			want := minutes >= 1200 || axis == "krx" && minutes >= 930
			if !known || eligible != want {
				t.Fatalf("%s %d eligible=%v", axis, minutes, eligible)
			}
			if !eligible {
				continue
			}
			got, ok, reason := lastKnownDailyCloseDTO(deps, "kr", axis, "009150", "", required, now)
			price := 1125000.0
			if !ok || reason != "" || got.Price == nil || *got.Price != price || got.ObservedAt != nil {
				t.Fatalf("%s %d %+v %s", axis, minutes, got, reason)
			}
			if axis == "krx" && (got.QuotedAt != nil || got.Source != "daily_close" || got.StaleReason != "official_daily_close" || got.DailyCloseReason != "") {
				t.Fatal(got)
			}
		}
	}
	if minuteCalls != 0 {
		t.Fatal("bootstrap fetched minute evidence", minuteCalls)
	}
	// The excluded portfolio assembly still uses its existing different 15:30 price.
	legacy, ok, reason := cachedLastKnownDailyCloseDTO(context.Background(), deps, nil, "kr", "krx", "009150", "", "", day.Add(23*time.Hour))
	if !ok || reason != "" || legacy.Price == nil || *legacy.Price != 1155000 || legacy.QuotedAt == nil || *legacy.QuotedAt != "2026-10-20T06:30:00Z" || minuteCalls != 1 {
		t.Fatal("shared assembly changed", legacy, reason, minuteCalls)
	}
	missing = true
	if got, ok, reason := lastKnownDailyCloseDTO(deps, "kr", "krx", "009150", "", "", day.Add(23*time.Hour)); !ok || got.Price == nil || *got.Price != 1125000 || got.Source != "daily_close" || reason != "" || got.DailyCloseReason != "" || minuteCalls != 1 {
		t.Fatal("official bootstrap close must not depend on minute evidence", got, reason)
	}
}

func TestSWP12F1StoreFailureWithAndWithoutRecord(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "journal.jsonl")
	deps := &Deps{LastKnownQuotes: marketdata.NewLastKnownReader(root)}
	app := fiber.New()
	app.Get("/prices", marketRedisPrices(deps))
	app.Get("/price/:code", marketQuotePriceLSFirst(deps))
	record := n14BRecord("kr", "009150", "krx", "2026-10-20", "2026-10-20T10:59:00Z", 1125000)
	raw, _ := json.Marshal(record)
	for _, step := range []struct {
		wire    []byte
		status  int
		present bool
	}{{[]byte("broken\n"), 502, false}, {append(raw, '\n'), 200, true}, {[]byte("broken again\n"), 200, true}} {
		if err := os.WriteFile(file, step.wire, 0600); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/prices?codes=009150", "/price/009150?unused=1"} {
			resp, err := app.Test(httptest.NewRequest("GET", path+"&market=J&include_stale=true", nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			var out map[string]any
			json.NewDecoder(resp.Body).Decode(&out)
			resp.Body.Close()
			row := out["data"]
			if row == nil {
				row = out["quotes"].([]any)[0]
			}
			if resp.StatusCode != step.status || (row.(map[string]any)["price"] != nil) != step.present {
				t.Fatal(resp.StatusCode, out)
			}
		}
	}
}

func TestSWP12F1OrderbookFreshnessAndRestoredProvenance(t *testing.T) {
	now := time.Date(2026, 10, 20, 19, 59, 0, 0, kstZone)
	record := swp12BookRecord()
	deps := &Deps{OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
	live := marketdata.ParseOrderbook("009150", record.Payload)
	live.RecvTs = now.UnixMilli()
	fresh := selectLastKnownBook(deps, "kr", "krx", "009150", live)
	if fresh.Kind != "live_tick" || fresh.Source != "ls-redis" || fresh.StaleReason != "" || !fresh.DisplayOnly {
		t.Fatal(fresh)
	}
	now = now.Add(21 * time.Second)
	old := selectLastKnownBook(deps, "kr", "krx", "009150", live)
	if old.Kind != "snapshot" || old.StaleReason != "last_observation" {
		t.Fatal(old)
	}
	deps.LastKnownQuotes = n14BWriteRecords(t, record)
	now = now.Add(5 * time.Hour)
	restored := selectLastKnownBook(deps, "kr", "krx", "009150", marketdata.Orderbook{})
	if !restored.Present || restored.Kind != "snapshot" || restored.Source != "feed_snapshot" || restored.PriceDate != record.PriceDate || restored.QuotedAt == nil || *restored.QuotedAt != *record.QuotedAt || restored.ObservedAt == nil || *restored.ObservedAt != record.ObservedAt || restored.DurableAt == nil || *restored.DurableAt != record.DurableAt {
		t.Fatal(restored)
	}
	if wrong := selectLastKnownBook(deps, "kr", "nxt", "009150", marketdata.Orderbook{}); wrong.Present {
		t.Fatal(wrong)
	}
}

func TestSWP12F1TodayClockFailureAndPublicMessage(t *testing.T) {
	at := time.Date(2026, 10, 21, 0, 10, 0, 0, kstZone)
	failure := false
	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldLog)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failure {
			http.Error(w, "internal upstream reason", 503)
			return
		}
		var in struct {
			Key      chartCacheKey
			AsOf     string `json:"as_of"`
			From, To string
		}
		json.NewDecoder(r.Body).Decode(&in)
		if in.AsOf != at.UTC().Format(time.RFC3339) || in.From != "2026-10-21" || in.To != "2026-10-21" {
			t.Errorf("clock %+v", in)
		}
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{}})
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, OrderAuthority: &OrderAuthority{Now: func() time.Time { return at }}}
	app := fiber.New()
	app.Get("/minute/:code", marketMinuteCandles(deps))
	for _, failed := range []bool{false, true} {
		failure = failed
		resp, err := app.Test(httptest.NewRequest("GET", "/minute/009150?market=J&period=3m&window=today", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		status := 200
		if failed {
			status = 502
		}
		if resp.StatusCode != status || out["trading_date"] != "2026-10-21" {
			t.Fatal(resp.StatusCode, out)
		}
		if failed && (out["error"] != "조회 실패" || out["empty_reason"] != "조회 실패" || !strings.Contains(logs.String(), "HTTP 503")) {
			t.Fatal(out, logs.String())
		}
	}
	// Ordinary absence is not promoted to a transport failure.
	got := selectLastKnownPrice(context.Background(), &Deps{LastKnownQuotes: n14BWriteRecords(t)}, "kr", "krx", "009150", marketdata.Quote{}, at)
	if got.Price != nil || got.StaleReason != "last_known_absent" {
		t.Fatal(got)
	}
}
