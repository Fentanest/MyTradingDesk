package main

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// testKISSymbolCap is the order-key session's symbol capacity: 40 slots minus
// three safety registrations and two account notices (29).
var testKISSymbolCap = kisSessionSubscriptionBudget - kisSafetySlots - kisOrderNoticeSlots

func TestSWP13KISReservationsAndPartialCapacity(t *testing.T) {
	master, codes := krCodes(1, 36)
	in := demandInputs{watchDomestic: codes, watchOverseas: []string{"NAS:AAPL"},
		botDomestic: codes[:2], botLive: map[string]bool{"kr:" + codes[0]: true, "kr:" + codes[1]: true}}
	specs := []sessionSpec{
		{Key: orderKeyID, Budget: lsSessionSubscriptionBudget},
		{Key: kisOrderKeyID, Provider: providerKIS, Budget: kisSessionSubscriptionBudget, Reserved: kisSafetySlots + kisOrderNoticeSlots},
	}
	plan := planSessions(newDemandLookup(master, []Symbol{usSymbol("NAS", "AAPL")}), in, []string{"trade", "quote"}, "unified", 27, specs, nil)
	kis := plan.Sessions[1]
	if kis.Registrations != 40 || len(kis.Symbols) != 27 || len(plan.Sessions[0].Symbols) != 10 ||
		plan.Sessions[0].Registrations != 37 || len(plan.Overflow) != 0 {
		t.Fatalf("reserved 11 + live 4 + watch 25; remainder on LS: %+v", plan)
	}
	for _, symbol := range kis.Symbols {
		if isOverseasSymbol(symbol) {
			t.Fatal("US demand entered KIS")
		}
	}
	// KIS unavailable/notice-only: all demand must still fit on LS.
	specs[1].NoticeOnly = true
	control := planSessions(newDemandLookup(master, []Symbol{usSymbol("NAS", "AAPL")}), in, []string{"trade", "quote"}, "unified", 27, specs, nil)
	if len(control.Sessions[1].Symbols) != 0 || len(control.Sessions[0].Symbols) != 37 ||
		control.Sessions[1].Registrations != kisSafetySlots+kisOrderNoticeSlots || len(control.Overflow) != 0 {
		t.Fatalf("unavailable KIS control: %+v", control)
	}
}

func TestSWP13LiveDemandPrefersKISAndReclaimsOverflow(t *testing.T) {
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
	n := testKISSymbolCap + 2
	master, codes := krCodes(1, n)
	feed.demand.lookup = newDemandLookup(master, []Symbol{usSymbol("NAS", "AAPL")})
	in := demandInputs{watchDomestic: codes, watchOverseas: []string{"NAS:AAPL"},
		pins: map[string]string{"kr:" + codes[0]: orderKeyID}}
	added, pending, _ := feed.applyDemandChange(in)
	if added != n+1 || pending != 0 || len(kis.symbolSnapshot()) != testKISSymbolCap ||
		len(kis.registrations()) != 40 || !ls.hasSymbol(master[0]) || !ls.hasSymbol(master[n-1]) ||
		!ls.hasSymbol(usSymbol("NAS", "AAPL")) {
		t.Fatalf("live assignment: added=%d pending=%d KIS=%d LS=%v", added, pending, len(kis.registrations()), ls.symbolSnapshot())
	}
	// Remove one KIS symbol: the unpinned overflow returns, the LS pin stays.
	in.watchDomestic = append([]string{codes[0]}, codes[2:]...)
	feed.applyDemandChange(in)
	if !kis.hasSymbol(master[n-1]) || ls.hasSymbol(master[n-1]) || !ls.hasSymbol(master[0]) ||
		len(kis.registrations()) != 40 || feed.demand.pendingMoves.Load() != 0 {
		t.Fatalf("free capacity was not reclaimed: KIS=%v LS=%v", kis.symbolSnapshot(), ls.symbolSnapshot())
	}
	// A watch symbol turning into a live bot needs a second registration.
	// A full KIS session cannot consume its reserved desk slot for that book.
	in.botDomestic = []string{codes[2]}
	in.botLive = map[string]bool{"kr:" + codes[2]: true}
	feed.applyDemandChange(in)
	if len(kis.registrations()) > 40 || !kis.hasSymbol(master[2]) || !kis.quotes.isLive("kr:"+codes[2]) {
		t.Fatalf("live promotion exceeded KIS capacity: KIS=%d LS=%v", len(kis.registrations()), ls.symbolSnapshot())
	}
}

func TestSWP13RunningWatchbotDisplacesLowerPriorityWatchlist(t *testing.T) {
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
	n := testKISSymbolCap + 2
	master, codes := krCodes(1, n)
	feed.demand.lookup = newDemandLookup(master, nil)
	in := demandInputs{watchDomestic: codes[:n-1]}
	feed.applyDemandChange(in)
	if len(kis.symbolSnapshot()) != testKISSymbolCap || !ls.hasSymbol(master[n-2]) {
		t.Fatal("control: cap+1 watchlist symbols must use the KIS cap + LS 1")
	}
	bot := master[n-1]
	in.botDomestic = codes[n-1:]
	in.botLive = map[string]bool{"kr:" + bot.Shcode: true}
	check := func(t *testing.T, wantLS int) {
		t.Helper()
		if !kis.hasSymbol(bot) || !kis.quotes.isLive("kr:"+bot.Shcode) || ls.hasSymbol(bot) ||
			len(kis.registrations()) != 40 || len(ls.symbolSnapshot()) != wantLS || feed.demand.overflow.Load() != 0 {
			t.Errorf("live bot must take KIS trade+book slots: KIS=%v LS=%v registrations=%d",
				kis.symbolSnapshot(), ls.symbolSnapshot(), len(kis.registrations()))
		}
	}
	feed.applyDemandChange(in)
	t.Run("new_live_bot", func(t *testing.T) { check(t, 3) })
	// Opening two slots must not let earlier LS watchlist overflow beat the bot.
	in.watchDomestic = codes[2 : n-1]
	feed.applyDemandChange(in)
	t.Run("after_two_removals", func(t *testing.T) { check(t, 1) })
	// An unchanged demand does not release/re-add either provider's symbols.
	beforeKIS, beforeLS := kis.symbolSnapshot(), ls.symbolSnapshot()
	added, pending, removed := feed.applyDemandChange(in)
	if added != 0 || pending != 0 || removed != 0 ||
		!reflect.DeepEqual(beforeKIS, kis.symbolSnapshot()) || !reflect.DeepEqual(beforeLS, ls.symbolSnapshot()) {
		t.Fatal("unchanged demand moved symbols")
	}
}

func TestSWP13KISLastValueSurvivesCloseMidnightAndFailedReceive(t *testing.T) {
	bus, _ := observationTestBus(t, nil)
	root := t.TempDir()
	writer, err := OpenLastKnownWriter(root)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	bus.lastKnown = writer
	symbol := krSymbol("009150")
	shard := NewKISShard(1, Config{FeedMode: "unified"}, kisKey{ID: kisOrderKeyID}, nil, []Symbol{symbol}, nil, bus,
		func() string { return sessionLabel(KrxAftermarket, NxtAfter, 19*3600) })
	frame, err := shard.kisFrameFromRecord(kisDomesticTradeTR, map[string]string{
		"MKSC_SHRN_ISCD": symbol.Shcode, "STCK_CNTG_HOUR": "195959", "STCK_PRPR": "320000", "CNTG_VOL": "1", "BSOP_DATE": "20261201",
	})
	if err != nil {
		t.Fatal(err)
	}
	// A real accepted KIS frame reaches the same durable writer as LS.
	if err := shard.handleFrame(context.Background(), 1, nil, frame.trCd, frame.header, frame.body, time.Now()); err != nil {
		t.Fatal(err)
	}
	writer.flush()
	if len(writer.latest) != 1 {
		t.Fatalf("KIS record not persisted: %v", writer.latest)
	}
	var saved lastKnownRecord
	for _, record := range writer.latest {
		saved = record
	}
	if saved.PriceDate != "2026-12-01" || saved.Payload["source"] != providerKIS || saved.QuoteAxis != "unified" || saved.Payload["price"] != "320000" ||
		saved.Payload["session_code"] != "nxt_after" || saved.Payload["session"] != "KRX + NXT 애프터마켓" {
		t.Fatalf("KIS source/axis/value lost: %+v", saved)
	}
	if _, _, err := shard.decodeKIS([]byte("0|H0UNCNT0|1|broken")); err == nil {
		t.Fatal("malformed receive was accepted")
	}
	writer.Close()
	// Neither 23:00 after close nor the next date deletes or re-dates a record.
	tradingDay, err := time.ParseInLocation("2006-01-02", saved.PriceDate, kstZone)
	if err != nil {
		t.Fatal(err)
	}
	for _, hour := range []int{23, 24} {
		restored, err := OpenLastKnownWriter(root)
		if err != nil {
			t.Fatal(err)
		}
		restored.now = func() time.Time { return tradingDay.Add(time.Duration(hour) * time.Hour) }
		record := restored.latest[saved.key()]
		if record.PriceDate != saved.PriceDate || record.ObservedAt != saved.ObservedAt ||
			record.Payload["price"] != "320000" || record.QuoteAxis != "unified" {
			t.Fatalf("last value changed after close/date rollover: %+v", record)
		}
		restored.Close()
	}
}

func TestSWP13USDeskDemandRegistersAndPublishesGSH(t *testing.T) {
	bus, hook := observationTestBus(t, nil)
	aapl := usSymbol("NAS", "AAPL")
	shard := NewShard(0, Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified"}, "fixture-token", []Symbol{aapl}, bus, nil, false)
	feed := newFeed(Config{}, bus, kstZone)
	shards := []*Shard{shard}
	feed.shards.Store(&shards)
	if subs := shard.registrations(); len(subs) != 1 || subs[0].TrCd != "GSC" {
		t.Fatalf("no demand control: %v", subs)
	}
	path := filepath.Join(t.TempDir(), "desk-orderbook-demand.json")
	now := time.Now()
	writeDemandFile(t, path, `{"schema_version":1,"symbols":{"us:AAPL":"`+now.Add(time.Minute).Format(time.RFC3339)+`"}}`)
	feed.applyDeskOrderbookDemand(LoadDeskOrderbookDemand(path, now))
	subs := shard.registrations()
	if len(subs) != 2 || subs[1] != (Sub{"GSH", aapl.RealtimeKey}) {
		t.Fatalf("GSH demand not registered: %v", subs)
	}
	client, peer := observationPair(t)
	if _, err := shard.sendRegistration(context.Background(), client, 1, nil, subs[1]); err != nil {
		t.Fatal(err)
	}
	_, raw, err := peer.ReadMessage()
	if err != nil || !strings.Contains(string(raw), `"tr_cd":"GSH"`) {
		t.Fatalf("GSH wire write: %s %v", raw, err)
	}
	fixture := observationFixture(t, "GSH")
	// Keep the official price/quantity fields, use the subscribed identity and
	// a regular-session clock for this synthetic delivery.
	fixture.Response.Header["tr_key"] = aapl.RealtimeKey
	fixture.Response.Body["symbol"] = aapl.Shcode
	fixture.Response.Body["loctime"] = "100000"
	hook.mu.Lock()
	hook.pipelineErr = errors.New("fixture publish failure")
	hook.mu.Unlock()
	if err := shard.handleFrame(context.Background(), 1, nil, "GSH", fixture.Response.Header, fixture.Response.Body, now); err != nil {
		t.Fatal(err)
	}
	if shard.obticks.Load() != 0 {
		t.Fatal("failed publication counted as success")
	}
	hook.mu.Lock()
	hook.pipelineErr = nil
	hook.published = nil
	hook.mu.Unlock()
	if err := shard.handleFrame(context.Background(), 1, nil, "GSH", fixture.Response.Header, fixture.Response.Body, now); err != nil {
		t.Fatal(err)
	}
	if shard.obticks.Load() != 1 || len(hook.published) != 1 {
		t.Fatalf("GSH not published: ticks=%d publications=%v", shard.obticks.Load(), hook.published)
	}
}
