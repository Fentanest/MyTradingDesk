package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func krCodes(from, count int) ([]Symbol, []string) {
	symbols := []Symbol{}
	codes := []string{}
	for i := from; i < from+count; i++ {
		code := fmt.Sprintf("%06d", i)
		symbols = append(symbols, krSymbol(code))
		codes = append(codes, code)
	}
	return symbols, codes
}

func TestPlanSessionsFillInOrderAndHonourPins(t *testing.T) {
	master, codes := krCodes(1, 300)
	lookup := newDemandLookup(master, nil)
	kinds := []string{"trade", "quote", "vi"}
	specs := []sessionSpec{
		{Key: "ls:0", Budget: lsSessionSubscriptionBudget},
		{Key: "ls:1", Budget: lsSessionSubscriptionBudget},
		{Key: "ls:1", Budget: lsSessionSubscriptionBudget},
	}
	pins := map[string]string{"kr:" + codes[0]: "ls:1", "kr:" + codes[1]: "ls:9"}
	plan := planSessions(lookup, demandInputs{watchDomestic: codes[:250]}, kinds, "unified", 5, specs, pins)

	if plan.Sessions[1].Symbols[0].Shcode != codes[0] {
		t.Fatalf("pinned symbol must land on its key first: %+v", plan.Sessions[1].Symbols[0])
	}
	if len(plan.PinnedMissed) != 1 || plan.PinnedMissed[0] != "kr:"+codes[1] {
		t.Fatalf("pin to an absent key must be reported: %v", plan.PinnedMissed)
	}
	for i, session := range plan.Sessions {
		if session.Registrations > lsSessionSubscriptionBudget {
			t.Fatalf("session %d over budget: %d", i, session.Registrations)
		}
	}
	if len(plan.Symbols) != 250 || len(plan.Overflow) != 0 {
		t.Fatalf("250 symbols fit in 3 sessions: subscribed=%d overflow=%d", len(plan.Symbols), len(plan.Overflow))
	}
	// LS 호가 방식 B (9/24): a non-live symbol takes one slot (trade only).
	if first := lsSessionSubscriptionBudget - 5; len(plan.Sessions[0].Symbols) != first {
		t.Fatalf("session 0 must fill first: %d, want %d", len(plan.Sessions[0].Symbols), first)
	}
}

func TestPlanSessionsReportsOverflowWhenEveryKeyIsFull(t *testing.T) {
	master, codes := krCodes(1, 300)
	plan := planSessions(newDemandLookup(master, nil), demandInputs{watchDomestic: codes},
		[]string{"trade", "quote"}, "unified", 0,
		[]sessionSpec{{Key: "ls:0", Budget: lsSessionSubscriptionBudget}}, nil)
	if len(plan.Symbols) != lsSessionSubscriptionBudget || len(plan.Overflow) != 300-lsSessionSubscriptionBudget {
		t.Fatalf("subscribed=%d overflow=%d", len(plan.Symbols), len(plan.Overflow))
	}
}

func TestAssignmentsFileAcceptsOnlyKnownShapes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subscription-assignments.json")
	writeDemandFile(t, path, `{"schema_version":1,"assignments":{"kr:005930":"ls:1","us:AAPL":"ls:2","@KR":"ls:1","kr:000660":"kis:1","kr:035420":"kiwoom:1"}}`)
	pins := LoadAssignments(path)
	// KIS keys are valid targets since F1 B; unknown providers and special tickers are not.
	if len(pins) != 3 || pins["kr:005930"] != "ls:1" || pins["us:AAPL"] != "ls:2" || pins["kr:000660"] != "kis:1" {
		t.Fatalf("pins=%v", pins)
	}
	writeDemandFile(t, path, `{"schema_version":2,"assignments":{"kr:005930":"ls:1"}}`)
	if len(LoadAssignments(path)) != 0 {
		t.Fatal("unknown schema must be ignored")
	}
}

func TestKeyReportsGroupSessionsAndCountSlots(t *testing.T) {
	cfg := Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified", MarketStatus: true}
	system := NewShard(0, cfg, "t0", []Symbol{krSymbol("005930")}, nil, func() string { return "본장" }, true)
	system.keyID = orderKeyID
	system.quotes.setDesk([]string{"kr:005930"}) // a desk has it open
	extra := NewShard(1, cfg, "t1", []Symbol{krSymbol("000660"), usSymbol("NAS", "AAPL")}, nil, func() string { return "본장" }, false)
	extra.keyID = "ls:1"
	extra.quotes.setLive("kr:000660", true)
	feed := newFeed(cfg, nil, kstZone)
	shards := []*Shard{system, extra}
	feed.shards.Store(&shards)
	feed.demand.keys = []feedKeyStatus{
		{ID: orderKeyID, Name: "주문 키", Order: true, Active: true, SessionLimit: feedSessionBudget, SessionSubscriptionBudget: lsSessionSubscriptionBudget},
		{ID: "ls:1", Name: "LS#1", Active: true, SessionLimit: lsSessionsPerKey, SessionSubscriptionBudget: lsSessionSubscriptionBudget},
	}
	feed.demand.lastInputs = demandInputs{
		botDomestic: []string{"000660"}, botLive: map[string]bool{"kr:000660": true},
		pins: map[string]string{"us:AAPL": "ls:1"},
	}
	reports := feed.keyReports()
	if len(reports) != 2 || reports[0].SessionsUsed != 1 || reports[1].SessionsUsed != 1 {
		t.Fatalf("reports=%+v", reports)
	}
	s0 := reports[0].Sessions[0]
	if s0.Role != "system" || s0.TradeSlots != 1 || s0.OrderbookSlots != 1 || s0.MarketSlots < 1 || s0.DeskOrderbook != "kr:005930" {
		t.Fatalf("system session slots: %+v", s0)
	}
	s1 := reports[1].Sessions[0]
	// LS 호가 방식 B: only the live-bot symbol carries the orderbook.
	if s1.TradeSlots != 2 || s1.OrderbookSlots != 1 || s1.MarketSlots != 0 || len(s1.Symbols) != 2 {
		t.Fatalf("key session slots: %+v", s1)
	}
	var hynix, apple feedKeySymbol
	for _, symbol := range s1.Symbols {
		if symbol.Code == "000660" {
			hynix = symbol
		} else {
			apple = symbol
		}
	}
	if !hynix.Bot || !hynix.Live || apple.Pinned != "ls:1" {
		t.Fatalf("bot/live/pin flags: %+v %+v", hynix, apple)
	}
	raw := feed.demandStatus()["keys"]
	var decoded []map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || len(decoded) != 2 {
		t.Fatalf("keys status is not a JSON array: %v %s", err, raw)
	}
}

func TestKeyReportsIncludeOnlySafeNoticeSummary(t *testing.T) {
	const htsID = "fixture-hts-private"
	const account = "fixture-account-private"
	feed := newFeed(Config{KISHTSID: htsID}, nil, kstZone)
	ls := NewShard(0, Config{}, "token", nil, nil, nil, true)
	ls.keyID = orderKeyID
	kis := NewKISShard(1, Config{KISHTSID: htsID}, kisKey{ID: kisOrderKeyID, SharedWithOrder: true},
		nil, nil, nil, nil, nil)
	feed.demand.keys = []feedKeyStatus{
		{ID: orderKeyID, SessionSubscriptionBudget: lsSessionSubscriptionBudget},
		{ID: kisOrderKeyID, SessionSubscriptionBudget: kisOrderSymbolBudget},
	}
	shards := []*Shard{ls, kis}
	feed.shards.Store(&shards)
	at := time.UnixMilli(1_700_000_000_000)
	for _, shard := range shards {
		shard.beginNotices(context.Background(), at)
	}
	ackAllLSAccountTRs(ls, at)
	ls.publishNotice(context.Background(), "SC1", map[string]any{"account": account}, at.Add(time.Second))
	kis.noticeACK(context.Background(), "H0STCNI0", true, at)
	kis.noticeACK(context.Background(), "H0GSCNI0", true, at)
	reports := feed.keyReports()
	if reports[0].FillNotice == nil || reports[0].FillNotice.SessionState != "registered" ||
		reports[0].FillNotice.LastNoticeAt != at.Add(time.Second).UnixMilli() ||
		reports[1].FillNotice == nil || len(reports[1].FillNotice.TRCds) != kisOrderNoticeSlots ||
		reports[1].SessionSubscriptionBudget != 38 || reports[1].Sessions[0].MarketSlots != 0 ||
		reports[1].Sessions[0].Registrations != kisOrderNoticeSlots ||
		reports[0].Sessions[0].Registrations != len(lsAccountTROrder)+1 || reports[0].Sessions[0].MarketSlots != 1 ||
		len(reports[0].FillNotice.TRCds) != len(lsAccountTROrder) {
		t.Fatalf("notice summary or budget: %+v", reports)
	}
	raw, err := json.Marshal(reports)
	if err != nil || strings.Contains(string(raw), htsID) || strings.Contains(string(raw), account) {
		t.Fatalf("secret entered key report: err=%v", err)
	}
}

func TestDemandChangeUsesThePinnedKeySessionAndCountsMoves(t *testing.T) {
	cfg := Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified"}
	system := NewShard(0, cfg, "t0", []Symbol{krSymbol("000001")}, nil, func() string { return "본장" }, true)
	system.keyID = orderKeyID
	extra := NewShard(1, cfg, "t1", []Symbol{krSymbol("000002")}, nil, func() string { return "본장" }, false)
	extra.keyID = "ls:1"
	feed := newFeed(cfg, nil, kstZone)
	shards := []*Shard{system, extra}
	feed.shards.Store(&shards)
	master, _ := krCodes(1, 10)
	feed.demand.lookup = newDemandLookup(master, nil)
	in := demandInputs{
		watchDomestic: []string{"000001", "000002", "000003"},
		pins:          map[string]string{"kr:000003": "ls:1", "kr:000001": "ls:1"},
	}
	added, pending, removals := feed.applyDemandChange(in)
	if added != 1 || pending != 0 || removals != 0 || !extra.hasSymbol(krSymbol("000003")) {
		t.Fatalf("added=%d pending=%d removals=%d extra has 000003=%v", added, pending, removals, extra.hasSymbol(krSymbol("000003")))
	}
	// 9/24: a pin to a key with a running session moves now, not at reconnect.
	if !extra.hasSymbol(krSymbol("000001")) || system.hasSymbol(krSymbol("000001")) || feed.demand.pendingMoves.Load() != 0 {
		t.Fatalf("000001 must move to ls:1 now: extra=%v system=%v pending=%d",
			extra.hasSymbol(krSymbol("000001")), system.hasSymbol(krSymbol("000001")), feed.demand.pendingMoves.Load())
	}
	// A pin to a key with no running session still waits for the reconnect.
	in.pins["kr:000002"] = "ls:2"
	feed.applyDemandChange(in)
	if feed.demand.pendingMoves.Load() != 1 || !extra.hasSymbol(krSymbol("000002")) {
		t.Fatalf("pin to a closed key must stay pending: %d", feed.demand.pendingMoves.Load())
	}
}

// F1 A1: the investor TRs ride on the system session, so the order key keeps
// its second feed session for symbols.
func TestSystemSessionCarriesInvestorTargets(t *testing.T) {
	targets := SelectInvestorTargets(csv(defaultInvestorTargets))
	if len(targets) == 0 {
		t.Fatal("default investor targets")
	}
	system := NewShard(0, Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified", MarketStatus: true}, "fixture", nil, nil, func() string { return "본장" }, true)
	system.attachInvestors(Config{InvestorValueScale: 1, InvestorVolumeScale: 1}, targets)
	investorRows := 0
	for _, sub := range system.registrations() {
		if investorTRs[sub.TrCd] {
			investorRows++
		}
	}
	if investorRows != len(targets) {
		t.Fatalf("system session carries %d investor rows, want %d", investorRows, len(targets))
	}
	if system.isInvestor() {
		t.Fatal("a system session with investor rows must still count as a symbol session")
	}
	if len(system.registrations()) > lsSessionSubscriptionBudget {
		t.Fatal("market-wide rows must fit the session budget")
	}
}

// The UI lists symbols that fit no session so the user can move them to a key
// with room.
func TestDemandStatusListsOverflowSymbols(t *testing.T) {
	feed := &Feed{}
	shards := []*Shard{}
	feed.shards.Store(&shards)
	master, codes := krCodes(1, 220)
	plan := planSessions(newDemandLookup(master, nil), demandInputs{watchDomestic: codes}, []string{"trade", "quote"}, "unified", 0,
		[]sessionSpec{{Key: "ls:0", Budget: 200}}, nil)
	feed.recordDemandPlan(newDemandLookup(master, nil), demandInputs{watchDomestic: codes}, plan, 0, nil, nil)
	var listed []string
	if err := json.Unmarshal([]byte(feed.demandStatus()["demand_overflow_list"]), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 20 || listed[0] != "kr:"+codes[200] {
		t.Fatalf("overflow list=%v", listed)
	}
}
