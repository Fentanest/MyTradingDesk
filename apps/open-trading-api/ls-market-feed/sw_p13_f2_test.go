package main

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

// A loaded manifest never lets an unlisted ticker be guessed as NAS: it is
// skipped and reported as unknown. Without a loaded manifest only an entry that
// carries a stored exchange is subscribed (as stored); a bare ticker is unknown.
func TestUnlistedOverseasTickerIsNotSubscribed(t *testing.T) {
	loaded := newDemandLookup(nil, []Symbol{usSymbol("NAS", "AAPL")})
	got, unknown := loaded.resolveOverseas([]string{"WMT", "NYS:WMT"})
	if len(got) != 0 || !reflect.DeepEqual(unknown, []string{"us:WMT"}) {
		t.Fatalf("loaded manifest: got=%+v unknown=%v", got, unknown)
	}
	none := newDemandLookup(nil, nil)
	got, unknown = none.resolveOverseas([]string{"NYS:KO", "WMT"})
	if !reflect.DeepEqual(got, []Symbol{usSymbol("NYS", "KO")}) || !reflect.DeepEqual(unknown, []string{"us:WMT"}) {
		t.Fatalf("no manifest: got=%+v unknown=%v", got, unknown)
	}
	plan := planSubscriptions(none, demandInputs{watchOverseas: []string{"NYS:KO", "WMT"}},
		[]string{"trade"}, "unified", 0)
	if len(plan.Symbols) != 1 || !reflect.DeepEqual(plan.Unknown, []string{"us:WMT"}) {
		t.Fatalf("plan: symbols=%+v unknown=%v", plan.Symbols, plan.Unknown)
	}
	// An unrecognized stored exchange is unknown, not NAS.
	if got, unknown = none.resolveOverseas([]string{"XYZ:FOO"}); len(got) != 0 || !reflect.DeepEqual(unknown, []string{"us:FOO"}) {
		t.Fatalf("unrecognized exchange: got=%+v unknown=%v", got, unknown)
	}
	// Same ticker: empty exchange in the watchlist, stored exchange in a bot.
	plan = planSubscriptions(none, demandInputs{watchOverseas: []string{"WMT"}, botOverseas: []string{"NYS:WMT"}},
		[]string{"trade"}, "unified", 0)
	if len(plan.Symbols) != 1 || len(plan.Unknown) != 0 {
		t.Fatalf("watchlist+bot: symbols=%+v unknown=%v", plan.Symbols, plan.Unknown)
	}
}

func TestSWP13F2WMTMasterControl(t *testing.T) {
	lookup := newDemandLookup(nil, []Symbol{usSymbol("NAS", "WMT"), usSymbol("NYS", "KO")})
	got, _ := lookup.resolveOverseas([]string{"NYS:WMT", "NYS:KO"})
	want := []Symbol{usSymbol("NAS", "WMT"), usSymbol("NYS", "KO")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("master correction / NYS control: got=%+v want=%+v", got, want)
	}
}

func swP13F2FullFeed(t *testing.T) (*Feed, *Shard, *Shard, []Symbol, []string, demandInputs) {
	t.Helper()
	cfg := Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified", KISHTSID: "fixture-hts"}
	ls := NewShard(0, cfg, "fixture-token", nil, nil, nil, false)
	ls.keyID = orderKeyID
	kis := NewKISShard(1, cfg, kisKey{ID: kisOrderKeyID, SharedWithOrder: true}, nil, nil, nil, nil, nil)
	kis.kis.entry = newKISEntryState(map[string][]string{"kospi": {"005930"}, "kosdaq": {"035900"}})
	seedKISNXT(kis.kis.entry, "20261020", "005930", "035900")
	kis.resetKISEntry("20261020")
	feed := newFeed(cfg, nil, kstZone)
	shards := []*Shard{ls, kis}
	feed.shards.Store(&shards)
	master, codes := krCodes(1, testKISSymbolCap+2)
	feed.demand.lookup = newDemandLookup(master, []Symbol{usSymbol("NAS", "WMT")})
	in := demandInputs{watchDomestic: codes[:testKISSymbolCap], watchOverseas: []string{"NAS:WMT"},
		pins: map[string]string{"us:WMT": kisOrderKeyID}}
	feed.applyDemandChange(in)
	return feed, kis, ls, master, codes, in
}

func TestSWP13F2DeskReservationDoesNotMoveAssignments(t *testing.T) {
	feed, kis, ls, master, codes, in := swP13F2FullFeed(t)
	// Closed desk is the normal control; opening it must still leave the KIS cap
	// of trades plus the safety/notice registrations, with one real reserved book.
	for _, open := range []bool{false, true} {
		var desk map[string]time.Time
		if open {
			desk = map[string]time.Time{"kr:" + codes[0]: time.Now().Add(time.Minute)}
		}
		feed.applyDeskOrderbookDemand(desk)
		for _, count := range []int{testKISSymbolCap + 1, testKISSymbolCap} { // add then remove the LS overflow
			in.watchDomestic = codes[:count]
			for repeat := 0; repeat < 2; repeat++ { // exposes the reported return on next change
				feed.applyDemandChange(in)
				wantRegs := 40
				if open {
					wantRegs++
				}
				if len(kis.symbolSnapshot()) != testKISSymbolCap || len(kis.registrations()) != wantRegs ||
					!kis.hasSymbol(master[testKISSymbolCap-1]) || ls.hasSymbol(master[testKISSymbolCap-1]) ||
					ls.hasSymbol(master[testKISSymbolCap]) != (count == testKISSymbolCap+1) ||
					!ls.hasSymbol(usSymbol("NAS", "WMT")) || feed.demand.overflow.Load() != 0 {
					t.Fatalf("open=%v demand=%d repeat=%d: KIS=%d regs=%d LS=%v",
						open, count, repeat, len(kis.symbolSnapshot()), len(kis.registrations()), ls.symbolSnapshot())
				}
			}
		}
	}
	feed.applyDeskOrderbookDemand(nil)
	if len(kis.registrations()) != 40 {
		t.Fatal("closing desk did not release its reserved slot")
	}
}

func TestSWP13F2FullKISWriterReleasesBeforeAdding(t *testing.T) {
	feed, kis, _, _, codes, in := swP13F2FullFeed(t)
	feed.applyDeskOrderbookDemand(map[string]time.Time{"kr:" + codes[0]: time.Now().Add(time.Minute)})
	kis.kis.approval = "fixture-approval"
	kis.regInterval = time.Nanosecond
	client, peer := observationPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- kis.register(ctx, client, 1) }()
	t.Cleanup(func() {
		cancel()
		client.Close()
		select {
		case <-done:
		case <-time.After(testWaitLimit(t)):
			t.Error("registration writer did not exit")
		}
	})
	active := map[Sub]bool{}
	read := func() string {
		t.Helper()
		peer.SetReadDeadline(time.Now().Add(testWaitLimit(t)))
		_, raw, err := peer.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var message struct {
			Header struct {
				Type string `json:"tr_type"`
			} `json:"header"`
			Body struct {
				Input struct {
					TR  string `json:"tr_id"`
					Key string `json:"tr_key"`
				} `json:"input"`
			} `json:"body"`
		}
		if err := json.Unmarshal(raw, &message); err != nil {
			t.Fatal(err)
		}
		sub := Sub{message.Body.Input.TR, message.Body.Input.Key}
		if message.Header.Type == "2" {
			delete(active, sub)
		} else if message.Header.Type == "1" {
			active[sub] = true
		} else {
			t.Fatalf("unexpected registration: %s", raw)
		}
		if len(active) > kisSessionSubscriptionCap {
			t.Fatalf("wire registrations exceeded 41: %d", len(active))
		}
		return message.Header.Type
	}
	for i := 0; i < 41; i++ {
		read()
	}
	if len(active) != 41 {
		t.Fatal("control must fill all 41 wire slots")
	}
	// A new live bot displaces two low-priority trades. Even at the cap, its
	// trade+book must be sent only after both releases; desk reservation stays.
	last := codes[len(codes)-1]
	in.botDomestic = []string{last}
	in.botLive = map[string]bool{"kr:" + last: true}
	feed.applyDemandChange(in)
	for i := 0; i < 4; i++ {
		want := "2"
		if i >= 2 {
			want = "1"
		}
		if got := read(); got != want {
			t.Fatalf("wire step %d: got %s want %s", i, got, want)
		}
	}
	if len(active) != 41 || !active[Sub{kisDomesticQuoteTR, codes[0]}] ||
		!active[Sub{kisDomesticQuoteTR, last}] || len(kis.registrations()) != 41 {
		t.Fatal("reserved desk / live book missing from full session")
	}
}

// Before the first plan (startup retry) the US manifest state is unknown, not
// false/0; after a plan it is published as a fact.
func TestDemandStatusUSFieldsUnknownBeforeFirstPlan(t *testing.T) {
	feed := newFeed(Config{Subscribe: []string{"trade"}, FeedMode: "unified"}, nil, kstZone)
	status := feed.demandStatus()
	if status["us_manifest_loaded"] != "" || status["demand_unknown_overseas"] != "" {
		t.Fatalf("before first plan: %q %q", status["us_manifest_loaded"], status["demand_unknown_overseas"])
	}
	feed.recordDemandPlan(newDemandLookup(nil, nil), demandInputs{}, demandPlan{}, 0, nil, nil)
	status = feed.demandStatus()
	if status["us_manifest_loaded"] != "false" || status["demand_unknown_overseas"] != "0" {
		t.Fatalf("after plan: %q %q", status["us_manifest_loaded"], status["demand_unknown_overseas"])
	}
}
