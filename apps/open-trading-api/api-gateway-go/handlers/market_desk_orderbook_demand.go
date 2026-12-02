package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v2"
)

const deskOrderbookDemandTTL = 90 * time.Second

var deskTickerPattern = regexp.MustCompile(`^[A-Z][A-Z0-9.\-]{0,11}$`)

type deskDemandLease struct {
	registered bool
	TabID      string    `json:"tab_id"`
	StreamID   string    `json:"stream_id"`
	Seq        uint64    `json:"lease_seq"`
	Market     string    `json:"market"`
	Axis       string    `json:"axis"`
	Selected   string    `json:"selected_code"`
	Orderbook  bool      `json:"orderbook"`
	Sidebar    []string  `json:"sidebar_codes"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type deskOrderbookDemandFile struct {
	SchemaVersion int               `json:"schema_version"`
	Symbols       map[string]string `json:"symbols"`
	Leases        []deskDemandLease `json:"leases,omitempty"`
}

type deskDemandState struct {
	until  map[string]time.Time
	leases map[string]deskDemandLease
	dirty  bool
}

var deskOrderbookDemand = struct {
	mu    sync.Mutex
	paths map[string]*deskDemandState
}{paths: map[string]*deskDemandState{}}

var deskLeaseSeq atomic.Uint64

func realtimeDeskDemandPath(d *Deps) string {
	return filepath.Join(defaultDataRootValue(d.DataRoot), "shared", "market-feed", "desk-orderbook-demand.json")
}

func deskSymbolID(code string) string {
	switch {
	case realtimeSymbolIDPattern.MatchString("kr:" + code):
		return "kr:" + code
	case deskTickerPattern.MatchString(code):
		return "us:" + code
	}
	return ""
}

// The pre-6B-3 Rust stream client sends both identity headers and
// rejects unfamiliar named SSE events. EventSource sends neither header.
func internalRealtimeCaller(c *fiber.Ctx, continuity bool) bool {
	return continuity || strings.EqualFold(strings.TrimSpace(c.Get("X-MTD-Internal-Caller")), "watch-bot") ||
		(c.Get("X-User-Id") != "" && c.Get("X-Trade-Mode") != "" && c.Get("Accept") != "text/event-stream")
}

func deskStreamLease(c *fiber.Ctx, route realtimeRead, orderbook, internal bool) *deskDemandLease {
	if internal {
		return nil
	}
	tab := strings.TrimSpace(c.Query("tab_id"))
	selected := normalizeRealtimeCode(c.Query("selected_code"))
	if selected == "" && orderbook && len(route.codes) > 0 {
		selected = route.codes[0]
	}
	market := route.market
	if market == "" {
		market, _, _ = strings.Cut(deskSymbolID(route.codes[0]), ":")
	}
	if market != "kr" && market != "us" {
		return nil
	}
	var stream [16]byte
	if _, err := rand.Read(stream[:]); err != nil {
		log.Printf("desk stream ID generation failed: %v", err)
		return nil
	}
	id := hex.EncodeToString(stream[:])
	if tab == "" {
		tab = id
	}
	if selected != "" && deskSymbolID(selected) != market+":"+selected {
		selected = ""
	}
	sidebar := parseRealtimeCodes(c.Query("sidebar_codes"))
	if len(sidebar) == 0 && !orderbook {
		sidebar = route.codes
	}
	axis := route.venue
	if market == "us" {
		axis = route.session
	}
	return &deskDemandLease{
		TabID: strings.Clone(tab), StreamID: id, Seq: deskLeaseSeq.Add(1), Market: market,
		Axis: axis, Selected: selected, Orderbook: orderbook, Sidebar: sidebar,
	}
}

func (lease *deskDemandLease) update(d *Deps, now time.Time, release bool) {
	updateDeskDemand(d, now, func(state *deskDemandState) {
		stored, exists := state.leases[lease.TabID]
		switch {
		case release:
			if exists && stored.StreamID == lease.StreamID {
				delete(state.leases, lease.TabID)
				state.dirty = true
			}
		case exists && stored.Seq > lease.Seq || !exists && lease.registered:
			return
		case !exists || stored.StreamID != lease.StreamID || stored.ExpiresAt.Sub(now) <= deskOrderbookDemandTTL/2:
			lease.ExpiresAt = now.Add(deskOrderbookDemandTTL)
			state.leases[lease.TabID] = *lease
			state.dirty = true
		}
		lease.registered = true
	})
}

func noteDeskOrderbookDemand(d *Deps, codes []string) {
	if d == nil {
		return
	}
	now := time.Now()
	updateDeskDemand(d, now, func(state *deskDemandState) {
		for _, code := range codes {
			id := deskSymbolID(code)
			if id != "" && state.until[id].Sub(now) < deskOrderbookDemandTTL/2 {
				state.until[id] = now.Add(deskOrderbookDemandTTL)
				state.dirty = true
			}
		}
	})
}

// Persist the v1 view and the leases under the same lock. A failed rename
// leaves the in-memory change dirty, so the next heartbeat retries the write.
func updateDeskDemand(d *Deps, now time.Time, update func(*deskDemandState)) {
	path := realtimeDeskDemandPath(d)
	deskOrderbookDemand.mu.Lock()
	defer deskOrderbookDemand.mu.Unlock()
	state := deskOrderbookDemand.paths[path]
	if state == nil {
		state = &deskDemandState{until: map[string]time.Time{}, leases: map[string]deskDemandLease{}}
		deskOrderbookDemand.paths[path] = state
	}
	update(state)
	for id, until := range state.until {
		if !until.After(now) {
			delete(state.until, id)
			state.dirty = true
		}
	}
	for tab, lease := range state.leases {
		if !lease.ExpiresAt.After(now) {
			delete(state.leases, tab)
			state.dirty = true
		}
	}
	if !state.dirty {
		return
	}
	file := deskOrderbookDemandFile{SchemaVersion: 1, Symbols: map[string]string{}}
	for id, until := range state.until {
		file.Symbols[id] = until.UTC().Format(time.RFC3339)
	}
	for _, lease := range state.leases {
		file.Leases = append(file.Leases, lease)
		if !lease.Orderbook || lease.Selected == "" {
			continue
		}
		id := lease.Market + ":" + lease.Selected
		expiry := lease.ExpiresAt.UTC().Format(time.RFC3339)
		if expiry > file.Symbols[id] {
			file.Symbols[id] = expiry
		}
	}
	sort.Slice(file.Leases, func(i, j int) bool { return file.Leases[i].TabID < file.Leases[j].TabID })
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err == nil {
		err = writeJSONAtomically(path, file)
	}
	if err != nil {
		log.Printf("desk orderbook demand write failed: %v", err)
		return
	}
	state.dirty = false
}
