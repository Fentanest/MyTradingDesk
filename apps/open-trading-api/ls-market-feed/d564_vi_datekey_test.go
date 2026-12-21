package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func d564Shard(t *testing.T, date string, session func() SessionState) *Shard {
	t.Helper()
	s := kisTestShard(nil, false)
	s.bus = &RedisBus{rdb: reactiveRedisClient(t)}
	s.kis.entry = newKISEntryState(nil)
	if session == nil {
		session = func() SessionState {
			return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
		}
	}
	s.domesticSession = session
	return s
}

func d564FeedStatus(f *Feed, now time.Time) marketdata.EntrySafety {
	return marketdata.ParseEntrySafety(map[string]string{"entry_safety": f.entrySafetyStatus(now)})
}

// TestD564ThreeAxisDateKeyRegistrationACKAndNoDynamicVISlots checks the D564
// contract: all three VI axes register axis-wide business-date keys (startup,
// reconnect, business-date roll) and confirm waiting_for_vi_snapshot through
// their own OPSP0000 ACK, while per-symbol NXT/unified VI demand consumes zero
// dynamic subscription slots.
func TestD564ThreeAxisDateKeyRegistrationACKAndNoDynamicVISlots(t *testing.T) {
	for _, axis := range []string{"krx", "nxt", "unified"} {
		if !kisMeasuredVIAxes[axis] {
			t.Fatalf("axis %s is not a measured date-key VI axis", axis)
		}
	}
	if kisSafetySlots != 9 {
		t.Fatalf("kisSafetySlots=%d want 9", kisSafetySlots)
	}
	const date = "20261005"
	var sessionMu = make(chan struct{}, 1)
	session := SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	s := d564Shard(t, date, func() SessionState {
		sessionMu <- struct{}{}
		defer func() { <-sessionMu }()
		return session
	})
	s.kis.entry = newKISEntryState(map[string][]string{"kospi": {"005930"}, "kosdaq": {"035900"}})
	seedKISNXT(s.kis.entry, date, "005930", "035900")
	s.resetKISEntry(date)
	s.beginKISSafetyGeneration(1)
	s.connected.Store(true)
	f := &Feed{}
	shards := []*Shard{s}
	f.shards.Store(&shards)

	dateSubs := func(wantDate string) map[string]Sub {
		t.Helper()
		out := map[string]Sub{}
		for _, sub := range s.kisSafetySubscriptions() {
			if axis, vi, ok := kisSafetyTR(sub.TrCd); ok && vi {
				if sub.TrKey != wantDate {
					t.Fatalf("%s date key=%q want %q", axis, sub.TrKey, wantDate)
				}
				out[axis] = sub
			}
		}
		return out
	}
	ackAll := func(subs map[string]Sub, at time.Time) {
		t.Helper()
		for _, axis := range []string{"krx", "nxt", "unified"} {
			sub, ok := subs[axis]
			if !ok {
				t.Fatalf("missing %s date-key registration: %v", axis, subs)
			}
			s.prepareKISSafetyRegistration(sub)
			s.handleKISEntryACK(sub.TrCd, sub.TrKey, registerOK, at)
		}
	}
	assertAxes := func(wantDate string, ackAt int64) {
		t.Helper()
		got := d564FeedStatus(f, time.UnixMilli(ackAt))
		for _, axis := range []string{"krx", "nxt", "unified"} {
			c := got.VI[axis]
			if c.State != "unconfirmed" || c.Measured || c.Reason != marketdata.KRXVIWaitingForSnapshot ||
				c.RegistrationAckAt != ackAt || c.RegistrationRevision == 0 ||
				c.Socket == nil || c.Socket.BusinessDate != wantDate || !c.Socket.Connected {
				t.Fatalf("%s VI confirmation = %+v, want waiting_for_vi_snapshot ack=%d date=%s", axis, c, ackAt, wantDate)
			}
		}
	}
	// Startup: three date-key VI registrations plus six MKO representatives.
	startup := dateSubs(date)
	if len(startup) != 3 || len(s.kisSafetySubscriptions()) != 9 {
		t.Fatalf("startup safety subscriptions = %v (total %d), want 3 date keys + 6 MKO", startup, len(s.kisSafetySubscriptions()))
	}
	t0 := time.Date(2026, 10, 5, 9, 1, 0, 0, kstZone)
	ackAll(startup, t0)
	assertAxes(date, t0.UnixMilli())

	// demand_registrations must not spend per-symbol NXT/unified VI slots.
	lookup := newDemandLookup([]Symbol{{Shcode: "005930", Market: "kospi"}}, nil)
	spec := sessionSpec{Key: "kis:0", Provider: providerKIS, Budget: 40, Reserved: kisSafetySlots + kisOrderNoticeSlots}
	for _, axis := range []string{"nxt", "unified"} {
		tr := map[string]string{"nxt": "H0NXVIC0", "unified": "H0UNVIC0"}[axis]
		d := registrationDemand{Symbol: Symbol{Shcode: "005930", Market: "kospi"},
			Tuple: demandTuple{Market: "kr", Listing: "kospi", Symbol: "005930", Axis: axis, Channel: "vi"}}
		if sub, ok := d.subscription(spec); ok || sub == (Sub{tr, "005930"}) {
			t.Fatalf("%s per-symbol VI demand still subscribes: %+v ok=%v", axis, sub, ok)
		}
	}
	rows := []demandRow{{Entry: "005930", Tuple: demandTuple{Market: "kr", Listing: "kospi", Session: "nx", Tier: tierLiveRequired},
		OrderbookAxes: []string{}, VIAxes: []string{"nxt", "unified"}}}
	plan := planRealtimeRegistrations(lookup, demandInputs{v2: rows}, []string{"quote"}, "unified", 0, []sessionSpec{spec})
	if len(plan.Sessions[0].Rows) != 0 || len(plan.OverflowTuples) != 0 ||
		plan.Sessions[0].Registrations != kisSafetySlots+kisOrderNoticeSlots {
		t.Fatalf("per-symbol VI demand consumed dynamic slots: %+v", plan)
	}

	// Reconnect: fresh generation and confirmation revision on the same date.
	s.resetKISEntry(date)
	s.beginKISSafetyGeneration(2)
	s.connected.Store(true)
	reconnect := dateSubs(date)
	t1 := t0.Add(time.Minute)
	ackAll(reconnect, t1)
	got := d564FeedStatus(f, t1)
	for _, axis := range []string{"krx", "nxt", "unified"} {
		c := got.VI[axis]
		if c.Reason != marketdata.KRXVIWaitingForSnapshot || c.RegistrationAckAt != t1.UnixMilli() ||
			c.RegistrationRevision == 0 || c.Socket == nil || c.Socket.Generation != 2 {
			t.Fatalf("reconnect %s VI = %+v", axis, c)
		}
	}

	// Business-date roll: fresh date keys are registered and ACKed.
	sessionMu <- struct{}{}
	session = SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261006"}
	<-sessionMu
	f.refreshKISEntryDate()
	roll := dateSubs("20261006")
	t2 := t1.Add(24 * time.Hour)
	ackAll(roll, t2)
	assertAxes("20261006", t2.UnixMilli())
}

func TestD564NXTFilledCancelHourActivatesAndReleases(t *testing.T) {
	ctx := context.Background()
	const date, code = "20261221", "005930"
	record := func(tr, cls, trigger, cancel string) string {
		values := []string{date, code, "삼성전자", "1", cls, cancel, trigger, "1", "70000", "69000", "1", "69000", "1", "1"}
		if tr == "H0UNVIC0" {
			values = append(values, "2")
		}
		values = append(values, "N")
		return "0|" + tr + "|001|" + strings.Join(values, "^")
	}
	deliver := func(s *Shard, tr, cls, trigger, cancel string, at time.Time) error {
		t.Helper()
		frames, _, err := s.decodeKIS([]byte(record(tr, cls, trigger, cancel)))
		if err != nil || len(frames) != 1 {
			t.Fatalf("decode %s: frames=%d err=%v", tr, len(frames), err)
		}
		return s.handleKISEntryFrame(ctx, tr, frames[0].body, at)
	}
	s := d564Shard(t, date, nil)
	rdb := s.bus.rdb
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, marketdata.VIEventKey(date)) })
	s.resetKISEntry(date)
	s.beginKISSafetyGeneration(1)
	s.connected.Store(true)
	now := time.Date(2026, 12, 21, 14, 13, 4, 0, kstZone)
	for _, sub := range []Sub{{"H0NXVIC0", date}, {"H0UNVIC0", date}} {
		s.prepareKISSafetyRegistration(sub)
		s.handleKISEntryACK(sub.TrCd, sub.TrKey, registerOK, now)
	}
	f := &Feed{}
	shards := []*Shard{s}
	f.shards.Store(&shards)
	before := d564FeedStatus(f, now)

	// D563 measured NXT/unified activation carries a filled release clock.
	if err := deliver(s, "H0NXVIC0", "Y", "141304", "141504", now); err != nil {
		t.Fatalf("H0NXVIC0 activation failed: %v", err)
	}
	if err := deliver(s, "H0UNVIC0", "Y", "141304", "141504", now); err != nil {
		t.Fatalf("H0UNVIC0 activation failed: %v", err)
	}
	for _, tc := range []struct{ field, axis, exchange string }{
		{"nxt:005930", "nxt", ""},
		{"unified:005930:2", "unified", "2"},
	} {
		var row map[string]string
		raw := rdb.HGet(ctx, viActiveKey, tc.field).Val()
		if err := json.Unmarshal([]byte(raw), &row); err != nil {
			t.Fatalf("%s active row missing: %q err=%v", tc.field, raw, err)
		}
		if row["active"] != "true" || row["vi_time"] != "141304" || row["axis"] != tc.axis ||
			row["shcode"] != code || row["business_date"] != date || row["kis_exch_cls_code"] != tc.exchange {
			t.Fatalf("%s active row = %v", tc.field, row)
		}
	}
	after := d564FeedStatus(f, now)
	for _, axis := range []string{"nxt", "unified"} {
		if after.VI[axis].State != before.VI[axis].State || after.VI[axis].Reason != before.VI[axis].Reason ||
			after.VI[axis].RegistrationRevision != before.VI[axis].RegistrationRevision ||
			after.VI[axis].RegistrationAckAt != before.VI[axis].RegistrationAckAt || after.VI[axis].Measured {
			t.Fatalf("activation damaged entry_safety %s: before=%+v after=%+v", axis, before.VI[axis], after.VI[axis])
		}
	}

	releaseAt := now.Add(2 * time.Minute)
	if err := deliver(s, "H0NXVIC0", "N", "000000", "141504", releaseAt); err != nil {
		t.Fatalf("H0NXVIC0 release failed: %v", err)
	}
	if err := deliver(s, "H0UNVIC0", "N", "000000", "141504", releaseAt); err != nil {
		t.Fatalf("H0UNVIC0 release failed: %v", err)
	}
	for _, field := range []string{"nxt:005930", "unified:005930:2"} {
		if rdb.HExists(ctx, viActiveKey, field).Val() {
			t.Fatalf("%s active row survived release", field)
		}
		var event map[string]string
		var eventField string
		if field == "nxt:005930" {
			eventField = marketdata.VIEventField("nxt", code, "")
		} else {
			eventField = marketdata.VIEventField("unified", code, "2")
		}
		if err := json.Unmarshal([]byte(rdb.HGet(ctx, marketdata.VIEventKey(date), eventField).Val()), &event); err != nil {
			t.Fatalf("%s release event: %v", eventField, err)
		}
		if event["active"] != "false" || event["vi_time"] != "141504" {
			t.Fatalf("%s release event = %v", eventField, event)
		}
	}

	// Invalid release clocks still fail closed (damaged interpretation).
	for _, tc := range []struct{ name, trigger, cancel string }{
		{"invalid_clock", "141304", "999999"},
		{"cancel_before_trigger", "141304", "141000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := d564Shard(t, date, nil)
			bad.resetKISEntry(date)
			within := now.Add(10 * time.Second)
			err := deliver(bad, "H0NXVIC0", "Y", tc.trigger, tc.cancel, within)
			if err == nil || !errors.Is(err, errKISVIRecoveryRequired) {
				t.Fatalf("invalid cancel-hour frame err=%v want errKISVIRecoveryRequired", err)
			}
			if bad.bus.rdb.HExists(ctx, viActiveKey, "nxt:005930").Val() {
				t.Fatal("invalid cancel-hour frame published an active VI")
			}
		})
	}
}

func TestD564OneUnidentifiedRecordFailsOnlyThatAxisOnSameSocket(t *testing.T) {
	ctx := context.Background()
	const date, code = "20261221", "005930"
	s := d564Shard(t, date, nil)
	s.regInterval = 10 * time.Millisecond
	s.resetKISEntry(date)
	f := &Feed{}
	shards := []*Shard{s}
	f.shards.Store(&shards)

	subs := map[string]Sub{}
	for _, sub := range s.kisSafetySubscriptions() {
		if axis, vi, ok := kisSafetyTR(sub.TrCd); ok && vi {
			subs[axis] = sub
		}
	}
	if len(subs) != 3 {
		t.Fatalf("safety date-key VI subscriptions = %v want 3", subs)
	}
	client, peer := observationPair(t)
	done := make(chan error, 1)
	go func() { defer close(done); done <- s.serveConn(ctx, client) }()
	t.Cleanup(func() {
		_ = peer.Close()
		select {
		case <-done:
		case <-time.After(testWaitLimit(t)):
			t.Error("local KIS connection did not stop")
		}
	})

	seen := map[string]bool{}
	for i := 0; i < len(s.registrations()); i++ {
		tr, key, trType := readKISRegistration(t, peer)
		if trType != "1" || key != date {
			t.Fatalf("initial request %s/%s type %s", tr, key, trType)
		}
		if _, vi, ok := kisSafetyTR(tr); !ok || !vi {
			t.Fatalf("unexpected initial registration %s/%s", tr, key)
		}
		seen[tr] = true
		ackKISRegistration(t, peer, tr, key, "0", "OPSP0000")
	}
	if !seen["H0STVIC0"] || !seen["H0NXVIC0"] || !seen["H0UNVIC0"] {
		t.Fatalf("initial registrations=%v", seen)
	}
	waitStatus := func(axis, reason string) marketdata.EntryConfirmation {
		t.Helper()
		for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
			if c := d564FeedStatus(f, time.Now()).VI[axis]; c.Reason == reason {
				return c
			}
		}
		t.Fatalf("%s did not reach %q: %+v", axis, reason, d564FeedStatus(f, time.Now()).VI[axis])
		return marketdata.EntryConfirmation{}
	}
	for _, sub := range subs {
		axis, _, _ := kisSafetyTR(sub.TrCd)
		waitStatus(axis, marketdata.KRXVIWaitingForSnapshot)
	}
	before := d564FeedStatus(f, time.Now())
	oldNXT := before.VI["nxt"]

	// A blank MKSC_SHRN_ISCD on NXT fails only the NXT axis closed and
	// re-registers H0NXVIC0/<date> on the same socket without cutting it.
	body := strings.Join([]string{date, "", "fixture", "1", "Y", "000000", "090001", "1", "0", "0", "0.00", "0", "0.00", "1", "N"}, "^")
	sendKISVI(t, peer, "0|H0NXVIC0|001|"+body)
	unsub := readReactiveWSRequest(t, peer)
	if unsub.Header["tr_type"] != "2" || unsub.Body.Input["tr_id"] != "H0NXVIC0" || unsub.Body.Input["tr_key"] != date {
		t.Fatalf("expected NXT VI UNSUB, got %+v", unsub)
	}
	sub := readReactiveWSRequest(t, peer)
	if sub.Header["tr_type"] != "1" || sub.Body.Input["tr_id"] != "H0NXVIC0" || sub.Body.Input["tr_key"] != date {
		t.Fatalf("expected NXT VI SUB, got %+v", sub)
	}
	select {
	case err := <-done:
		t.Fatalf("unidentified NXT record retired the socket: %v", err)
	default:
	}
	gap := waitStatus("nxt", "waiting_for_registration_ack")
	if gap.RegistrationRevision <= oldNXT.RegistrationRevision || gap.RegistrationAckAt != 0 {
		t.Fatalf("nxt across re-registration gap = %+v", gap)
	}
	// KRX and unified are untouched by the NXT axis failure.
	mid := d564FeedStatus(f, time.Now())
	for _, axis := range []string{"krx", "unified"} {
		if !reflect.DeepEqual(mid.VI[axis].RegistrationAckAt, before.VI[axis].RegistrationAckAt) ||
			mid.VI[axis].RegistrationRevision != before.VI[axis].RegistrationRevision ||
			mid.VI[axis].Reason != marketdata.KRXVIWaitingForSnapshot ||
			mid.VI[axis].State != "unconfirmed" {
			t.Fatalf("%s changed by NXT axis failure: before=%+v after=%+v", axis, before.VI[axis], mid.VI[axis])
		}
	}

	ackKISRegistration(t, peer, "H0NXVIC0", date, "0", "OPSP0000")
	recovered := waitStatus("nxt", marketdata.KRXVIWaitingForSnapshot)
	if recovered.RegistrationRevision <= oldNXT.RegistrationRevision || recovered.RegistrationAckAt == 0 {
		t.Fatalf("recovered nxt = %+v want newer revision > %d", recovered, oldNXT.RegistrationRevision)
	}
	final := d564FeedStatus(f, time.Now())
	for _, axis := range []string{"krx", "unified"} {
		if final.VI[axis].RegistrationAckAt != before.VI[axis].RegistrationAckAt ||
			final.VI[axis].RegistrationRevision != before.VI[axis].RegistrationRevision ||
			final.VI[axis].Reason != marketdata.KRXVIWaitingForSnapshot ||
			final.VI[axis].State != "unconfirmed" {
			t.Fatalf("%s changed by NXT recovery: before=%+v after=%+v", axis, before.VI[axis], final.VI[axis])
		}
	}
}
