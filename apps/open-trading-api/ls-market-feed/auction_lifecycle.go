package main

// N13-R6: LS has no subscription generation or trading date in auction frames.
// The internal activation ID proves our current owner, not a provider generation.
import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/kst"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

const auctionSlots = 5
const auctionFutureSkew = 2 * time.Second
const auctionMaxDelay = 10 * time.Second
const auctionNoFrameTimeout = 15 * time.Second
const auctionTTL = marketdata.AuctionTTL

var auctionBootID = newProcessBootID()
var auctionActivationSequence atomic.Uint64

type auctionWindow struct {
	Phase string    `json:"phase"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

func auctionCurrentWindow(session SessionState, venue string, now time.Time) (auctionWindow, bool) {
	if session.CalendarState != "KnownOpen" || session.MarketTradingDate != kst.DateYYYYMMDD(now) {
		return auctionWindow{}, false
	}
	for _, w := range session.AuctionWindows[venue] {
		if (w.Phase == KrxOpeningAuction || w.Phase == KrxClosingAuction) && !now.Before(w.Start) && now.Before(w.End) {
			if session.KrxPhase != w.Phase {
				return auctionWindow{}, false
			}
			return w, true
		}
	}
	return auctionWindow{}, false
}

type auctionActivation struct {
	Ready    bool
	Revision uint64
	// StateRevision is the revision of the memory state last adopted. A frame
	// proposal adopts only if nothing newer was adopted while its write ran.
	StateRevision                uint64
	Ambiguous                    bool
	Confirmed                    bool
	ID                           string
	Sub                          Sub
	Generation                   uint64
	SentAt, Boundary, LastSource time.Time
	Window                       auctionWindow
	Fields                       map[string]string
}
type auctionACKCount struct{ Accepted, Errors uint64 }
type auctionRetry struct {
	Failures uint
	At       time.Time
	Seq      uint64 // bumps on every error ACK; a late frame never clears a newer retry
}
type auctionStore interface {
	startAuction(context.Context, map[string]string) error
	writeAuction(context.Context, map[string]string) error
	renewAuction(context.Context, map[string]string) error
	retireAuction(context.Context, map[string]string, string) error
}

func (s *Shard) auctionStore() auctionStore {
	if s.auction.store != nil {
		return s.auction.store
	}
	if s.bus != nil {
		return s.bus
	}
	return nil
}

// Snapshot under mu; Lua rejects an older revision even if its I/O finishes last.
// The caller has already adopted v.Fields in memory.
func (v *auctionActivation) snapshot() map[string]string {
	v.Revision++
	v.StateRevision = v.Revision
	v.Fields["lifecycle_revision"] = strconv.FormatUint(v.Revision, 10)
	return maps.Clone(v.Fields)
}

// propose stamps a candidate state under mu without adopting it. The frame
// path adopts it only after its lock-outside write succeeds (OS-2).
func (v *auctionActivation) propose(fields map[string]string) (map[string]string, uint64) {
	v.Revision++
	fields["lifecycle_revision"] = strconv.FormatUint(v.Revision, 10)
	return maps.Clone(fields), v.Revision
}

type auctionLifecycle struct {
	store   auctionStore
	sending chan struct{}

	receive   uint64
	rejected  map[string]uint64
	mu        sync.Mutex
	enabled   bool
	selected  []Sub
	sequence  uint64
	active    map[Sub]*auctionActivation
	seen      map[Sub]uint64
	acks      map[string]auctionACKCount // shard is implicit in this shard-owned object; no symbol attribution
	suspended map[Sub]time.Time
	retry     map[string]auctionRetry
	retrySeq  uint64
}

func auctionPlanningBudget(enabled bool) int {
	if enabled {
		return lsSessionSubscriptionBudget - auctionSlots
	}
	return lsSessionSubscriptionBudget
}

func loadAuctionDemand(path string, now time.Time) map[string]time.Time {
	var file struct {
		Version int                  `json:"schema_version"`
		Entries map[string]time.Time `json:"entries"`
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &file) != nil || file.Version != 1 {
		return nil
	}
	out := map[string]time.Time{}
	for key, until := range file.Entries {
		if until.After(now) {
			out[key] = until
		}
	}
	return out
}

// auctionInputs narrows the gateway's desk expected-execution demand to what a
// KIS domestic quote session can carry: kr:<code>|krx or |unified entries that
// are unexpired and inside that venue's current call-auction window. NXT is
// excluded (no verified product window) and so is every entry outside its
// window. Because the demand signature carries only these identities, a window
// ending or a TTL expiry drops the key and releases the KIS book immediately.
func auctionInputs(session SessionState, demand map[string]time.Time, now time.Time) map[string]time.Time {
	var out map[string]time.Time
	for key, until := range demand {
		if !until.After(now) {
			continue
		}
		code, venue, ok := strings.Cut(key, "|")
		if !ok || !strings.HasPrefix(code, "kr:") || (venue != "krx" && venue != "unified") {
			continue
		}
		if _, open := auctionCurrentWindow(session, venue, now); !open {
			continue
		}
		if out == nil {
			out = map[string]time.Time{}
		}
		out[key] = until
	}
	return out
}

// selectAuctionDemand orders the filtered desk auction demand for the KIS
// planner: latest expiry first, ties by entry key, capped at auctionSlots.
func selectAuctionDemand(demand map[string]time.Time) []string {
	keys := make([]string, 0, len(demand))
	for key := range demand {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if demand[keys[i]].Equal(demand[keys[j]]) {
			return keys[i] < keys[j]
		}
		return demand[keys[i]].After(demand[keys[j]])
	})
	if len(keys) > auctionSlots {
		keys = keys[:auctionSlots]
	}
	return keys
}

func (s *Shard) pickAuctionSubscriptions(demand map[string]time.Time) []Sub {
	if !s.auction.enabled || s.isKIS() {
		return nil
	}
	type candidate struct {
		sub   Sub
		until time.Time
	}
	var choices []candidate
	for _, sym := range s.symbolSnapshot() {
		if isOverseasSymbol(sym) {
			continue
		}
		for _, venue := range []string{"krx", "unified"} { // NYS remains unverified; never send it.
			if until, ok := demand["kr:"+sym.Shcode+"|"+venue]; ok {
				if sub, ok := auctionIndicationSubscriptionFor(sym, venue); ok {
					choices = append(choices, candidate{sub, until})
				}
			}
		}
	}
	sort.Slice(choices, func(i, j int) bool {
		if choices[i].until.Equal(choices[j].until) {
			return choices[i].sub.TrCd+choices[i].sub.TrKey < choices[j].sub.TrCd+choices[j].sub.TrKey
		}
		return choices[i].until.After(choices[j].until)
	})
	out := []Sub{}
	for _, c := range choices {
		if len(out) == auctionSlots {
			break
		}
		out = append(out, c.sub)
	}
	return out
}
func (s *Shard) setAuctionDemand(demand map[string]time.Time) {
	next := s.pickAuctionSubscriptions(demand)
	s.auction.mu.Lock()
	s.auction.selected = next
	s.auction.mu.Unlock()
	s.wakeRegistrations()
}
func (s *Shard) auctionSubscriptions() []Sub {
	if !s.auction.enabled || s.isKIS() {
		return nil
	}
	s.auction.mu.Lock()
	defer s.auction.mu.Unlock()
	out := []Sub{}
	out = append(out, s.auction.selected...)
	return out
}
func auctionCode(sub Sub) string {
	key := strings.TrimSpace(sub.TrKey)
	if sub.TrCd == auctionUnifiedTr || sub.TrCd == auctionNXTTr {
		if len(key) == 7 {
			return key[1:]
		}
		return ""
	}
	return key
}
func (s *Shard) auctionBoot() string {
	if s.bus != nil && s.bus.observations != nil {
		return s.bus.observations.bootID
	}
	return auctionBootID
}
func (s *Shard) auctionSession() SessionState {
	if s.domesticSession != nil {
		return s.domesticSession()
	}
	return SessionState{CalendarState: "Unknown"}
}
func (s *Shard) auctionRetryAt(sub Sub) time.Time {
	s.auction.mu.Lock()
	defer s.auction.mu.Unlock()
	return s.auction.retry[sub.TrCd].At
}
func (s *Shard) beginAuction(ctx context.Context, sub Sub, generation uint64, sentAt time.Time) error {
	a := &s.auction
	a.mu.Lock()
	v := s.beginAuctionLocked(sub, generation, sentAt)
	fields := v.snapshot()
	a.mu.Unlock()
	var err error
	if store := s.auctionStore(); store != nil {
		err = store.startAuction(ctx, fields)
	}
	a.mu.Lock()
	v.Ready = err == nil
	if err != nil && a.active[sub] == v {
		delete(a.active, sub)
	}
	a.mu.Unlock()
	return err
}

// Only the auction receiver waits for the in-flight send/activation. Selection,
// SC1/AS1 registration decisions and counters never wait with the state lock held.
func (s *Shard) sendAuctionRegistration(ctx context.Context, sub Sub, generation uint64, send func() error) error {
	a := &s.auction
	a.mu.Lock()
	done := make(chan struct{})
	a.sending = done
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.sending = nil; close(done); a.mu.Unlock() }()
	if err := send(); err != nil {
		return err
	}
	return s.beginAuction(ctx, sub, generation, time.Now())
}

// Returns with mu held. Waiting is cancellable and never holds mu across I/O.
func (a *auctionLifecycle) lockReceiver(ctx context.Context) bool {
	for {
		a.mu.Lock()
		done := a.sending
		if done == nil {
			return true
		}
		a.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return false
		}
	}
}

func (s *Shard) beginAuctionLocked(sub Sub, generation uint64, sentAt time.Time) *auctionActivation {
	a := &s.auction
	if a.active == nil {
		a.active = map[Sub]*auctionActivation{}
	}
	if a.seen == nil {
		a.seen = map[Sub]uint64{}
	}
	delete(a.suspended, sub)
	a.sequence = auctionActivationSequence.Add(1)
	v := &auctionActivation{ID: fmt.Sprintf("%s:%d:%d:%d", s.auctionBoot(), s.id, generation, a.sequence), Sub: sub, Generation: generation, SentAt: sentAt}
	if old, ok := a.seen[sub]; ok && old == generation {
		v.Boundary = sentAt.Add(auctionFutureSkew).Truncate(time.Second)
		if v.Boundary.Before(sentAt.Add(auctionFutureSkew)) {
			v.Boundary = v.Boundary.Add(time.Second)
		}
	}
	a.seen[sub] = generation
	v.Fields = map[string]string{"schema_version": "1", "symbol": auctionCode(sub), "venue": auctionVenue(sub.TrCd), "activation_id": v.ID, "state": "pending", "trading_date": kstTradeDate(sentAt)}
	if w, ok := auctionCurrentWindow(s.auctionSession(), auctionVenue(sub.TrCd), sentAt); ok {
		v.Window = w
	}
	a.active[sub] = v
	return v
}
func (s *Shard) retireAuction(ctx context.Context, sub Sub, reason string) {
	a := &s.auction
	a.mu.Lock()
	var fields map[string]string
	if v := a.active[sub]; v != nil {
		fields = v.snapshot()
		delete(a.active, sub)
	}
	a.mu.Unlock()
	if store := s.auctionStore(); store != nil && fields != nil {
		_ = store.retireAuction(ctx, fields, reason)
	}
}
func (s *Shard) endAuctions(ctx context.Context, generation uint64) {
	a := &s.auction
	a.mu.Lock()
	var retired []map[string]string
	for sub, v := range a.active {
		if v.Generation == generation {
			retired = append(retired, v.snapshot())
			delete(a.active, sub)
		}
	}
	a.mu.Unlock()
	if store := s.auctionStore(); store != nil {
		for _, fields := range retired {
			_ = store.retireAuction(ctx, fields, "connection_ended")
		}
	}
}
func (s *Shard) auctionACK(ctx context.Context, generation uint64, tr, rsp string, now time.Time) {
	a := &s.auction
	if !a.lockReceiver(ctx) {
		return
	}
	var writes []map[string]string
	defer func() {
		a.mu.Unlock()
		if store := s.auctionStore(); store != nil {
			for _, fields := range writes {
				_ = store.writeAuction(ctx, fields)
			}
		}
	}()
	if a.acks == nil {
		a.acks = map[string]auctionACKCount{}
	}
	key := fmt.Sprintf("%d:%s", generation, tr)
	count := a.acks[key]
	if rsp == registerOK {
		count.Accepted++
	} else {
		count.Errors++
		if a.retry == nil {
			a.retry = map[string]auctionRetry{}
		}
		retry := a.retry[tr]
		retry.Failures++
		shift := retry.Failures - 1
		if shift > 5 {
			shift = 5
		}
		retry.At = now.Add(time.Second * time.Duration(1<<shift))
		a.retrySeq++
		retry.Seq = a.retrySeq
		a.retry[tr] = retry
		for _, v := range a.active {
			if v.Generation == generation && v.Sub.TrCd == tr && !v.Confirmed {
				v.Fields["state"] = "unconfirmed"
				v.Fields["reason"] = "provider_error_ack"
				writes = append(writes, v.snapshot())
			}
		}
	}
	a.acks[key] = count
}
func validAuctionDecimal(value string, positive bool) bool {
	// Decimal strings only, never NaN/Inf/exponent, and no rational notation.
	if value == "" {
		return false
	}
	for i, c := range value {
		if c == '.' || (i == 0 && (c == '-' || c == '+')) {
			continue
		}
		if c < '0' || c > '9' {
			return false
		}
	}
	n, ok := new(big.Rat).SetString(value)
	return ok && (n.Sign() > 0 || (!positive && n.Sign() == 0))
}

// LS clock fields carry no date. Choose the closest KST instant among the
// receipt date and its adjacent dates; skew/delay checks belong to the caller.
func undatedKSTSourceTime(raw string, receivedAt time.Time) (time.Time, error) {
	if len(raw) != 6 {
		return time.Time{}, fmt.Errorf("invalid_time")
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return time.Time{}, fmt.Errorf("invalid_time")
		}
	}
	source, err := time.ParseInLocation("20060102150405", receivedAt.In(kstZone).Format("20060102")+raw, kstZone)
	if err != nil {
		return source, err
	}
	nearest := source
	for _, offset := range []int{-1, 1} {
		candidate := source.AddDate(0, 0, offset)
		if candidate.Sub(receivedAt).Abs() < nearest.Sub(receivedAt).Abs() {
			nearest = candidate
		}
	}
	return nearest, nil
}
func auctionSourceTime(raw string, now time.Time) (time.Time, error) {
	return undatedKSTSourceTime(raw, now)
}
func (s *Shard) auctionFrame(ctx context.Context, generation uint64, tr string, header, body map[string]any, now time.Time) (accepted bool) {
	a := &s.auction
	if !a.lockReceiver(ctx) {
		return false
	}
	var write map[string]string
	var adopt func() bool // under mu, only after the write succeeded
	defer func() {
		a.mu.Unlock()
		if write == nil {
			return
		}
		var err error
		if store := s.auctionStore(); store != nil {
			err = store.writeAuction(ctx, write)
		}
		if adopt == nil {
			accepted = accepted && err == nil
			return
		}
		a.mu.Lock()
		accepted = err == nil && adopt()
		a.mu.Unlock()
	}()
	sub := Sub{tr, toStr(header["tr_key"])}
	v := a.active[sub]
	if v == nil || !v.Ready || v.Generation != generation || toStr(body["shcode"]) != auctionCode(sub) {
		return false
	}
	if (tr == auctionUnifiedTr && toStr(body["ex_shcode"]) != "U"+auctionCode(sub)) || (tr == auctionNXTTr && toStr(body["ex_shcode"]) != "N"+auctionCode(sub)) {
		return false
	}
	if v.Ambiguous {
		return false
	}
	a.receive++
	reject := func(reason string) bool {
		if a.rejected == nil {
			a.rejected = map[string]uint64{}
		}
		a.rejected[reason]++
		return false
	}
	source, err := auctionSourceTime(toStr(body["hotime"]), now)
	if err != nil {
		if !v.Boundary.IsZero() {
			v.Ambiguous = true
			v.Fields = map[string]string{"schema_version": "1", "symbol": auctionCode(sub), "venue": auctionVenue(tr), "activation_id": v.ID, "state": "unconfirmed", "reason": "reactivation_ambiguous"}
			write = v.snapshot()
		}
		return reject("invalid_time")
	}
	if err != nil || source.After(now.Add(auctionFutureSkew)) || now.Sub(source) > auctionMaxDelay || (!v.Boundary.IsZero() && !source.After(v.Boundary)) || source.Before(v.LastSource) {
		return false
	}
	w, ok := auctionCurrentWindow(s.auctionSession(), auctionVenue(tr), now)
	// Calendar windows annotate received observations; they never admit them.
	fields := normalizeAuctionIndication(tr, auctionCode(sub), sub.TrKey, body, fmt.Sprint(generation), a.receive, now)
	fields["activation_id"] = v.ID
	if ok {
		fields["phase"] = w.Phase
		fields["window_start"] = w.Start.Format(time.RFC3339)
		fields["window_end"] = w.End.Format(time.RFC3339)
	}
	fields["source_time"] = source.Format(time.RFC3339)
	if !validAuctionDecimal(fields["expected_price"], true) {
		fields["state"] = "unavailable"
		fields["reason"] = "sentinel"
	} else if !validAuctionDecimal(fields["expected_volume"], false) || !validAuctionDecimal(fields["expected_ask_qty"], false) || !validAuctionDecimal(fields["expected_bid_qty"], false) {
		fields["state"] = "unavailable"
		fields["reason"] = "invalid_quantity"
	}
	// OS-2: nothing advances before the lock-outside write succeeds. A failed
	// write keeps the previous state (so a later error ACK still sees
	// !Confirmed); a late success never overrides a replaced activation, a
	// newer adopted revision, or a retry created by a newer error ACK.
	write, revision := v.propose(fields)
	retrySeq := a.retry[tr].Seq
	adopt = func() bool {
		if a.active[sub] != v || v.StateRevision >= revision {
			return false
		}
		v.Confirmed = fields["state"] == "available" || v.Confirmed
		v.LastSource = source
		v.Window = w
		v.Fields = fields
		v.StateRevision = revision
		if retry, ok := a.retry[tr]; ok && retry.Seq == retrySeq {
			delete(a.retry, tr)
		}
		return true
	}
	return true
}

// handleKISAuctionFrame reuses the LS activation lifecycle for the KIS domestic
// quote streams. A frame whose HOUR_CLS_CODE is an expected-execution code opens
// an activation if none is active for this generation and then publishes through
// auctionFrame; any other code retires an active one immediately (09:00
// transition). The orderbook path is untouched: auction writes are separate keys
// and never synthesize md:orderbook.
func (s *Shard) handleKISAuctionFrame(ctx context.Context, generation uint64, tr string, header, body map[string]any, now time.Time) {
	if !s.auction.enabled || !isKISDomesticQuoteTR(tr) {
		return
	}
	sub := Sub{tr, toStr(header["tr_key"])}
	switch strings.TrimSpace(toStr(body["hour_cls_code"])) {
	case "A", "B", "C", "D":
		s.auction.mu.Lock()
		v := s.auction.active[sub]
		active := v != nil && v.Generation == generation
		s.auction.mu.Unlock()
		if !active {
			if err := s.beginAuction(ctx, sub, generation, now); err != nil {
				return
			}
		}
		s.auctionFrame(ctx, generation, tr, header, body, now)
	default:
		s.auction.mu.Lock()
		active := s.auction.active[sub] != nil
		s.auction.mu.Unlock()
		if active {
			s.retireAuction(ctx, sub, "outside_auction")
		}
	}
}

// Heartbeat ownership and diagnose missing frames independently of the calendar.
func (s *Shard) maintainAuctions(ctx context.Context, now time.Time) {
	a := &s.auction
	a.mu.Lock()
	var renews, writes []map[string]string
	for _, v := range a.active {
		if !v.Ready {
			continue
		}
		renews = append(renews, maps.Clone(v.Fields))
		if v.LastSource.IsZero() && now.Sub(v.SentAt) >= auctionNoFrameTimeout && v.Fields["state"] == "pending" {
			v.Fields["state"], v.Fields["reason"] = "unconfirmed", "no_frame"
			writes = append(writes, v.snapshot())
		}
	}
	a.mu.Unlock()
	if store := s.auctionStore(); store != nil {
		for _, fields := range renews {
			_ = store.renewAuction(ctx, fields)
		}
		for _, fields := range writes {
			_ = store.writeAuction(ctx, fields)
		}
	}
}
