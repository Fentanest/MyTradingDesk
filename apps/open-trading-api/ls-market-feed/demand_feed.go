package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	orderKeyID       = "ls:0"
	lsSessionsPerKey = 3
)

// feedKeyStatus is the non-secret view of one LS or KIS key for the UI (F1 A1, B).
type feedKeyStatus struct {
	ID              string `json:"id"`
	Provider        string `json:"provider"`
	Name            string `json:"name"`
	Order           bool   `json:"order"`
	Active          bool   `json:"active"`
	SharedWithOrder bool   `json:"shared_with_order"`
	SessionLimit    int    `json:"session_limit"`
	// Symbol registrations available on each unopened session. On kis:0 the
	// two notice registrations are already removed from this capacity.
	SessionSubscriptionBudget int    `json:"session_subscription_budget"`
	Error                     string `json:"error,omitempty"`
}

// demandState is the live view of the F1 plan: what was demanded, what did not
// fit, and what is still subscribed although no longer demanded. Removals and
// moves are applied at the next full reconnect (daily 07:55 or /reconnect):
// LS ACKs carry no tr_key (broker spec §12.1), so single unregistrations
// cannot be confirmed per key, and the receipt authority retires a whole
// generation.
type demandState struct {
	mu                  sync.Mutex
	lookup              demandLookup
	systemRegistrations int
	keys                []feedKeyStatus
	lastInputs          demandInputs
	signature           atomic.Value // string
	wanted              atomic.Int64
	overflow            atomic.Int64
	// overflowIDs lists the demanded symbols that fit no session, so the UI can
	// offer to move them to a key with room (guarded by mu).
	overflowIDs     []string
	unknown         atomic.Int64
	unknownUS       atomic.Int64 // "us:" entries of unknown
	usManifest      atomic.Bool  // US manifest loaded (false = read failed or off)
	planned         atomic.Bool  // a plan was recorded; before that the two US fields are unknown
	pendingRemovals atomic.Int64
	pendingMoves    atomic.Int64
	registrations   atomic.Int64
	// lastBot is the last bot demand file that parsed as valid. While the file
	// cannot be trusted the plan keeps using it, never an empty demand
	// (guarded by mu). botState/botError publish which of the two is in force.
	lastBot  botDemand
	botError string
	// unserved are valid schema-2 tuples this feed's axis cannot carry.
	unserved []demandRow
	// overflowTuples are the schema-2 tuples behind overflowIDs (guarded by mu).
	overflowTuples []demandTuple
}

func (f *Feed) loadDemandInputs() demandInputs {
	return f.readDemandInputs(false)
}

func (f *Feed) readDemandInputs(multiAxis bool) demandInputs {
	return f.readDemandInputsAt(multiAxis, time.Now())
}

// readDemandInputsAt is readDemandInputs with the demand clock injected so a
// test can pin the trading date and the auction window deterministically.
func (f *Feed) readDemandInputsAt(multiAxis bool, now time.Time) demandInputs {
	bot := f.currentBotDemand(multiAxis)
	in := demandInputs{
		watchDomestic: LoadDomesticWatchlistCodes(f.cfg.WatchlistRoot),
		watchOverseas: LoadOverseasWatchlistSymbols(f.cfg.WatchlistRoot),
		botDomestic:   bot.Domestic,
		botOverseas:   bot.Overseas,
		botLive:       bot.Live,
		v2:            bot.V2,
		pins:          LoadAssignments(f.cfg.AssignmentPath),
		desk:          LoadDeskOrderbookDemand(f.cfg.DeskDemandPath, now),
	}
	if f.cfg.AuctionIndication {
		in.auction = auctionInputs(f.sessionState(), loadAuctionDemand(f.auctionDemandPath(), now), now)
	}
	return in
}

// auctionDemandPath is the gateway's desk expected-execution demand file, next
// to the desk orderbook demand (market_auction.go noteDeskAuctionDemand).
func (f *Feed) auctionDemandPath() string {
	return filepath.Join(filepath.Dir(f.cfg.DeskDemandPath), "desk-auction-demand.json")
}

// currentBotDemand reads the bot demand file. A valid file replaces the kept
// demand (a valid empty `symbols: []` included, which is the only way the bot's
// subscriptions are released); a file that cannot be trusted leaves the last
// valid demand in force and is reported as unavailable.
func (f *Feed) currentBotDemand(multiAxis bool) botDemand {
	demand, err := ReadBotDemand(f.cfg.BotDemandPath)
	f.demand.mu.Lock()
	defer f.demand.mu.Unlock()
	if err == nil {
		served := demand
		var unserved []demandRow
		if !multiAxis {
			served, unserved = demand.servedBy(f.cfg.FeedMode)
		}
		f.demand.lastBot = served
		f.demand.unserved = unserved
		f.demand.botError = ""
		if len(unserved) > 0 {
			log.Printf("bot demand: %d required tuple(s) read an axis this feed (%s) does not carry: %s", len(unserved), f.cfg.FeedMode, unservedTuples(unserved))
		}
		return served
	}
	if message := err.Error(); message != f.demand.botError {
		log.Printf("bot demand %s: %s; keeping the last valid demand (%d symbols)",
			f.cfg.BotDemandPath, message, len(f.demand.lastBot.Domestic)+len(f.demand.lastBot.Overseas))
		f.demand.botError = message
	}
	if f.demand.lastBot.Live == nil {
		return botDemand{Live: map[string]bool{}}
	}
	return f.demand.lastBot
}

func unservedTuples(rows []demandRow) string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Tuple.String())
	}
	return strings.Join(out, " ")
}

// overflowTupleList maps overflow identities back to their schema-2 tuples.
func overflowTupleList(in demandInputs, ids []string) []demandTuple {
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	out := []demandTuple{}
	for _, row := range in.v2 {
		if wanted[row.ID] {
			out = append(out, row.Tuple)
		}
	}
	return out
}

func (f *Feed) recordDemandPlan(lookup demandLookup, in demandInputs, plan demandPlan, systemRegistrations int, keys []feedKeyStatus, specs []sessionSpec) {
	f.demand.mu.Lock()
	f.demand.lookup = lookup
	f.demand.systemRegistrations = systemRegistrations
	f.demand.keys = keys
	f.demand.lastInputs = in
	f.demand.mu.Unlock()
	f.demand.signature.Store(in.signature())
	f.demand.wanted.Store(int64(plan.Wanted))
	f.demand.overflow.Store(int64(len(plan.Overflow)))
	f.demand.mu.Lock()
	f.demand.overflowIDs = append([]string(nil), plan.Overflow...)
	f.demand.overflowTuples = plan.OverflowTuples
	if plan.OverflowTuples == nil {
		f.demand.overflowTuples = overflowTupleList(in, plan.Overflow)
	}
	f.demand.mu.Unlock()
	f.storeUnknown(plan, lookup)
	f.demand.pendingRemovals.Store(0)
	f.demand.pendingMoves.Store(0)
	f.demand.registrations.Store(int64(plan.Registrations))
	domestic, overseas := 0, 0
	for _, symbol := range plan.Symbols {
		if isOverseasSymbol(symbol) {
			overseas++
		} else {
			domestic++
		}
	}
	f.domesticCount.Store(int64(domestic))
	f.overseasCount.Store(int64(overseas))
	opened := 0
	for _, session := range plan.Sessions {
		if len(session.Symbols) > 0 || session.Spec.Reserved > 0 || session.Spec.Key == orderKeyID {
			opened++
		}
	}
	log.Printf("demand plan: wanted %d -> subscribed %d (국장 %d + 미장 %d), sessions %d of %d available, key0 registrations %d/%d, overflow %d, unknown code %d, pinned-missed %d",
		plan.Wanted, len(plan.Symbols), domestic, overseas, opened, len(specs), plan.Registrations, lsSessionSubscriptionBudget,
		len(plan.Overflow), len(plan.Unknown), len(plan.PinnedMissed))
	if len(plan.Overflow) > 0 {
		log.Printf("TERMINAL WARNING: %d demanded symbol(s) exceed every available session budget and are NOT subscribed: %v",
			len(plan.Overflow), plan.Overflow)
	}
	if len(plan.Unknown) > 0 {
		log.Printf("demand: code(s) absent from the KRX master or the US manifest (loaded=%v) are skipped: %v",
			lookup.manifestLoaded, plan.Unknown)
	}
	if len(plan.Conflicts) > 0 {
		log.Printf("demand: confirmed listing disagrees with the master, not subscribed: %v", plan.Conflicts)
	}
	if len(plan.PinnedMissed) > 0 {
		log.Printf("demand: pinned symbol(s) placed on another key because the pinned key has no room, no session, or does not carry that market: %v", plan.PinnedMissed)
	}
}

// symbolShards returns the symbol sessions (system session first).
func (f *Feed) symbolShards() []*Shard {
	out := []*Shard{}
	for _, shard := range f.getShards() {
		if shard != nil {
			out = append(out, shard)
		}
	}
	return out
}

// storeUnknown publishes the unknown counts; US unknown is counted apart so a
// missing manifest shows as unknown demand, never as zero.
func (f *Feed) storeUnknown(plan demandPlan, lookup demandLookup) {
	us := int64(0)
	for _, id := range plan.Unknown {
		if strings.HasPrefix(id, "us:") {
			us++
		}
	}
	f.demand.unknown.Store(int64(len(plan.Unknown)))
	f.demand.unknownUS.Store(us)
	f.demand.usManifest.Store(lookup.manifestLoaded)
	f.demand.planned.Store(true)
}

func (f *Feed) symbolShard() *Shard {
	if shards := f.symbolShards(); len(shards) > 0 {
		return shards[0]
	}
	return nil
}

func symbolIdentityKey(symbol Symbol) string {
	if isOverseasSymbol(symbol) {
		return "us:" + symbol.Shcode
	}
	return "kr:" + symbol.Shcode
}

// applyDemandChange brings the running sessions to the current demand without
// a reconnect (user decision 9/24): symbols no longer demanded are released,
// symbols pinned to another key move when that key has a running session with
// room, live-bot changes add or release the orderbook, and new symbols are added
// while budgets allow. It never opens a socket, so a move to a key with no
// running session waits for the next reconnect.
func (f *Feed) applyDemandChange(in demandInputs) (added, pending, removals int) {
	shards := f.symbolShards()
	if len(shards) == 0 {
		return 0, 0, 0
	}
	if shards[0].handoffs != nil {
		return f.applyRealtimeDemand(shards, in)
	}
	f.demand.mu.Lock()
	lookup := f.demand.lookup
	f.demand.lastInputs = in
	f.demand.mu.Unlock()
	// Build the complete priority order without a single-session cutoff.
	plan := planSessions(lookup, in, shards[0].kinds, shards[0].mode, 0,
		[]sessionSpec{{Key: "all", Budget: 1 << 30}}, nil)
	wanted := map[string]Symbol{}
	order := []string{}
	for _, symbol := range plan.Symbols {
		identity := symbolSubscriptionIdentity(symbol)
		wanted[identity] = symbol
		order = append(order, identity)
	}

	// 1. Release symbols no longer demanded.
	for _, shard := range shards {
		var gone []Symbol
		for _, symbol := range shard.symbolSnapshot() {
			_, demanded := wanted[symbolSubscriptionIdentity(symbol)]
			if !demanded || !shard.accepts(symbol) {
				gone = append(gone, symbol)
			}
		}
		removals += shard.RemoveSymbols(gone)
	}

	// 2. Plan against the running sessions in demand priority order. Retain
	// non-symbol registrations (market signals, notices and reserved books),
	// but let a new live bot displace lower-priority watchlist registrations.
	registrations := map[*Shard]int{}
	current := map[string]*Shard{}
	for _, shard := range shards {
		// Every desk book, including a KIS trade's LS overflow book, already
		// has capacity reserved outside subscriptionBudget.
		registrations[shard] = len(shard.registrationSet(false))
		for _, symbol := range shard.symbolSnapshot() {
			current[symbolSubscriptionIdentity(symbol)] = shard
			quote := shard.quotes.isLive(symbolIdentityKey(symbol))
			registrations[shard] -= shard.costFor(symbol, quote)
		}
	}
	targets := map[string]*Shard{}
	var pendingIDs []string
	moves := 0
	for _, identity := range order {
		symbol := wanted[identity]
		id := symbolIdentityKey(symbol)
		live, pinned := in.botLive[id], in.pins[id]
		var target *Shard
		cost := 0
		// Explicit pin, then KIS, then LS. Within the same preference keep
		// the current session when it fits, avoiding unrelated LS moves.
		for pass := 0; pass < 3; pass++ {
			for _, shard := range shards {
				if pass == 0 && (pinned == "" || shard.keyID != pinned) ||
					pass == 1 && !shard.isKIS() || pass == 2 && shard.isKIS() {
					continue
				}
				c := shard.costFor(symbol, live)
				if c <= 0 || registrations[shard]+c > shard.subscriptionBudget() {
					continue
				}
				if shard == current[identity] {
					target, cost = shard, c
					break
				}
				if target == nil || registrations[shard] < registrations[target] {
					target, cost = shard, c
				}
			}
			if target != nil {
				break
			}
		}
		if target == nil {
			pending++
			pendingIDs = append(pendingIDs, id)
		} else {
			targets[identity] = target
			registrations[target] += cost
		}
		if current[identity] != nil && pinned != "" && (target == nil || target.keyID != pinned) &&
			!(isOverseasSymbol(symbol) && strings.HasPrefix(pinned, "kis:")) {
			moves++
		}
	}

	// 3. Release changed assignments before adding any replacements. The
	// existing registration writer retires receipts and drops late frames;
	// neither provider needs a new socket or a full reconnect.
	for _, shard := range shards {
		var moved []Symbol
		for _, symbol := range shard.symbolSnapshot() {
			if targets[symbolSubscriptionIdentity(symbol)] != shard {
				moved = append(moved, symbol)
			}
			// A retained symbol can lose only its live book. Clear every old
			// book before the priority loop enables any replacement book.
			id := symbolIdentityKey(symbol)
			if !in.botLive[id] && shard.quotes.setLive(id, false) {
				shard.wakeRegistrations()
			}
		}
		shard.RemoveSymbols(moved)
	}

	// 4. Apply the priority plan, including live trade+book costs together.
	for _, identity := range order {
		target := targets[identity]
		if target == nil {
			continue
		}
		symbol := wanted[identity]
		id := symbolIdentityKey(symbol)
		if target.quotes.setLive(id, in.botLive[id]) {
			target.wakeRegistrations()
		}
		if target != current[identity] && target.AddSymbols([]Symbol{symbol}) == 1 && current[identity] == nil {
			added++
		}
	}
	f.demand.wanted.Store(int64(len(wanted)))
	f.demand.overflow.Store(int64(pending))
	f.demand.mu.Lock()
	f.demand.overflowIDs = pendingIDs
	f.demand.overflowTuples = overflowTupleList(in, pendingIDs)
	f.demand.mu.Unlock()
	f.storeUnknown(plan, lookup)
	f.demand.pendingRemovals.Store(0)
	f.demand.pendingMoves.Store(int64(moves))
	f.demand.registrations.Store(int64(registrations[shards[0]]))
	domestic, overseas := int64(0), int64(0)
	for _, shard := range shards {
		for _, symbol := range shard.symbolSnapshot() {
			if isOverseasSymbol(symbol) {
				overseas++
			} else {
				domestic++
			}
		}
	}
	f.domesticCount.Store(domestic)
	f.overseasCount.Store(overseas)
	return added, pending, removals
}

// applyDeskOrderbookDemand gives each session's reserved orderbook slots (LS 5,
// KIS 1) to desks without a live-bot book. KIS trades keep their assignment;
// excess domestic desk books use LS's existing reserved slots.
func (f *Feed) applyDeskOrderbookDemand(demand map[string]time.Time) {
	if shards := f.getShards(); len(shards) > 0 && shards[0].handoffs != nil {
		return // desk demand is part of the physical plan
	}
	shards := f.symbolShards()
	remaining := make(map[string]time.Time, len(demand))
	for id, until := range demand {
		remaining[id] = until
	}
	var kisSymbols []Symbol
	for _, shard := range shards {
		for _, symbol := range shard.symbolSnapshot() {
			id := symbolIdentityKey(symbol)
			if shard.quotes.isLive(id) {
				delete(remaining, id)
			}
			if shard.isKIS() {
				kisSymbols = append(kisSymbols, symbol)
			}
		}
	}
	for _, kis := range []bool{true, false} {
		for _, shard := range shards {
			if shard.isKIS() != kis {
				continue
			}
			var candidates []Symbol
			if !kis {
				candidates = kisSymbols
			}
			ids := shard.pickDeskOrderbooks(remaining, candidates...)
			var overflow []Symbol
			for _, id := range ids {
				delete(remaining, id)
				for _, symbol := range candidates {
					if symbolIdentityKey(symbol) == id {
						overflow = append(overflow, symbol)
					}
				}
			}
			if shard.quotes.setDesk(ids, overflow...) {
				shard.wakeRegistrations()
			}
		}
	}
}

// applyKISDaytime reconnects each KIS session that carries 미장 symbols when
// the US session phase no longer matches its tr_key prefix (R daytime, D
// otherwise). Daytime and the night sessions do not overlap, so no trade is
// expected in the seconds the reconnect takes.
func (f *Feed) applyKISDaytime(now time.Time) {
	want := kisDaytimeFor(now)
	for _, shard := range f.getShards() {
		if shard == nil || !shard.isKIS() || !shard.connected.Load() {
			continue
		}
		carriesUS := false
		for _, symbol := range shard.symbolSnapshot() {
			if isOverseasSymbol(symbol) {
				carriesUS = true
				break
			}
		}
		if !carriesUS {
			continue
		}
		shard.kis.mu.Lock()
		drop := shard.kis.dropConn
		stale := shard.kis.daytime != want && drop != nil
		if stale {
			shard.kis.dropConn = nil
		}
		shard.kis.mu.Unlock()
		if stale {
			log.Printf("kis shard %d (%s): US session phase changed (daytime=%v); reconnecting to switch the 미장 tr_key prefix", shard.id, shard.keyID, want)
			drop()
		}
	}
}

// rebuildShards is the legacy order-key yield seam; the same rebuild path is
// used by the daily reconnect and preserves notice registration on new shards.
var rebuildShards = func(f *Feed, ctx context.Context) error { return f.startShards(ctx) }

func (f *Feed) applyKISOrderKeyYield(ctx context.Context, wanted bool) {
	if f.cfg.FillBudgetMode == "f2" {
		return
	}
	previous := f.kisOrderKeyWanted.Swap(wanted)
	if !wanted || previous {
		return
	}
	holding := false
	for _, shard := range f.getShards() {
		if shard != nil && shard.isKIS() && shard.kis.key.SharedWithOrder {
			holding = true
			break
		}
	}
	if !holding {
		return
	}
	log.Printf("core-engine now uses the KIS order key's realtime session; rebuilding so the shared subscription key yields")
	if err := rebuildShards(f, ctx); err != nil {
		log.Printf("rebuild for the KIS order key yield failed: %v", err)
	}
}

// watchlistTicker polls the watchlists, the bot demand export and the
// assignment file.
func (f *Feed) watchlistTicker(ctx context.Context) {
	interval := time.Duration(f.cfg.WatchlistPollSec) * time.Second
	if interval < time.Second {
		interval = time.Second
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	tick := t.C
	if f.discoveryTicks != nil {
		tick = f.discoveryTicks
	}
	var desk deskDemandCache
	var in demandInputs
	var nextRead time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick:
			var auction map[string]time.Time
			if f.cfg.AuctionIndication {
				auction = loadAuctionDemand(f.auctionDemandPath(), now)
			}
			if !now.Before(nextRead) {
				if f.cfg.AuctionIndication {
					// LS YS3/YK3/UYS selection keeps its slower poll; KIS shards
					// take the demand through in.auction below and must not wake.
					for _, shard := range f.getShards() {
						if shard != nil && !shard.isKIS() {
							shard.setAuctionDemand(auction)
						}
					}
				}
				f.applyKISDaytime(now)
				if f.cfg.FillBudgetMode != "f2" {
					f.applyKISOrderKeyYield(ctx, LoadKISOrderKeyWanted(f.cfg.BotDemandPath))
				}
				in = f.readDemandInputs(true)
				nextRead = now.Add(interval)
			}
			in.desk, in.leases = desk.update(f.cfg.DeskDemandPath, now)
			// Re-filter every tick: the KIS book must appear with the window and
			// be released by the signature change at its end, not only on the
			// slower input poll.
			in.auction = nil
			if f.cfg.AuctionIndication {
				in.auction = auctionInputs(f.sessionState(), auction, now)
			}
			in.activeAxes = activeDemandAxes(f.sessionState())
			next := in.signature()
			if current, _ := f.demand.signature.Load().(string); next != current {
				f.rebuildMu.Lock()
				if !f.stopping && len(f.getShards()) > 0 {
					added, pending, removed := f.applyDemandChange(in)
					f.demand.signature.Store(next)
					log.Printf("demand plan changed: %d added, %d released, %d over budget", added, removed, pending)
				}
				f.rebuildMu.Unlock()
			}
		}
	}
}

func activeDemandAxes(state SessionState) []string {
	var axes []string
	if state.KrxPhase != "" && state.KrxPhase != KrxClosed {
		axes = append(axes, "krx")
	}
	if state.NxtPhase != "" && state.NxtPhase != NxtClosed {
		axes = append(axes, "nxt")
	}
	if len(axes) != 0 {
		axes = append(axes, "unified")
	}
	return axes
}

func (f *Feed) applyRealtimeDemand(shards []*Shard, in demandInputs) (added, pending, removed int) {
	f.demand.mu.Lock()
	lookup, system, keys := f.demand.lookup, f.demand.systemRegistrations, f.demand.keys
	f.demand.mu.Unlock()
	specs := make([]sessionSpec, 0, len(shards))
	in.previousLive = make(map[[5]string]int)
	for _, shard := range shards {
		spec := sessionSpec{Key: shard.keyID, Provider: shard.provider, Budget: shard.subscriptionBudget()}
		priority := 1
		if shard.isKIS() {
			spec.Reserved = kisSafetySlots + kisOrderNoticeSlots
			priority = 2
		}
		specs = append(specs, spec)
		shard.symbolsMu.RLock()
		for _, reg := range shard.planned {
			if reg.Demand.Tier == tierLiveRequired {
				in.previousLive[reg.Demand.registrationKey()] = priority
			}
		}
		shard.symbolsMu.RUnlock()
	}
	plan := planRealtimeRegistrations(lookup, in, shards[0].kinds, shards[0].mode, system, specs)
	for i, shard := range shards {
		a, r := shard.setPlannedRegistrations(plan.Sessions[i])
		added += a
		removed += r
	}
	f.recordDemandPlan(lookup, in, plan, system, keys, specs)
	return added, len(plan.OverflowTuples), removed
}

type feedKeySymbol struct {
	ID        string `json:"id"` // kr:CODE | us:TICKER
	Code      string `json:"code"`
	Name      string `json:"name,omitempty"`
	Market    string `json:"market"`
	Orderbook bool   `json:"orderbook"`
	Bot       bool   `json:"bot"`
	Live      bool   `json:"live"`
	Pinned    string `json:"pinned,omitempty"`
}

type feedKeyRegistration struct {
	TRID    string `json:"tr_id"`
	TRKey   string `json:"tr_key,omitempty"`
	Purpose string `json:"purpose"`
}

func publicRegistration(sub Sub) feedKeyRegistration {
	row := feedKeyRegistration{TRID: sub.TrCd, TRKey: sub.TrKey, Purpose: "시장정보"}
	switch {
	case noticeTRs[sub.TrCd]:
		row.Purpose = "체결통보"
		row.TRKey = ""
	case tradeTRs[sub.TrCd]:
		row.Purpose = "시세"
	case quoteTRs[sub.TrCd]:
		row.Purpose = "호가"
	case kisSafetyPurpose(sub.TrCd) != "":
		row.Purpose = kisSafetyPurpose(sub.TrCd)
	case strings.Contains(sub.TrCd, "PGM"):
		row.Purpose = "프로그램"
	case strings.Contains(sub.TrCd, "MBC"):
		row.Purpose = "회원사"
	}
	return row
}

type feedKeySession struct {
	Slots          []feedKeyRegistration `json:"slots"`
	Capacity       int                   `json:"capacity"`
	ShardID        int                   `json:"shard_id"`
	Role           string                `json:"role"` // system | symbols
	Connected      bool                  `json:"connected"`
	Registrations  int                   `json:"registrations"`
	Budget         int                   `json:"budget"`
	TradeSlots     int                   `json:"trade_slots"`
	OrderbookSlots int                   `json:"orderbook_slots"`
	MarketSlots    int                   `json:"market_slots"`
	// DeskOrderbook is the symbol using a KIS session's reserved orderbook slot.
	DeskOrderbook string          `json:"desk_orderbook,omitempty"`
	Symbols       []feedKeySymbol `json:"symbols"`
}

type feedKeyReport struct {
	feedKeyStatus
	SessionsUsed int                `json:"sessions_used"`
	Sessions     []feedKeySession   `json:"sessions"`
	FillNotice   *fillNoticeSummary `json:"fill_notice,omitempty"`
}

// keyReports groups the live sessions by LS key for the UI. Slot counts come
// from the registrations each session actually sends.
func (f *Feed) keyReports() []feedKeyReport {
	f.demand.mu.Lock()
	keys := append([]feedKeyStatus(nil), f.demand.keys...)
	in := f.demand.lastInputs
	f.demand.mu.Unlock()
	bot := map[string]bool{}
	for _, code := range in.botDomestic {
		bot["kr:"+code] = true
	}
	for _, entry := range in.botOverseas {
		if i := strings.Index(entry, ":"); i >= 0 {
			bot["us:"+entry[i+1:]] = true
		}
	}
	reports := make([]feedKeyReport, 0, len(keys))
	index := map[string]int{}
	for _, key := range keys {
		index[key.ID] = len(reports)
		reports = append(reports, feedKeyReport{feedKeyStatus: key})
	}
	for _, shard := range f.getShards() {
		if shard == nil || shard.isIdleStandby() {
			continue
		}
		at, ok := index[shard.keyID]
		if !ok {
			continue
		}
		if shard.hasNotices() {
			reports[at].FillNotice = shard.fillNoticeSummary()
		}
		session := feedKeySession{ShardID: shard.id, Connected: shard.connected.Load(), Budget: shard.subscriptionBudget()}
		if shard.isKIS() {
			session.Capacity = kisSessionSubscriptionCap
		} else {
			session.Capacity = 200
		}
		switch {
		case shard.system:
			session.Role = "system"
		default:
			session.Role = "symbols"
		}
		if desk := shard.quotes.deskList(); len(desk) > 0 {
			session.DeskOrderbook = strings.Join(desk, ",")
		}
		orderbooks := map[string]bool{}
		for _, sub := range shard.registrations() {
			session.Registrations++
			session.Slots = append(session.Slots, publicRegistration(sub))
			switch {
			case noticeTRs[sub.TrCd]:
				// Account notices consume registrations, but are shown in
				// fill_notice rather than as market-wide quote rows.
			case tradeTRs[sub.TrCd]:
				session.TradeSlots++
			case quoteTRs[sub.TrCd]:
				session.OrderbookSlots++
				for _, symbol := range shard.symbolsForRegistration(sub) {
					orderbooks[symbolSubscriptionIdentity(symbol)] = true
				}
			default:
				session.MarketSlots++
			}
		}
		for _, symbol := range shard.symbolSnapshot() {
			id := symbolIdentityKey(symbol)
			hasBook := orderbooks[symbolSubscriptionIdentity(symbol)]
			session.Symbols = append(session.Symbols, feedKeySymbol{
				ID: id, Code: symbol.Shcode, Name: symbol.Name, Market: symbol.Market,
				Orderbook: hasBook, Bot: bot[id], Live: in.botLive[id], Pinned: in.pins[id],
			})
		}
		reports[at].Sessions = append(reports[at].Sessions, session)
		reports[at].SessionsUsed++
	}
	return reports
}

func (f *Feed) demandStatus() map[string]string {
	keys, _ := json.Marshal(f.keyReports())
	f.demand.mu.Lock()
	listed := f.demand.overflowIDs
	overflow, _ := json.Marshal(append([]string{}, listed...))
	tuples, _ := json.Marshal(append([]demandTuple{}, f.demand.overflowTuples...))
	// ok = every required tuple is planned. unavailable = the file cannot be
	// trusted (last valid demand kept). session_axis_unavailable = valid demand
	// this feed's axis cannot serve; those tuples are listed with the reason.
	botState, botError := "ok", f.demand.botError
	type unservedReport struct {
		Reason string      `json:"reason"`
		Tuple  demandTuple `json:"tuple"`
	}
	unservedList := []unservedReport{}
	for _, tuple := range f.demand.overflowTuples {
		if tuple.Channel == "vi" {
			unservedList = append(unservedList, unservedReport{Reason: "registration_capacity_unavailable", Tuple: tuple})
		}
	}
	for _, row := range f.demand.unserved {
		unservedList = append(unservedList, unservedReport{Reason: reasonSessionAxisUnavailable, Tuple: row.Tuple})
	}
	unserved, _ := json.Marshal(unservedList)
	switch {
	case botError != "":
		botState = "unavailable"
	case len(f.demand.unserved) > 0:
		botState = reasonSessionAxisUnavailable
		botError = fmt.Sprintf("%d required tuple(s) read an axis the feed (%s) does not carry", len(unservedList), f.cfg.FeedMode)
	}
	f.demand.mu.Unlock()
	// Before the first plan (startup retry, LS token/list failure) the manifest has
	// not been read: publish "" (unknown, also overwrites a previous run's value in
	// the merged status hash), never false/0.
	unknownUS, manifestLoaded := "", ""
	if f.demand.planned.Load() {
		unknownUS = strconv.FormatInt(f.demand.unknownUS.Load(), 10)
		manifestLoaded = strconv.FormatBool(f.demand.usManifest.Load())
	}
	return map[string]string{
		"session_budget":                strconv.Itoa(fillSessionBudget(f.cfg.FillBudgetMode)),
		"fill_budget_mode":              fillBudgetModeLabel(f.cfg.FillBudgetMode),
		"session_subscription_budget":   strconv.Itoa(auctionPlanningBudget(f.cfg.AuctionIndication)),
		"session_registrations":         strconv.FormatInt(f.demand.registrations.Load(), 10),
		"demand_symbols":                strconv.FormatInt(f.demand.wanted.Load(), 10),
		"demand_overflow_symbols":       strconv.FormatInt(f.demand.overflow.Load(), 10),
		"demand_unknown_codes":          strconv.FormatInt(f.demand.unknown.Load(), 10),
		"demand_unknown_overseas":       unknownUS,
		"us_manifest_loaded":            manifestLoaded,
		"demand_pending_removals":       strconv.FormatInt(f.demand.pendingRemovals.Load(), 10),
		"demand_pending_moves":          strconv.FormatInt(f.demand.pendingMoves.Load(), 10),
		"keys":                          string(keys),
		"demand_overflow_list":          string(overflow),
		"demand_overflow_list_complete": "true",
		"demand_overflow_tuples":        string(tuples),
		"bot_demand_state":              botState,
		"demand_unserved_tuples":        string(unserved),
		"bot_demand_error":              botError,
	}
}
