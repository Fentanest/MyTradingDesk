package main

import (
	"bytes"
	"encoding/json"
	"log"
	"strings"
	"testing"
	"time"
)

func TestUC1PlanPinsOverflowNoticeAndReconnect(t *testing.T) {
	aapl := usSymbol("NAS", "AAPL")
	msft := usSymbol("NAS", "MSFT")
	pins := map[string]string{"us:AAPL": kisOrderKeyID, "kr:005930": kisOrderKeyID}
	in := demandInputs{
		watchDomestic: []string{"005930"}, watchOverseas: []string{"NAS:AAPL", "NAS:MSFT"},
		botLive: map[string]bool{"us:AAPL": true}, pins: pins,
	}
	specs := []sessionSpec{
		{Key: orderKeyID, Budget: 2},
		{Key: kisOrderKeyID, Budget: kisSessionSubscriptionBudget, Provider: providerKIS, Reserved: kisOrderNoticeSlots},
	}
	lookup := newDemandLookup([]Symbol{krSymbol("005930")}, []Symbol{aapl, msft})
	for generation := 0; generation < 2; generation++ { // a full reconnect replans the same boundary
		plan := planSessions(lookup, in, []string{"trade", "quote"}, "unified", 0, specs, pins)
		if plan.Wanted != 3 || len(plan.Symbols) != 2 || len(plan.Overflow) != 1 || plan.Overflow[0] != "us:MSFT" {
			t.Fatalf("generation %d: plan=%+v", generation, plan)
		}
		if len(plan.PinnedMissed) != 1 || plan.PinnedMissed[0] != "us:AAPL" {
			t.Fatalf("generation %d: US KIS pin must be missed: %v", generation, plan.PinnedMissed)
		}
		if len(plan.Sessions[0].Symbols) != 1 || plan.Sessions[0].Symbols[0].Shcode != "AAPL" ||
			len(plan.Sessions[1].Symbols) != 1 || plan.Sessions[1].Symbols[0].Shcode != "005930" {
			t.Fatalf("generation %d: LS/KIS symbols=%+v", generation, plan.Sessions)
		}
		kis := NewKISShard(1, Config{FeedMode: "unified", KISHTSID: "fixture-hts-id"},
			kisKey{ID: kisOrderKeyID, Active: true, SharedWithOrder: true}, nil,
			plan.Sessions[1].Symbols, nil, nil, nil)
		subs := kis.registrations()
		if len(subs) != 3 || subs[0].TrCd != "H0STCNI0" || subs[1].TrCd != "H0GSCNI0" ||
			subs[2] != (Sub{kisDomesticTradeTR, "005930"}) {
			t.Fatalf("generation %d: reserved notice/domestic registrations=%v", generation, subs)
		}
	}
}

func TestUC1LiveDemandEvictsOldKISUSAndReportsOverflow(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(map[bool]string{false: "ls_room", true: "ls_full"}[full], func(t *testing.T) {
			cfg := Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified", KISHTSID: "fixture-hts-id"}
			var domestic []Symbol
			var codes []string
			if full {
				domestic, codes = krCodes(1, lsSessionSubscriptionBudget)
			}
			ls := NewShard(0, cfg, "fixture-token", domestic, nil, nil, false)
			ls.keyID = orderKeyID
			us := usSymbol("NAS", "AAPL")
			kis := NewKISShard(1, cfg, kisKey{ID: kisOrderKeyID, Active: true, SharedWithOrder: true},
				nil, []Symbol{us}, map[string]bool{"us:AAPL": true}, nil, nil)
			feed := newFeed(cfg, nil, kstZone)
			shards := []*Shard{ls, kis}
			feed.shards.Store(&shards)
			feed.demand.lookup = newDemandLookup(domestic, []Symbol{us})
			in := demandInputs{watchDomestic: codes, watchOverseas: []string{"NAS:AAPL"},
				pins: map[string]string{"us:AAPL": kisOrderKeyID}, botLive: map[string]bool{"us:AAPL": true}}
			// Keep LS full explicitly: unpinned domestic overflow now returns
			// to available KIS capacity under U5/U19.
			for _, code := range codes {
				in.pins["kr:"+code] = orderKeyID
			}
			added, pending, removed := feed.applyDemandChange(in)
			if removed != 1 || kis.hasSymbol(us) || (full && (added != 0 || pending != 1 || ls.hasSymbol(us))) ||
				(!full && (added != 1 || pending != 0 || !ls.hasSymbol(us))) {
				t.Fatalf("full=%v added=%d pending=%d removed=%d ls=%v kis=%v", full, added, pending, removed,
					ls.hasSymbol(us), kis.hasSymbol(us))
			}
			for _, sub := range kis.registrations() {
				if sub.TrCd == kisOverseasTradeTR || sub.TrCd == kisOverseasQuoteTR {
					t.Fatalf("KIS US registration remains: %v", kis.registrations())
				}
			}
			if subs := kis.registrations(); len(subs) != 2 || subs[1].TrCd != "H0GSCNI0" {
				t.Fatalf("KIS notice session was lost: %v", subs)
			}
			var overflow []string
			if err := json.Unmarshal([]byte(feed.demandStatus()["demand_overflow_list"]), &overflow); err != nil {
				t.Fatal(err)
			}
			if full && (len(overflow) != 1 || overflow[0] != "us:AAPL") || !full && len(overflow) != 0 {
				t.Fatalf("full=%v overflow=%v", full, overflow)
			}
			if feed.demandStatus()["demand_pending_moves"] != "0" {
				t.Fatal("KIS pin must not leave a US move pending")
			}
		})
	}
}

func TestUC1DeskOrderbookAndDemandPlanLog(t *testing.T) {
	aapl := usSymbol("NAS", "AAPL")
	kr := krSymbol("005930")
	ls := NewShard(0, Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified"}, "fixture-token", []Symbol{aapl}, nil, nil, false)
	ls.keyID = orderKeyID
	kis := NewKISShard(1, Config{FeedMode: "unified", KISHTSID: "fixture-hts-id"},
		kisKey{ID: kisOrderKeyID, Active: true, SharedWithOrder: true}, nil, []Symbol{kr}, nil, nil, nil)
	feed := newFeed(Config{FeedMode: "unified"}, nil, kstZone)
	shards := []*Shard{ls, kis}
	feed.shards.Store(&shards)
	feed.applyDeskOrderbookDemand(map[string]time.Time{"us:AAPL": time.Now().Add(time.Minute)})
	if got := ls.quotes.deskList(); len(got) != 1 || got[0] != "us:AAPL" {
		t.Fatalf("LS desk orderbook=%v", got)
	}
	if got := kis.quotes.deskList(); len(got) != 0 {
		t.Fatalf("KIS desk orderbook=%v", got)
	}
	if subs := ls.registrations(); len(subs) != 2 {
		t.Fatalf("LS trade/quote registrations=%v", subs)
	}
	// A legacy KIS shard with a US symbol cannot gain a new desk quote.
	legacy := NewKISShard(2, Config{FeedMode: "unified"}, kisKey{ID: "kis:1"}, nil, []Symbol{aapl}, nil, nil, nil)
	shards = append(shards, legacy)
	feed.shards.Store(&shards)
	feed.applyDeskOrderbookDemand(map[string]time.Time{"us:AAPL": time.Now().Add(time.Minute)})
	if got := legacy.quotes.deskList(); len(got) != 0 {
		t.Fatalf("legacy KIS US desk orderbook=%v", got)
	}

	plan := planSessions(newDemandLookup([]Symbol{kr}, []Symbol{aapl}),
		demandInputs{watchDomestic: []string{"005930"}, watchOverseas: []string{"NAS:AAPL"}},
		[]string{"trade", "quote"}, "unified", 0,
		[]sessionSpec{{Key: orderKeyID, Budget: 0}, {Key: kisOrderKeyID, Provider: providerKIS, Budget: 3, Reserved: 2}}, nil)
	var logOutput bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logOutput)
	t.Cleanup(func() { log.SetOutput(previous) })
	feed.recordDemandPlan(newDemandLookup([]Symbol{kr}, []Symbol{aapl}), demandInputs{}, plan, 0, nil,
		[]sessionSpec{{Key: orderKeyID}, {Key: kisOrderKeyID}})
	if !strings.Contains(logOutput.String(), "wanted 2 -> subscribed 1 (국장 1 + 미장 0), sessions 2 of 2 available") ||
		!strings.Contains(logOutput.String(), "overflow 1") || !strings.Contains(logOutput.String(), "[us:AAPL]") {
		t.Fatalf("demand plan log=%s", logOutput.String())
	}
}
