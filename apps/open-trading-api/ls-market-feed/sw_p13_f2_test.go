package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSWP13F2WMTDefaultsWithoutMaster(t *testing.T) {
	defaults := map[string]string{"config.go": defaultOverseasSymbols}
	for _, path := range []string{"docker-compose.yml", ".env.example"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", path))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "LS_FEED_OVERSEAS_SYMBOLS") {
				defaults[path] = line
				break
			}
		}
		if defaults[path] == "" {
			t.Fatalf("missing default in %s", path)
		}
	}
	for path, value := range defaults {
		if !strings.Contains(value, "NAS:WMT") || strings.Contains(value, "NYS:WMT") {
			t.Errorf("%s: WMT must default to NAS", path)
		}
	}
	// An absent manifest, or one containing only another ticker, cannot repair WMT.
	for _, manifest := range [][]Symbol{nil, {usSymbol("NAS", "AAPL")}} {
		lookup := newDemandLookup(nil, manifest)
		found := false
		for _, symbol := range lookup.resolveOverseas(csvUpper(defaultOverseasSymbols)) {
			if symbol.Shcode == "WMT" {
				found = true
				if symbol.RealtimeKey != pad18("82WMT") || symbol.Market != "us-nasdaq" {
					t.Fatalf("WMT without a master row: %+v", symbol)
				}
			}
		}
		if !found {
			t.Fatal("WMT missing from defaults")
		}
	}
}

func TestSWP13F2WMTMasterControl(t *testing.T) {
	lookup := newDemandLookup(nil, []Symbol{usSymbol("NAS", "WMT")})
	got := lookup.resolveOverseas([]string{"NYS:WMT", "NYS:KO"})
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
	kis.resetKISEntry("20261020")
	feed := newFeed(cfg, nil, kstZone)
	shards := []*Shard{ls, kis}
	feed.shards.Store(&shards)
	master, codes := krCodes(1, 37)
	feed.demand.lookup = newDemandLookup(master, nil)
	in := demandInputs{watchDomestic: codes[:35], watchOverseas: []string{"NAS:WMT"},
		pins: map[string]string{"us:WMT": kisOrderKeyID}}
	feed.applyDemandChange(in)
	return feed, kis, ls, master, codes, in
}

func TestSWP13F2DeskReservationDoesNotMoveAssignments(t *testing.T) {
	feed, kis, ls, master, codes, in := swP13F2FullFeed(t)
	// Closed desk is the normal control; opening it must still leave 35 trades
	// plus five safety/notice registrations on KIS, with one real reserved book.
	for _, open := range []bool{false, true} {
		var desk map[string]time.Time
		if open {
			desk = map[string]time.Time{"kr:" + codes[0]: time.Now().Add(time.Minute)}
		}
		feed.applyDeskOrderbookDemand(desk)
		for _, count := range []int{36, 35} { // add then remove the LS overflow
			in.watchDomestic = codes[:count]
			for repeat := 0; repeat < 2; repeat++ { // exposes the reported return on next change
				feed.applyDemandChange(in)
				wantRegs := 40
				if open {
					wantRegs++
				}
				if len(kis.symbolSnapshot()) != 35 || len(kis.registrations()) != wantRegs ||
					!kis.hasSymbol(master[34]) || ls.hasSymbol(master[34]) ||
					ls.hasSymbol(master[35]) != (count == 36) ||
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
		case <-time.After(time.Second):
			t.Error("registration writer did not exit")
		}
	})
	active := map[Sub]bool{}
	read := func() string {
		t.Helper()
		peer.SetReadDeadline(time.Now().Add(3 * time.Second))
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
	in.botDomestic = codes[36:]
	in.botLive = map[string]bool{"kr:" + codes[36]: true}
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
		!active[Sub{kisDomesticQuoteTR, codes[36]}] || len(kis.registrations()) != 41 {
		t.Fatal("reserved desk / live book missing from full session")
	}
}
