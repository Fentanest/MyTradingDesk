package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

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
