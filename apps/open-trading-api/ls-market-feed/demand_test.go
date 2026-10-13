package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func writeDemandFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func krSymbol(code string) Symbol { return Symbol{Shcode: code, Market: "kospi"} }

func TestNormalizeDomesticCodeAcceptsWatchlistFormOnly(t *testing.T) {
	for raw, want := range map[string]string{
		"A005930": "005930", "005930": "005930", " a000660 ": "000660", "0088M0": "0088M0",
		"A12345": "", "@KOSPI": "", "": "", "0059301": "", "00593-": "",
	} {
		if got := normalizeDomesticCode(raw); got != want {
			t.Fatalf("%q -> %q, want %q", raw, got, want)
		}
	}
}

func TestDomesticWatchlistIsReadAcrossModesWithoutDuplicates(t *testing.T) {
	root := t.TempDir()
	writeDemandFile(t, filepath.Join(root, "default/prod.json"),
		`{"domestic":[{"code":"A005930"},{"code":"A000660"}],"overseas":[{"symbol":"AAPL","exchange":"NAS"}]}`)
	writeDemandFile(t, filepath.Join(root, "default/vps.json"),
		`{"domestic":[{"code":"A005930"},{"code":"bad"}]}`)
	got := LoadDomesticWatchlistCodes(root)
	if len(got) != 2 {
		t.Fatalf("codes=%v, want 005930 and 000660 once", got)
	}
}

func TestBotDemandSkipsUniverseCodesAndUnknownSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bot-demand.json")
	writeDemandFile(t, path, `{"schema_version":1,"symbols":[
		{"market":"kr","code":"@KOSPI","live":true},
		{"market":"kr","code":"005930","live":false},
		{"market":"kr","code":"005930","live":true},
		{"market":"us","exchange":"NYS","symbol":"KO","live":false},
		{"market":"us","symbol":"@US"}]}`)
	domestic, overseas, live := LoadBotDemand(path)
	if len(domestic) != 1 || domestic[0] != "005930" || !live["kr:005930"] {
		t.Fatalf("domestic=%v live=%v", domestic, live)
	}
	if len(overseas) != 1 || overseas[0] != "NYS:KO" || live["us:KO"] {
		t.Fatalf("overseas=%v live=%v", overseas, live)
	}
	writeDemandFile(t, path, `{"schema_version":2,"symbols":[{"market":"kr","code":"005930"}]}`)
	if d, o, _ := LoadBotDemand(path); len(d)+len(o) != 0 {
		t.Fatal("unknown schema must be ignored, not guessed")
	}
	if d, o, _ := LoadBotDemand(filepath.Join(t.TempDir(), "missing.json")); len(d)+len(o) != 0 {
		t.Fatal("missing export is empty demand")
	}
}

func TestPlanOrdersLiveBotsFirstAndStopsAtSessionBudget(t *testing.T) {
	var domestic []Symbol
	var codes []string
	for i := 0; i < 120; i++ {
		code := fmt.Sprintf("%06d", i+1)
		domestic = append(domestic, krSymbol(code))
		codes = append(codes, code)
	}
	lookup := newDemandLookup(domestic, nil)
	kinds := []string{"trade", "quote", "vi"}
	system := 5 // UVI + JIF + IJ_×3
	in := demandInputs{
		watchDomestic: append([]string(nil), codes[:110]...),
		botDomestic:   []string{codes[115], codes[116]},
		botLive:       map[string]bool{"kr:" + codes[116]: true},
		operator:      []string{"NAS:AAPL"},
	}
	for i := 0; i < 90; i++ { // enough demand to overflow one-slot symbols
		code := fmt.Sprintf("%06d", 200+i)
		domestic = append(domestic, krSymbol(code))
		in.watchDomestic = append(in.watchDomestic, code)
	}
	lookup = newDemandLookup(domestic, nil)
	plan := planSubscriptions(lookup, in, kinds, "unified", system)
	// unified, LS 호가 방식 B (9/24): a watch symbol is US3 only (1), the live
	// bot symbol adds UH1 (2); VI is market-wide on the system session.
	if perSymbol := len(SubscriptionsFor(krSymbol("000001"), lsKinds(kinds, false), "unified")); perSymbol != 1 {
		t.Fatalf("unified watch registrations=%d, want 1", perSymbol)
	}
	fit := lsSessionSubscriptionBudget - system - 1 // the live symbol takes one extra slot
	if len(plan.Symbols) != fit || plan.Registrations > lsSessionSubscriptionBudget {
		t.Fatalf("subscribed %d (registrations %d), want %d within %d", len(plan.Symbols), plan.Registrations, fit, lsSessionSubscriptionBudget)
	}
	if plan.Symbols[0].Shcode != codes[116] {
		t.Fatalf("live bot symbol must come first, got %s", plan.Symbols[0].Shcode)
	}
	if plan.Wanted != 110+90+2+1 || len(plan.Overflow) != plan.Wanted-fit {
		t.Fatalf("wanted=%d overflow=%d", plan.Wanted, len(plan.Overflow))
	}
	last := plan.Overflow[len(plan.Overflow)-1]
	if last != "us:AAPL" {
		t.Fatalf("operator list is the lowest tier, last overflow=%s", last)
	}
}

func TestPlanKrxModeCountsPerSymbolVI(t *testing.T) {
	lookup := newDemandLookup([]Symbol{krSymbol("005930")}, nil)
	kinds := []string{"trade", "quote", "vi"}
	plan := planSubscriptions(lookup, demandInputs{watchDomestic: []string{"005930"}}, kinds, "krx", 0)
	// KRX mode keeps a per-symbol VI registration; the orderbook waits for a live bot or desk.
	if want := len(SubscriptionsFor(krSymbol("005930"), lsKinds(kinds, false), "krx")); plan.Registrations != want || want < 2 {
		t.Fatalf("krx registrations=%d, want per-symbol VI counted (%d)", plan.Registrations, want)
	}
}

func TestPlanReportsUnknownCodesAndCorrectsExchangeFromManifest(t *testing.T) {
	manifest := ParseOverseasSymbols([]string{"NAS:WMT"})
	lookup := newDemandLookup(nil, manifest)
	plan := planSubscriptions(lookup, demandInputs{watchDomestic: []string{"999999"}, operator: []string{"NYS:WMT"}},
		[]string{"trade"}, "unified", 0)
	if len(plan.Unknown) != 1 || plan.Unknown[0] != "999999" {
		t.Fatalf("unknown=%v", plan.Unknown)
	}
	if len(plan.Symbols) != 1 || plan.Symbols[0].RealtimeKey != manifest[0].RealtimeKey {
		t.Fatalf("manifest exchange must win: %+v", plan.Symbols)
	}
}

func TestDemandChangeAddsAndReleasesWithoutReconnect(t *testing.T) {
	cfg := Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified"}
	shard := NewShard(0, cfg, "token", []Symbol{krSymbol("000001"), krSymbol("000002")}, nil, func() string { return "본장" }, true)
	feed := newFeed(cfg, nil, kstZone)
	shards := []*Shard{shard}
	feed.shards.Store(&shards)
	var master []Symbol
	for i := 1; i <= 200; i++ {
		master = append(master, krSymbol(fmt.Sprintf("%06d", i)))
	}
	feed.demand.lookup = newDemandLookup(master, nil)
	feed.demand.systemRegistrations = len(shard.registrations()) - 4

	added, pending, removals := feed.applyDemandChange(demandInputs{watchDomestic: []string{"000002", "000003"}})
	if added != 1 || pending != 0 || removals != 1 {
		t.Fatalf("added=%d pending=%d removals=%d, want 1/0/1", added, pending, removals)
	}
	// 9/24: removals release the registration now (releaseRegistrations), no reconnect.
	if shard.reconnects.Load() != 0 || !shard.hasSymbol(krSymbol("000003")) || shard.hasSymbol(krSymbol("000001")) {
		t.Fatal("addition and removal must both apply without a reconnect")
	}

	var many []string
	for i := 1; i <= 200; i++ {
		many = append(many, fmt.Sprintf("%06d", i))
	}
	feed.applyDemandChange(demandInputs{watchDomestic: many})
	if got := len(shard.registrations()); got > lsSessionSubscriptionBudget {
		t.Fatalf("live additions exceeded the session budget: %d", got)
	}
	if feed.demand.overflow.Load() == 0 {
		t.Fatal("symbols that did not fit must be reported")
	}
}
