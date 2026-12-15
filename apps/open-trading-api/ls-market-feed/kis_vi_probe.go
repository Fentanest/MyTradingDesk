package main

// D543 diagnostic, read-only KIS VI probe (LS_FEED_VI_PROBE_SYMBOLS).
//
// Purpose: measure what KIS H0NXVIC0 (15 fields) and H0UNVIC0 (16 fields) send
// per symbol. Probe-only registrations never reach entry_safety, md:vi:* or the
// vicks counter: their ACKs and frames are written to the socket journal and
// the log only. A (tr, key) that real demand also registers stays on the real
// path untouched.

import (
	"log"
	"strings"
	"sync"
	"time"
)

var kisVIProbeTRs = []string{"H0NXVIC0", "H0UNVIC0"}

// parseVIProbeSymbols keeps unique valid six-character domestic codes.
func parseVIProbeSymbols(raw string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, token := range strings.Split(raw, ",") {
		token = strings.ToUpper(strings.TrimSpace(token))
		if token == "" {
			continue
		}
		if !validKRCode(token) {
			log.Printf("LS_FEED_VI_PROBE_SYMBOLS: ignoring invalid token (length %d)", len(token))
			continue
		}
		if !seen[token] {
			seen[token] = true
			out = append(out, token)
		}
	}
	return out
}

type kisVIProbe struct {
	symbols []string
	mu      sync.Mutex
	owned   map[Sub]bool // every probe registration ever planned on this shard
	skipped int
}

func newKISVIProbe(symbols []string) *kisVIProbe {
	if len(symbols) == 0 {
		return nil
	}
	return &kisVIProbe{symbols: symbols, owned: map[Sub]bool{}}
}

func logVIProbeStart(symbols []string) {
	if len(symbols) == 0 {
		return
	}
	log.Printf("ls-market-feed: DIAGNOSTIC READ-ONLY VI PROBE ACTIVE (D543): symbols=%v — entry_safety/bot-demand/order paths untouched", symbols)
}

// withVIProbe appends probe registrations that fit into the remaining KIS
// budget after every normal registration. The desk orderbook slot stays free
// because the budget already excludes it.
func (s *Shard) withVIProbe(subs []Sub) []Sub {
	if !s.isKIS() || s.kis.viProbe == nil {
		return subs
	}
	p := s.kis.viProbe
	present := make(map[Sub]bool, len(subs))
	for _, sub := range subs {
		present[sub] = true
	}
	room := kisSessionSubscriptionBudget - len(subs)
	skipped := 0
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, code := range p.symbols {
		for _, tr := range kisVIProbeTRs {
			sub := Sub{tr, code}
			if present[sub] {
				delete(p.owned, sub)
				continue // real demand owns it
			}
			if room <= 0 {
				skipped++
				continue
			}
			room--
			p.owned[sub] = true
			subs = append(subs, sub)
		}
	}
	if skipped != p.skipped {
		p.skipped = skipped
		if skipped > 0 {
			log.Printf("vi-probe budget_skipped=%d (no spare KIS registration slots)", skipped)
		}
	}
	return subs
}

// viProbeOwns reports whether (tr, key) is a probe-only registration.
func (s *Shard) viProbeOwns(tr, key string) bool {
	if !s.isKIS() || s.kis.viProbe == nil {
		return false
	}
	sub := Sub{tr, key}
	p := s.kis.viProbe
	p.mu.Lock()
	owned := p.owned[sub]
	p.mu.Unlock()
	return owned && !s.kisRealVIRegistration(sub)
}

// viProbeOwnsTR reports whether tr has probe registrations and no real VI
// registration, so an unidentifiable frame of it can only belong to the probe.
func (s *Shard) viProbeOwnsTR(tr string) bool {
	if !s.isKIS() || s.kis.viProbe == nil {
		return false
	}
	p := s.kis.viProbe
	p.mu.Lock()
	has := false
	for sub := range p.owned {
		if sub.TrCd == tr {
			has = true
			break
		}
	}
	p.mu.Unlock()
	if !has {
		return false
	}
	e := s.kis.entry
	if e == nil {
		return true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for sub := range e.registrations {
		if sub.TrCd == tr {
			return false
		}
	}
	return true
}

func (s *Shard) kisRealVIRegistration(sub Sub) bool {
	e := s.kis.entry
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	_, real := e.registrations[sub]
	return real
}

func viProbeSymbolCode(raw string) (string, bool) {
	code := strings.TrimSpace(raw)
	if len(code) == 7 && (code[0] == 'Q' || code[0] == 'q') && validKRCode(code[1:]) {
		return code[1:], true
	}
	return code, validKRCode(code)
}

func probeField(v any) string {
	text := strings.TrimSpace(toStr(v))
	if len(text) > 16 {
		text = text[:16]
	}
	return text
}

// handleVIProbe consumes a probe ACK or frame. It returns false when the
// message belongs to the real path. It never touches entry_safety or Redis.
func (s *Shard) handleVIProbe(trCd string, header, body map[string]any, now time.Time) bool {
	if trCd != "H0NXVIC0" && trCd != "H0UNVIC0" {
		return false
	}
	if s.kis == nil || s.kis.viProbe == nil {
		return false
	}
	if len(body) == 0 {
		key := strings.TrimSpace(toStr(header["tr_key"]))
		if !s.viProbeOwns(trCd, key) {
			return false
		}
		msgCD := socketJournalKISCode(strings.TrimSpace(toStr(header["msg_cd"])))
		rt := probeField(header["rt_cd"])
		accepted := toStr(header["rsp_cd"]) == registerOK && (rt == "" || rt == "0")
		msg1 := "ok"
		if accepted {
			// Match wsmanager.go's aggregate socket counter so /health sockets[]
			// stays accurate (subscribed == total, status == "ok") while probe
			// registrations remain completely isolated from entry_safety and Redis.
			s.subscribed.Add(1)
		} else {
			msg1 = socketJournalRefusalReason(msgCD, toStr(header["rsp_msg"]))
		}
		log.Printf("vi-probe ack tr=%s key=%s rt_cd=%s msg_cd=%s", trCd, key, rt, msgCD)
		if s.socketJournal != nil {
			event := s.journalEvent("vi_probe_ack")
			event.TRID, event.MsgCD, event.Msg1 = trCd, msgCD, msg1
			event.socketJournalVIProbe = &socketJournalVIProbe{VIProbe: true, TRKey: key, RtCd: rt}
			s.socketJournal.emit(now, event)
		}
		return true
	}
	code, ok := viProbeSymbolCode(toStr(body["MKSC_SHRN_ISCD"]))
	if ok {
		if !s.viProbeOwns(trCd, code) {
			return false
		}
	} else if !s.viProbeOwnsTR(trCd) {
		return false
	}
	fields := 0
	if n, isInt := header["field_count"].(int); isInt {
		fields = n
	}
	f := &socketJournalVIProbe{
		VIProbe: true, TRKey: probeField(body["MKSC_SHRN_ISCD"]), FieldCount: &fields,
		BsopDate: probeField(body["BSOP_DATE"]), MksIscd: probeField(body["MKSC_SHRN_ISCD"]),
		VICls: probeField(body["VI_CLS_CODE"]), CntgVIHour: probeField(body["CNTG_VI_HOUR"]),
		VICnclHour: probeField(body["VI_CNCL_HOUR"]), VIKind: probeField(body["VI_KIND_CODE"]),
		ExchCls: probeField(body["EXCH_CLS_CODE"]), EtpYN: probeField(body["ETP_YN"]),
	}
	log.Printf("vi-probe frame tr=%s field_count=%d iscd=%s date=%s vi_cls=%s cntg_vi_hour=%s vi_cncl_hour=%s vi_kind=%s exch_cls=%s etp=%s",
		trCd, fields, f.MksIscd, f.BsopDate, f.VICls, f.CntgVIHour, f.VICnclHour, f.VIKind, f.ExchCls, f.EtpYN)
	if s.socketJournal != nil {
		event := s.journalEvent("vi_probe_frame")
		event.TRID = trCd
		event.socketJournalVIProbe = f
		s.socketJournal.emit(now, event)
	}
	return true
}
