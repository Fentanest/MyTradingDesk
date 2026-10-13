package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func p3jShard(t *testing.T) (*Shard, *RedisBus) {
	t.Helper()
	bus, _ := observationTestBus(t, nil)
	s := NewKISShard(1, Config{FeedMode: "unified", KISHTSID: "fixture-private-id"}, kisKey{ID: kisOrderKeyID, Active: true, SharedWithOrder: true}, nil, nil, nil, bus, nil)
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261005"}
	}
	s.kis.entry = newKISEntryState(map[string][]string{"kospi": {"005930", "000660"}, "kosdaq": {"035900"}})
	s.resetKISEntry(s.kisBusinessDate())
	return s, bus
}

func TestP3JRegistrationDateBudgetAndPublicSlots(t *testing.T) {
	s, _ := p3jShard(t)
	subs := s.registrations()
	if len(subs) != 5 || subs[2] != (Sub{kisVITR, "20261005"}) || subs[3] != (Sub{kisMarketTR, "005930"}) {
		t.Fatalf("safety registration order: %v", subs)
	}
	f := newFeed(Config{}, s.bus, kstZone)
	shards := []*Shard{s}
	f.shards.Store(&shards)
	f.demand.keys = []feedKeyStatus{{ID: kisOrderKeyID, Provider: providerKIS}}
	raw, _ := json.Marshal(f.keyReports())
	if strings.Contains(string(raw), "fixture-private-id") || !strings.Contains(string(raw), kisVITR) || !strings.Contains(string(raw), "H0STCNI0") {
		t.Fatalf("public slots: %s", raw)
	}
	if len(subs)+35 != s.subscriptionBudget() {
		t.Fatal("VI and market slots did not reduce symbol capacity to 35")
	}
	dropped := false
	s.kis.dropConn = func() { dropped = true }
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261006"}
	}
	f.refreshKISEntryDate()
	if !dropped || s.kisSafetySubscriptions()[0].TrKey != "20261006" {
		t.Fatal("business date did not retire old registration")
	}
	var safety marketdata.EntrySafety
	if err := json.Unmarshal([]byte(f.entrySafetyStatus(time.Now())), &safety); err != nil {
		t.Fatal(err)
	}
	for _, axis := range []string{"krx", "nxt", "unified"} {
		if safety.VI[axis].State != "unconfirmed" || safety.VI[axis].Measured {
			t.Fatal("unmeasured safety promoted")
		}
	}
	if publicRegistration(Sub{"US3", "U005930   "}).TRID != "US3" {
		t.Fatal("LS TR ID omitted")
	}
}

func TestP3JSafetyFramesLatchHaltAndReplaceRepresentative(t *testing.T) {
	s, _ := p3jShard(t)
	now := time.Now()
	deliver := func(tr, payload string) {
		t.Helper()
		frames, _, err := s.decodeKIS([]byte("0|" + tr + "|001|" + payload))
		if err != nil || len(frames) != 1 {
			t.Fatalf("decode: %v", err)
		}
		if err = s.handleFrame(context.Background(), 0, nil, tr, frames[0].header, frames[0].body, now); err != nil {
			t.Fatal(err)
		}
	}
	deliver(kisVITR, "20261005^005930^fixture^1^Y^000000^093000^1^70000^69000^1^69000^1^1^N")
	if s.kis.entry.vi.LastReceivedAt == 0 || s.kis.entry.vi.Measured || s.kis.entry.vi.State != "unconfirmed" {
		t.Fatal("receipt was confused with live verification")
	}
	deliver(kisVITR, "20261005^005930^fixture^1^N^093200^093000^1^70000^69000^1^69000^1^1^N")
	for _, code := range []string{"387", "397", "388", "398", "174", "175", "182", "184", "185", "164", "112"} {
		deliver(kisMarketTR, "005930^N^^"+code+"^^^^^N^N^")
		snap := s.kis.entry.snapshots["kospi"]
		if code == "388" && snap["sidecar"] != "on" {
			t.Fatal("sell release cleared buy sidecar")
		}
		if code == "398" && snap["sidecar"] != "off" {
			t.Fatal("both sidecars released")
		}
		if (code == "174" || code == "182" || code == "184") && snap["circuit"] != "on" {
			t.Fatal("circuit activation")
		}
		if (code == "175" || code == "185") && snap["circuit"] != "off" {
			t.Fatal("circuit release")
		}
	}
	if s.kis.entry.snapshots["kospi"]["temporary_halt"] != "on" {
		t.Fatal("invented temporary halt release")
	}
	deliver(kisMarketTR, "005930^Y^^^^^^58^N^N^")
	if s.kisSafetySubscriptions()[1].TrKey != "000660" {
		t.Fatal("halted representative not replaced")
	}
	s.resetKISEntry("20261005")
	if s.kis.entry.vi.LastReceivedAt != 0 || s.kis.entry.markets["kospi"].State != "unconfirmed" {
		t.Fatal("reconnect retained receive confirmation")
	}
	if _, _, err := s.decodeKIS([]byte("0|H0STVIC0|001|bad")); err == nil {
		t.Fatal("malformed VI accepted")
	}
}

func TestP3JRepresentativesReuseKISCatalog(t *testing.T) {
	candidates := kisMarketCandidates([]Symbol{
		{Shcode: "005930", Market: "kospi", SecurityGroup: "01", ETFGubun: "0"},
		{Shcode: "000660", Market: "kospi", SecurityGroup: "01", ETFGubun: "0"},
		{Shcode: "035900", Market: "kosdaq", SecurityGroup: "01", ETFGubun: "0"},
		{Shcode: "000001", Market: "kospi", SecurityGroup: "08", ETFGubun: "1"},
		{Shcode: "000002", Market: "kosdaq", SecurityGroup: "01", ETFGubun: "0", IsSpac: true},
	})
	if len(candidates["kospi"]) != 2 || candidates["kospi"][0] != "000660" || len(candidates["kosdaq"]) != 1 {
		t.Fatalf("catalog selection: %v", candidates)
	}
}

func TestP3JF1BuyOnlySidecarRelease(t *testing.T) {
	snap := map[string]string{}
	applyKISMarketCode(snap, "397")
	if snap["sidecar"] != "on" {
		t.Fatal("buy activation did not activate combined sidecar")
	}
	applyKISMarketCode(snap, "398")
	if snap["sidecar"] != "off" || snap["sidecar_buy"] != "off" || snap["sidecar_sell"] != "" {
		t.Fatalf("buy-only release: %v", snap)
	}
}

func TestP3JF1UnknownCalendarKeepsConnection(t *testing.T) {
	s, bus := p3jShard(t)
	f := newFeed(Config{}, bus, kstZone)
	shards := []*Shard{s}
	f.shards.Store(&shards)
	drops := 0
	s.kis.dropConn = func() { drops++ }
	s.connected.Store(true)
	s.kis.lastReceivedAt.Store(123)
	s.kis.entry.vi = marketdata.EntryConfirmation{State: "confirmed", Measured: true}
	s.kis.entry.markets["kospi"] = s.kis.entry.vi
	s.domesticSession = func() SessionState { return SessionState{CalendarState: "Unknown"} }
	f.refreshKISEntryDate()
	var safety marketdata.EntrySafety
	if err := json.Unmarshal([]byte(f.entrySafetyStatus(time.Now())), &safety); err != nil {
		t.Fatal(err)
	}
	if !safety.Connected || safety.LastReceivedAt != 123 || safety.BusinessDate != "20261005" ||
		safety.VI["krx"].State != "unconfirmed" || safety.VI["krx"].Measured ||
		safety.Markets["krx:kospi"].State != "unconfirmed" || safety.Markets["krx:kospi"].Measured {
		t.Fatalf("calendar uncertainty changed connection or retained confirmation: %+v", safety)
	}
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261005"}
	}
	f.refreshKISEntryDate()
	if drops != 0 || s.kisSafetySubscriptions()[0].TrKey != "20261005" || s.kis.lastReceivedAt.Load() != 123 {
		t.Fatalf("same-day calendar recovery dropped socket: drops=%d", drops)
	}
}

func TestP3JF1HaltsResetOnlyOnNewBusinessDate(t *testing.T) {
	s, _ := p3jShard(t)
	snap := map[string]string{}
	for _, code := range []string{"164", "174", "397"} {
		applyKISMarketCode(snap, code)
	}
	s.kis.entry.snapshots["kospi"] = snap
	s.resetKISEntry("20261005")
	s.resetKISEntry("")
	s.resetKISEntry("20261005")
	snap = s.kis.entry.snapshots["kospi"]
	if snap["temporary_halt"] != "on" || snap["circuit"] != "on" || snap["sidecar"] != "on" {
		t.Fatalf("same-day reconnect or unknown calendar cleared halts: %v", snap)
	}
	f := newFeed(Config{}, s.bus, kstZone)
	shards := []*Shard{s}
	f.shards.Store(&shards)
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261006"}
	}
	f.refreshKISEntryDate()
	if len(s.kis.entry.snapshots) != 0 || s.kis.entry.date != "20261006" {
		t.Fatalf("new business day retained halts: %+v", s.kis.entry.snapshots)
	}
}

func TestP3JF1ConcurrentShardRepresentatives(t *testing.T) {
	// Two sessions receive the same halt events while each registration reader
	// follows its session's replacement. All publishing uses the mock Redis hook.
	codes := make([]string, 33)
	for i := range codes {
		codes[i] = fmt.Sprintf("%06d", i+1)
	}
	candidates := map[string][]string{"kospi": codes}
	shards := make([]*Shard, 2)
	for i := range shards {
		shards[i], _ = p3jShard(t)
		shards[i].kis.entry = newKISEntryState(candidates)
		shards[i].resetKISEntry("20261005")
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, s := range shards {
		wg.Add(1)
		go func(s *Shard) {
			defer wg.Done()
			<-start
			for _, code := range codes[:len(codes)-1] {
				if err := s.handleKISEntryFrame(context.Background(), kisMarketTR,
					map[string]any{"MKSC_SHRN_ISCD": code, "TRHT_YN": "Y"}, time.Now()); err != nil {
					t.Error(err)
					return
				}
				_ = s.kisSafetySubscriptions()
			}
		}(s)
	}
	close(start)
	wg.Wait()
	if len(candidates["kospi"]) != len(codes) {
		t.Fatal("shard mutated shared catalog candidates")
	}
	for _, s := range shards {
		if subs := s.kisSafetySubscriptions(); len(subs) != 2 || subs[1].TrKey != codes[len(codes)-1] {
			t.Fatalf("session failed to rotate independently: %v", subs)
		}
	}
}
