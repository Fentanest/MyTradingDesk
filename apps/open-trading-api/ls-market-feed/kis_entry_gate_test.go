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
	seedKISNXT(s.kis.entry, "20261005", "005930", "035900")
	s.resetKISEntry(s.kisBusinessDate())
	return s, bus
}

func Test6B4FixedKISRegistrations(t *testing.T) {
	s, _ := p3jShard(t)
	subs := s.registrations()
	want := []Sub{{"H0STCNI0", "fixture-private-id"}, {"H0GSCNI0", "fixture-private-id"},
		{"H0STVIC0", "20261005"}, {"H0STMKO0", "005930"}, {"H0STMKO0", "035900"},
		{"H0NXVIC0", "20261005"}, {"H0NXMKO0", "005930"}, {"H0NXMKO0", "035900"},
		{"H0UNVIC0", "20261005"}, {"H0UNMKO0", "005930"}, {"H0UNMKO0", "035900"}}
	if !reflect.DeepEqual(subs, want) {
		t.Fatalf("safety registration order: %v", subs)
	}
	if kisSafetySlots != 9 || s.subscriptionBudget()-kisSafetySlots-kisOrderNoticeSlots != 29 {
		t.Fatalf("expected 9 safety slots and 29 dynamic slots, got safety=%d planning=%d notices=%d",
			kisSafetySlots, s.subscriptionBudget(), kisOrderNoticeSlots)
	}
}

func Test6B4ActiveVIRowsSurviveStartupAndReconnect(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	date := marketdata.TodayKST(time.Now())
	fields := []string{"nxt:005930", "unified:005930:2"}
	nxt := fmt.Sprintf(`{"axis":"nxt","shcode":"005930","business_date":%q,"source":"kis","active":"true"}`, date)
	unified := fmt.Sprintf(`{"axis":"unified","shcode":"005930","business_date":%q,"source":"kis","active":"true","kis_exch_cls_code":"2"}`, date)
	if err := rdb.HSet(ctx, viActiveKey, fields[0], nxt, fields[1], unified).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rdb.HDel(ctx, viActiveKey, fields...) })

	s := kisTestShard(nil, false)
	s.bus = &RedisBus{rdb: rdb}
	s.regInterval = time.Nanosecond
	s.kis.entry = newKISEntryState(map[string][]string{"kospi": {"005930"}, "kosdaq": {"035900"}})
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	}
	s.resetKISEntry(s.kisBusinessDate())
	for _, phase := range []string{"startup", "reconnect"} {
		t.Run(phase, func(t *testing.T) {
			client, peer := observationPair(t)
			done := make(chan error, 1)
			go func() { done <- s.serveConn(ctx, client) }()
			defer func() {
				_ = peer.Close()
				select {
				case <-done:
				case <-time.After(testWaitLimit(t)):
					t.Error("local KIS connection did not stop")
				}
			}()
			// Wait until this socket has sent its initial safety registrations.
			if err := peer.SetReadDeadline(time.Now().Add(testWaitLimit(t))); err != nil {
				t.Fatal(err)
			}
			for range s.kisSafetySubscriptions() {
				if _, _, err := peer.ReadMessage(); err != nil {
					t.Fatal(err)
				}
			}
			got, err := rdb.HMGet(ctx, viActiveKey, fields...).Result()
			if err != nil || !reflect.DeepEqual(got, []any{nxt, unified}) {
				t.Fatalf("existing same-day VI rows changed: %v, %v", got, err)
			}
		})
	}
}

func Test6B4OnlySymbolACKConfirmsNXTAndUnifiedVI(t *testing.T) {
	s, _ := p3jShard(t)
	s.beginKISSafetyGeneration(1)
	s.connected.Store(true)
	f := &Feed{}
	shards := []*Shard{s}
	f.shards.Store(&shards)
	now := time.Now()
	status := func() map[string]marketdata.EntryConfirmation {
		return marketdata.ParseEntrySafety(map[string]string{"entry_safety": f.entrySafetyStatus(now)}).VI
	}
	date := s.kisBusinessDate()
	for _, sub := range []Sub{{"H0NXVIC0", date}, {"H0UNVIC0", date}} {
		axis, _, _ := kisSafetyTR(sub.TrCd)
		if c := status()[axis]; c.State != "unconfirmed" || c.Measured || c.Reason != "waiting_for_registration_ack" {
			t.Fatalf("axis-wide VI %s before ACK = %+v", axis, c)
		}
		s.prepareKISSafetyRegistration(sub)
		// A symbol-key ACK cannot confirm a measured date-key axis.
		s.handleKISEntryACK(sub.TrCd, "005930", registerOK, now)
		if c := status()[axis]; c.State != "unconfirmed" || c.Measured || c.RegistrationAckAt != 0 {
			t.Fatalf("symbol-key ACK confirmed date-key axis %s: %+v", axis, c)
		}
		s.handleKISEntryACK(sub.TrCd, sub.TrKey, registerOK, now)
		c := status()[axis]
		if c.State != "unconfirmed" || c.Measured || c.LastConfirmedAt != 0 ||
			c.Reason != marketdata.KRXVIWaitingForSnapshot || c.RegistrationAckAt != now.UnixMilli() ||
			c.RegistrationRevision == 0 {
			t.Fatalf("axis-wide VI %s after date ACK = %+v", axis, c)
		}
	}
	s.connected.Store(false)
	for _, axis := range []string{"krx", "nxt", "unified"} {
		if c := status()[axis]; c.State != "unconfirmed" || c.Measured || c.Reason != "socket_disconnected" {
			t.Fatalf("disconnected axis %s = %+v", axis, c)
		}
	}
}

func TestP3JRegistrationDateAndPublicSlots(t *testing.T) {
	s, _ := p3jShard(t)
	f := newFeed(Config{}, s.bus, kstZone)
	shards := []*Shard{s}
	f.shards.Store(&shards)
	f.demand.keys = []feedKeyStatus{{ID: kisOrderKeyID, Provider: providerKIS}}
	raw, _ := json.Marshal(f.keyReports())
	if strings.Contains(string(raw), "fixture-private-id") || !strings.Contains(string(raw), "H0UNMKO0") || !strings.Contains(string(raw), "H0STCNI0") {
		t.Fatalf("public slots: %s", raw)
	}
	dropped := false
	s.kis.dropConn = func() { dropped = true }
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261006"}
	}
	f.refreshKISEntryDate()
	if !dropped {
		t.Fatal("business date did not retire old registration")
	}
	dateSubs := map[string]string{}
	for _, sub := range s.kisSafetySubscriptions() {
		if axis, vi, ok := kisSafetyTR(sub.TrCd); ok && vi {
			dateSubs[axis] = sub.TrKey
		}
	}
	for _, axis := range []string{"krx", "nxt", "unified"} {
		if dateSubs[axis] != "20261006" {
			t.Fatalf("%s date-key registration = %q, want 20261006 (%v)", axis, dateSubs[axis], dateSubs)
		}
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
	if vi := s.kis.entry.vi["krx"]; vi.LastReceivedAt == 0 || vi.Measured || vi.State != "unconfirmed" {
		t.Fatal("a VI frame without the registration ACK confirmed the axis")
	}
	deliver(kisVITR, "20261005^005930^fixture^1^N^093200^093000^1^70000^69000^1^69000^1^1^N")
	halted := false
	for _, code := range []string{"387", "397", "388", "398", "174", "175", "182", "184", "185", "164", "F06", "387", "112", "121"} {
		deliver(kisMarketTR, "005930^N^^"+code+"^^^^^N^N^")
		snap := s.kis.entry.snapshots["krx:kospi"]
		halted = halted || code == "164"
		if halted && snap["temporary_halt"] != "on" {
			t.Fatalf("temporary halt released by %s", code)
		}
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
	deliver(kisMarketTR, "005930^Y^^^^^^58^N^N^")
	if s.kisSafetySubscriptions()[1].TrKey != "000660" {
		t.Fatal("halted representative not replaced")
	}
	s.resetKISEntry("20261005")
	if s.kis.entry.vi["krx"].LastReceivedAt != 0 || s.kis.entry.markets["krx:kospi"].State != "unconfirmed" {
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
	seedKISNXT(s.kis.entry, "20261014", "000660", "086520")
	s.resetKISEntry("20261014")
	wantFor := func(krxKospi, krxKosdaq string) []Sub {
		want := []Sub{{"H0STCNI0", "fixture-private-id"}, {"H0GSCNI0", "fixture-private-id"}, {"H0STVIC0", "20261014"}}
		for _, code := range []string{krxKospi, krxKosdaq} {
			if code != "" {
				want = append(want, Sub{"H0STMKO0", code})
			}
		}
		want = append(want, Sub{"H0NXVIC0", "20261014"})
		for _, code := range []string{"000660", "086520"} {
			want = append(want, Sub{"H0NXMKO0", code})
		}
		want = append(want, Sub{"H0UNVIC0", "20261014"})
		for _, code := range []string{"000660", "086520"} {
			want = append(want, Sub{"H0UNMKO0", code})
		}
		return want
	}
	if got := s.registrations(); !reflect.DeepEqual(got, wantFor("000660", "086520")) {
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
		want := wantFor("", "086520")
		if body["MKSC_SHRN_ISCD"] == "000660" {
			want = wantFor("005930", "086520")
		}
		if got := s.registrations(); !reflect.DeepEqual(got, want) {
			t.Fatalf("halt replacement registrations: %v", got)
		}
		for market, state := range s.kis.entry.markets {
			if strings.HasSuffix(market, ":kospi") && (state.State != "unconfirmed" || state.Measured) {
				t.Fatalf("halted representative confirmed its market: %s %+v", market, state)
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
	s.kis.entry.vi["krx"] = marketdata.EntryConfirmation{State: "confirmed", Measured: true}
	s.kis.entry.markets["krx:kospi"] = s.kis.entry.vi["krx"]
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
	s.kis.entry.snapshots["krx:kospi"] = snap
	s.resetKISEntry("20261005")
	s.resetKISEntry("")
	s.resetKISEntry("20261005")
	snap = s.kis.entry.snapshots["krx:kospi"]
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
		seedKISNXT(shards[i].kis.entry, "20261005", codes[0], "")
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
	last := codes[len(codes)-1]
	want := []Sub{{"H0STVIC0", "20261005"}, {"H0STMKO0", last},
		{"H0NXVIC0", "20261005"}, {"H0NXMKO0", codes[0]},
		{"H0UNVIC0", "20261005"}, {"H0UNMKO0", codes[0]}}
	for _, s := range shards {
		if subs := s.kisSafetySubscriptions(); !reflect.DeepEqual(subs, want) {
			t.Fatalf("session failed to rotate independently: %v", subs)
		}
	}
}

// AU-W-GATE (decision 8): VI axis = registration ACK on the live socket, market
// operation axis = an MKO frame on the live socket. KRX VI ACK exposes only
// registration evidence, bound to the same date, generation and session.
func TestAUGateAxisConfirmationFollowsACKFrameAndSocket(t *testing.T) {
	s, _ := p3jShard(t)
	f := newFeed(Config{}, s.bus, kstZone)
	shards := []*Shard{s}
	f.shards.Store(&shards)
	now := time.Now()
	status := func() marketdata.EntrySafety {
		t.Helper()
		var out marketdata.EntrySafety
		if err := json.Unmarshal([]byte(f.entrySafetyStatus(now)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	deliver := func(sh *Shard, raw string) {
		t.Helper()
		frames, _, err := sh.decodeKIS([]byte(raw))
		if err != nil || len(frames) != 1 {
			t.Fatalf("decode %q: %v", raw, err)
		}
		if err := sh.handleFrame(context.Background(), 0, nil, frames[0].trCd, frames[0].header, frames[0].body, now); err != nil {
			t.Fatal(err)
		}
	}
	ack := func(sh *Shard, tr, key, rt, msgCd string) {
		deliver(sh, `{"header":{"tr_id":"`+tr+`","tr_key":"`+key+`","encrypt":"N"},"body":{"rt_cd":"`+rt+`","msg_cd":"`+msgCd+`","msg1":"SUBSCRIBE SUCCESS","output":{}}}`)
	}
	confirmed := func(c marketdata.EntryConfirmation) bool {
		return c.State == "confirmed" && c.Measured && c.LastConfirmedAt > 0
	}
	s.beginKISSafetyGeneration(1)
	s.connected.Store(true)
	s.prepareKISSafetyRegistration(Sub{kisVITR, "20261005"})
	if got := status(); confirmed(got.VI["krx"]) || confirmed(got.Markets["krx:kospi"]) {
		t.Fatalf("confirmed before ACK/MKO: %+v", got)
	}
	ack(s, "H0STVIC0", "20261004", "0", "OPSP0000") // previous business date key
	if status().VI["krx"].RegistrationAckAt != 0 {
		t.Fatal("ACK for another business date opened KRX verification")
	}
	ack(s, "H0STVIC0", "20261005", "0", "")
	if status().VI["krx"].RegistrationAckAt != 0 {
		t.Fatal("reply without the KIS success code opened KRX verification")
	}
	s.prepareKISSafetyRegistration(Sub{kisVITR, "20261005"})
	ack(s, "H0STVIC0", "20261005", "0", "OPSP0000")
	ack(s, "H0STMKO0", "005930", "0", "OPSP0000")
	got := status()
	if c := got.VI["krx"]; c.State != "unconfirmed" || c.Reason != marketdata.KRXVIWaitingForSnapshot ||
		c.RegistrationAckAt != now.UnixMilli() || c.RegistrationRevision == 0 ||
		confirmed(got.VI["nxt"]) || confirmed(got.Markets["krx:kospi"]) {
		t.Fatalf("VI ACK must open candidate verification only; MKO ACK confirms nothing: %+v", got)
	}
	deliver(s, "0|H0STMKO0|001|005930^N^^112^^^^00^N^N^1")
	if got = status(); !confirmed(got.Markets["krx:kospi"]) || confirmed(got.Markets["krx:kosdaq"]) || confirmed(got.Markets["nxt:kospi"]) {
		t.Fatalf("MKO frame must confirm only its axis and market: %+v", got)
	}
	// A NXT date-key ACK opens candidate verification only; the live NXT frame
	// goes to its own Redis field while the axis stays unconfirmed.
	s.prepareKISSafetyRegistration(Sub{"H0NXVIC0", "20261005"})
	ack(s, "H0NXVIC0", "20261005", "0", "OPSP0000")
	deliver(s, "0|H0NXVIC0|001|20261005^005930^fixture^1^Y^000000^170500^1^70000^69000^1^69000^1^1^N")
	if c := status().VI["nxt"]; c.State != "unconfirmed" || c.Measured || c.Reason != marketdata.KRXVIWaitingForSnapshot ||
		c.RegistrationAckAt != now.UnixMilli() || c.RegistrationRevision == 0 || c.LastReceivedAt == 0 ||
		axisField("nxt", "005930") != "nxt:005930" || axisField("krx", "005930") != "005930" {
		t.Fatalf("NXT VI axis or field: %+v", c)
	}
	if _, _, err := s.decodeKIS([]byte("0|H0UNVIC0|001|20261005^005930^fixture^1^Y^000000^170500^1^70000^69000^1^69000^1^1^2^N")); err != nil {
		t.Fatalf("통합 VI 16-field layout: %v", err)
	}
	frames, _, err := s.decodeKIS([]byte("0|H0UNMKO0|001|N^^112^^^^00^N^N^1"))
	if err != nil || len(frames) != 1 {
		t.Fatalf("통합 MKO decode got %d frames: %v", len(frames), err)
	}
	frame := frames[0]
	wantFields := map[string]string{
		"TRHT_YN": "N", "MKOP_CLS_CODE": "112", "ISCD_STAT_CLS_CODE": "00",
		"VI_CLS_CODE": "N", "OVTM_VI_CLS_CODE": "N", "EXCH_CLS_CODE": "1",
	}
	for name, want := range wantFields {
		if value := frame.body[name]; value != want {
			t.Errorf("통합 MKO %s = %q, want %q", name, value, want)
		}
	}
	if _, exists := frame.body["MKSC_SHRN_ISCD"]; exists {
		t.Fatal("통합 MKO contains a stock code field")
	}
	if err := s.handleFrame(context.Background(), 0, nil, frame.trCd, frame.header, frame.body, now); err != nil {
		t.Fatal(err)
	}
	got = status()
	for _, market := range []string{"unified:kospi", "unified:kosdaq"} {
		if c := got.Markets[market]; c.State != "unconfirmed" {
			t.Errorf("통합 MKO %s confirmation = %+v, want unconfirmed", market, c)
		}
	}
	s.prepareKISSafetyRegistration(Sub{kisVITR, "20261005"})
	ack(s, "H0STVIC0", "20261005", "1", "OPSP0008")
	if c := status().VI["krx"]; c.State != "unconfirmed" || c.Measured || c.Reason != "registration_refused:OPSP0008" {
		t.Fatalf("refused registration: %+v", c)
	}
	s.prepareKISSafetyRegistration(Sub{kisVITR, "20261005"})
	ack(s, "H0STVIC0", "20261005", "0", "OPSP0000")
	// Disconnect: immediately unconfirmed, then a reconnect starts over.
	s.connected.Store(false)
	if got = status(); got.Connected || confirmed(got.VI["krx"]) || confirmed(got.Markets["krx:kospi"]) || got.VI["krx"].Reason != "socket_disconnected" {
		t.Fatalf("disconnected socket kept confirmation: %+v", got)
	}
	s.resetKISEntry(s.kisBusinessDate()) // serveConn on reconnect
	s.connected.Store(true)
	if got = status(); confirmed(got.VI["krx"]) || confirmed(got.Markets["krx:kospi"]) {
		t.Fatalf("reconnect before ACK/MKO kept confirmation: %+v", got)
	}
	// Delayed prior-date traffic and ACK cannot be attached to today's socket.
	other, _ := p3jShard(t)
	other.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261004"}
	}
	other.resetKISEntry("20261004")
	other.beginKISSafetyGeneration(3)
	other.connected.Store(true)
	other.kis.lastReceivedAt.Store(now.UnixMilli())
	other.prepareKISSafetyRegistration(Sub{kisVITR, "20261004"})
	ack(other, kisVITR, "20261004", "0", "OPSP0000")
	s.beginKISSafetyGeneration(2)
	for _, order := range [][]*Shard{{s, other}, {other, s}} {
		f.shards.Store(&order)
		got := status()
		if got.BusinessDate != "20261005" || got.SocketGeneration != 2 || got.LastReceivedAt != 0 ||
			got.VI["krx"].RegistrationAckAt != 0 {
			t.Fatalf("prior date supplied today's KRX registration or liveness: %+v", got)
		}
	}

	// The newest same-day session is the KRX authority even when it has lost
	// its subscription. Its pending confirmation cannot borrow the older ACK.
	other.resetKISEntry("20261005")
	s.prepareKISSafetyRegistration(Sub{kisVITR, "20261005"})
	ack(s, kisVITR, "20261005", "0", "OPSP0000")
	if got := status(); got.SocketGeneration != 3 || got.VI["krx"].RegistrationAckAt != 0 {
		t.Fatalf("newest session borrowed an earlier same-day ACK: %+v", got)
	}
}

// TestD512MKORegistrationACKKeepsWait pins the D512 contract: a KIS OPSP0000
// ACK for a market-operation subscription attests to the subscription only. The
// market stays unconfirmed (Measured=false, reason waiting_for_market_operation_
// frame) until a real frame arrives, while the ACK fields let the desk hide the
// "재기동 직후 미확인" chip. Refusal, representative replacement and reconnect
// must all clear the ACK so the chip returns.
func TestD512MKORegistrationACKKeepsWait(t *testing.T) {
	s, bus := p3jShard(t)
	f := newFeed(Config{}, bus, kstZone)
	shards := []*Shard{s}
	f.shards.Store(&shards)
	now := time.Now()
	status := func() marketdata.EntrySafety {
		t.Helper()
		var out marketdata.EntrySafety
		if err := json.Unmarshal([]byte(f.entrySafetyStatus(now)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	deliver := func(raw string) {
		t.Helper()
		frames, _, err := s.decodeKIS([]byte(raw))
		if err != nil || len(frames) != 1 {
			t.Fatalf("decode %q: %v", raw, err)
		}
		if err := s.handleFrame(context.Background(), 0, nil, frames[0].trCd, frames[0].header, frames[0].body, now); err != nil {
			t.Fatal(err)
		}
	}
	mko := Sub{"H0STMKO0", "005930"}
	s.beginKISSafetyGeneration(1)
	s.connected.Store(true)

	// Success ACK: registration attested, market still unconfirmed awaiting a frame.
	s.prepareKISSafetyRegistration(mko)
	s.handleKISEntryACK(mko.TrCd, mko.TrKey, registerOK, now)
	if c := status().Markets["krx:kospi"]; c.State != "unconfirmed" || c.Measured ||
		c.Reason != "waiting_for_market_operation_frame" ||
		c.RegistrationAckAt != now.UnixMilli() || c.RegistrationRevision == 0 {
		t.Fatalf("MKO ACK must attest registration only: %+v", c)
	}

	// Explicit refusal: no ACK, fail closed.
	s.prepareKISSafetyRegistration(mko)
	s.handleKISEntryACK(mko.TrCd, mko.TrKey, "OPSP0008", now)
	if c := status().Markets["krx:kospi"]; c.RegistrationAckAt != 0 || c.State != "unconfirmed" ||
		c.Reason != "registration_refused:OPSP0008" {
		t.Fatalf("refused MKO registration kept an ACK: %+v", c)
	}

	// A transient empty business date fails closed but keeps the same-day ACK on
	// return (a 3s /order-session timeout must not look like a lost subscription).
	s.prepareKISSafetyRegistration(mko)
	s.handleKISEntryACK(mko.TrCd, mko.TrKey, registerOK, now)
	s.domesticSession = func() SessionState { return SessionState{} }
	f.refreshKISEntryDate()
	if c := status().Markets["krx:kospi"]; c.RegistrationAckAt != 0 || c.Reason != "business_date_unconfirmed" {
		t.Fatalf("empty business date must fail closed: %+v", c)
	}
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261005"}
	}
	f.refreshKISEntryDate()
	if c := status().Markets["krx:kospi"]; c.RegistrationAckAt != now.UnixMilli() ||
		c.RegistrationRevision == 0 || c.Reason != "waiting_for_market_operation_frame" {
		t.Fatalf("same-day return dropped the live MKO ACK: %+v", c)
	}

	// Reconnect (reset then new generation, as serveConn does) clears the ACK.
	s.prepareKISSafetyRegistration(mko)
	s.handleKISEntryACK(mko.TrCd, mko.TrKey, registerOK, now)
	s.resetKISEntry(s.kisBusinessDate())
	s.beginKISSafetyGeneration(2)
	s.connected.Store(true)
	if c := status().Markets["krx:kospi"]; c.RegistrationAckAt != 0 {
		t.Fatalf("reconnect kept the previous socket's MKO ACK: %+v", c)
	}

	// Representative replacement clears the replaced code's ACK.
	s.prepareKISSafetyRegistration(mko)
	s.handleKISEntryACK(mko.TrCd, mko.TrKey, registerOK, now)
	if status().Markets["krx:kospi"].RegistrationAckAt == 0 {
		t.Fatal("expected a live MKO ACK before the representative replacement")
	}
	deliver("0|H0STMKO0|001|005930^Y^^112^^^^00^N^N^1")
	if c := status().Markets["krx:kospi"]; c.RegistrationAckAt != 0 || c.State != "unconfirmed" ||
		c.Reason != "representative_replaced_waiting_for_state" {
		t.Fatalf("representative replacement kept the old ACK: %+v", c)
	}

	// A new business date needs its own ACK; the previous date's does not carry.
	next := Sub{"H0STMKO0", "000660"} // the rotated KRX representative
	s.prepareKISSafetyRegistration(next)
	s.handleKISEntryACK(next.TrCd, next.TrKey, registerOK, now)
	if status().Markets["krx:kospi"].RegistrationAckAt == 0 {
		t.Fatal("expected a live MKO ACK before the business-date change")
	}
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261006"}
	}
	s.resetKISEntry(s.kisBusinessDate())
	if c := status().Markets["krx:kospi"]; c.RegistrationAckAt != 0 {
		t.Fatalf("business-date change kept the previous date's MKO ACK: %+v", c)
	}
}

func TestKISUnifiedMarketOperationBatch(t *testing.T) {
	frames, err := decodeKISEntryData("H0UNMKO0", "002", "N^^112^^^^00^N^N^1^Y^halt^164^311^1^2^55^Y^N^2")
	if err != nil || len(frames) != 2 {
		t.Fatalf("통합 MKO batch got %d frames: %v", len(frames), err)
	}
	want := []map[string]any{
		{
			"TRHT_YN": "N", "TR_SUSP_REAS_CNTT": "", "MKOP_CLS_CODE": "112",
			"ANTC_MKOP_CLS_CODE": "", "MRKT_TRTM_CLS_CODE": "", "DIVI_APP_CLS_CODE": "",
			"ISCD_STAT_CLS_CODE": "00", "VI_CLS_CODE": "N", "OVTM_VI_CLS_CODE": "N", "EXCH_CLS_CODE": "1",
		},
		{
			"TRHT_YN": "Y", "TR_SUSP_REAS_CNTT": "halt", "MKOP_CLS_CODE": "164",
			"ANTC_MKOP_CLS_CODE": "311", "MRKT_TRTM_CLS_CODE": "1", "DIVI_APP_CLS_CODE": "2",
			"ISCD_STAT_CLS_CODE": "55", "VI_CLS_CODE": "Y", "OVTM_VI_CLS_CODE": "N", "EXCH_CLS_CODE": "2",
		},
	}
	for i, frame := range frames {
		if !reflect.DeepEqual(frame.body, want[i]) {
			t.Errorf("통합 MKO batch record %d = %#v, want %#v", i+1, frame.body, want[i])
		}
	}
}

func TestKISMarketOperationRejectsInvalidRecords(t *testing.T) {
	for _, tc := range []struct {
		name, tr, count, payload string
	}{
		{"unified_invalid_flag_in_batch", "H0UNMKO0", "002", "N^^112^^^^00^N^N^1^005930^^112^^^^00^N^N^1"},
		{"unified_truncated", "H0UNMKO0", "001", "N^^112^^^^00^N^N"},
		{"unified_extra_column", "H0UNMKO0", "001", "N^^112^^^^00^N^N^1^extra"},
		{"unified_stock_code_column", "H0UNMKO0", "001", "005930^N^^112^^^^00^N^N^1"},
		{"nxt_truncated", "H0NXMKO0", "001", "396300^N^(null)^^311^^^55^N^N"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frames, err := decodeKISEntryData(tc.tr, tc.count, tc.payload)
			if err == nil || len(frames) != 0 {
				t.Fatalf("got %d frames and error %v, want complete rejection", len(frames), err)
			}
		})
	}
}

func TestKISKRXMarketOperationB37(t *testing.T) {
	s := &Shard{}
	frames, _, err := s.decodeKIS([]byte("0|H0STMKO0|001|396300^N^(null)^^311^^^55^N^N"))
	if err != nil || len(frames) != 1 {
		t.Fatalf("KRX MKO B37 decode got %d frames: %v", len(frames), err)
	}
	want := map[string]any{
		"MKSC_SHRN_ISCD": "396300", "TRHT_YN": "N", "TR_SUSP_REAS_CNTT": "(null)",
		"MKOP_CLS_CODE": "", "ANTC_MKOP_CLS_CODE": "311", "MRKT_TRTM_CLS_CODE": "",
		"DIVI_APP_CLS_CODE": "", "ISCD_STAT_CLS_CODE": "55", "VI_CLS_CODE": "N",
		"OVTM_VI_CLS_CODE": "N", "EXCH_CLS_CODE": "",
	}
	if got := frames[0].body; !reflect.DeepEqual(got, want) {
		t.Errorf("KRX MKO B37 = %#v, want %#v", got, want)
	}
}

func TestIssue85UnrelatedDisconnectedSocketDoesNotMaskNXT(t *testing.T) {
	older, _ := p3jShard(t)
	newer, _ := p3jShard(t)
	now := time.Now()
	older.beginKISSafetyGeneration(5)
	newer.beginKISSafetyGeneration(6)
	older.connected.Store(true)
	newer.connected.Store(true)
	older.kis.lastReceivedAt.Store(now.UnixMilli())
	newer.kis.lastReceivedAt.Store(now.UnixMilli())
	date := older.kisBusinessDate()
	sub := Sub{"H0NXVIC0", date}
	older.prepareKISSafetyRegistration(sub)
	older.handleKISEntryACK(sub.TrCd, sub.TrKey, registerOK, now)
	body := map[string]any{"MKSC_SHRN_ISCD": "005930", "MKOP_CLS_CODE": "112", "TRHT_YN": "N"}
	if err := older.handleKISEntryFrame(context.Background(), "H0NXMKO0", body, now); err != nil {
		t.Fatal(err)
	}

	f := &Feed{}
	status := func() marketdata.EntrySafety {
		return marketdata.ParseEntrySafety(map[string]string{"entry_safety": f.entrySafetyStatus(now)})
	}
	for _, shards := range [][]*Shard{{older, newer}, {newer, older}} {
		f.shards.Store(&shards)
		got := status()
		if got.SocketGeneration != 6 || !got.Connected {
			t.Fatalf("newest socket generation must own all measured VI axes: %+v", got)
		}
		// The newer generation has not ACKed its NXT VI subscription; it must not
		// borrow the older generation's registration ACK.
		if c := got.VI["nxt"]; c.RegistrationAckAt != 0 || c.State != "unconfirmed" ||
			c.Socket == nil || c.Socket.Generation != 6 {
			t.Fatalf("newer socket borrowed older NXT ACK: %+v", c)
		}
		if signal := got.Markets["nxt:kospi"]; signal.State != "confirmed" || signal.Socket.Generation != 5 {
			t.Fatalf("market confirmation lost its own socket: %+v", signal)
		}
	}
	newer.prepareKISSafetyRegistration(sub)
	newer.handleKISEntryACK(sub.TrCd, sub.TrKey, registerOK, now)
	if c := status().VI["nxt"]; c.RegistrationAckAt != now.UnixMilli() || c.Reason != marketdata.KRXVIWaitingForSnapshot ||
		c.Socket == nil || c.Socket.Generation != 6 {
		t.Fatalf("newer NXT ACK not exposed on its own socket: %+v", c)
	}
	newer.connected.Store(false)
	got := status()
	if c := got.VI["nxt"]; c.State != "unconfirmed" || c.Reason != "socket_disconnected" ||
		c.Socket == nil || c.Socket.Current(date, now) {
		t.Fatalf("disconnected NXT owner still supplied current evidence: %+v", c)
	}
}
