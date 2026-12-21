package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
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
	sub := Sub{"H0UNVIC0", date}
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
		{"truncated_record", "0|H0STVIC0|001|" + date + "^" + code},
		{"invalid_release_origin", strings.Replace(release, "^090219^090019^", "^110200^106099^", 1)},
		{"invalid_release_clock", strings.Replace(release, "^090219^090019^", "^110299^090019^", 1)},
		{"release_before_origin", strings.Replace(release, "^090219^090019^", "^110200^110300^", 1)},
		{"invalid_activation_clock", strings.Replace(activation, "^090019^", "^240000^", 1)},
		{"invalid_vi_cls_code", strings.Replace(activation, "^1^Y^000000^", "^1^X^000000^", 1)},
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

// 2026-10-14 KRX H0STVIC0 releases measured live. All ten carry
// CNTG_VI_HOUR=000000 and put the release clock in VI_CNCL_HOUR.
var issue86MeasuredKRXVIReleases = []string{
	"0|H0STVIC0|001|20261014^278650^HLB바이오스텝^4^N^090800^000000^1^0^0^0.00^0^0.00^1^N",
	"0|H0STVIC0|001|20261014^253160^PLUS 200선물인버스2X^1^N^090813^000000^2^0^0^0.00^0^0.00^1^Y",
	"0|H0STVIC0|001|20261014^109860^동일금속^4^N^090814^000000^2^0^0^0.00^0^0.00^1^N",
	"0|H0STVIC0|001|20261014^391710^코닉오토메이션^4^N^090900^000000^2^0^0^0.00^0^0.00^3^N",
	"0|H0STVIC0|001|20261014^226330^신테카바이오^4^N^090900^000000^2^0^0^0.00^0^0.00^3^N",
	"0|H0STVIC0|001|20261014^236810^엔비티^4^N^090903^000000^2^0^0^0.00^0^0.00^2^N",
	"0|H0STVIC0|001|20261014^250930^예선테크^4^N^090915^000000^1^0^0^0.00^0^0.00^2^N",
	"0|H0STVIC0|001|20261014^179900^유티아이^4^N^090925^000000^1^0^0^0.00^0^0.00^1^N",
	"0|H0STVIC0|001|20261014^011080^형지I&C^4^N^090935^000000^2^0^0^0.00^0^0.00^4^N",
	"0|H0STVIC0|001|20261014^004410^서울식품^1^N^090948^000000^2^0^0^0.00^0^0.00^1^N",
}

// kisVIStream opens one local KIS socket and reads its first VI registration
// request so the caller can acknowledge it.
func kisVIStream(t *testing.T, ctx context.Context, s *Shard, date string) (*websocket.Conn, <-chan error) {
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

func sendKISVI(t *testing.T, peer *websocket.Conn, raw string) {
	t.Helper()
	if err := peer.WriteMessage(websocket.TextMessage, []byte(raw)); err != nil {
		t.Fatal(err)
	}
}

func ackKISVI(t *testing.T, peer *websocket.Conn, key string) {
	t.Helper()
	sendKISVI(t, peer, `{"header":{"tr_id":"H0STVIC0","tr_key":"`+key+`"},"body":{"rt_cd":"0","msg_cd":"OPSP0000","msg1":"SUBSCRIBE SUCCESS"}}`)
}

// waitKISVIAccepted fails as soon as the socket retires instead of waiting for
// the accepted-record count.
func waitKISVIAccepted(t *testing.T, s *Shard, done <-chan error, want int64) {
	t.Helper()
	deadline := time.Now().Add(testWaitLimit(t))
	for s.vicks.Load() < want {
		select {
		case err := <-done:
			t.Fatalf("socket retired after %d accepted VI records: %v", s.vicks.Load(), err)
		case <-time.After(time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("accepted VI records = %d, want %d", s.vicks.Load(), want)
		}
	}
}

// TestIssue86MeasuredVIReleasesKeepTheSocket covers the 2026-10-14 and
// 2026-12-07 measured releases, which all send CNTG_VI_HOUR=000000. Treating
// that as a damaged clock cut the KRX socket on every release.
func TestIssue86MeasuredVIReleasesKeepTheSocket(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	const date = "20261014"
	key := marketdata.VIEventKey(date)
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, key, "md:vi:raw") })

	s := kisTestShard(nil, false)
	s.bus = &RedisBus{rdb: rdb}
	s.kis.entry = newKISEntryState(nil)
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	}
	peer, done := kisVIStream(t, ctx, s, date)
	ackKISVI(t, peer, date)
	activation := func(code, trigger string) string {
		return "0|H0STVIC0|001|" + strings.Join([]string{date, code, "fixture", "4", "Y", "000000", trigger, "1", "0", "0", "0.00", "0", "0.00", "1", "N"}, "^")
	}
	for i, raw := range issue86MeasuredKRXVIReleases {
		fields := strings.Split(strings.SplitN(raw, "|", 4)[3], "^")
		code, cancel := fields[1], fields[5]
		sendKISVI(t, peer, activation(code, "090001"))
		sendKISVI(t, peer, raw)
		waitKISVIAccepted(t, s, done, int64(2*(i+1)))
		if rdb.HExists(ctx, viActiveKey, code).Val() {
			t.Fatalf("%s: release kept the active VI row", code)
		}
		var event map[string]string
		if err := json.Unmarshal([]byte(rdb.HGet(ctx, key, marketdata.VIEventField("krx", code, "")).Val()), &event); err != nil {
			t.Fatalf("%s: release event: %v", code, err)
		}
		if event["active"] != "false" || event["vi_time"] != cancel {
			t.Fatalf("%s: release event = %v, want active=false at %s", code, event, cancel)
		}
	}

	// 2026-12-07 09:09:06 activation and 09:11:06 release of 004690.
	const issueDate = "20261207"
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, marketdata.VIEventKey(issueDate)) })
	rdb.Del(ctx, viActiveKey, marketdata.VIEventKey(issueDate), "md:vi:raw")
	issue := kisTestShard(nil, false)
	issue.bus = &RedisBus{rdb: rdb}
	issue.kis.entry = newKISEntryState(nil)
	issue.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: issueDate}
	}
	issue.resetKISEntry(issueDate)
	for _, raw := range []string{
		"0|H0STVIC0|001|20261207^004690^삼천리^1^Y^000000^090906^2^130000^0^0.00^138400^-6.07^1^N",
		"0|H0STVIC0|001|20261207^004690^삼천리^1^N^091106^000000^2^130000^0^0.00^138400^-6.07^1^N",
	} {
		frames, _, err := issue.decodeKIS([]byte(raw))
		if err != nil || len(frames) != 1 {
			t.Fatalf("measured 004690 frame decode: %v %v", frames, err)
		}
		if err := issue.handleKISEntryFrame(ctx, frames[0].trCd, frames[0].body, time.Now()); err != nil {
			t.Fatalf("measured 004690 frame retired the socket: %v", err)
		}
	}
	if rdb.HExists(ctx, viActiveKey, "004690").Val() {
		t.Fatal("measured 004690 release kept the active VI row")
	}
	var event map[string]string
	if err := json.Unmarshal([]byte(rdb.HGet(ctx, marketdata.VIEventKey(issueDate), marketdata.VIEventField("krx", "004690", "")).Val()), &event); err != nil {
		t.Fatal(err)
	}
	if event["active"] != "false" || event["vi_time"] != "091106" {
		t.Fatalf("measured 004690 release event = %v", event)
	}

	// 2026-12-07 09:43:57 measured SKC (011790) release from the 6567fd4a
	// production log: CNTG_VI_HOUR=000000 with the release clock in
	// VI_CNCL_HOUR. It must stay an accepted release, not a damaged frame.
	const skcRelease = "0|H0STVIC0|001|20261207^011790^SKC^1^N^094357^000000^2^0^0^0.00^0^0.00^1^N"
	for _, raw := range []string{
		"0|H0STVIC0|001|20261207^011790^SKC^1^Y^000000^094300^2^0^0^0.00^0^0.00^1^N",
		skcRelease,
	} {
		frames, _, err := issue.decodeKIS([]byte(raw))
		if err != nil || len(frames) != 1 {
			t.Fatalf("measured 011790 frame decode: %v %v", frames, err)
		}
		if err := issue.handleKISEntryFrame(ctx, frames[0].trCd, frames[0].body, time.Now()); err != nil {
			t.Fatalf("measured 011790 frame retired the socket: %v", err)
		}
	}
	if rdb.HExists(ctx, viActiveKey, "011790").Val() {
		t.Fatal("measured 011790 release kept the active VI row")
	}
	var skcEvent map[string]string
	if err := json.Unmarshal([]byte(rdb.HGet(ctx, marketdata.VIEventKey(issueDate), marketdata.VIEventField("krx", "011790", "")).Val()), &skcEvent); err != nil {
		t.Fatal(err)
	}
	if skcEvent["active"] != "false" || skcEvent["vi_time"] != "094357" {
		t.Fatalf("measured 011790 release event = %v", skcEvent)
	}
}

// TestIssue86KISVIReleaseOrderingAcrossAxes keeps the #85 temporal protection
// for origin-less releases: a past or equal-time release must not erase a
// newer activation on any axis.
func TestIssue86KISVIReleaseOrderingAcrossAxes(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	const date = "20261204"
	key := marketdata.VIEventKey(date)
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, key, "md:vi:raw") })

	for _, tc := range []struct{ tr, axis, exchange string }{
		{"H0STVIC0", "krx", ""},
		{"H0NXVIC0", "nxt", ""},
		{"H0UNVIC0", "unified", "1"},
	} {
		t.Run(tc.axis, func(t *testing.T) {
			s := kisTestShard(nil, false)
			s.bus = &RedisBus{rdb: rdb}
			s.kis.entry = newKISEntryState(nil)
			s.resetKISEntry(date)
			deliver := func(cls, trigger, cancel string) error {
				values := []string{date, "005930", "fixture", "1", cls, cancel, trigger, "1", "100", "90", "10", "95", "5", "1"}
				if tc.exchange != "" {
					values = append(values, tc.exchange)
				}
				values = append(values, "N")
				frames, _, err := s.decodeKIS([]byte("0|" + tc.tr + "|1|" + strings.Join(values, "^")))
				if err != nil || len(frames) != 1 {
					t.Fatalf("decode: %v %v", frames, err)
				}
				return s.handleKISEntryFrame(ctx, tc.tr, frames[0].body, time.Now())
			}
			field := axisField(tc.axis, "005930")
			if tc.exchange != "" {
				field += ":" + tc.exchange
			}
			if err := deliver("Y", "090030", "000000"); err != nil {
				t.Fatal(err)
			}
			activation := rdb.HGet(ctx, viActiveKey, field).Val()
			if activation == "" {
				t.Fatal("activation row missing")
			}
			for _, cancel := range []string{"090020", "090030"} {
				if err := deliver("N", "000000", cancel); err != nil {
					t.Fatalf("release %s: %v", cancel, err)
				}
				if got := rdb.HGet(ctx, viActiveKey, field).Val(); got != activation {
					t.Fatalf("release %s changed the newer activation: %q", cancel, got)
				}
			}
			if err := deliver("N", "000000", "090040"); err != nil {
				t.Fatal(err)
			}
			if rdb.HExists(ctx, viActiveKey, field).Val() {
				t.Fatal("later release kept the active VI row")
			}
			var event map[string]string
			if err := json.Unmarshal([]byte(rdb.HGet(ctx, key, marketdata.VIEventField(tc.axis, "005930", tc.exchange)).Val()), &event); err != nil {
				t.Fatal(err)
			}
			if event["active"] != "false" || event["vi_time"] != "090040" {
				t.Fatalf("release event = %v", event)
			}
			// A release with a filled origin that is damaged, or that follows
			// the release clock, must still fail closed in Redis.
			for _, origin := range []string{"106099", "090100"} {
				_, err := (&RedisBus{rdb: rdb}).PublishVI(ctx, map[string]string{"axis": tc.axis, "shcode": "000660", "business_date": date,
					"active": "false", "vi_time": "090040", "recv_ts": "0", "kis_exch_cls_code": tc.exchange}, map[string]any{"CNTG_VI_HOUR": origin})
				if err == nil {
					t.Fatalf("release with origin %s did not fail closed", origin)
				}
			}
		})
	}
}

// TestIssue105ETNSevenDigitVIRoutesToCatalogCode covers the measured 7-digit ETN
// VI records (measured 2026-12-07: Q520099 and Q530083). KIS prefixes ETNs with
// Q; the catalog, desk and REST cache all use the six digits, so a VI event for
// an ETN must route to that code on every axis instead of being discarded.
func TestIssue105ETNSevenDigitVIRoutesToCatalogCode(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	const date = "20261207"
	key := marketdata.VIEventKey(date)
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, key, "md:vi:raw") })

	s := kisTestShard(nil, false)
	s.bus = &RedisBus{rdb: rdb}
	s.kis.entry = newKISEntryState(nil)
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	}
	peer, done := kisVIStream(t, ctx, s, date)
	ackKISVI(t, peer, date)
	record := func(code, cls, cancel, trigger, exchange string) string {
		values := []string{date, code, "fixture", "4", cls, cancel, trigger, "1", "0", "0", "0.00", "0", "0.00", "1"}
		if exchange != "" {
			values = append(values, exchange)
		}
		return strings.Join(append(values, "N"), "^")
	}
	// The measured 2026-12-07 09:44:59 H0STVIC0 frame, verbatim but with its
	// activation/release clocks. ETP_YN=Y marks the ETN.
	measured := func(cls, cancel, trigger string) string {
		return strings.Join([]string{date, "Q520099", "미래에셋 인버스 2X 반도체 ETN", "1", cls, cancel, trigger,
			"1", "0", "0", "0.00", "0", "0.00", "1", "Y"}, "^")
	}
	field := func(axis, code, exchange string) string {
		if exchange != "" {
			return axis + ":" + code + ":" + exchange
		}
		return axisField(axis, code)
	}
	eventActive := func(axis, code, exchange string) string {
		var event map[string]string
		if err := json.Unmarshal([]byte(rdb.HGet(ctx, key, marketdata.VIEventField(axis, code, exchange)).Val()), &event); err != nil {
			t.Fatalf("%s:%s event: %v", axis, code, err)
		}
		return event["active"]
	}

	// Activation: the measured ETN on KRX plus Q530083 on NXT and unified.
	sendKISVI(t, peer, "0|H0STVIC0|001|"+measured("Y", "000000", "094459"))
	sendKISVI(t, peer, "0|H0NXVIC0|001|"+record("Q530083", "Y", "000000", "090001", ""))
	sendKISVI(t, peer, "0|H0UNVIC0|001|"+record("Q530083", "Y", "000000", "090002", "1"))
	waitKISVIAccepted(t, s, done, 3)
	for _, tc := range []struct{ axis, code, exchange string }{
		{"krx", "520099", ""}, {"nxt", "530083", ""}, {"unified", "530083", "1"},
	} {
		if !rdb.HExists(ctx, viActiveKey, field(tc.axis, tc.code, tc.exchange)).Val() {
			t.Fatalf("%s active VI %s missing", tc.axis, tc.code)
		}
		if got := eventActive(tc.axis, tc.code, tc.exchange); got != "true" {
			t.Fatalf("%s event active = %q, want true", tc.axis, got)
		}
	}
	// A routed ETN must not trip the unidentified-axis fail-closed.
	s.kis.entry.mu.Lock()
	for k, c := range s.kis.entry.vi {
		if c.Reason == "unidentified_vi_record" {
			s.kis.entry.mu.Unlock()
			t.Fatalf("routed ETN VI failed axis %q closed: %+v", k, c)
		}
	}
	s.kis.entry.mu.Unlock()

	// Release (CNTG_VI_HOUR=000000) clears the active rows on every axis and
	// must not retire the socket.
	sendKISVI(t, peer, "0|H0STVIC0|001|"+measured("N", "094500", "000000"))
	sendKISVI(t, peer, "0|H0NXVIC0|001|"+record("Q530083", "N", "090003", "000000", ""))
	sendKISVI(t, peer, "0|H0UNVIC0|001|"+record("Q530083", "N", "090004", "000000", "1"))
	waitKISVIAccepted(t, s, done, 6)
	for _, tc := range []struct{ axis, code, exchange string }{
		{"krx", "520099", ""}, {"nxt", "530083", ""}, {"unified", "530083", "1"},
	} {
		if rdb.HExists(ctx, viActiveKey, field(tc.axis, tc.code, tc.exchange)).Val() {
			t.Fatalf("%s release kept active VI %s", tc.axis, tc.code)
		}
		if got := eventActive(tc.axis, tc.code, tc.exchange); got != "false" {
			t.Fatalf("%s release event active = %q, want false", tc.axis, got)
		}
	}

	// Lowercase q normalizes too; a non-numeric suffix and a foreign prefix do
	// not route (they fail the KRX axis closed instead).
	sendKISVI(t, peer, "0|H0STVIC0|001|"+record("q500067", "Y", "000000", "091000", ""))
	waitKISVIAccepted(t, s, done, 7)
	if !rdb.HExists(ctx, viActiveKey, "500067").Val() {
		t.Fatal("lowercase ETN q500067 did not route to 500067")
	}
	sendKISVI(t, peer, "0|H0STVIC0|001|"+record("Q53008A", "Y", "000000", "091100", ""))
	sendKISVI(t, peer, "0|H0STVIC0|001|"+record("A530083", "Y", "000000", "091101", ""))
	// A following normal record proves the earlier frames were all processed.
	sendKISVI(t, peer, "0|H0STVIC0|001|"+record("005930", "Y", "000000", "091102", ""))
	waitKISVIAccepted(t, s, done, 8)
	if rdb.HExists(ctx, viActiveKey, "Q53008A").Val() || rdb.HExists(ctx, viActiveKey, "A530083").Val() {
		t.Fatal("unidentified ETN-shaped records routed")
	}
	s.kis.entry.mu.Lock()
	reason := s.kis.entry.vi["krx"].Reason
	s.kis.entry.mu.Unlock()
	if reason != "unidentified_vi_record" {
		t.Fatalf("non-numeric/foreign prefix did not fail KRX closed: %q", reason)
	}
}

// TestIssue105KISVIUnidentifiedRecordsFailClosedPerAxis covers 15/16-field VI
// records whose MKSC_SHRN_ISCD cannot be identified (empty, Q with a non-digit,
// or a foreign 7-digit prefix). The frame is intact, so the socket stays up and
// only that axis fails closed: the gateway must not reuse a prior REST "no VI".
func TestIssue105KISVIUnidentifiedRecordsFailClosedPerAxis(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	const date = "20261207"
	key := marketdata.VIEventKey(date)
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, key, "md:vi:raw") })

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
	waitReason := func(field, reason string) {
		t.Helper()
		for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
			if status().VI[field].Reason == reason {
				return
			}
		}
		t.Fatalf("%s reason did not become %q: %+v", field, reason, status().VI[field])
	}
	peer, done := kisVIStream(t, ctx, s, date)
	ackKISVI(t, peer, date)
	alive := func(when string) {
		t.Helper()
		select {
		case err := <-done:
			t.Fatalf("%s retired the socket: %v", when, err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	// Register the other axes' date-key VI so isolation is observable.
	for _, sub := range []Sub{{"H0NXVIC0", date}, {"H0UNVIC0", date}} {
		s.prepareKISSafetyRegistration(sub)
		s.handleKISEntryACK(sub.TrCd, sub.TrKey, registerOK, time.Now())
	}
	record := func(code, trigger string, unified bool) string {
		values := []string{date, code, "fixture", "4", "Y", "000000", trigger, "1", "0", "0", "0.00", "0", "0.00", "1"}
		if unified {
			values = append(values, "1")
		}
		return strings.Join(append(values, "N"), "^")
	}

	sendKISVI(t, peer, "0|H0STVIC0|001|"+record("005930", "090001", false))
	waitKISVIAccepted(t, s, done, 1)
	before := rdb.HGet(ctx, viActiveKey, "005930").Val()
	if before == "" {
		t.Fatal("existing activation row missing")
	}

	// KRX blank code and Q53008A: the same batch's normal 000660 and the later
	// 035420 must still be processed; the existing 005930 row must not change.
	sendKISVI(t, peer, "0|H0STVIC0|002|"+record("", "090500", false)+"^"+record("000660", "090500", false))
	sendKISVI(t, peer, "0|H0STVIC0|001|"+record("Q53008A", "090600", false))
	sendKISVI(t, peer, "0|H0STVIC0|001|"+record("035420", "090800", false))
	waitKISVIAccepted(t, s, done, 3)

	if got := rdb.HGet(ctx, viActiveKey, "005930").Val(); got != before {
		t.Fatalf("unidentified records changed the existing active VI: %q", got)
	}
	if !rdb.HExists(ctx, viActiveKey, "000660").Val() || !rdb.HExists(ctx, viActiveKey, "035420").Val() {
		t.Fatal("normal record beside an unidentified one was not processed")
	}
	if got := rdb.HLen(ctx, viActiveKey).Val(); got != 3 {
		t.Fatalf("active VI rows = %d, want 3", got)
	}
	// The following normal 035420 frame must not clear the unidentified reason.
	// Same-socket re-registration may already have moved the axis to
	// waiting_for_registration_ack; either way it stays fail-closed until a new ACK.
	if got := status().VI["krx"]; got.State != "unconfirmed" || got.RegistrationAckAt != 0 ||
		(got.Reason != "unidentified_vi_record" && got.Reason != "waiting_for_registration_ack") {
		t.Fatalf("krx VI = %+v, want unconfirmed without an ACK", got)
	}
	if got := status().VI["nxt"]; got.State != "unconfirmed" || got.Reason != marketdata.KRXVIWaitingForSnapshot || got.RegistrationAckAt == 0 {
		t.Fatalf("krx failure leaked into nxt: %+v", got)
	}
	alive("KRX unidentified record")

	// NXT blank code fails only the NXT axis; KRX and unified stay as they were.
	sendKISVI(t, peer, "0|H0NXVIC0|001|"+record("", "090900", false))
	waitReason("nxt", "unidentified_vi_record")
	if got := status().VI["unified"]; got.State != "unconfirmed" || got.Reason != marketdata.KRXVIWaitingForSnapshot || got.RegistrationAckAt == 0 {
		t.Fatalf("nxt failure leaked into unified: %+v", got)
	}
	alive("NXT unidentified record")

	// Unified blank code fails only the unified axis; NXT stays as it was.
	sendKISVI(t, peer, "0|H0UNVIC0|001|"+record("", "090950", true))
	waitReason("unified", "unidentified_vi_record")
	alive("unified unidentified record")
}

// readKISRegistration reads one registration request a local KIS peer received.
func readKISRegistration(t *testing.T, peer *websocket.Conn) (tr, key, trType string) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(testWaitLimit(t))); err != nil {
		t.Fatal(err)
	}
	var message struct {
		Header map[string]string `json:"header"`
		Body   struct {
			Input map[string]string `json:"input"`
		} `json:"body"`
	}
	if err := peer.ReadJSON(&message); err != nil {
		t.Fatal(err)
	}
	return message.Body.Input["tr_id"], message.Body.Input["tr_key"], message.Header["tr_type"]
}

// ackKISRegistration answers a local registration like the KIS gateway does.
func ackKISRegistration(t *testing.T, peer *websocket.Conn, tr, key, rt, msgCD string) {
	t.Helper()
	sendKISVI(t, peer, `{"header":{"tr_id":"`+tr+`","tr_key":"`+key+`"},"body":{"rt_cd":"`+rt+`","msg_cd":"`+msgCD+`","msg1":"SUBSCRIBE"}}`)
}

// TestIssue105KISSameSocketVIFailClosedAndRecover covers the 2026-12-07 follow-up:
// an unidentified VI record must fail only its axis closed, keep the socket, and
// re-register that axis' VI on the same socket so a fresh ACK restores watching.
func TestIssue105KISSameSocketVIFailClosedAndRecover(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	const date = "20261207"
	key := marketdata.VIEventKey(date)
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, key, "md:vi:raw") })

	s := kisTestShard(nil, false)
	s.bus = &RedisBus{rdb: rdb}
	s.kis.entry = newKISEntryState(nil)
	s.kis.entry.reRegisterCooldown = 20 * time.Millisecond
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	}
	s.regInterval = 500 * time.Millisecond
	s.resetKISEntry(date)

	feed := &Feed{}
	shards := []*Shard{s}
	feed.shards.Store(&shards)
	status := func() marketdata.EntrySafety {
		return marketdata.ParseEntrySafety(map[string]string{"entry_safety": feed.entrySafetyStatus(time.Now())})
	}
	krx := func() marketdata.EntryConfirmation { return status().VI["krx"] }
	waitKRX := func(reason string) marketdata.EntryConfirmation {
		t.Helper()
		for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
			if c := krx(); c.Reason == reason {
				return c
			}
		}
		t.Fatalf("krx VI did not reach %q: %+v", reason, krx())
		return marketdata.EntryConfirmation{}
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

	for range len(s.registrations()) {
		tr, k, _ := readKISRegistration(t, peer)
		if tr == kisVITR {
			ackKISRegistration(t, peer, tr, k, "0", "OPSP0000")
		}
	}
	rev1 := waitKRX(marketdata.KRXVIWaitingForSnapshot).RegistrationRevision
	gen1 := status().SocketGeneration
	record := func(code string) string {
		return "0|H0STVIC0|001|" + strings.Join([]string{date, code, "fixture", "4", "Y", "000000", "090001", "1",
			"0", "0", "0.00", "0", "0.00", "1", "N"}, "^")
	}

	// The unidentified record fails KRX closed at once and re-registers on the
	// same socket: UNSUB first, then a new SUB with a fresh revision.
	sendKISVI(t, peer, record(""))
	if tr, k, trType := readKISRegistration(t, peer); tr != kisVITR || k != date || trType != "2" {
		t.Fatalf("expected KRX VI UNSUB, got tr=%s key=%s type=%s", tr, k, trType)
	}
	// The real KIS UNSUBSCRIBE reply (msg_cd OPSP0003) must be routed as a
	// release: it neither consumes the pending revision nor changes VI state.
	sendKISVI(t, peer, `{"header":{"tr_id":"`+kisVITR+`","tr_key":"`+date+`"},"body":{"rt_cd":"0","msg_cd":"OPSP0003","msg1":"UNSUBSCRIBE SUCCESS"}}`)
	if c := krx(); c.State != "unconfirmed" || c.Reason != kisVIUnidentifiedReason || c.RegistrationAckAt != 0 || c.RegistrationRevision != rev1 {
		t.Fatalf("krx VI across the UNSUB gap = %+v", c)
	}
	select {
	case err := <-done:
		t.Fatalf("unidentified record retired the socket: %v", err)
	default:
	}
	if tr, k, trType := readKISRegistration(t, peer); tr != kisVITR || k != date || trType != "1" {
		t.Fatalf("expected KRX VI SUB, got tr=%s key=%s type=%s", tr, k, trType)
	}
	if c := krx(); c.State != "unconfirmed" || c.Reason != "waiting_for_registration_ack" || c.RegistrationAckAt != 0 || c.RegistrationRevision <= rev1 {
		t.Fatalf("krx VI after re-registration SUB = %+v", c)
	}
	s.kis.entry.mu.Lock()
	pending := len(s.kis.entry.pending[Sub{kisVITR, date}])
	s.kis.entry.mu.Unlock()
	if pending != 1 {
		t.Fatalf("UNSUB reply polluted the pending queue: %d entries, want only the new revision", pending)
	}

	// The new ACK restores candidate verification on the same socket.
	ackKISRegistration(t, peer, kisVITR, date, "0", "OPSP0000")
	recovered := waitKRX(marketdata.KRXVIWaitingForSnapshot)
	if recovered.RegistrationRevision <= rev1 || recovered.RegistrationAckAt == 0 || status().SocketGeneration != gen1 {
		t.Fatalf("same-socket re-registration ACK = %+v gen=%d want >%d same gen %d", recovered, status().SocketGeneration, rev1, gen1)
	}

	// A refused re-registration keeps the axis fail-closed with the broker code.
	sendKISVI(t, peer, record(""))
	if tr, _, trType := readKISRegistration(t, peer); tr != kisVITR || trType != "2" {
		t.Fatalf("expected second KRX VI UNSUB, got %s/%s", tr, trType)
	}
	if tr, _, trType := readKISRegistration(t, peer); tr != kisVITR || trType != "1" {
		t.Fatalf("expected second KRX VI SUB, got %s/%s", tr, trType)
	}
	ackKISRegistration(t, peer, kisVITR, date, "1", "OPSP0008")
	refused := waitKRX("registration_refused:OPSP0008")
	if refused.State != "unconfirmed" || refused.Measured {
		t.Fatalf("refused re-registration did not stay fail-closed: %+v", refused)
	}
}

// TestIssue105KISLateRegistrationACKCannotRecover covers the race where a second
// unidentified record lands after the re-registration SUB but before its ACK.
// The old ACK must not restore the axis; only the next round's ACK may.
func TestIssue105KISLateRegistrationACKCannotRecover(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	const date = "20261207"
	key := marketdata.VIEventKey(date)
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, key, "md:vi:raw") })

	s := kisTestShard(nil, false)
	s.bus = &RedisBus{rdb: rdb}
	s.kis.entry = newKISEntryState(nil)
	s.kis.entry.reRegisterCooldown = 500 * time.Millisecond
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	}
	s.regInterval = 25 * time.Millisecond
	s.resetKISEntry(date)

	feed := &Feed{}
	shards := []*Shard{s}
	feed.shards.Store(&shards)
	krx := func() marketdata.EntryConfirmation {
		return marketdata.ParseEntrySafety(map[string]string{"entry_safety": feed.entrySafetyStatus(time.Now())}).VI["krx"]
	}
	waitKRX := func(reason string) marketdata.EntryConfirmation {
		t.Helper()
		for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
			if c := krx(); c.Reason == reason {
				return c
			}
		}
		t.Fatalf("krx VI did not reach %q: %+v", reason, krx())
		return marketdata.EntryConfirmation{}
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
	for range len(s.registrations()) {
		tr, k, _ := readKISRegistration(t, peer)
		if tr == kisVITR {
			ackKISRegistration(t, peer, tr, k, "0", "OPSP0000")
		}
	}
	rev1 := waitKRX(marketdata.KRXVIWaitingForSnapshot).RegistrationRevision
	record := func(code string) string {
		return "0|H0STVIC0|001|" + strings.Join([]string{date, code, "fixture", "4", "Y", "000000", "090001", "1",
			"0", "0", "0.00", "0", "0.00", "1", "N"}, "^")
	}

	// First re-registration reaches the wire but its ACK is held back.
	sendKISVI(t, peer, record(""))
	if tr, _, trType := readKISRegistration(t, peer); tr != kisVITR || trType != "2" {
		t.Fatalf("expected first KRX VI UNSUB, got %s/%s", tr, trType)
	}
	if tr, _, trType := readKISRegistration(t, peer); tr != kisVITR || trType != "1" {
		t.Fatalf("expected first KRX VI SUB, got %s/%s", tr, trType)
	}

	// A second unidentified record arrives before that ACK. The late ACK for the
	// first re-registration must be dropped as a revision mismatch. Send the ACK
	// first and only then a normal record, so the reader has processed the ACK
	// before the LastReceivedAt sync becomes observable (FIFO on one socket).
	sendKISVI(t, peer, record(""))
	ackKISRegistration(t, peer, kisVITR, date, "0", "OPSP0000")
	sendKISVI(t, peer, record("000660"))
	for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
		if krx().LastReceivedAt > 0 {
			break
		}
	}
	if krx().LastReceivedAt == 0 {
		t.Fatalf("normal record never synced the reader after the late ACK: %+v", krx())
	}
	if c := krx(); c.State != "unconfirmed" || c.Reason != kisVIUnidentifiedReason || c.RegistrationAckAt != 0 {
		t.Fatalf("late ACK restored the axis: %+v", c)
	}

	// After the cooldown the same socket re-registers again; only that ACK recovers.
	if tr, _, trType := readKISRegistration(t, peer); tr != kisVITR || trType != "2" {
		t.Fatalf("expected second KRX VI UNSUB, got %s/%s", tr, trType)
	}
	if tr, _, trType := readKISRegistration(t, peer); tr != kisVITR || trType != "1" {
		t.Fatalf("expected second KRX VI SUB, got %s/%s", tr, trType)
	}
	ackKISRegistration(t, peer, kisVITR, date, "0", "OPSP0000")
	recovered := waitKRX(marketdata.KRXVIWaitingForSnapshot)
	if recovered.RegistrationRevision <= rev1 || recovered.RegistrationAckAt == 0 {
		t.Fatalf("second re-registration ACK = %+v want revision >%d", recovered, rev1)
	}
}

// TestIssue105KISNXTVIReRegisterKeepsOtherAxesIsolated covers the three-axis
// date-key contract: a blank NXT record fails only nxt closed, re-registers
// H0NXVIC0/<date> on the same socket, and recovers it with a newer revision
// while KRX and unified keep their own registration state.
func TestIssue105KISNXTVIReRegisterKeepsOtherAxesIsolated(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	const date, code = "20261207", "005930"
	key := marketdata.VIEventKey(date)
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, key, "md:vi:raw") })

	s := kisTestShard(nil, false)
	s.bus = &RedisBus{rdb: rdb}
	s.kis.entry = newKISEntryState(nil)
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	}
	s.regInterval = 500 * time.Millisecond
	s.resetKISEntry(date)

	feed := &Feed{}
	shards := []*Shard{s}
	feed.shards.Store(&shards)
	status := func() marketdata.EntrySafety {
		return marketdata.ParseEntrySafety(map[string]string{"entry_safety": feed.entrySafetyStatus(time.Now())})
	}
	waitField := func(field, reason string) marketdata.EntryConfirmation {
		t.Helper()
		for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
			if c := status().VI[field]; c.Reason == reason {
				return c
			}
		}
		t.Fatalf("%s did not reach %q: %+v", field, reason, status().VI[field])
		return marketdata.EntryConfirmation{}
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
	for range len(s.registrations()) {
		tr, k, _ := readKISRegistration(t, peer)
		ackKISRegistration(t, peer, tr, k, "0", "OPSP0000")
	}
	revKRX := waitField("krx", marketdata.KRXVIWaitingForSnapshot)
	revNXT := waitField("nxt", marketdata.KRXVIWaitingForSnapshot)
	revUnified := waitField("unified", marketdata.KRXVIWaitingForSnapshot)
	gen := status().SocketGeneration

	record := func(code string) string {
		return strings.Join([]string{date, code, "fixture", "4", "Y", "000000", "090001", "1",
			"0", "0", "0.00", "0", "0.00", "1", "N"}, "^")
	}
	sendKISVI(t, peer, "0|H0NXVIC0|001|"+record(""))
	if tr, k, trType := readKISRegistration(t, peer); tr != "H0NXVIC0" || k != date || trType != "2" {
		t.Fatalf("expected NXT VI UNSUB, got tr=%s key=%s type=%s", tr, k, trType)
	}
	if c := status().VI["nxt"]; c.State != "unconfirmed" || c.Reason != kisVIUnidentifiedReason || c.RegistrationAckAt != 0 || c.RegistrationRevision != revNXT.RegistrationRevision {
		t.Fatalf("nxt across the UNSUB gap = %+v", c)
	}
	select {
	case err := <-done:
		t.Fatalf("NXT unidentified record retired the socket: %v", err)
	default:
	}
	if tr, k, trType := readKISRegistration(t, peer); tr != "H0NXVIC0" || k != date || trType != "1" {
		t.Fatalf("expected NXT VI SUB, got tr=%s key=%s type=%s", tr, k, trType)
	}
	ackKISRegistration(t, peer, "H0NXVIC0", date, "0", "OPSP0000")
	recovered := waitField("nxt", marketdata.KRXVIWaitingForSnapshot)
	if recovered.RegistrationRevision <= revNXT.RegistrationRevision || recovered.RegistrationAckAt == 0 {
		t.Fatalf("nxt re-registration = %+v want revision >%d", recovered, revNXT.RegistrationRevision)
	}
	if got := status(); got.SocketGeneration != gen || got.VI["krx"].Reason != revKRX.Reason ||
		got.VI["krx"].RegistrationRevision != revKRX.RegistrationRevision ||
		got.VI["unified"].Reason != revUnified.Reason ||
		got.VI["unified"].RegistrationRevision != revUnified.RegistrationRevision {
		t.Fatalf("NXT re-registration leaked across axes: %+v", got.VI)
	}
}

// readInitialDateVISubs consumes the three measured date-key VI requests an
// untouched KIS shard sends on first connect (krx, nxt, unified).
func readInitialDateVISubs(t *testing.T, peer *websocket.Conn, date string) map[string]Sub {
	t.Helper()
	seen := map[string]Sub{}
	for i := 0; i < 3; i++ {
		tr, k, trType := readKISRegistration(t, peer)
		if trType != "1" || k != date {
			t.Fatalf("expected initial date-key VI SUB, got tr=%s key=%s type=%s", tr, k, trType)
		}
		if _, vi, ok := kisSafetyTR(tr); !ok || !vi {
			t.Fatalf("unexpected initial safety registration %s/%s", tr, k)
		}
		seen[tr] = Sub{tr, k}
	}
	return seen
}

func ackInitialOtherVIAxes(t *testing.T, peer *websocket.Conn, seen map[string]Sub, keep string) {
	t.Helper()
	for tr, sub := range seen {
		if tr == keep {
			continue
		}
		ackKISRegistration(t, peer, tr, sub.TrKey, "0", "OPSP0000")
	}
}

func waitKISVIAxesReason(t *testing.T, s *Shard, reason string, axes ...string) {
	t.Helper()
	for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
		ok := true
		s.kis.entry.mu.Lock()
		for _, axis := range axes {
			if s.kis.entry.vi[axis].Reason != reason {
				ok = false
			}
		}
		s.kis.entry.mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatalf("VI axes %v did not reach %q", axes, reason)
}

// issue86SimpleVIStream starts one local KIS socket for a shard whose only
// desired registration is H0STVIC0/<date>, returning the peer and the shard's
// current VI status helper.
func issue86SimpleVIStream(t *testing.T, ctx context.Context, date string, setup func(*Shard)) (*Shard, *websocket.Conn, <-chan error, func() marketdata.EntryConfirmation) {
	t.Helper()
	rdb := testRedis(t)
	key := marketdata.VIEventKey(date)
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, key, "md:vi:raw") })

	s := kisTestShard(nil, false)
	s.bus = &RedisBus{rdb: rdb}
	s.kis.entry = newKISEntryState(nil)
	s.regInterval = 20 * time.Millisecond
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	}
	if setup != nil {
		setup(s)
	}
	s.resetKISEntry(date)

	feed := &Feed{}
	shards := []*Shard{s}
	feed.shards.Store(&shards)
	krx := func() marketdata.EntryConfirmation {
		return marketdata.ParseEntrySafety(map[string]string{"entry_safety": feed.entrySafetyStatus(time.Now())}).VI["krx"]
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
	return s, peer, done, krx
}

// waitIssue86KRX polls the KRX VI status until reason matches.
func waitIssue86KRX(t *testing.T, krx func() marketdata.EntryConfirmation, reason string) marketdata.EntryConfirmation {
	t.Helper()
	for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
		if c := krx(); c.Reason == reason {
			return c
		}
	}
	t.Fatalf("krx VI did not reach %q: %+v", reason, krx())
	return marketdata.EntryConfirmation{}
}

func issue86Alive(t *testing.T, done <-chan error, when string) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("%s retired the socket: %v", when, err)
	default:
	}
}

// TestIssue86KISVICalendarRecoveryReregistersSameSocket covers the measured
// 2026-12-08 failure: a transient calendar timeout erased the KRX VI ACK
// fail-closed, then the same business date returned and the axis was left
// waiting_for_registration_ack forever because no VI re-registration followed.
func TestIssue86KISVICalendarRecoveryReregistersSameSocket(t *testing.T) {
	ctx := context.Background()
	const date = "20261208"
	var calMu sync.Mutex
	calendar := SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	setCalendar := func(v SessionState) { calMu.Lock(); calendar = v; calMu.Unlock() }
	s, peer, done, krx := issue86SimpleVIStream(t, ctx, date, func(s *Shard) {
		s.domesticSession = func() SessionState { calMu.Lock(); defer calMu.Unlock(); return calendar }
	})

	feed := &Feed{}
	shards := []*Shard{s}
	feed.shards.Store(&shards)

	readInitialDateVISubs(t, peer, date)
	ackKISRegistration(t, peer, kisVITR, date, "0", "OPSP0000")
	rev1 := waitIssue86KRX(t, krx, marketdata.KRXVIWaitingForSnapshot).RegistrationRevision
	gen1 := marketdata.ParseEntrySafety(map[string]string{"entry_safety": feed.entrySafetyStatus(time.Now())}).SocketGeneration

	// A transient calendar outage fails the axis closed but keeps the socket.
	setCalendar(SessionState{CalendarState: "Unknown"})
	feed.refreshKISEntryDate()
	if c := krx(); c.State != "unconfirmed" || c.Reason != "business_date_unconfirmed" || c.RegistrationAckAt != 0 {
		t.Fatalf("calendar uncertainty = %+v, want fail-closed", c)
	}
	issue86Alive(t, done, "calendar uncertainty")

	// The same business date returns: the old ACK is not restored; the tracked
	// VI subscription is re-registered on this socket.
	setCalendar(SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date})
	feed.refreshKISEntryDate()
	// All three measured axes were reset to business_date_unconfirmed, so the
	// same socket re-registers each date-key VI subscription (UNSUB then SUB).
	unsub, resub := map[string]bool{}, map[string]bool{}
	for i := 0; i < 6; i++ {
		tr, k, trType := readKISRegistration(t, peer)
		if _, vi, ok := kisSafetyTR(tr); !ok || !vi || k != date {
			t.Fatalf("expected date-key VI re-registration, got tr=%s key=%s type=%s", tr, k, trType)
		}
		switch trType {
		case "2":
			unsub[tr] = true
		case "1":
			resub[tr] = true
		default:
			t.Fatalf("unexpected re-registration type=%s tr=%s", trType, tr)
		}
	}
	for _, tr := range []string{kisVITR, "H0NXVIC0", "H0UNVIC0"} {
		if !unsub[tr] || !resub[tr] {
			t.Fatalf("missing same-socket re-registration for %s: unsub=%v sub=%v", tr, unsub, resub)
		}
	}
	if c := krx(); c.Reason != "waiting_for_registration_ack" || c.RegistrationAckAt != 0 || c.RegistrationRevision <= rev1 {
		t.Fatalf("krx VI across the re-registration gap = %+v, want a fresh revision > %d", c, rev1)
	}
	issue86Alive(t, done, "same-day VI re-registration")

	ackKISRegistration(t, peer, kisVITR, date, "0", "OPSP0000")
	recovered := waitIssue86KRX(t, krx, marketdata.KRXVIWaitingForSnapshot)
	if recovered.RegistrationRevision <= rev1 || recovered.RegistrationAckAt == 0 {
		t.Fatalf("same-socket re-registration ACK = %+v want revision >%d", recovered, rev1)
	}
	if gen := marketdata.ParseEntrySafety(map[string]string{"entry_safety": feed.entrySafetyStatus(time.Now())}).SocketGeneration; gen != gen1 {
		t.Fatalf("recovery changed the socket generation: %d -> %d", gen1, gen)
	}
}

// TestIssue86KISVIAckTimeoutReregistersSameSocket covers a KIS gateway that
// never answers a VI subscribe: after ackTimeout the same socket re-registers,
// and a late ACK for the old revision must not recover the axis.
func TestIssue86KISVIAckTimeoutReregistersSameSocket(t *testing.T) {
	ctx := context.Background()
	const date = "20261208"
	s, peer, done, krx := issue86SimpleVIStream(t, ctx, date, func(s *Shard) {
		s.regInterval = 10 * time.Millisecond
		s.kis.entry.ackTimeout = 120 * time.Millisecond
		s.kis.entry.reRegisterCooldown = 20 * time.Millisecond
	})
	sub := Sub{kisVITR, date}
	rev := func() uint64 {
		s.kis.entry.mu.Lock()
		defer s.kis.entry.mu.Unlock()
		return s.kis.entry.registrations[sub]
	}
	pendingLen := func() int {
		s.kis.entry.mu.Lock()
		defer s.kis.entry.mu.Unlock()
		return len(s.kis.entry.pending[sub])
	}
	waitPending := func(n int) {
		t.Helper()
		for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
			if pendingLen() == n {
				return
			}
		}
		t.Fatalf("pending queue never reached %d (got %d)", n, pendingLen())
	}

	// The KRX SUB is left unanswered; the other two axes are acknowledged so
	// only KRX's ACK timeout drives this re-registration.
	seen := readInitialDateVISubs(t, peer, date)
	ackInitialOtherVIAxes(t, peer, seen, kisVITR)
	waitKISVIAxesReason(t, s, marketdata.KRXVIWaitingForSnapshot, "nxt", "unified")
	rev1 := rev()
	waitPending(1)

	// After the ACK timeout the same socket sends UNSUB then a fresh SUB.
	if tr, _, trType := readKISRegistration(t, peer); tr != kisVITR || trType != "2" {
		t.Fatalf("expected VI UNSUB after ack timeout, got %s/%s", tr, trType)
	}
	if tr, _, trType := readKISRegistration(t, peer); tr != kisVITR || trType != "1" {
		t.Fatalf("expected VI SUB after ack timeout, got %s/%s", tr, trType)
	}
	rev2 := rev()
	if rev2 <= rev1 {
		t.Fatalf("re-registration revision = %d, want > %d", rev2, rev1)
	}
	waitPending(2)

	// A late ACK for the old revision consumes its FIFO slot but must be
	// dropped as a revision mismatch.
	ackKISRegistration(t, peer, kisVITR, date, "0", "OPSP0000")
	waitPending(1)
	if c := krx(); c.State != "unconfirmed" || c.Reason != "waiting_for_registration_ack" || c.RegistrationAckAt != 0 || c.RegistrationRevision != rev2 {
		t.Fatalf("late old-revision ACK changed the axis: %+v", c)
	}
	issue86Alive(t, done, "late old-revision ACK")

	// The new revision's ACK recovers on the same socket.
	ackKISRegistration(t, peer, kisVITR, date, "0", "OPSP0000")
	recovered := waitIssue86KRX(t, krx, marketdata.KRXVIWaitingForSnapshot)
	if recovered.RegistrationRevision != rev2 || recovered.RegistrationAckAt == 0 {
		t.Fatalf("new-revision ACK = %+v, want revision %d", recovered, rev2)
	}
}

// TestIssue86KISVIExplicitRefusalNoAckRetry covers an explicit VI rejection: it
// stays registration_refused:<msg_cd> and must not trigger the ACK-timeout
// re-registration, or a refused subscribe would retry forever.
func TestIssue86KISVIExplicitRefusalNoAckRetry(t *testing.T) {
	ctx := context.Background()
	const date = "20261208"
	s, peer, done, krx := issue86SimpleVIStream(t, ctx, date, func(s *Shard) {
		s.regInterval = 10 * time.Millisecond
		s.kis.entry.ackTimeout = 120 * time.Millisecond
		s.kis.entry.reRegisterCooldown = 20 * time.Millisecond
	})

	seen := readInitialDateVISubs(t, peer, date)
	ackInitialOtherVIAxes(t, peer, seen, kisVITR)
	waitKISVIAxesReason(t, s, marketdata.KRXVIWaitingForSnapshot, "nxt", "unified")
	ackKISRegistration(t, peer, kisVITR, date, "1", "OPSP0008")
	waitIssue86KRX(t, krx, "registration_refused:OPSP0008")

	// Wait past the ACK timeout: a refused registration must stay put.
	if err := peer.SetReadDeadline(time.Now().Add(220 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := peer.ReadMessage(); err == nil {
		t.Fatal("explicit refusal triggered a VI re-registration")
	}
	if c := krx(); c.State != "unconfirmed" || c.Reason != "registration_refused:OPSP0008" || c.RegistrationAckAt != 0 {
		t.Fatalf("refusal did not stay fail-closed: %+v", c)
	}
	issue86Alive(t, done, "explicit refusal")
}

// TestIssue86KISVIAckDuringCalendarGapKeepsPending covers the ACK that arrives
// while kisBusinessDate() is transiently empty: the KRX guard discards it
// without confirming the axis, but the ACK wait must survive so the timeout
// re-registers once the date is known again (otherwise the axis is stranded).
func TestIssue86KISVIAckDuringCalendarGapKeepsPending(t *testing.T) {
	ctx := context.Background()
	const date = "20261208"
	var calMu sync.Mutex
	calendar := SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	setCalendar := func(v SessionState) { calMu.Lock(); calendar = v; calMu.Unlock() }
	s, peer, done, krx := issue86SimpleVIStream(t, ctx, date, func(s *Shard) {
		s.regInterval = 10 * time.Millisecond
		s.domesticSession = func() SessionState { calMu.Lock(); defer calMu.Unlock(); return calendar }
		s.kis.entry.ackTimeout = 250 * time.Millisecond
		s.kis.entry.reRegisterCooldown = 20 * time.Millisecond
	})
	sub := Sub{kisVITR, date}

	seen := readInitialDateVISubs(t, peer, date)
	ackInitialOtherVIAxes(t, peer, seen, kisVITR)
	// Wait for the other axes' ACKs to settle before the calendar goes unknown.
	waitKISVIAxesReason(t, s, marketdata.KRXVIWaitingForSnapshot, "nxt", "unified")
	s.kis.entry.mu.Lock()
	rev1 := s.kis.entry.registrations[sub]
	s.kis.entry.mu.Unlock()

	// The ACK lands while the business date is momentarily unknown.
	setCalendar(SessionState{CalendarState: "Unknown"})
	ackKISRegistration(t, peer, kisVITR, date, "0", "OPSP0000")
	for until := time.Now().Add(testWaitLimit(t)); time.Now().Before(until); time.Sleep(time.Millisecond) {
		s.kis.entry.mu.Lock()
		pending := len(s.kis.entry.pending[sub])
		s.kis.entry.mu.Unlock()
		if pending == 0 {
			break
		}
	}
	s.kis.entry.mu.Lock()
	pending := len(s.kis.entry.pending[sub])
	_, pendingACK := s.kis.entry.ackPending[sub]
	cur := s.kis.entry.vi["krx"]
	s.kis.entry.mu.Unlock()
	if pending != 0 {
		t.Fatal("ACK was not consumed")
	}
	if !pendingACK || cur.Reason != "waiting_for_registration_ack" || cur.RegistrationRevision != rev1 {
		t.Fatalf("discarded ACK cleared the ACK wait: pending=%v vi=%+v", pendingACK, cur)
	}

	// The same date returns; the ACK timeout re-registers on the same socket.
	setCalendar(SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date})
	if tr, _, trType := readKISRegistration(t, peer); tr != kisVITR || trType != "2" {
		t.Fatalf("expected VI UNSUB after discarded ACK, got %s/%s", tr, trType)
	}
	if tr, _, trType := readKISRegistration(t, peer); tr != kisVITR || trType != "1" {
		t.Fatalf("expected VI SUB after discarded ACK, got %s/%s", tr, trType)
	}
	s.kis.entry.mu.Lock()
	rev2 := s.kis.entry.registrations[sub]
	s.kis.entry.mu.Unlock()
	if rev2 <= rev1 {
		t.Fatalf("re-registration revision = %d, want > %d", rev2, rev1)
	}
	ackKISRegistration(t, peer, kisVITR, date, "0", "OPSP0000")
	recovered := waitIssue86KRX(t, krx, marketdata.KRXVIWaitingForSnapshot)
	if recovered.RegistrationRevision != rev2 || recovered.RegistrationAckAt == 0 {
		t.Fatalf("recovery after discarded ACK = %+v, want revision %d", recovered, rev2)
	}
	issue86Alive(t, done, "discarded ACK recovery")
}

// TestIssue154FCodeVIRecordsDoNotFailTheAxis covers the 2026-12-14 measured
// H0STVIC0 frames for 9-character F-code funds (F74401BAA, F74201773): they are
// not orderable, so they must neither fail the KRX axis closed nor force a
// re-registration. Unknown forms keep failing closed.
func TestIssue154FCodeVIRecordsDoNotFailTheAxis(t *testing.T) {
	const date = "20261214"
	s := kisTestShard(nil, false)
	s.kis.entry = newKISEntryState(nil)
	s.resetKISEntry(date)
	e := s.kis.entry
	frame := func(code, cls string) map[string]any {
		return map[string]any{"BSOP_DATE": date, "MKSC_SHRN_ISCD": code, "VI_CLS_CODE": cls,
			"MRKT_DIV_CLS_CODE": "2", "ETP_YN": "N"}
	}
	snapshot := func() (marketdata.EntryConfirmation, bool, int) {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.vi["krx"], e.reRegisterAxes["krx"], len(e.registrations)
	}
	e.mu.Lock()
	e.vi["krx"] = marketdata.EntryConfirmation{State: "unconfirmed", Reason: "waiting_for_vi_snapshot", RegistrationRevision: 7}
	e.mu.Unlock()
	before, _, regs := snapshot()

	for _, code := range []string{"F74401BAA", "F74201773"} {
		for _, cls := range []string{"Y", "N"} {
			if err := s.handleKISEntryFrame(context.Background(), "H0STVIC0", frame(code, cls), time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, re, gotRegs := snapshot()
	if got != before || re || gotRegs != regs {
		t.Fatalf("F-code VI changed the axis: before=%+v after=%+v reRegister=%v registrations %d->%d", before, got, re, regs, gotRegs)
	}

	for _, code := range []string{"", "Z74401BAA", "F7440", "F74401BAAA", "F74401baa"} {
		s.kis.entry.mu.Lock()
		e.reRegisterAxes["krx"] = false
		e.vi["krx"] = before
		s.kis.entry.mu.Unlock()
		if err := s.handleKISEntryFrame(context.Background(), "H0STVIC0", frame(code, "Y"), time.Now()); err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		c, r := e.vi["krx"], e.reRegisterAxes["krx"]
		e.mu.Unlock()
		if c.Reason != "unidentified_vi_record" || !r {
			t.Fatalf("%q: reason=%q reRegister=%v, want fail-closed + re-register", code, c.Reason, r)
		}
	}
}
