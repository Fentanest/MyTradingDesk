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
		rspCD := registerOK
		if rt != "0" {
			rspCD = msgCD
		}
		header := map[string]any{"tr_cd": tr, "tr_key": key, "rsp_cd": rspCD, "rsp_msg": "SUBSCRIBE SUCCESS", "rt_cd": rt, "msg_cd": msgCD}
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
	if a := got["vi_probe_ack"][0]; a["rt_cd"] != "0" || a["msg_cd"] != "OPSP0000" || a["msg1"] != "ok" || a["vi_probe"] != true {
		t.Fatalf("accepted ack = %v", a)
	}
	if a := got["vi_probe_ack"][1]; a["rt_cd"] != "1" || a["msg_cd"] != "OPSP0008" || a["msg1"] == "ok" || a["vi_probe"] != true {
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

func TestIssue159VIProbeAckUpdatesSocketHealthAndJournalMsg1(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := probeShard(t, []string{"005930", "086520"}, 3)
	s.connected.Store(true)
	s.socketJournal = startSocketJournal(ctx, Config{SocketJournalDir: filepath.Join(t.TempDir(), "j"),
		SocketJournalDays: 60, SocketJournalMaxBytes: 1 << 20}, "boot", time.Now())
	dir := s.socketJournal.dir
	subs := s.registrations()
	if len(subs) != 7 {
		t.Fatalf("expected 3 normal + 4 probe = 7 subs, got %d", len(subs))
	}
	now := time.Now()
	for _, sub := range subs {
		header := map[string]any{
			"tr_cd": sub.TrCd, "tr_key": sub.TrKey, "rsp_cd": registerOK,
			"rsp_msg": "SUBSCRIBE SUCCESS", "rt_cd": "0", "msg_cd": "OPSP0000",
		}
		if err := s.handleFrame(ctx, 1, nil, sub.TrCd, header, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	statuses := socketStatuses([]*Shard{s})
	if len(statuses) != 1 {
		t.Fatalf("statuses = %+v", statuses)
	}
	if statuses[0].Subscribed != 7 || statuses[0].Total != 7 || statuses[0].Status != "ok" {
		t.Fatalf("socket status distorted by probe ACK: %+v", statuses[0])
	}
	// A refused probe ACK must not increment subscribed and must keep refusal msg1.
	beforeRefusal := s.subscribed.Load()
	refused := map[string]any{
		"tr_cd": "H0NXVIC0", "tr_key": "005930", "rsp_cd": "OPSP0008",
		"rsp_msg": "MAX SUBSCRIBE OVER", "rt_cd": "1", "msg_cd": "OPSP0008",
	}
	if err := s.handleFrame(ctx, 1, nil, "H0NXVIC0", refused, nil, now); err != nil {
		t.Fatal(err)
	}
	if s.subscribed.Load() != beforeRefusal {
		t.Fatalf("refused probe ACK incremented subscribed: %d -> %d", beforeRefusal, s.subscribed.Load())
	}
	s.socketJournal.emit(now, socketJournalEvent{Event: "process_stop", Intentional: true})
	stopSocketJournalTest(t, s.socketJournal, cancel)
	paths, _ := filepath.Glob(filepath.Join(dir, "socket-events-*.jsonl"))
	var acks []map[string]any
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
			var ev map[string]any
			if json.Unmarshal(line, &ev) == nil && ev["event"] == "vi_probe_ack" {
				acks = append(acks, ev)
			}
		}
	}
	if len(acks) != 5 {
		t.Fatalf("expected 5 vi_probe_ack events, got %d: %v", len(acks), acks)
	}
	for i := 0; i < 4; i++ {
		if acks[i]["msg1"] != "ok" {
			t.Fatalf("accepted ack[%d] msg1=%v want ok", i, acks[i]["msg1"])
		}
	}
	if msg, _ := acks[4]["msg1"].(string); msg == "" || msg == "ok" {
		t.Fatalf("refused ack msg1=%q want refusal classification", msg)
	}
}
