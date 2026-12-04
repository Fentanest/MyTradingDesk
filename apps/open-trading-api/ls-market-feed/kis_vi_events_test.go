package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func TestN58VIEventsTrackLiveFramesAcrossReconnect(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	now := time.Now()
	date := marketdata.TodayKST(now)
	key := marketdata.VIEventKey(date)
	t.Cleanup(func() { rdb.Del(ctx, key, viActiveKey, "md:vi:raw") })

	s := kisTestShard([]Symbol{{Shcode: "005930", Market: "kospi"}}, false)
	s.bus = &RedisBus{rdb: rdb}
	s.kis.entry = newKISEntryState(nil)
	sub := Sub{"H0UNVIC0", "005930"}
	register := func(generation uint64, at time.Time) {
		s.resetKISEntry(date)
		s.beginKISSafetyGeneration(generation)
		s.prepareKISSafetyRegistration(sub)
		s.handleKISEntryACK(sub.TrCd, sub.TrKey, registerOK, at)
	}
	register(20, now)
	bus, err := marketdata.New(fmt.Sprintf("redis://%s/%d", rdb.Options().Addr, rdb.Options().DB))
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	fields := []string{"krx:005930", "nxt:005930", "unified:005930:1", "unified:005930:2"}

	frame := func(tr, cls, cancel, exchange string, at time.Time) {
		t.Helper()
		v := []string{date, "005930", "fixture", "1", cls, cancel, "090001", "1",
			"100", "90", "10", "95", "5", "1"}
		if tr == "H0UNVIC0" {
			v = append(v, exchange)
		}
		v = append(v, "N")
		frames, _, err := s.decodeKIS([]byte("0|" + tr + "|1|" + strings.Join(v, "^")))
		if err != nil || len(frames) != 1 {
			t.Fatalf("frame decode: %v %v", frames, err)
		}
		f := frames[0]
		if err := s.handleKISEntryFrame(ctx, f.trCd, f.body, at); err != nil {
			t.Fatal(err)
		}
	}
	for i, v := range []struct{ tr, exchange string }{{"H0STVIC0", ""}, {"H0NXVIC0", ""}, {"H0UNVIC0", "1"}, {"H0UNVIC0", "2"}} {
		frame(v.tr, "Y", "000000", v.exchange, now.Add(time.Duration(i+1)*time.Millisecond))
	}
	_, events, err := bus.ActiveVIsWithEvents(ctx, fields)
	if err != nil {
		t.Fatal(err)
	}
	for i, field := range fields {
		if want := now.Add(time.Duration(i+1) * time.Millisecond).UnixMilli(); events[field] != want {
			t.Fatalf("%s event = %d, want %d", field, events[field], want)
		}
	}

	// The re-registration ACK is later than all old receipt timestamps and
	// creates no event. The gateway compares to the later REST start, so old
	// generation timestamps cannot win even though their rows can still exist.
	ackAt := now.Add(5 * time.Millisecond)
	register(21, ackAt)
	_, events, err = bus.ActiveVIsWithEvents(ctx, fields)
	if err != nil || events[fields[2]] >= ackAt.UnixMilli() {
		t.Fatalf("reconnect ACK masqueraded as a VI event: %v %v", events, err)
	}
	releasedAt := now.Add(6 * time.Millisecond)
	frame("H0UNVIC0", "N", "090201", "1", releasedAt)
	active, events, err := bus.ActiveVIsWithEvents(ctx, fields)
	if err != nil || len(active) != 3 || events[fields[2]] != releasedAt.UnixMilli() || events[fields[3]] >= ackAt.UnixMilli() {
		t.Fatalf("release and per-exchange timestamps: active=%v events=%v err=%v", active, events, err)
	}
}

func TestIssue85KRXVIFailClosedAcrossReconnectAndShardReplacement(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	const date, code = "20261204", "005930"
	const activation = "0|H0STVIC0|001|" + date + "^" + code + "^fixture^1^Y^000000^090019^1^100^90^10^95^5^1^N"
	const oldRelease = "0|H0STVIC0|001|" + date + "^" + code + "^fixture^1^N^090010^090001^1^100^90^10^95^5^1^N"
	const tiedRelease = "0|H0STVIC0|001|" + date + "^" + code + "^fixture^1^N^090019^090018^1^100^90^10^95^5^1^N"
	const mismatchedRelease = "0|H0STVIC0|001|" + date + "^" + code + "^fixture^1^N^090220^090001^1^100^90^10^95^5^1^N"
	const release = "0|H0STVIC0|001|" + date + "^" + code + "^fixture^1^N^090219^090019^1^100^90^10^95^5^1^N"
	const nxtActivation = "0|H0NXVIC0|001|" + date + "^000660^fixture^1^Y^000000^090025^1^100^90^10^95^5^1^N"

	for _, tc := range []struct{ name, damaged string }{
		{"missing_stock_code_15_fields", strings.Replace(activation, "^"+code+"^", "^^", 1)},
		{"truncated_record", "0|H0STVIC0|001|" + date + "^" + code},
		{"invalid_release_origin", strings.Replace(release, "^090219^090019^", "^110200^106099^", 1)},
		{"invalid_release_clock", strings.Replace(release, "^090219^090019^", "^110299^090019^", 1)},
		{"release_before_origin", strings.Replace(release, "^090219^090019^", "^110200^110300^", 1)},
		{"invalid_activation_clock", strings.Replace(activation, "^090019^", "^240000^", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() { rdb.Del(ctx, viActiveKey, "md:vi:raw", marketdata.VIEventKey(date)) })
			newShard := func() *Shard {
				s := kisTestShard(nil, false)
				s.bus = &RedisBus{rdb: rdb}
				s.kis.entry = newKISEntryState(nil)
				s.domesticSession = func() SessionState {
					return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
				}
				return s
			}
			s := newShard()
			feed := &Feed{}
			shards := []*Shard{s}
			feed.shards.Store(&shards)
			status := func() marketdata.EntrySafety {
				return marketdata.ParseEntrySafety(map[string]string{"entry_safety": feed.entrySafetyStatus(time.Now())})
			}
			waitFor := func(reason string) marketdata.EntrySafety {
				t.Helper()
				for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
					if got := status(); got.VI["krx"].Reason == reason {
						return got
					}
				}
				t.Fatalf("waiting for %s: %+v", reason, status())
				return marketdata.EntrySafety{}
			}
			connect := func() (*websocket.Conn, <-chan error) {
				t.Helper()
				client, peer := observationPair(t)
				done := make(chan error, 1)
				go func(worker *Shard) {
					defer close(done)
					done <- worker.serveConn(ctx, client)
				}(s)
				t.Cleanup(func() {
					_ = peer.Close()
					select {
					case <-done:
					case <-time.After(testWaitLimit(t)):
						t.Error("local KIS connection did not stop")
					}
				})
				if err := peer.SetReadDeadline(time.Now().Add(testWaitLimit(t))); err != nil {
					t.Fatal(err)
				}
				var request struct {
					Body struct {
						Input map[string]string
					}
				}
				if err := peer.ReadJSON(&request); err != nil {
					t.Fatal(err)
				}
				if got := request.Body.Input; got["tr_id"] != kisVITR || got["tr_key"] != date {
					t.Fatalf("expected current-date VI registration, got %v", got)
				}
				return peer, done
			}
			send := func(peer *websocket.Conn, raw string) {
				t.Helper()
				if err := peer.WriteMessage(websocket.TextMessage, []byte(raw)); err != nil {
					t.Fatal(err)
				}
			}
			ack := func(peer *websocket.Conn, key string) {
				t.Helper()
				send(peer, `{"header":{"tr_id":"H0STVIC0","tr_key":"`+key+`"},"body":{"rt_cd":"0","msg_cd":"OPSP0000","msg1":"SUBSCRIBE SUCCESS"}}`)
			}

			peer, done := connect()
			ack(peer, date)
			before := waitFor(marketdata.KRXVIWaitingForSnapshot)
			send(peer, activation)
			for until := time.Now().Add(testWaitLimit(t)); s.vicks.Load() == 0 && time.Now().Before(until); {
				time.Sleep(time.Millisecond)
			}
			transitionKey := marketdata.VIEventKey(date)
			transitionField := marketdata.VIEventField("krx", code, "")
			beforeTransition, err := rdb.HGet(ctx, transitionKey, transitionField).Result()
			if err != nil || s.vicks.Load() != 1 {
				t.Fatalf("initial activation was not stored: %v", err)
			}
			send(peer, tc.damaged)
			select {
			case err := <-done:
				if !errors.Is(err, errKISVIRecoveryRequired) {
					t.Fatalf("damaged frame did not request recovery: %v", err)
				}
			case <-time.After(testWaitLimit(t)):
				t.Fatal("damaged frame did not retire the socket")
			}
			if got := status(); got.VI["krx"].State != "unconfirmed" || got.Connected {
				t.Fatalf("damaged socket kept confirmation: %+v", got)
			}
			if got := rdb.HLen(ctx, viActiveKey).Val(); got != 1 || !rdb.HExists(ctx, viActiveKey, code).Val() {
				t.Fatalf("damaged frame changed active VI rows: count=%d", got)
			}

			afterDamage, err := rdb.HGet(ctx, transitionKey, transitionField).Result()
			if err != nil || afterDamage != beforeTransition || s.vicks.Load() != 1 {
				t.Fatalf("damaged frame changed the latest transition: before=%s after=%s count=%d err=%v",
					beforeTransition, afterDamage, s.vicks.Load(), err)
			}
			for range 2 {
				next, nextDone := connect()
				ack(next, "20261203")
				if got := status(); got.SocketGeneration <= before.SocketGeneration || got.VI["krx"].RegistrationAckAt != 0 {
					t.Fatalf("wrong-date ACK opened candidate verification: %+v", got)
				}
				ack(next, date)
				pending := waitFor(marketdata.KRXVIWaitingForSnapshot).VI["krx"]
				if pending.State != "unconfirmed" || pending.RegistrationAckAt == 0 ||
					pending.RegistrationRevision == before.VI["krx"].RegistrationRevision {
					t.Fatalf("quiet reconnect must expose only fresh registration evidence: %+v", pending)
				}
				_ = next.Close()
				select {
				case <-nextDone:
				case <-time.After(testWaitLimit(t)):
					t.Fatal("quiet socket did not stop")
				}
			}

			// Rebuilding every shard loses process-local VI history. The new
			// ACK still exposes registration evidence only.
			s = newShard()
			replacement := []*Shard{s}
			feed.shards.Store(&replacement)
			next, _ := connect()
			ack(next, date)
			pending := waitFor(marketdata.KRXVIWaitingForSnapshot).VI["krx"]
			if pending.Measured || pending.State != "unconfirmed" || s.vicks.Load() != 0 {
				t.Fatalf("fresh shard ACK claimed verification: %+v", pending)
			}
			send(next, oldRelease)
			send(next, tiedRelease)
			send(next, mismatchedRelease)
			send(next, nxtActivation) // processed after the rejected KRX releases
			for until := time.Now().Add(testWaitLimit(t)); s.vicks.Load() == 0 && time.Now().Before(until); {
				time.Sleep(time.Millisecond)
			}
			afterTransition, err := rdb.HGet(ctx, transitionKey, transitionField).Result()
			if err != nil || afterTransition != beforeTransition || !rdb.HExists(ctx, viActiveKey, code).Val() || s.vicks.Load() != 1 {
				t.Fatalf("old or equal-time release mutated the latest VI: before=%s after=%s count=%d err=%v",
					beforeTransition, afterTransition, s.vicks.Load(), err)
			}

			send(next, release)
			for until := time.Now().Add(testWaitLimit(t)); s.vicks.Load() != 2 && time.Now().Before(until); {
				time.Sleep(time.Millisecond)
			}
			if after := status().VI["krx"]; s.vicks.Load() != 2 || after.State != "unconfirmed" || after.Measured ||
				rdb.HExists(ctx, viActiveKey, code).Val() {
				t.Fatalf("newer release should update the stock only: %+v", after)
			}
		})
	}
}

func TestIssue84VITemporalStorage(t *testing.T) {
	for _, tr := range []string{"H0STVIC0", "H0NXVIC0", "H0UNVIC0"} {
		t.Run(tr, func(t *testing.T) {
			ctx := context.Background()
			rdb := testRedis(t)
			const date, code = "20261204", "005930"
			key := marketdata.VIEventKey(date)
			t.Cleanup(func() { rdb.Del(ctx, key, viActiveKey, "md:vi:raw") })
			axis, _, _ := kisSafetyTR(tr)
			field := axisField(axis, code)
			if axis == "unified" {
				field += ":1"
			}
			makeShard := func() *Shard {
				s := kisTestShard(nil, false)
				s.bus = &RedisBus{rdb: rdb}
				s.kis.entry = newKISEntryState(nil)
				s.resetKISEntry(date)
				return s
			}
			a, b := makeShard(), makeShard()
			deliver := func(s *Shard, flag, start, end string) error {
				frame := []string{date, code, "fixture", "1", flag, end, start, "1", "100", "90", "10", "95", "5", "1"}
				if axis == "unified" {
					frame = append(frame, "1")
				}
				frame = append(frame, "N")
				frames, _, err := s.decodeKIS([]byte("0|" + tr + "|1|" + strings.Join(frame, "^")))
				if err != nil || len(frames) != 1 {
					t.Fatalf("decode: %v %v", frames, err)
				}
				return s.handleKISEntryFrame(ctx, tr, frames[0].body, time.Now())
			}
			for _, event := range [][3]string{
				{"Y", "090001", "000000"}, {"N", "090001", "090020"}, {"Y", "090030", "000000"},
			} {
				if err := deliver(a, event[0], event[1], event[2]); err != nil {
					t.Fatal(err)
				}
			}
			want := rdb.HGet(ctx, viActiveKey, field).Val()
			if err := deliver(b, "N", "090001", "090020"); err != nil {
				t.Fatal(err)
			}
			if got := rdb.HGet(ctx, viActiveKey, field).Val(); want == "" || got != want {
				t.Errorf("delayed release erased the newer activation: %q", got)
			}
			if err := deliver(a, "N", "090030", "090040"); err != nil || rdb.HExists(ctx, viActiveKey, field).Val() {
				t.Errorf("matching current release: %v", err)
			}
			bad := fmt.Sprintf(`{"source":"kis","axis":%q,"shcode":"005930","business_date":20261204,"vi_time":"090050","active":"true"}`, axis)
			if err := rdb.HSet(ctx, viActiveKey, field, bad).Err(); err != nil {
				t.Fatal(err)
			}
			if err := deliver(b, "N", "090050", "090100"); err == nil || rdb.HGet(ctx, viActiveKey, field).Val() != bad {
				t.Errorf("corrupt stored activation should fail closed and retain original bytes: %v", err)
			}
		})
	}
}
