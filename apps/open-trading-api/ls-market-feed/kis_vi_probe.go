package main

// D543 diagnostic, read-only KIS VI probe (LS_FEED_VI_PROBE_SYMBOLS and the
// reactive LS_FEED_VI_PROBE_REACTIVE variant).
//
// Purpose: measure what KIS H0NXVIC0 (15 fields) and H0UNVIC0 (16 fields) send
// per symbol. Probe-only registrations never reach entry_safety, md:vi:* or the
// vicks counter: their ACKs and frames are written to the socket journal and
// the log only. A (tr, key) that real demand also registers stays on the real
// path untouched.
//
// The reactive variant follows a KRX H0STVIC0 activation (Y) by briefly adding
// the two per-symbol diagnostic subscriptions, then releases them when both
// release (N) frames arrive, after the KRX release grace, at the hold cap, at
// the hardstop/business-day change, or when real demand needs the slots back.

import (
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/kst"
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

type viProbeReactiveState struct {
	code            string
	addedAt         time.Time
	krxReleaseAt    time.Time
	capturedNXT     bool
	capturedUnified bool
	attached        bool // accounted in chosen/daily ledger and journaled add
}

type kisVIProbe struct {
	owner    *Shard
	symbols  []string
	reactive VIProbeReactiveConfig
	dateKey  string // D563 YYYYMMDD key probe; empty means off
	mu       sync.Mutex
	owned    map[Sub]bool // every probe registration ever planned on this shard
	skipped  int

	// Probe-sent registrations handed over to real demand must be re-sent as
	// real SUBs (UNSUB then SUB so prepareKISSafetyRegistration issues a fresh
	// revision). probeAcks counts outstanding probe SUB replies; on handoff
	// they move to handoffAcks in the same lock section so an ACK arriving
	// before the writer adds pending placeholders is still consumed once.
	handoffs    map[Sub]bool
	probeAcks   map[Sub]int
	handoffAcks map[Sub]int

	// Reactive ledger for the current KST day. active is the currently
	// subscribed set; owned above is separate so late frames after UNSUB stay
	// on the diagnostic path.
	day        string
	chosen     map[string]bool
	dailyCount int
	active     map[string]*viProbeReactiveState
	skipLogged map[string]bool
	clock      func() time.Time // test clock; nil uses time.Now
}

func normalizeVIProbeReactive(c VIProbeReactiveConfig) VIProbeReactiveConfig {
	if !c.Enabled() {
		return VIProbeReactiveConfig{}
	}
	if c.MaxSymbols == 0 {
		c.MaxSymbols = 2
	}
	if c.HoldSeconds == 0 {
		c.HoldSeconds = 300
	}
	if c.UntilHHMM == 0 {
		c.UntilHHMM = 1030
	}
	if c.DailyMax == 0 {
		c.DailyMax = 20
	}
	if c.MaxSymbols < 1 || c.MaxSymbols > 3 || c.HoldSeconds < 30 || c.HoldSeconds > 600 ||
		c.UntilHHMM < 901 || c.UntilHHMM > 1530 || c.UntilHHMM%100 >= 60 || c.DailyMax < 1 || c.DailyMax > 40 {
		return VIProbeReactiveConfig{}
	}
	if c.Mode == "file" {
		if c.Codes == nil {
			c.Codes = map[string]bool{}
		}
		if len(c.Codes) == 0 || len(c.Codes) > viProbeReactiveFileMaxCodes {
			return VIProbeReactiveConfig{}
		}
	}
	return c
}

func newKISVIProbe(owner *Shard, symbols []string, reactive VIProbeReactiveConfig, dateKey string) *kisVIProbe {
	reactive = normalizeVIProbeReactive(reactive)
	if dateKey != "" {
		dateKey = parseVIProbeDateKey(dateKey)
	}
	if len(symbols) == 0 && !reactive.Enabled() && dateKey == "" {
		return nil
	}
	return &kisVIProbe{
		owner: owner, symbols: symbols, reactive: reactive, dateKey: dateKey, owned: map[Sub]bool{},
		handoffs: map[Sub]bool{}, probeAcks: map[Sub]int{}, handoffAcks: map[Sub]int{},
		chosen: map[string]bool{}, active: map[string]*viProbeReactiveState{}, skipLogged: map[string]bool{},
	}
}

// ownsDateKey reports whether tr is owned by the date-key diagnostic probe.
func (p *kisVIProbe) ownsDateKey(tr string) bool {
	if p == nil || p.dateKey == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.owned[Sub{tr, p.dateKey}]
}

func (p *kisVIProbe) reactiveEnabled() bool {
	return p != nil && p.reactive.Enabled()
}

func (p *kisVIProbe) resetWriterState() {
	p.mu.Lock()
	p.handoffs = map[Sub]bool{}
	p.probeAcks = map[Sub]int{}
	p.handoffAcks = map[Sub]int{}
	p.mu.Unlock()
}

// releaseOwnedForRealDemandLocked drops probe ownership when real demand is
// present. A live real registration revision already owns the wire
// subscription, so no handoff/re-registration is needed in that case; only a
// probe-sent registration becomes a handoff. Caller holds p.mu.
func (p *kisVIProbe) releaseOwnedForRealDemandLocked(sub Sub, realRegistered bool) {
	if !p.owned[sub] {
		return
	}
	delete(p.owned, sub)
	if realRegistered {
		return
	}
	if p.handoffs == nil {
		p.handoffs = map[Sub]bool{}
	}
	p.handoffs[sub] = true
	if p.handoffAcks == nil {
		p.handoffAcks = map[Sub]int{}
	}
	if n := p.probeAcks[sub]; n > 0 {
		p.handoffAcks[sub] += n
		delete(p.probeAcks, sub)
	}
}

// claimAck consumes one outstanding probe-era SUB reply for tr/key. It handles
// both still-owned probe registrations and handoffs awaiting placeholder
// conversion, atomically with the ownership/handoff bookkeeping.
func (p *kisVIProbe) claimAck(tr, key string, viProbeOwned bool) bool {
	if p == nil {
		return false
	}
	sub := Sub{tr, key}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.owned[sub] {
		if !viProbeOwned {
			return false // a live real registration owns this subscription
		}
		if n := p.probeAcks[sub]; n > 0 {
			if n == 1 {
				delete(p.probeAcks, sub)
			} else {
				p.probeAcks[sub] = n - 1
			}
		}
		return true
	}
	if n := p.handoffAcks[sub]; n > 0 {
		if n == 1 {
			delete(p.handoffAcks, sub)
		} else {
			p.handoffAcks[sub] = n - 1
		}
		return true
	}
	return false
}

func (p *kisVIProbe) noteProbeSent(sub Sub) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.owned[sub] {
		if p.probeAcks == nil {
			p.probeAcks = map[Sub]int{}
		}
		p.probeAcks[sub]++
	}
	p.mu.Unlock()
}

func logVIProbeStart(symbols []string) {
	if len(symbols) == 0 {
		return
	}
	log.Printf("ls-market-feed: DIAGNOSTIC READ-ONLY VI PROBE ACTIVE (D543): symbols=%v — entry_safety/bot-demand/order paths untouched", symbols)
}

func viProbeKSTDay(t time.Time) string {
	return kst.DateYYYYMMDD(t)
}

func viProbeKSTOpen(t time.Time) time.Time {
	lt := kst.In(t)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 9, 0, 0, 0, kst.Location())
}

func viProbeKSTHardstop(t time.Time, untilHHMM int) time.Time {
	lt := kst.In(t)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), untilHHMM/100, untilHHMM%100, 0, 0, kst.Location())
}

func (p *kisVIProbe) nowLocked() time.Time {
	if p.clock != nil {
		return p.clock()
	}
	return time.Now()
}

func (p *kisVIProbe) activeCodesLocked() []string {
	codes := make([]string, 0, len(p.active))
	for code := range p.active {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}

func (p *kisVIProbe) emitReactive(now time.Time, action, code, reason string, heldMS int64) {
	if p.owner == nil || p.owner.socketJournal == nil {
		return
	}
	event := p.owner.journalEvent("vi_probe_reactive")
	event.socketJournalVIProbe = &socketJournalVIProbe{
		VIProbe: true, TRKey: code, ReactiveAction: action, Reason: reason, HeldMS: &heldMS,
	}
	p.owner.socketJournal.emit(now, event)
}

func (p *kisVIProbe) releaseLocked(code, reason string, now time.Time) {
	state := p.active[code]
	if state == nil {
		return
	}
	delete(p.active, code)
	held := now.Sub(state.addedAt).Milliseconds()
	if held < 0 {
		held = 0
	}
	p.emitReactive(now, "release", code, reason, held)
	log.Printf("vi-probe reactive release code=%s reason=%s held_ms=%d", code, reason, held)
}

func (p *kisVIProbe) skipLocked(reason, code string, now time.Time) {
	if p.skipLogged[reason] {
		return
	}
	p.skipLogged[reason] = true
	p.emitReactive(now, "skip", code, reason, 0)
	log.Printf("vi-probe reactive skip code=%s reason=%s", code, reason)
}

// rollDayLocked releases every active reactive subscription and resets the
// daily selection ledger. owned is intentionally kept so late frames remain on
// the diagnostic path.
func (p *kisVIProbe) rollDayLocked(day string, now time.Time) bool {
	changed := false
	for _, code := range p.activeCodesLocked() {
		p.releaseLocked(code, "day_roll", now)
		changed = true
	}
	p.chosen = map[string]bool{}
	p.dailyCount = 0
	p.skipLogged = map[string]bool{}
	p.day = day
	return changed
}

// evaluateLocked releases active subscriptions whose release condition is due.
// It reports whether any active entry was released.
func (p *kisVIProbe) evaluateLocked(now time.Time) bool {
	if !p.reactive.Enabled() {
		return false
	}
	today := viProbeKSTDay(now)
	if p.day == "" {
		p.day = today
	}
	if today != p.day {
		return p.rollDayLocked(today, now)
	}
	if len(p.active) == 0 {
		return false
	}
	hardstop := !now.Before(viProbeKSTHardstop(now, p.reactive.UntilHHMM))
	hold := time.Duration(p.reactive.HoldSeconds) * time.Second
	changed := false
	for _, code := range p.activeCodesLocked() {
		state := p.active[code]
		if state == nil {
			continue
		}
		reason := ""
		switch {
		case state.capturedNXT && state.capturedUnified:
			reason = "n_captured"
		case !state.krxReleaseAt.IsZero() && now.Sub(state.krxReleaseAt) >= viProbeReactiveGrace:
			reason = "krx_release_grace"
		case now.Sub(state.addedAt) >= hold:
			reason = "hold_cap"
		case hardstop:
			reason = "hardstop"
		}
		if reason != "" {
			p.releaseLocked(code, reason, now)
			changed = true
		}
	}
	return changed
}

// trigger reacts to a KRX VI activation for code. It runs under the entry
// shard's e.mu at the call site, so it only takes p.mu and never e.mu.
func (p *kisVIProbe) trigger(code string, now time.Time) {
	if p == nil || !p.reactive.Enabled() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !validKRCode(code) {
		return
	}
	today := viProbeKSTDay(now)
	if p.day == "" {
		p.day = today
	}
	if today < p.day {
		p.skipLocked("different_day", code, now)
		return
	}
	if today > p.day {
		p.rollDayLocked(today, now)
	}
	p.evaluateLocked(now)
	if now.Before(viProbeKSTOpen(now)) {
		p.skipLocked("before_open", code, now)
		return
	}
	if !now.Before(viProbeKSTHardstop(now, p.reactive.UntilHHMM)) {
		p.skipLocked("after_hardstop", code, now)
		return
	}
	if p.reactive.Mode == "file" && !p.reactive.Codes[code] {
		p.skipLocked("not_in_list", code, now)
		return
	}
	if p.chosen[code] || p.active[code] != nil {
		p.skipLocked("already_chosen", code, now)
		return
	}
	if p.dailyCount >= p.reactive.DailyMax {
		p.skipLocked("daily_cap", code, now)
		return
	}
	if len(p.active) >= p.reactive.MaxSymbols {
		p.skipLocked("concurrency_cap", code, now)
		return
	}
	// chosen/daily/add are committed only when withVIProbe actually fits the
	// subscriptions, so a slot-short symbol does not consume the daily ledger.
	p.active[code] = &viProbeReactiveState{code: code, addedAt: now}
}

// noteKRXRelease starts the release grace for an active reactive symbol.
func (p *kisVIProbe) noteKRXRelease(code string, now time.Time) {
	if p == nil || !p.reactive.Enabled() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.active[code]
	if state == nil || !state.krxReleaseAt.IsZero() {
		return
	}
	state.krxReleaseAt = now
}

// noteProbeFrame records a diagnostic N frame and reports whether a release
// happened.
func (p *kisVIProbe) noteProbeFrame(trCd, code, cls string, now time.Time) bool {
	if p == nil || !p.reactive.Enabled() || strings.TrimSpace(cls) != "N" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.active[code]
	if state == nil {
		return false
	}
	switch trCd {
	case "H0NXVIC0":
		state.capturedNXT = true
	case "H0UNVIC0":
		state.capturedUnified = true
	default:
		return false
	}
	return p.evaluateLocked(now)
}

// nextWakeLocked evaluates due releases and returns the next reactive deadline.
func (p *kisVIProbe) nextWakeLocked(now time.Time) (time.Duration, bool) {
	if !p.reactive.Enabled() {
		return 0, false
	}
	if p.evaluateLocked(now) {
		return 0, true
	}
	if len(p.active) == 0 {
		return 0, false
	}
	var wait time.Duration
	found := false
	consider := func(at time.Time) {
		d := at.Sub(now)
		if d < 0 {
			d = 0
		}
		if !found || d < wait {
			wait, found = d, true
		}
	}
	consider(viProbeKSTHardstop(now, p.reactive.UntilHHMM))
	hold := time.Duration(p.reactive.HoldSeconds) * time.Second
	for _, state := range p.active {
		consider(state.addedAt.Add(hold))
		if !state.krxReleaseAt.IsZero() {
			consider(state.krxReleaseAt.Add(viProbeReactiveGrace))
		}
	}
	return wait, found
}

func (s *Shard) nextVIProbeWake() (time.Duration, bool) {
	if !s.isKIS() || s.kis.viProbe == nil {
		return 0, false
	}
	p := s.kis.viProbe
	if !p.reactive.Enabled() {
		return 0, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.nextWakeLocked(p.nowLocked())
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
	normalPresent := make(map[Sub]bool, len(subs))
	for _, sub := range subs {
		present[sub] = true
		normalPresent[sub] = true
	}
	// Snapshot live real revisions before taking p.mu (lock order is e.mu -> p.mu
	// in trigger). A real-registered subscription is already on the wire and
	// must not be UNSUB/SUB handover-churned in the real->probe->real path.
	realRegistered := map[Sub]bool{}
	if e := s.kis.entry; e != nil {
		e.mu.Lock()
		for sub := range normalPresent {
			if e.registrations[sub] != 0 {
				realRegistered[sub] = true
			}
		}
		e.mu.Unlock()
	}
	room := kisSessionSubscriptionBudget - len(subs)
	skipped := 0
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.nowLocked()
	if p.reactive.Enabled() {
		p.evaluateLocked(now)
	}
	for sub := range p.owned {
		if normalPresent[sub] {
			p.releaseOwnedForRealDemandLocked(sub, realRegistered[sub])
		}
	}
	for _, code := range p.symbols {
		for _, tr := range kisVIProbeTRs {
			sub := Sub{tr, code}
			if normalPresent[sub] {
				continue // real demand owns it
			}
			if present[sub] {
				continue
			}
			if room <= 0 {
				skipped++
				continue
			}
			room--
			p.owned[sub] = true
			present[sub] = true
			subs = append(subs, sub)
		}
	}
	if p.dateKey != "" {
		for _, tr := range kisVIProbeTRs {
			sub := Sub{tr, p.dateKey}
			if normalPresent[sub] || present[sub] {
				continue
			}
			if room <= 0 {
				skipped++
				continue
			}
			room--
			p.owned[sub] = true
			present[sub] = true
			subs = append(subs, sub)
		}
	}
	if skipped != p.skipped {
		p.skipped = skipped
		if skipped > 0 {
			log.Printf("vi-probe budget_skipped=%d (no spare KIS registration slots)", skipped)
		}
	}
	if p.reactive.Enabled() && len(p.active) > 0 {
		for _, code := range p.activeCodesLocked() {
			state := p.active[code]
			if state == nil {
				continue
			}
			if !state.attached && p.dailyCount >= p.reactive.DailyMax {
				delete(p.active, code)
				p.skipLocked("daily_cap", code, now)
				continue
			}
			var missing []Sub
			for _, tr := range kisVIProbeTRs {
				sub := Sub{tr, code}
				if normalPresent[sub] {
					continue
				}
				if present[sub] {
					continue
				}
				missing = append(missing, sub)
			}
			// Reactive diagnostics keep at least two slots free for real demand.
			if len(missing) > 0 && room-len(missing) < 2 {
				if !state.attached {
					delete(p.active, code)
					p.skipLocked("budget", code, now)
					continue
				}
				p.releaseLocked(code, "budget", now)
				continue
			}
			for _, sub := range missing {
				room--
				p.owned[sub] = true
				present[sub] = true
				subs = append(subs, sub)
			}
			if !state.attached {
				state.attached = true
				p.chosen[code] = true
				p.dailyCount++
				p.emitReactive(now, "add", code, "krx_vi_active", 0)
				log.Printf("vi-probe reactive add code=%s", code)
			}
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

// hasRealVIRegistration reports whether the live socket carries any real
// safety registration for tr (date-key or symbol-key).
func (s *Shard) hasRealVIRegistration(tr string) bool {
	e := s.kis.entry
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for sub := range e.registrations {
		if sub.TrCd == tr {
			return true
		}
	}
	return false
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
	// A real VI registration on the live socket owns every frame for its TR;
	// the diagnostic probe never swallows real date-key or symbol-key traffic.
	if len(body) > 0 && s.hasRealVIRegistration(trCd) {
		return false
	}
	if len(body) == 0 {
		key := strings.TrimSpace(toStr(header["tr_key"]))
		owned := s.viProbeOwns(trCd, key)
		if !s.kis.viProbe.claimAck(trCd, key, owned) {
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
		if !s.viProbeOwns(trCd, code) && !(s.kis.viProbe.ownsDateKey(trCd) && !s.kisRealVIRegistration(Sub{trCd, code})) {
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
	if ok {
		if changed := s.kis.viProbe.noteProbeFrame(trCd, code, toStr(body["VI_CLS_CODE"]), now); changed {
			s.wakeRegistrations()
		}
	}
	return true
}
