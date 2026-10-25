package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSWP13F5DeskOnlyDemand(t *testing.T) {
	feed, kis, ls, master, codes, _ := swP13F2FullFeed(t)
	feed.cfg.WatchlistRoot = ""
	feed.cfg.DeskDemandPath = filepath.Join(t.TempDir(), "desk.json")
	write := func(ids []string) {
		t.Helper()
		rows := map[string]string{}
		for _, id := range ids {
			rows[id] = time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
		}
		raw, _ := json.Marshal(deskDemandFile{SchemaVersion: 1, Symbols: rows})
		if err := os.WriteFile(feed.cfg.DeskDemandPath, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write([]string{"kr:" + codes[0]})
	in := feed.loadDemandInputs()
	feed.applyDemandChange(in)
	feed.applyDeskOrderbookDemand(in.desk)
	if !kis.hasSymbol(master[0]) || ls.hasSymbol(master[0]) || !kis.quotes.wants("kr:"+codes[0]) {
		t.Fatal("desk-only demand must subscribe KIS trade and book")
	}
	signature := in.signature()
	write(nil)
	in = feed.loadDemandInputs()
	if signature == in.signature() {
		t.Fatal("desk close missing from demand signature")
	}
	feed.applyDemandChange(in)
	feed.applyDeskOrderbookDemand(in.desk)
	if kis.hasSymbol(master[0]) || len(kis.quotes.deskList()) != 0 {
		t.Fatal("desk close retained demand")
	}
}

func TestSWP13F5DeskPriorityOverlapAndUSControl(t *testing.T) {
	feed, kis, ls, master, codes, in := swP13F2FullFeed(t)
	// Higher priority watchlist fills KIS. A desk-only symbol must overflow to LS.
	in.desk = map[string]time.Time{"kr:" + codes[0]: time.Now().Add(time.Minute), "kr:" + codes[testKISSymbolCap]: time.Now().Add(time.Minute), "us:WMT": time.Now().Add(time.Minute)}
	feed.applyDemandChange(in)
	feed.applyDeskOrderbookDemand(in.desk)
	if len(kis.symbolSnapshot()) != testKISSymbolCap || !kis.hasSymbol(master[0]) || !ls.hasSymbol(master[testKISSymbolCap]) || !ls.quotes.wants("us:WMT") {
		t.Fatal("desk displaced watchlist, duplicated overlap or moved US book off LS")
	}
	in.desk = nil
	feed.applyDemandChange(in)
	feed.applyDeskOrderbookDemand(nil)
	if !kis.hasSymbol(master[0]) || ls.hasSymbol(master[testKISSymbolCap]) || !ls.hasSymbol(usSymbol("NAS", "WMT")) {
		t.Fatal("closing desk removed independent watch demand or retained desk-only trade")
	}
}

func TestSWP13F5SixDeskBooksAndPersistence(t *testing.T) {
	feed, kis, ls, _, codes, in := swP13F2FullFeed(t)
	// Fill both base budgets: KIS cap trades + safety/notices; LS 195 trades.
	master, allCodes := krCodes(1, testKISSymbolCap+194)
	feed.demand.lookup = newDemandLookup(master, []Symbol{usSymbol("NAS", "WMT")})
	in.watchDomestic = allCodes
	bus, _ := observationTestBus(t, nil)
	writer, err := OpenLastKnownWriter(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	bus.lastKnown = writer
	ls.bus = bus
	for _, count := range []int{2, 6} {
		in.desk = map[string]time.Time{}
		for i := 0; i < count; i++ {
			in.desk["kr:"+codes[i]] = time.Now().Add(time.Duration(count-i) * time.Minute)
		}
		feed.applyDemandChange(in)
		feed.applyDeskOrderbookDemand(in.desk)
		if len(kis.quotes.deskList()) != 1 || len(ls.quotes.deskList()) != count-1 {
			t.Fatalf("%d desks: KIS=%v LS=%v", count, kis.quotes.deskList(), ls.quotes.deskList())
		}
		if len(kis.registrations()) != 41 || len(ls.registrations()) != 195+count-1 {
			t.Fatalf("full budgets: KIS=%d LS=%d", len(kis.registrations()), len(ls.registrations()))
		}
	}
	var book Sub
	for _, sub := range ls.registrations() {
		if sub.TrCd == "UH1" {
			book = sub
			break
		}
	}
	if book.TrCd == "" {
		t.Fatal("missing overflow registration")
	}
	symbols := ls.symbolsForRegistration(book)
	if len(symbols) != 1 || !kis.hasSymbol(symbols[0]) || ls.hasSymbol(symbols[0]) {
		t.Fatal("book overflow must not duplicate or move trade")
	}
	code := symbols[0].Shcode
	body := map[string]any{"shcode": code, "hotime": "100000", "offerho1": "101", "bidho1": "100", "offerrem1": "3", "bidrem1": "4"}
	if err := ls.handleFrame(context.Background(), 1, nil, book.TrCd, map[string]any{"tr_key": book.TrKey}, body, time.Now()); err != nil {
		t.Fatal(err)
	}
	writer.flush()
	if ls.obticks.Load() != 1 || len(writer.latest) != 1 {
		t.Fatal("overflow book did not reach last-known writer")
	}
	feed.applyDeskOrderbookDemand(nil)
	ls.handleFrame(context.Background(), 1, nil, book.TrCd, map[string]any{"tr_key": book.TrKey}, body, time.Now())
	if ls.obticks.Load() != 1 || len(ls.quotes.deskList()) != 0 {
		t.Fatal("closed overflow book still accepted")
	}
}

func TestSWP13F5DeskLiveReplacementControl(t *testing.T) {
	feed, codes, in, change, read, active := swP13F4Writer(t)
	in.desk = map[string]time.Time{"kr:" + codes[2]: time.Now().Add(time.Minute), "kr:" + codes[3]: time.Now().Add(2 * time.Minute)}
	change(func() {
		in.botDomestic = codes[1:2]
		in.botLive = map[string]bool{"kr:" + codes[1]: true}
		feed.applyDemandChange(in)
		feed.applyDeskOrderbookDemand(in.desk)
	})
	// Old live A and old KIS desk C are released before live B and desk D.
	for i := 0; i < 4; i++ {
		read()
	}
	if len(active) != 41 || active[Sub{kisDomesticQuoteTR, codes[0]}] || !active[Sub{kisDomesticQuoteTR, codes[1]}] || !active[Sub{kisDomesticQuoteTR, codes[3]}] {
		t.Fatal("F4 replacement or desk reservation lost")
	}
}

func TestSWP13F5WriterInputStall(t *testing.T) {
	bus, _ := observationTestBus(t, nil)
	now := time.Now()
	w := &LastKnownWriter{lastRun: now, lastObserve: now.Add(-time.Minute), stop: make(chan struct{})}
	bus.lastKnown = w
	feed := newFeed(Config{}, bus, kstZone)
	feed.session.Store(SessionState{ExecutionOpen: true})
	shard := &Shard{}
	shard.connected.Store(true)
	shard.ticks.Store(20)
	shard.lastTickAt.Store(now.UnixMilli())
	shards := []*Shard{shard}
	feed.shards.Store(&shards)
	payload, ready := feed.healthPayload()
	status := payload["last_known_quotes"].(map[string]any)
	if ready || payload["status"] != "degraded" || status["last_error_class"] != "writer_input_stalled" {
		t.Fatalf("input stall hidden: %v", payload)
	}
	w.lastObserve = time.Now()
	payload, _ = feed.healthPayload()
	if payload["last_known_quotes"].(map[string]any)["status"] != "ok" {
		t.Fatal("observation recovery not reflected")
	}
}

func TestSWP13F5WriterIdleControl(t *testing.T) {
	now := time.Now()
	w := &LastKnownWriter{lastRun: now, lastObserve: now.Add(-time.Hour), stop: make(chan struct{})}
	for _, lastTrade := range []time.Time{{}, now.Add(-time.Minute)} {
		if got := w.statusWithInput(now, lastTrade); got["status"] != "ok" {
			t.Fatalf("idle cumulative trades treated as fresh input: %v", got)
		}
	}
	bus, _ := observationTestBus(t, nil)
	bus.lastKnown = w
	feed := newFeed(Config{}, bus, kstZone)
	shard := &Shard{}
	shard.lastTickAt.Store(now.UnixMilli())
	shard.ticks.Store(100)
	shards := []*Shard{shard}
	feed.shards.Store(&shards)
	if p, _ := feed.healthPayload(); p["last_known_quotes"].(map[string]any)["status"] != "ok" {
		t.Fatal("closed domestic session reported input stall")
	}
}

func swP13F5BreakerFixture(t *testing.T) *Shard {
	t.Helper()
	previous := lsAccountBreaker
	lsAccountBreaker = &accountTRBreaker{excluded: map[string]int64{}}
	t.Cleanup(func() { lsAccountBreaker = previous })
	return NewShard(0, Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified"}, "fixture", []Symbol{{Shcode: "005930", Market: "kospi"}}, nil, nil, true)
}

func TestSWP13F5MK2RejectionBreaker(t *testing.T) {
	s := swP13F5BreakerFixture(t)
	now := time.Now()
	if err := s.handleFrame(context.Background(), 1, nil, usIndexTR, map[string]any{"rsp_cd": "99999", "tr_cd": usIndexTR}, nil, now); err != nil {
		t.Fatal(err)
	}
	if !lsAccountBreaker.isExcluded(usIndexTR) {
		t.Fatal("MK2 rejection not isolated")
	}
	for _, sub := range s.registrations() {
		if sub.TrCd == usIndexTR {
			t.Fatal("MK2 retried after rejection")
		}
	}
	if lsAccountBreaker.exclude("SC1", now) {
		t.Fatal("stock notices must never be excluded")
	}
	// Same existing breaker handles a close before an ACK (as with futures).
	lsAccountBreaker = &accountTRBreaker{excluded: map[string]int64{}}
	s.beginNotices(context.Background(), now)
	client, peer := observationPair(t)
	defer client.Close()
	defer peer.Close()
	done := make(chan error, 1)
	go func() {
		_, err := s.sendRegistration(context.Background(), client, 1, nil, usIndexSubscriptions()[0])
		done <- err
	}()
	peer.SetReadDeadline(time.Now().Add(testWaitLimit(t)))
	if _, _, err := peer.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s.noticeSocketClosed(context.Background(), time.Now())
	if !lsAccountBreaker.isExcluded(usIndexTR) {
		t.Fatal("unconfirmed MK2 socket close repeats on reconnect")
	}
}

func TestSWP13F5MK2AcceptedControl(t *testing.T) {
	s := swP13F5BreakerFixture(t)
	now := time.Now()
	s.beginNotices(context.Background(), now)
	s.notice.futuresSends[usIndexTR] = futuresSend{sentAt: now}
	s.handleFrame(context.Background(), 1, nil, usIndexTR, map[string]any{"rsp_cd": registerOK, "tr_cd": usIndexTR}, nil, now)
	s.noticeSocketClosed(context.Background(), now.Add(time.Second))
	if lsAccountBreaker.isExcluded(usIndexTR) {
		t.Fatal("accepted MK2 excluded on later close")
	}
	found := map[string]bool{}
	for _, sub := range s.registrations() {
		found[sub.TrCd] = true
	}
	if !found[usIndexTR] || !found["SC1"] || !found["US3"] {
		t.Fatalf("system registrations lost: %v", found)
	}
}
