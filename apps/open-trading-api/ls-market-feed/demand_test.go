package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	writeDemandFile(t, path, `{"schema_version":3,"symbols":[{"market":"kr","code":"005930"}]}`)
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
	kinds := []string{"trade", "quote"}
	system := 5 // fixture: market-wide rows already on the system session
	in := demandInputs{
		watchDomestic: append([]string(nil), codes[:110]...),
		botDomestic:   []string{codes[115], codes[116]},
		botLive:       map[string]bool{"kr:" + codes[116]: true},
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
	if plan.Wanted != 110+90+2 || len(plan.Overflow) != plan.Wanted-fit {
		t.Fatalf("wanted=%d overflow=%d", plan.Wanted, len(plan.Overflow))
	}
}

func TestPlanReportsUnknownCodesAndCorrectsExchangeFromManifest(t *testing.T) {
	manifest := ParseOverseasSymbols([]string{"NAS:WMT"})
	lookup := newDemandLookup(nil, manifest)
	plan := planSubscriptions(lookup, demandInputs{watchDomestic: []string{"999999"}, watchOverseas: []string{"NYS:WMT"}},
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

func v2Row(market, key, code, listing, session, tier string) string {
	return fmt.Sprintf(`{"market":%q,%q:%q,"confirmed_listing":%q,"market_session":%q,"tier":%q}`, market, key, code, listing, session, tier)
}

func v2File(rows ...string) string {
	return `{"schema_version":2,"symbols":[` + strings.Join(rows, ",") + `]}`
}

func TestDemandV2OrdersByTierAndKeepsTuples(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bot-demand.json")
	writeDemandFile(t, path, v2File(
		v2Row("kr", "code", "000001", "kospi", "j", "non_required_holding"),
		v2Row("kr", "code", "000002", "kospi", "un", "dry_required"),
		v2Row("kr", "code", "000003", "kospi", "nx", "live_required"),
		v2Row("kr", "code", "000002", "kospi", "j", "live_required"),    // same symbol, other axis and tier: both tuples are kept
		`{"market":"kr","code":"000004","tier":"non_required_holding"}`, // non-required may omit axes
	))
	demand, err := ReadBotDemand(path)
	if err != nil || len(demand.V2) != 5 || !demand.Live["kr:000002"] || !demand.Live["kr:000003"] || demand.Live["kr:000001"] {
		t.Fatalf("demand=%+v err=%v", demand, err)
	}
	master := []Symbol{krSymbol("000001"), krSymbol("000002"), krSymbol("000003"), krSymbol("000004")}
	in := demandInputs{botDomestic: demand.Domestic, botLive: demand.Live, v2: demand.V2, watchDomestic: []string{"000004"}}
	plan := planSubscriptions(newDemandLookup(master, nil), in, []string{"trade"}, "unified", 0)
	got := []string{}
	for _, s := range plan.Symbols {
		got = append(got, s.Shcode)
	}
	// live tier (first-seen order), then the watchlist, then the holding; no dry row is left.
	if strings.Join(got, ",") != "000003,000002,000004,000001" {
		t.Fatalf("order=%v", got)
	}
	// dry_required outranks watchlist and holding.
	in = demandInputs{watchDomestic: []string{"000004"}, v2: []demandRow{
		{ID: "kr:000001", Entry: "000001", Tuple: demandTuple{Market: "kr", Symbol: "000001", Tier: tierNonRequiredHolding}},
		{ID: "kr:000002", Entry: "000002", Tuple: demandTuple{Market: "kr", Listing: "kospi", Symbol: "000002", Session: "j", Tier: tierDryRequired}},
	}}
	plan = planSubscriptions(newDemandLookup(master, nil), in, []string{"trade"}, "unified", 0)
	if len(plan.Symbols) != 3 || plan.Symbols[0].Shcode != "000002" || plan.Symbols[2].Shcode != "000001" {
		t.Fatalf("symbols=%+v", plan.Symbols)
	}
}

func TestDemandV2ListingConflictIsUnknownNotSubscribed(t *testing.T) {
	in := demandInputs{v2: []demandRow{{ID: "kr:000001", Entry: "000001",
		Tuple: demandTuple{Market: "kr", Listing: "kosdaq", Symbol: "000001", Session: "j", Tier: tierLiveRequired}}}}
	plan := planSubscriptions(newDemandLookup([]Symbol{krSymbol("000001")}, nil), in, []string{"trade"}, "unified", 0)
	if len(plan.Symbols) != 0 || len(plan.Unknown) != 1 || len(plan.Conflicts) != 1 {
		t.Fatalf("plan=%+v", plan)
	}
}

func TestDemandV2InvalidRequiredAxisAndUnavailableAreErrorsNotEmpty(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"no listing":  v2File(v2Row("kr", "code", "000001", "", "j", "live_required")),
		"bad session": v2File(v2Row("kr", "code", "000001", "kospi", "regular", "dry_required")),
		"us listing":  v2File(v2Row("us", "symbol", "AAPL", "kospi", "regular", "live_required")),
		"bad tier":    v2File(v2Row("kr", "code", "000001", "kospi", "j", "maybe")),
		"unavailable": `{"schema_version":2,"status":"unavailable","unavailable":[{"market":"kr","symbol":"000001","missing":"market_session"}]}`,
		"malformed":   `{"schema_version":2,"symbols":[`,
		"v1 status":   `{"schema_version":1,"status":"unavailable"}`,
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
		writeDemandFile(t, path, body)
		if _, err := ReadBotDemand(path); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if _, err := ReadBotDemand(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing file is a read failure, not an empty demand")
	}
}

// demand_v2_planner_apply_error_preserves_plan_and_empty_clears
func TestDemandV2ApplyErrorPreservesPlanAndValidEmptyClears(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "bot-demand.json")
	cfg := Config{Subscribe: []string{"trade"}, FeedMode: "unified", BotDemandPath: path}
	shard := NewShard(0, cfg, "token", nil, nil, func() string { return "본장" }, true)
	feed := newFeed(cfg, nil, kstZone)
	shards := []*Shard{shard}
	feed.shards.Store(&shards)
	feed.demand.lookup = newDemandLookup([]Symbol{krSymbol("000001"), krSymbol("000002"), krSymbol("000003")}, nil)

	writeDemandFile(t, path, v2File(
		v2Row("kr", "code", "000001", "kospi", "un", "live_required"),
		v2Row("kr", "code", "000002", "kospi", "un", "dry_required")))
	feed.applyDemandChange(feed.loadDemandInputs())
	if !shard.hasSymbol(krSymbol("000001")) || !shard.hasSymbol(krSymbol("000002")) || feed.demandStatus()["bot_demand_state"] != "ok" {
		t.Fatal("valid v2 demand was not applied")
	}
	for name, body := range map[string]string{
		"malformed": `{"schema_version":2,`, "unavailable": `{"schema_version":2,"status":"unavailable"}`,
		"bad axis": v2File(v2Row("kr", "code", "000003", "", "un", "live_required")),
	} {
		writeDemandFile(t, path, body)
		in := feed.loadDemandInputs()
		feed.applyDemandChange(in)
		status := feed.demandStatus()
		if !shard.hasSymbol(krSymbol("000001")) || !shard.hasSymbol(krSymbol("000002")) || shard.hasSymbol(krSymbol("000003")) ||
			status["bot_demand_state"] != "unavailable" || status["bot_demand_error"] == "" {
			t.Fatalf("%s: plan not preserved (state=%q)", name, status["bot_demand_state"])
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	feed.applyDemandChange(feed.loadDemandInputs())
	if !shard.hasSymbol(krSymbol("000001")) {
		t.Fatal("a missing file released the plan")
	}
	writeDemandFile(t, path, `{"schema_version":2,"symbols":[]}`)
	feed.applyDemandChange(feed.loadDemandInputs())
	if shard.hasSymbol(krSymbol("000001")) || shard.hasSymbol(krSymbol("000002")) || feed.demandStatus()["bot_demand_state"] != "ok" {
		t.Fatal("a valid empty demand must release the bot subscriptions")
	}
}

func TestDemandV2OverflowExposesTuples(t *testing.T) {
	var master []Symbol
	var rows []string
	for i := 1; i <= lsSessionSubscriptionBudget+3; i++ {
		code := fmt.Sprintf("%06d", i)
		master = append(master, krSymbol(code))
		rows = append(rows, v2Row("kr", "code", code, "kospi", "un", "dry_required"))
	}
	path := filepath.Join(t.TempDir(), "bot-demand.json")
	writeDemandFile(t, path, v2File(rows...))
	cfg := Config{Subscribe: []string{"trade"}, FeedMode: "unified", BotDemandPath: path}
	shard := NewShard(0, cfg, "token", nil, nil, func() string { return "본장" }, true)
	feed := newFeed(cfg, nil, kstZone)
	shards := []*Shard{shard}
	feed.shards.Store(&shards)
	feed.demand.lookup = newDemandLookup(master, nil)
	feed.applyDemandChange(feed.loadDemandInputs())
	status := feed.demandStatus()
	if status["demand_overflow_symbols"] == "0" || !strings.Contains(status["demand_overflow_tuples"], `"tier":"dry_required"`) ||
		!strings.Contains(status["demand_overflow_tuples"], `"confirmed_listing":"kospi"`) ||
		!strings.Contains(status["demand_overflow_tuples"], `"market_session":"un"`) {
		t.Fatalf("overflow=%s tuples=%s", status["demand_overflow_list"], status["demand_overflow_tuples"])
	}
}

// UN-mode feed + a required NX job: the tuple is not planned, the state is not
// ok, and the reason is published; the servable tuple of the same symbol stays.
func TestDemandV2SessionAxisTheFeedDoesNotCarryIsSurfaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bot-demand.json")
	writeDemandFile(t, path, v2File(
		v2Row("kr", "code", "000001", "kospi", "nx", "live_required"),
		v2Row("kr", "code", "000002", "kospi", "nx", "dry_required"),
		v2Row("kr", "code", "000002", "kospi", "un", "dry_required"),
		v2Row("us", "symbol", "AAPL", "us-nasdaq", "premarket", "dry_required")))
	cfg := Config{Subscribe: []string{"trade"}, FeedMode: "unified", BotDemandPath: path}
	shard := NewShard(0, cfg, "token", nil, nil, func() string { return "본장" }, true)
	feed := newFeed(cfg, nil, kstZone)
	shards := []*Shard{shard}
	feed.shards.Store(&shards)
	feed.demand.lookup = newDemandLookup([]Symbol{krSymbol("000001"), krSymbol("000002")}, ParseOverseasSymbols([]string{"NAS:AAPL"}))
	in := feed.loadDemandInputs()
	feed.applyDemandChange(in)
	status := feed.demandStatus()
	if status["bot_demand_state"] != "session_axis_unavailable" || status["bot_demand_error"] == "" ||
		!strings.Contains(status["demand_unserved_tuples"], `"reason":"session_axis_unavailable"`) ||
		!strings.Contains(status["demand_unserved_tuples"], "000001") || strings.Count(status["demand_unserved_tuples"], `"symbol"`) != 2 {
		t.Fatalf("status=%v", status)
	}
	if shard.hasSymbol(krSymbol("000001")) || !shard.hasSymbol(krSymbol("000002")) {
		t.Fatal("only the symbol with a servable tuple may be subscribed")
	}
	// In an NXT feed the same file flips: the UN-only tuple is the unserved one.
	cfg.FeedMode = "nxt"
	feed.cfg.FeedMode = "nxt"
	feed.loadDemandInputs()
	if got := feed.demandStatus()["demand_unserved_tuples"]; !strings.Contains(got, `"market_session":"un"`) || strings.Contains(got, `"market_session":"nx"`) {
		t.Fatalf("unserved=%s", got)
	}
}

func TestDemandRowSymbolSharedAcrossKrAndUs(t *testing.T) {
	cases := []struct {
		market, code, symbol, want string
		bad                        bool
	}{
		{"kr", "", "005930", "005930", false},
		{"kr", "005930", "005930", "005930", false},
		{"kr", "005930", "", "005930", false},
		{"us", "", "ko", "KO", false},
		{"kr", "000660", "005930", "", true},
	}
	for _, c := range cases {
		got, err := demandRowSymbol(c.market, c.code, c.symbol)
		if (err != nil) != c.bad || got != c.want {
			t.Fatalf("%+v got=%q err=%v", c, got, err)
		}
	}
}

func TestBotDemandKrSymbolCodeContractV1AndV2(t *testing.T) {
	dir := t.TempDir()
	v2 := func(rows ...string) string { return v2File(rows...) }
	kr := func(extra string) string {
		return `{"market":"kr",` + extra + `,"tier":"dry_required","confirmed_listing":"kospi","market_session":"j"}`
	}
	// accepted: new (symbol only / symbol+code equal), old (code only), us (symbol)
	for i, row := range []string{`"symbol":"005930"`, `"symbol":"005930","code":"005930"`, `"code":"005930"`} {
		p := filepath.Join(dir, fmt.Sprintf("v1-%d.json", i))
		writeDemandFile(t, p, `{"schema_version":1,"symbols":[{"market":"kr",`+row+`}]}`)
		d, err := ReadBotDemand(p)
		if err != nil || len(d.Domestic) != 1 || d.Domestic[0] != "005930" {
			t.Fatalf("v1 %s: %+v %v", row, d, err)
		}
		p = filepath.Join(dir, fmt.Sprintf("v2-%d.json", i))
		writeDemandFile(t, p, v2(kr(row)))
		d, err = ReadBotDemand(p)
		if err != nil || len(d.V2) != 1 || d.V2[0].Entry != "005930" {
			t.Fatalf("v2 %s: %+v %v", row, d, err)
		}
	}
	p := filepath.Join(dir, "us1.json")
	writeDemandFile(t, p, `{"schema_version":1,"symbols":[{"market":"us","exchange":"NYS","symbol":"KO"}]}`)
	if d, err := ReadBotDemand(p); err != nil || len(d.Overseas) != 1 || d.Overseas[0] != "NYS:KO" {
		t.Fatalf("us v1: %+v %v", d, err)
	}
	// contradictory kr row is rejected in both schemas
	p = filepath.Join(dir, "bad1.json")
	writeDemandFile(t, p, `{"schema_version":1,"symbols":[{"market":"kr","symbol":"005930","code":"000660"}]}`)
	if _, err := ReadBotDemand(p); err == nil {
		t.Fatal("v1 conflicting symbol/code must fail closed")
	}
	p = filepath.Join(dir, "bad2.json")
	writeDemandFile(t, p, v2(kr(`"symbol":"005930","code":"000660"`)))
	if _, err := ReadBotDemand(p); err == nil {
		t.Fatal("v2 conflicting symbol/code must fail closed")
	}
}
