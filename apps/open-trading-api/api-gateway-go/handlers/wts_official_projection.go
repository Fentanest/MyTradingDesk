package handlers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The projection retains date-only evidence. Session/candle consumers separately
// require the replayed schedule; no wire kind or boolean grants admission.
func wtsOfficialRow(c *officialCalendar, venue, date string, now time.Time) wtsDay {
	e := c.ledgerEntry(venue, date, now)
	e.Proof.SourceRefs = []string{"wts:official-generation", "wts:official-row"}
	e.Proof.SourceRowHashes = []string{osText(c.Doc["generation_sha256"]), oh(e.Proof.Official.Entry)}
	status := "unknown"
	if e.State == calendarConfirmedOpen || e.State == calendarRuleOpen {
		status = "open"
	} else if e.State == calendarConfirmedClosed || e.State == calendarRuleClosed {
		status = "closed"
	}
	if e.State == calendarUnverified {
		e.Proof.ProofID = oh([]any{c.Doc["generation_sha256"], venue, date, "unknown"})
	}
	if status == "open" && e.Venue == "nxt" && !wtsOfficialOrdinary(e) && len(oa(e.Proof.Official.Entry["windows"])) > 0 {
		cslot, err := loadSlotContract()
		if err == nil {
			b := &boundaryOverrides{Timezone: "Asia/Seoul", ContractSHA256: cslot.hash}
			_ = json.Unmarshal(oj(e.Proof.Official.Entry["windows"]), &b.Windows)
			b.ProofID = boundaryProofID("kr", e.Venue, e.Date, b, e.Proof.SourceRefs, e.Proof.SourceRowHashes)
			e.BoundaryOverrides = b
			status = "special_open"
		}
	}
	return wtsDay{status, e}
}

// A published generation is immutable until its file is replaced. Replaying it
// re-reads every reviewed raw source, re-runs the semantic parsers and rebuilds
// every row, so the result is reused across readers instead of per call. A
// cached result is returned only while every file the replay observed still has
// the same identity; a new generation (or any changed raw input, contract or
// fixture) falls through to a full replay. That keeps stale calendar data from
// being served after an input changes.
const officialReplayCacheLimit = 4

var officialReplays = struct {
	mu    sync.Mutex
	keys  []string
	items map[string]*officialCalendar
}{items: map[string]*officialCalendar{}}

func officialReplayKey(kind, root, dir, generation string) string {
	return kind + "\x00" + root + "\x00" + dir + "\x00" + generation
}

func officialReplayCached(key string) *officialCalendar {
	officialReplays.mu.Lock()
	defer officialReplays.mu.Unlock()
	c := officialReplays.items[key]
	if c == nil {
		return nil
	}
	for path, previous := range c.files {
		current, err := os.Stat(path)
		if previous == nil {
			if !os.IsNotExist(err) {
				return nil
			}
		} else if !sameWTSFile(previous, current) {
			return nil
		}
	}
	return c
}

func officialReplayStore(key string, c *officialCalendar) {
	officialReplays.mu.Lock()
	defer officialReplays.mu.Unlock()
	if _, ok := officialReplays.items[key]; !ok {
		officialReplays.keys = append(officialReplays.keys, key)
	}
	officialReplays.items[key] = c
	for len(officialReplays.keys) > officialReplayCacheLimit {
		delete(officialReplays.items, officialReplays.keys[0])
		officialReplays.keys = officialReplays.keys[1:]
	}
}

func wtsReadOfficialGeneration(root, h string) (*officialCalendar, error) {
	if !validCalendarHash(h) {
		return nil, fmt.Errorf("official generation hash")
	}
	key := officialReplayKey("generation", root, slotContractDir(), h)
	if c := officialReplayCached(key); c != nil {
		return c, nil
	}
	path := filepath.Join(root, "shared/wts-official/generations", h+".json")
	before, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	c, e := readOfficialCalendar(root, slotContractDir(), func(p string) ([]byte, error) {
		if p == filepath.Join(root, "shared/wts-official/official-calendar.json") {
			p = filepath.Join(root, "shared/wts-official/generations", h+".json")
		}
		return os.ReadFile(p)
	})
	if e != nil {
		return nil, e
	}
	if c.Doc["generation_sha256"] != h {
		return nil, fmt.Errorf("official generation mismatch")
	}
	after, err := os.Stat(path)
	if err != nil || !sameWTSFile(before, after) {
		return nil, fmt.Errorf("official generation changed")
	}
	c.files[path] = after
	officialReplayStore(key, c)
	return c, nil
}
func (s *WTSCalendar) applyOfficial(d *wtsCalendarDocument, now time.Time) error {
	doc, e := wtsOfficialBootstrap(s.root)
	if e != nil {
		return e
	}
	c, e := wtsReadOfficialGeneration(s.root, osText(doc["generation_sha256"]))
	if e != nil {
		return e
	}
	rows := []wtsDay{}
	for _, r := range d.Entries {
		if r.Entry.Market != "kr" || wtsHistoricalEntry(r.Entry) {
			rows = append(rows, r)
		}
	}
	// A previously validated historical snapshot keeps its own evidence/limits.
	existing := map[[2]string]bool{}
	for _, r := range rows {
		if r.Entry.Market == "kr" {
			existing[[2]string{r.Entry.Venue, r.Entry.Date}] = true
		}
	}
	keys := [][2]string{}
	for k := range c.Entries {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i][0]+keys[i][1] < keys[j][0]+keys[j][1] })
	for _, k := range keys {
		if !existing[k] {
			rows = append(rows, wtsOfficialRow(c, k[0], k[1], now))
		}
	}
	d.OfficialGeneration = osText(c.Doc["generation_sha256"])
	d.SchemaVersion = 2
	// Readers replay these rows at the envelope clock, including subsecond verification times.
	d.GeneratedAt = now.UTC().Format(time.RFC3339Nano)
	d.Entries = rows
	return nil
}

// A current full ordinary schedule can reuse the established order/auction
// declaration. Partial historical/special schedules do not authorize its gaps.
func wtsOfficialOrdinary(e marketCalendarLedgerEntry) bool {
	if !officialAdmitted(e) || !strings.HasSuffix(e.State, "open") {
		return false
	}
	ws := oa(e.Proof.Official.Entry["windows"])
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), "domestic-session-contract.json"))
	if err != nil {
		return false
	}
	var declaration officialObject
	if json.Unmarshal(raw, &declaration) != nil {
		return false
	}
	var want any
	_ = json.Unmarshal(oj(wtsOrdinaryWindows(declaration, e.Venue, e.Date)), &want)
	return oe(ws, want)
}
func wtsOrdinaryWindows(d officialObject, venue, date string) []boundaryWindow {
	b := oc(d["boundaries"])
	selector := oo(d["effective_selector"])
	legacy := false
	if rules := oa(selector["rules"]); len(rules) == 1 {
		legacy = date < strings.ReplaceAll(osText(oo(rules[0])["effective_from"]), "-", "")
	}
	if legacy {
		for k, v := range oo(oo(selector["legacy_overrides"])["boundaries"]) {
			b[k] = v
		}
	}
	clock := func(k string) string {
		n, _ := b[k].(float64)
		s := int(n)
		return fmt.Sprintf("%02d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	want := []boundaryWindow{}
	for _, v := range oa(oo(d["official_windows"])[venue]) {
		w := oo(v)
		code := osText(w["code"])
		if venue == "krx" && (code == "opening_auction" || code == "closing_auction" || code == "pre_offhours_close") {
			continue
		}
		if venue == "nxt" && code != "pre" && code != "main" && code != "after_execution" {
			continue
		}
		start, end := osText(w["start_boundary"]), osText(w["end_boundary"])
		if venue == "krx" && code == "regular" {
			end = "krx_session_close"
		}
		if venue == "krx" && code == "krx_aftermarket" && legacy {
			old := oo(oo(selector["legacy_overrides"])["krx_window"])
			code, start, end = osText(old["code"]), osText(old["start_boundary"]), osText(old["end_boundary"])
		}
		want = append(want, boundaryWindow{WindowCode: code, Start: clock(start), End: clock(end)})
	}
	return want
}

func wtsOfficialReadiness(reader *WTSCalendar) officialObject {
	snapshot, hasImport, e := reader.readinessSnapshot()
	if e != nil {
		return officialObject{"status": "unavailable", "reason": e.Error()}
	}
	if hasImport {
		rows, unverified := 0, 0
		stale := false
		for _, e := range snapshot.(wtsCalendarSnapshot) {
			if mcalTagged(e) {
				rows++
				if e.State == calendarUnverified {
					unverified++
				}
				stale = stale || mcalHealth(e, time.Now())["stale"] == true
			}
		}
		return officialObject{"status": "ready", "evidence_scope": mcalProofKind, "import_rows": rows, "unverified_rows": unverified, "stale": stale}
	}
	raw, e := os.ReadFile(reader.path())
	if e != nil {
		return officialObject{"status": "unavailable"}
	}
	var d wtsCalendarDocument
	if json.Unmarshal(raw, &d) != nil || d.SchemaVersion != 2 {
		return officialObject{"status": "legacy", "schema_version": d.SchemaVersion}
	}
	c, e := wtsReadOfficialGeneration(reader.root, d.OfficialGeneration)
	if e != nil {
		return officialObject{"status": "unavailable", "reason": e.Error()}
	}
	now := time.Now()
	date := now.In(kstZone).Format("20060102")
	return officialObject{"status": "ready", "schema_version": 2, "generation_sha256": d.OfficialGeneration, "producer_revision": c.Doc["producer_revision"], "coverage": c.Doc["coverage"], "last_attempt": c.Status["last_attempt"], "last_success": c.Status["last_success"], "krx": c.decision("krx", date, now), "nxt": c.decision("nxt", date, now)}
}

func wtsOfficialHealth(e marketCalendarLedgerEntry, now time.Time) officialObject {
	if e.Proof.Official == nil {
		return nil
	}
	p := e.Proof.Official
	out := oc(p.health)
	if out == nil {
		out = officialObject{}
	}
	proof := oo(p.Entry["proof"])
	at, err := time.Parse(time.RFC3339Nano, osText(proof["last_verified_at"]))
	if err == nil {
		out["as_of"] = proof["last_verified_at"]
		out["age_seconds"] = int64(now.Sub(at).Seconds())
		out["stale"] = now.Sub(at) > 24*time.Hour
	}
	out["generation_sha256"], out["evidence_scope"] = p.Generation, "published_schedule"
	return out
}
