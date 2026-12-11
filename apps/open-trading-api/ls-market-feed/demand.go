package main

// F1 A0-min — subscribe what users picked, inside LS's per-key session budget.
//
// From 2026-10-01 LS caps realtime at 3 sessions per app key and 200
// subscriptions per session, where one subscription is one TR × one symbol
// (US3 + UH1 on the same stock count twice). The feed used to subscribe the
// whole KRX universe plus the US manifest over ~57 sockets; that layout is
// refused outright after the change.
//
// The feed opens at most feedSessionBudget sessions on the order key. The LS
// account notice TRs (lsAccountTRTable: SC0-SC4, AS0-AS4, O01/C01/H01,
// TC1-TC3 — 16 registrations, F2-18) ride on its system session and are
// counted in systemRegistrations; core-engine consumes SC1/AS1 through the
// gateway.
// A session carries at most lsSessionSubscriptionBudget
// registrations — one below the official 200 so a desk orderbook can still be
// attached (user decision D3). The budget is counted from the registrations the
// shard will actually send.
//
// Demand, highest priority first: live-bot symbols, watchlist symbols, dry-run
// bot symbols. Symbols that
// do not fit are reported as overflow instead of being sent. The KRX master
// (t8436) and the US manifest remain lookup tables only — market routing and
// exchange correction — never subscription sources.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	lsSessionSubscriptionCap = 200
	// 5칸은 데스크 호가 예약(orderbook_slots.go, LS 호가 방식 B 9/24).
	lsSessionSubscriptionBudget = lsSessionSubscriptionCap - lsDeskOrderbookSlots
	// All three order-key sessions belong to the feed after gateway cutover.
	feedSessionBudget    = 3
	defaultBotDemandPath = "/app/data/shared/market-feed/bot-demand.json"
)

func fillSessionBudget(mode string) int {
	if mode == "f2" {
		return feedSessionBudget
	}
	return 2
}

func fillBudgetModeLabel(mode string) string {
	if mode == "f2" {
		return "f2"
	}
	return "legacy"
}

// Legacy core demand still advertises whether its KIS execution socket owns
// the order key. This flag only controls the legacy feed generation.
func LoadKISOrderKeyWanted(path string) bool {
	raw, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return false
	}
	var file struct {
		Wanted bool `json:"kis_order_key_wanted"`
	}
	return json.Unmarshal(raw, &file) == nil && file.Wanted
}

// demandInputs is everything the plan depends on, gathered from files.
type demandInputs struct {
	watchDomestic []string // 6-digit codes
	watchOverseas []string // EXCH:SYMBOL
	botDomestic   []string
	botOverseas   []string
	botLive       map[string]bool      // subscription identity -> live
	pins          map[string]string    // user moves: identity -> ls:<n> (F1 A1)
	desk          map[string]time.Time // lowest-priority, expiring desk demand
	// auction is the desk expected-execution demand a KIS court auction needs:
	// kr:CODE|krx|unified entries that are unexpired and inside the venue's
	// current call-auction window (auctionInputs). Only the identity list feeds
	// the signature; a TTL renewal must not re-plan.
	auction map[string]time.Time
	// v2 is the schema-2 bot demand, one row per subscription identity at its
	// highest tier (nil = schema 1: the legacy live/watchlist/dry ordering).
	v2           []demandRow
	leases       []deskDemandLease
	activeAxes   []string
	previousLive map[[5]string]int
}

func (in demandInputs) signature() string {
	parts := []string{
		"wd=" + strings.Join(sortedCopy(in.watchDomestic), ","),
		"wo=" + overseasSymbolSignature(in.watchOverseas),
		"bd=" + strings.Join(sortedCopy(in.botDomestic), ","),
		"bo=" + overseasSymbolSignature(in.botOverseas),
	}
	live := make([]string, 0, len(in.botLive))
	for key, on := range in.botLive {
		if on {
			live = append(live, key)
		}
	}
	sort.Strings(live)
	parts = append(parts, "live="+strings.Join(live, ","))
	pinned := make([]string, 0, len(in.pins))
	for symbol, key := range in.pins {
		pinned = append(pinned, symbol+"="+key)
	}
	sort.Strings(pinned)
	parts = append(parts, "pins="+strings.Join(pinned, ","))
	desk := make([]string, 0, len(in.desk))
	for id := range in.desk {
		desk = append(desk, id)
	}
	sort.Strings(desk)
	parts = append(parts, "desk="+strings.Join(desk, ","))
	// Only the planned top auctionSlots entries matter: a TTL renewal of the
	// same selection must not re-plan, but replacing a member of the selection
	// (a sixth entry overtaking one) must.
	auction := selectAuctionDemand(in.auction)
	sort.Strings(auction)
	parts = append(parts, "auction="+strings.Join(auction, ","))
	rows := make([]string, 0, len(in.v2))
	for _, row := range in.v2 {
		rows = append(rows, row.tuple().String()+":"+strings.Join(sortedCopy(row.OrderbookAxes), ",")+":"+strings.Join(sortedCopy(row.VIAxes), ","))
	}
	for _, lease := range in.leases {
		rows = append(rows, fmt.Sprintf("lease/%s/%s/%s/%s/%t/%s", lease.TabID, lease.Market, lease.Axis, lease.Selected, lease.Orderbook, strings.Join(sortedCopy(lease.Sidebar), ",")))
	}
	parts = append(parts, "active="+strings.Join(in.activeAxes, ","))
	sort.Strings(rows)
	parts = append(parts, "v2="+strings.Join(rows, ","))
	return strings.Join(parts, "|")
}

func sortedCopy(values []string) []string {
	out := append([]string{}, values...)
	sort.Strings(out)
	return out
}

type domesticWatchlistFile struct {
	Domestic []struct {
		Code string `json:"code"`
	} `json:"domestic"`
}

// normalizeDomesticCode accepts the watchlist form "A005930" and the plain
// 6-digit code. Anything else is rejected rather than guessed.
func normalizeDomesticCode(raw string) string {
	code := strings.ToUpper(strings.TrimSpace(raw))
	if len(code) == 7 && code[0] == 'A' {
		code = code[1:]
	}
	// KRX short codes are six characters and start with a digit (005930, 0088M0).
	if len(code) != 6 || code[0] < '0' || code[0] > '9' {
		return ""
	}
	for _, r := range code {
		if (r < '0' || r > '9') && (r < 'A' || r > 'Z') {
			return ""
		}
	}
	return code
}

// LoadDomesticWatchlistCodes reads every watchlist file's "domestic" list.
// Before A0-min the feed read only "overseas" and subscribed the whole KRX
// universe, so the domestic list never changed what was subscribed.
func LoadDomesticWatchlistCodes(root string) []string {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry == nil || entry.IsDir() || filepath.Ext(path) != ".json" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var file domesticWatchlistFile
		if json.Unmarshal(raw, &file) != nil {
			return nil
		}
		for _, item := range file.Domestic {
			code := normalizeDomesticCode(item.Code)
			if code == "" || seen[code] {
				continue
			}
			seen[code] = true
			out = append(out, code)
		}
		return nil
	})
	return out
}

// Demand tiers of schema 2, highest priority first.
const (
	tierLiveRequired       = "live_required"
	tierDryRequired        = "dry_required"
	tierWatchlist          = "watchlist"
	tierNonRequiredHolding = "non_required_holding"
)

var demandTierOrder = []string{tierLiveRequired, tierDryRequired, tierWatchlist, tierNonRequiredHolding}

func demandTierRank(tier string) int {
	for rank, name := range demandTierOrder {
		if name == tier {
			return rank
		}
	}
	return -1
}

// demandTuple is the schema-2 demand identity
// (market, confirmed_listing, symbol, market_session, tier). Listing and
// session are empty only on non-required rows that did not state them.
type demandTuple struct {
	Market  string `json:"market"`
	Listing string `json:"confirmed_listing,omitempty"`
	Symbol  string `json:"symbol"`
	Session string `json:"market_session,omitempty"`
	Tier    string `json:"tier"`
	Axis    string `json:"feed_axis,omitempty"`
	Channel string `json:"channel,omitempty"`
}

func (t demandTuple) String() string {
	return strings.Join([]string{t.Market, t.Listing, t.Symbol, t.Session, t.Tier}, "/")
}

// demandRow is one subscription identity of a schema-2 demand file.
type demandRow struct {
	ID            string // kr:CODE | us:TICKER, the identity pins/live/overflow use
	Entry         string // CODE, or EXCH:SYMBOL for the US lookup
	Tuple         demandTuple
	OrderbookAxes []string
	VIAxes        []string
}

func (r demandRow) tuple() demandTuple { return r.Tuple }

// botDemand is one parsed bot demand file.
type botDemand struct {
	Domestic []string
	Overseas []string
	Live     map[string]bool
	V2       []demandRow // schema 2 only
}

// botDemandFile is written by core-engine (watch_bot demand export). The feed
// cannot read the job store: its only mount is data/shared, read-only.
type botDemandFile struct {
	SchemaVersion int    `json:"schema_version"`
	Status        string `json:"status"`
	Symbols       []struct {
		Market   string `json:"market"`
		Code     string `json:"code"`
		Exchange string `json:"exchange"`
		Symbol   string `json:"symbol"`
		Live     bool   `json:"live"`
		// schema 2
		Tier             string   `json:"tier"`
		ConfirmedListing string   `json:"confirmed_listing"`
		MarketSession    string   `json:"market_session"`
		OrderbookAxes    []string `json:"required_orderbook_axes"`
		VIAxes           []string `json:"required_vi_axes"`
	} `json:"symbols"`
}

// demandRowSymbol resolves a demand row's symbol for both markets. `symbol`
// is the shared key; a "kr" row from the older schema carries only `code`, which
// is accepted when `symbol` is empty. A "kr" row whose `symbol` and `code`
// disagree is contradictory input and is rejected, never guessed.
func demandRowSymbol(market, code, symbol string) (string, error) {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	if market != "kr" {
		return sym, nil
	}
	legacy := strings.ToUpper(strings.TrimSpace(code))
	if sym == "" {
		return legacy, nil
	}
	if legacy != "" && sym != legacy {
		a, b := normalizeDomesticCode(sym), normalizeDomesticCode(legacy)
		if a == "" || a != b {
			return "", fmt.Errorf("bot demand kr row has conflicting symbol %q and code %q", symbol, code)
		}
	}
	return sym, nil
}

var usListingExchange = map[string]string{"us-nasdaq": "NAS", "us-nyse": "NYS", "us-amex": "AMS"}

// ReadBotDemand parses the bot demand file. Every way the file cannot be
// trusted — missing or unreadable, malformed, unknown schema, core's explicit
// `unavailable` status, an invalid required axis or tier — is an error, never
// an empty demand: only a valid file with `symbols: []` releases the bot's
// subscriptions. Universe codes ("@...") are skipped; they are being removed
// and never expand here.
func ReadBotDemand(path string) (botDemand, error) {
	demand := botDemand{Live: map[string]bool{}}
	path = strings.TrimSpace(path)
	if path == "" {
		return demand, fmt.Errorf("bot demand path is not configured")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return demand, fmt.Errorf("bot demand unreadable: %w", err)
	}
	var file botDemandFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return demand, fmt.Errorf("bot demand malformed: %w", err)
	}
	switch file.SchemaVersion {
	case 1, 2:
	default:
		return demand, fmt.Errorf("bot demand has unknown schema %d", file.SchemaVersion)
	}
	if file.Status != "" {
		if file.SchemaVersion != 2 || file.Status != "unavailable" {
			return demand, fmt.Errorf("bot demand has unknown status %q", file.Status)
		}
		return demand, fmt.Errorf("bot demand unavailable: core could not confirm a required axis")
	}
	if file.SchemaVersion == 2 {
		return readBotDemandV2(file, demand)
	}
	seen := map[string]bool{}
	for _, item := range file.Symbols {
		switch strings.ToLower(strings.TrimSpace(item.Market)) {
		case "kr":
			raw, err := demandRowSymbol("kr", item.Code, item.Symbol)
			if err != nil {
				return botDemand{Live: map[string]bool{}}, err
			}
			if strings.HasPrefix(raw, "@") {
				continue
			}
			code := normalizeDomesticCode(raw)
			if code == "" {
				continue
			}
			key := "kr:" + code
			if !seen[key] {
				seen[key] = true
				demand.Domestic = append(demand.Domestic, code)
			}
			demand.Live[key] = demand.Live[key] || item.Live
		case "us":
			symbol, _ := demandRowSymbol("us", item.Code, item.Symbol)
			if symbol == "" || strings.HasPrefix(symbol, "@") {
				continue
			}
			// An empty exchange stays empty: the master decides, never a guess.
			entry := symbol
			if exchange := strings.ToUpper(strings.TrimSpace(item.Exchange)); exchange != "" {
				entry = exchange + ":" + symbol
			}
			key := "us:" + symbol
			if !seen[key] {
				seen[key] = true
				demand.Overseas = append(demand.Overseas, entry)
			}
			demand.Live[key] = demand.Live[key] || item.Live
		}
	}
	return demand, nil
}

func readBotDemandV2(file botDemandFile, demand botDemand) (botDemand, error) {
	seen := map[string]int{}
	for index, item := range file.Symbols {
		market := strings.ToLower(strings.TrimSpace(item.Market))
		tier := strings.ToLower(strings.TrimSpace(item.Tier))
		rank := demandTierRank(tier)
		if rank < 0 {
			return botDemand{Live: map[string]bool{}}, fmt.Errorf("bot demand row %d has unknown tier %q", index, item.Tier)
		}
		required := rank <= demandTierRank(tierDryRequired)
		listing := strings.ToLower(strings.TrimSpace(item.ConfirmedListing))
		session := strings.ToLower(strings.TrimSpace(item.MarketSession))
		var row demandRow
		var valid bool
		switch market {
		case "kr":
			code, err := demandRowSymbol("kr", item.Code, item.Symbol)
			if err != nil {
				return botDemand{Live: map[string]bool{}}, err
			}
			if strings.HasPrefix(code, "@") {
				continue
			}
			code = normalizeDomesticCode(code)
			valid = code != "" && (listing == "kospi" || listing == "kosdaq" || (listing == "" && !required)) &&
				(session == "j" || session == "nx" || session == "un" || (session == "" && !required))
			row = demandRow{ID: "kr:" + code, Entry: code,
				Tuple: demandTuple{Market: "kr", Listing: listing, Symbol: code, Session: session, Tier: tier}}
		case "us":
			symbol, _ := demandRowSymbol("us", item.Code, item.Symbol)
			if strings.HasPrefix(symbol, "@") {
				continue
			}
			exchange, listed := usListingExchange[listing]
			valid = symbol != "" && (listed || (listing == "" && !required)) &&
				(session == "daytime" || session == "premarket" || session == "regular" || session == "after" || (session == "" && !required))
			entry := symbol
			if exchange != "" {
				entry = exchange + ":" + symbol
			}
			row = demandRow{ID: "us:" + symbol, Entry: entry,
				Tuple: demandTuple{Market: "us", Listing: listing, Symbol: symbol, Session: session, Tier: tier}}
		default:
			return botDemand{Live: map[string]bool{}}, fmt.Errorf("bot demand row %d has unknown market %q", index, item.Market)
		}
		if !valid {
			if !required {
				continue // a non-required row without a usable symbol or axis is not demand
			}
			return botDemand{Live: map[string]bool{}}, fmt.Errorf("bot demand row %d (%s) has a missing or invalid required axis", index, row.Tuple)
		}
		row.OrderbookAxes, row.VIAxes = item.OrderbookAxes, item.VIAxes
		if market == "kr" {
			for _, axis := range append(append([]string(nil), row.OrderbookAxes...), row.VIAxes...) {
				if feedModeAxis(axis) != axis || axis == "" {
					return botDemand{}, fmt.Errorf("bot demand row %d has invalid required axis %q", index, axis)
				}
			}
		}
		key := row.Tuple.String()
		if previous, ok := seen[key]; ok {
			existing := &demand.V2[previous]
			existing.OrderbookAxes = unionDemandAxes(existing.OrderbookAxes, row.OrderbookAxes)
			existing.VIAxes = unionDemandAxes(existing.VIAxes, row.VIAxes)
		} else {
			seen[key] = len(demand.V2)
			demand.V2 = append(demand.V2, row)
		}
	}
	demand.fillFromRows()
	if demand.V2 == nil {
		demand.V2 = []demandRow{} // a valid empty demand, distinct from "no schema 2"
	}
	return demand, nil
}

// fillFromRows derives the identity lists and live flags from V2: one entry per
// subscription identity, live when any of its tuples is live_required.
func (d *botDemand) fillFromRows() {
	d.Domestic, d.Overseas, d.Live = nil, nil, map[string]bool{}
	listed := map[string]bool{}
	for _, row := range d.V2 {
		if !listed[row.ID] {
			listed[row.ID] = true
			if row.Tuple.Market == "kr" {
				d.Domestic = append(d.Domestic, row.Entry)
			} else {
				d.Overseas = append(d.Overseas, row.Entry)
			}
		}
		d.Live[row.ID] = d.Live[row.ID] || row.Tuple.Tier == tierLiveRequired
	}
}

// Reason a tuple is kept out of the plan although the file is valid.
const reasonSessionAxisUnavailable = "session_axis_unavailable"

// sessionFeedAxis is the physical domestic axis a market_session reads.
var sessionFeedAxis = map[string]string{"j": "krx", "nx": "nxt", "un": "unified"}

// servedBy splits a valid schema-2 demand by what this feed can carry. A feed
// runs one domestic axis (its mode), so a required tuple whose session reads
// another axis would never get its series written: it is returned as unserved
// (never planned, never merged into a servable tuple of the same symbol) and
// the caller reports it. US sessions share the listing's one series.
func (d botDemand) servedBy(feedMode string) (served botDemand, unserved []demandRow) {
	if d.V2 == nil {
		return d, nil
	}
	served = botDemand{V2: []demandRow{}}
	for _, row := range d.V2 {
		axis := sessionFeedAxis[row.Tuple.Session]
		if row.Tuple.Market == "kr" && axis != "" && axis != feedMode {
			unserved = append(unserved, row)
			continue
		}
		served.V2 = append(served.V2, row)
	}
	served.fillFromRows()
	return served, unserved
}

// LoadBotDemand returns domestic codes, overseas EXCH:SYMBOL entries and the
// live flags keyed by the same strings. A file that cannot be trusted yields an
// empty demand here; the feed's own loader keeps the last valid demand instead
// (Feed.loadDemandInputs).
func LoadBotDemand(path string) (domestic, overseas []string, live map[string]bool) {
	demand, err := ReadBotDemand(path)
	if err != nil {
		log.Printf("bot demand %s: %v; ignored", path, err)
		return nil, nil, map[string]bool{}
	}
	return demand.Domestic, demand.Overseas, demand.Live
}

// demandLookup holds the lookup tables built at connect time.
type demandLookup struct {
	domestic map[string]Symbol // KRX master (routing + market), by code
	manifest map[string]Symbol // US manifest, by ticker (decides the exchange)
	// manifestLoaded is false when the manifest could not be read or is off; a
	// loaded but empty manifest is still loaded (non-nil slice).
	manifestLoaded bool
}

func newDemandLookup(domestic, manifest []Symbol) demandLookup {
	lookup := demandLookup{domestic: map[string]Symbol{}, manifest: map[string]Symbol{}, manifestLoaded: manifest != nil}
	for _, symbol := range domestic {
		lookup.domestic[symbol.Shcode] = symbol
	}
	for _, symbol := range manifest {
		lookup.manifest[symbol.Shcode] = symbol
	}
	return lookup
}

// resolveOverseas resolves EXCH:SYMBOL entries from user data (watchlist, bots).
// The loaded US manifest decides the exchange and wins over the stored one. A
// ticker the loaded manifest does not list is never guessed: it is returned in
// unknown ("us:TICKER") and not subscribed. Only when no manifest is loaded
// (read failure or LS_FEED_OVERSEAS_UNIVERSE=off) an entry whose stored exchange
// is a recognized one is subscribed as stored; an entry with an empty or
// unrecognized exchange is unknown.
func (l demandLookup) resolveOverseas(entries []string) (out []Symbol, unknown []string) {
	seen := map[string]bool{}
	missing := map[string]bool{}
	for _, entry := range entries {
		exchange, ticker := splitOverseasEntry(entry)
		if ticker == "" {
			continue
		}
		if m, ok := l.manifest[ticker]; ok {
			if code, _, known := overseasExchange(exchange); known && code != strings.TrimSpace(m.RealtimeKey)[:2] {
				log.Printf("us manifest: %s 조회 축 %q -> %q (마스터 우선)", m.Shcode,
					code, strings.TrimSpace(m.RealtimeKey))
			}
			if !seen[m.RealtimeKey] {
				seen[m.RealtimeKey] = true
				out = append(out, m)
			}
			continue
		}
		if !l.manifestLoaded {
			if parsed := ParseOverseasSymbols([]string{entry}); len(parsed) == 1 {
				if !seen[parsed[0].RealtimeKey] {
					seen[parsed[0].RealtimeKey] = true
					out = append(out, parsed[0])
				}
				continue
			}
		}
		if !missing[ticker] {
			missing[ticker] = true
			unknown = append(unknown, "us:"+ticker)
		}
	}
	return out, unknown
}

// sessionSpec is one websocket session the plan may fill. Key is "ls:<n>"
// (0 = order key) or "kis:<n>" (F1 B). Budget counts registrations; the
// system session's budget already excludes its market-wide rows. A KIS
// session subscribes the orderbook only for live-bot domestic symbols (D6).
// UC-1 keeps KIS account notices but assigns US market data only to LS.
type sessionSpec struct {
	Key        string
	Budget     int
	Provider   string // providerLS when empty
	Reserved   int    // non-symbol registrations on this session
	NoticeOnly bool   // KIS market-data gate does not close an account notice session
}

func (spec sessionSpec) isKIS() bool { return spec.Provider == providerKIS }

// cost is the registrations symbol takes on this session, or -1 when the
// session cannot carry it.
func (spec sessionSpec) cost(symbol Symbol, live bool, kinds []string, mode string) int {
	if spec.NoticeOnly {
		return -1
	}
	if spec.isKIS() && isOverseasSymbol(symbol) {
		return -1 // UC-1: no KIS US quote or trade, including pinned/overflow demand
	}
	if !spec.isKIS() {
		// LS 호가 방식 B: the orderbook only for live-bot symbols; desks use the
		// reserved slots outside the budget.
		return len(SubscriptionsFor(symbol, lsKinds(kinds, live), mode))
	}
	subs := kisSubscriptionsFor(symbol, live, false)
	if len(subs) == 0 {
		return -1
	}
	return len(subs)
}

type sessionPlan struct {
	Spec          sessionSpec
	Symbols       []Symbol
	Registrations int
	Rows          []plannedRegistration
}

type demandPlan struct {
	Symbols        []Symbol // every subscribed symbol, session order
	Sessions       []sessionPlan
	OverflowTuples []demandTuple
	Overflow       []string // identities that did not fit
	Unknown        []string // kr:/us: demand absent from the KRX master or the loaded US manifest
	Registrations  int      // symbol session 0's registrations, system rows included
	Wanted         int      // distinct symbols demanded
	PinnedMissed   []string // pinned to a key that has no session with room
	// Conflicts are schema-2 rows whose confirmed listing disagrees with the
	// KRX master / US manifest. They are not subscribed (they are also in
	// Unknown): the series a bot reads is keyed by its confirmed listing, which
	// the feed would never write.
	Conflicts []string
}

type demandCandidate struct {
	symbol Symbol
	key    string // kr:CODE | us:TICKER
}

// planSubscriptions keeps the single-session form used by A0-min callers.
func planSubscriptions(lookup demandLookup, in demandInputs, kinds []string, mode string, systemRegistrations int) demandPlan {
	return planSessions(lookup, in, kinds, mode, systemRegistrations,
		[]sessionSpec{{Key: "ls:0", Budget: lsSessionSubscriptionBudget}}, nil)
}

// planSessions orders demand by priority, drops duplicates and fills KIS
// before LS for domestic symbols. Session indices keep the LS system session
// at 0. A symbol pinned to a key (user move, F1 A1) goes to that key's
// sessions first; if none has room it falls back to any session and is
// reported. Session 0 carries systemRegistrations market-wide rows.
func planSessions(lookup demandLookup, in demandInputs, kinds []string, mode string, systemRegistrations int, sessions []sessionSpec, pins map[string]string) demandPlan {
	plan := demandPlan{}
	for i, spec := range sessions {
		used := 0
		if i == 0 {
			used = systemRegistrations
		} else {
			used = spec.Reserved
		}
		plan.Sessions = append(plan.Sessions, sessionPlan{Spec: spec, Registrations: used})
	}
	unknown := map[string]bool{}
	domestic := func(codes []string, wantLive *bool) []demandCandidate {
		out := []demandCandidate{}
		for _, code := range codes {
			key := "kr:" + code
			if wantLive != nil && in.botLive[key] != *wantLive {
				continue
			}
			symbol, ok := lookup.domestic[code]
			if !ok {
				if !unknown[code] {
					unknown[code] = true
					plan.Unknown = append(plan.Unknown, code)
				}
				continue
			}
			out = append(out, demandCandidate{symbol: symbol, key: key})
		}
		return out
	}
	overseas := func(entries []string, wantLive *bool) []demandCandidate {
		out := []demandCandidate{}
		resolved, missing := lookup.resolveOverseas(entries)
		for _, id := range missing {
			if !unknown[id] {
				unknown[id] = true
				plan.Unknown = append(plan.Unknown, id)
			}
		}
		for _, symbol := range resolved {
			key := "us:" + symbol.Shcode
			if wantLive != nil && in.botLive[key] != *wantLive {
				continue
			}
			out = append(out, demandCandidate{symbol: symbol, key: key})
		}
		return out
	}
	yes, no := true, false
	var deskCandidates []demandCandidate
	for _, id := range sortedDeskIDs(in.desk) {
		if strings.HasPrefix(id, "kr:") {
			deskCandidates = append(deskCandidates, domestic([]string{strings.TrimPrefix(id, "kr:")}, nil)...)
		} else if symbol, ok := lookup.manifest[strings.TrimPrefix(id, "us:")]; ok {
			// The desk export carries no exchange. Only the master can resolve it.
			deskCandidates = append(deskCandidates, demandCandidate{symbol: symbol, key: id})
		}
	}
	tiers := [][]demandCandidate{
		append(domestic(in.botDomestic, &yes), overseas(in.botOverseas, &yes)...),
		append(domestic(in.watchDomestic, nil), overseas(in.watchOverseas, nil)...),
		append(domestic(in.botDomestic, &no), overseas(in.botOverseas, &no)...),
		deskCandidates,
	}
	if in.v2 != nil {
		// Schema 2 ranks by the row's explicit tier: live_required >
		// dry_required > watchlist (the feed's own watchlists first) >
		// non_required_holding, then the expiring desk demand.
		v2Tier := func(tier string) []demandCandidate {
			out := []demandCandidate{}
			for _, row := range in.v2 {
				if row.Tuple.Tier != tier {
					continue
				}
				var found []demandCandidate
				if row.Tuple.Market == "kr" {
					found = domestic([]string{row.Entry}, nil)
				} else {
					found = overseas([]string{row.Entry}, nil)
				}
				for _, candidate := range found {
					if row.Tuple.Listing != "" && candidate.symbol.Market != row.Tuple.Listing {
						plan.Conflicts = append(plan.Conflicts, row.Tuple.String()+" master="+candidate.symbol.Market)
						id := strings.TrimPrefix(row.ID, "kr:")
						if !unknown[id] {
							unknown[id] = true
							plan.Unknown = append(plan.Unknown, id)
						}
						continue
					}
					out = append(out, candidate)
				}
			}
			return out
		}
		tiers = [][]demandCandidate{
			v2Tier(tierLiveRequired),
			v2Tier(tierDryRequired),
			append(append(domestic(in.watchDomestic, nil), overseas(in.watchOverseas, nil)...), v2Tier(tierWatchlist)...),
			v2Tier(tierNonRequiredHolding),
			deskCandidates,
		}
	}
	// A ticker another demand source (e.g. a bot with a stored exchange) makes
	// subscribable is not unknown just because one source lacked an exchange.
	wanted := map[string]bool{}
	for _, tier := range tiers {
		for _, candidate := range tier {
			wanted[candidate.key] = true
		}
	}
	kept := plan.Unknown[:0]
	for _, id := range plan.Unknown {
		if !strings.HasPrefix(id, "us:") || !wanted[id] {
			kept = append(kept, id)
		}
	}
	plan.Unknown = kept
	fits := func(index int, candidate demandCandidate) (int, bool) {
		cost := plan.Sessions[index].Spec.cost(candidate.symbol, in.botLive[candidate.key], kinds, mode)
		return cost, cost > 0 && plan.Sessions[index].Registrations+cost <= plan.Sessions[index].Spec.Budget
	}
	place := func(index int, symbol Symbol, cost int) {
		plan.Sessions[index].Registrations += cost
		plan.Sessions[index].Symbols = append(plan.Sessions[index].Symbols, symbol)
	}
	seen := map[string]bool{}
	for _, tier := range tiers {
		for _, candidate := range tier {
			if seen[candidate.key] {
				continue
			}
			seen[candidate.key] = true
			plan.Wanted++
			target, cost := -1, 0
			if pinned := pins[candidate.key]; pinned != "" {
				for index := range plan.Sessions {
					if plan.Sessions[index].Spec.Key != pinned {
						continue
					}
					if c, ok := fits(index, candidate); ok {
						target, cost = index, c
						break
					}
				}
				if target < 0 {
					plan.PinnedMissed = append(plan.PinnedMissed, candidate.key)
				}
			}
			if target < 0 {
				for _, kisFirst := range []bool{true, false} {
					for index, session := range plan.Sessions {
						if session.Spec.isKIS() != kisFirst {
							continue
						}
						if c, ok := fits(index, candidate); ok {
							target, cost = index, c
							break
						}
					}
					if target >= 0 {
						break
					}
				}
			}
			if target < 0 {
				plan.Overflow = append(plan.Overflow, candidate.key)
				continue
			}
			place(target, candidate.symbol, cost)
		}
	}
	for _, session := range plan.Sessions {
		plan.Symbols = append(plan.Symbols, session.Symbols...)
	}
	if len(plan.Sessions) > 0 {
		plan.Registrations = plan.Sessions[0].Registrations
	}
	return plan
}

const defaultAssignmentPath = "/app/data/shared/market-feed/subscription-assignments.json"

// defaultDeskDemandPath is written by the gateway while a desk has an orderbook
// open (F1 D3); entries expire on their own.
const defaultDeskDemandPath = "/app/data/shared/market-feed/desk-orderbook-demand.json"

type deskDemandFile struct {
	SchemaVersion int               `json:"schema_version"`
	Symbols       map[string]string `json:"symbols"` // kr:CODE|us:TICKER -> expires_at
	Leases        []deskDemandLease `json:"leases"`
}

// LoadDeskOrderbookDemand returns the unexpired desk orderbook symbols with
// their expiry. A missing or unreadable file means no desk demand.
func LoadDeskOrderbookDemand(path string, now time.Time) map[string]time.Time {
	return readDeskDemand(path).activeSymbols(now)
}

func readDeskDemand(path string) deskDemandFile {
	raw, err := os.ReadFile(strings.TrimSpace(path))
	var file deskDemandFile
	if err != nil || json.Unmarshal(raw, &file) != nil || file.SchemaVersion != 1 {
		return deskDemandFile{}
	}
	return file
}

func (file deskDemandFile) activeSymbols(now time.Time) map[string]time.Time {
	out := map[string]time.Time{}
	for id, value := range file.Symbols {
		until, err := time.Parse(time.RFC3339, value)
		if err != nil || !until.After(now) {
			continue
		}
		if strings.HasPrefix(id, "kr:") || strings.HasPrefix(id, "us:") {
			out[id] = until
		}
	}
	return out
}

type assignmentFile struct {
	SchemaVersion int               `json:"schema_version"`
	Assignments   map[string]string `json:"assignments"` // kr:CODE|us:TICKER -> ls:<n>|kis:<n>
}

// LoadAssignments reads user moves written by the gateway. Missing or
// malformed files mean no pins; the feed never guesses a key.
func LoadAssignments(path string) map[string]string {
	raw, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return nil
	}
	var file assignmentFile
	if json.Unmarshal(raw, &file) != nil || file.SchemaVersion != 1 {
		log.Printf("subscription assignments %s: unreadable or unknown schema; ignored", path)
		return nil
	}
	out := make(map[string]string, len(file.Assignments))
	for symbol, key := range file.Assignments {
		symbol, key = strings.TrimSpace(symbol), strings.TrimSpace(key)
		if (strings.HasPrefix(key, "ls:") || strings.HasPrefix(key, "kis:")) && (strings.HasPrefix(symbol, "kr:") || strings.HasPrefix(symbol, "us:")) {
			out[symbol] = key
		}
	}
	return out
}
