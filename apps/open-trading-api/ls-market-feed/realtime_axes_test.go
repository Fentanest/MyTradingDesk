package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/redis/go-redis/v9"
)

func TestRT3NativeDomesticFrames(t *testing.T) {
	symbols := []Symbol{{Shcode: "005930", Market: "kospi"}, {Shcode: "000660", Market: "kospi"}}
	s := kisTestShard(symbols, true)
	for _, tc := range []struct {
		axis, trade, book string
		width             int
		columns           []string
	}{
		{"krx", "H0STCNT0", "H0STASP0", 63, kisKRXQuoteColumns},
		{"nxt", "H0NXCNT0", "H0NXASP0", 62, kisNXTQuoteColumns},
		{"unified", "H0UNCNT0", "H0UNASP0", 66, kisDomesticQuoteColumns},
	} {
		t.Run(tc.axis, func(t *testing.T) {
			for _, tc2 := range []struct {
				tr      string
				width   int
				columns []string
				values  map[string]string
			}{
				{tc.trade, 47, kisDomesticTradeColumns, map[string]string{"STCK_PRPR": "70000", "STCK_CNTG_HOUR": "091501", "BSOP_DATE": "20261201", "MARKET_CLS_CODE": ""}},
				{tc.book, tc.width, tc.columns, map[string]string{"BSOP_HOUR": "091502", "ASKP1": "70100", "ASKP_RSQN1": "0", "TOTAL_ASKP_RSQN": "12"}},
			} {
				if len(tc2.columns) != tc2.width || registrationAxis(tc2.tr, "kospi") != tc.axis {
					t.Fatalf("%s width=%d axis=%q", tc2.tr, len(tc2.columns), registrationAxis(tc2.tr, "kospi"))
				}
				first := tc2.values
				first["MKSC_SHRN_ISCD"] = "005930"
				second := map[string]string{"MKSC_SHRN_ISCD": "000660", "STCK_PRPR": "70200", "BSOP_DATE": "20261202", "MARKET_CLS_CODE": "2", "ASKP1": "70300", "ASKP_RSQN1": "8", "TOTAL_ASKP_RSQN": "21"}
				wire := kisLine(tc2.columns, first) + "^" + kisLine(tc2.columns, second)
				frames, err := s.decodeKISData(tc2.tr, "2", wire)
				if err != nil || len(frames) != 2 || frames[1].body["shcode"] != "000660" {
					t.Fatalf("%s batch=%+v err=%v", tc2.tr, frames, err)
				}
				if _, err := s.decodeKISData(tc2.tr, "2", wire[:strings.LastIndex(wire, "^")]); err == nil {
					t.Fatalf("%s accepted a truncated batch", tc2.tr)
				}
				if tradeTRs[tc2.tr] {
					for i, want := range []struct{ date, marketClass string }{{"20261201", ""}, {"20261202", "2"}} {
						snap := normalizeTrade(toStr(frames[i].body["shcode"]), "kospi", frames[i].body, sessionStamp{}, tc.axis)
						if snap["business_date"] != want.date || snap["date"] != want.date || snap["market_cls_code"] != want.marketClass {
							t.Fatalf("%s record %d: %+v", tc2.tr, i, snap)
						}
					}
				} else {
					first := normalizeQuote("005930", "kospi", frames[0].body, tc.axis)
					second := normalizeQuote("000660", "kospi", frames[1].body, tc.axis)
					if first["axes"] != tc.axis || first["total_ask_volume"] != "12" || !strings.HasPrefix(first["ask_volumes"], "[0,") ||
						second["total_ask_volume"] != "21" || !strings.HasPrefix(second["ask_volumes"], "[8,") {
						t.Fatalf("%s books=%v %v", tc2.tr, first, second)
					}
				}
			}
		})
	}
}

func TestRT3DemandMergesNativeRegistrations(t *testing.T) {
	symbol := Symbol{Shcode: "005930", Market: "kospi"}
	lookup := newDemandLookup([]Symbol{symbol}, nil)
	input := demandInputs{watchDomestic: []string{symbol.Shcode}, activeAxes: []string{"nxt"},
		v2:     []demandRow{{Entry: symbol.Shcode, Tuple: demandTuple{Market: "kr", Listing: "kospi", Session: "nx", Tier: tierLiveRequired}, OrderbookAxes: []string{"krx"}}},
		leases: []deskDemandLease{{Market: "kr", Axis: "krx", Selected: symbol.Shcode, Orderbook: true}}}
	kis := sessionSpec{Key: "kis:0", Provider: providerKIS, Budget: 40, Reserved: 9}
	ls := sessionSpec{Key: "ls:0", Budget: 200}
	plan := planRealtimeRegistrations(lookup, input, []string{"trade", "quote"}, "unified", 0, []sessionSpec{ls, kis})
	want := map[string]int{"H0STCNT0": 1, "H0NXCNT0": 1, "H0UNCNT0": 1, "H0STASP0": 1}
	for _, r := range plan.Sessions[1].Rows {
		want[r.Sub.TrCd]--
	}
	for tr, n := range want {
		if n != 0 {
			t.Fatalf("%s count delta=%d plan=%+v", tr, n, plan.Sessions)
		}
	}
	if len(plan.Sessions[1].Rows) != 4 || len(plan.Sessions[0].Rows) != 0 || len(plan.OverflowTuples) != 0 {
		t.Fatalf("duplicated or misrouted rows: %+v", plan)
	}
	ls.Budget = 1
	plan = planRealtimeRegistrations(lookup, demandInputs{watchDomestic: []string{symbol.Shcode}, activeAxes: []string{"nxt"}}, []string{"trade"}, "unified", 0, []sessionSpec{ls})
	if rows := plan.Sessions[0].Rows; len(rows) != 1 || rows[0].Sub != (Sub{"NS3", "N005930   "}) || len(plan.OverflowTuples) != 2 {
		t.Fatalf("active-axis watchlist lost to inactive axes: %+v", plan)
	}
}

func TestRT3DynamicVIUnionAndCapacity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bot-demand.json")
	var symbols []Symbol
	for i := 1; i <= 32; i++ {
		symbols = append(symbols, Symbol{Shcode: fmt.Sprintf("%06d", i), Market: "kospi"})
	}
	lookup := newDemandLookup(symbols, nil)
	s := kisTestShard(nil, false)
	s.kis.entry = newKISEntryState(map[string][]string{"kospi": {symbols[0].Shcode}, "kosdaq": {symbols[1].Shcode}})
	seedKISNXT(s.kis.entry, "20261201", symbols[0].Shcode, symbols[1].Shcode)
	s.resetKISEntry("20261201")
	ls := sessionSpec{Key: "ls:0", Budget: 0}
	var row = func(code string, vi []string) demandRow {
		return demandRow{Entry: code, Tuple: demandTuple{Market: "kr", Listing: "kospi", Session: "nx", Tier: tierLiveRequired}, OrderbookAxes: []string{}, VIAxes: vi}
	}
	planFor := func(rows []demandRow, kinds []string) demandPlan {
		kis := sessionSpec{Key: "kis:0", Provider: providerKIS, Budget: s.subscriptionBudget(), Reserved: kisSafetySlots + kisOrderNoticeSlots}
		return planRealtimeRegistrations(lookup, demandInputs{v2: rows}, kinds, "unified", 0, []sessionSpec{ls, kis})
	}
	dynamicVI := func(plan demandPlan) []Sub {
		out := []Sub{}
		for _, row := range plan.Sessions[1].Rows {
			if _, vi, _ := kisSafetyTR(row.Sub.TrCd); vi {
				out = append(out, row.Sub)
			}
		}
		return out
	}
	if got := dynamicVI(planFor([]demandRow{row("000001", nil)}, []string{"quote"})); len(got) != 0 {
		t.Fatalf("default-off demanded VI: %v", got)
	}
	for _, axes := range []string{`["nxt"]`, `["unified"]`, `["nxt","unified"]`, `[]`} {
		raw := fmt.Sprintf(`{"schema_version":2,"symbols":[{"market":"kr","code":"000001","confirmed_listing":"kospi","market_session":"nx","tier":"live_required","required_vi_axes":%s},{"market":"kr","code":"000001","confirmed_listing":"kospi","market_session":"nx","tier":"live_required","required_vi_axes":["nxt","unified"]}]}`, axes)
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		bot, err := ReadBotDemand(path)
		if err != nil {
			t.Fatal(err)
		}
		// All three VI axes are fixed date-key safety registrations now:
		// per-symbol VI demand must consume zero dynamic slots.
		if got := dynamicVI(planFor(bot.V2, []string{"quote"})); len(got) != 0 {
			t.Fatalf("per-symbol VI consumed dynamic slots (axes=%s): %v", axes, got)
		}
	}

	demands := make([]demandRow, 0, len(symbols))
	for _, symbol := range symbols {
		demands = append(demands, row(symbol.Shcode, []string{"nxt", "unified"}))
	}
	boundary := planFor(demands[:29], []string{"trade"})
	overflow := planFor(demands[:30], []string{"trade"})
	if len(s.kisSafetySubscriptions()) != 9 || s.subscriptionBudget() != 40 ||
		boundary.Sessions[1].Registrations != 40 || len(dynamicVI(boundary)) != 0 || len(boundary.OverflowTuples) != 0 ||
		len(boundary.Sessions[1].Rows) != 29 ||
		overflow.Sessions[1].Registrations != 40 || len(dynamicVI(overflow)) != 0 ||
		len(overflow.Sessions[0].Rows) != 0 || len(overflow.OverflowTuples) != 1 ||
		overflow.OverflowTuples[0].Symbol != "000030" {
		t.Fatalf("29/30 dynamic boundary: 29=%+v 30=%+v", boundary.Sessions, overflow)
	}
	previous := map[[5]string]int{}
	for _, r := range boundary.Sessions[1].Rows {
		if r.Demand.Tier == tierLiveRequired {
			previous[r.Demand.registrationKey()] = 2
		}
	}
	newFirst := append([]demandRow{demands[29]}, demands[:29]...)
	replanned := planRealtimeRegistrations(lookup, demandInputs{v2: newFirst, previousLive: previous}, []string{"trade"}, "unified", 0,
		[]sessionSpec{ls, boundary.Sessions[1].Spec})
	if len(replanned.OverflowTuples) != 1 || replanned.OverflowTuples[0].Symbol != "000030" {
		t.Fatalf("new demand displaced admitted live demand: %+v", replanned.OverflowTuples)
	}

	s.kis.htsID = "fixture-hts"
	s.keyID = kisOrderKeyID
	s.regInterval = time.Nanosecond
	client, peer := observationPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wireDone := make(chan error, 1)
	// Inject two extra desired rows to hit the independent 41-slot wire guard.
	tooMany := boundary.Sessions[1]
	tooMany.Rows = append(append([]plannedRegistration(nil), tooMany.Rows...),
		plannedRegistration{Sub: Sub{kisNXTQuoteTR, "000030"}, Symbol: symbols[29]},
		plannedRegistration{Sub: Sub{kisKRXQuoteTR, "000030"}, Symbol: symbols[29]})
	s.setPlannedRegistrations(tooMany)
	go func() { wireDone <- s.register(ctx, client, 1) }()
	seen := map[Sub]bool{}
	for i := 0; i < 41; i++ {
		peer.SetReadDeadline(time.Now().Add(testWaitLimit(t)))
		_, raw, err := peer.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var message struct {
			Body struct {
				Input struct {
					TR  string `json:"tr_id"`
					Key string `json:"tr_key"`
				} `json:"input"`
			} `json:"body"`
		}
		if err := json.Unmarshal(raw, &message); err != nil {
			t.Fatal(err)
		}
		sub := Sub{message.Body.Input.TR, message.Body.Input.Key}
		if seen[sub] {
			t.Fatalf("duplicate wire registration %+v", sub)
		}
		seen[sub] = true
	}
	select {
	case err := <-wireDone:
		if err == nil || !strings.Contains(err.Error(), "capacity exceeded: 42") {
			t.Fatalf("42nd wire registration: %v", err)
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("failed to stop the 42nd wire registration")
	}
	for _, row := range []Sub{{"H0STVIC0", "20261201"}, {"H0NXVIC0", "20261201"}, {"H0UNVIC0", "20261201"},
		{kisNXTTradeTR, "000029"}} {
		if !seen[row] {
			t.Fatalf("expected wire registration absent: %+v", row)
		}
	}
	for _, row := range []Sub{{"H0NXVIC0", "005930"}, {"H0UNVIC0", "005930"},
		{"H0NXVIC0", "000001"}, {"H0UNVIC0", "000001"}, {"H0NXVIC0", "000030"}, {"H0UNVIC0", "000030"}} {
		if seen[row] {
			t.Fatalf("unexpected per-symbol VI wire registration: %+v", row)
		}
	}

	feed := &Feed{}
	feed.recordDemandPlan(lookup, demandInputs{}, overflow, 0, nil, nil)
	status := feed.demandStatus()
	if !strings.Contains(status["demand_overflow_tuples"], `"channel":"trade"`) ||
		!strings.Contains(status["demand_overflow_tuples"], `"symbol":"000030"`) {
		t.Fatalf("demand_overflow_tuples=%s", status["demand_overflow_tuples"])
	}
	if status["demand_unserved_tuples"] != "[]" {
		t.Fatalf("per-symbol VI demand must not report unserved tuples: %s", status["demand_unserved_tuples"])
	}
}

func TestRT3CoordinateHandoffAndUH1Journal(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	const code = "005930"
	authority := openTestAuthority(t, rdb, lastKey(code), orderbookKey(code), candleKey(code))
	journal, err := OpenLastKnownWriter(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	bus := &RedisBus{rdb: rdb, lastKnown: journal}
	bus.AttachWriterAuthority(authority)
	bus.configureDefaultRealtimeCoordinate("unified")
	symbol := Symbol{Shcode: code, Market: "kospi"}
	for _, channel := range []string{"trade", "orderbook"} {
		t.Run(channel, func(t *testing.T) {
			oldTR, newTR := kisDomesticTradeTR, "US3"
			keys := func(c marketdata.RealtimeCoordinate) (string, string) {
				key, _ := c.LastKey()
				topic, _ := c.TickChannel()
				return key, topic
			}
			legacyKey, legacyTopic := lastKey(code), tickChannel(code)
			if channel == "orderbook" {
				oldTR, newTR = kisDomesticQuoteTR, "UH1"
				keys = func(c marketdata.RealtimeCoordinate) (string, string) {
					key, _ := c.OrderbookKey()
					topic, _ := c.OrderbookTickChannel()
					return key, topic
				}
				legacyKey, legacyTopic = orderbookKey(code), obChannel(code)
			}
			old := allocateAuthorityReceipt(t, authority, writerSinkFor(symbol, Sub{oldTR, code}, "krx"))
			native := allocateAuthorityReceipt(t, authority, writerSinkFor(symbol, Sub{newTR, "U005930   "}, "nxt"))
			dataKey, topic := keys(old.Sink.coordinate())
			if old.Sink.key() != native.Sink.key() {
				t.Fatalf("provider changed the coordinate owner key: %q vs %q", old.Sink.key(), native.Sink.key())
			}
			mustActivate := func(r WriterReceipt) {
				t.Helper()
				if err := authority.Activate(ctx, r); err != nil {
					t.Fatal(err)
				}
			}
			mustActivate(old)
			both := rdb.Subscribe(ctx, topic, legacyTopic)
			defer both.Close()
			for i := 0; i < 2; i++ {
				if _, err := both.Receive(ctx); err != nil {
					t.Fatal(err)
				}
			}
			wantEvents := func() {
				t.Helper()
				seen := map[string]int{}
				for i := 0; i < 2; i++ {
					event, err := both.ReceiveTimeout(ctx, testWaitLimit(t))
					if err != nil {
						t.Fatal(err)
					}
					seen[event.(*redis.Message).Channel]++
				}
				if seen[topic] != 1 || seen[legacyTopic] != 1 {
					t.Fatal(seen)
				}
			}
			at := strconv.FormatInt(time.Now().UnixMilli(), 10)
			snap := map[string]string{"shcode": code, "market": symbol.Market, "kind": channel, "verified_axis": "unified", "price": "100", "recv_ts": at, "old_only": "1"}
			if out, err := bus.publishSnapshotAuthorized(ctx, snap, observationRef{}, old, channel); out != WriterAccepted || err != nil {
				t.Fatalf("old commit: %s %v", out, err)
			}
			wantEvents()
			if err := authority.Activate(ctx, native); err == nil {
				t.Fatal("new provider acquired the still-owned coordinate")
			}
			if err := authority.EnsureReady(ctx); err != nil || !authority.Retire(ctx, old) {
				t.Fatalf("old owner retirement failed: %v", err)
			}
			mustActivate(native)
			delete(snap, "old_only")
			snap["price"] = "200"
			if out, err := bus.publishSnapshotAuthorized(ctx, snap, observationRef{}, native, channel); out != WriterAccepted || err != nil {
				t.Fatalf("new commit: %s %v", out, err)
			}
			wantEvents()
			snap["price"] = "999"
			for _, receipt := range []WriterReceipt{old, native} {
				if receipt.same(native) {
					if err := rdb.Set(ctx, writerAuthorityRedisIncarnation, "wrong-incarnation", 0).Err(); err != nil {
						t.Fatal(err)
					}
				}
				out, err := bus.publishSnapshotAuthorized(ctx, snap, observationRef{}, receipt, channel)
				if out != WriterRejectedRetired || !errors.Is(err, errWriterRetired) {
					t.Fatalf("stale commit: %s %v", out, err)
				}
			}
			if err := rdb.Set(ctx, writerAuthorityRedisIncarnation, authority.incarnation, 0).Err(); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{legacyKey, dataKey} {
				got := rdb.HGetAll(ctx, key).Val()
				if got["price"] != "200" || (channel == "orderbook" && got["old_only"] != "") {
					t.Fatalf("%s accepted old state: %v", key, got)
				}
			}
			// A rejected commit must not reach either channel. Publish a barrier
			// after the rejected calls returned and read up to it: the rejection
			// script returns before any PUBLISH, and Redis dispatches in publish
			// order, so an emitted event would arrive before the barrier. This
			// checks "none" without letting a busy host's delivery lag pass it.
			barrier := fmt.Sprintf("rt3-reject-barrier-%d", time.Now().UnixNano())
			for _, tpc := range []string{topic, legacyTopic} {
				if err := rdb.Publish(ctx, tpc, barrier).Err(); err != nil {
					t.Fatal(err)
				}
			}
			barriers := 0
			for barriers < 2 {
				event, err := both.ReceiveTimeout(ctx, testWaitLimit(t))
				if err != nil {
					t.Fatal(err)
				}
				msg, ok := event.(*redis.Message)
				if !ok || msg.Payload != barrier {
					t.Fatalf("rejected old owner emitted %v", event)
				}
				barriers++
			}
			journal.flush()
			journal.mu.Lock()
			for _, entry := range journal.latest {
				if entry.RecordKind == channel && entry.Payload["price"] != "200" {
					t.Errorf("journal changed after rejection: %+v", entry)
				}
			}
			journal.mu.Unlock()
			if !authority.Retire(ctx, native) {
				t.Fatal("new owner retirement unconfirmed")
			}
		})
	}

	now := time.Now()
	s := NewShard(0, Config{FeedMode: "unified"}, "", nil, bus, func() string { return "regular" }, false)
	rows := []plannedRegistration{}
	for _, axis := range []string{"krx", "nxt", "unified"} {
		for _, sub := range SubscriptionsFor(symbol, []string{"trade", "quote"}, axis) {
			rows = append(rows, plannedRegistration{Sub: sub, Symbol: symbol})
		}
	}
	s.setPlannedRegistrations(sessionPlan{Rows: rows, Symbols: []Symbol{symbol}})
	generation, err := newWriterGeneration(ctx, authority, s)
	if err != nil {
		t.Fatal(err)
	}
	defer generation.retireAll(ctx, bus, now)
	for i, row := range rows {
		body := map[string]any{"shcode": code, "price": 1000 + i, "chetime": "090001", "hotime": "090001", "offerho1": 1000 + i, "offerrem1": 1}
		if row.Sub.TrCd == "UH1" {
			body["krx_offerrem1"], body["nxt_offerrem1"], body["unt_offerrem1"] = 777, 888, 22
		}
		if err := s.handleFrame(ctx, 1, generation, row.Sub.TrCd, map[string]any{"tr_key": row.Sub.TrKey}, body, now); err != nil {
			t.Fatal(err)
		}
	}
	for i, axis := range []string{"krx", "nxt", "unified"} {
		c := marketdata.RealtimeCoordinate{Market: "kr", ListingExchange: "kospi", Symbol: code, FeedAxis: axis}
		tick, _ := c.LastKey()
		book, _ := c.OrderbookKey()
		if got := rdb.HGet(ctx, tick, "price").Val(); got != strconv.Itoa(1000+i*2) {
			t.Fatalf("%s trade=%s", axis, got)
		}
		fields := rdb.HGetAll(ctx, book).Val()
		if fields["axes"] != axis || !strings.HasPrefix(fields["ask_prices"], fmt.Sprintf("[%d,", 1001+i*2)) ||
			(axis == "unified" && (fields["krx_ask_volumes"] != "" || fields["nxt_ask_volumes"] != "")) {
			t.Fatalf("%s book=%v", axis, fields)
		}
	}
	journal.flush()
	journal.mu.Lock()
	defer journal.mu.Unlock()
	for _, entry := range journal.latest {
		if entry.RecordKind == "orderbook" && entry.Payload["verified_axis"] != entry.QuoteAxis {
			t.Fatalf("cross-axis journal: %+v", entry)
		}
	}
}

func TestRT3UnifiedVIExchangeAndDamagedFrame(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	t.Cleanup(func() { rdb.Del(ctx, viActiveKey, "md:vi:raw", marketdata.VIEventKey("20261201")) })
	s := kisTestShard([]Symbol{{Shcode: "005930", Market: "kospi"}}, false)
	s.bus = &RedisBus{rdb: rdb}
	s.kis.entry = newKISEntryState(nil)
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261201"}
	}
	s.resetKISEntry("20261201")
	s.beginKISSafetyGeneration(20)
	s.connected.Store(true)
	for _, sub := range []Sub{{"H0UNVIC0", "20261201"}, {"H0NXVIC0", "20261201"}} {
		s.prepareKISSafetyRegistration(sub)
		s.handleKISEntryACK(sub.TrCd, sub.TrKey, registerOK, time.Now())
	}
	feed := &Feed{}
	shards := []*Shard{s}
	feed.shards.Store(&shards)
	status := func() marketdata.EntrySafety {
		return marketdata.ParseEntrySafety(map[string]string{"entry_safety": feed.entrySafetyStatus(time.Now())})
	}
	before := status()
	if before.SocketGeneration != 20 || before.VI["unified"].State != "unconfirmed" ||
		before.VI["unified"].Reason != marketdata.KRXVIWaitingForSnapshot || before.VI["unified"].RegistrationRevision == 0 ||
		before.VI["nxt"].State != "unconfirmed" || before.VI["nxt"].Reason != marketdata.KRXVIWaitingForSnapshot ||
		before.VI["nxt"].RegistrationRevision == 0 {
		t.Fatalf("axis date-key confirmation missing: %+v", before)
	}
	legacy := `{"source":"kis","business_date":"20261201","kis_exch_cls_code":"1","shcode":"005930","axis":"unified","active":"true"}`
	if err := rdb.HSet(ctx, viActiveKey, "unified:005930", legacy).Err(); err != nil {
		t.Fatal(err)
	}
	vi := map[string]any{"MKSC_SHRN_ISCD": "005930", "BSOP_DATE": "20261201", "VI_CLS_CODE": "Y", "CNTG_VI_HOUR": "090001"}
	for _, exchange := range []string{"1", "2"} {
		vi["EXCH_CLS_CODE"] = exchange
		if err := s.handleKISEntryFrame(ctx, "H0UNVIC0", vi, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	vi["EXCH_CLS_CODE"], vi["VI_CLS_CODE"], vi["VI_CNCL_HOUR"] = "1", "N", "090201"
	if err := s.handleKISEntryFrame(ctx, "H0UNVIC0", vi, time.Now()); err != nil {
		t.Fatal(err)
	}
	rows := rdb.HGetAll(ctx, viActiveKey).Val()
	var active map[string]string
	if len(rows) != 1 || json.Unmarshal([]byte(rows["unified:005930:2"]), &active) != nil || active["active"] != "true" {
		t.Fatalf("KRX release changed NXT VI: %v", rows)
	}
	client, peer := observationPair(t)
	done := make(chan error, 1)
	go func() { done <- s.receiveKIS(ctx, client, 20, nil) }()
	if err := peer.WriteMessage(1, []byte("0|H0UNVIC0|1|damaged")); err != nil {
		t.Fatal(err)
	}
	// The read loop applies the damaged frame synchronously and only then reads
	// the close, so its exit is the completion signal for the invalidation; no
	// wall-clock polling window decides the verdict.
	peer.Close()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("receive loop did not stop after the damaged frame")
	}
	after := status()
	if after.VI["unified"].State != "unconfirmed" || after.VI["unified"].Reason != "damaged_vi_frame" ||
		after.VI["unified"].RegistrationRevision != before.VI["unified"].RegistrationRevision ||
		after.VI["nxt"].State != "unconfirmed" || after.VI["nxt"].Reason != marketdata.KRXVIWaitingForSnapshot ||
		after.VI["nxt"].RegistrationRevision != before.VI["nxt"].RegistrationRevision {
		t.Fatalf("damaged frame scope or revision: %+v", after)
	}
}

func TestRT3DynamicVIResubscribeACK(t *testing.T) {
	for _, tc := range []struct {
		name, tr, axis string
	}{
		{name: "nxt_date_key", tr: "H0NXVIC0", axis: "nxt"},
		{name: "unified_date_key", tr: "H0UNVIC0", axis: "unified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const date = "20261202"
			shard := kisTestShard(nil, false)
			shard.kis.entry = newKISEntryState(nil)
			shard.domesticSession = func() SessionState {
				return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
			}
			shard.resetKISEntry(date)
			shard.beginKISSafetyGeneration(1)
			sub := Sub{tc.tr, date}
			key := tc.axis
			now := time.Date(2026, 12, 2, 9, 5, 0, 0, kstZone)
			ack := func(at time.Time) {
				shard.handleKISEntryACK(sub.TrCd, sub.TrKey, registerOK, at)
			}
			requireState := func(state, reason string, revision uint64, ackAt int64) {
				t.Helper()
				got := shard.kis.entry.vi[key]
				if revision == 0 || got.RegistrationRevision != revision || got.State != state ||
					got.Reason != reason || got.RegistrationAckAt != ackAt {
					t.Fatalf("VI %s: got %+v, want %s/%s at revision %d ack %d", key, got, state, reason, revision, ackAt)
				}
			}

			shard.prepareKISSafetyRegistration(sub)
			first := shard.kis.entry.vi[key].RegistrationRevision
			requireState("unconfirmed", "waiting_for_registration_ack", first, 0)
			ack(now)
			requireState("unconfirmed", marketdata.KRXVIWaitingForSnapshot, first, now.UnixMilli())

			// Same-socket re-registration assigns a fresh revision and waits for
			// its own ACK; the old ACK cannot restore the axis.
			e := shard.kis.entry
			e.mu.Lock()
			delete(e.registrations, sub)
			delete(e.ackPending, sub)
			e.mu.Unlock()
			shard.prepareKISSafetyRegistration(sub)
			second := shard.kis.entry.vi[key].RegistrationRevision
			if second <= first {
				t.Fatalf("new registration revision %d must follow %d", second, first)
			}
			requireState("unconfirmed", "waiting_for_registration_ack", second, 0)
			ack(now.Add(time.Second))
			requireState("unconfirmed", marketdata.KRXVIWaitingForSnapshot, second, now.Add(time.Second).UnixMilli())
		})
	}
}

func TestRT3LeaseExpiryAndStatusMarker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desk-orderbook-demand.json")
	now := time.Now()
	expiry := now.Add(90 * time.Second)
	raw := fmt.Sprintf(`{"schema_version":1,"symbols":{},"leases":[{"tab_id":"a","stream_id":"s","lease_seq":4,"market":"kr","axis":"nxt","selected_code":"005930","orderbook":true,"expires_at":%q}]}`, expiry.Format(time.RFC3339Nano))
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	var cache deskDemandCache
	symbol := Symbol{Shcode: "005930", Market: "kospi"}
	in := demandInputs{watchDomestic: []string{"005930"}}
	s := NewShard(0, Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified"}, "", nil, nil, nil, false)
	s.handoffs = &registrationHandoffs{}
	f := &Feed{}
	f.demand.lookup = newDemandLookup([]Symbol{symbol}, nil)
	in.desk, in.leases = cache.update(path, expiry.Add(-time.Second))
	info := cache.info
	f.applyRealtimeDemand([]*Shard{s}, in)
	if _, ok := s.carriesRegistration("NH1", "N005930   ", "005930"); !ok {
		t.Fatal("active NXT lease did not register an NXT book")
	}
	start := time.Now()
	in.desk, in.leases = cache.update(path, expiry)
	_, _, removed := f.applyRealtimeDemand([]*Shard{s}, in)
	elapsed := time.Since(start)
	if removed != 1 || info != cache.info || len(in.leases) != 0 || s.reconnects.Load() != 0 {
		t.Fatalf("expiry removed=%d elapsed=%s reconnects=%d", removed, elapsed, s.reconnects.Load())
	}
	// Applying the plan is the logic under test; how long a busy host took to
	// run it is recorded, never asserted.
	t.Logf("expiry removal apply=%s (informational)", elapsed)
	pacer := registrationPacer{gap: 12500 * time.Microsecond}
	if turn := pacer.reserve(start); !turn.Equal(start) {
		t.Fatalf("first registration delayed: %v", turn)
	}
	if turn := pacer.reserve(start); turn.Sub(start) != 12500*time.Microsecond {
		t.Fatalf("broker pacer time must be separate from applying the plan: %v", turn.Sub(start))
	}
	ctx := context.Background()
	rdb := testRedis(t)
	authority := openTestAuthority(t, rdb, "md:feed:status")
	bus := &RedisBus{rdb: rdb}
	bus.AttachWriterAuthority(authority)
	for _, observed := range []string{"1000", "2000"} {
		if err := bus.SetStatus(ctx, map[string]string{"observed_at_unix_ms": observed}); err != nil {
			t.Fatal(err)
		}
		h := rdb.HGetAll(ctx, "md:feed:status").Val()
		if h["bus_contract_version"] != "2" || h["bus_contract_v2_observed_at_unix_ms"] != h["observed_at_unix_ms"] ||
			h["bus_contract_v2_incarnation"] != rdb.Get(ctx, writerAuthorityRedisIncarnation).Val() {
			t.Fatal(h)
		}
	}
}

func TestRT3SinglePollLoopExpiresUnchangedLease(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "desk.json")
	bot := filepath.Join(root, "bot.json")
	// The requirement is which discovery cycle applies and releases the lease,
	// not how fast a busy host schedules the goroutine. The test supplies the
	// ticker's clock (Feed.discoveryTicks), so expiry is decided by tick time.
	base := time.Date(2026, time.March, 2, 9, 0, 0, 0, time.UTC)
	expiry := base.Add(2100 * time.Millisecond)
	raw := fmt.Sprintf(`{"schema_version":1,"leases":[{"tab_id":"tab","stream_id":"stream","lease_seq":1,"market":"kr","axis":"krx","selected_code":"005930","orderbook":true,"expires_at":%q}]}`, expiry.Format(time.RFC3339Nano))
	for name, contents := range map[string]string{path: raw, bot: `{"schema_version":2,"symbols":[]}`} {
		if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	written := expiry.Add(-90 * time.Second)
	if err := os.Chtimes(path, written, written); err != nil {
		t.Fatal(err)
	}
	cfg := Config{FeedMode: "unified", FillBudgetMode: "f2", DeskDemandPath: path, BotDemandPath: bot, Subscribe: []string{"trade", "quote"}, WatchlistPollSec: 15}
	f := newFeed(cfg, nil, kstZone)
	ticks := make(chan time.Time)
	f.discoveryTicks = ticks
	s := NewShard(0, cfg, "", nil, nil, nil, true)
	s.handoffs = &registrationHandoffs{}
	f.demand.lookup = newDemandLookup([]Symbol{{Shcode: "005930", Market: "kospi"}}, nil)
	shards := []*Shard{s}
	f.shards.Store(&shards)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.watchlistTicker(ctx) }()
	defer func() { cancel(); <-done }()
	step := func(at time.Time) {
		t.Helper()
		select {
		case ticks <- at:
		case <-time.After(testWaitLimit(t)):
			t.Fatal("discovery loop stopped consuming ticks")
		}
	}
	waitForChange := func(what string) {
		t.Helper()
		select {
		case <-s.registerWake:
		case <-time.After(testWaitLimit(t)):
			t.Fatal(what)
		}
	}
	// (a) a lease present on a discovery cycle registers the book on that cycle.
	step(base)
	waitForChange("lease application missed the discovery cycle")
	if _, ok := s.carriesRegistration("H1_", "005930", "005930"); !ok {
		t.Fatal("same-tick plan did not add the book")
	}
	// (b) a cycle before expires_at must not release the book even though the
	// demand file was never rewritten. The second step returns only after the
	// loop finished the first, so this reads the state after that cycle.
	step(expiry.Add(-time.Millisecond))
	step(expiry.Add(-time.Millisecond))
	if _, ok := s.carriesRegistration("H1_", "005930", "005930"); !ok {
		t.Fatal("book released before expires_at")
	}
	// (c) the first cycle at/after expires_at releases it without an mtime change.
	started := time.Now()
	step(expiry.Add(time.Nanosecond))
	waitForChange("lease expiry did not release the book")
	wall := time.Since(started)
	info, err := os.Stat(path)
	if err != nil || !info.ModTime().Equal(written) || s.reconnects.Load() != 0 {
		t.Fatalf("mtime=%v reconnects=%d err=%v", info, s.reconnects.Load(), err)
	}
	if _, ok := s.carriesRegistration("H1_", "005930", "005930"); ok {
		t.Fatal("expired book remains carried")
	}
	// Wall-clock latency is recorded for operators; it never decides the verdict.
	t.Logf("expiry-to-plan wall=%s; reconnects=0", wall)
}
