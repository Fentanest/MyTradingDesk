package handlers

import (
	"context"
	"encoding/json"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDailySessionStartRealMSFT(t *testing.T) {
	raw, e := os.ReadFile("testdata/preopen-axis-1732/msft-regular-d.json")
	if e != nil {
		t.Fatal(e)
	}
	var saved struct {
		Key  chartCacheKey     `json:"key"`
		Bars []json.RawMessage `json:"bars"`
	}
	if e = json.Unmarshal(raw, &saved); e != nil {
		t.Fatal(e)
	}
	data := preopenSources{rows: map[string][]chartCacheBar{}, observed: map[string]string{}}
	meta, e := os.ReadFile("testdata/preopen-axis-1732/manifest.json")
	if e != nil {
		t.Fatal(e)
	}
	var manifest struct{ Mtime string }
	if e = json.Unmarshal(meta, &manifest); e != nil {
		t.Fatal(e)
	}
	data.observed[preopenKey(saved.Key)] = manifest.Mtime
	for _, rawBar := range saved.Bars {
		var b chartCacheBar
		if e = json.Unmarshal(rawBar, &b.Candle); e != nil {
			t.Fatal(e)
		}
		data.rows[preopenKey(saved.Key)] = append(data.rows[preopenKey(saved.Key)], b)
	}
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	defer core.Close()
	d := preopenDeps(t, "us", core.URL)
	_ = os.WriteFile(filepath.Join(d.DataRoot, "shared/catalog/us/symbols.json"), []byte(`[{"symbol":"MSFT","exchange":"NAS"}]`), 0640)
	d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"regular": "KnownOpen"}}
	raw, e = os.ReadFile("testdata/preopen-axis-1732/msft-regular-native.json")
	if e != nil {
		t.Fatal(e)
	}
	var native marketdata.LastKnownRecord
	if e = json.Unmarshal(raw, &native); e != nil {
		t.Fatal(e)
	}
	d.LastKnownQuotes = n14BWriteRecords(t, native)
	now, _ := time.Parse(time.RFC3339, "2026-11-12T08:32:35Z")
	q := selectLastKnownPrice(context.Background(), d, "us", "regular", "MSFT", marketdata.Quote{}, now)
	if q.Price == nil || *q.Price != 521.125 || q.PriceDate != "2026-11-11" || q.QuoteAxis != "regular" || q.RequestedAxisStart == nil || *q.RequestedAxisStart != "2026-11-12T14:30:00Z" {
		t.Fatalf("pre-open provider rollover won: %+v", q)
	}
}
func TestDailySessionStartPositiveVolumeTimeMatrix(t *testing.T) {
	data := preopenData()
	for key, rows := range data.rows {
		if len(rows) == 3 && rows[2].Candle.Volume == 0 {
			rows[2].Candle.Volume = 5553
			rows[2].Candle.Close = 999
			data.rows[key] = rows
		}
	}
	for _, tc := range []struct{ market, axis, code, at, wantDate string }{
		{"kr", "krx", "000660", "2026-11-12T08:30:00+09:00", "2026-11-11"},
		{"kr", "krx", "000660", "2026-11-12T08:59:59+09:00", "2026-11-11"},
		{"kr", "krx", "000660", "2026-11-12T09:00:00+09:00", "2026-11-12"},
		{"kr", "krx", "000660", "2026-11-12T11:00:00+09:00", "2026-11-12"},
		{"kr", "krx", "000660", "2026-11-12T15:30:11+09:00", "2026-11-12"},
		{"kr", "krx", "000660", "2026-11-12T17:32:35+09:00", "2026-11-12"},
		{"kr", "krx", "000660", "2026-11-13T00:01:00+09:00", "2026-11-12"},
		{"us", "regular", "AAPL", "2026-11-12T03:32:35-05:00", "2026-11-11"},
		{"us", "regular", "AAPL", "2026-11-12T09:29:59-05:00", "2026-11-11"},
		{"us", "regular", "AAPL", "2026-11-12T09:30:00-05:00", "2026-11-12"},
		{"us", "regular", "AAPL", "2026-11-12T11:00:00-05:00", "2026-11-12"},
		{"us", "regular", "AAPL", "2026-11-12T16:00:01-05:00", "2026-11-12"},
		{"us", "regular", "AAPL", "2026-11-12T18:00:00-05:00", "2026-11-12"},
		{"us", "regular", "AAPL", "2026-11-13T00:01:00-05:00", "2026-11-12"},
	} {
		t.Run(tc.market+tc.at, func(t *testing.T) {
			now, _ := time.Parse(time.RFC3339, tc.at)
			caseData := data
			caseData.observed = map[string]string{}
			// The date-admission cases carry a real observation clock. Post-close KR
			// cases use the regular closing observation, rather than an unrelated later session.
			observed := now
			if tc.market == "kr" {
				closing, _ := time.Parse(time.RFC3339, "2026-11-12T06:30:11Z")
				if now.After(closing) {
					observed = closing
				}
			}
			for _, adjusted := range []bool{false, true} {
				caseData.observed[preopenKey(chartCacheKey{Market: tc.market, Axis: map[string]string{"kr": "J", "us": "NAS"}[tc.market], Session: map[string]string{"kr": "J", "us": "regular"}[tc.market], Timeframe: "D", Adjusted: adjusted})] = observed.UTC().Format(time.RFC3339Nano)
			}
			core := httptest.NewServer(http.HandlerFunc(caseData.serve))
			defer core.Close()
			d := preopenDeps(t, tc.market, core.URL)
			d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen", "regular": "KnownOpen"}}
			for _, kind := range []string{"retained", "canonical"} {
				var q lastKnownPriceDTO
				var ok bool
				if kind == "retained" {
					q, ok = lastKnownTradedDaily(context.Background(), d, tc.market, tc.axis, tc.code, now)
				} else {
					q, ok, _ = lastKnownDailyCloseDTOContext(context.Background(), d, tc.market, tc.axis, tc.code, "", "", now)
				}
				if !ok || q.PriceDate != tc.wantDate || q.Price == nil || (tc.wantDate == "2026-11-12" && *q.Price != 999) {
					t.Fatalf("%s session date gate: %+v %v", kind, q, ok)
				}
			}
		})
	}
}
