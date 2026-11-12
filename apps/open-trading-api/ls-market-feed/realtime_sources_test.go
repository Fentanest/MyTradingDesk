package main

import (
	"encoding/json"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Retained LS GSH example → local WebSocket → real receive/normalizer/bus.
func TestRealtimeSourcesGSHFramePublishesPrices(t *testing.T) {
	oldCalendar := usCalendar
	t.Cleanup(func() { usCalendar = oldCalendar })
	root := t.TempDir()
	raw, err := os.ReadFile("../contracts/fixtures/wts-calendar/parity.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err = json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	entries := doc["entries"].([]any)
	// receive() takes the real receive clock; make its synthetic calendar explicit.
	for _, at := range []time.Time{time.Now().Add(-24 * time.Hour), time.Now(), time.Now().Add(24 * time.Hour), time.Date(2026, 11, 12, 12, 0, 0, 0, nyLoc)} {
		entries = append(entries, map[string]any{"status": "open", "entry": map[string]any{"market": "us", "venue": "regular", "date": at.In(nyLoc).Format("20060102"), "state": "rule_projected_open", "basis": "rule_projected", "source": "wts:official-calendar", "proof": map[string]any{"proof_id": "synthetic-realtime-sources"}}})
	}
	byDate := map[string]any{}
	for _, entry := range entries {
		row := entry.(map[string]any)
		e := row["entry"].(map[string]any)
		key := e["market"].(string) + ":" + e["venue"].(string) + ":" + e["date"].(string)
		byDate[key] = row
	}
	entries = nil
	for _, entry := range byDate {
		entries = append(entries, entry)
	}
	doc["entries"] = entries
	raw, err = json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(root, "shared"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "shared/wts-calendar.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	usCalendar = handlers.NewWTSCalendar(root)
	bus, hook := observationTestBus(t, nil)
	aapl := usSymbol("NAS", "AAPL")
	shard := NewShard(0, Config{Subscribe: []string{"quote"}, FeedMode: "unified"}, "fixture-token", []Symbol{aapl}, bus, nil, false)
	frame := observationFixture(t, "GSH")
	frame.Response.Header["tr_key"] = aapl.RealtimeKey
	frame.Response.Body["symbol"] = "AAPL"
	frame.Response.Body["loctime"] = "100001"
	frame.Response.Body["offerho1"] = 251.0
	observationDeliver(t, shard, 1, frame.Response)
	if len(hook.published) != 1 {
		t.Fatalf("publications=%v", hook.published)
	}
	parts := strings.SplitN(hook.published[0], "|", 2)
	if parts[0] != "md:obtick:AAPL" {
		t.Fatal(parts[0])
	}
	var snap map[string]string
	if err := json.Unmarshal([]byte(parts[1]), &snap); err != nil {
		t.Fatal(err)
	}
	if snap["session_code"] != "regular" || snap["hotime"] != "100001" || !strings.HasPrefix(snap["ask_prices"], "[251,") {
		t.Fatalf("wrong GSH fields: %v", snap)
	}
	// Session classification uses the source local clock with the same date authority,
	// rather than relabelling one session's book as another one.
	for _, row := range []struct{ clock, session string }{{"020001", "daytime"}, {"080001", "premarket"}, {"100001", "regular"}, {"170001", "after"}} {
		frame.Response.Body["loctime"] = row.clock
		now := time.Date(2026, 11, 12, 12, 0, 0, 0, nyLoc)
		got := normalizeQuoteAt("AAPL", "us-nasdaq", frame.Response.Body, "unified", now)
		if got["session_code"] != row.session {
			t.Fatalf("clock=%s session=%s", row.clock, got["session_code"])
		}
	}
}
