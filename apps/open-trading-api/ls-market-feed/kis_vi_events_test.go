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

func TestIssue85KRXVIFailClosedAndRecoversOnFreshSocket(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	const date, code = "20261204", "005930"
	const activation = "0|H0STVIC0|001|" + date + "^" + code + "^fixture^1^Y^000000^090019^1^100^90^10^95^5^1^N"
	const release = "0|H0STVIC0|001|" + date + "^" + code + "^fixture^1^N^090219^090019^1^100^90^10^95^5^1^N"

	for _, tc := range []struct{ name, damaged string }{
		{"missing_stock_code_15_fields", strings.Replace(activation, "^"+code+"^", "^^", 1)},
		{"truncated_record", "0|H0STVIC0|001|" + date + "^" + code},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() { rdb.Del(ctx, viActiveKey, "md:vi:raw", marketdata.VIEventKey(date)) })
			s := kisTestShard(nil, false)
			s.bus = &RedisBus{rdb: rdb}
			s.kis.entry = newKISEntryState(nil)
			s.domesticSession = func() SessionState {
				return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
			}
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
				go func() {
					defer close(done)
					done <- s.serveConn(ctx, client)
				}()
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
			before := waitFor("registration_ack_on_live_socket")
			send(peer, activation)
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

			next, _ := connect()
			ack(next, "20261203")
			send(next, activation)
			for until := time.Now().Add(testWaitLimit(t)); s.vicks.Load() != 2 && time.Now().Before(until); {
				time.Sleep(time.Millisecond)
			}
			if got := status(); s.vicks.Load() != 2 || got.VI["krx"].State != "unconfirmed" || got.SocketGeneration <= before.SocketGeneration {
				t.Fatalf("normal VI plus wrong-date ACK must leave the new socket unconfirmed: %+v", got)
			}
			ack(next, date)
			pending := waitFor(waitingForKRXVIRecoveryFrame).VI["krx"]
			if pending.State != "unconfirmed" || pending.RegistrationRevision == before.VI["krx"].RegistrationRevision {
				t.Fatalf("recovery ACK must await the event on a new registration: %+v", pending)
			}
			send(next, release)
			after := waitFor("vi_recovery_frame_on_live_socket").VI["krx"]
			if after.State != "confirmed" || !after.Measured || after.RegistrationRevision != pending.RegistrationRevision ||
				rdb.HExists(ctx, viActiveKey, code).Val() {
				t.Fatalf("recovery failed to confirm after persisting VI release: %+v", after)
			}
		})
	}
}
