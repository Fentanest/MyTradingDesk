package main

// KIS entry-safety gate (U21, 2026-10-22 user decision 8).
//
// Spec: kis_api_collection-20261004.xlsx. VI: 「국내주식 VI변동성완화장치」(H0STVIC0,
// B24:B38, 15 fields), 「VI변동성완화 (NXT)」(H0NXVIC0, B36:B50, 15 fields),
// 「VI변동성완화 (통합)」(H0UNVIC0, B36:B51, 16 fields: EXCH_CLS_CODE before ETP_YN).
// Market operation: 「국내주식 장운영정보 (KRX)」(H0STMKO0, B24:B34, code table G27),
// 「(NXT)」(H0NXMKO0, B24:B34), 「(통합)」(H0UNMKO0, B24:B33 — no MKSC_SHRN_ISCD).
//
// VI tr_key: H0STVIC0, H0NXVIC0 and H0UNVIC0 all take the business date
// (YYYYMMDD). KRX was measured live on 2026-10-14 (intraday-measure-20261014.md:
// multi-symbol frames); NXT and 통합 were measured live on 2026-12-21 (D563:
// H0NXVIC0 3 records matched H0UNVIC0 EXCH_CLS_CODE=2 1:1, and H0UNVIC0 carried
// KRX EXCH_CLS_CODE=1 matching H0STVIC0 1:1). All three axes are registered
// axis-wide on the business date and confirmed through candidate REST snapshots.
// MKO tr_key is a stock code on all three sheets (one representative per market).
//
// NXT/unified activations (both H0NXVIC0 and H0UNVIC0 EXCH_CLS_CODE=2) carry
// CNTG_VI_HOUR (trigger) and a filled VI_CNCL_HOUR (scheduled release a couple
// of minutes later: 2026-12-21 measured CNTG_VI_HOUR=141304,
// VI_CNCL_HOUR=141504). KRX activations leave VI_CNCL_HOUR=000000. A Y record
// with a valid release clock at or after the trigger is active; releases still
// carry CNTG_VI_HOUR=000000 and the release clock in VI_CNCL_HOUR.
//
// The axis date-key ACK identifies the live subscription for candidate REST
// verification. Market operation needs a frame on the live socket.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

type kisSafetyAxis struct{ axis, viTR, marketTR string }

var kisSafetyAxes = []kisSafetyAxis{
	{"krx", "H0STVIC0", "H0STMKO0"},
	{"nxt", "H0NXVIC0", "H0NXMKO0"},
	{"unified", "H0UNVIC0", "H0UNMKO0"},
}

const kisVITR = "H0STVIC0"
const kisMarketTR = "H0STMKO0"

var errKISVIRecoveryRequired = errors.New("KRX VI recovery requires fresh registration")

var kisSafetyMarkets = []string{"kospi", "kosdaq"}

// kisMeasuredVIAxes lists the VI axes with a measured date key: KRX
// (2026-10-14) and NXT/통합 (2026-12-21 D563). All may be confirmed axis-wide
// through their date-key registration ACK plus candidate REST snapshots.
var kisMeasuredVIAxes = map[string]bool{"krx": true, "nxt": true, "unified": true}

// Measured date-key VI plus KOSPI/KOSDAQ market operations on every axis.
var kisSafetySlots = len(kisMeasuredVIAxes) + len(kisSafetyAxes)*len(kisSafetyMarkets)

var kisVIColumns = []string{"BSOP_DATE", "MKSC_SHRN_ISCD", "HTS_KOR_ISNM", "MRKT_DIV_CLS_CODE", "VI_CLS_CODE", "VI_CNCL_HOUR", "CNTG_VI_HOUR", "VI_KIND_CODE", "VI_PRC", "VI_STND_PRC", "VI_DPRT", "VI_DMC_STND_PRC", "VI_DMC_DPRT", "VI_COUNT", "ETP_YN"}
var kisUnifiedVIColumns = []string{"BSOP_DATE", "MKSC_SHRN_ISCD", "HTS_KOR_ISNM", "MRKT_DIV_CLS_CODE", "VI_CLS_CODE", "VI_CNCL_HOUR", "CNTG_VI_HOUR", "VI_KIND_CODE", "VI_PRC", "VI_STND_PRC", "VI_DPRT", "VI_DMC_STND_PRC", "VI_DMC_DPRT", "VI_COUNT", "EXCH_CLS_CODE", "ETP_YN"}
var kisMarketColumns = []string{"MKSC_SHRN_ISCD", "TRHT_YN", "TR_SUSP_REAS_CNTT", "MKOP_CLS_CODE", "ANTC_MKOP_CLS_CODE", "MRKT_TRTM_CLS_CODE", "DIVI_APP_CLS_CODE", "ISCD_STAT_CLS_CODE", "VI_CLS_CODE", "OVTM_VI_CLS_CODE", "EXCH_CLS_CODE"}
var kisUnifiedMarketColumns = []string{"TRHT_YN", "TR_SUSP_REAS_CNTT", "MKOP_CLS_CODE", "ANTC_MKOP_CLS_CODE", "MRKT_TRTM_CLS_CODE", "DIVI_APP_CLS_CODE", "ISCD_STAT_CLS_CODE", "VI_CLS_CODE", "OVTM_VI_CLS_CODE", "EXCH_CLS_CODE"}

// kisSafetyTR returns the axis of a VI or market-operation TR.
func kisSafetyTR(tr string) (axis string, vi bool, ok bool) {
	for _, a := range kisSafetyAxes {
		if tr == a.viTR {
			return a.axis, true, true
		}
		if tr == a.marketTR {
			return a.axis, false, true
		}
	}
	return "", false, false
}

var kisSafetySocketGeneration atomic.Uint64
var kisSafetyRegistrationRevision atomic.Uint64

type kisEntryState struct {
	generation    uint64
	registrations map[Sub]uint64   // current registration revision
	pending       map[Sub][]uint64 // SUBSCRIBE replies in send order
	mu            sync.Mutex
	date          string
	candidates    map[string][]string                     // per-shard rotation cursors (KRX-owned)
	catalog       map[string][]string                     // original sorted catalog (NXT input)
	nxt           *kisNXTRepresentatives                  // shared verified NXT representatives
	vi            map[string]marketdata.EntryConfirmation // axis
	markets       map[string]marketdata.EntryConfirmation // axis:market
	snapshots     map[string]map[string]string            // axis:market
	// A VI record we cannot route to a symbol fails its axis closed. The same
	// socket then re-registers that axis' VI subscriptions (UNSUB then SUB) so a
	// fresh registration ACK can confirm the axis again without waiting for the
	// daily reconnect. Records that arrive while cooling down join one round.
	reRegisterAxes     map[string]bool
	lastReRegister     map[string]time.Time
	reRegisterCooldown time.Duration
	// ackPending stamps each tracked VI subscription while its registration ACK
	// is outstanding. A KIS gateway that never replies must not leave the axis
	// waiting forever: takeKISVIReRegisterAxes promotes the axis after ackTimeout
	// and the same socket re-registers it.
	ackPending map[Sub]time.Time
	ackTimeout time.Duration
	// marketAckAt stamps the MKO0 registration ACK (OPSP0000) per live socket
	// generation. The market confirmation stays unconfirmed until an operation
	// frame arrives, but this ACK lets the desk tell "subscribed, waiting for an
	// event frame" apart from "not registered / refused / disconnected". Cleared
	// on a new socket generation, a representative replacement or a refusal.
	marketAckAt map[Sub]int64
}

// kisVIReRegisterCooldown bounds same-socket VI recovery to one round per axis
// per cooldown, so a burst of unidentified records cannot flood the socket with
// UNSUB/SUB pairs.
const kisVIReRegisterCooldown = 2 * time.Second

// kisVIAckTimeout is how long a tracked VI registration may stay without a KIS
// ACK before the same socket re-registers it. The registration pacer keeps
// ACKs well inside this window when the gateway is healthy.
const kisVIAckTimeout = 10 * time.Second

// kisVIKeyForSub returns the e.vi key for a VI subscription, matching the key
// prepareKISSafetyRegistration installs: the axis for the measured date key,
// axis:code for a dynamic symbol key.
func kisVIKeyForSub(axis string, sub Sub) string {
	if validKRCode(sub.TrKey) {
		return axis + ":" + sub.TrKey
	}
	return axis
}

// FetchUniverse already reads the KIS catalog written by the core collector
// (P3-e). Reuse it: no second downloader or independent master parser. That
// catalog lacks a halt flag; a TRHT_YN/58 frame rotates to the next candidate
// while the gate stays unconfirmed. Daily rebuild also removes delisted codes.
func kisMarketCandidates(symbols []Symbol) map[string][]string {
	out := map[string][]string{}
	for _, symbol := range symbols {
		// The core normalizes ST/0 to 01/0, but preserves ST with a blank ETP
		// field from KIS. Interpret those ordinary-stock forms only here.
		etp := strings.TrimSpace(symbol.ETFGubun)
		ordinary := (symbol.SecurityGroup == "01" && etp == "0") ||
			(symbol.SecurityGroup == "ST" && (etp == "" || etp == "0"))
		// ST includes preferred shares; use the common-stock code suffix, not names.
		if (symbol.Market == "kospi" || symbol.Market == "kosdaq") && validKRCode(symbol.Shcode) &&
			strings.HasSuffix(symbol.Shcode, "0") && ordinary && !symbol.IsSpac {
			out[symbol.Market] = append(out[symbol.Market], symbol.Shcode)
		}
	}
	for market := range out {
		sort.Strings(out[market])
	}
	return out
}

func newKISEntryState(candidates map[string][]string) *kisEntryState {
	// Each shard rotates its own representatives under its entry mutex.
	owned := make(map[string][]string, len(candidates))
	catalog := make(map[string][]string, len(candidates))
	for market, codes := range candidates {
		owned[market] = append([]string(nil), codes...)
		catalog[market] = append([]string(nil), codes...)
	}
	return &kisEntryState{candidates: owned, catalog: catalog, registrations: map[Sub]uint64{}, pending: map[Sub][]uint64{}, vi: map[string]marketdata.EntryConfirmation{},
		markets: map[string]marketdata.EntryConfirmation{}, snapshots: map[string]map[string]string{},
		reRegisterAxes: map[string]bool{}, lastReRegister: map[string]time.Time{}, reRegisterCooldown: kisVIReRegisterCooldown,
		ackPending: map[Sub]time.Time{}, ackTimeout: kisVIAckTimeout, marketAckAt: map[Sub]int64{}}
}

// representativeLocked returns the live subscription code for one axis and
// market. KRX keeps its rotating catalog cursor; NXT and unified use the shared
// verified NXT representative ("" means no verified code, so do not subscribe).
// Caller holds e.mu.
func (e *kisEntryState) representativeLocked(axis, market string) string {
	if axis == "krx" {
		if codes := e.candidates[market]; len(codes) > 0 {
			return codes[0]
		}
		return ""
	}
	return e.nxt.code(e.date, market)
}

func unconfirmed(reason string) marketdata.EntryConfirmation {
	return marketdata.EntryConfirmation{State: "unconfirmed", Reason: reason}
}

func confirmedAt(now time.Time, reason string) marketdata.EntryConfirmation {
	at := now.UnixMilli()
	return marketdata.EntryConfirmation{State: "confirmed", Measured: true, LastConfirmedAt: at, LastReceivedAt: at, Reason: reason}
}

func (s *Shard) kisBusinessDate() string {
	if s.domesticSession == nil {
		return ""
	}
	state := s.domesticSession()
	if state.CalendarState != "KnownOpen" || !state.IsTradingDay {
		return ""
	}
	date := strings.ReplaceAll(state.MarketTradingDate, "-", "")
	if _, err := time.Parse("20060102", date); err != nil {
		return ""
	}
	return date
}

func (s *Shard) resetKISEntry(date string) {
	e := s.kis.entry
	e.mu.Lock()
	defer e.mu.Unlock()
	// Unknown calendars and same-day reconnects must retain the last date and
	// latched halts. Only a known new business date retires those snapshots.
	if date != "" && date != e.date {
		e.snapshots = map[string]map[string]string{}
		// A registration ACK belongs to the previous business date's
		// subscriptions; the new date needs its own OPSP0000 before it may hide
		// the desk's unverified chip.
		e.marketAckAt = map[Sub]int64{}
		e.date = date
	}
	e.resetConfirmationLocked(date)
	s.kis.lastReceivedAt.Store(0)
}

// Caller holds e.mu. Calendar uncertainty alone does not reset socket liveness.
func (e *kisEntryState) resetConfirmationLocked(date string) {
	for key, previous := range e.vi {
		e.vi[key] = marketdata.EntryConfirmation{State: "unconfirmed", Reason: "waiting_for_registration_ack", RegistrationRevision: previous.RegistrationRevision}
	}
	for _, a := range kisSafetyAxes {
		if !kisMeasuredVIAxes[a.axis] {
			e.vi[a.axis] = unconfirmed("vi_symbol_key_required")
		} else if date == "" {
			e.vi[a.axis] = unconfirmed("business_date_unconfirmed")
		} else {
			e.vi[a.axis] = unconfirmed("waiting_for_registration_ack")
		}
		for _, market := range kisSafetyMarkets {
			key := a.axis + ":" + market
			e.markets[key] = unconfirmed("waiting_for_market_operation_frame")
			if e.representativeLocked(a.axis, market) == "" {
				e.markets[key] = unconfirmed("master_representative_unavailable")
			}
			if date == "" {
				e.markets[key] = unconfirmed("business_date_unconfirmed")
			}
			// A transient empty business date (e.g. a 3s /order-session timeout)
			// must not make a same-day MKO0 subscription look unregistered when
			// the date returns. Preserve the ACK only while the same business day,
			// the same socket's registration and its ACK are all still alive; a
			// reconnect/representative change/refusal leaves marketAckAt empty.
			if date != "" && date == e.date {
				sub := Sub{a.marketTR, e.representativeLocked(a.axis, market)}
				if sub.TrKey != "" {
					if rev := e.registrations[sub]; rev > 0 && e.marketAckAt[sub] > 0 {
						c := e.markets[key]
						c.RegistrationAckAt = e.marketAckAt[sub]
						c.RegistrationRevision = rev
						e.markets[key] = c
					}
				}
			}
		}
	}
}

func (s *Shard) beginKISSafetyGeneration(generation uint64) {
	e := s.kis.entry
	e.mu.Lock()
	defer e.mu.Unlock()
	e.generation = generation
	e.registrations = map[Sub]uint64{}
	e.pending = map[Sub][]uint64{}
	e.reRegisterAxes = map[string]bool{}
	e.lastReRegister = map[string]time.Time{}
	e.ackPending = map[Sub]time.Time{}
	e.marketAckAt = map[Sub]int64{}
	// A new socket invalidates every previous registration attestation: the old
	// MKO0 ACK came from another generation and must not look like this socket's.
	for key, c := range e.markets {
		if c.RegistrationAckAt != 0 || c.RegistrationRevision != 0 {
			c.RegistrationAckAt = 0
			c.RegistrationRevision = 0
			e.markets[key] = c
		}
	}
	for key := range e.vi {
		if strings.Contains(key, ":") {
			delete(e.vi, key)
		}
	}
}

// takeKISVIReRegisterAxes returns the axes whose same-socket VI re-registration
// is due and, when some axis is still cooling down, how long until the earliest
// one becomes due. Due axes leave the queue; cooling axes stay queued so a burst
// of unidentified records still results in one UNSUB/SUB round per cooldown.
// A tracked VI registration whose ACK never arrived promotes its axis the same
// way, so a KIS gateway that drops the ACK cannot strand it forever.
func (s *Shard) takeKISVIReRegisterAxes(now time.Time) (due []string, nextWait time.Duration, waiting bool) {
	e := s.kis.entry
	if e == nil {
		return nil, 0, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	timeout := e.ackTimeout
	if timeout <= 0 {
		timeout = kisVIAckTimeout
	}
	for sub, sentAt := range e.ackPending {
		if e.registrations[sub] == 0 {
			continue
		}
		axis, vi, ok := kisSafetyTR(sub.TrCd)
		if !ok || !vi {
			continue
		}
		if e.vi[kisVIKeyForSub(axis, sub)].Reason != "waiting_for_registration_ack" {
			continue
		}
		if now.Sub(sentAt) >= timeout {
			e.reRegisterAxes[axis] = true
		}
	}
	if len(e.reRegisterAxes) == 0 {
		return nil, 0, false
	}
	cooldown := e.reRegisterCooldown
	if cooldown <= 0 {
		cooldown = kisVIReRegisterCooldown
	}
	axes := make([]string, 0, len(e.reRegisterAxes))
	for axis := range e.reRegisterAxes {
		axes = append(axes, axis)
	}
	sort.Strings(axes)
	for _, axis := range axes {
		if last, ok := e.lastReRegister[axis]; ok {
			if remaining := cooldown - now.Sub(last); remaining > 0 {
				if !waiting || remaining < nextWait {
					nextWait, waiting = remaining, true
				}
				continue
			}
		}
		delete(e.reRegisterAxes, axis)
		e.lastReRegister[axis] = now
		due = append(due, axis)
	}
	return due, nextWait, waiting
}

// nextKISVIWake reports the earliest moment the registration loop must wake to
// retry a queued VI re-registration (after its cooldown) or to time out a VI
// registration ACK that is still outstanding.
func (s *Shard) nextKISVIWake(now time.Time) (time.Duration, bool) {
	if s.kis == nil {
		return 0, false
	}
	e := s.kis.entry
	if e == nil {
		return 0, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	timeout := e.ackTimeout
	if timeout <= 0 {
		timeout = kisVIAckTimeout
	}
	cooldown := e.reRegisterCooldown
	if cooldown <= 0 {
		cooldown = kisVIReRegisterCooldown
	}
	var wait time.Duration
	found := false
	consider := func(d time.Duration) {
		if d < 0 {
			d = 0
		}
		if !found || d < wait {
			wait, found = d, true
		}
	}
	for axis := range e.reRegisterAxes {
		if last, ok := e.lastReRegister[axis]; ok {
			consider(cooldown - now.Sub(last))
		} else {
			consider(0)
		}
	}
	for sub, sentAt := range e.ackPending {
		if e.registrations[sub] == 0 {
			continue
		}
		axis, vi, ok := kisSafetyTR(sub.TrCd)
		if !ok || !vi {
			continue
		}
		if e.vi[kisVIKeyForSub(axis, sub)].Reason != "waiting_for_registration_ack" {
			continue
		}
		consider(timeout - now.Sub(sentAt))
	}
	return wait, found
}

func (s *Shard) prepareKISSafetyRegistration(sub Sub) {
	e := s.kis.entry
	axis, vi, ok := kisSafetyTR(sub.TrCd)
	if e == nil || !ok {
		return
	}
	if s.viProbeOwns(sub.TrCd, sub.TrKey) {
		if s.kis.viProbe != nil {
			s.kis.viProbe.noteProbeSent(sub)
		}
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	revision := kisSafetyRegistrationRevision.Add(1)
	e.pending[sub] = append(e.pending[sub], revision)
	e.registrations[sub] = revision
	if vi {
		key := axis
		if !kisMeasuredVIAxes[axis] {
			if validKRCode(sub.TrKey) {
				key += ":" + sub.TrKey
			} else {
				return
			}
		}
		e.vi[key] = marketdata.EntryConfirmation{State: "unconfirmed", Reason: "waiting_for_registration_ack", RegistrationRevision: revision}
		e.ackPending[sub] = time.Now()
		return
	}
	// A representative exists now for this axis/market, so the registration is
	// actually being sent. Drop the stale "unavailable" diagnostic; the market
	// stays unconfirmed until a frame arrives.
	for _, market := range kisSafetyMarkets {
		key := axis + ":" + market
		if e.representativeLocked(axis, market) != sub.TrKey {
			continue
		}
		if e.markets[key].Reason == "master_representative_unavailable" {
			e.markets[key] = unconfirmed("waiting_for_market_operation_frame")
		}
	}
}

func (s *Shard) retireKISSafetyRegistration(sub Sub) {
	e := s.kis.entry
	axis, vi, ok := kisSafetyTR(sub.TrCd)
	if e == nil || !ok || s.viProbeOwns(sub.TrCd, sub.TrKey) {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	// A late SUBSCRIBE reply still consumes the retired revision's place.
	delete(e.registrations, sub)
	delete(e.ackPending, sub)
	delete(e.marketAckAt, sub)
	if vi && validKRCode(sub.TrKey) {
		delete(e.vi, axis+":"+sub.TrKey)
	}
}

func (s *Shard) invalidateKISVI(tr, code, reason string) error {
	axis, vi, ok := kisSafetyTR(tr)
	if !ok || !vi || s.kis == nil || s.kis.entry == nil {
		return nil
	}
	e := s.kis.entry
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.invalidateVILocked(axis, code, reason)
}

func (e *kisEntryState) invalidateVILocked(axis, code, reason string) error {
	for key, c := range e.vi {
		if key == axis || (code == "" && strings.HasPrefix(key, axis+":")) || key == axis+":"+code {
			e.vi[key] = marketdata.EntryConfirmation{State: "unconfirmed", Reason: reason, RegistrationRevision: c.RegistrationRevision}
		}
	}
	if kisMeasuredVIAxes[axis] {
		// An unidentified event may have changed another stock's VI. A later
		// event on this socket cannot fill that gap. Let Run re-register.
		return errKISVIRecoveryRequired
	}
	return nil
}

func (s *Shard) kisSafetySubscriptions() []Sub {
	e := s.kis.entry
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var subs []Sub
	for _, a := range kisSafetyAxes {
		if e.date != "" && kisMeasuredVIAxes[a.axis] {
			subs = append(subs, Sub{a.viTR, e.date})
		}
		for _, market := range kisSafetyMarkets {
			if code := e.representativeLocked(a.axis, market); code != "" {
				subs = append(subs, Sub{a.marketTR, code})
			}
		}
	}
	return subs
}

// businessDateUnconfirmedLocked reports whether any measured VI axis is
// waiting for a known business date. Caller holds e.mu.
func (e *kisEntryState) businessDateUnconfirmedLocked() bool {
	for axis := range kisMeasuredVIAxes {
		if kisMeasuredVIAxes[axis] && e.vi[axis].Reason == "business_date_unconfirmed" {
			return true
		}
	}
	return false
}

// A trading-date change retires the old socket/registrations before a new date
// is sent. Reuse the existing reconnect owner instead of adding a second writer.
// Calendar uncertainty fails the VI axes closed but keeps the socket. When the
// same business date becomes known again, the erased ACKs are not restored:
// the tracked VI subscriptions are re-registered on this socket (UNSUB then SUB
// from the writer) so fresh ACKs confirm the axes.
func (f *Feed) refreshKISEntryDate() {
	for _, s := range f.getShards() {
		if !s.isKIS() || s.kis.entry == nil {
			continue
		}
		date := s.kisBusinessDate()
		e := s.kis.entry
		e.mu.Lock()
		stale := date != "" && e.date != date
		unconfirmed := e.businessDateUnconfirmedLocked()
		resume := date != "" && !stale && unconfirmed
		if date == "" || unconfirmed {
			e.resetConfirmationLocked(date)
		}
		if resume {
			axes := map[string]bool{}
			for axis := range kisMeasuredVIAxes {
				if kisMeasuredVIAxes[axis] {
					axes[axis] = true
				}
			}
			// Drop the tracked VI registrations and their pending stamps. Keep
			// e.pending so a late ACK for the old revision is discarded as a
			// revision mismatch until the add loop issues fresh revisions.
			for sub := range e.registrations {
				if axis, vi, ok := kisSafetyTR(sub.TrCd); ok && vi && axes[axis] {
					delete(e.registrations, sub)
				}
			}
			for sub := range e.ackPending {
				if axis, vi, ok := kisSafetyTR(sub.TrCd); ok && vi && axes[axis] {
					delete(e.ackPending, sub)
				}
			}
			for axis := range axes {
				e.reRegisterAxes[axis] = true
			}
		}
		e.mu.Unlock()
		if resume {
			s.wakeRegistrations()
		}
		if stale {
			s.resetKISEntry(date)
			s.kis.mu.RLock()
			drop := s.kis.dropConn
			s.kis.mu.RUnlock()
			if drop != nil {
				drop()
			}
		}
	}
}

// entrySafetyStatus keeps each signal's evidence and liveness on its source
// socket. The top-level fields still describe the fixed KRX registration.
func (f *Feed) entrySafetyStatus(now time.Time) string {
	out := marketdata.EntrySafety{Provider: providerKIS, ObservedAt: now.UnixMilli()}
	resetSignals := func() {
		out.VI = map[string]marketdata.EntryConfirmation{}
		out.Markets = map[string]marketdata.EntryConfirmation{}
		for _, a := range kisSafetyAxes {
			out.VI[a.axis] = unconfirmed("kis_session_unavailable")
			for _, market := range kisSafetyMarkets {
				out.Markets[a.axis+":"+market] = unconfirmed("kis_session_unavailable")
			}
		}
	}
	resetSignals()
	for _, s := range f.getShards() {
		if !s.isKIS() || s.kis.entry == nil {
			continue
		}
		e := s.kis.entry
		e.mu.Lock()
		if e.date < out.BusinessDate {
			e.mu.Unlock()
			continue
		}
		newDate := e.date > out.BusinessDate
		if newDate {
			resetSignals()
		}
		socket := &marketdata.EntrySocket{Generation: e.generation, BusinessDate: e.date, Connected: s.connected.Load()}
		if socket.Connected {
			socket.LastReceivedAt = s.kis.lastReceivedAt.Load()
		}
		signal := func(c marketdata.EntryConfirmation) marketdata.EntryConfirmation {
			if !socket.Connected {
				c = unconfirmed("socket_disconnected")
			}
			c.Socket = socket
			return c
		}
		if newDate || e.generation > out.SocketGeneration {
			out.BusinessDate = e.date
			out.SocketGeneration = socket.Generation
			out.Connected = socket.Connected
			out.LastReceivedAt = socket.LastReceivedAt
			for axis := range kisMeasuredVIAxes {
				if kisMeasuredVIAxes[axis] {
					out.VI[axis] = signal(e.vi[axis])
				}
			}
		}
		for key, c := range e.vi {
			// A dynamic VI key exists only on sessions carrying that
			// registration. A newer owner invalidates an old owner's ACK.
			if kisMeasuredVIAxes[key] {
				continue
			}
			if out.VI[key].Socket == nil || socket.Generation > out.VI[key].Socket.Generation {
				out.VI[key] = signal(c)
			}
		}
		for key, c := range e.markets {
			// Fixed MKO subscriptions can be replicated. Prefer a confirmed
			// live source, then the newest generation within that tier.
			current := out.Markets[key]
			currentLive := current.State == "confirmed" && current.Socket.Current(e.date, now)
			incomingLive := c.State == "confirmed" && socket.Current(e.date, now)
			if current.Socket == nil || (incomingLive && !currentLive) ||
				(incomingLive == currentLive && socket.Generation > current.Socket.Generation) {
				out.Markets[key] = signal(c)
			}
		}
		e.mu.Unlock()
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

// handleKISEntryACK applies a reply to the current revision of its registration.
// The date-key ACK allows the gateway to start KRX candidate verification.
func (s *Shard) handleKISEntryACK(tr, key, rsp string, now time.Time) {
	e := s.kis.entry
	axis, vi, ok := kisSafetyTR(tr)
	if e == nil || !ok {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	sub := Sub{tr, key}
	currentRevision := e.registrations[sub]
	revision := currentRevision
	if e.generation != 0 {
		pending := e.pending[sub]
		if len(pending) == 0 {
			return
		}
		revision = pending[0]
		if len(pending) == 1 {
			delete(e.pending, sub)
		} else {
			e.pending[sub] = pending[1:]
		}
		if revision == 0 || revision != currentRevision {
			return
		}
	}
	if vi {
		if !kisMeasuredVIAxes[axis] && validKRCode(key) && revision != 0 {
			// A current-revision reply — success or explicit refusal — settles
			// this VI registration's ACK wait for an unmeasured (symbol-key) axis.
			delete(e.ackPending, sub)
			confirmation := unconfirmed("registration_refused:" + rsp)
			if rsp == registerOK && e.date != "" {
				confirmation = confirmedAt(now, "registration_ack_on_live_socket")
			}
			confirmation.RegistrationRevision = revision
			e.vi[axis+":"+key] = confirmation
			return
		}
		// A transient empty business date discards this ACK without confirming
		// the axis; keep ackPending so the timeout re-registers once the date is
		// known again instead of stranding waiting_for_registration_ack.
		if !kisMeasuredVIAxes[axis] || key != e.date || key != s.kisBusinessDate() || revision == 0 {
			return
		}
		delete(e.ackPending, sub)
		confirmation := unconfirmed("registration_refused:" + rsp)
		if rsp == registerOK {
			confirmation = unconfirmed(marketdata.KRXVIWaitingForSnapshot)
			confirmation.RegistrationAckAt = now.UnixMilli()
		}
		confirmation.RegistrationRevision = revision
		e.vi[axis] = confirmation
		return
	}
	if rsp == registerOK {
		// MKO0 registration succeeded. Record the ACK evidence so the desk can
		// distinguish "subscribed, waiting for an event frame" from "not
		// registered". The confirmation itself stays unconfirmed until a frame
		// arrives; only the ACK fields are written here.
		if revision != 0 && e.date != "" {
			e.marketAckAt[sub] = now.UnixMilli()
			for _, market := range kisSafetyMarkets {
				if e.representativeLocked(axis, market) != key {
					continue
				}
				keyName := axis + ":" + market
				c := e.markets[keyName]
				if c.Reason == "master_representative_unavailable" ||
					c.Reason == "representative_replaced_waiting_for_state" ||
					strings.HasPrefix(c.Reason, "registration_refused:") {
					c.Reason = "waiting_for_market_operation_frame"
				}
				c.RegistrationAckAt = now.UnixMilli()
				c.RegistrationRevision = revision
				// State/Measured/LastConfirmedAt/LastReceivedAt stay as they were.
				e.markets[keyName] = c
			}
		}
		return
	}
	delete(e.marketAckAt, sub)
	for _, market := range kisSafetyMarkets {
		if e.representativeLocked(axis, market) == key {
			confirmation := unconfirmed("registration_refused:" + rsp)
			confirmation.RegistrationRevision = revision
			e.markets[axis+":"+market] = confirmation
		}
	}
}

func (s *Shard) handleKISEntryFrame(ctx context.Context, tr string, body map[string]any, now time.Time) error {
	e := s.kis.entry
	axis, isVI, ok := kisSafetyTR(tr)
	if e == nil || !ok {
		return nil
	}
	code := strings.TrimSpace(toStr(body["MKSC_SHRN_ISCD"]))
	// The VI sheets (2026-12-01 H0STVIC0/H0NXVIC0/H0UNVIC0) give MKSC_SHRN_ISCD
	// 9 bytes including ETP_YN, so an intact VI frame can carry a 7-digit ETN
	// code (Q530083 -> 530083) or no identifiable code at all (measured
	// 2026-12-07). The frame itself is not damaged, so never cut the socket.
	// A record we cannot route still means some stock's VI state is unknown on
	// this axis: fail that axis closed until its next registration ACK instead
	// of silently trusting the previous REST "no VI" cache.
	if isVI {
		normalized, kind := classifyKISVICode(code)
		if kind == kisVICodeNonTarget {
			// An identified record for a symbol the desk can never order (9-char
			// F-code fund): its VI state says nothing about any orderable
			// stock, so the axis stays as it was and nothing re-registers.
			return nil
		}
		if kind == kisVICodeUnidentified {
			s.logUnroutableVIFrame(tr, body)
			e.mu.Lock()
			for key, c := range e.vi {
				if key == axis || strings.HasPrefix(key, axis+":") {
					e.vi[key] = marketdata.EntryConfirmation{
						State:                "unconfirmed",
						Reason:               kisVIUnidentifiedReason,
						RegistrationRevision: c.RegistrationRevision,
					}
				}
			}
			// Retire the in-flight axis registrations so a late ACK for them
			// cannot restore the axis. Keep e.pending: the late reply consumes
			// its FIFO slot and is dropped as a revision mismatch.
			for sub := range e.registrations {
				subAxis, subVI, ok := kisSafetyTR(sub.TrCd)
				if ok && subVI && subAxis == axis {
					delete(e.registrations, sub)
					delete(e.ackPending, sub)
				}
			}
			e.reRegisterAxes[axis] = true
			e.mu.Unlock()
			s.wakeRegistrations()
			return nil
		}
		code = normalized
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !validKRCode(code) {
		return nil
	}
	if isVI {
		if e.date == "" || toStr(body["BSOP_DATE"]) != e.date {
			return nil
		}
		c := e.vi[axis]
		c.LastReceivedAt = now.UnixMilli()
		e.vi[axis] = c
		key := axis + ":" + code
		if dynamic, exists := e.vi[key]; exists {
			dynamic.LastReceivedAt = now.UnixMilli()
			e.vi[key] = dynamic
		}
		// VI_CLS_CODE has no legend in the VI sheets. Y/N follows the KRX MKO
		// sheet G32 and the measured frames: KRX activation (2026-10-14) carries
		// a trigger clock and an empty release clock, while every release measured
		// on 2026-10-14 and 2026-12-07 carries CNTG_VI_HOUR=000000 and its clock
		// in VI_CNCL_HOUR. NXT/unified activation measured on 2026-12-21 (D563)
		// fills VI_CNCL_HOUR with the scheduled release clock after the trigger
		// (141304 -> 141504), so a Y record accepts a later valid release clock.
		// Other combinations stay fail-closed because VI absence on the axis
		// would no longer be a fact.
		cls := toStr(body["VI_CLS_CODE"])
		trigger, cancel := toStr(body["CNTG_VI_HOUR"]), toStr(body["VI_CNCL_HOUR"])
		active := cls == "Y" && validKISVIHour(trigger) &&
			(cancel == "" || cancel == "000000" || (validKISVIHour(cancel) && cancel >= trigger))
		released := cls == "N" && validKISVIHour(cancel) &&
			(trigger == "" || trigger == "000000" || (validKISVIHour(trigger) && trigger <= cancel))
		if (!active && !released) || (axis == "unified" && toStr(body["EXCH_CLS_CODE"]) != "1" && toStr(body["EXCH_CLS_CODE"]) != "2") {
			// Unknown meaning: VI absence on this axis is no longer a fact.
			return e.invalidateVILocked(axis, code, "vi_interpretation_unconfirmed")
		}
		// Keep legacy VI meanings: vi_gubun is 0/1/2/3 and vi_kind a label.
		// The KIS VI_KIND_CODE legend is absent; leave those fields unknown
		// for activation instead of pretending KIS codes are LS codes.
		gubun, eventTime := "", trigger
		if released {
			gubun, eventTime = "0", cancel
		}
		snap := map[string]string{"shcode": code, "market": s.marketForCode(code), "source": providerKIS, "axis": axis, "feed_mode": axis, "kind": "vi",
			"business_date": e.date, "active": strconv.FormatBool(active), "vi_gubun": gubun, "vi_kind": "", "vi_time": eventTime,
			"kis_vi_cls_code": cls, "kis_vi_kind_code": toStr(body["VI_KIND_CODE"]), "kis_exch_cls_code": toStr(body["EXCH_CLS_CODE"]),
			"trg_price": toStr(body["VI_PRC"]), "static_ref": toStr(body["VI_STND_PRC"]), "dynamic_ref": toStr(body["VI_DMC_STND_PRC"]), "recv_ts": strconv.FormatInt(now.UnixMilli(), 10)}
		accepted, err := s.bus.PublishVI(ctx, snap, body)
		if err != nil {
			e.invalidateVILocked(axis, code, "vi_state_publish_failed")
			return err
		}
		if accepted {
			s.vicks.Add(1)
		}
		if axis == "krx" && s.kis.viProbe.reactiveEnabled() {
			if active {
				s.kis.viProbe.trigger(code, now)
			} else if released {
				s.kis.viProbe.noteKRXRelease(code, now)
			}
			s.wakeRegistrations()
		}
		return nil
	}
	market := ""
	for _, m := range kisSafetyMarkets {
		if rep := e.representativeLocked(axis, m); rep != "" && rep == code {
			market = m
		}
	}
	if market == "" {
		return nil
	}
	key := axis + ":" + market
	mkop := toStr(body["MKOP_CLS_CODE"])
	snap := e.snapshots[key]
	reason := "market_status_history_incomplete"
	if snap == nil {
		// First market frame of this process: the latches are unobserved. Never
		// start from an empty row, which would erase a same-day "on".
		if e.date == "" {
			e.markets[key] = unconfirmed("business_date_unconfirmed")
			return nil
		}
		restored, found, err := s.bus.LoadMarketStatus(ctx, axis, market, e.date)
		if err != nil {
			e.markets[key] = unconfirmed("market_status_restore_failed")
			return err
		}
		snap = map[string]string{"market": market, "source": providerKIS, "axis": axis, "kind": "market_status"}
		switch {
		case found:
			for _, f := range kisLatchFields {
				snap[f] = "unknown"
				if restored[f] == "on" {
					snap[f] = "on"
				}
			}
			reason = "market_status_restart_unverified"
		case kisPreOpenOrOpenMarketCode(mkop):
			for _, f := range kisLatchFields {
				snap[f] = "off"
			}
		default:
			for _, f := range kisLatchFields {
				snap[f] = "unknown"
			}
		}
		snap["sidecar"] = kisSidecarState(snap["sidecar_sell"], snap["sidecar_buy"], "unknown")
	}
	snap["business_date"] = e.date
	applyKISMarketCode(snap, mkop)
	snap["recv_ts"] = strconv.FormatInt(now.UnixMilli(), 10)
	if e.date == "" {
		e.markets[key] = unconfirmed("business_date_unconfirmed")
		return nil
	}
	merged, err := s.bus.PublishMarketStatus(ctx, snap, body)
	if err != nil {
		e.markets[key] = unconfirmed("market_status_publish_failed")
		return err
	}
	e.snapshots[key] = merged
	ackAt := e.marketAckAt[Sub{tr, code}]
	if kisLatchObserved(merged) {
		confirmation := confirmedAt(now, "market_operation_frame_on_live_socket")
		confirmation.RegistrationRevision = e.registrations[Sub{tr, code}]
		confirmation.RegistrationAckAt = ackAt
		e.markets[key] = confirmation
	} else {
		confirmation := unconfirmed(reason)
		confirmation.RegistrationAckAt = ackAt
		e.markets[key] = confirmation
	}
	if toStr(body["TRHT_YN"]) == "Y" || toStr(body["ISCD_STAT_CLS_CODE"]) == "58" {
		// Retire the replaced representative's ACK before rotating so the old
		// code cannot carry its registration evidence into the next subscription.
		delete(e.marketAckAt, Sub{tr, code})
		// Retire only the axis that emitted the halt. KRX rotates its own cursor;
		// NXT/unified reject the verified representative so the next refresh picks
		// a different NXT-tradable code, leaving the other axes untouched.
		if axis == "krx" {
			if len(e.candidates[market]) > 0 {
				e.candidates[market] = e.candidates[market][1:]
			}
			e.markets["krx:"+market] = unconfirmed("representative_replaced_waiting_for_state")
		} else {
			e.nxt.reject(e.date, market, code)
			e.markets["nxt:"+market] = unconfirmed("representative_replaced_waiting_for_state")
			e.markets["unified:"+market] = unconfirmed("representative_replaced_waiting_for_state")
		}
		s.wakeRegistrations()
	}
	return nil
}

// kisLatchFields are the market-operation latches a frame cannot fully restate.
var kisLatchFields = []string{"temporary_halt", "circuit", "sidecar_sell", "sidecar_buy"}

// kisLatchObserved is true only when halt, circuit and both sidecar sides are explicitly on/off.
func kisLatchObserved(snap map[string]string) bool {
	for _, f := range []string{"temporary_halt", "circuit", "sidecar", "sidecar_sell", "sidecar_buy"} {
		if v := snap[f]; v != "on" && v != "off" {
			return false
		}
	}
	return true
}

// kisSidecarState folds the sell and buy sidecar latches: on > unknown > off.
func kisSidecarState(sell, buy, fallback string) string {
	switch {
	case sell == "on" || buy == "on":
		return "on"
	case sell == "unknown" || buy == "unknown":
		return "unknown"
	case sell == "off" || buy == "off":
		return "off"
	}
	return fallback
}

// kisPreOpenOrOpenMarketCode lists H0STMKO0 G27 pre-open/open codes, where a
// process started on that code has seen the whole day from its start.
func kisPreOpenOrOpenMarketCode(code string) bool {
	switch code {
	case "110", "112", "130", "139", "F01", "F06", "F07", "F08", "F09", "P01", "P06", "P07", "P08", "P09":
		return true
	}
	return false
}

// kisVIUnidentifiedReason fails an axis closed when a VI record carries no
// symbol we can route, so the gateway must not reuse a prior REST "no VI".
const kisVIUnidentifiedReason = "unidentified_vi_record"

// Unroutable VI records (unidentified MKSC_SHRN_ISCD) are expected but rare;
// keep detailed evidence without flooding the log.
var kisUnroutableVILogCount atomic.Int64

const kisUnroutableVILogLimit = 50

func (s *Shard) logUnroutableVIFrame(tr string, body map[string]any) {
	n := kisUnroutableVILogCount.Add(1)
	if n > kisUnroutableVILogLimit {
		if n == kisUnroutableVILogLimit+1 {
			log.Printf("kis shard %d (%s): further VI records without a 6-digit stock code are not logged in detail", s.id, s.keyID)
		}
		return
	}
	log.Printf("kis shard %d (%s): unidentified VI record fails its axis closed: tr=%s BSOP_DATE=%s MKSC_SHRN_ISCD=%q HTS_KOR_ISNM=%q MRKT_DIV_CLS_CODE=%s VI_CLS_CODE=%s VI_CNCL_HOUR=%s CNTG_VI_HOUR=%s VI_KIND_CODE=%s EXCH_CLS_CODE=%s ETP_YN=%s",
		s.id, s.keyID, tr, toStr(body["BSOP_DATE"]), toStr(body["MKSC_SHRN_ISCD"]), toStr(body["HTS_KOR_ISNM"]),
		toStr(body["MRKT_DIV_CLS_CODE"]), toStr(body["VI_CLS_CODE"]), toStr(body["VI_CNCL_HOUR"]), toStr(body["CNTG_VI_HOUR"]),
		toStr(body["VI_KIND_CODE"]), toStr(body["EXCH_CLS_CODE"]), toStr(body["ETP_YN"]))
}

func validKISHour(v string) bool   { _, err := time.Parse("150405", v); return err == nil }
func validKISVIHour(v string) bool { return len(v) == 6 && v != "000000" && validKISHour(v) }

func validKRCode(v string) bool {
	if len(v) != 6 {
		return false
	}
	for _, c := range v {
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

// classifyKISVICode below maps a VI record's MKSC_SHRN_ISCD to the six-character
// catalog code. KIS prefixes ETNs with Q ("Q530083"); the core master collector
// (master.rs) and the gateway order-code normalizer (market_support.go) strip
// the same prefix, so a VI event for an ETN routes to the code the desk orders.
type kisVICodeKind int

const (
	// kisVICodeUnidentified: an unknown form; the axis must fail closed.
	kisVICodeUnidentified kisVICodeKind = iota
	// kisVICodeOrderable: a six-character catalog code (ETN Q-prefix stripped).
	kisVICodeOrderable
	// kisVICodeNonTarget: a known non-orderable instrument code.
	kisVICodeNonTarget
)

// classifyKISVICode splits a VI record's MKSC_SHRN_ISCD (9 bytes in the VI
// sheets) into orderable, identified non-target, and unidentified. The
// non-target form is exactly 'F' + 8 uppercase alphanumerics: KRX standard-code
// short codes for beneficiary certificates / real-estate funds, measured
// 2026-12-14 (F74401BAA, F74201773; MRKT_DIV_CLS_CODE=2, ETP_YN=N). Orderable
// codes are 6 characters (or Q + 6 digits), so the two sets cannot overlap.
func classifyKISVICode(raw string) (string, kisVICodeKind) {
	code := strings.TrimSpace(raw)
	if len(code) == 9 && code[0] == 'F' {
		for i := 1; i < len(code); i++ {
			if (code[i] < '0' || code[i] > '9') && (code[i] < 'A' || code[i] > 'Z') {
				return "", kisVICodeUnidentified
			}
		}
		return code, kisVICodeNonTarget
	}
	if len(code) == 7 && (code[0] == 'Q' || code[0] == 'q') {
		digits := true
		for i := 1; i < len(code); i++ {
			if code[i] < '0' || code[i] > '9' {
				digits = false
				break
			}
		}
		if digits {
			return code[1:], kisVICodeOrderable
		}
	}
	if validKRCode(code) {
		return code, kisVICodeOrderable
	}
	return "", kisVICodeUnidentified
}

func applyKISMarketCode(snap map[string]string, code string) {
	snap["jstatus"] = code
	switch code {
	case "164":
		// G27 lists no release for 164: latch until the business day ends.
		snap["temporary_halt"] = "on"
	case "174", "182", "184":
		snap["circuit"] = "on"
	case "175", "185":
		snap["circuit"] = "off"
	case "387":
		snap["sidecar_sell"] = "on"
	case "388":
		snap["sidecar_sell"] = "off"
	case "397":
		snap["sidecar_buy"] = "on"
	case "398":
		snap["sidecar_buy"] = "off"
	}
	snap["sidecar"] = kisSidecarState(snap["sidecar_sell"], snap["sidecar_buy"], snap["sidecar"])
}

func decodeKISEntryData(tr, countText, payload string) ([]kisFrame, error) {
	axis, isVI, ok := kisSafetyTR(tr)
	if !ok {
		return nil, fmt.Errorf("%s: not a safety TR", tr)
	}
	columns := kisMarketColumns
	unifiedMarket := tr == "H0UNMKO0"
	if isVI {
		columns = kisVIColumns
		if axis == "unified" {
			columns = kisUnifiedVIColumns
		}
	} else if unifiedMarket {
		columns = kisUnifiedMarketColumns
	}
	count, err := strconv.Atoi(countText)
	values := strings.Split(payload, "^")
	// The official KRX B37 single-record example omits EXCH_CLS_CODE.
	if tr == kisMarketTR && count == 1 && len(values) == len(kisMarketColumns)-1 {
		values = append(values, "")
	}
	if err != nil || count < 1 || len(values)%len(columns) != 0 || len(values)/len(columns) != count {
		return nil, fmt.Errorf("%s: invalid safety record shape (%d fields)", tr, len(values))
	}
	var out []kisFrame
	for i := 0; i < count; i++ {
		offset := i * len(columns)
		body := map[string]any{}
		for j, name := range columns {
			body[name] = strings.TrimSpace(values[offset+j])
		}
		if unifiedMarket {
			if flag := values[offset]; flag != "Y" && flag != "N" {
				return nil, fmt.Errorf("%s: invalid TRHT_YN in record %d", tr, i+1)
			}
		} else if !isVI && !validKRCode(toStr(body["MKSC_SHRN_ISCD"])) {
			// VI sheets declare a 9-byte MKSC_SHRN_ISCD (ETP_YN included), so an
			// intact VI record may have no 6-digit code. The record shape is
			// still verified above; handleKISEntryFrame drops only that record.
			return nil, fmt.Errorf("%s: safety record with a missing or invalid stock code (%d fields)", tr, len(values))
		}
		out = append(out, kisFrame{trCd: tr, header: map[string]any{"tr_cd": tr, "field_count": len(values) / count}, body: body})
	}
	return out, nil
}

func kisSafetyPurpose(tr string) string {
	if _, vi, ok := kisSafetyTR(tr); ok {
		if vi {
			return "VI"
		}
		return "장운영"
	}
	return ""
}
