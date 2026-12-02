package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWriterOwnerCloseFlushesObservedPrefix(t *testing.T) {
	for _, c := range []struct{ code, market, tr, session string }{
		{"GE", "us-nyse", "GSC", "after"}, {"AAPL", "us-nasdaq", "GSC", "after"},
		{"AMEXFIX", "us-amex", "GSC", "after"}, {"005930", "kospi", "US3", "regular"},
	} {
		for _, closeKind := range []string{"socket", "registration"} {
			t.Run(c.market+"/"+closeKind, func(t *testing.T) {
				rdb := testRedis(t)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				authority := openTestAuthority(t, rdb, lastKey(c.code), candleKey(c.code))
				// Another live sink keeps the authority hash present during rotation.
				keep := allocateAuthorityReceipt(t, authority, authorityTestSink("KEEPFIX"))
				if err := authority.Activate(ctx, keep); err != nil {
					t.Fatal(err)
				}
				sub := Sub{TrCd: c.tr, TrKey: c.code}
				sink := writerSinkFor(Symbol{Shcode: c.code, Market: c.market}, sub, "unified")
				old := allocateAuthorityReceipt(t, authority, sink)
				if err := authority.Activate(ctx, old); err != nil {
					t.Fatal(err)
				}
				roller := newMinuteRollerWithObservations(rdb, newObservationStore())
				configureTestLegacyCandleDefault(roller)
				bus := &RedisBus{rdb: rdb, roller: roller, observations: roller.observations}
				bus.AttachWriterAuthority(authority)
				bus.defaultRealtime.axis.Store("unified")
				at := time.Now().Add(-time.Minute)
				k := at.In(kstZone)
				roller.MarkCaptureStartAuthorized(ctx, c.code, time.Unix(minuteTsKST(at), 0).Add(-time.Second), old)
				snap := func(price string) map[string]string {
					return map[string]string{"shcode": c.code, "market": c.market, "price": price, "trade_volume": "1",
						"kor_date": k.Format("20060102"), "kor_time": k.Format("150405"), "recv_ts": strconv.FormatInt(at.UnixMilli(), 10), "session_code": c.session}
				}
				publish := func(price string, receipt WriterReceipt) {
					t.Helper()
					if o, err := bus.publishTickAuthorized(ctx, snap(price), observationRef{}, receipt); o != WriterAccepted || err != nil {
						t.Fatal("fixture tick not accepted")
					}
				}
				readBar := func() minuteBar {
					t.Helper()
					raw, err := rdb.LIndex(ctx, candleKey(c.code), -1).Bytes()
					if err != nil {
						t.Fatal(err)
					}
					var bar minuteBar
					if err := json.Unmarshal(raw, &bar); err != nil {
						t.Fatal(err)
					}
					return bar
				}
				publish("100", old)
				stateKey, err := roller.rollerStateKey(c.code, old)
				if err != nil {
					t.Fatal(err)
				}
				roller.mu.Lock()
				roller.lastPublishedAt[stateKey] = time.Now().Add(time.Hour)
				roller.mu.Unlock()
				publish("103", old)
				if bar := readBar(); bar.Cls != 100 || bar.CaptureCoverage != "complete" {
					t.Fatal("fixture did not hold the unflushed old prefix")
				}
				g := &writerGeneration{authority: authority, receipts: map[Sub]WriterReceipt{sub: old}, active: map[string]bool{old.Token: true}}
				closeOwner := func() {
					if closeKind == "socket" {
						g.retireAll(ctx, bus, time.Now())
					} else {
						g.retireRegistration(ctx, bus, sub, time.Now())
					}
				}
				var logs bytes.Buffer
				previousLog := log.Writer()
				log.SetOutput(&logs)
				defer log.SetOutput(previousLog)
				closeOwner()
				saved := readBar()
				if saved.Open != 100 || saved.High != 103 || saved.Low != 100 || saved.Cls != 103 || saved.Vol != 2 || saved.OwnerID != old.OwnerID || saved.CaptureCoverage != "partial" || saved.Finality != "forming" || saved.FlushSeq != 2 {
					t.Fatal("owner close did not persist the last observed partial prefix before retirement")
				}
				roller.mu.Lock()
				detached := roller.cur[stateKey] == nil && !roller.captureAuthority[stateKey].valid()
				roller.mu.Unlock()
				if !detached {
					t.Fatal("retired owner still buffered")
				}
				closeOwner()
				if readBar().FlushSeq != saved.FlushSeq {
					t.Fatal("owner close flushed twice")
				}
				if o, _ := bus.publishTickAuthorized(ctx, snap("999"), observationRef{}, old); o != WriterRejectedRetired {
					t.Fatal("retired tick fence was weakened")
				}
				newer := allocateAuthorityReceipt(t, authority, sink)
				if err := authority.Activate(ctx, newer); err != nil {
					t.Fatal(err)
				}
				pub := rdb.Subscribe(ctx, tickChannel(c.code))
				defer pub.Close()
				if _, err := pub.Receive(ctx); err != nil {
					t.Fatal(err)
				}
				publish("101", newer)
				message, err := pub.ReceiveMessage(ctx)
				if err != nil {
					t.Fatal(err)
				}
				var published map[string]string
				if json.Unmarshal([]byte(message.Payload), &published) != nil || published["price"] != "101" {
					t.Fatal("new tick not fanned out")
				}
				current := readBar()
				price, _ := rdb.HGet(ctx, lastKey(c.code), "price").Result()
				if current.Open != 101 || current.High != 101 || current.Low != 101 || current.Cls != 101 || current.Vol != 1 || current.OwnerID != newer.OwnerID || current.CaptureCoverage != "partial" || current.Finality != "forming" || price != "101" {
					t.Fatal("new partial atom changed or mixed owners")
				}
				if n, _ := rdb.LLen(ctx, candleKey(c.code)).Result(); n != 1 {
					t.Fatal("same-minute replacement or gap policy changed")
				}
				if strings.Contains(logs.String(), "candle bar rejected") {
					t.Fatal("owner close still caused a candle rejection")
				}
				t.Logf("market=%s close=%s old_saved=103 old_flush_seq=2 detached=true retired_tick=fenced candle_rejections=0 new_tick=101 new_candle=101 new_volume=1", c.market, closeKind)
			})
		}
	}
}

func TestWriterOwnerCloseLeavesSuccessorBuffered(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	code := "__owner_close_successor__"
	authority := openTestAuthority(t, rdb, candleKey(code))
	sink := authorityTestSink(code)
	old := allocateAuthorityReceipt(t, authority, sink)
	if err := authority.Activate(ctx, old); err != nil {
		t.Fatal(err)
	}
	if !authority.Retire(ctx, old) {
		t.Fatal("old owner not retired")
	}
	newer := allocateAuthorityReceipt(t, authority, sink)
	if err := authority.Activate(ctx, newer); err != nil {
		t.Fatal(err)
	}
	roller := newMinuteRollerWithObservations(rdb, nil)
	roller.authority = authority
	configureTestLegacyCandleDefault(roller)
	at := time.Now()
	roller.MarkCaptureStartAuthorized(ctx, code, at, newer)
	roller.observeWithAuthorityAt(ctx, code, 101, 1, at, at, "regular", observationRef{}, newer)
	g := &writerGeneration{authority: authority, receipts: map[Sub]WriterReceipt{{TrCd: "US3", TrKey: code}: old}, active: map[string]bool{old.Token: true}}
	g.retireAll(ctx, &RedisBus{roller: roller}, at)
	stateKey, err := roller.rollerStateKey(code, newer)
	if err != nil {
		t.Fatal(err)
	}
	roller.mu.Lock()
	defer roller.mu.Unlock()
	if roller.cur[stateKey] == nil || !roller.cur[stateKey].authority.same(newer) || !roller.captureAuthority[stateKey].same(newer) {
		t.Fatal("late old close detached the successor")
	}
}
