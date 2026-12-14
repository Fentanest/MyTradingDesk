package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func probeShard(t *testing.T, symbols []string, plain int, extra ...Sub) *Shard {
	t.Helper()
	cfg := Config{VIProbeSymbols: symbols, SocketJournalDir: filepath.Join(t.TempDir(), "journal"),
		SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20}
	s := NewKISShard(0, cfg, kisKey{ID: kisOrderKeyID}, nil, nil, nil, &RedisBus{}, nil)
	var rows []plannedRegistration
	for i := 0; i < plain; i++ {
		code := fmt.Sprintf("%06d", 100+i)
		rows = append(rows, plannedRegistration{Sub: Sub{kisKRXTradeTR, code}, Symbol: Symbol{Market: "kospi", Shcode: code}})
	}
	for _, sub := range extra {
		rows = append(rows, plannedRegistration{Sub: sub, Symbol: Symbol{Market: "kospi", Shcode: sub.TrKey}})
	}
	s.setPlannedRegistrations(sessionPlan{Rows: rows})
	s.kis.entry = newKISEntryState(nil)
	return s
}

func probeSubs(subs []Sub) []Sub {
	var out []Sub
	for _, sub := range subs {
		if sub.TrCd == "H0NXVIC0" || sub.TrCd == "H0UNVIC0" {
			out = append(out, sub)
		}
	}
	return out
}

func TestD543VIProbeUnsetChangesNothing(t *testing.T) {
	t.Setenv("LS_FEED_VI_PROBE_SYMBOLS", " ")
	if got := LoadConfig().VIProbeSymbols; len(got) != 0 {
		t.Fatalf("unset probe symbols = %v", got)
	}
	s := probeShard(t, nil, 10)
	if s.kis.viProbe != nil || !reflect.DeepEqual(s.registrations(), s.registrationSet(true)) {
		t.Fatalf("unset probe changed the plan: %v", s.registrations())
	}
	t.Setenv("LS_FEED_VI_PROBE_SYMBOLS", "005930, 000660,005930,bad,12345,")
	if got := LoadConfig().VIProbeSymbols; !reflect.DeepEqual(got, []string{"005930", "000660"}) {
		t.Fatalf("parsed = %v", got)
	}
}

func TestD543VIProbeStaysInsideSpareBudget(t *testing.T) {
	syms := []string{"005930", "000660"}
	// Two spare slots: only two of the four probe registrations fit.
	s := probeShard(t, syms, kisSessionSubscriptionBudget-2)
	subs := s.registrations()
	if got := probeSubs(subs); len(got) != 2 || len(subs) != kisSessionSubscriptionBudget {
		t.Fatalf("probe subs=%v total=%d", got, len(subs))
	}
	// No spare slot: nothing is added and the normal plan is untouched.
	full := probeShard(t, syms, kisSessionSubscriptionBudget)
	if len(probeSubs(full.registrations())) != 0 || len(full.registrations()) != kisSessionSubscriptionBudget {
		t.Fatalf("full plan was disturbed: %v", full.registrations())
	}
	// A real registration of the same (tr, key) is not duplicated or taken over.
	real := Sub{"H0NXVIC0", "005930"}
	r := probeShard(t, syms, 5, real)
	count := 0
	for _, sub := range r.registrations() {
		if sub == real {
			count++
		}
	}
	if count != 1 || r.viProbeOwns(real.TrCd, real.TrKey) {
		t.Fatalf("real demand duplicated or owned by probe: count=%d", count)
	}
}

func TestD543VIProbeIsReadOnlyForEntrySafety(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := probeShard(t, []string{"005930", "000660"}, 3)
	s.socketJournal = startSocketJournal(ctx, Config{SocketJournalDir: filepath.Join(t.TempDir(), "j"),
		SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20}, "boot", time.Now())
	dir := s.socketJournal.dir
	s.registrations() // plans the probe registrations
	e := s.kis.entry
	e.date = "20261214"
	snapshot := func() string {
		e.mu.Lock()
		defer e.mu.Unlock()
		return fmt.Sprintf("%v|%v|%v|%v|%v|%v", e.vi, e.registrations, e.pending, e.ackPending, e.reRegisterAxes, kisMeasuredVIAxes)
	}
	before := snapshot()
	now := time.Now()
	for _, sub := range probeSubs(s.registrations()) {
		s.prepareKISSafetyRegistration(sub) // writer path must skip probe subs
	}
	ack := func(tr, key, rt, msgCD string) {
		header := map[string]any{"tr_cd": tr, "tr_key": key, "rsp_cd": registerOK, "rsp_msg": "SUBSCRIBE SUCCESS", "rt_cd": rt, "msg_cd": msgCD}
		if err := s.handleFrame(ctx, 1, nil, tr, header, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	ack("H0NXVIC0", "005930", "0", "OPSP0000")
	ack("H0UNVIC0", "005930", "1", "OPSP0008")
	frame := func(tr string, values []string) {
		frames, _, err := s.decodeKIS([]byte("0|" + tr + "|1|" + strings.Join(values, "^")))
		if err != nil || len(frames) != 1 {
			t.Fatalf("decode: %v %v", frames, err)
		}
		if err := s.handleFrame(ctx, 1, nil, tr, frames[0].header, frames[0].body, now); err != nil {
			t.Fatal(err)
		}
	}
	nx := []string{"20261214", "005930", "x", "1", "Y", "000000", "090001", "1", "100", "90", "10", "95", "5", "1", "N"}
	un := []string{"20261214", "005930", "x", "1", "N", "090500", "090001", "1", "100", "90", "10", "95", "5", "1", "2", "N"}
	frame("H0NXVIC0", nx)
	frame("H0UNVIC0", un)
	// A damaged probe frame (unidentifiable code) must not fail any axis closed.
	damaged := append([]string{}, nx...)
	damaged[1] = "??"
	frame("H0NXVIC0", damaged)
	if after := snapshot(); after != before {
		t.Fatalf("entry_safety changed:\nbefore %s\nafter  %s", before, after)
	}
	if s.vicks.Load() != 0 {
		t.Fatalf("vicks polluted: %d", s.vicks.Load())
	}
	s.socketJournal.emit(now, socketJournalEvent{Event: "process_stop", Intentional: true})
	stopSocketJournalTest(t, s.socketJournal, cancel)
	paths, _ := filepath.Glob(filepath.Join(dir, "socket-events-*.jsonl"))
	var raw []byte
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, b...)
	}
	got := map[string][]map[string]any{}
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var ev map[string]any
		if err := json.Unmarshal(line, &ev); err != nil {
			t.Fatal(err)
		}
		kind, _ := ev["event"].(string)
		got[kind] = append(got[kind], ev)
	}
	if len(got["vi_probe_ack"]) != 2 || len(got["vi_probe_frame"]) != 3 {
		t.Fatalf("journal events: %v", got)
	}
	if a := got["vi_probe_ack"][1]; a["rt_cd"] != "1" || a["msg_cd"] != "OPSP0008" || a["vi_probe"] != true {
		t.Fatalf("refusal ack = %v", a)
	}
	f1, f2 := got["vi_probe_frame"][0], got["vi_probe_frame"][1]
	if f1["tr_id"] != "H0NXVIC0" || f1["field_count"] != float64(15) || f1["vi_cls_code"] != "Y" || f1["exch_cls_code"] != nil {
		t.Fatalf("nxt frame = %v", f1)
	}
	if f2["tr_id"] != "H0UNVIC0" || f2["field_count"] != float64(16) || f2["vi_cls_code"] != "N" || f2["exch_cls_code"] != "2" || f2["tr_key"] != "005930" {
		t.Fatalf("unified frame = %v", f2)
	}
}
