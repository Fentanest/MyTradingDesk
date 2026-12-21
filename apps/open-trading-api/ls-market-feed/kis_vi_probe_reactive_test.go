package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
)

func reactiveRedisClient(t *testing.T) *redis.Client {
	t.Helper()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mr.Close)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

func reactiveAllConfig() VIProbeReactiveConfig {
	return normalizeVIProbeReactive(VIProbeReactiveConfig{Mode: "all"})
}

// legacyUnmeasuredVIAxesForProbeTest keeps the symbol-key probe handoff tests
// exercising the retained unmeasured-axis fallback branch. Production axes are
// all date-key measured (kisMeasuredVIAxes); these tests document the fallback.
func legacyUnmeasuredVIAxesForProbeTest(t *testing.T, axes ...string) {
	t.Helper()
	old := map[string]bool{}
	for _, axis := range axes {
		old[axis] = kisMeasuredVIAxes[axis]
		kisMeasuredVIAxes[axis] = false
	}
	t.Cleanup(func() {
		for axis, value := range old {
			kisMeasuredVIAxes[axis] = value
		}
	})
}

func reactiveTestShard(t *testing.T, reactive VIProbeReactiveConfig, normal int, clock func() time.Time) *Shard {
	t.Helper()
	cfg := Config{
		FeedMode: "unified", VIProbeReactive: reactive,
		SocketJournalDir:  filepath.Join(t.TempDir(), "journal"),
		SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20,
	}
	s := NewKISShard(0, cfg, kisKey{ID: kisOrderKeyID}, nil, nil, nil, &RedisBus{rdb: reactiveRedisClient(t)}, nil)
	s.regInterval = time.Millisecond
	var rows []plannedRegistration
	for i := 0; i < normal; i++ {
		code := fmt.Sprintf("%06d", 100+i)
		rows = append(rows, plannedRegistration{Sub: Sub{kisKRXTradeTR, code}, Symbol: Symbol{Market: "kospi", Shcode: code}})
	}
	s.setPlannedRegistrations(sessionPlan{Rows: rows})
	s.kis.entry = newKISEntryState(nil)
	if s.kis.viProbe != nil && clock != nil {
		s.kis.viProbe.clock = clock
	}
	return s
}

func setEntryDate(s *Shard, date string) {
	e := s.kis.entry
	e.mu.Lock()
	e.date = date
	e.mu.Unlock()
}

func deliverKRXFrame(t *testing.T, s *Shard, date, code string, active bool, at time.Time) {
	t.Helper()
	cls, cancel, trigger := "N", "090500", "000000"
	if active {
		cls, cancel, trigger = "Y", "000000", "090001"
	}
	values := []string{date, code, "fixture", "1", cls, cancel, trigger, "1", "100", "90", "10", "95", "5", "1", "N"}
	frames, _, err := s.decodeKIS([]byte("0|H0STVIC0|1|" + strings.Join(values, "^")))
	if err != nil || len(frames) != 1 {
		t.Fatalf("decode KRX VI: %v %v", frames, err)
	}
	if err := s.handleFrame(context.Background(), 1, nil, "H0STVIC0", frames[0].header, frames[0].body, at); err != nil {
		t.Fatalf("handle KRX VI: %v", err)
	}
}

func deliverProbeN(t *testing.T, s *Shard, tr, date, code, exchange string, at time.Time) {
	t.Helper()
	values := []string{date, code, "fixture", "1", "N", "090500", "000000", "1", "100", "90", "10", "95", "5", "1"}
	if tr == "H0UNVIC0" {
		values = append(values, exchange)
	}
	values = append(values, "N")
	frames, _, err := s.decodeKIS([]byte("0|" + tr + "|1|" + strings.Join(values, "^")))
	if err != nil || len(frames) != 1 {
		t.Fatalf("decode probe frame: %v %v", frames, err)
	}
	if err := s.handleFrame(context.Background(), 1, nil, tr, frames[0].header, frames[0].body, at); err != nil {
		t.Fatalf("handle probe frame: %v", err)
	}
}

func hasProbePair(subs []Sub, code string) (bool, bool) {
	nx, un := false, false
	for _, sub := range probeSubs(subs) {
		if sub.TrKey == code {
			if sub.TrCd == "H0NXVIC0" {
				nx = true
			} else if sub.TrCd == "H0UNVIC0" {
				un = true
			}
		}
	}
	return nx, un
}

func readJournalEventsDir(t *testing.T, dir string) ([]map[string]any, []byte) {
	t.Helper()
	paths, _ := filepath.Glob(filepath.Join(dir, "socket-events-*.jsonl"))
	var raw []byte
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, b...)
	}
	var events []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal(line, &ev); err != nil {
			t.Fatal(err)
		}
		events = append(events, ev)
	}
	return events, raw
}

func startReactiveJournal(t *testing.T, s *Shard) (string, func() ([]map[string]any, []byte)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cfg := Config{SocketJournalDir: filepath.Join(t.TempDir(), "journal"), SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20}
	s.socketJournal = startSocketJournal(ctx, cfg, "boot", time.Now())
	dir := s.socketJournal.dir
	stop := func() ([]map[string]any, []byte) {
		s.socketJournal.emit(time.Now(), socketJournalEvent{Event: "process_stop", Intentional: true})
		stopSocketJournalTest(t, s.socketJournal, cancel)
		s.socketJournal = nil
		return readJournalEventsDir(t, dir)
	}
	return dir, stop
}

func reactiveEvents(events []map[string]any, event string) []map[string]any {
	var out []map[string]any
	for _, ev := range events {
		if ev["event"] == event {
			out = append(out, ev)
		}
	}
	return out
}

type reactiveWSRequest struct {
	Header map[string]string `json:"header"`
	Body   struct {
		Input map[string]string `json:"input"`
	} `json:"body"`
}

func readReactiveWSRequest(t *testing.T, peer *websocket.Conn) reactiveWSRequest {
	t.Helper()
	return readReactiveWSRequestFor(t, peer, "registration request")
}

func readReactiveWSRequestFor(t *testing.T, peer *websocket.Conn, what string) reactiveWSRequest {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	if limit := testWaitLimit(t); limit < 5*time.Second {
		deadline = time.Now().Add(limit)
	}
	if err := peer.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var msg reactiveWSRequest
	if err := peer.ReadJSON(&msg); err != nil {
		t.Fatalf("expected %s (missing wire handoff/re-registration): %v", what, err)
	}
	return msg
}

func TestReactiveVIProbeCycleCapturesReleaseFramesAndUnsubscribes(t *testing.T) {
	legacyUnmeasuredVIAxesForProbeTest(t, "nxt", "unified")
	const date, code = "20261216", "005930"
	now := time.Date(2026, 12, 16, 9, 5, 0, 0, kstZone)
	s := reactiveTestShard(t, reactiveAllConfig(), 3, func() time.Time { return now })
	setEntryDate(s, date)
	_, stopJournal := startReactiveJournal(t, s)

	deliverKRXFrame(t, s, date, code, true, now)
	subs := s.registrations()
	if nx, un := hasProbePair(subs, code); !nx || !un {
		t.Fatalf("reactive probe registrations missing: %v", probeSubs(subs))
	}

	ctx, cancel := context.WithCancel(context.Background())
	client, peer := observationPair(t)
	done := make(chan error, 1)
	go func() { done <- s.register(ctx, client, 1) }()
	stopped := false
	stopWriter := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		_ = client.Close()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("registration writer: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("registration writer did not stop")
		}
	}
	defer stopWriter()

	initial := len(subs)
	seenReactive := map[Sub]bool{}
	for i := 0; i < initial; i++ {
		req := readReactiveWSRequest(t, peer)
		if req.Header["tr_type"] != "1" {
			t.Fatalf("initial request tr_type=%q", req.Header["tr_type"])
		}
		sub := Sub{req.Body.Input["tr_id"], req.Body.Input["tr_key"]}
		if sub == (Sub{"H0NXVIC0", code}) || sub == (Sub{"H0UNVIC0", code}) {
			seenReactive[sub] = true
		}
	}
	if len(seenReactive) != 2 {
		t.Fatalf("reactive SUB requests=%v", seenReactive)
	}

	deliverProbeN(t, s, "H0NXVIC0", date, code, "", now.Add(time.Second))
	deliverProbeN(t, s, "H0UNVIC0", date, code, "2", now.Add(2*time.Second))

	unsubs := make([]Sub, 0, 2)
	for i := 0; i < 2; i++ {
		req := readReactiveWSRequest(t, peer)
		if req.Header["tr_type"] != "2" {
			t.Fatalf("release request tr_type=%q, want 2", req.Header["tr_type"])
		}
		unsubs = append(unsubs, Sub{req.Body.Input["tr_id"], req.Body.Input["tr_key"]})
	}
	if len(unsubs) != 2 {
		t.Fatalf("UNSUB requests=%v", unsubs)
	}
	for _, want := range []Sub{{"H0NXVIC0", code}, {"H0UNVIC0", code}} {
		found := false
		for _, got := range unsubs {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing UNSUB %v in %v", want, unsubs)
		}
	}
	if nx, un := hasProbePair(s.registrations(), code); nx || un {
		t.Fatalf("released probe still in registrations: %v", probeSubs(s.registrations()))
	}

	stopWriter()
	events, _ := stopJournal()

	frames := reactiveEvents(events, "vi_probe_frame")
	if len(frames) != 2 {
		t.Fatalf("vi_probe_frame count=%d: %v", len(frames), frames)
	}
	nxt, unified := frames[0], frames[1]
	if nxt["tr_id"] != "H0NXVIC0" || nxt["field_count"] != float64(15) || nxt["vi_cls_code"] != "N" || nxt["tr_key"] != code || nxt["exch_cls_code"] != nil {
		t.Fatalf("NXT N frame journal=%v", nxt)
	}
	if unified["tr_id"] != "H0UNVIC0" || unified["field_count"] != float64(16) || unified["vi_cls_code"] != "N" || unified["tr_key"] != code || unified["exch_cls_code"] != "2" {
		t.Fatalf("unified N frame journal=%v", unified)
	}
	releases := reactiveEvents(events, "vi_probe_reactive")
	var addFound, releaseFound bool
	for _, ev := range releases {
		if ev["action"] == "add" && ev["tr_key"] == code {
			addFound = true
		}
		if ev["action"] == "release" && ev["tr_key"] == code && ev["reason"] == "n_captured" {
			releaseFound = true
			if _, ok := ev["held_ms"].(float64); !ok {
				t.Fatalf("release missing held_ms: %v", ev)
			}
		}
	}
	if !addFound || !releaseFound {
		t.Fatalf("reactive events=%v", releases)
	}
}

func TestReactiveVIProbeBudgetHeadroomYieldAndCaps(t *testing.T) {
	const date = "20261216"
	base := time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone)
	fixedClock := func() time.Time { return base }

	t.Run("headroom_yield_and_demand_increase", func(t *testing.T) {
		// e.date adds three measured date-key safety registrations.
		s := reactiveTestShard(t, reactiveAllConfig(), 35, fixedClock)
		setEntryDate(s, date)
		if got := len(s.registrationSet(true)); got != 38 {
			t.Fatalf("normal registrations=%d, want 38", got)
		}
		_, stop := startReactiveJournal(t, s)
		deliverKRXFrame(t, s, date, "005930", true, base)
		if nx, un := hasProbePair(s.registrations(), "005930"); nx || un {
			t.Fatalf("headroom violated: probes added with 2 free slots")
		}
		events, _ := stop()
		budgetSkips, codeEvents := 0, 0
		for _, ev := range reactiveEvents(events, "vi_probe_reactive") {
			if ev["tr_key"] != "005930" {
				continue
			}
			codeEvents++
			if ev["action"] == "skip" && ev["reason"] == "budget" {
				budgetSkips++
			}
		}
		if budgetSkips != 1 || codeEvents != 1 {
			t.Fatalf("budget skip event=%d total=%d want 1 skip only: %v", budgetSkips, codeEvents, events)
		}

		// room 3 (37 with three date keys): a two-TR symbol would leave only 1 free slot, so yield.
		room3 := reactiveTestShard(t, reactiveAllConfig(), 34, fixedClock)
		setEntryDate(room3, date)
		deliverKRXFrame(t, room3, date, "005930", true, base)
		if nx, un := hasProbePair(room3.registrations(), "005930"); nx || un {
			t.Fatalf("room3 added probes with <2 free slots: %v", probeSubs(room3.registrations()))
		}
		// room 4 (38 with three date keys): one symbol fits and leaves exactly two free slots.
		ok := reactiveTestShard(t, reactiveAllConfig(), 33, fixedClock)
		setEntryDate(ok, date)
		deliverKRXFrame(t, ok, date, "005930", true, base)
		subs := ok.registrations()
		if nx, un := hasProbePair(subs, "005930"); !nx || !un {
			t.Fatalf("first symbol did not fit with 2-slot headroom: %v", probeSubs(subs))
		}
		if len(subs) != 38 {
			t.Fatalf("total registrations=%d want 38 (budget 40 - 2 headroom)", len(subs))
		}

		// Real demand increases while attached: the probe yields.
		yield := reactiveTestShard(t, reactiveAllConfig(), 3, fixedClock)
		setEntryDate(yield, date)
		_, stopYield := startReactiveJournal(t, yield)
		deliverKRXFrame(t, yield, date, "005930", true, base)
		if nx, un := hasProbePair(yield.registrations(), "005930"); !nx || !un {
			t.Fatal("probe did not attach")
		}
		var rows []plannedRegistration
		for i := 0; i < 37; i++ {
			code := fmt.Sprintf("%06d", 100+i)
			rows = append(rows, plannedRegistration{Sub: Sub{kisKRXQuoteTR, code}, Symbol: Symbol{Market: "kospi", Shcode: code}})
		}
		yield.setPlannedRegistrations(sessionPlan{Rows: rows})
		if nx, un := hasProbePair(yield.registrations(), "005930"); nx || un {
			t.Fatalf("probe did not yield to increased demand")
		}
		yieldEvents, _ := stopYield()
		found := false
		for _, ev := range reactiveEvents(yieldEvents, "vi_probe_reactive") {
			if ev["action"] == "release" && ev["tr_key"] == "005930" && ev["reason"] == "budget" {
				found = true
			}
		}
		if !found {
			t.Fatalf("yield journal missing: %v", yieldEvents)
		}
	})

	t.Run("budget_skip_does_not_consume_daily_ledger", func(t *testing.T) {
		cfg := reactiveAllConfig()
		cfg.DailyMax = 1
		s := reactiveTestShard(t, cfg, 35, fixedClock)
		setEntryDate(s, date)
		_, stop := startReactiveJournal(t, s)
		deliverKRXFrame(t, s, date, "005930", true, base)
		if nx, un := hasProbePair(s.registrations(), "005930"); nx || un {
			t.Fatal("budget-skipped symbol attached")
		}
		// Free the slots; the skipped symbol consumed neither chosen nor the
		// daily cap, so a new symbol can still be selected today.
		var rows []plannedRegistration
		for i := 0; i < 3; i++ {
			code := fmt.Sprintf("%06d", 100+i)
			rows = append(rows, plannedRegistration{Sub: Sub{kisKRXTradeTR, code}, Symbol: Symbol{Market: "kospi", Shcode: code}})
		}
		s.setPlannedRegistrations(sessionPlan{Rows: rows})
		deliverKRXFrame(t, s, date, "000660", true, base.Add(time.Second))
		if nx, un := hasProbePair(s.registrations(), "000660"); !nx || !un {
			t.Fatalf("daily ledger consumed by budget skip: %v", probeSubs(s.registrations()))
		}
		events, _ := stop()
		budgetSkips := 0
		for _, ev := range reactiveEvents(events, "vi_probe_reactive") {
			if ev["action"] == "skip" && ev["reason"] == "budget" && ev["tr_key"] == "005930" {
				budgetSkips++
			}
			if ev["tr_key"] == "005930" && (ev["action"] == "add" || ev["action"] == "release") {
				t.Fatalf("budget-skipped symbol recorded %v", ev)
			}
		}
		if budgetSkips != 1 {
			t.Fatalf("budget skip count=%d want 1: %v", budgetSkips, events)
		}
	})

	t.Run("concurrency_cap", func(t *testing.T) {
		s := reactiveTestShard(t, reactiveAllConfig(), 3, fixedClock)
		setEntryDate(s, date)
		deliverKRXFrame(t, s, date, "005930", true, base)
		deliverKRXFrame(t, s, date, "000660", true, base.Add(time.Second))
		deliverKRXFrame(t, s, date, "035900", true, base.Add(2*time.Second))
		subs := s.registrations()
		if nx, un := hasProbePair(subs, "005930"); !nx || !un {
			t.Fatalf("first symbol missing: %v", probeSubs(subs))
		}
		if nx, un := hasProbePair(subs, "000660"); !nx || !un {
			t.Fatalf("second symbol missing: %v", probeSubs(subs))
		}
		if nx, un := hasProbePair(subs, "035900"); nx || un {
			t.Fatalf("concurrency cap exceeded: %v", probeSubs(subs))
		}
	})

	t.Run("daily_cap_and_single_choice", func(t *testing.T) {
		cfg := reactiveAllConfig()
		cfg.DailyMax = 1
		s := reactiveTestShard(t, cfg, 3, fixedClock)
		setEntryDate(s, date)
		deliverKRXFrame(t, s, date, "005930", true, base)
		if nx, un := hasProbePair(s.registrations(), "005930"); !nx || !un {
			t.Fatal("first symbol missing")
		}
		deliverProbeN(t, s, "H0NXVIC0", date, "005930", "", base.Add(time.Second))
		deliverProbeN(t, s, "H0UNVIC0", date, "005930", "2", base.Add(2*time.Second))
		if nx, un := hasProbePair(s.registrations(), "005930"); nx || un {
			t.Fatal("released symbol still registered")
		}
		deliverKRXFrame(t, s, date, "000660", true, base.Add(3*time.Second))
		if nx, un := hasProbePair(s.registrations(), "000660"); nx || un {
			t.Fatal("daily cap allowed another symbol")
		}
		deliverKRXFrame(t, s, date, "005930", true, base.Add(4*time.Second))
		if nx, un := hasProbePair(s.registrations(), "005930"); nx || un {
			t.Fatal("same symbol chosen again on the same day")
		}
	})
}

func TestReactiveVIProbeReleaseDeadlinesAndWake(t *testing.T) {
	const date = "20261216"
	clockNow := time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return clockNow
	}
	setClock := func(at time.Time) {
		clockMu.Lock()
		clockNow = at
		clockMu.Unlock()
	}

	releaseReason := func(t *testing.T, events []map[string]any, code string) string {
		t.Helper()
		for _, ev := range reactiveEvents(events, "vi_probe_reactive") {
			if ev["action"] == "release" && ev["tr_key"] == code {
				reason, _ := ev["reason"].(string)
				return reason
			}
		}
		return ""
	}

	t.Run("hold_cap", func(t *testing.T) {
		setClock(time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone))
		s := reactiveTestShard(t, reactiveAllConfig(), 3, clock)
		setEntryDate(s, date)
		_, stop := startReactiveJournal(t, s)
		deliverKRXFrame(t, s, date, "005930", true, clockNow)
		if wait, ok := s.nextVIProbeWake(); !ok || wait != 300*time.Second {
			t.Fatalf("initial wake=%v ok=%v, want 300s", wait, ok)
		}
		setClock(clockNow.Add(299 * time.Second))
		if nx, un := hasProbePair(s.registrations(), "005930"); !nx || !un {
			t.Fatal("released before hold cap")
		}
		setClock(clockNow.Add(time.Second))
		if nx, un := hasProbePair(s.registrations(), "005930"); nx || un {
			t.Fatal("not released at hold cap")
		}
		events, _ := stop()
		if got := releaseReason(t, events, "005930"); got != "hold_cap" {
			t.Fatalf("release reason=%q want hold_cap", got)
		}
	})

	t.Run("krx_release_grace", func(t *testing.T) {
		setClock(time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone))
		s := reactiveTestShard(t, reactiveAllConfig(), 3, clock)
		setEntryDate(s, date)
		_, stop := startReactiveJournal(t, s)
		deliverKRXFrame(t, s, date, "005930", true, clockNow)
		releaseAt := clockNow.Add(30 * time.Second)
		setClock(releaseAt)
		deliverKRXFrame(t, s, date, "005930", false, releaseAt)
		if wait, ok := s.nextVIProbeWake(); !ok || wait != 90*time.Second {
			t.Fatalf("grace wake=%v ok=%v, want 90s", wait, ok)
		}
		setClock(releaseAt.Add(89 * time.Second))
		if nx, un := hasProbePair(s.registrations(), "005930"); !nx || !un {
			t.Fatal("released before grace")
		}
		setClock(releaseAt.Add(90 * time.Second))
		if nx, un := hasProbePair(s.registrations(), "005930"); nx || un {
			t.Fatal("not released after grace")
		}
		events, _ := stop()
		if got := releaseReason(t, events, "005930"); got != "krx_release_grace" {
			t.Fatalf("release reason=%q want krx_release_grace", got)
		}
	})

	t.Run("hardstop", func(t *testing.T) {
		cfg := reactiveAllConfig()
		cfg.UntilHHMM = 905
		setClock(time.Date(2026, 12, 16, 9, 3, 0, 0, kstZone))
		s := reactiveTestShard(t, cfg, 3, clock)
		setEntryDate(s, date)
		_, stop := startReactiveJournal(t, s)
		deliverKRXFrame(t, s, date, "005930", true, clockNow)
		if wait, ok := s.nextVIProbeWake(); !ok || wait != 2*time.Minute {
			t.Fatalf("hardstop wake=%v ok=%v, want 2m", wait, ok)
		}
		setClock(time.Date(2026, 12, 16, 9, 5, 0, 0, kstZone))
		if nx, un := hasProbePair(s.registrations(), "005930"); nx || un {
			t.Fatal("not released at hardstop")
		}
		deliverKRXFrame(t, s, date, "000660", true, clockNow)
		if nx, un := hasProbePair(s.registrations(), "000660"); nx || un {
			t.Fatal("new symbol accepted after hardstop")
		}
		events, _ := stop()
		if got := releaseReason(t, events, "005930"); got != "hardstop" {
			t.Fatalf("release reason=%q want hardstop", got)
		}
	})

	t.Run("day_roll_and_different_day", func(t *testing.T) {
		cfg := reactiveAllConfig()
		cfg.DailyMax = 1
		day1 := time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone)
		setClock(day1)
		s := reactiveTestShard(t, cfg, 3, clock)
		setEntryDate(s, "20261216")
		_, stop := startReactiveJournal(t, s)
		deliverKRXFrame(t, s, "20261216", "005930", true, day1)
		day2 := time.Date(2026, 12, 17, 9, 5, 0, 0, kstZone)
		setClock(day2)
		setEntryDate(s, "20261217")
		// The next day rolls the active entry and resets the daily ledger.
		deliverKRXFrame(t, s, "20261217", "005930", true, day2)
		subs := s.registrations()
		if nx, un := hasProbePair(subs, "005930"); !nx || !un {
			t.Fatalf("new-day choice not added after roll: %v", probeSubs(subs))
		}
		// A stale frame from an earlier day is ignored and leaves today's active
		// entry untouched.
		deliverKRXFrame(t, s, "20261217", "000660", true, day1.Add(2*time.Second))
		if nx, un := hasProbePair(s.registrations(), "000660"); nx || un {
			t.Fatal("stale different-day frame was accepted")
		}
		events, _ := stop()
		if got := releaseReason(t, events, "005930"); got != "day_roll" {
			t.Fatalf("release reason=%q want day_roll", got)
		}
	})
}

func TestReactiveVIProbeLeavesEntrySafetyAndRedisUntouched(t *testing.T) {
	ctx := context.Background()
	const date, code = "20261216", "005930"
	now := time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone)
	rdb := reactiveRedisClient(t)
	s := reactiveTestShard(t, reactiveAllConfig(), 3, func() time.Time { return now })
	s.bus = &RedisBus{rdb: rdb}
	setEntryDate(s, date)
	_, stop := startReactiveJournal(t, s)
	deliverKRXFrame(t, s, date, code, true, now)
	subs := s.registrations()
	if nx, un := hasProbePair(subs, code); !nx || !un {
		t.Fatal("probe did not attach")
	}
	e := s.kis.entry
	snapshot := func() string {
		e.mu.Lock()
		defer e.mu.Unlock()
		return fmt.Sprintf("%v|%v|%v|%v|%v|%v", e.vi, e.registrations, e.pending, e.ackPending, e.reRegisterAxes, kisMeasuredVIAxes)
	}
	redisSnapshot := func() string {
		active, _ := rdb.HGetAll(ctx, viActiveKey).Result()
		events, _ := rdb.HGetAll(ctx, "md:vi:events:"+date).Result()
		rawKeys, _ := rdb.Keys(ctx, "md:vi:raw*").Result()
		raw := map[string]string{}
		for _, key := range rawKeys {
			val, _ := rdb.Get(ctx, key).Result()
			raw[key] = val
		}
		return fmt.Sprintf("%v|%v|%v", active, events, raw)
	}
	before, beforeRedis, beforeVicks := snapshot(), redisSnapshot(), s.vicks.Load()

	deliverProbeN(t, s, "H0NXVIC0", date, code, "", now.Add(time.Second))
	deliverProbeN(t, s, "H0UNVIC0", date, code, "2", now.Add(2*time.Second))
	if nx, un := hasProbePair(s.registrations(), code); nx || un {
		t.Fatal("probe not released after both N frames")
	}
	// Late frames after UNSUB still belong to the diagnostic path (owned kept).
	deliverProbeN(t, s, "H0NXVIC0", date, code, "", now.Add(3*time.Second))
	deliverProbeN(t, s, "H0UNVIC0", date, code, "2", now.Add(4*time.Second))

	if after := snapshot(); after != before {
		t.Fatalf("entry_safety changed:\nbefore %s\nafter  %s", before, after)
	}
	if after := redisSnapshot(); after != beforeRedis {
		t.Fatalf("md:vi changed:\nbefore %s\nafter  %s", beforeRedis, after)
	}
	if s.vicks.Load() != beforeVicks {
		t.Fatalf("vicks changed: %d -> %d", beforeVicks, s.vicks.Load())
	}
	events, _ := stop()
	frames := reactiveEvents(events, "vi_probe_frame")
	if len(frames) != 4 {
		t.Fatalf("probe frames journaled=%d want 4 (2 cycle + 2 late)", len(frames))
	}
	foundRelease := false
	for _, ev := range reactiveEvents(events, "vi_probe_reactive") {
		if ev["action"] == "release" && ev["tr_key"] == code && ev["reason"] == "n_captured" {
			foundRelease = true
		}
	}
	if !foundRelease {
		t.Fatalf("release n_captured missing: %v", events)
	}
}

func setReactiveConfigEnv(t *testing.T, mode, file string) {
	t.Helper()
	t.Setenv("LS_FEED_VI_PROBE_REACTIVE", mode)
	t.Setenv("LS_FEED_VI_PROBE_REACTIVE_CODES_FILE", file)
	t.Setenv("LS_FEED_VI_PROBE_REACTIVE_MAX_SYMBOLS", "")
	t.Setenv("LS_FEED_VI_PROBE_REACTIVE_HOLD_SECONDS", "")
	t.Setenv("LS_FEED_VI_PROBE_REACTIVE_UNTIL", "")
	t.Setenv("LS_FEED_VI_PROBE_REACTIVE_DAILY_MAX", "")
	t.Setenv("LS_FEED_VI_PROBE_SYMBOLS", "")
}

func TestReactiveVIProbeConfigDefaultsAndFailClosed(t *testing.T) {
	t.Run("default_off", func(t *testing.T) {
		for _, mode := range []string{"", "0", " "} {
			setReactiveConfigEnv(t, mode, "")
			cfg := LoadConfig()
			if cfg.VIProbeReactive.Enabled() {
				t.Fatalf("mode %q enabled: %+v", mode, cfg.VIProbeReactive)
			}
			s := reactiveTestShard(t, cfg.VIProbeReactive, 3, nil)
			setEntryDate(s, "20261216")
			deliverKRXFrame(t, s, "20261216", "005930", true, time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone))
			subs := s.registrations()
			if nx, un := hasProbePair(subs, "005930"); nx || un {
				t.Fatalf("default config triggered probes: %v", probeSubs(subs))
			}
		}
	})

	t.Run("invalid_mode_off", func(t *testing.T) {
		for _, mode := range []string{"1", "yes", "on"} {
			setReactiveConfigEnv(t, mode, "")
			if cfg := LoadConfig().VIProbeReactive; cfg.Enabled() {
				t.Fatalf("invalid mode %q enabled: %+v", mode, cfg)
			}
		}
	})

	t.Run("file_missing_is_off_not_all", func(t *testing.T) {
		setReactiveConfigEnv(t, "file", filepath.Join(t.TempDir(), "missing.txt"))
		cfg := LoadConfig().VIProbeReactive
		if cfg.Enabled() || cfg.Mode != "" {
			t.Fatalf("missing file cfg=%+v", cfg)
		}
		s := reactiveTestShard(t, cfg, 3, nil)
		setEntryDate(s, "20261216")
		deliverKRXFrame(t, s, "20261216", "005930", true, time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone))
		if nx, un := hasProbePair(s.registrations(), "005930"); nx || un {
			t.Fatalf("file failure fell back to all: %v", probeSubs(s.registrations()))
		}
	})

	t.Run("file_format_errors", func(t *testing.T) {
		dir := t.TempDir()
		write := func(name, body string) string {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		}
		cases := map[string]string{
			"invalid_line": "005930\nBAD\n",
			"seven_digits": "0059300\n",
			"lowercase":    "00593a\n",
			"empty_list":   "# comment only\n\n",
			"too_many": func() string {
				var b strings.Builder
				for i := 0; i <= viProbeReactiveFileMaxCodes; i++ {
					fmt.Fprintf(&b, "%06d\n", i)
				}
				return b.String()
			}(),
			"oversize": "# " + strings.Repeat("x", viProbeReactiveFileMaxBytes) + "\n005930\n",
		}
		for name, body := range cases {
			path := write(name+".txt", body)
			setReactiveConfigEnv(t, "file", path)
			if cfg := LoadConfig().VIProbeReactive; cfg.Enabled() {
				t.Fatalf("%s enabled: %+v", name, cfg)
			}
		}
		validPath := write("valid.txt", "# NXT codes\n\n 005930 \n000660\n005930\n")
		setReactiveConfigEnv(t, "file", validPath)
		cfg := LoadConfig().VIProbeReactive
		if !cfg.Enabled() || cfg.Mode != "file" || len(cfg.Codes) != 2 || !cfg.Codes["005930"] || !cfg.Codes["000660"] {
			t.Fatalf("valid file cfg=%+v", cfg)
		}
		now := time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone)
		s := reactiveTestShard(t, cfg, 3, func() time.Time { return now })
		setEntryDate(s, "20261216")
		deliverKRXFrame(t, s, "20261216", "035900", true, now)
		if nx, un := hasProbePair(s.registrations(), "035900"); nx || un {
			t.Fatal("code outside file list was probed")
		}
		deliverKRXFrame(t, s, "20261216", "005930", true, now.Add(time.Second))
		if nx, un := hasProbePair(s.registrations(), "005930"); !nx || !un {
			t.Fatal("allowed code was not probed")
		}
	})

	t.Run("numeric_range_fail_closed", func(t *testing.T) {
		cases := []struct {
			key, value string
		}{
			{"LS_FEED_VI_PROBE_REACTIVE_MAX_SYMBOLS", "0"},
			{"LS_FEED_VI_PROBE_REACTIVE_MAX_SYMBOLS", "4"},
			{"LS_FEED_VI_PROBE_REACTIVE_MAX_SYMBOLS", "abc"},
			{"LS_FEED_VI_PROBE_REACTIVE_HOLD_SECONDS", "29"},
			{"LS_FEED_VI_PROBE_REACTIVE_HOLD_SECONDS", "601"},
			{"LS_FEED_VI_PROBE_REACTIVE_UNTIL", "0900"},
			{"LS_FEED_VI_PROBE_REACTIVE_UNTIL", "1531"},
			{"LS_FEED_VI_PROBE_REACTIVE_UNTIL", "0960"},
			{"LS_FEED_VI_PROBE_REACTIVE_UNTIL", "930"},
			{"LS_FEED_VI_PROBE_REACTIVE_DAILY_MAX", "0"},
			{"LS_FEED_VI_PROBE_REACTIVE_DAILY_MAX", "41"},
			{"LS_FEED_VI_PROBE_REACTIVE_DAILY_MAX", "x"},
		}
		for _, tc := range cases {
			setReactiveConfigEnv(t, "all", "")
			t.Setenv(tc.key, tc.value)
			if cfg := LoadConfig().VIProbeReactive; cfg.Enabled() {
				t.Fatalf("%s=%s enabled: %+v", tc.key, tc.value, cfg)
			}
		}
		setReactiveConfigEnv(t, "all", "")
		cfg := LoadConfig().VIProbeReactive
		if !cfg.Enabled() || cfg.Mode != "all" || cfg.MaxSymbols != 2 || cfg.HoldSeconds != 300 || cfg.UntilHHMM != 1030 || cfg.DailyMax != 20 {
			t.Fatalf("all-mode defaults=%+v", cfg)
		}
	})

	t.Run("journal_has_no_hts_id", func(t *testing.T) {
		const htsID = "fixture-hts-id-998877"
		cfg := Config{FeedMode: "unified", KISHTSID: htsID, VIProbeReactive: reactiveAllConfig(),
			SocketJournalDir: filepath.Join(t.TempDir(), "journal"), SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20}
		s := NewKISShard(0, cfg, kisKey{ID: kisOrderKeyID, SharedWithOrder: true}, nil, nil, nil, &RedisBus{rdb: reactiveRedisClient(t)}, nil)
		s.regInterval = time.Millisecond
		s.setPlannedRegistrations(sessionPlan{})
		s.kis.entry = newKISEntryState(nil)
		now := time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone)
		if s.kis.viProbe != nil {
			s.kis.viProbe.clock = func() time.Time { return now }
		}
		setEntryDate(s, "20261216")
		_, stop := startReactiveJournal(t, s)
		deliverKRXFrame(t, s, "20261216", "005930", true, now)
		_ = s.registrations()
		deliverProbeN(t, s, "H0NXVIC0", "20261216", "005930", "", now.Add(time.Second))
		deliverProbeN(t, s, "H0UNVIC0", "20261216", "005930", "2", now.Add(2*time.Second))
		events, raw := stop()
		if len(events) == 0 || strings.Contains(string(raw), htsID) {
			t.Fatalf("journal leaked HTS ID or was empty: len=%d", len(events))
		}
		if len(reactiveEvents(events, "vi_probe_reactive")) == 0 || len(reactiveEvents(events, "vi_probe_frame")) != 2 {
			t.Fatalf("journal events=%v", events)
		}
	})
}

func TestReactiveVIProbeConcurrentTriggerAndRegistrations(t *testing.T) {
	const date = "20261216"
	now := time.Date(2026, 12, 16, 9, 10, 0, 0, kstZone)
	s := reactiveTestShard(t, reactiveAllConfig(), 5, func() time.Time { return now })
	setEntryDate(s, date)
	s.bus = &RedisBus{rdb: reactiveRedisClient(t)}
	ctx := context.Background()
	var wg sync.WaitGroup
	var frames atomic.Int64
	codes := []string{"005930", "000660", "035900"}
	for i := 0; i < 3; i++ {
		code := codes[i]
		wg.Add(4)
		go func() {
			defer wg.Done()
			for j := 0; j < 30; j++ {
				s.kis.viProbe.trigger(code, now.Add(time.Duration(j)*time.Millisecond))
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 30; j++ {
				_ = s.registrations()
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				body := map[string]any{
					"BSOP_DATE": date, "MKSC_SHRN_ISCD": code, "HTS_KOR_ISNM": "fixture",
					"MRKT_DIV_CLS_CODE": "1", "VI_CLS_CODE": "Y", "VI_CNCL_HOUR": "000000",
					"CNTG_VI_HOUR": "090001", "VI_KIND_CODE": "1", "VI_PRC": "100", "VI_STND_PRC": "90",
					"VI_DPRT": "10", "VI_DMC_STND_PRC": "95", "VI_DMC_DPRT": "5", "VI_COUNT": "1", "ETP_YN": "N",
				}
				if err := s.handleKISEntryFrame(ctx, "H0STVIC0", body, now); err == nil {
					frames.Add(1)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = s.nextVIProbeWake()
				s.kis.viProbe.noteKRXRelease(code, now)
				s.kis.viProbe.noteProbeFrame("H0NXVIC0", code, "N", now)
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("concurrent reactive probe operations did not finish")
	}
	if frames.Load() == 0 {
		t.Fatal("no KRX VI frames were applied")
	}
}

func probeHandoffShard(t *testing.T, reactive VIProbeReactiveConfig, static []string, normal int, clock func() time.Time) *Shard {
	t.Helper()
	cfg := Config{
		FeedMode: "unified", VIProbeSymbols: static, VIProbeReactive: reactive,
		SocketJournalDir:  filepath.Join(t.TempDir(), "journal"),
		SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20,
	}
	s := NewKISShard(0, cfg, kisKey{ID: kisOrderKeyID}, nil, nil, nil, &RedisBus{rdb: reactiveRedisClient(t)}, nil)
	s.regInterval = time.Millisecond
	var rows []plannedRegistration
	for i := 0; i < normal; i++ {
		code := fmt.Sprintf("%06d", 100+i)
		rows = append(rows, plannedRegistration{Sub: Sub{kisKRXTradeTR, code}, Symbol: Symbol{Market: "kospi", Shcode: code}})
	}
	s.setPlannedRegistrations(sessionPlan{Rows: rows})
	s.kis.entry = newKISEntryState(nil)
	if s.kis.viProbe != nil && clock != nil {
		s.kis.viProbe.clock = clock
	}
	return s
}

func normalProbeRows(n int) []plannedRegistration {
	rows := make([]plannedRegistration, 0, n)
	for i := 0; i < n; i++ {
		code := fmt.Sprintf("%06d", 100+i)
		rows = append(rows, plannedRegistration{Sub: Sub{kisKRXTradeTR, code}, Symbol: Symbol{Market: "kospi", Shcode: code}})
	}
	return rows
}

func startProbeWriter(t *testing.T, s *Shard) (*websocket.Conn, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	client, peer := observationPair(t)
	done := make(chan error, 1)
	go func() { done <- s.register(ctx, client, 1) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			_ = client.Close()
			select {
			case err := <-done:
				if err != nil && !errors.Is(err, context.Canceled) {
					t.Errorf("registration writer: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Errorf("registration writer did not stop")
			}
		})
	}
	t.Cleanup(stop)
	return peer, stop
}

func deliverReactiveRealACK(t *testing.T, s *Shard, tr, code string, now time.Time) {
	t.Helper()
	header := map[string]any{
		"tr_cd": tr, "tr_key": code, "rsp_cd": registerOK, "rsp_msg": "SUBSCRIBE SUCCESS",
		"rt_cd": "0", "msg_cd": "OPSP0000",
	}
	if err := s.handleFrame(context.Background(), 1, nil, tr, header, nil, now); err != nil {
		t.Fatalf("real ACK: %v", err)
	}
}

func TestReactiveVIProbeDemandHandoffReRegistersRealPath(t *testing.T) {
	legacyUnmeasuredVIAxesForProbeTest(t, "nxt", "unified")
	const date, code = "20261216", "005930"
	realSub := Sub{"H0NXVIC0", code}
	now := time.Date(2026, 12, 16, 9, 5, 0, 0, kstZone)
	fixedClock := func() time.Time { return now }
	realRow := plannedRegistration{Sub: realSub, Symbol: Symbol{Market: "kospi", Shcode: code}}

	prepared := func(t *testing.T, s *Shard) (uint64, string, string) {
		t.Helper()
		e := s.kis.entry
		e.mu.Lock()
		defer e.mu.Unlock()
		rev := e.registrations[realSub]
		vi := e.vi["nxt:"+code]
		if _, other := e.registrations[Sub{"H0UNVIC0", code}]; other {
			t.Fatalf("probe-only unified registration entered real e.registrations")
		}
		if rev == 0 {
			t.Fatalf("real handoff registration revision missing")
		}
		if vi.Reason != "waiting_for_registration_ack" || vi.State != "unconfirmed" || vi.RegistrationRevision != rev {
			t.Fatalf("real handoff VI state not prepared: rev=%d vi=%+v", rev, vi)
		}
		return rev, vi.State, vi.Reason
	}
	outcome := func(s *Shard) string {
		e := s.kis.entry
		e.mu.Lock()
		defer e.mu.Unlock()
		rev := e.registrations[realSub]
		vi := e.vi["nxt:"+code]
		return fmt.Sprintf("rev>0=%v vi_rev_match=%v state=%s reason=%s measured=%v pending=%d",
			rev > 0, vi.RegistrationRevision == rev, vi.State, vi.Reason, vi.Measured, len(e.pending[realSub]))
	}

	// Control: no probe at all, real demand from the start.
	control := probeHandoffShard(t, VIProbeReactiveConfig{}, nil, 3, fixedClock)
	setEntryDate(control, date)
	control.beginKISSafetyGeneration(1)
	controlRows := append(normalProbeRows(3), realRow)
	control.setPlannedRegistrations(sessionPlan{Rows: controlRows})
	controlSubs := control.registrations()
	controlPeer, stopControl := startProbeWriter(t, control)
	controlSaw := false
	for i := 0; i < len(controlSubs); i++ {
		req := readReactiveWSRequest(t, controlPeer)
		sub := Sub{req.Body.Input["tr_id"], req.Body.Input["tr_key"]}
		if sub == realSub && req.Header["tr_type"] == "1" {
			controlSaw = true
		}
	}
	if !controlSaw {
		t.Fatal("control real registration was not sent")
	}
	prepared(t, control)
	deliverReactiveRealACK(t, control, realSub.TrCd, code, now)
	controlOutcome := outcome(control)
	stopControl()
	if !strings.Contains(controlOutcome, "state=confirmed reason=registration_ack_on_live_socket") {
		t.Fatalf("control outcome=%s", controlOutcome)
	}

	for _, tc := range []struct {
		name     string
		reactive VIProbeReactiveConfig
		static   []string
	}{
		{"reactive", reactiveAllConfig(), nil},
		{"static", VIProbeReactiveConfig{}, []string{code}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := probeHandoffShard(t, tc.reactive, tc.static, 3, fixedClock)
			setEntryDate(s, date)
			s.beginKISSafetyGeneration(1)
			if tc.reactive.Enabled() {
				deliverKRXFrame(t, s, date, code, true, now)
			}
			initialSubs := s.registrations()
			if nx, un := hasProbePair(initialSubs, code); !nx || !un {
				t.Fatalf("probe pair missing before handoff: %v", probeSubs(initialSubs))
			}
			peer, stop := startProbeWriter(t, s)
			probeSaw := map[Sub]bool{}
			for i := 0; i < len(initialSubs); i++ {
				req := readReactiveWSRequest(t, peer)
				if req.Header["tr_type"] != "1" {
					t.Fatalf("initial request tr_type=%q", req.Header["tr_type"])
				}
				sub := Sub{req.Body.Input["tr_id"], req.Body.Input["tr_key"]}
				if sub == (Sub{"H0NXVIC0", code}) || sub == (Sub{"H0UNVIC0", code}) {
					probeSaw[sub] = true
				}
			}
			if len(probeSaw) != 2 {
				t.Fatalf("probe SUB not sent before handoff: %v", probeSaw)
			}
			// Real demand takes over the already-sent probe registration.
			s.setPlannedRegistrations(sessionPlan{Rows: append(normalProbeRows(3), realRow)})
			first := readReactiveWSRequestFor(t, peer, "handoff UNSUB (tr_type 2) for H0NXVIC0/005930 after real demand took over")
			if first.Header["tr_type"] != "2" || first.Body.Input["tr_id"] != realSub.TrCd || first.Body.Input["tr_key"] != code {
				t.Fatalf("handoff first request=%+v want UNSUB %v", first, realSub)
			}
			second := readReactiveWSRequestFor(t, peer, "handoff fresh real SUB (tr_type 1) for H0NXVIC0/005930 after UNSUB")
			if second.Header["tr_type"] != "1" || second.Body.Input["tr_id"] != realSub.TrCd || second.Body.Input["tr_key"] != code {
				t.Fatalf("handoff second request=%+v want real SUB %v", second, realSub)
			}
			prepared(t, s)
			// A stale probe-era SUB reply must not confirm the new real revision.
			deliverReactiveRealACK(t, s, realSub.TrCd, code, now)
			e := s.kis.entry
			e.mu.Lock()
			staleVI := e.vi["nxt:"+code]
			e.mu.Unlock()
			if staleVI.State == "confirmed" || staleVI.Reason != "waiting_for_registration_ack" {
				t.Fatalf("stale probe ACK polluted real VI state: %+v", staleVI)
			}
			deliverReactiveRealACK(t, s, realSub.TrCd, code, now)
			if got := outcome(s); got != controlOutcome {
				t.Fatalf("handoff outcome=%s want control %s", got, controlOutcome)
			}
			stop()
		})
	}
}

func TestReactiveVIProbeAckCounterReturnsToBaseline(t *testing.T) {
	const date, code = "20261216", "005930"
	now := time.Date(2026, 12, 16, 9, 5, 0, 0, kstZone)
	s := reactiveTestShard(t, reactiveAllConfig(), 3, func() time.Time { return now })
	setEntryDate(s, date)
	deliverKRXFrame(t, s, date, code, true, now)
	subs := s.registrations()
	if nx, un := hasProbePair(subs, code); !nx || !un {
		t.Fatalf("reactive probe subs missing: %v", probeSubs(subs))
	}
	baseline := s.subscribed.Load()
	for _, tr := range []string{"H0NXVIC0", "H0UNVIC0"} {
		header := map[string]any{
			"tr_cd": tr, "tr_key": code, "rsp_cd": registerOK, "rsp_msg": "SUBSCRIBE SUCCESS",
			"rt_cd": "0", "msg_cd": "OPSP0000",
		}
		if err := s.handleFrame(context.Background(), 1, nil, tr, header, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.subscribed.Load(); got != baseline+2 {
		t.Fatalf("subscribed after probe SUB ACKs=%d want %d", got, baseline+2)
	}
	deliverProbeN(t, s, "H0NXVIC0", date, code, "", now.Add(time.Second))
	deliverProbeN(t, s, "H0UNVIC0", date, code, "2", now.Add(2*time.Second))
	if nx, un := hasProbePair(s.registrations(), code); nx || un {
		t.Fatal("probe not released")
	}
	for _, tr := range []string{"H0NXVIC0", "H0UNVIC0"} {
		raw := fmt.Sprintf(`{"header":{"tr_id":%q,"tr_key":%q},"body":{"rt_cd":"0","msg_cd":"OPSP0003","msg1":"UNSUBSCRIBE SUCCESS"}}`, tr, code)
		decoded, err := s.decodeKISMessage([]byte(raw))
		if err != nil || !decoded.released {
			t.Fatalf("UNSUB reply %s: released=%v err=%v", tr, decoded.released, err)
		}
	}
	if got := s.subscribed.Load(); got != baseline {
		t.Fatalf("subscribed after UNSUB replies=%d want baseline %d", got, baseline)
	}
	statuses := socketStatuses([]*Shard{s})
	if len(statuses) != 1 || statuses[0].Subscribed != baseline {
		t.Fatalf("socket status subscribed=%+v want %d", statuses, baseline)
	}
}

func TestStaticOnlyVIProbeDoesNotWakeOnKRXFrame(t *testing.T) {
	const date, code = "20261216", "005930"
	now := time.Date(2026, 12, 16, 9, 5, 0, 0, kstZone)
	s := probeHandoffShard(t, VIProbeReactiveConfig{}, []string{code}, 3, func() time.Time { return now })
	setEntryDate(s, date)
	before := len(probeSubs(s.registrations()))
	select {
	case <-s.registerWake:
	default:
	}
	deliverKRXFrame(t, s, date, code, true, now)
	select {
	case <-s.registerWake:
		t.Fatal("static-only probe woke registrations on KRX VI frame")
	default:
	}
	if after := len(probeSubs(s.registrations())); after != before {
		t.Fatalf("static-only probe registrations changed: %d -> %d", before, after)
	}
}

func probeOwnedLocked(s *Shard, sub Sub) bool {
	p := s.kis.viProbe
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.owned[sub]
}

func TestVIProbeHandoffRealRegistrationStaysContinuous(t *testing.T) {
	legacyUnmeasuredVIAxesForProbeTest(t, "nxt", "unified")
	const date, code = "20261216", "005930"
	realSub := Sub{"H0NXVIC0", code}
	realRow := plannedRegistration{Sub: realSub, Symbol: Symbol{Market: "kospi", Shcode: code}}
	now := time.Date(2026, 12, 16, 9, 5, 0, 0, kstZone)
	s := reactiveTestShard(t, reactiveAllConfig(), 3, func() time.Time { return now })
	setEntryDate(s, date)
	s.beginKISSafetyGeneration(1)
	s.setPlannedRegistrations(sessionPlan{Rows: append(normalProbeRows(3), realRow)})
	initial := s.registrations()
	peer, stop := startProbeWriter(t, s)
	defer stop()
	sawReal := false
	for i := 0; i < len(initial); i++ {
		req := readReactiveWSRequest(t, peer)
		if (Sub{req.Body.Input["tr_id"], req.Body.Input["tr_key"]}) == realSub && req.Header["tr_type"] == "1" {
			sawReal = true
		}
	}
	if !sawReal {
		t.Fatal("initial real SUB not sent")
	}
	deliverReactiveRealACK(t, s, realSub.TrCd, code, now)
	readVI := func() (uint64, string, string) {
		e := s.kis.entry
		e.mu.Lock()
		defer e.mu.Unlock()
		vi := e.vi["nxt:"+code]
		return e.registrations[realSub], vi.State, vi.Reason
	}
	rev, state, reason := readVI()
	if rev == 0 || state != "confirmed" || reason != "registration_ack_on_live_socket" {
		t.Fatalf("initial real VI state rev=%d state=%s reason=%s", rev, state, reason)
	}

	// Reactive probe attaches while real demand already owns H0NXVIC0: only
	// the missing H0UNVIC0 diagnostic subscription is sent.
	deliverKRXFrame(t, s, date, code, true, now)
	req := readReactiveWSRequest(t, peer)
	if req.Header["tr_type"] != "1" || req.Body.Input["tr_id"] != "H0UNVIC0" || req.Body.Input["tr_key"] != code {
		t.Fatalf("probe attach request=%+v want H0UNVIC0 SUB", req)
	}

	// Real demand drops: the probe keeps the wire subscription and a live real
	// revision still exists, so nothing is released or re-registered.
	s.setPlannedRegistrations(sessionPlan{Rows: normalProbeRows(3)})
	deadline := time.Now().Add(3 * time.Second)
	for !probeOwnedLocked(s, realSub) {
		if time.Now().After(deadline) {
			t.Fatal("probe did not take over the subscription after real demand dropped")
		}
		time.Sleep(time.Millisecond)
	}
	rev, state, reason = readVI()
	if rev == 0 || state != "confirmed" || reason != "registration_ack_on_live_socket" {
		t.Fatalf("probe takeover changed live real state rev=%d state=%s reason=%s", rev, state, reason)
	}

	// Real demand returns: a live real revision already owns this subscription,
	// so no UNSUB/SUB handoff may happen and the confirmation stays continuous.
	s.setPlannedRegistrations(sessionPlan{Rows: append(normalProbeRows(3), realRow)})
	deadline = time.Now().Add(3 * time.Second)
	for probeOwnedLocked(s, realSub) {
		if time.Now().After(deadline) {
			t.Fatal("probe ownership not dropped when real demand returned")
		}
		time.Sleep(time.Millisecond)
	}
	if err := peer.SetReadDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var unexpected reactiveWSRequest
	err := peer.ReadJSON(&unexpected)
	if err == nil {
		t.Fatalf("unexpected handoff request tr_type=%q sub=%s/%s even though real registration exists",
			unexpected.Header["tr_type"], unexpected.Body.Input["tr_id"], unexpected.Body.Input["tr_key"])
	}
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("read after real return: %v", err)
	}
	revAfter, stateAfter, reasonAfter := readVI()
	if revAfter != rev || stateAfter != "confirmed" || reasonAfter != "registration_ack_on_live_socket" {
		t.Fatalf("real return disturbed confirmed state rev=%d->%d state=%s reason=%s", rev, revAfter, stateAfter, reasonAfter)
	}
}

func TestVIProbeHandoffUnsubClosesVIUntilAck(t *testing.T) {
	const date, code = "20261216", "005930"
	realSub := Sub{"H0NXVIC0", code}
	realRow := plannedRegistration{Sub: realSub, Symbol: Symbol{Market: "kospi", Shcode: code}}
	now := time.Date(2026, 12, 16, 9, 5, 0, 0, kstZone)
	s := reactiveTestShard(t, reactiveAllConfig(), 3, func() time.Time { return now })
	setEntryDate(s, date)
	s.beginKISSafetyGeneration(1)
	deliverKRXFrame(t, s, date, code, true, now)
	initial := s.registrations()
	if nx, un := hasProbePair(initial, code); !nx || !un {
		t.Fatalf("probe pair missing: %v", probeSubs(initial))
	}
	peer, stop := startProbeWriter(t, s)
	defer stop()
	for i := 0; i < len(initial); i++ {
		_ = readReactiveWSRequest(t, peer)
	}
	// Simulate a confirmed VI state on the probe-era registration to exercise
	// the defensive close across the UNSUB/SUB handoff gap.
	confirmed := confirmedAt(now, "registration_ack_on_live_socket")
	confirmed.RegistrationRevision = 99
	e := s.kis.entry
	e.mu.Lock()
	e.vi["nxt:"+code] = confirmed
	e.mu.Unlock()

	gate := make(chan struct{})
	s.beforeRegistrationWrite = func(sub Sub) {
		if sub == realSub {
			<-gate
		}
	}
	s.setPlannedRegistrations(sessionPlan{Rows: append(normalProbeRows(3), realRow)})
	unsub := readReactiveWSRequest(t, peer)
	if unsub.Header["tr_type"] != "2" || unsub.Body.Input["tr_id"] != "H0NXVIC0" || unsub.Body.Input["tr_key"] != code {
		t.Fatalf("handoff request=%+v want UNSUB %v", unsub, realSub)
	}
	e.mu.Lock()
	gapVI := e.vi["nxt:"+code]
	e.mu.Unlock()
	if gapVI.State != "unconfirmed" || gapVI.Reason != "waiting_for_registration_ack" {
		t.Fatalf("VI stayed confirmed across handoff UNSUB gap: %+v", gapVI)
	}
	close(gate)
	sub := readReactiveWSRequest(t, peer)
	if sub.Header["tr_type"] != "1" || sub.Body.Input["tr_id"] != "H0NXVIC0" || sub.Body.Input["tr_key"] != code {
		t.Fatalf("after handoff request=%+v want real SUB %v", sub, realSub)
	}
	e.mu.Lock()
	afterSub := e.vi["nxt:"+code]
	e.mu.Unlock()
	if afterSub.State != "unconfirmed" || afterSub.Reason != "waiting_for_registration_ack" {
		t.Fatalf("VI confirmed before fresh real SUB ACK: %+v", afterSub)
	}
}

func TestVIProbeHandoffStaleAckBeforePlaceholderConsumedOnce(t *testing.T) {
	legacyUnmeasuredVIAxesForProbeTest(t, "nxt", "unified")
	const date, code = "20261216", "005930"
	realSub := Sub{"H0NXVIC0", code}
	realRow := plannedRegistration{Sub: realSub, Symbol: Symbol{Market: "kospi", Shcode: code}}
	now := time.Date(2026, 12, 16, 9, 5, 0, 0, kstZone)
	s := reactiveTestShard(t, reactiveAllConfig(), 3, func() time.Time { return now })
	setEntryDate(s, date)
	s.beginKISSafetyGeneration(1)
	deliverKRXFrame(t, s, date, code, true, now)
	initial := s.registrations()
	peer, stop := startProbeWriter(t, s)
	defer stop()
	for i := 0; i < len(initial); i++ {
		_ = readReactiveWSRequest(t, peer)
	}
	unblock := make(chan struct{})
	hit := make(chan struct{}, 1)
	var once sync.Once
	s.afterRegistrationRelease = func() {
		p := s.kis.viProbe
		p.mu.Lock()
		marked := p.handoffs[realSub]
		p.mu.Unlock()
		if !marked {
			return
		}
		once.Do(func() {
			hit <- struct{}{}
			<-unblock
		})
	}
	s.setPlannedRegistrations(sessionPlan{Rows: append(normalProbeRows(3), realRow)})
	select {
	case <-hit:
	case <-time.After(3 * time.Second):
		t.Fatal("writer did not reach handoff release barrier")
	}
	// Probe-era SUB ACK arrives after ownership moved to handoff but before the
	// writer converts handoffAcks into pending placeholders.
	deliverReactiveRealACK(t, s, realSub.TrCd, code, now)
	close(unblock)
	unsub := readReactiveWSRequest(t, peer)
	if unsub.Header["tr_type"] != "2" || unsub.Body.Input["tr_id"] != "H0NXVIC0" || unsub.Body.Input["tr_key"] != code {
		t.Fatalf("handoff request=%+v want UNSUB %v", unsub, realSub)
	}
	sub := readReactiveWSRequest(t, peer)
	if sub.Header["tr_type"] != "1" || sub.Body.Input["tr_id"] != "H0NXVIC0" || sub.Body.Input["tr_key"] != code {
		t.Fatalf("handoff resubscribe=%+v want real SUB %v", sub, realSub)
	}
	deliverReactiveRealACK(t, s, realSub.TrCd, code, now)
	e := s.kis.entry
	e.mu.Lock()
	vi := e.vi["nxt:"+code]
	rev := e.registrations[realSub]
	pending := len(e.pending[realSub])
	e.mu.Unlock()
	if rev == 0 || vi.RegistrationRevision != rev || vi.State != "confirmed" || pending != 0 {
		t.Fatalf("stale pre-placeholder ACK left real state unconfirmed: rev=%d vi=%+v pending=%d", rev, vi, pending)
	}
}

func TestVIProbeHandoffReleasedProbeStillPlacesPendingMarker(t *testing.T) {
	legacyUnmeasuredVIAxesForProbeTest(t, "nxt", "unified")
	const date, code = "20261216", "005930"
	realSub := Sub{"H0NXVIC0", code}
	realRow := plannedRegistration{Sub: realSub, Symbol: Symbol{Market: "kospi", Shcode: code}}
	now := time.Date(2026, 12, 16, 9, 5, 0, 0, kstZone)
	s := reactiveTestShard(t, reactiveAllConfig(), 3, func() time.Time { return now })
	setEntryDate(s, date)
	s.beginKISSafetyGeneration(1)
	deliverKRXFrame(t, s, date, code, true, now)
	initial := s.registrations()
	peer, stop := startProbeWriter(t, s)
	defer stop()
	for i := 0; i < len(initial); i++ {
		_ = readReactiveWSRequest(t, peer)
	}
	// Release the probe before any probe SUB ACK arrives: the writer sends
	// UNSUB for both and removes them from sent while probeAcks stays 1.
	deliverProbeN(t, s, "H0NXVIC0", date, code, "", now.Add(time.Second))
	deliverProbeN(t, s, "H0UNVIC0", date, code, "2", now.Add(2*time.Second))
	for i := 0; i < 2; i++ {
		req := readReactiveWSRequest(t, peer)
		if req.Header["tr_type"] != "2" || req.Body.Input["tr_key"] != code {
			t.Fatalf("probe release request=%+v want UNSUB", req)
		}
	}
	// Real demand later takes over the already-released probe subscription
	// (not in sent): its pending marker must still absorb the stale probe ACK.
	s.setPlannedRegistrations(sessionPlan{Rows: append(normalProbeRows(3), realRow)})
	sub := readReactiveWSRequest(t, peer)
	if sub.Header["tr_type"] != "1" || sub.Body.Input["tr_id"] != "H0NXVIC0" || sub.Body.Input["tr_key"] != code {
		t.Fatalf("released probe real SUB=%+v want H0NXVIC0/%s", sub, code)
	}
	e := s.kis.entry
	e.mu.Lock()
	preparedRev := e.registrations[realSub]
	preparedVI := e.vi["nxt:"+code]
	e.mu.Unlock()
	if preparedRev == 0 || preparedVI.State != "unconfirmed" || preparedVI.Reason != "waiting_for_registration_ack" {
		t.Fatalf("real path not prepared after released probe: rev=%d vi=%+v", preparedRev, preparedVI)
	}
	// The stale probe-era ACK (first in flight) must not confirm the real revision.
	deliverReactiveRealACK(t, s, realSub.TrCd, code, now)
	e.mu.Lock()
	staleVI := e.vi["nxt:"+code]
	e.mu.Unlock()
	if staleVI.State == "confirmed" || staleVI.Reason != "waiting_for_registration_ack" {
		t.Fatalf("stale probe ACK confirmed real revision after released handoff: %+v", staleVI)
	}
	deliverReactiveRealACK(t, s, realSub.TrCd, code, now)
	e.mu.Lock()
	finalVI := e.vi["nxt:"+code]
	finalRev := e.registrations[realSub]
	e.mu.Unlock()
	if finalRev == 0 || finalVI.RegistrationRevision != finalRev || finalVI.State != "confirmed" {
		t.Fatalf("fresh real ACK did not confirm after placeholder: rev=%d vi=%+v", finalRev, finalVI)
	}
}

func TestReactiveVIProbeStaticSymbolsUnchanged(t *testing.T) {
	syms := []string{"005930", "000660"}
	s := probeShard(t, syms, kisSessionSubscriptionBudget-2)
	subs := s.registrations()
	if got := probeSubs(subs); len(got) != 2 || len(subs) != kisSessionSubscriptionBudget {
		t.Fatalf("static probe changed: %v total=%d", got, len(subs))
	}
	cfg := reactiveAllConfig()
	cfg.Codes = map[string]bool{"005930": true}
	both := Config{FeedMode: "unified", VIProbeSymbols: syms, VIProbeReactive: cfg,
		SocketJournalDir: filepath.Join(t.TempDir(), "journal"), SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20}
	sh := NewKISShard(0, both, kisKey{ID: kisOrderKeyID}, nil, nil, nil, &RedisBus{}, nil)
	sh.setPlannedRegistrations(sessionPlan{})
	sh.kis.entry = newKISEntryState(nil)
	if got := len(probeSubs(sh.registrations())); got != 4 {
		t.Fatalf("static+reactive base registrations=%d want 4", got)
	}
}
