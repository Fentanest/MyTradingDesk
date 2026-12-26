package main

// L2-55: the KIS domestic quote streams (H0STASP0/H0NXASP0/H0UNASP0) already
// carry the expected-execution columns. These tests prove that the feed parses
// them into the shared auction body names and publishes/retires through the
// existing LS lifecycle, by axis, without touching the orderbook path.
import (
	"context"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"maps"
	"sync"
	"testing"
	"time"
)

type auctionKiSRetire struct {
	fields map[string]string
	reason string
}

type recordingAuctionStore struct {
	mu      sync.Mutex
	starts  int
	writes  []map[string]string
	renews  int
	retires []auctionKiSRetire
}

func (r *recordingAuctionStore) startAuction(context.Context, map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts++
	return nil
}
func (r *recordingAuctionStore) writeAuction(_ context.Context, fields map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes = append(r.writes, maps.Clone(fields))
	return nil
}
func (r *recordingAuctionStore) renewAuction(context.Context, map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.renews++
	return nil
}
func (r *recordingAuctionStore) retireAuction(_ context.Context, fields map[string]string, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.retires = append(r.retires, auctionKiSRetire{fields: maps.Clone(fields), reason: reason})
	return nil
}

// auctionKISShard builds a KIS session that also owns the opening-auction
// window for krx and unified (NXT has no call-auction window in the product).
func auctionKISShard(t *testing.T) (*Shard, *recordingAuctionStore) {
	t.Helper()
	key := kisKey{ID: "kis:1", Name: "한투 #1", App: "fixture-app", Sec: "fixture-sec", Active: true}
	s := NewKISShard(7, Config{AuctionIndication: true, FeedMode: "unified", KISWSURL: "ws://fixture.invalid"}, key,
		newKISApprovals("http://fixture.invalid"), []Symbol{{Shcode: "005930", Market: "kospi"}}, nil, nil,
		func() string { return "본장" })
	w := auctionWindow{Phase: KrxOpeningAuction, Start: testkit.KST(2026, time.September, 25, 8, 30, 0), End: testkit.KST(2026, time.September, 25, 9, 0, 0)}
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", MarketTradingDate: "20260925", KrxPhase: KrxOpeningAuction,
			AuctionWindows: map[string][]auctionWindow{"krx": {w}, "unified": {w}}}
	}
	store := &recordingAuctionStore{}
	s.auction.store = store
	return s, store
}

func kisAuctionValues(hour, price, volume, exch string) map[string]string {
	values := map[string]string{
		"MKSC_SHRN_ISCD":      "005930",
		"BSOP_HOUR":           "085000",
		"HOUR_CLS_CODE":       hour,
		"ASKP1":               "72500",
		"BIDP1":               "72400",
		"ASKP_RSQN1":          "120",
		"BIDP_RSQN1":          "340",
		"TOTAL_ASKP_RSQN":     "5000",
		"TOTAL_BIDP_RSQN":     "6000",
		"ANTC_CNPR":           price,
		"ANTC_CNQN":           volume,
		"ANTC_VOL":            "999999", // cumulative; must never become expected_volume
		"ANTC_CNTG_VRSS":      "700",
		"ANTC_CNTG_VRSS_SIGN": "2",
		"ANTC_CNTG_PRDY_CTRT": "0.97",
	}
	if exch != "" {
		values["ANTC_EXCH_CLS_CODE"] = exch
	}
	return values
}

func decodeKISAuctionFrame(t *testing.T, s *Shard, tr string, columns []string, values map[string]string) kisFrame {
	t.Helper()
	frames, _, err := s.decodeKIS([]byte("0|" + tr + "|001|" + kisLine(columns, values)))
	if err != nil || len(frames) != 1 {
		t.Fatalf("%s frames=%d err=%v", tr, len(frames), err)
	}
	return frames[0]
}

// The raw pipe records are the official 63/62/65-column layouts. For every axis
// the parsed frame exposes HOUR_CLS_CODE and the expected fields under the shared
// auction names, and publishing yields one activation with ANTC_CNQN (never
// ANTC_VOL) as the expected volume.
func TestKISAuctionPublishesExpectedExecutionForEveryAxis(t *testing.T) {
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	axes := []struct {
		tr, venue string
		columns   []string
		exch      string
		exchname  string
	}{
		{kisKRXQuoteTR, "krx", kisKRXQuoteColumns, "", ""},
		{kisNXTQuoteTR, "nxt", kisNXTQuoteColumns, "", ""},
		{kisDomesticQuoteTR, "unified", kisDomesticQuoteColumns, "1", "KRX"},
	}
	for _, axis := range axes {
		t.Run(axis.venue, func(t *testing.T) {
			s, store := auctionKISShard(t)
			frame := decodeKISAuctionFrame(t, s, axis.tr, axis.columns, kisAuctionValues("B", "72400", "1500", axis.exch))
			if toStr(frame.body["hour_cls_code"]) != "B" ||
				toStr(frame.body["yeprice"]) != "72400" ||
				toStr(frame.body["yevolume"]) != "1500" ||
				toStr(frame.body["jnilchange"]) != "700" ||
				toStr(frame.body["jnilysign"]) != "2" ||
				toStr(frame.body["jnilydrate"]) != "0.97" ||
				toStr(frame.body["yofferho0"]) != "72500" ||
				toStr(frame.body["ybidho0"]) != "72400" ||
				toStr(frame.body["yofferrem0"]) != "120" ||
				toStr(frame.body["ybidrem0"]) != "340" {
				t.Fatalf("parsed body=%v", frame.body)
			}
			if toStr(frame.body["exchname"]) != axis.exchname {
				t.Fatalf("exchname=%q want %q", toStr(frame.body["exchname"]), axis.exchname)
			}
			s.handleKISAuctionFrame(context.Background(), 1, frame.trCd, frame.header, frame.body, now)
			sub := Sub{frame.trCd, "005930"}
			s.auction.mu.Lock()
			active := s.auction.active[sub]
			s.auction.mu.Unlock()
			if active == nil || !active.Ready {
				t.Fatalf("%s: no active activation", axis.venue)
			}
			if active.Fields["state"] != "available" || active.Fields["expected_price"] != "72400" ||
				active.Fields["expected_volume"] != "1500" || active.Fields["expected_ask"] != "72500" ||
				active.Fields["expected_bid"] != "72400" || active.Fields["expected_ask_qty"] != "120" ||
				active.Fields["expected_bid_qty"] != "340" || active.Fields["activation_id"] == "" ||
				active.Fields["venue"] != axis.venue || active.Fields["hour_cls_code"] != "B" {
				t.Fatalf("%s fields=%v", axis.venue, active.Fields)
			}
			if store.starts != 1 || len(store.writes) != 1 || len(store.retires) != 0 {
				t.Fatalf("%s store starts=%d writes=%d retires=%d", axis.venue, store.starts, len(store.writes), len(store.retires))
			}
		})
	}
}

// A zero expected price at 08:30~08:40 is published as unavailable/sentinel, not
// as a fake 0. Switching to HOUR_CLS_CODE=0 then retires immediately, and later
// regular-market frames do no extra writes.
func TestKISAuctionSentinelAndImmediateRetire(t *testing.T) {
	s, store := auctionKISShard(t)
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	frame := decodeKISAuctionFrame(t, s, kisKRXQuoteTR, kisKRXQuoteColumns, kisAuctionValues("B", "0", "0", ""))
	sub := Sub{kisKRXQuoteTR, "005930"}
	ctx := context.Background()
	s.handleKISAuctionFrame(ctx, 1, frame.trCd, frame.header, frame.body, now)
	if v := s.auction.active[sub]; v == nil || v.Fields["state"] != "unavailable" || v.Fields["reason"] != "sentinel" {
		t.Fatalf("sentinel=%+v", v)
	}
	frame.body["hour_cls_code"] = "0"
	s.handleKISAuctionFrame(ctx, 1, frame.trCd, frame.header, frame.body, now.Add(time.Second))
	if s.auction.active[sub] != nil {
		t.Fatal("active auction survived regular-market frame")
	}
	if len(store.retires) != 1 || store.retires[0].reason != "outside_auction" {
		t.Fatalf("retires=%v", store.retires)
	}
	writes := len(store.writes)
	s.handleKISAuctionFrame(ctx, 1, frame.trCd, frame.header, frame.body, now.Add(2*time.Second))
	if len(store.writes) != writes || len(store.retires) != 1 {
		t.Fatalf("regular-market frame wrote again: writes=%d retires=%d", len(store.writes), len(store.retires))
	}
}

// FEED_AUCTION_INDICATION=off keeps the orderbook translation valid and writes
// nothing to the auction keys.
func TestKISAuctionOffLeavesOrderbookUntouched(t *testing.T) {
	key := kisKey{ID: "kis:1", Name: "한투 #1", App: "fixture-app", Sec: "fixture-sec", Active: true}
	s := NewKISShard(7, Config{AuctionIndication: false, FeedMode: "unified", KISWSURL: "ws://fixture.invalid"}, key,
		newKISApprovals("http://fixture.invalid"), []Symbol{{Shcode: "005930", Market: "kospi"}}, nil, nil,
		func() string { return "본장" })
	store := &recordingAuctionStore{}
	s.auction.store = store
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	frame := decodeKISAuctionFrame(t, s, kisKRXQuoteTR, kisKRXQuoteColumns, kisAuctionValues("B", "72400", "1500", ""))
	snap := normalizeQuoteAt("005930", "kospi", frame.body, "unified", now)
	if snap["ask_prices"] == "" || !validObservationPayload(frame.trCd, frame.body, snap) {
		t.Fatalf("orderbook translation broken: %v", snap)
	}
	s.handleKISAuctionFrame(context.Background(), 1, frame.trCd, frame.header, frame.body, now)
	if len(s.auction.active) != 0 || store.starts != 0 || len(store.writes) != 0 || len(store.retires) != 0 {
		t.Fatalf("off wrote auction: active=%d starts=%d writes=%d retires=%d",
			len(s.auction.active), store.starts, len(store.writes), len(store.retires))
	}
}

// handleFrame is the single dispatch point shared with LS. A translated KIS quote
// frame must reach the auction lifecycle there (this is the call-site evidence).
func TestKISAuctionDispatchesThroughHandleFrame(t *testing.T) {
	s, store := auctionKISShard(t)
	symbol := Symbol{Shcode: "005930", Market: "kospi"}
	rows := []plannedRegistration{}
	for _, tr := range []string{kisKRXQuoteTR, kisNXTQuoteTR, kisDomesticQuoteTR} {
		rows = append(rows, plannedRegistration{Sub: Sub{tr, "005930"}, Symbol: symbol})
	}
	s.setPlannedRegistrations(sessionPlan{Symbols: []Symbol{symbol}, Rows: rows})
	// PublishOrderbook returns before touching Redis when authority is attached
	// and no writer receipt exists; it must not affect the auction assertion.
	s.bus = &RedisBus{authority: &WriterAuthority{}}
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	for tr, columns := range map[string][]string{
		kisKRXQuoteTR:      kisKRXQuoteColumns,
		kisNXTQuoteTR:      kisNXTQuoteColumns,
		kisDomesticQuoteTR: kisDomesticQuoteColumns,
	} {
		values := kisAuctionValues("B", "72400", "1500", "1")
		frame := decodeKISAuctionFrame(t, s, tr, columns, values)
		if err := s.handleFrame(context.Background(), 1, nil, frame.trCd, frame.header, frame.body, now); err != nil {
			t.Fatalf("%s handleFrame: %v", tr, err)
		}
	}
	if len(s.auction.active) != 3 || len(store.writes) != 3 {
		t.Fatalf("active=%d writes=%d", len(s.auction.active), len(store.writes))
	}
}

// A late frame for a released registration is dropped by the writer-authority
// release check before the orderbook publish; it must not revive the auction.
func TestKISAuctionReleasedFrameDoesNotRevive(t *testing.T) {
	s, store := auctionKISShard(t)
	symbol := Symbol{Shcode: "005930", Market: "kospi"}
	s.setPlannedRegistrations(sessionPlan{Symbols: []Symbol{symbol}, Rows: []plannedRegistration{
		{Sub: Sub{kisKRXQuoteTR, "005930"}, Symbol: symbol},
	}})
	s.bus = &RedisBus{authority: &WriterAuthority{}}
	s.handoffs = &registrationHandoffs{claims: map[string]registrationClaim{}}
	writers := &writerGeneration{receipts: map[Sub]WriterReceipt{}, active: map[string]bool{}}
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	frame := decodeKISAuctionFrame(t, s, kisKRXQuoteTR, kisKRXQuoteColumns, kisAuctionValues("B", "72400", "1500", ""))
	if err := s.handleFrame(context.Background(), 1, writers, frame.trCd, frame.header, frame.body, now); err != nil {
		t.Fatalf("released frame must be dropped, not fail the socket: %v", err)
	}
	if s.releasedFrames.Load() != 1 {
		t.Fatalf("releasedFrames=%d", s.releasedFrames.Load())
	}
	if len(s.auction.active) != 0 || store.starts != 0 || len(store.writes) != 0 || len(store.retires) != 0 {
		t.Fatalf("released frame revived auction: active=%d starts=%d writes=%d retires=%d",
			len(s.auction.active), store.starts, len(store.writes), len(store.retires))
	}
}

// Unsubscribing a KIS quote registration and ending the connection both remove
// the activation through the shared retire path.
func TestKISAuctionReleaseAndConnectionEnd(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*Shard, Sub) error
		want string
	}{
		{"release", func(s *Shard, sub Sub) error {
			s.kis.approval = "fixture-approval"
			client, peer := observationPair(t)
			peer.SetReadDeadline(time.Now().Add(2 * time.Second))
			sent := map[Sub]struct{}{sub: {}}
			if err := s.releaseRegistrationSet(context.Background(), client, sent, nil, nil); err != nil {
				return err
			}
			_, _, _ = peer.ReadMessage()
			return nil
		}, "unsubscribed"},
		{"connection_end", func(s *Shard, _ Sub) error {
			s.endAuctions(context.Background(), 1)
			return nil
		}, "connection_ended"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, store := auctionKISShard(t)
			now := testkit.KST(2026, time.September, 25, 8, 50, 0)
			frame := decodeKISAuctionFrame(t, s, kisKRXQuoteTR, kisKRXQuoteColumns, kisAuctionValues("B", "72400", "1500", ""))
			sub := Sub{kisKRXQuoteTR, "005930"}
			s.handleKISAuctionFrame(context.Background(), 1, frame.trCd, frame.header, frame.body, now)
			if s.auction.active[sub] == nil {
				t.Fatal("setup activation missing")
			}
			if err := tc.run(s, sub); err != nil {
				t.Fatal(err)
			}
			if s.auction.active[sub] != nil {
				t.Fatal("activation survived cleanup")
			}
			if len(store.retires) != 1 || store.retires[0].reason != tc.want {
				t.Fatalf("retires=%v want %q", store.retires, tc.want)
			}
		})
	}
}
