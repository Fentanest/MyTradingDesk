package main

import (
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type deskDemandLease struct {
	TabID     string    `json:"tab_id"`
	StreamID  string    `json:"stream_id"`
	Seq       uint64    `json:"lease_seq"`
	Market    string    `json:"market"`
	Axis      string    `json:"axis"`
	Selected  string    `json:"selected_code"`
	Orderbook bool      `json:"orderbook"`
	Sidebar   []string  `json:"sidebar_codes"`
	ExpiresAt time.Time `json:"expires_at"`
}

type deskDemandCache struct {
	info os.FileInfo
	file deskDemandFile
}

func (c *deskDemandCache) update(path string, now time.Time) (map[string]time.Time, []deskDemandLease) {
	info, err := os.Stat(path)
	switch {
	case os.IsNotExist(err):
		c.info, c.file = nil, deskDemandFile{}
	case err == nil && (c.info == nil || !os.SameFile(info, c.info) || info.ModTime() != c.info.ModTime() || info.Size() != c.info.Size()):
		c.info, c.file = info, readDeskDemand(path)
	}
	return c.file.activeSymbols(now), c.file.activeLeases(now)
}

func (file deskDemandFile) activeLeases(now time.Time) []deskDemandLease {
	latest := map[string]deskDemandLease{}
	for _, lease := range file.Leases {
		if lease.TabID == "" || lease.StreamID == "" {
			continue
		}
		if old, ok := latest[lease.TabID]; !ok || lease.Seq > old.Seq {
			latest[lease.TabID] = lease
		}
	}
	active := make([]deskDemandLease, 0, len(latest))
	for _, lease := range latest {
		if lease.ExpiresAt.After(now) {
			active = append(active, lease)
		}
	}
	sort.Slice(active, func(i, j int) bool { return active[i].TabID < active[j].TabID })
	return active
}

func unionDemandAxes(left, right []string) []string {
	if left == nil && right == nil {
		return nil
	}
	out := []string{}
	seen := map[string]bool{}
	for _, list := range [][]string{left, right} {
		for _, axis := range list {
			if !seen[axis] {
				out = append(out, axis)
				seen[axis] = true
			}
		}
	}
	return out
}

const (
	tierDeskSelected = "desk_active_selected"
	tierDeskSidebar  = "desk_active_sidebar"
	// tierDeskAuction is the best-effort desk expected-execution demand. Every
	// other tier keeps its claim on the KIS budget first; a skip is silent
	// because the desk indication is not required data.
	tierDeskAuction = "desk_auction"
)

type plannedRegistration struct {
	Sub    Sub
	Symbol Symbol
	Demand demandTuple
}

func (t demandTuple) registrationKey() [5]string {
	return [5]string{t.Market, t.Listing, t.Symbol, t.Axis, t.Channel}
}

type registrationDemand struct {
	Symbol Symbol
	Tuple  demandTuple
}

func (d registrationDemand) subscription(spec sessionSpec) (Sub, bool) {
	axis, channel := d.Tuple.Axis, d.Tuple.Channel
	if spec.NoticeOnly || (spec.isKIS() && d.Tuple.Market != "kr") {
		return Sub{}, false
	}
	// Only a KIS domestic quote stream carries HOUR_CLS_CODE/ANTC_CNPR; the LS
	// desk auction has its own YS3/YK3/UYS registrations (auctionSubscriptions).
	if d.Tuple.Tier == tierDeskAuction && !spec.isKIS() {
		return Sub{}, false
	}
	if channel == "vi" {
		if spec.isKIS() {
			for _, safety := range kisSafetyAxes {
				if safety.axis == axis && !kisMeasuredVIAxes[axis] {
					return Sub{safety.viTR, d.Symbol.Shcode}, true
				}
			}
		}
		return Sub{}, false
	}
	if spec.isKIS() {
		trades := map[string]string{"krx": kisKRXTradeTR, "nxt": kisNXTTradeTR, "unified": kisDomesticTradeTR}
		books := map[string]string{"krx": kisKRXQuoteTR, "nxt": kisNXTQuoteTR, "unified": kisDomesticQuoteTR}
		tr := trades[axis]
		if channel == "orderbook" {
			tr = books[axis]
		}
		return Sub{tr, d.Symbol.Shcode}, tr != ""
	}
	kind := channel
	if kind == "orderbook" {
		kind = "quote"
	}
	for _, sub := range SubscriptionsFor(d.Symbol, []string{kind}, axis) {
		return sub, sub.TrCd != "" && sub.TrKey != ""
	}
	return Sub{}, false
}

// Compile the same logical demand for boot and incremental updates. Trade and
// book can have distinct providers even when they have the same symbol/axis.
func planRealtimeRegistrations(lookup demandLookup, in demandInputs, kinds []string, defaultAxis string, systemRegistrations int, specs []sessionSpec) demandPlan {
	plan := demandPlan{OverflowTuples: []demandTuple{}}
	if len(specs) == 0 {
		return plan
	}
	for i, spec := range specs {
		used := spec.Reserved
		if i == 0 {
			used += systemRegistrations
		}
		plan.Sessions = append(plan.Sessions, sessionPlan{Spec: spec, Registrations: used, Rows: []plannedRegistration{}})
	}
	enabled := map[string]bool{"vi": true}
	for _, kind := range kinds {
		if kind == "quote" {
			kind = "orderbook"
		}
		enabled[kind] = true
	}
	var demands []registrationDemand
	unknown := map[string]bool{}
	resolve := func(market, entry string) (Symbol, bool) {
		if market == "kr" {
			if s, ok := lookup.domestic[normalizeDomesticCode(entry)]; ok {
				return s, true
			}
			unknown[entry] = true
			return Symbol{}, false
		}
		symbols, missing := lookup.resolveOverseas([]string{entry})
		for _, id := range missing {
			unknown[id] = true
		}
		if len(symbols) == 1 {
			delete(unknown, "us:"+symbols[0].Shcode)
			return symbols[0], true
		}
		return Symbol{}, false
	}
	add := func(symbol Symbol, tuple demandTuple, axis, channel string) {
		if !enabled[channel] || axis == "" {
			return
		}
		tuple.Symbol, tuple.Listing, tuple.Axis, tuple.Channel = symbol.Shcode, symbol.Market, axis, channel
		if tuple.Market == "kr" && channel == "trade" && tuple.Session == "" {
			tuple.Session = map[string]string{"krx": "j", "nxt": "nx", "unified": "un"}[axis]
		}
		demands = append(demands, registrationDemand{Symbol: symbol, Tuple: tuple})
	}
	axes := unionDemandAxes(in.activeAxes, []string{defaultAxis, "krx", "nxt", "unified"})
	for _, row := range in.v2 {
		symbol, ok := resolve(row.Tuple.Market, row.Entry)
		if !ok {
			continue
		}
		if row.Tuple.Listing != "" && row.Tuple.Listing != symbol.Market {
			plan.Conflicts = append(plan.Conflicts, row.Tuple.String()+" master="+symbol.Market)
			unknown[strings.TrimPrefix(row.ID, "kr:")] = true
			continue
		}
		axis := sessionFeedAxis[row.Tuple.Session]
		if axis == "" {
			axis = defaultAxis
		}
		if row.Tuple.Market == "us" {
			axis = symbol.Market
		}
		if row.Tuple.Market == "kr" && row.Tuple.Tier == tierWatchlist {
			for _, a := range axes {
				add(symbol, row.Tuple, a, "trade")
			}
		} else {
			add(symbol, row.Tuple, axis, "trade")
		}
		if row.Tuple.Tier == tierLiveRequired || row.Tuple.Tier == tierDryRequired {
			books := row.OrderbookAxes
			if row.Tuple.Tier == tierLiveRequired && books == nil {
				books = []string{axis} // schema-2 files from before explicit book axes
			}
			for _, book := range books {
				if row.Tuple.Market == "us" {
					book = axis
				}
				add(symbol, row.Tuple, book, "orderbook")
			}
			for _, vi := range row.VIAxes {
				if row.Tuple.Market == "kr" && row.Tuple.Tier == tierLiveRequired && (vi == "nxt" || vi == "unified") && !kisMeasuredVIAxes[vi] {
					add(symbol, row.Tuple, vi, "vi")
				}
			}
		}
	}
	addList := func(market string, entries []string, bot bool) {
		for _, entry := range entries {
			symbol, ok := resolve(market, entry)
			if !ok {
				continue
			}
			tier := tierWatchlist
			if bot {
				tier = tierDryRequired
				if in.botLive[symbolIdentityKey(symbol)] {
					tier = tierLiveRequired
				}
			}
			t := demandTuple{Market: market, Tier: tier}
			if market == "kr" && !bot {
				for _, axis := range axes {
					add(symbol, t, axis, "trade")
				}
				continue
			}
			axis := defaultAxis
			if market == "us" {
				axis = symbol.Market
			}
			add(symbol, t, axis, "trade")
			if tier == tierLiveRequired {
				add(symbol, t, axis, "orderbook")
			}
		}
	}
	if in.v2 == nil {
		addList("kr", in.botDomestic, true)
		addList("us", in.botOverseas, true)
	}
	addList("kr", in.watchDomestic, false)
	addList("us", in.watchOverseas, false)
	addDesk := func(market, code, axis, tier string, book bool) {
		if code == "" || market != "kr" && market != "us" {
			return
		}
		if market == "kr" && feedModeAxis(axis) == "" {
			return
		}
		symbol, ok := resolve(market, code)
		if !ok {
			return
		}
		if market == "us" {
			axis = symbol.Market
		}
		t := demandTuple{Market: market, Tier: tier}
		add(symbol, t, axis, "trade")
		if book {
			add(symbol, t, axis, "orderbook")
		}
	}
	explicit := map[string]bool{}
	for _, lease := range in.leases {
		if lease.Orderbook {
			explicit[lease.Market+":"+lease.Selected] = true
		}
		addDesk(lease.Market, lease.Selected, lease.Axis, tierDeskSelected, lease.Orderbook)
		for _, code := range lease.Sidebar {
			addDesk(lease.Market, code, lease.Axis, tierDeskSidebar, false)
		}
	}
	for _, id := range sortedDeskIDs(in.desk) {
		if explicit[id] {
			continue
		}
		market, code, _ := strings.Cut(id, ":")
		addDesk(market, code, defaultAxis, tierDeskSelected, true)
	}
	// Desk expected-execution demand rides on the KIS domestic quote stream
	// (H0STASP0/H0UNASP0). LS keeps its own YS3/YK3/UYS path, so these rows are
	// only produced when a KIS session exists and can only be placed on one.
	hasKIS := false
	for _, spec := range specs {
		if spec.isKIS() {
			hasKIS = true
			break
		}
	}
	if hasKIS && len(in.auction) > 0 {
		for _, key := range selectAuctionDemand(in.auction) {
			code, venue, ok := strings.Cut(key, "|")
			if !ok {
				continue
			}
			symbol, found := lookup.domestic[normalizeDomesticCode(strings.TrimPrefix(code, "kr:"))]
			if !found {
				continue // best-effort: the master owns the domestic symbol set
			}
			add(symbol, demandTuple{Market: "kr", Tier: tierDeskAuction}, venue, "orderbook")
		}
	}
	rank := map[string]int{tierLiveRequired: 0, tierDryRequired: 1, tierDeskSelected: 2, tierDeskSidebar: 3, tierWatchlist: 4, tierNonRequiredHolding: 5, tierDeskAuction: 6}
	axisRank := map[string]int{}
	for i, axis := range axes {
		axisRank[axis] = i
	}
	sort.SliceStable(demands, func(i, j int) bool {
		left, right := demands[i].Tuple, demands[j].Tuple
		if left.Tier != right.Tier {
			return rank[left.Tier] < rank[right.Tier]
		}
		if left.Tier == tierLiveRequired {
			// Keep admitted live registrations ahead of new live demand
			// when the physical budgets are already full.
			return in.previousLive[left.registrationKey()] > in.previousLive[right.registrationKey()]
		}
		return left.Tier == tierWatchlist && axisRank[left.Axis] < axisRank[right.Axis]
	})
	logical := map[[5]string]bool{}
	type physicalKey struct {
		provider string
		Sub
	}
	physical := map[physicalKey]bool{}
	deskUsed := make([]int, len(specs))
	seenSymbol, seenOverflow := map[string]bool{}, map[string]bool{}
	wantedSymbols := map[string]bool{}
	for _, d := range demands {
		t := d.Tuple
		key := t.registrationKey()
		if logical[key] {
			continue
		}
		logical[key] = true
		id := symbolIdentityKey(d.Symbol)
		if t.Tier != tierDeskAuction {
			wantedSymbols[id] = true
		}
		pin := in.pins[id]
		placed := false
		for pass := 0; pass < 3 && !placed; pass++ {
			for i := range plan.Sessions {
				session := &plan.Sessions[i]
				spec := session.Spec
				if pass == 0 && (pin == "" || spec.Key != pin) || pass == 1 && !spec.isKIS() || pass == 2 && spec.isKIS() {
					continue
				}
				sub, ok := d.subscription(spec)
				if !ok {
					continue
				}
				provider := providerLS
				deskSlots := lsDeskOrderbookSlots
				if spec.isKIS() {
					provider, deskSlots = providerKIS, kisDeskOrderbookSlots
				}
				physicalID := physicalKey{provider, sub}
				if physical[physicalID] {
					placed = true
					break
				}
				reserved := t.Channel == "orderbook" && t.Tier == tierDeskSelected && deskUsed[i] < deskSlots
				if !reserved && session.Registrations >= spec.Budget {
					continue
				}
				if reserved {
					deskUsed[i]++
				} else {
					session.Registrations++
				}
				session.Rows = append(session.Rows, plannedRegistration{Sub: sub, Symbol: d.Symbol, Demand: t})
				physical[physicalID] = true
				placed = true
				if !seenSymbol[id] {
					seenSymbol[id] = true
					plan.Symbols = append(plan.Symbols, d.Symbol)
				}
				break
			}
			if pass == 0 && pin != "" && !placed {
				plan.PinnedMissed = append(plan.PinnedMissed, id)
			}
		}
		if placed {
			wantedSymbols[id] = true // a best-effort auction row counts only when it fit
		}
		if !placed {
			if t.Tier == tierDeskAuction {
				continue // best-effort desk indication: never an overflow alarm
			}
			plan.OverflowTuples = append(plan.OverflowTuples, t)
			if t.Channel == "trade" && !seenOverflow[id] {
				seenOverflow[id] = true
				plan.Overflow = append(plan.Overflow, id)
			}
		}
	}
	for i := range plan.Sessions {
		session := &plan.Sessions[i]
		session.Registrations += deskUsed[i]
		session.Symbols = registrationSymbols(session.Rows)
	}
	plan.Wanted = len(wantedSymbols)
	plan.Registrations = plan.Sessions[0].Registrations
	for id := range unknown {
		plan.Unknown = append(plan.Unknown, id)
	}
	sort.Strings(plan.Unknown)
	return plan
}

func registrationSymbols(rows []plannedRegistration) []Symbol {
	var symbols []Symbol
	seen := map[string]bool{}
	for _, row := range rows {
		id := symbolSubscriptionIdentity(row.Symbol)
		if !seen[id] {
			seen[id] = true
			symbols = append(symbols, row.Symbol)
		}
	}
	return symbols
}

func (s *Shard) setPlannedRegistrations(plan sessionPlan) (added, removed int) {
	s.symbolsMu.Lock()
	addedSymbolDemand := len(s.symbols) == 0 && len(plan.Symbols) > 0
	previous := make(map[Sub]bool, len(s.planned))
	for _, reg := range s.planned {
		previous[reg.Sub] = true
	}
	for _, reg := range plan.Rows {
		if !previous[reg.Sub] {
			added++
		}
		delete(previous, reg.Sub)
		s.marketByCode[reg.Symbol.Shcode] = reg.Symbol.Market
	}
	removed = len(previous)
	s.planned, s.symbols = plan.Rows, plan.Symbols
	s.journalMarket.Store(symbolSetMarket(plan.Symbols))
	s.plannedKeys = make(map[Sub]Symbol, len(plan.Rows))
	s.plannedCodes = make(map[Sub]Symbol, len(plan.Rows))
	for _, reg := range plan.Rows {
		s.plannedKeys[Sub{reg.Sub.TrCd, strings.TrimSpace(reg.Sub.TrKey)}] = reg.Symbol
		s.plannedCodes[Sub{reg.Sub.TrCd, reg.Symbol.Shcode}] = reg.Symbol
	}
	s.symbolsMu.Unlock()
	if added+removed > 0 || addedSymbolDemand {
		s.wakeRegistrations()
	}
	return added, removed
}

type registrationClaim struct {
	shard *Shard
	sub   Sub
}

// The physical coordinate can cross providers. A new socket may send SUB
// only after the old writer has retired its token and written UNSUB.
type registrationHandoffs struct {
	mu     sync.Mutex
	claims map[string]registrationClaim
	shards []*Shard
}

func (h *registrationHandoffs) claim(s *Shard, sub Sub) bool {
	symbols := s.symbolsForRegistration(sub)
	if len(symbols) != 1 {
		return false
	}
	id := writerSinkFor(symbols[0], sub, s.mode).key()
	h.mu.Lock()
	defer h.mu.Unlock()
	want := registrationClaim{s, sub}
	if previous, ok := h.claims[id]; ok {
		return previous == want
	}
	h.claims[id] = want
	return true
}

func (h *registrationHandoffs) release(s *Shard, sub Sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, claim := range h.claims {
		if claim.shard == s && (sub == (Sub{}) || claim.sub == sub) {
			delete(h.claims, id)
			for _, shard := range h.shards {
				shard.wakeRegistrations()
			}
		}
	}
}
