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
// shard will actually send, so KRX mode (per-symbol VI_) is covered without a
// separate rule.
//
// Demand, highest priority first: live-bot symbols, watchlist symbols, dry-run
// bot symbols. Symbols that
// do not fit are reported as overflow instead of being sent. The KRX master
// (t8436) and the US manifest remain lookup tables only — market routing and
// exchange correction — never subscription sources.

import (
	"encoding/json"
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

// botDemandFile is written by core-engine (watch_bot demand export). The feed
// cannot read the job store: its only mount is data/shared, read-only.
type botDemandFile struct {
	SchemaVersion int `json:"schema_version"`
	Symbols       []struct {
		Market   string `json:"market"`
		Code     string `json:"code"`
		Exchange string `json:"exchange"`
		Symbol   string `json:"symbol"`
		Live     bool   `json:"live"`
	} `json:"symbols"`
}

// LoadBotDemand returns domestic codes, overseas EXCH:SYMBOL entries and the
// live flags keyed by the same strings. A missing or malformed file is an empty
// demand, never an error: the watchlist must keep streaming. Universe codes
// ("@...") are skipped — they are being removed and never expand here.
func LoadBotDemand(path string) (domestic, overseas []string, live map[string]bool) {
	live = map[string]bool{}
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil, live
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, live
	}
	var file botDemandFile
	if json.Unmarshal(raw, &file) != nil || file.SchemaVersion != 1 {
		log.Printf("bot demand %s: unreadable or unknown schema; ignored", path)
		return nil, nil, live
	}
	seen := map[string]bool{}
	for _, item := range file.Symbols {
		switch strings.ToLower(strings.TrimSpace(item.Market)) {
		case "kr":
			if strings.HasPrefix(strings.TrimSpace(item.Code), "@") {
				continue
			}
			code := normalizeDomesticCode(item.Code)
			if code == "" {
				continue
			}
			key := "kr:" + code
			if !seen[key] {
				seen[key] = true
				domestic = append(domestic, code)
			}
			live[key] = live[key] || item.Live
		case "us":
			symbol := strings.ToUpper(strings.TrimSpace(item.Symbol))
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
				overseas = append(overseas, entry)
			}
			live[key] = live[key] || item.Live
		}
	}
	return domestic, overseas, live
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
}

type demandPlan struct {
	Symbols       []Symbol // every subscribed symbol, session order
	Sessions      []sessionPlan
	Overflow      []string // identities that did not fit
	Unknown       []string // kr:/us: demand absent from the KRX master or the loaded US manifest
	Registrations int      // symbol session 0's registrations, system rows included
	Wanted        int      // distinct symbols demanded
	PinnedMissed  []string // pinned to a key that has no session with room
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
}

// LoadDeskOrderbookDemand returns the unexpired desk orderbook symbols with
// their expiry. A missing or unreadable file means no desk demand.
func LoadDeskOrderbookDemand(path string, now time.Time) map[string]time.Time {
	raw, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return nil
	}
	var file deskDemandFile
	if json.Unmarshal(raw, &file) != nil || file.SchemaVersion != 1 {
		return nil
	}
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
