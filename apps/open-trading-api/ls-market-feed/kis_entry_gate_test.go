package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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
		{Shcode: "000070", Market: "kospi", SecurityGroup: "08", ETFGubun: "1"},
		{Shcode: "000080", Market: "kosdaq", SecurityGroup: "01", ETFGubun: "0", IsSpac: true},
		{Shcode: "000030", Market: "kospi", SecurityGroup: "ST", ETFGubun: "1"}, // ETF marker wins over ST
		{Shcode: "000040", Market: "kospi", SecurityGroup: "15", ETFGubun: "2"}, // ETN
		{Shcode: "000010", Market: "kosdaq", SecurityGroup: "ST", ETFGubun: " ", IsSpac: true},
		{Shcode: "005935", Market: "kospi", SecurityGroup: "ST", ETFGubun: " "}, // preferred stock
		{Shcode: "005935", Market: "kospi", SecurityGroup: "01", ETFGubun: "0"},
		{Shcode: "000020", Market: "us-nasdaq", SecurityGroup: "ST", ETFGubun: " "},
		{Shcode: "000?30", Market: "kospi", SecurityGroup: "ST", ETFGubun: " "},
		{Shcode: "00040", Market: "kospi", SecurityGroup: "ST", ETFGubun: " "},
		{Shcode: "000050", Market: "kospi", SecurityGroup: "RT", ETFGubun: " "},
	})
	if !reflect.DeepEqual(candidates, map[string][]string{"kospi": {"000660", "005930"}, "kosdaq": {"035900"}}) {
		t.Fatalf("catalog selection: %v", candidates)
	}
}

func TestP8U25ObservedCatalogRegistersAndReplacesRepresentatives(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LS_FEED_DATA_ROOT", filepath.Join(root, "us"))
	kr := filepath.Join(root, "kr")
	if err := os.MkdirAll(kr, 0755); err != nil {
		t.Fatal(err)
	}
	// Three preserved samples from intraday-catalog-20261014.json, not a live read.
	if err := os.WriteFile(filepath.Join(kr, "symbols.json"), []byte(`[
		{"code":"005930","name":"삼성전자","market":"KOSPI","security_group":"ST","etf_gubun":" ","is_spac":false},
		{"code":"000660","name":"SK하이닉스","market":"KOSPI","security_group":"ST","etf_gubun":" ","is_spac":false},
		{"code":"086520","name":"에코프로","market":"KOSDAQ","security_group":"ST","etf_gubun":" ","is_spac":false}
	]`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kr, "kis-master-date.txt"), []byte("20261014"), 0600); err != nil {
		t.Fatal(err)
	}
	symbols, err := FetchUniverse(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	candidates := kisMarketCandidates(symbols)
	if !reflect.DeepEqual(candidates, map[string][]string{"kospi": {"000660", "005930"}, "kosdaq": {"086520"}}) {
		t.Fatalf("observed catalog selection: %v", candidates)
	}
	s, _ := p3jShard(t)
	s.kis.entry = newKISEntryState(candidates)
	s.resetKISEntry("20261014")
	want := []Sub{{"H0STCNI0", "fixture-private-id"}, {"H0GSCNI0", "fixture-private-id"},
		{kisVITR, "20261014"}, {kisMarketTR, "000660"}, {kisMarketTR, "086520"}}
	if got := s.registrations(); !reflect.DeepEqual(got, want) {
		t.Fatalf("observed catalog registrations: %v", got)
	}
	// Both halt signals rotate/exhaust the raw KIS candidates without promotion.
	for _, body := range []map[string]any{
		{"MKSC_SHRN_ISCD": "000660", "TRHT_YN": "Y"},
		{"MKSC_SHRN_ISCD": "005930", "ISCD_STAT_CLS_CODE": "58"},
	} {
		if err := s.handleKISEntryFrame(context.Background(), kisMarketTR, body, time.Now()); err != nil {
			t.Fatal(err)
		}
		if body["MKSC_SHRN_ISCD"] == "000660" {
			want[3].TrKey = "005930"
		} else {
			want = append(want[:3], want[4:]...)
		}
		if got := s.registrations(); !reflect.DeepEqual(got, want) {
			t.Fatalf("halt replacement registrations: %v", got)
		}
		for market, state := range s.kis.entry.markets {
			if state.State != "unconfirmed" || state.Measured {
				t.Fatalf("unmeasured market promoted: %s %+v", market, state)
			}
		}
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
