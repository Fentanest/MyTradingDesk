package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LS account-notice TRs (F2-18). Every entry is an account registration:
// tr_type "1" to register, "2" to release, tr_key "" — the official
// reqExample shape (docs/broker-apis/ls-sec-openapi-tr-field-spec.json; SC4
// has no reqExample, its props list the same tr_type 1 and an optional
// tr_key). They are not market data and must never enter tradeTRs: those
// registrations have N17 candle receipts.
//
// Only lsRoleStockFill TRs are published to md:fill:ls, and only those reach
// the core fill runtime. Every other account TR is either an order event that
// is not a fill (accepted/modified/cancelled/rejected/futures response) or a
// futures fill that the core has no ledger for. Their frames confirm their own
// registration and are logged header-only, then dropped here — the body is
// never published, logged or stored. Seam: a future consumer adds its role and
// a publisher here; tr_type "3" for account TRs is deliberately not used.
type lsAccountRole string

const (
	lsRoleStockFill   lsAccountRole = "stock_fill"
	lsRoleOrderEvent  lsAccountRole = "order_event"
	lsRoleFuturesFill lsAccountRole = "futures_fill"
)

// Order is the registration order on the system session: SC1/AS1 first (the
// two TRs production already registered before F2-18), then the rest.
var lsAccountTRTable = []struct {
	TrCd string
	Role lsAccountRole
}{
	{"SC1", lsRoleStockFill},   // 주식주문체결
	{"AS1", lsRoleStockFill},   // 해외주식주문체결(미국)
	{"SC0", lsRoleOrderEvent},  // 주식주문접수
	{"SC2", lsRoleOrderEvent},  // 주식주문정정
	{"SC3", lsRoleOrderEvent},  // 주식주문취소
	{"SC4", lsRoleOrderEvent},  // 주식주문거부
	{"AS0", lsRoleOrderEvent},  // 해외주식주문접수(미국)
	{"AS2", lsRoleOrderEvent},  // 해외주식주문정정(미국)
	{"AS3", lsRoleOrderEvent},  // 해외주식주문취소(미국)
	{"AS4", lsRoleOrderEvent},  // 해외주식주문거부(미국)
	{"O01", lsRoleOrderEvent},  // 선물접수
	{"C01", lsRoleFuturesFill}, // 선물주문체결 — no core futures ledger
	{"H01", lsRoleOrderEvent},  // 선물주문정정취소
	{"TC1", lsRoleOrderEvent},  // 해외선물 주문접수
	{"TC2", lsRoleOrderEvent},  // 해외선물 주문응답
	{"TC3", lsRoleFuturesFill}, // 해외선물 주문체결 — no core futures ledger
}

var lsAccountTROrder, accountTRs, lsPublishedNoticeTRs = func() ([]string, map[string]bool, map[string]bool) {
	order := make([]string, 0, len(lsAccountTRTable))
	account := map[string]bool{}
	published := map[string]bool{}
	for _, entry := range lsAccountTRTable {
		order = append(order, entry.TrCd)
		account[entry.TrCd] = true
		if entry.Role == lsRoleStockFill {
			published[entry.TrCd] = true
		}
	}
	return order, account, published
}()

var kisNoticeTROrder = []string{"H0STCNI0", "H0GSCNI0"}
var kisNoticeTRs = map[string]bool{"H0STCNI0": true, "H0GSCNI0": true}
var noticeTRs = func() map[string]bool {
	all := map[string]bool{}
	for tr := range accountTRs {
		all[tr] = true
	}
	for tr := range kisNoticeTRs {
		all[tr] = true
	}
	return all
}()

func lsRegistrationType(trCd string, subscribe bool) string {
	if accountTRs[trCd] {
		if subscribe {
			return "1"
		}
		return "2"
	}
	if subscribe {
		return "3"
	}
	return "4"
}

const fillStatusTTL = 20 * time.Second
const fillRecentLimit = 1000
const noticeRetryInitial = 30 * time.Second
const noticeRetryMax = 10 * time.Minute

// LS acknowledges an account registration with a body-less frame whose header
// carries tr_type "1" and tr_cd null (production probe 2026-09-26 10:31:55 KST,
// raw headers in testdata/ls-account-ack-probe-20260926.txt: SC1 and
// SC0 each answered within 10 ms with rsp_cd 00000). The ACK names no TR, so
// at most one account registration is outstanding at any time and an ACK
// belongs to that one registration.
//
// Once any account registration on a connection misses its ACK deadline, a
// late anonymous ACK can no longer be told apart from the next TR's ACK. From
// then until reconnect no tr_type "1" ACK (success or failure) is attributed:
// the remaining account TRs are sent without waiting, stay "unconfirmed"
// (ack_ambiguous) and are confirmed only by their own first data frame, and no
// TR is resent on that connection (F218-R1/R2).
const accountACKTimeout = 5 * time.Second

// LS futures account TRs. The account may hold no futures products, and it is
// unverified whether LS rejects or closes the socket for them. If the system
// socket closes within futuresBreakerWindow after such a TR was sent and
// before it was confirmed, the TR is excluded for the rest of the process
// (lsAccountBreaker). MK2 uses the same close window, plus explicit rejection.
// Stock TRs (SC*, AS*) are never excluded.
var lsFuturesAccountTRs = map[string]bool{"O01": true, "C01": true, "H01": true, "TC1": true, "TC2": true, "TC3": true}

const futuresBreakerWindow = 10 * time.Second
const breakerRspCd = "socket_closed"
const breakerRspMsg = "rejected:socket_closed (excluded for this process)"

// futuresSend is the breaker's view of one futures account registration on
// this connection. inFlight is set before the write (claimAccountSlot) and
// cleared with the actual send time once the write completed (noticeSent).
// An in-flight send at close time is always a suspect, whatever its age; a
// completed send is a suspect for futuresBreakerWindow from the real send.
type futuresSend struct {
	claimedAt time.Time
	sentAt    time.Time
	inFlight  bool
}

type accountTRBreaker struct {
	mu       sync.Mutex
	excluded map[string]int64 // tr_cd -> Unix ms when excluded
}

// Per process: survives reconnects and the 07:55 rebuild, not a restart.
var lsAccountBreaker = &accountTRBreaker{excluded: map[string]int64{}}

func (b *accountTRBreaker) isExcluded(trCd string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.excluded[trCd]
	return ok
}

func (b *accountTRBreaker) excludedAt(trCd string) (int64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	at, ok := b.excluded[trCd]
	return at, ok
}

// exclude reports whether trCd was newly excluded. Stock TRs are refused.
func (b *accountTRBreaker) exclude(trCd string, at time.Time) bool {
	if !lsFuturesAccountTRs[trCd] && trCd != usIndexTR {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.excluded[trCd]; ok {
		return false
	}
	b.excluded[trCd] = at.UnixMilli()
	return true
}

func (b *accountTRBreaker) list() []string {
	out := []string{}
	for _, trCd := range lsAccountTROrder {
		if b.isExcluded(trCd) {
			out = append(out, trCd)
		}
	}
	return out
}

// Header-only diagnostics after each account registration send. Account and
// unattributed frames are always logged inside the window; other frames
// (market-data ACKs and ticks on the same socket) are capped.
const noticeDiagWindow = 30 * time.Second
const noticeDiagOtherFrameLimit = 64
const noticeDiagSummaryKeys = 64
const noticeHeaderLogInterval = 10 * time.Second

var noticeLongNumber = regexp.MustCompile(`[0-9]{8,}`)
var noticeLongToken = regexp.MustCompile(`[A-Za-z0-9_-]{24,}`)

type fillNotice struct {
	Provider  string         `json:"provider"`
	TrCd      string         `json:"tr_cd"`
	RecvTS    int64          `json:"recv_ts"`
	Seq       uint64         `json:"seq"`
	SessionID string         `json:"session_id"`
	Body      map[string]any `json:"body"`
}

// fillNoticeSummary is the public, non-secret key-status view. Neither broker
// account fields nor the KIS HTS ID are copied from notice bodies or ACKs.
type fillNoticeSummary struct {
	TRCds        []string                  `json:"tr_cds"`
	RegisteredAt int64                     `json:"registered_at"`
	LastNoticeAt int64                     `json:"last_notice_at"`
	SessionState string                    `json:"session_state"`
	LastRspCd    string                    `json:"last_rsp_cd"`
	LastRspMsg   string                    `json:"last_rsp_msg"`
	LastAckAt    int64                     `json:"last_ack_at"`
	TRStates     map[string]noticeTRStatus `json:"tr_states"`
}

// noticeFrameHeader is the only frame data kept for diagnostics: the safe
// header fields, whether a body existed, and the names (never values) of any
// other header keys. Values are masked by safeNoticeResponse.
type noticeFrameHeader struct {
	TrType     string   `json:"tr_type"`
	TrCd       string   `json:"tr_cd"`
	TrKey      string   `json:"tr_key"`
	RspCd      string   `json:"rsp_cd"`
	RspMsg     string   `json:"rsp_msg"`
	HasBody    bool     `json:"has_body"`
	OtherKeys  []string `json:"other_header_keys,omitempty"`
	ReceivedAt int64    `json:"received_at"`
}

// noticeTRStatus states: pending (not yet acknowledged), registered (ACK
// 00000, or a data frame: frame_confirmed), unavailable (explicit non-success
// rsp_cd; retried with backoff), unconfirmed (no ACK within accountACKTimeout;
// not resent on this connection), closed (session closed).
type noticeTRStatus struct {
	State string `json:"state"`
	// Why the TR is unconfirmed: ack_timeout (its own ACK never came) or
	// ack_ambiguous (sent after another TR timed out; ACKs unattributable).
	UnconfirmedReason string             `json:"unconfirmed_reason,omitempty"`
	Excluded          bool               `json:"excluded,omitempty"`
	RspCd             string             `json:"rsp_cd"`
	RspMsg            string             `json:"rsp_msg"`
	AckAt             int64              `json:"ack_at"`
	SentAt            int64              `json:"sent_at"`
	FrameConfirmed    bool               `json:"frame_confirmed"`
	LastFrameAt       int64              `json:"last_frame_at"`
	LastAckHeader     *noticeFrameHeader `json:"last_ack_header,omitempty"`
}

type noticeRetry struct {
	next  time.Time
	delay time.Duration
}

type noticeDiag struct {
	active       bool
	startedAt    time.Time
	until        time.Time
	frames       int
	otherLogged  int
	otherSkipped int
	counts       map[string]int
	lastSummary  string
}

type noticeLogGate struct {
	lastAt     time.Time
	suppressed int
}

type noticeSession struct {
	mu            sync.Mutex
	provider      string
	state         string
	sessionID     string
	seq           uint64
	registeredAt  int64
	lastNoticeAt  int64
	gapSince      int64
	registrations map[string]bool
	trStates      map[string]noticeTRStatus
	lastRspCd     string
	lastRspMsg    string
	lastAckAt     int64
	retries       map[string]noticeRetry
	// The one LS account registration awaiting its tr_type "1" ACK.
	outstanding         string
	outstandingDeadline time.Time
	// ackAmbiguous: an account ACK deadline passed on this connection, so no
	// later anonymous ACK is attributed until reconnect (F218-R1).
	ackAmbiguous     bool
	ambiguousSince   int64
	futuresSends     map[string]futuresSend
	unattributedACKs int64
	nonFillFrames    int64
	diag             noticeDiag
	logGates         map[string]*noticeLogGate
}

func newNoticeSession(provider string) *noticeSession {
	return &noticeSession{provider: provider, state: "reconnecting", registrations: map[string]bool{}, trStates: map[string]noticeTRStatus{}, retries: map[string]noticeRetry{}, logGates: map[string]*noticeLogGate{}, futuresSends: map[string]futuresSend{}}
}

func (s *Shard) hasNotices() bool { return s != nil && s.notice != nil }

// hasLSAccountNotices reports the LS order-key system session that registers
// account TRs and attributes their tr_cd-less ACKs.
func (s *Shard) hasLSAccountNotices() bool { return s.hasNotices() && s.notice.provider == providerLS }

func newNoticeSessionID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// A session without a distinct identity cannot be replayed safely.
		panic("notice session identity unavailable")
	}
	return hex.EncodeToString(raw[:])
}

func (n *noticeSession) expectedTRs() []string {
	if n.provider == providerKIS {
		return kisNoticeTROrder
	}
	return lsAccountTROrder
}

// activeTRs are the TRs this session actually registers: breaker-excluded
// futures TRs no longer count toward "registered".
func (n *noticeSession) activeTRs() []string {
	if n.provider == providerKIS {
		return kisNoticeTROrder
	}
	active := make([]string, 0, len(lsAccountTROrder))
	for _, trCd := range lsAccountTROrder {
		if !lsAccountBreaker.isExcluded(trCd) {
			active = append(active, trCd)
		}
	}
	return active
}

func (s *Shard) beginNotices(ctx context.Context, at time.Time) {
	id := newNoticeSessionID()
	n := s.notice
	n.mu.Lock()
	n.sessionID = id
	n.seq = 0
	n.state = "reconnecting"
	n.registeredAt = 0
	n.gapSince = at.UnixMilli()
	n.registrations = map[string]bool{}
	n.trStates = map[string]noticeTRStatus{}
	n.lastRspCd, n.lastRspMsg, n.lastAckAt = "", "", 0
	n.retries = map[string]noticeRetry{}
	n.outstanding, n.outstandingDeadline = "", time.Time{}
	n.ackAmbiguous, n.ambiguousSince = false, 0
	n.futuresSends = map[string]futuresSend{}
	n.unattributedACKs, n.nonFillFrames = 0, 0
	n.diag = noticeDiag{}
	n.logGates = map[string]*noticeLogGate{}
	n.mu.Unlock()
	s.writeNoticeStatusReplace(ctx)
}

func (s *Shard) noticeState(ctx context.Context, state string, at time.Time) {
	n := s.notice
	n.mu.Lock()
	if n.state == "registered" || n.gapSince == 0 {
		n.gapSince = at.UnixMilli()
	}
	n.state = state
	n.mu.Unlock()
	s.writeNoticeStatus(ctx)
}

// recomputeLocked derives the session state from the per-TR states. It is not
// used for reconnecting/closed transitions of the socket itself (noticeState).
func (n *noticeSession) recomputeLocked(at time.Time) {
	expected := n.activeTRs()
	if len(n.registrations) > 0 {
		if n.registeredAt == 0 {
			n.registeredAt = at.UnixMilli()
		}
		if len(n.registrations) >= len(expected) {
			n.state = "registered"
		} else {
			n.state = "registered_partial"
		}
		n.gapSince = 0
		return
	}
	n.state = "reconnecting"
	for _, trCd := range expected {
		if n.trStates[trCd].State == "unconfirmed" {
			// Connected and sent, but LS answered nothing: honest, not registered.
			n.state = "unconfirmed"
			break
		}
	}
	if n.gapSince == 0 {
		n.gapSince = at.UnixMilli()
	}
}

func (s *Shard) noticeACK(ctx context.Context, trCd string, ok bool, at time.Time) {
	rspCd := "rejected"
	if ok {
		rspCd = registerOK
	}
	s.noticeACKResponse(ctx, trCd, rspCd, "", at)
}

// noticeACKResponse applies an ACK that is already attributed to trCd: KIS
// ACKs name their TR, LS account ACKs are attributed by noticeAccountACK.
// Notice ACKs are the only source of retry state. A retry never touches the
// market-data subscription set and is written by the existing paced writer.
func (s *Shard) noticeACKResponse(ctx context.Context, trCd, rspCd, rspMsg string, at time.Time) {
	s.noticeACKResponseWithHeader(ctx, trCd, rspCd, rspMsg, nil, at)
}

func (s *Shard) noticeACKResponseWithHeader(ctx context.Context, trCd, rspCd, rspMsg string, header *noticeFrameHeader, at time.Time) {
	n := s.notice
	ok := rspCd == registerOK
	rspCd = s.safeNoticeResponse(rspCd)
	rspMsg = s.safeNoticeResponse(rspMsg)
	n.mu.Lock()
	n.lastRspCd, n.lastRspMsg, n.lastAckAt = rspCd, rspMsg, at.UnixMilli()
	if n.outstanding == trCd {
		n.outstanding, n.outstandingDeadline = "", time.Time{}
	}
	status := n.trStates[trCd]
	status.RspCd, status.RspMsg, status.AckAt = rspCd, rspMsg, at.UnixMilli()
	status.UnconfirmedReason = ""
	if header != nil {
		status.LastAckHeader = header
	}
	if ok {
		n.registrations[trCd] = true
		status.State = "registered"
		delete(n.retries, trCd)
	} else {
		delete(n.registrations, trCd)
		status.State = "unavailable"
		status.FrameConfirmed = false
		if n.provider == providerLS && accountTRs[trCd] {
			retry := n.retries[trCd]
			if retry.delay == 0 {
				retry.delay = noticeRetryInitial
			}
			retry.next = at.Add(retry.delay)
			n.retries[trCd] = retry
		}
	}
	n.trStates[trCd] = status
	n.recomputeLocked(at)
	n.mu.Unlock()
	s.writeNoticeStatus(ctx)
	if ok {
		if n.provider == providerLS {
			log.Printf("notice registration acknowledged provider=%s shard=%d tr_cd=%s rsp_cd=%s", n.provider, s.id, trCd, rspCd)
		}
	} else {
		// Never include tr_key, account number, approval key or access token.
		log.Printf("notice registration rejected provider=%s shard=%d tr_cd=%s rsp_cd=%s rsp_msg=%q", n.provider, s.id, trCd, rspCd, rspMsg)
	}
	// Frees the account slot for the next serialized registration.
	s.wakeRegistrations()
}

// noticeAccountACK attributes one LS tr_type "1" ACK to the single
// outstanding account registration. The header tr_cd is null in production
// and is never used to pick the TR. A named tr_cd that disagrees with the
// outstanding TR, and any ACK with nothing outstanding, is logged and ignored.
func (s *Shard) noticeAccountACK(ctx context.Context, header map[string]any, at time.Time) {
	safe := s.safeFrameHeader(header, false, at)
	n := s.notice
	n.mu.Lock()
	trCd := n.outstanding
	reason := ""
	switch {
	case n.ackAmbiguous:
		// After a timeout on this connection, success and failure alike are
		// unattributable: a late ACK of the timed-out TR looks identical.
		reason = "ambiguous_after_timeout"
	case trCd == "":
		reason = "nothing_outstanding"
	case safe.TrCd != "" && safe.TrCd != trCd:
		reason = "tr_cd_mismatch"
	}
	if reason != "" {
		n.unattributedACKs++
		count := n.unattributedACKs
		n.mu.Unlock()
		log.Printf("notice account ACK ignored provider=ls shard=%d reason=%s outstanding=%q tr_type=%q tr_cd=%q rsp_cd=%q rsp_msg=%q count=%d",
			s.id, reason, trCd, safe.TrType, safe.TrCd, safe.RspCd, safe.RspMsg, count)
		s.writeNoticeStatus(ctx)
		return
	}
	n.mu.Unlock()
	s.noticeACKResponseWithHeader(ctx, trCd, strings.TrimSpace(toStr(header["rsp_cd"])), strings.TrimSpace(toStr(header["rsp_msg"])), &safe, at)
}

// noticeAccountFrame handles an LS account-TR data frame. The frame itself
// proves the registration (frame_confirmed). Only stock fill TRs are published;
// every other account TR stops here with its body unread.
func (s *Shard) noticeAccountFrame(ctx context.Context, trCd string, body map[string]any, at time.Time) {
	n := s.notice
	n.mu.Lock()
	status := n.trStates[trCd]
	status.LastFrameAt = at.UnixMilli()
	confirmed := false
	if !n.registrations[trCd] {
		n.registrations[trCd] = true
		status.State = "registered"
		status.UnconfirmedReason = ""
		status.FrameConfirmed = true
		delete(n.retries, trCd)
		// The account slot stays reserved: only its ACK or its deadline frees
		// it, so a late ACK can never be attributed to the next registration.
		confirmed = true
	}
	n.trStates[trCd] = status
	n.recomputeLocked(at)
	publish := lsPublishedNoticeTRs[trCd]
	if !publish {
		n.nonFillFrames++
	}
	n.mu.Unlock()
	if confirmed {
		log.Printf("notice registration frame-confirmed provider=ls shard=%d tr_cd=%s (first data frame without an attributed ACK)", s.id, trCd)
	}
	if publish {
		s.publishNotice(ctx, trCd, body, at)
		return
	}
	s.writeNoticeStatus(ctx)
}

func (s *Shard) safeNoticeResponse(msg string) string {
	msg = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || r < 32 {
			return ' '
		}
		return r
	}, msg)
	secrets := []string{s.token}
	if s.kis != nil {
		secrets = append(secrets, s.kis.approval, s.kis.htsID)
	}
	for _, secret := range secrets {
		if secret != "" {
			msg = strings.ReplaceAll(msg, secret, "[redacted]")
		}
	}
	msg = noticeLongNumber.ReplaceAllString(msg, "[redacted]")
	msg = noticeLongToken.ReplaceAllString(msg, "[redacted]")
	if runes := []rune(msg); len(runes) > 256 {
		msg = string(runes[:256])
	}
	return msg
}

var noticeSafeHeaderKeys = map[string]bool{"tr_type": true, "tr_cd": true, "tr_key": true, "rsp_cd": true, "rsp_msg": true}

// safeFrameHeader copies only the safe header fields. Other header keys are
// kept by name so an unexpected LS field is visible without its value.
func (s *Shard) safeFrameHeader(header map[string]any, hasBody bool, at time.Time) noticeFrameHeader {
	out := noticeFrameHeader{
		TrType:     s.safeNoticeResponse(strings.TrimSpace(toStr(header["tr_type"]))),
		TrCd:       s.safeNoticeResponse(strings.TrimSpace(toStr(header["tr_cd"]))),
		TrKey:      s.safeNoticeResponse(strings.TrimSpace(toStr(header["tr_key"]))),
		RspCd:      s.safeNoticeResponse(strings.TrimSpace(toStr(header["rsp_cd"]))),
		RspMsg:     s.safeNoticeResponse(strings.TrimSpace(toStr(header["rsp_msg"]))),
		HasBody:    hasBody,
		ReceivedAt: at.UnixMilli(),
	}
	for key := range header {
		if !noticeSafeHeaderKeys[key] {
			out.OtherKeys = append(out.OtherKeys, s.safeNoticeResponse(key))
		}
	}
	sort.Strings(out.OtherKeys)
	return out
}

// lsKnownFrameTR is a TR this feed registers on LS sockets. A body-less frame
// with an empty or unknown tr_cd is "unattributed" for diagnostics.
func lsKnownFrameTR(trCd string) bool {
	return accountTRs[trCd] || tradeTRs[trCd] || quoteTRs[trCd] || viTRs[trCd] || investorTRs[trCd] ||
		trCd == marketStatusTR || trCd == indexObservationTR || auctionIndicationTRs[trCd]
}

// observeNoticeFrame writes header-only diagnostics for the LS order-key
// system session: inside the window after an account registration send every
// account/unattributed frame and a capped number of other frames; afterwards
// every account-TR or unattributed frame, rate-limited per category.
func (s *Shard) observeNoticeFrame(trCd string, header map[string]any, hasBody bool, at time.Time) {
	account := accountTRs[trCd] || strings.TrimSpace(toStr(header["tr_type"])) == "1" || strings.TrimSpace(toStr(header["tr_type"])) == "2"
	unattributed := !hasBody && !lsKnownFrameTR(trCd)
	n := s.notice
	n.mu.Lock()
	inWindow := n.diag.active && !at.After(n.diag.until)
	logIt := false
	suppressed := 0
	if inWindow {
		n.diag.frames++
		kind := "data"
		if !hasBody {
			kind = "ack:" + strings.TrimSpace(toStr(header["tr_type"])) + ":" + strings.TrimSpace(toStr(header["rsp_cd"]))
		}
		key := trCd + "|" + kind
		if trCd == "" {
			key = "(null)|" + kind
		}
		if _, seen := n.diag.counts[key]; seen || len(n.diag.counts) < noticeDiagSummaryKeys {
			n.diag.counts[key]++
		}
		if account || unattributed {
			logIt = true
		} else if n.diag.otherLogged < noticeDiagOtherFrameLimit {
			n.diag.otherLogged++
			logIt = true
		} else {
			n.diag.otherSkipped++
		}
	} else if account || unattributed {
		category := trCd
		if unattributed || category == "" {
			category = "(unattributed)"
		}
		gate := n.logGates[category]
		if gate == nil {
			gate = &noticeLogGate{}
			n.logGates[category] = gate
		}
		if gate.lastAt.IsZero() || at.Sub(gate.lastAt) >= noticeHeaderLogInterval {
			logIt, suppressed = true, gate.suppressed
			gate.lastAt, gate.suppressed = at, 0
		} else {
			gate.suppressed++
		}
	}
	n.mu.Unlock()
	if !logIt {
		return
	}
	safe := s.safeFrameHeader(header, hasBody, at)
	phase := "window"
	if !inWindow {
		phase = "steady"
	}
	log.Printf("notice frame header provider=ls shard=%d phase=%s tr_type=%q tr_cd=%q tr_key=%q rsp_cd=%q rsp_msg=%q has_body=%t other_header_keys=%q suppressed=%d",
		s.id, phase, safe.TrType, safe.TrCd, safe.TrKey, safe.RspCd, safe.RspMsg, safe.HasBody, safe.OtherKeys, suppressed)
}

// claimAccountSlot reserves the single outstanding account registration.
// It must be called before the frame is written so that an ACK can never
// arrive with nothing outstanding for our own send. Once ACKs are ambiguous
// on this connection nothing is reserved: no ACK will be attributed anyway.
//
// The TR's state for this send is set here, before the write, so that an ACK
// processed by the reader before noticeSent can never be overwritten: every
// send, including a retry after an explicit rejection, is pending until its
// own ACK (F218-R2), or unconfirmed/ack_ambiguous once ACKs are ambiguous.
func (s *Shard) claimAccountSlot(ctx context.Context, trCd string, at time.Time) bool {
	s.sweepNoticeDeadlines(ctx, at)
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.ackAmbiguous && n.outstanding != "" {
		return false
	}
	status := n.trStates[trCd]
	if status.State != "registered" {
		if n.ackAmbiguous {
			status.State, status.UnconfirmedReason = "unconfirmed", "ack_ambiguous"
		} else {
			status.State, status.UnconfirmedReason = "pending", ""
		}
	}
	n.trStates[trCd] = status
	if !n.ackAmbiguous {
		n.outstanding = trCd
		n.outstandingDeadline = at.Add(accountACKTimeout)
	}
	if lsFuturesAccountTRs[trCd] {
		// In-flight marker for the futures breaker, recorded before the write
		// under the lock noticeSocketClosed reads (F218B-R1): the reader may
		// end the connection and run the breaker before noticeSent ever runs.
		// It never expires while in flight: the pacer and the write may take
		// any time (F218C-R1). Conservative: a send that the closed socket
		// never carried also counts.
		n.futuresSends[trCd] = futuresSend{claimedAt: at, inFlight: true}
	}
	n.recomputeLocked(at)
	return true
}

func (s *Shard) accountSlotFree(ctx context.Context, at time.Time) bool {
	s.sweepNoticeDeadlines(ctx, at)
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.ackAmbiguous || n.outstanding == ""
}

// noticeSent records the actual send time of an LS account registration: its
// ACK deadline and the header-only diagnostics window start here. The state
// for this send was set by claimAccountSlot before the write; an ACK that the
// reader already applied is kept. The previous response stays in
// rsp_cd/rsp_msg/ack_at as the last ACK received.
func (s *Shard) noticeSent(trCd string, at time.Time) {
	if !s.hasLSAccountNotices() || !accountTRs[trCd] {
		return
	}
	n := s.notice
	n.mu.Lock()
	status := n.trStates[trCd]
	status.SentAt = at.UnixMilli()
	ambiguous := n.ackAmbiguous
	n.trStates[trCd] = status
	if n.outstanding == trCd {
		n.outstandingDeadline = at.Add(accountACKTimeout)
	}
	// The write completed: the breaker window runs from the real send time.
	// Only a marker claimed on this connection is updated (a late call from a
	// previous connection's writer finds none after beginNotices).
	if send, ok := n.futuresSends[trCd]; ok && send.inFlight {
		send.inFlight, send.sentAt = false, at
		n.futuresSends[trCd] = send
	}
	if !n.diag.active {
		n.diag = noticeDiag{active: true, startedAt: at, counts: map[string]int{}, lastSummary: n.diag.lastSummary}
	}
	n.diag.until = at.Add(noticeDiagWindow)
	n.recomputeLocked(at)
	n.mu.Unlock()
	if ambiguous {
		log.Printf("notice registration sent provider=ls shard=%d tr_cd=%s tr_type=1 (ACKs ambiguous on this connection: unconfirmed until its own data frame)", s.id, trCd)
	} else {
		log.Printf("notice registration sent provider=ls shard=%d tr_cd=%s tr_type=1 (awaiting tr_type 1 ACK; header-only diagnostics for %s)", s.id, trCd, noticeDiagWindow)
	}
	s.writeNoticeStatus(context.Background())
}

// sweepNoticeDeadlines turns a missing ACK into "unconfirmed" and makes every
// later anonymous ACK on this connection unattributable: the timed-out TR, any
// pending retry schedule and the remaining account TRs are never resent here.
// It also closes an expired diagnostics window with a summary.
func (s *Shard) sweepNoticeDeadlines(ctx context.Context, at time.Time) {
	if !s.hasLSAccountNotices() {
		return
	}
	n := s.notice
	n.mu.Lock()
	timedOut := ""
	var cancelled []string
	if n.outstanding != "" && !n.outstandingDeadline.IsZero() && !at.Before(n.outstandingDeadline) {
		timedOut = n.outstanding
		status := n.trStates[timedOut]
		// A TR already confirmed by its data frame is never demoted.
		if status.State != "registered" {
			status.State, status.UnconfirmedReason = "unconfirmed", "ack_timeout"
		}
		n.trStates[timedOut] = status
		n.outstanding, n.outstandingDeadline = "", time.Time{}
		n.ackAmbiguous, n.ambiguousSince = true, at.UnixMilli()
		for trCd := range n.retries {
			cancelled = append(cancelled, trCd)
		}
		sort.Strings(cancelled)
		n.retries = map[string]noticeRetry{}
		n.recomputeLocked(at)
	}
	summary := ""
	if n.diag.active && at.After(n.diag.until) {
		summary = n.diagSummaryLocked(at)
		n.diag.active = false
		n.diag.lastSummary = summary
	}
	n.mu.Unlock()
	if timedOut != "" {
		log.Printf("notice registration unconfirmed provider=ls shard=%d tr_cd=%s (no tr_type 1 ACK within %s; not resent on this connection; a data frame will confirm it). Account ACK attribution disabled until reconnect; cancelled retries=%v",
			s.id, timedOut, accountACKTimeout, cancelled)
		s.wakeRegistrations()
	}
	if summary != "" {
		log.Printf("notice frame header summary provider=ls shard=%d %s", s.id, summary)
	}
	if timedOut != "" || summary != "" {
		s.writeNoticeStatus(ctx)
	}
}

// noticeSocketClosed runs when the system socket ends without our own
// cancellation. A futures account TR that is still in flight (claimed, write
// not completed), or whose write completed within futuresBreakerWindow, and
// that is not confirmed, is excluded for the rest of the process (logged once).
// It reads the markers under the same lock that claim and noticeSent write.
func (s *Shard) noticeSocketClosed(ctx context.Context, at time.Time) {
	if !s.hasLSAccountNotices() {
		return
	}
	n := s.notice
	n.mu.Lock()
	var suspects []string
	for trCd, send := range n.futuresSends {
		if n.registrations[trCd] {
			continue
		}
		if send.inFlight || at.Sub(send.sentAt) <= futuresBreakerWindow {
			suspects = append(suspects, trCd)
		}
	}
	n.mu.Unlock()
	sort.Strings(suspects)
	tripped := false
	for _, trCd := range suspects {
		if lsAccountBreaker.exclude(trCd, at) {
			tripped = true
			kind := "futures account"
			if trCd == usIndexTR {
				kind = "index"
			}
			log.Printf("TERMINAL WARNING: LS %s TR %s excluded for this process: system socket closed within %s of its registration before confirmation (rejected:socket_closed)", kind, trCd, futuresBreakerWindow)
		}
	}
	if tripped {
		s.writeNoticeStatus(ctx)
	}
}

func (n *noticeSession) diagSummaryLocked(at time.Time) string {
	summary := map[string]any{
		"started_at": n.diag.startedAt.UnixMilli(), "ended_at": at.UnixMilli(),
		"frames": n.diag.frames, "other_logged": n.diag.otherLogged, "other_skipped": n.diag.otherSkipped,
		"counts": n.diag.counts, "unattributed_account_acks": n.unattributedACKs,
	}
	raw, _ := json.Marshal(summary)
	return string(raw)
}

// Called only by the registration writer. Advancing here prevents an unrelated
// registerWake from sending the same retry more than once before its next turn.
// Only an explicit rejection schedules a retry; a missing ACK never does, and
// the first missed ACK on a connection cancels every retry (sweep).
func (s *Shard) claimNoticeRetry(ctx context.Context, trCd string, at time.Time) bool {
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	retry, ok := n.retries[trCd]
	if !ok || at.Before(retry.next) {
		return false
	}
	retry.delay *= 2
	if retry.delay > noticeRetryMax {
		retry.delay = noticeRetryMax
	}
	retry.next = at.Add(retry.delay)
	n.retries[trCd] = retry
	return true
}

func (s *Shard) noticeRetryDue(trCd string, at time.Time) bool {
	if !s.hasNotices() {
		return false
	}
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	retry, ok := n.retries[trCd]
	return ok && !at.Before(retry.next)
}

func (s *Shard) nextNoticeRetry(at time.Time) (time.Duration, bool) {
	if !s.hasNotices() {
		return 0, false
	}
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	var wait time.Duration
	found := false
	for _, retry := range n.retries {
		d := retry.next.Sub(at)
		if d < 0 {
			d = 0
		}
		if !found || d < wait {
			wait, found = d, true
		}
	}
	return wait, found
}

// nextNoticeWake is the writer's next timed wake: a rejection retry, the
// outstanding ACK deadline, the quarantine end, or the diagnostics window end.
func (s *Shard) nextNoticeWake(at time.Time) (time.Duration, bool) {
	wait, found := s.nextNoticeRetry(at)
	if !s.hasLSAccountNotices() {
		return wait, found
	}
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	consider := func(t time.Time) {
		if t.IsZero() {
			return
		}
		d := t.Sub(at)
		if d < 0 {
			d = 0
		}
		if !found || d < wait {
			wait, found = d, true
		}
	}
	consider(n.outstandingDeadline)
	if n.diag.active {
		consider(n.diag.until.Add(time.Millisecond))
	}
	return wait, found
}

func (n *noticeSession) registeredListLocked() []string {
	registered := make([]string, 0, len(n.registrations))
	for _, trCd := range n.expectedTRs() {
		if n.registrations[trCd] {
			registered = append(registered, trCd)
		}
	}
	return registered
}

func boolField(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func (n *noticeSession) fieldsLocked() map[string]string {
	registrations, _ := json.Marshal(n.registeredListLocked())
	states := n.trStatesLocked()
	statesJSON, _ := json.Marshal(states)
	fields := map[string]string{
		"session_state":      n.state,
		"registered_at":      strconv.FormatInt(n.registeredAt, 10),
		"last_notice_at":     strconv.FormatInt(n.lastNoticeAt, 10),
		"gap_since":          strconv.FormatInt(n.gapSince, 10),
		"session_id":         n.sessionID,
		"registrations":      string(registrations),
		"last_rsp_cd":        n.lastRspCd,
		"last_rsp_msg":       n.lastRspMsg,
		"last_ack_at":        strconv.FormatInt(n.lastAckAt, 10),
		"tr_states":          string(statesJSON),
		"account_ack_mode":   "",
		"outstanding_tr":     "",
		"unattributed_acks":  "0",
		"non_fill_frames":    "0",
		"frame_diag_summary": "",
		"ack_attribution":    "",
		"ambiguous_since":    "0",
		"breaker_excluded":   "[]",
	}
	if n.provider == providerLS {
		fields["account_ack_mode"] = "serialized_tr_type_1"
		fields["ack_attribution"] = "serialized"
		if n.ackAmbiguous {
			fields["ack_attribution"] = "ambiguous_after_timeout"
		}
		fields["ambiguous_since"] = strconv.FormatInt(n.ambiguousSince, 10)
		excluded, _ := json.Marshal(lsAccountBreaker.list())
		fields["breaker_excluded"] = string(excluded)
		fields["outstanding_tr"] = n.outstanding
		fields["unattributed_acks"] = strconv.FormatInt(n.unattributedACKs, 10)
		fields["non_fill_frames"] = strconv.FormatInt(n.nonFillFrames, 10)
		fields["frame_diag_summary"] = n.diag.lastSummary
	}
	for trCd, status := range states {
		prefix := strings.ToLower(trCd)
		fields[prefix+"_state"] = status.State
		fields[prefix+"_unconfirmed_reason"] = status.UnconfirmedReason
		fields[prefix+"_excluded"] = boolField(status.Excluded)
		fields[prefix+"_rsp_cd"] = status.RspCd
		fields[prefix+"_rsp_msg"] = status.RspMsg
		fields[prefix+"_ack_at"] = strconv.FormatInt(status.AckAt, 10)
		fields[prefix+"_sent_at"] = strconv.FormatInt(status.SentAt, 10)
		fields[prefix+"_frame_confirmed"] = boolField(status.FrameConfirmed)
		fields[prefix+"_last_frame_at"] = strconv.FormatInt(status.LastFrameAt, 10)
		fields[prefix+"_last_ack_header"] = ""
		if status.LastAckHeader != nil {
			raw, _ := json.Marshal(status.LastAckHeader)
			fields[prefix+"_last_ack_header"] = string(raw)
		}
	}
	return fields
}

func (n *noticeSession) trStatesLocked() map[string]noticeTRStatus {
	expected := n.expectedTRs()
	states := make(map[string]noticeTRStatus, len(expected))
	for _, trCd := range expected {
		status, ok := n.trStates[trCd]
		if !ok || status.State == "" {
			status.State = "pending"
		}
		if n.state == "closed" {
			status.State = "closed"
		}
		if n.provider == providerLS {
			if at, excluded := lsAccountBreaker.excludedAt(trCd); excluded {
				status.State, status.Excluded = "unavailable", true
				status.RspCd, status.RspMsg, status.AckAt = breakerRspCd, breakerRspMsg, at
			}
		}
		states[trCd] = status
	}
	return states
}

func (s *Shard) noticeStatus() map[string]string {
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.fieldsLocked()
}

func (s *Shard) fillNoticeSummary() *fillNoticeSummary {
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	return &fillNoticeSummary{TRCds: n.registeredListLocked(), RegisteredAt: n.registeredAt,
		LastNoticeAt: n.lastNoticeAt, SessionState: n.state,
		LastRspCd: n.lastRspCd, LastRspMsg: n.lastRspMsg, LastAckAt: n.lastAckAt,
		TRStates: n.trStatesLocked()}
}

func (s *Shard) writeNoticeStatus(ctx context.Context) {
	s.writeNoticeStatusWithMode(ctx, false)
}

func (s *Shard) writeNoticeStatusReplace(ctx context.Context) {
	s.writeNoticeStatusWithMode(ctx, true)
}

func (s *Shard) writeNoticeStatusWithMode(ctx context.Context, replace bool) {
	if s.bus == nil {
		return
	}
	// Keep the snapshot and Redis write in one order across ACKs, notices and
	// the five-second ticker. An older ticker snapshot must not regress status.
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	fields := n.fieldsLocked()
	if fields["session_id"] == "" {
		return
	}
	if err := s.bus.SetFillStatus(ctx, s.notice.provider, fields, replace); err != nil {
		s.publishErrs.Add(1)
	}
}

func (s *Shard) publishNotice(ctx context.Context, trCd string, body map[string]any, at time.Time) {
	n := s.notice
	n.mu.Lock()
	n.seq++
	event := fillNotice{Provider: n.provider, TrCd: trCd, RecvTS: at.UnixMilli(), Seq: n.seq,
		SessionID: n.sessionID, Body: body}
	n.lastNoticeAt = at.UnixMilli()
	n.mu.Unlock()
	if s.bus == nil {
		return
	}
	if err := s.bus.PublishFillNotice(ctx, event); err != nil {
		s.publishErrs.Add(1)
	}
	s.writeNoticeStatus(ctx)
}
