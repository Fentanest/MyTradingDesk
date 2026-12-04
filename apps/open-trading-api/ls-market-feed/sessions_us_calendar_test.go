package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"
)

// Existing ordinary-day/contract tests need an explicit artifact now too.
// Keep the producer's special-day fixture verbatim. Only the ordinary dates
// used by those pre-existing tests are synthetic; there is no production fallback.
func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "p2b-f2-feed-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	raw, err := os.ReadFile("../contracts/fixtures/wts-calendar/parity.json")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var doc struct {
		SchemaVersion  int              `json:"schema_version"`
		ContractSHA256 string           `json:"contract_sha256"`
		GeneratedAt    string           `json:"generated_at"`
		Entries        []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var contract usSessionContract
	raw, err = os.ReadFile(usSessionContractPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	dates := map[string]bool{"20260115": true, "20260306": true, "20260807": true, "20261102": true}
	for _, v := range contract.Cases {
		at, err := time.Parse("2006-01-02", v.TradingDate)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		dates[at.Format("20060102")] = v.Open
	}
	for date, open := range dates {
		state, status := "rule_projected_open", "open"
		if !open {
			state, status = "rule_projected_closed", "closed"
		}
		doc.Entries = append(doc.Entries, map[string]any{"status": status, "entry": map[string]any{
			"market": "us", "venue": "regular", "date": date, "state": state, "basis": "rule_projected",
			"source": "wts:official-calendar", "proof": map[string]any{"proof_id": "synthetic-ordinary-contract-date"},
		}})
	}
	raw, err = json.Marshal(doc)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.MkdirAll(filepath.Join(root, "shared"), 0700); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(root, "shared/wts-calendar.json"), raw, 0600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	usCalendar = handlers.NewWTSCalendar(root)
	code := m.Run()
	os.RemoveAll(root)
	os.Exit(code)
}

// Astra's original two assertions, using the same producer artifact as Go/Rust.
func TestAstraF1USFeedParity(t *testing.T) {
	for _, v := range []struct{ clock, want string }{{"140000", "after"}, {"020000", "unknown"}} {
		got := usSessionFromFrame(map[string]any{"ovsdate": "20261127", "trdtm": v.clock})
		t.Logf("ET 2026-11-27 %s feed=%s expected_calendar=%s", v.clock, got.Code, v.want)
		if got.Code != v.want {
			t.Errorf("feed/calendar mismatch: got=%s want=%s", got.Code, v.want)
		}
	}
	// The repair also requires the existing reader's fail-unknown behavior.
	original := usCalendar
	t.Cleanup(func() { usCalendar = original })
	root := t.TempDir()
	usCalendar = handlers.NewWTSCalendar(root)
	body := map[string]any{"ovsdate": "20261127", "trdtm": "140000"}
	if got := usSessionFromFrame(body); got.Code != "unknown" {
		t.Fatalf("absent artifact: %+v", got)
	}
	if err := os.MkdirAll(filepath.Join(root, "shared"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "shared/wts-calendar.json")
	fixture, err := os.ReadFile("../contracts/fixtures/wts-calendar/parity.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, fixture, 0600); err != nil {
		t.Fatal(err)
	}
	if got := usSessionFromFrame(body); got.Code != "after" {
		t.Fatalf("valid replacement: %+v", got)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := usSessionFromFrame(body); got.Code != "unknown" {
		t.Fatalf("broken replacement must not return stale after: %+v", got)
	}
}

// Consume the exact schema-2 gateway archive, not an HTTP projection fixture.
func TestW1GatewayGenerationFeed(t *testing.T) {
	root := os.Getenv("W1_EXPORT_ROOT")
	if root == "" {
		t.Skip("requires the exact gateway W1 export; selected explicitly in B7 receipts")
	}
	t.Setenv("IMAGE_REVISION", "b7-feed-reader-b")
	original := usCalendar
	t.Cleanup(func() { usCalendar = original })
	usCalendar = handlers.NewWTSCalendar(root)
	for _, v := range []struct{ date, clock, want string }{
		{"20261015", "100000", "regular"},
		{"20261127", "140000", "after"},
	} {
		entry, err := usCalendar.MarketLiveEntry("us", "regular", v.date)
		if err != nil || entry.Date != v.date {
			t.Fatalf("US date: %v %+v", err, entry)
		}
		if got := usSessionFromFrame(map[string]any{"ovsdate": v.date, "trdtm": v.clock}); got.Code != v.want {
			t.Fatalf("%s %s: got %+v want %s", v.date, v.clock, got, v.want)
		}
	}
	for _, v := range []struct{ at, krxState, nxtPhase string }{
		{"2026-10-15T15:31:00+09:00", "KnownOpen", "after"},
		{"2026-01-02T10:01:00+09:00", "Unknown", "main"},
	} {
		at, err := time.Parse(time.RFC3339, v.at)
		if err != nil {
			t.Fatal(err)
		}
		p := handlers.ProjectMarketSession(usCalendar, "kr", at)
		if p.Venues["krx"].State != v.krxState || p.Venues["nxt"].Phase != v.nxtPhase {
			t.Fatalf("KR direct archive: %+v", p)
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, "shared/wts-official/official-calendar.json"))
	if err != nil {
		t.Fatal(err)
	}
	var provenance struct {
		ProducerRevision string `json:"producer_revision"`
	}
	if err := json.Unmarshal(raw, &provenance); err != nil || provenance.ProducerRevision != "b7-producer-a" {
		t.Fatalf("producer provenance: %v %+v", err, provenance)
	}
	if os.Getenv("IMAGE_REVISION") != "b7-feed-reader-b" {
		t.Fatal("reader revision overwritten")
	}
}

// Isolated P3 migration: consume the exact public producer export directly.
func TestMcalP3ProducerFeed(t *testing.T) {
	root := os.Getenv("CALIMP_P3_EXPORT")
	if root == "" {
		t.Skip("requires isolated P3 producer export")
	}
	original := usCalendar
	t.Cleanup(func() { usCalendar = original })
	usCalendar = handlers.NewWTSCalendar(root)
	raw, err := os.ReadFile(filepath.Join(root, "shared/market-calendar-import/current.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pointer struct {
		GenerationID string `json:"generation_id"`
	}
	if err := json.Unmarshal(raw, &pointer); err != nil {
		t.Fatal(err)
	}
	e, err := usCalendar.MarketLiveEntry("us", "regular", "20261005")
	if err != nil || e.Proof.Import == nil || e.Proof.Import.GenerationID != pointer.GenerationID {
		t.Fatalf("generation: %+v %v", e, err)
	}
	if got := usSessionFromFrame(map[string]any{"ovsdate": "20261005", "trdtm": "100000"}); got.Code != "regular" {
		t.Fatalf("US session: %+v", got)
	}
	at, _ := time.Parse(time.RFC3339, "2027-11-18T10:00:00+09:00")
	if p := handlers.ProjectMarketSession(usCalendar, "kr", at); p.Venues["krx"].State != "Unknown" {
		t.Fatalf("unknown: %+v", p)
	}
	t.Logf("P3 feed generation=%s", pointer.GenerationID)
}

// Exercise the feed label path with the same published calendar as the gateway.
func TestMcalUSSessionGapFeed(t *testing.T) {
	root := os.Getenv("L7_D_WTS_EXPORT")
	if root == "" {
		t.Skip("requires the gateway historical projection export")
	}
	if dir := os.Getenv("L7_D_WTS_FEED_CONTRACT_DIR"); dir != "" {
		t.Setenv("CANDLE_SLOT_CONTRACT_DIR", dir)
	}
	raw, err := os.ReadFile("../contracts/fixtures/market-calendar/session-gap-test.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Instant, Phase string }
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	original := usCalendar
	t.Cleanup(func() { usCalendar = original })
	usCalendar = handlers.NewWTSCalendar(root)
	for _, tc := range cases {
		at, err := time.Parse(time.RFC3339, tc.Instant)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := usSessionFromLocal(at.Format("20060102"), at.Format("150405"))
		if !ok || got.Code != tc.Phase {
			t.Fatalf("%s: got %+v, want %s", tc.Instant, got, tc.Phase)
		}
	}
	t.Logf("%d feed phase checks passed", len(cases))
}

// F2 consumes the producer's retained proof through the same Go reader as gateway.
func TestCalendarPastRetainedImport(t *testing.T) {
	root := os.Getenv("CALIMP_F2_EXPORT")
	if root == "" {
		t.Skip("requires F2 producer export")
	}
	original := usCalendar
	t.Cleanup(func() { usCalendar = original })
	usCalendar = handlers.NewWTSCalendar(root)
	if got := usSessionFromFrame(map[string]any{"ovsdate": "20261005", "trdtm": "100000"}); got.Code != "regular" {
		t.Fatalf("retained past: %+v", got)
	}
	if got := usSessionFromFrame(map[string]any{"ovsdate": "20261127", "trdtm": "140000"}); got.Code != "unknown" {
		t.Fatalf("omitted future: %+v", got)
	}
}

func TestCalendarF3PublishedUnknownAndIsolation(t *testing.T) {
	root := os.Getenv("CALIMP_F3_EXPORT")
	if root == "" {
		t.Skip("requires F3 producer export")
	}
	for _, tc := range []struct {
		dir, venue, date string
		known            bool
	}{
		{"unknown", "krx", "20261018", false},
		{"unknown", "krx", "20261017", true},
		{"isolated", "krx", "20261005", false},
		{"isolated", "nxt", "20261005", true},
		{"isolated", "krx", "20261019", true},
	} {
		reader := handlers.NewWTSCalendar(filepath.Join(root, tc.dir))
		_, err := reader.MarketLiveEntry("kr", tc.venue, tc.date)
		if (err == nil) != tc.known {
			t.Fatalf("%s/%s/%s known=%v: %v", tc.dir, tc.venue, tc.date, tc.known, err)
		}
	}
}
