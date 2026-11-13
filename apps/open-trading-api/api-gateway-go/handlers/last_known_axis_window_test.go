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

// Public cache bytes and journal records copied from the reviewer's 17:32 capture.
// mtime is carried explicitly, so checkout time never becomes source evidence.
func closedAxisCapture(t *testing.T) (preopenSources, map[string]marketdata.LastKnownRecord) {
	t.Helper()
	root := "testdata/closed-axis-1732"
	var manifest struct {
		Files []struct{ File, Mtime string }
	}
	raw, e := os.ReadFile(filepath.Join(root, "manifest.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &manifest); e != nil {
		t.Fatal(e)
	}
	data := preopenSources{rows: map[string][]chartCacheBar{}, observed: map[string]string{}}
	for _, file := range manifest.Files {
		raw, e = os.ReadFile(filepath.Join(root, file.File))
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
		for _, rawBar := range saved.Bars {
			var b chartCacheBar
			if e = json.Unmarshal(rawBar, &b.Candle); e != nil {
				t.Fatal(e)
			}
			data.rows[preopenKey(saved.Key)] = append(data.rows[preopenKey(saved.Key)], b)
		}
		data.observed[preopenKey(saved.Key)] = file.Mtime
	}
	records := map[string]marketdata.LastKnownRecord{}
	for _, name := range []string{"before_auction", "closing", "after"} {
		raw, e = os.ReadFile(filepath.Join(root, name+".json"))
		if e != nil {
			t.Fatal(e)
		}
		var r marketdata.LastKnownRecord
		if e = json.Unmarshal(raw, &r); e != nil {
			t.Fatal(e)
		}
		records[name] = r
	}
	return data, records
}
func TestClosedAxisCaptureKeepsDelayedClosingPrint(t *testing.T) {
	data, records := closedAxisCapture(t)
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	defer core.Close()
	for _, closing := range []bool{true, false} {
		t.Run(map[bool]string{true: "actual-153011", false: "no-closing-print"}[closing], func(t *testing.T) {
			d := preopenDeps(t, "kr", core.URL)
			now, _ := time.Parse(time.RFC3339, "2026-11-12T08:32:35Z")
			d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}
			rows := []marketdata.LastKnownRecord{records["before_auction"], records["after"]}
			if closing {
				rows = append(rows, records["closing"])
			}
			// An execution exactly at the next contract boundary must be excluded as well.
			next := n14BRecord("kr", "000660", "unified", "2026-11-12", "2026-11-12T06:40:00Z", 1250000)
			rows = append(rows, next)
			d.LastKnownQuotes = n14BWriteRecords(t, rows...)
			ctx := context.WithValue(context.Background(), lastKnownPollKey{}, time.Minute)
			got := selectLastKnownPrice(ctx, d, "kr", "krx", "000660", marketdata.Quote{}, now)
			want, wantAt := 1254000.0, "2026-11-12T06:30:11Z"
			if !closing {
				want, wantAt = 1261000, "2026-11-12T06:19:59Z"
			}
			if got.Price == nil || *got.Price != want || got.QuotedAt == nil || *got.QuotedAt != wantAt || got.QuoteAxis != "unified" || !got.RequestedAxisIncomplete || got.RequestedAxisFallbackBefore == nil || *got.RequestedAxisFallbackBefore != "2026-11-12T06:40:00Z" {
				t.Fatalf("wrong closing fallback: %+v", got)
			}
		})
	}
}
func TestClosedAxisContractBoundaries(t *testing.T) {
	d := &Deps{OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen", "regular": "KnownOpen"}}}}
	for _, tc := range []struct{ market, axis, now, end, cut string }{
		{"kr", "krx", "2026-11-12T08:32:35Z", "2026-11-12T06:30:00Z", "2026-11-12T06:40:00Z"},
		{"kr", "nxt", "2026-11-12T11:01:00Z", "2026-11-12T11:00:00Z", "2026-11-12T23:00:00Z"},
		{"us", "regular", "2026-11-12T22:00:00Z", "2026-11-12T21:00:00Z", "2026-11-12T21:00:00Z"},
		{"us", "premarket", "2026-11-12T15:00:00Z", "2026-11-12T14:30:00Z", "2026-11-12T14:30:00Z"},
		{"us", "after", "2026-11-13T02:00:00Z", "2026-11-13T01:00:00Z", "2026-11-13T01:00:00Z"},
		{"us", "daytime", "2026-11-12T15:00:00Z", "2026-11-12T09:00:00Z", "2026-11-12T09:00:00Z"},
	} {
		t.Run(tc.market+"/"+tc.axis, func(t *testing.T) {
			now, _ := time.Parse(time.RFC3339, tc.now)
			end, cut, ok := lastKnownClosedWindow(context.Background(), d, tc.market, tc.axis, "2026-11-11", now)
			if !ok || end.UTC().Format(time.RFC3339Nano) != tc.end || cut.UTC().Format(time.RFC3339Nano) != tc.cut {
				t.Fatal(end, cut, ok)
			}
		})
	}
}
