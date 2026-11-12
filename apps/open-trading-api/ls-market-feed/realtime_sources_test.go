package main

import (
	"context"
	"encoding/json"
	"errors"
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
	client, peer := observationPair(t)
	if _, err := shard.sendRegistration(context.Background(), client, 1, nil, Sub{TrCd: "GSH", TrKey: aapl.RealtimeKey}); err != nil {
		t.Fatal(err)
	}
	_, wire, err := peer.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var registration struct {
		Body struct {
			TR  string `json:"tr_cd"`
			Key string `json:"tr_key"`
		} `json:"body"`
	}
	if err = json.Unmarshal(wire, &registration); err != nil {
		t.Fatal(err)
	}
	if registration.Body.TR != "GSH" || registration.Body.Key != "82AAPL            " || len(registration.Body.Key) != 18 {
		t.Fatalf("wrong Nasdaq wire key %q", registration.Body.Key)
	}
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

func TestOrderbookFrameDispositionsSeparateDiagnosticAndActualDiscard(t *testing.T) {
	bus, hook := observationTestBus(t, nil)
	nas, nys := usSymbol("NAS", "AAPL"), usSymbol("NYS", "GE")
	shard := NewShard(0, Config{FeedMode: "unified"}, "fixture-token", []Symbol{nas, nys}, bus, nil, false)
	send := func(symbol Symbol, invalid, fail bool) {
		frame := observationFixture(t, "GSH")
		frame.Response.Header["tr_key"] = symbol.RealtimeKey
		frame.Response.Body["symbol"] = symbol.Shcode
		if invalid {
			frame.Response.Body["offerrem1"] = "bad"
		}
		hook.mu.Lock()
		hook.pipelineErr = nil
		if fail {
			hook.pipelineErr = errors.New("fixture publish failure")
		}
		hook.mu.Unlock()
		if err := shard.handleFrame(context.Background(), 1, nil, "GSH", frame.Response.Header, frame.Response.Body, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	send(nas, false, false)
	send(nys, false, false)
	send(nas, true, false)
	send(nas, false, true)
	_ = shard.handleFrame(context.Background(), 1, nil, "GSH", map[string]any{"tr_key": nys.RealtimeKey}, map[string]any{"symbol": "MISSING"}, time.Now())
	_ = shard.handleFrame(context.Background(), 1, nil, "GSH", nil, map[string]any{"offerho1": 1}, time.Now())
	_ = shard.handleFrame(context.Background(), 1, nil, "GSH", map[string]any{"tr_key": nas.RealtimeKey, "rsp_cd": "10003"}, nil, time.Now())
	stats := orderbookFrameStats([]*Shard{shard})
	a, b, u := stats["GSH:us-nasdaq"], stats["GSH:us-nyse"], stats["GSH:unknown"]
	if a["received"] != 3 || a["published"] != 2 || a["observation_payload_invalid"] != 1 || a["publish_failed"] != 1 || a["registration_rejected"] != 1 {
		t.Fatalf("NASDAQ counters=%v", a)
	}
	if b["received"] != 2 || b["published"] != 1 || b["discard_not_carried"] != 1 || u["discard_missing_code"] != 1 {
		t.Fatalf("discard counters=%v", stats)
	}
	feed := newFeed(Config{}, bus, kstZone)
	shards := []*Shard{shard}
	feed.shards.Store(&shards)
	payload, _ := feed.healthPayload()
	wire, err := json.Marshal(payload["orderbook_frames"])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), `"GSH:us-nasdaq"`) {
		t.Fatalf("health not wired: %s", wire)
	}
	if shard.publishErrs.Load() != 1 {
		t.Fatalf("existing publish errors=%d", shard.publishErrs.Load())
	}
}
