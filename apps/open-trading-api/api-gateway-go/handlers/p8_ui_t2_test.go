package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestP8T2F1ClosedUSWithoutPreviousConfirmedCloseOmitsChange(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var input struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
			To   string        `json:"to"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" || input.Key != (chartCacheKey{"us", "NAS", "AAPL", "D", true, "regular"}) || input.To != "2026-09-20" || input.AsOf != now.Format(time.RFC3339) {
			t.Errorf("unexpected current-close request: %s %+v", r.URL.RequestURI(), input)
		}
		day := time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC)
		bar := chartCacheBar{State: "Closed", Settlement: day.Unix()}
		bar.Candle.Ts, bar.Candle.Close, bar.Candle.Volume = day.Unix(), 251, 1
		previous := bar
		previous.Candle.Ts -= 86400
		previous.Settlement -= 86400
		previous.Candle.Close = 250
		previous.State = "Forming"
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: input.Key, Source: "LS", AsOf: input.AsOf, Health: "gap", Verified: true, Bars: []chartCacheBar{previous, bar}})
	}))
	defer server.Close()
	deps := &Deps{
		RustEngine: server.URL,
		DataRoot:   writeUSMaster(t, []map[string]any{{"symbol": "AAPL", "exchange": "NAS"}}),
		OrderAuthority: &OrderAuthority{
			Calendar: n6Calendar{state: map[string]string{"regular": "KnownClosed"}},
			Now:      func() time.Time { return now },
		},
	}
	quote := n14BQuote(t, n14BRequest(t, deps, "/api/markets/realtime/prices?codes=AAPL&market=us&session=regular&include_stale=true"))
	if calls.Load() != 1 {
		t.Fatalf("previous close must not trigger another query: calls=%d", calls.Load())
	}
	if quote["kind"] != "snapshot" || quote["source"] != "daily_close" || quote["quote_axis"] != "regular" || quote["price"] != float64(251) || quote["price_date"] != "2026-09-18" || quote["stale_reason"] != "official_daily_close" || quote["quoted_at"] != nil {
		t.Fatalf("missing previous close lost the closed-market snapshot: %#v", quote)
	}
	for _, field := range []string{"change", "change_pct"} {
		if value, present := quote[field]; present {
			t.Fatalf("unconfirmed previous close produced %s=%v", field, value)
		}
	}
}

func TestP8T2PublicCalendarKeepsPrivateInputsRestricted(t *testing.T) {
	root := t.TempDir()
	calendar := NewWTSCalendar(root)
	collector := NewMarketCalendarService(&Deps{DataRoot: root})
	collector.root = filepath.Join(root, "shared/wts-calendar-inputs")
	private := filepath.Join(collector.root, "provider-cache/synthetic.json")
	if err := writeCalendarAtomic(private, map[string]string{"synthetic": "input"}); err != nil {
		t.Fatal(err)
	}
	if err := calendar.legacyPublish(collector, time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	for path, mode := range map[string]os.FileMode{calendar.path(): 0644, private: 0640} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("%s: stat=%v err=%v want=%o", path, info, err, mode)
		}
	}
	// A subsequent atomic replacement must retain the public-only mode.
	if err := calendar.legacyPublish(collector, time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(calendar.path())
	if info.Mode().Perm() != 0644 {
		t.Fatalf("replacement mode=%o", info.Mode().Perm())
	}
}
