package main

import (
	"context"
	"encoding/json"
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
	pendingRemovals atomic.Int64
	pendingMoves    atomic.Int64
	registrations   atomic.Int64
}

func (f *Feed) loadDemandInputs() demandInputs {
	botDomestic, botOverseas, live := LoadBotDemand(f.cfg.BotDemandPath)
	return demandInputs{
		watchDomestic: LoadDomesticWatchlistCodes(f.cfg.WatchlistRoot),
		watchOverseas: LoadOverseasWatchlistSymbols(f.cfg.WatchlistRoot),
		botDomestic:   botDomestic,
		botOverseas:   botOverseas,
		botLive:       live,
		operator:      f.cfg.OverseasSymbols,
		pins:          LoadAssignments(f.cfg.AssignmentPath),
	}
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
	f.demand.mu.Unlock()
	f.demand.unknown.Store(int64(len(plan.Unknown)))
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
		log.Printf("demand: domestic code(s) absent from the KRX master are skipped: %v", plan.Unknown)
	}
	if len(plan.PinnedMissed) > 0 {
		log.Printf("demand: pinned symbol(s) placed on another key because the pinned key has no room, no session, or does not carry that market: %v", plan.PinnedMissed)
	}
}

// symbolShards returns the symbol sessions (system session first).
func (f *Feed) symbolShards() []*Shard {
	out := []*Shard{}
	for _, shard := range f.getShards() {
		if shard != nil && !shard.isInvestor() {
			out = append(out, shard)
		}
	}
	return out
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
	f.demand.mu.Lock()
	lookup := f.demand.lookup
	systemRegistrations := f.demand.systemRegistrations
	f.demand.lastInputs = in
	f.demand.mu.Unlock()
	plan := planSubscriptions(lookup, in, shards[0].kinds, shards[0].mode, systemRegistrations)
	wanted := map[string]Symbol{}
	order := []string{}
	for _, symbol := range plan.Symbols {
		identity := symbolSubscriptionIdentity(symbol)
		wanted[identity] = symbol
		order = append(order, identity)
	}
	// planSubscriptions stops at one session; demand beyond it is still wanted
	// when other sessions exist, so the full priority list is appended below.
	all := planSessions(lookup, in, shards[0].kinds, shards[0].mode, 0,
		[]sessionSpec{{Key: "all", Budget: 1 << 30}}, nil)
	for _, symbol := range all.Symbols {
		identity := symbolSubscriptionIdentity(symbol)
		if _, ok := wanted[identity]; !ok {
			wanted[identity] = symbol
			order = append(order, identity)
		}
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

	// 2. Live-bot orderbooks follow the bot status of symbols already carried.
	for _, shard := range shards {
		changed := false
		for _, symbol := range shard.symbolSnapshot() {
			id := symbolIdentityKey(symbol)
			if in.botLive[id] && !shard.quotes.isLive(id) {
				extra := shard.costFor(symbol, true) - shard.costFor(symbol, false)
				if shard.planningRegistrationCount()+extra > shard.subscriptionBudget() {
					// Reassign the whole trade+book pair below. A live promotion
					// must not consume the desk or market/notice reservations.
					shard.RemoveSymbols([]Symbol{symbol})
					continue
				}
			}
			if shard.quotes.setLive(id, in.botLive[id]) {
				changed = true
			}
		}
		if changed {
			shard.wakeRegistrations()
		}
	}

	registrations := map[*Shard]int{}
	for _, shard := range shards {
		registrations[shard] = shard.planningRegistrationCount()
	}
	room := func(shard *Shard, symbol Symbol, live bool) (int, bool) {
		c := shard.costFor(symbol, live)
		return c, c > 0 && registrations[shard]+c <= shard.subscriptionBudget()
	}

	// 3. Honour pins, and return unpinned domestic overflow to KIS when room
	// opens there. RemoveSymbols retires the old writer through the existing
	// registration release path; no extra socket is opened.
	moves := 0
	for _, shard := range shards {
		for _, symbol := range shard.symbolSnapshot() {
			id := symbolIdentityKey(symbol)
			pinned := in.pins[id]
			preferKIS := pinned == "" && !shard.isKIS() && !isOverseasSymbol(symbol)
			if (!preferKIS && pinned == "") || pinned == shard.keyID {
				continue
			}
			if isOverseasSymbol(symbol) && strings.HasPrefix(pinned, "kis:") {
				continue // a KIS pin cannot become a pending US market-data move
			}
			var target *Shard
			cost := 0
			for _, candidate := range shards {
				if preferKIS && !candidate.isKIS() || !preferKIS && candidate.keyID != pinned {
					continue
				}
				if c, ok := room(candidate, symbol, in.botLive[id]); ok && (target == nil || registrations[candidate] < registrations[target]) {
					target, cost = candidate, c
				}
			}
			if target == nil {
				if pinned != "" {
					moves++ // waits for a reconnect that opens the pinned key's session
				}
				continue
			}
			freed := len(shard.subscriptionsFor(symbol))
			shard.RemoveSymbols([]Symbol{symbol})
			registrations[shard] -= freed
			target.quotes.setLive(id, in.botLive[id])
			if target.AddSymbols([]Symbol{symbol}) == 1 {
				registrations[target] += cost
			}
		}
	}

	// 4. Add newly demanded symbols.
	current := map[string]bool{}
	for _, shard := range shards {
		for _, symbol := range shard.symbolSnapshot() {
			current[symbolSubscriptionIdentity(symbol)] = true
		}
	}
	var pendingIDs []string
	for _, identity := range order {
		if current[identity] {
			continue
		}
		symbol := wanted[identity]
		id := symbolIdentityKey(symbol)
		live := in.botLive[id]
		pinned := in.pins[id]
		var target *Shard
		cost := 0
		// Explicit user pin, then domestic KIS capacity, then LS overflow.
		// accepts/costFor still prohibit every US market-data path on KIS.
		for pass := 0; pass < 3; pass++ {
			for _, shard := range shards {
				if pass == 0 && (pinned == "" || shard.keyID != pinned) ||
					pass == 1 && !shard.isKIS() || pass == 2 && shard.isKIS() {
					continue
				}
				c, ok := room(shard, symbol, live)
				if !ok {
					continue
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
			continue
		}
		target.quotes.setLive(id, live)
		if target.AddSymbols([]Symbol{symbol}) == 1 {
			registrations[target] += cost
			added++
		}
	}
	f.demand.wanted.Store(int64(len(wanted)))
	f.demand.overflow.Store(int64(pending))
	f.demand.mu.Lock()
	f.demand.overflowIDs = pendingIDs
	f.demand.mu.Unlock()
	f.demand.unknown.Store(int64(len(plan.Unknown)))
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
// KIS 1) to the most recently opened desk symbols it carries without a live-bot
// orderbook (D3, LS 호가 방식 B). A desk that moves on releases its orderbook.
func (f *Feed) applyDeskOrderbookDemand(demand map[string]time.Time) {
	for _, shard := range f.getShards() {
		if shard == nil || shard.isInvestor() {
			continue
		}
		if shard.quotes.setDesk(shard.pickDeskOrderbooks(demand)) {
			shard.wakeRegistrations()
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
	if interval < 5*time.Second {
		interval = 5 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		f.applyDeskOrderbookDemand(LoadDeskOrderbookDemand(f.cfg.DeskDemandPath, time.Now()))
		if f.cfg.AuctionIndication {
			demand := loadAuctionDemand(filepath.Join(filepath.Dir(f.cfg.DeskDemandPath), "desk-auction-demand.json"), time.Now())
			for _, shard := range f.getShards() {
				if shard != nil {
					shard.setAuctionDemand(demand)
				}
			}
		}
		f.applyKISDaytime(time.Now())
		if f.cfg.FillBudgetMode != "f2" {
			f.applyKISOrderKeyYield(ctx, LoadKISOrderKeyWanted(f.cfg.BotDemandPath))
		}
		in := f.loadDemandInputs()
		next := in.signature()
		current, _ := f.demand.signature.Load().(string)
		if next == current {
			continue
		}
		added, pending, removals := f.applyDemandChange(in)
		f.demand.signature.Store(next)
		log.Printf("demand changed; %d symbol(s) registered incrementally, %d over the session budgets, %d no longer demanded, %d pinned elsewhere (removals and moves apply at next reconnect; socket reconnects=0)",
			added, pending, removals, f.demand.pendingMoves.Load())
	}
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
	case viTRs[sub.TrCd] || sub.TrCd == kisVITR:
		row.Purpose = "VI"
	case sub.TrCd == marketStatusTR || sub.TrCd == kisMarketTR:
		row.Purpose = "장운영"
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
	Role           string                `json:"role"` // system | symbols | investor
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
		if shard == nil {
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
		case shard.isInvestor():
			session.Role = "investor"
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
				orderbooks[strings.TrimSpace(sub.TrKey)] = true
			default:
				session.MarketSlots++
			}
		}
		for _, symbol := range shard.symbolSnapshot() {
			id := symbolIdentityKey(symbol)
			hasBook := false
			for _, sub := range shard.subscriptionsFor(symbol) {
				if quoteTRs[sub.TrCd] {
					hasBook = true
				}
			}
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

// maxOverflowListed bounds the overflow list in the health hash.
const maxOverflowListed = 500

func (f *Feed) demandStatus() map[string]string {
	keys, _ := json.Marshal(f.keyReports())
	f.demand.mu.Lock()
	listed := f.demand.overflowIDs
	if len(listed) > maxOverflowListed {
		listed = listed[:maxOverflowListed]
	}
	overflow, _ := json.Marshal(append([]string{}, listed...))
	f.demand.mu.Unlock()
	return map[string]string{
		"session_budget":              strconv.Itoa(fillSessionBudget(f.cfg.FillBudgetMode)),
		"fill_budget_mode":            fillBudgetModeLabel(f.cfg.FillBudgetMode),
		"session_subscription_budget": strconv.Itoa(auctionPlanningBudget(f.cfg.AuctionIndication)),
		"session_registrations":       strconv.FormatInt(f.demand.registrations.Load(), 10),
		"demand_symbols":              strconv.FormatInt(f.demand.wanted.Load(), 10),
		"demand_overflow_symbols":     strconv.FormatInt(f.demand.overflow.Load(), 10),
		"demand_unknown_codes":        strconv.FormatInt(f.demand.unknown.Load(), 10),
		"demand_pending_removals":     strconv.FormatInt(f.demand.pendingRemovals.Load(), 10),
		"demand_pending_moves":        strconv.FormatInt(f.demand.pendingMoves.Load(), 10),
		"keys":                        string(keys),
		"demand_overflow_list":        string(overflow),
	}
}
