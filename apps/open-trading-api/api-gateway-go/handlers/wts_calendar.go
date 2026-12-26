package handlers

// SPLIT P2: one gateway-owned artifact, independent of the candle ledger.
// The embedded annual table is reviewed source data, never a weekday fallback
// outside its year. Special dates carry only positively established windows.
import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/wireutil"
)

// 2026/2027 표 주석: 조기 core 종료 13:00/late 종료 17:00은 현행 달력 각주,
// https://www.nyse.com/trade/hours-calendars . late 시작은 Rule 7.34-E(a)(3)의
// core 종료 직후 시작 설명과 결합한 해석이다(확인 2026-10-04, PDF 2–3쪽):
// https://www.nyse.com/publicdocs/nyse/markets/nyse-arca/rule-filings/federal-registers/2025/%28SR-NYSEARCA-2024-89%29_34-102400.pdf
// 문서의 제안 확장 시간표를 현행 시간표로 적용하지 않는다.
//
//go:embed wts-calendar-2026.json
var wtsOfficialJSON []byte

//go:embed wts-calendar-2027.json
var wtsOfficial2027JSON []byte

type wtsDay struct {
	Status string                    `json:"status"`
	Entry  marketCalendarLedgerEntry `json:"entry"`
}

// D3: KIS confirms the date; the reviewed WTS table establishes that it is
// ordinary. Keep that schedule distinct from legacy date-only candle evidence.
// Special/unknown dates never get this proof kind or regain ordinary windows.
const wtsKISOrdinaryProof = "wts-kis-ordinary-v1"

func wtsOrdinaryKR(e marketCalendarLedgerEntry) bool {
	return wtsOfficialOrdinary(e) || (wtsHistoricalEntry(e) && e.State == calendarConfirmedOpen && e.Source == wtsHistorySource+"+official-schedule" && e.BoundaryOverrides == nil) || e.Market == "kr" && (e.Venue == "krx" || e.Venue == "nxt") &&
		e.State == calendarConfirmedOpen && e.Basis == "confirmed" &&
		e.Source == "wts:official-calendar+kis:CTCA0903R/opnd_yn" &&
		e.Proof.Kind == wtsKISOrdinaryProof && e.BoundaryOverrides == nil
}

type wtsCalendarDocument struct {
	SchemaVersion         int      `json:"schema_version"`
	OfficialGeneration    string   `json:"official_generation,omitempty"`
	FrozenHistorySHA256   string   `json:"frozen_history_sha256,omitempty"`
	PreviousImportBundles []string `json:"previous_import_bundles,omitempty"`
	ContractSHA256        string   `json:"contract_sha256"`
	GeneratedAt           string   `json:"generated_at"`
	Entries               []wtsDay `json:"entries"`
}
type wtsOfficialTable struct {
	SchemaVersion int               `json:"schema_version"`
	Year          int               `json:"year"`
	Sources       map[string]string `json:"sources"`
	KRClosed      []string          `json:"kr_closed"`
	USClosed      []string          `json:"us_closed"`
	USEarlyClose  map[string]string `json:"us_early_close"`
	Special       map[string]struct {
		Status     string           `json:"status"`
		Windows    []boundaryWindow `json:"windows"`
		Suppressed []string         `json:"suppressed_windows"`
	} `json:"special"`
}

// WTSCalendar implements the existing input seam. Orders and the feed endpoint
// keep their projection/guard code; neither reads the old market-ledger file.
type WTSCalendar struct {
	collecting      atomic.Bool
	publishedImport atomic.Bool
	collector       *MarketCalendarService
	importer        *mcalImporter
	officialFetch   wtsOfficialFetch // nil uses the existing public transport
	root            string
	mu              sync.Mutex
	cacheGen        uint64 // guarded by mu; advances on every pointer change
	// loadMu is the single-flight owner of the request-path fallback replay, so
	// concurrent requests after an unforeseen change share one 38 MB read.
	loadMu sync.Mutex
	// prepared is the generation already evaluated at the published generation's
	// importExpires. The date boundary swaps it in instead of replaying the file.
	prepared atomic.Pointer[wtsPreparedGeneration]
	// One fully validated generation, immutable after publication. Disk reads
	// and row revalidation run off-lock; mu only reads or swaps this pointer, so
	// a request never waits behind another request's 38 MB re-read.
	*wtsSnapshotCache
}

// wtsPreparedGeneration is a validated generation built with its clock at the
// boundary where the published generation expires. It is published by
// storeCacheIf from the generation it was built for, and only once the expiry
// instant is reached: before it, "today" still belongs to the old market day.
type wtsPreparedGeneration struct {
	gen    uint64
	expiry time.Time
	cache  *wtsSnapshotCache
}

// wtsSnapshotCache groups the validated artifact, its file identities and its
// freshness clocks. Build a new value to refresh; never mutate a published one.
type wtsSnapshotCache struct {
	info              os.FileInfo
	digest            string
	contractHash      string
	snapshot          wtsCalendarSnapshot
	hasImport         bool
	importFiles       map[string]os.FileInfo
	importExpires     time.Time
	hasOfficial       bool
	officialFiles     map[string]os.FileInfo
	officialCheckedAt time.Time
}

func NewWTSCalendar(dataRoot string) *WTSCalendar {
	return &WTSCalendar{root: defaultDataRootValue(dataRoot)}
}

// Reuse the process reader, including its file/proof/contract invalidation.
// A fresh reader per chart request replayed the entire calendar every time.
func wtsCalendarForDeps(d *Deps) *WTSCalendar {
	if d.WTSCalendar != nil {
		return d.WTSCalendar
	}
	return NewWTSCalendar(d.DataRoot)
}

func (s *WTSCalendar) path() string { return filepath.Join(s.root, "shared/wts-calendar.json") }
func (s *WTSCalendar) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	reader, err := s.sessionSnapshot()
	if err != nil {
		return marketCalendarLedgerEntry{}, err
	}
	return reader.MarketLiveEntry(market, venue, date)
}

type wtsCalendarSnapshot map[[3]string]marketCalendarLedgerEntry

func (s wtsCalendarSnapshot) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	e, ok := s[[3]string{market, venue, date}]
	if !ok || e.State == calendarUnverified {
		return marketCalendarLedgerEntry{}, fmt.Errorf("calendar_unverified")
	}
	if e.Proof.Official != nil {
		p := *e.Proof.Official
		p.Entry = oc(p.Entry)
		e.Proof.Official = &p
	}
	return e, nil
}
func sameWTSFile(a, b os.FileInfo) bool {
	if a == nil || b == nil || !os.SameFile(a, b) || a.Size() != b.Size() || !a.ModTime().Equal(b.ModTime()) {
		return false
	}
	x, xok := a.Sys().(*syscall.Stat_t)
	y, yok := b.Sys().(*syscall.Stat_t)
	return xok && yok && x.Ctim == y.Ctim && x.Mode == y.Mode
}
func (s *WTSCalendar) cachedSnapshot() (*wtsSnapshotCache, uint64) {
	if s == nil {
		return nil, 0
	}
	s.mu.Lock()
	cache, gen := s.wtsSnapshotCache, s.cacheGen
	s.mu.Unlock()
	return cache, gen
}

// storeCache is the authoritative publisher (refreshSnapshot, Start). It always
// advances the generation.
func (s *WTSCalendar) storeCache(cache *wtsSnapshotCache) {
	s.mu.Lock()
	s.wtsSnapshotCache = cache
	s.cacheGen++
	s.mu.Unlock()
}

// storeCacheIf publishes a request's off-lock load only if no newer generation
// was published and no receive started since that load began.
func (s *WTSCalendar) storeCacheIf(gen uint64, cache *wtsSnapshotCache) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cacheGen != gen || s.collecting.Load() {
		return false
	}
	s.wtsSnapshotCache = cache
	s.cacheGen++
	return true
}

func (c *wtsSnapshotCache) validAt(now time.Time) bool {
	if c == nil || c.snapshot == nil || now.Before(c.officialCheckedAt) {
		return false
	}
	return !c.hasImport || now.Before(c.importExpires)
}

func (s *WTSCalendar) sessionSnapshot() (LiveCalendarReader, error) {
	if s.collecting.Load() {
		// A receive is replacing the publication. Serve the last confirmed
		// generation without touching the files it is about to rewrite.
		cache, _ := s.cachedSnapshot()
		if !cache.validAt(time.Now()) {
			return nil, fmt.Errorf("wts_calendar_refreshing")
		}
		return cache.snapshot, nil
	}
	cache, err := s.snapshotAt(time.Now())
	if err != nil {
		return nil, err
	}
	return cache.snapshot, nil
}

// Readiness needs the import flag from the same validated generation as its
// snapshot. Both come from one immutable cache entry.
func (s *WTSCalendar) readinessSnapshot() (LiveCalendarReader, bool, error) {
	if s.collecting.Load() {
		cache, _ := s.cachedSnapshot()
		if !cache.validAt(time.Now()) {
			return nil, false, fmt.Errorf("wts_calendar_refreshing")
		}
		return cache.snapshot, cache.hasImport, nil
	}
	cache, err := s.snapshotAt(time.Now())
	if err != nil {
		return nil, false, err
	}
	return cache.snapshot, cache.hasImport, nil
}

// snapshotAt returns the generation valid at now. The published generation is
// still checked against the files it was read from on every call; only the
// replay behind a *known* expiry is avoided, by publishing the generation that
// was already evaluated at that expiry. Without one (unforeseen file/contract
// change) one request replays and the concurrent waiters reuse its publication.
func (s *WTSCalendar) snapshotAt(now time.Time) (*wtsSnapshotCache, error) {
	if p := s.prepared.Load(); p != nil && !now.Before(p.expiry) && now.Before(p.cache.importExpires) {
		_, gen := s.cachedSnapshot()
		// Keep the replay's own identity guards: the boundary swap must not
		// publish a generation whose artifact, contract or import inputs changed.
		info, statErr := os.Stat(s.path())
		c, contractErr := loadSlotContract()
		if p.gen == gen && statErr == nil && sameWTSFile(p.cache.info, info) &&
			contractErr == nil && c.hash == p.cache.contractHash && p.cache.officialCacheCurrentAt(now) &&
			mcalFilesCurrent(p.cache.importFiles) && s.storeCacheIf(gen, p.cache) {
			s.prepared.CompareAndSwap(p, nil)
			return p.cache, nil
		}
	}
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	cache, gen := s.cachedSnapshot()
	next, err := s.loadSnapshotAt(now)
	if err != nil {
		return nil, s.failedLoad(gen, err)
	}
	if next != cache {
		s.storeCacheIf(gen, next)
	}
	return next, nil
}

// A receive or a newer load can replace the publication between our stat and
// read. Only the exact observed generation may be invalidated, and only while
// no receive is in flight; otherwise the freshly published generation must
// survive. Outside a receive the error is the tamper signal.
func (s *WTSCalendar) failedLoad(gen uint64, err error) error {
	s.mu.Lock()
	if s.cacheGen == gen && !s.collecting.Load() {
		s.wtsSnapshotCache = nil
		s.cacheGen++
	}
	s.mu.Unlock()
	return err
}

// loadSnapshotAt performs the full disk read and row revalidation without
// holding s.mu. It evaluates every time-dependent row at now, which lets the
// boundary generation be built early with the clock of the instant it replaces.
func (s *WTSCalendar) loadSnapshotAt(now time.Time) (*wtsSnapshotCache, error) {
	info, err := os.Stat(s.path())
	if err != nil {
		return nil, err
	}
	if info.Size() > maxMarketLedgerBytes {
		return nil, fmt.Errorf("wts_calendar_byte_cap")
	}
	c, err := loadSlotContract()
	if err != nil {
		return nil, err
	}
	previous, _ := s.cachedSnapshot()
	if previous != nil && previous.snapshot != nil && previous.importCacheCurrentAt(now) && previous.officialCacheCurrentAt(now) && sameWTSFile(previous.info, info) && previous.contractHash == c.hash {
		return previous, nil
	}
	raw, err := os.ReadFile(s.path())
	if err != nil {
		return nil, err
	}
	after, err := os.Stat(s.path())
	if err != nil {
		return nil, err
	}
	if !sameWTSFile(info, after) || int64(len(raw)) != info.Size() {
		return nil, fmt.Errorf("wts_calendar_generation_changed")
	}
	digest := calendarHash(raw)
	if previous != nil && previous.snapshot != nil && previous.importCacheCurrentAt(now) && previous.officialCacheCurrentAt(now) && digest == previous.digest && c.hash == previous.contractHash {
		next := *previous
		next.info = after
		return &next, nil
	}
	var d wtsCalendarDocument
	if err = json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	if (d.SchemaVersion != 1 && d.SchemaVersion != 2) || d.ContractSHA256 != c.hash || len(d.Entries) > maxMarketLedgerEntries {
		return nil, fmt.Errorf("wts_calendar_schema_contract")
	}
	frozen := map[[3]string]wtsDay{}
	var frozenInfo os.FileInfo
	if d.FrozenHistorySHA256 != "" {
		if d.FrozenHistorySHA256 != wtsFrozenSHA256 {
			return nil, fmt.Errorf("wts_frozen_sha256")
		}
		history, info, err := loadWTSFrozen(c)
		if err != nil {
			return nil, err
		}
		frozen, frozenInfo = wtsFrozenRows(history), info
	}
	if d.SchemaVersion == 2 && d.OfficialGeneration == "" {
		imported := false
		for _, row := range d.Entries {
			if mcalTagged(row.Entry) {
				imported = true
			} else if _, frozenRow := frozen[[3]string{row.Entry.Market, row.Entry.Venue, row.Entry.Date}]; officialTagged(row.Entry) && !frozenRow {
				return nil, fmt.Errorf("official generation required")
			}
		}
		if !imported {
			return nil, fmt.Errorf("official generation required")
		}
	}
	result := wtsCalendarSnapshot{}
	official := map[string]*officialCalendar{}
	if d.SchemaVersion == 2 && d.OfficialGeneration != "" {
		native, err := wtsReadOfficialGeneration(s.root, d.OfficialGeneration)
		if err != nil {
			return nil, err
		}
		official[d.OfficialGeneration] = native
	}
	importFiles := map[string]os.FileInfo{}
	if frozenInfo != nil {
		importFiles[filepath.Join(slotContractDir(), wtsFrozenFile)] = frozenInfo
	}
	replays := map[string]mcalReplay{}
	hasImport := false
	importExpires := now.Add(24 * time.Hour)
	// Age permission can recover when today becomes past, even with no file write.
	for _, market := range []string{"kr", "us"} {
		local := now.In(mcalMarketZone(market))
		midnight := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, local.Location())
		if midnight.Before(importExpires) {
			importExpires = midnight
		}
	}
	for _, row := range d.Entries {
		e := row.Entry
		if expected, ok := frozen[[3]string{e.Market, e.Venue, e.Date}]; ok {
			if !oe(row, expected) {
				return nil, fmt.Errorf("wts_frozen_row_mismatch")
			}
			if e.Proof.Official != nil {
				e.Proof.Official.verified = true
			}
		} else if mcalTagged(e) {
			switch row.Status {
			case "open", "closed", "special_open", "early_close", "unknown":
			default:
				return nil, fmt.Errorf("wts_calendar_status")
			}
			hasImport = true
			// Structural damage is still an envelope error; evidence failure is local.
			// Validate coordinates below after replay. A forged conversion, including
			// boundary proof, must not suppress unrelated rows.
			p := e.Proof.Import
			if p == nil {
				row = mcalUnverified(row)
			} else {
				key := p.ManifestSHA256 + ":" + p.GenerationID + ":" + p.ReceivedAt + ":" + p.ConverterVersion
				replay, ok := replays[key]
				if !ok {
					published, err := time.Parse(time.RFC3339Nano, d.GeneratedAt)
					if err == nil {
						replay, _ = mcalLoadReplay(s.root, c, p, published, now, importFiles)
					}
					replays[key] = replay
					for _, clock := range replay.clocks.Scopes {
						if at, err := time.Parse(time.RFC3339Nano, clock.LastValidCheckedAt); err == nil {
							for _, duration := range []time.Duration{48 * time.Hour, 7 * 24 * time.Hour} {
								edge := at.Add(duration)
								if !edge.Before(now) && edge.Before(importExpires) {
									importExpires = edge
								}
							}
						}
					}
				}
				row = mcalReplayRow(row, replay)
			}
			e = row.Entry
		} else if frozenInfo != nil && e.Date <= wtsHistoryCutoff {
			return nil, fmt.Errorf("wts_frozen_row_mismatch")
		} else if officialTagged(e) {
			if d.SchemaVersion != 2 || e.Proof.Official == nil {
				return nil, fmt.Errorf("official schema/proof")
			}
			h := e.Proof.Official.Generation
			native := official[h]
			if native == nil {
				var err error
				native, err = wtsReadOfficialGeneration(s.root, h)
				if err != nil {
					return nil, err
				}
				official[h] = native
			}
			if len(official) > 1 {
				return nil, fmt.Errorf("mixed official generation")
			}
			// Compare the publisher's row to a replay at its publication clock;
			// then apply current integrity/time failures without trusting its bits.
			publishedAt, err := time.Parse(time.RFC3339Nano, d.GeneratedAt)
			if err != nil {
				return nil, err
			}
			expected := wtsOfficialRow(native, e.Venue, e.Date, publishedAt)
			if len(native.LocalFailures) == 0 && !oe(row, expected) {
				return nil, fmt.Errorf("official WTS projection mismatch")
			}
			row = wtsOfficialRow(native, e.Venue, e.Date, now)
			e = row.Entry
		} else if d.SchemaVersion == 2 && e.Market == "kr" && !wtsHistoricalEntry(e) {
			return nil, fmt.Errorf("official KR evidence required")
		}
		key := [3]string{e.Market, e.Venue, e.Date}
		if _, ok := result[key]; ok {
			return nil, fmt.Errorf("wts_calendar_duplicate")
		}
		if err := validateWTSDay(c, row); err != nil {
			return nil, err
		}
		result[key] = e
	}
	cache := &wtsSnapshotCache{
		info: after, digest: digest, contractHash: c.hash, snapshot: result,
		hasImport: hasImport || frozenInfo != nil, importFiles: importFiles, importExpires: importExpires,
		hasOfficial: len(official) > 0, officialFiles: map[string]os.FileInfo{}, officialCheckedAt: now,
	}
	for _, native := range official {
		for p, info := range native.files {
			cache.officialFiles[p] = info
		}
	}
	return cache, nil
}
func validateWTSDay(c slotContract, row wtsDay) error {
	e := row.Entry
	if e.Proof.Kind == wtsHistoryProof && !wtsHistoricalEntry(e) {
		return fmt.Errorf("wts_history_proof")
	}
	if len(e.Proof.ProviderRecordRefs) != 0 || len(e.Proof.RawResponseRefs) != 0 || e.HolidayObservation != nil {
		return fmt.Errorf("wts_calendar_external_evidence")
	}
	date, err := time.Parse("20060102", e.Date)
	if err != nil || date.Format("20060102") != e.Date || !(e.Market == "kr" && (e.Venue == "krx" || e.Venue == "nxt") || e.Market == "us" && e.Venue == "regular") {
		return fmt.Errorf("wts_calendar_coordinate")
	}
	open := e.State == calendarConfirmedOpen || e.State == calendarRuleOpen
	switch row.Status {
	case "open":
		if !open {
			return fmt.Errorf("wts_calendar_state")
		}
	case "early_close", "special_open":
		if !open || e.BoundaryOverrides == nil {
			return fmt.Errorf("wts_calendar_special_windows_missing")
		}
	case "closed":
		if e.State != calendarConfirmedClosed && e.State != calendarRuleClosed {
			return fmt.Errorf("wts_calendar_state")
		}
	case "unknown":
		if e.State != calendarUnverified || e.BoundaryOverrides != nil {
			return fmt.Errorf("wts_calendar_state")
		}
	default:
		return fmt.Errorf("wts_calendar_status")
	}
	basis := "confirmed"
	if e.State == calendarRuleOpen || e.State == calendarRuleClosed {
		basis = "rule_projected"
	}
	if row.Status == "unknown" {
		basis = "unverified"
	}
	if e.Basis != basis || e.Proof.ProofID == "" {
		return fmt.Errorf("wts_calendar_basis_proof")
	}
	return c.validate(e)
}

// CALIMP-P3: only the public importer is started. Legacy collectors remain
// below for P4 removal; neither startup nor the manual action invokes them.
func (s *WTSCalendar) Start(_ *Deps) {
	// Warm the verified generation before the first receive so startup requests
	// do not pay the disk revalidation. A missing or invalid artifact stays
	// fail-closed; the ordinary receive below handles it.
	if _, err := os.Stat(s.path()); err == nil {
		if cache, err := s.loadSnapshotAt(time.Now()); err == nil {
			s.storeCache(cache)
		}
	}
	go func() {
		retries := 0
		for {
			next := s.scheduledReceive(time.Now(), &retries)
			time.Sleep(time.Until(next))
		}
	}()
	go s.prepareBoundaries()
}

const (
	// wtsBoundaryLead builds the next generation while the published one is
	// still valid; wtsBoundaryPoll is the maintenance loop's clock granularity.
	wtsBoundaryLead = 30 * time.Second
	wtsBoundaryPoll = 5 * time.Second
)

// prepareBoundaries keeps a generation evaluated at the published generation's
// importExpires ready. Requests swap it in at the boundary, so the two daily
// date changes never replay the 38 MB artifact on the request path.
func (s *WTSCalendar) prepareBoundaries() {
	for {
		time.Sleep(s.prepareBoundary())
	}
}

// prepareBoundary is one maintenance step; it returns the next poll delay.
func (s *WTSCalendar) prepareBoundary() time.Duration {
	if s.collecting.Load() {
		// The receive's refreshSnapshot publishes the replacement generation.
		return wtsBoundaryPoll
	}
	cache, gen := s.cachedSnapshot()
	if cache == nil || !cache.hasImport || cache.importExpires.IsZero() {
		s.prepared.Store(nil)
		return wtsBoundaryPoll
	}
	expiry := cache.importExpires
	prepared := s.prepared.Load()
	if prepared != nil && prepared.gen != gen {
		s.prepared.CompareAndSwap(prepared, nil)
		prepared = nil
	}
	if prepared == nil {
		now := time.Now()
		if !now.Before(expiry) {
			// The boundary is already gone (late start, failed earlier build).
			// Evaluating at that past instant would publish rows whose next
			// expiry is also in the past, so hand off to the request path's
			// single-flight reload evaluated at the current instant instead.
			return wtsBoundaryPoll
		}
		wait := time.Until(expiry.Add(-wtsBoundaryLead))
		if wait > wtsBoundaryPoll {
			wait = wtsBoundaryPoll
		}
		if wait > 0 {
			return wait
		}
		next, err := s.loadSnapshotAt(expiry)
		if err != nil {
			log.Printf("WTS calendar boundary generation failed: %v", err)
			return wtsBoundaryPoll
		}
		s.prepared.Store(&wtsPreparedGeneration{gen: gen, expiry: expiry, cache: next})
		return 0
	}
	now := time.Now()
	if now.Before(prepared.expiry) {
		return wtsBoundaryPoll
	}
	// A generation may be served only from its own boundary until its own
	// importExpires, never past it: a late publish must reload at the current
	// instant instead of extending the prepared generation's life.
	if now.Before(prepared.cache.importExpires) {
		s.storeCacheIf(gen, prepared.cache)
	}
	s.prepared.CompareAndSwap(prepared, nil)
	return 0
}

// Bound startup recovery to twelve five-minute retries; manual success also
// ends recovery. The ordinary schedule is never delayed by a retry.
func (s *WTSCalendar) scheduledReceive(now time.Time, retries *int) time.Time {
	if _, err := s.collectOnce(now); err != nil {
		log.Printf("WTS calendar import/publish failed: %v", err)
	}
	next := nextMcalReceive(now)
	if !s.publishedImport.Load() && *retries < 12 {
		*retries++
		if retry := now.Add(5 * time.Minute); retry.Before(next) {
			next = retry
		}
	}
	return next
}

func nextMcalReceive(now time.Time) time.Time {
	local := now.In(kstZone)
	for _, hm := range [][2]int{{6, 30}, {7, 30}, {12, 0}, {18, 0}} {
		at := time.Date(local.Year(), local.Month(), local.Day(), hm[0], hm[1], 0, 0, kstZone)
		if at.After(now) {
			return at
		}
	}
	return time.Date(local.Year(), local.Month(), local.Day()+1, 6, 30, 0, 0, kstZone)
}

// Startup, scheduled receives and the operator button share one single-flight.
func (s *WTSCalendar) collectOnce(now time.Time) (bool, error) {
	if !s.collecting.CompareAndSwap(false, true) {
		return false, nil
	}
	defer s.collecting.Store(false)
	// LIFO: this runs immediately before the flag clears, after m.run/publish on
	// every return path. Requests arriving during the reload keep the prior
	// confirmed generation, then the caller sees the new generation at once.
	defer s.refreshSnapshot()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	m := s.importer
	if m == nil {
		m = newMcalImporter(filepath.Join(s.root, "shared/market-calendar-import"))
	}
	if err := m.run(ctx, now); err != nil {
		return true, err
	}
	defer func() {
		if err := m.pruneBundles(); err != nil {
			log.Printf("WTS calendar bundle cleanup skipped: %v", err)
		}
	}()
	// Publish even if only manifest clocks changed. Latest freshness revokes
	// old evidence; it cannot extend the archived manifest's seven-day clock.
	if err := s.publish(now); err != nil {
		return true, err
	}
	s.publishedImport.Store(true)
	return true, nil
}

// refreshSnapshot rebuilds the validated generation off-lock so the publication
// just written (or revoked) is visible before collecting clears.
func (s *WTSCalendar) refreshSnapshot() {
	previous, _ := s.cachedSnapshot()
	cache, err := s.loadSnapshotAt(time.Now())
	if err != nil {
		s.storeCache(nil)
		if previous != nil {
			log.Printf("WTS calendar snapshot refresh failed: %v", err)
		}
		return
	}
	s.storeCache(cache)
}

// Retained legacy producer; unreachable from Start and the operator action (P4 removal).
func (s *WTSCalendar) legacyCollectOnce(now time.Time) (bool, error) {
	if !s.collecting.CompareAndSwap(false, true) {
		return false, nil
	}
	defer s.collecting.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// Preserve the existing US opportunity and its independent failure handling.
	_ = s.collector.collectFinnhubHoliday(ctx, now)
	fetch := s.officialFetch
	var refreshErr error
	if fetch == nil {
		var transport *wtsOfficialTransport
		transport, refreshErr = wtsOfficialTransportNew()
		if refreshErr == nil {
			fetch = transport.Fetch
		}
	}
	if refreshErr == nil {
		_, refreshErr = wtsOfficialRefresh(ctx, s.root, fetch, now)
	}
	// As before, publish preserved evidence even if refresh failed.
	return true, errors.Join(refreshErr, s.legacyPublish(s.collector, now))
}

// Diagnostic status only; this does not participate in calendar admission.
func (s *WTSCalendar) collectionStatus() officialObject {
	f := newMcalImporter(filepath.Join(s.root, "shared/market-calendar-import")).readFreshness()
	sources := officialObject{}
	for key, clock := range f.Scopes {
		state := clock.Validity
		if state == "valid" {
			state = "verified"
		}
		sources[key] = officialObject{"state": state, "last_success": clock.LastValidCheckedAt}
	}
	return officialObject{"running": s.collecting.Load(), "producer": mcalProofKind,
		"last_attempt": f.LastAttemptAt, "last_success": f.LastSuccessDownloadAt,
		"last_error": f.LastError, "sources": sources}
}

// Publish from the verified bundle, using exactly the archived manifest clocks
// that P2 replays. Current freshness independently revokes rows at read time.
func (s *WTSCalendar) publish(now time.Time) error {
	b, err := loadMcalBundle(filepath.Join(s.root, "shared/market-calendar-import"))
	if err != nil {
		return err
	}
	c, err := loadSlotContract()
	if err != nil {
		return err
	}
	decl, err := loadMcalDeclaration(c)
	if err != nil {
		return err
	}
	out, err := mcalConvertPublish(c, decl, b, mcalAdvanceFreshness(mcalFreshness{}, b.Manifest, true, now), now)
	if err != nil {
		return err
	}
	d := wtsCalendarDocument{SchemaVersion: 2, ContractSHA256: c.hash, GeneratedAt: now.UTC().Format(time.RFC3339Nano)}
	var old wtsCalendarDocument
	previous, err := os.ReadFile(s.path())
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		if err := json.Unmarshal(previous, &old); err != nil {
			return err
		}
		if err := mcalRetainPast(s.root, c, b, old, out, now); err != nil {
			return err
		}
		refs, err := mcalPublicationBundles(old)
		if err != nil {
			return err
		}
		for hash := range refs {
			d.PreviousImportBundles = append(d.PreviousImportBundles, hash)
		}
		sort.Strings(d.PreviousImportBundles)
	}

	// Absence is allowed only when no previous publication depends on the archive.
	// A present file (including a broken symlink) must pass exact validation.
	frozenPath := filepath.Join(slotContractDir(), wtsFrozenFile)
	if _, err := os.Lstat(frozenPath); err == nil {
		history, _, err := loadWTSFrozen(c)
		if err != nil {
			return err
		}
		d.FrozenHistorySHA256 = wtsFrozenSHA256
		for key, row := range wtsFrozenRows(history) {
			delete(out, key)
			d.Entries = append(d.Entries, row)
		}
		if err := writeCalendarAtomic(filepath.Join(s.root, "shared/wts-calendar-history-report.json"), map[string]any{
			"status": "ready", "observed_at": d.GeneratedAt, "input_sha256": wtsFrozenSHA256,
			"cutoff": wtsHistoryCutoff, "imported": len(history.Entries), "conflicts": []string{},
		}); err != nil {
			return err
		}
	} else {
		if !os.IsNotExist(err) || old.FrozenHistorySHA256 != "" {
			return err
		}
		for _, row := range old.Entries {
			e := row.Entry
			if e.Date <= wtsHistoryCutoff && !mcalTagged(e) && (e.State == calendarConfirmedOpen || e.State == calendarConfirmedClosed || officialAdmitted(e)) {
				return fmt.Errorf("wts_frozen_required_for_existing_history: %w", err)
			}
		}
	}
	for _, row := range out {
		d.Entries = append(d.Entries, row.Row)
	}

	sort.Slice(d.Entries, func(i, j int) bool {
		a, b := d.Entries[i].Entry, d.Entries[j].Entry
		return a.Market+"/"+a.Venue+"/"+a.Date < b.Market+"/"+b.Venue+"/"+b.Date
	})
	for _, row := range d.Entries {
		if err := validateWTSDay(c, row); err != nil {
			return err
		}
	}
	// Current rows and the prior publication's references change atomically.
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}

	if len(d.Entries) > maxMarketLedgerEntries || len(raw)+1 > maxMarketLedgerBytes {
		return fmt.Errorf("wts_calendar_publication_cap")
	}
	return writeCalendarBytesAtomicMode(s.path(), append(raw, '\n'), 0o644)
}

// Retained for P4 removal and explicit legacy compatibility tests only.
func (s *WTSCalendar) legacyPublish(collector *MarketCalendarService, now time.Time) error {
	var official wtsOfficialTable
	if err := json.Unmarshal(wtsOfficialJSON, &official); err != nil {
		return err
	}
	// Existing readers revalidate the original provider response hashes. No
	// assumed annual coverage is inferred from a Finnhub response's omissions.
	kisDays := map[string]string{}
	observations := map[string]holidayObservation{}
	for _, provider := range []string{finnhubHolidayProvider} {
		files, err := filepath.Glob(filepath.Join(collector.root, "provider-cache", provider, "*.json"))
		if err != nil {
			return err
		}
		sort.Strings(files)
		for _, file := range files {
			key := strings.TrimSuffix(filepath.Base(file), ".json")
			record, err := collector.readRecord(provider, key)
			if err != nil || record == nil {
				continue
			}
			// Old KR one-page records may retain incomplete_continuation. The
			// exact-date raw verifier below can replay them without pagination.
			if provider != "kis-kr" && (!record.SchemaOK || !record.Completed) {
				continue
			}
			if !validCalendarHash(record.ResponseHash) {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(collector.root, "provider-raw", record.ResponseHash+".json"))
			if err != nil || calendarHash(raw) != record.ResponseHash {
				continue
			}

			{
				parsed, _, err := parseFinnhubHolidayResponse(raw, now, record.RawResponseRef, record.ResponseHash, record.RequestHash)
				if err != nil {
					continue
				}
				for date, observation := range parsed {
					if previous, ok := observations[date]; ok && (previous.Kind != observation.Kind || wtsOptionalClock(previous.RegularCloseLocal) != wtsOptionalClock(observation.RegularCloseLocal)) {
						observation.Kind = "conflict"
					}
					observations[date] = observation
				}
			}
		}
	}
	c, err := loadSlotContract()
	if err != nil {
		return err
	}
	d, err := buildWTSCalendar(c, official, kisDays, observations, now)
	if err != nil {
		return err
	}
	var next wtsOfficialTable
	if err := json.Unmarshal(wtsOfficial2027JSON, &next); err != nil {
		return err
	}
	extra, err := buildWTSCalendar(c, next, kisDays, observations, now)
	if err != nil {
		return err
	}
	d.Entries = append(d.Entries, extra.Entries...)
	if err := s.applyHistorical(c, &d, official); err != nil {
		// The optional cutoff-limited historical copy cannot suppress the
		// independently verified official schedule.
		log.Printf("WTS calendar historical input rejected; publishing official calendar without history: %v", err)
		if reportErr := writeCalendarAtomic(filepath.Join(s.root, "shared/wts-calendar-history-report.json"), map[string]any{
			"status": "unavailable", "reason": err.Error(), "observed_at": d.GeneratedAt,
			"expected_sha256": wtsHistorySHA256, "cutoff": wtsHistoryCutoff, "imported": 0, "conflicts": []string{},
		}); reportErr != nil {
			log.Printf("WTS calendar history error report failed: %v", reportErr)
		}
	}
	if err := s.applyOfficial(&d, now); err != nil {
		return err
	}
	// Public calendar projection only: feed UID 65532 must read a publisher
	// owned by a different UID. Keep provider inputs/secrets at their existing
	// permissions; do not grant the feed the publisher's group or write access.
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return writeCalendarBytesAtomicMode(s.path(), append(raw, '\n'), 0o644)
}
func wtsOptionalClock(p *string) string {
	return wireutil.StringValue(p)
}

func buildWTSCalendar(c slotContract, table wtsOfficialTable, kisDays map[string]string, holidays map[string]holidayObservation, now time.Time) (wtsCalendarDocument, error) {
	d := wtsCalendarDocument{SchemaVersion: 1, ContractSHA256: c.hash, GeneratedAt: now.UTC().Format(time.RFC3339)}
	if table.SchemaVersion != 1 || table.Year < 2000 || table.Year > 2100 {
		return d, fmt.Errorf("wts_official_table")
	}
	closed := map[string]bool{}
	for _, date := range table.KRClosed {
		closed["kr/"+date] = true
	}
	for _, date := range table.USClosed {
		closed["us/"+date] = true
	}
	for day := time.Date(table.Year, 1, 1, 0, 0, 0, 0, time.UTC); day.Year() == table.Year; day = day.AddDate(0, 0, 1) {
		date := day.Format("20060102")
		for _, axis := range [][2]string{{"kr", "krx"}, {"kr", "nxt"}, {"us", "regular"}} {
			market, venue := axis[0], axis[1]
			// Missing KR annual authority must not manufacture 2027 weekdays.
			if market == "kr" && table.KRClosed == nil {
				continue
			}
			e := marketCalendarLedgerEntry{Market: market, Venue: venue, Date: date, State: calendarRuleOpen, Basis: "rule_projected", Source: "wts:official-calendar"}
			status := "open"
			if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday || closed[market+"/"+date] {
				status = "closed"
				e.State = calendarConfirmedClosed
				e.Basis = "confirmed"
			}
			var windows []boundaryWindow
			var suppressed []string
			if market == "us" && status == "open" {
				if close, ok := table.USEarlyClose[date]; ok {
					status = "early_close"
					windows = []boundaryWindow{{WindowCode: "regular", Start: "09:30:00", End: close}}
				}
			}
			if special, ok := table.Special[market+"/"+venue+"/"+date]; ok && (status == "open" || status == "early_close") {
				status = special.Status
				windows = special.Windows
				suppressed = special.Suppressed
			}
			if (status == "special_open" || status == "early_close") && len(windows) == 0 {
				status = "unknown"
			}
			if market == "kr" {
				krxClosed := status == "closed"
				if venue == "nxt" {
					krxClosed = day.Weekday() == time.Saturday || day.Weekday() == time.Sunday || closed["kr/"+date]
				}
				// KIS describes KRX. Apply that venue's official special closure first;
				// an independent NXT special closure must not conflict with KIS Y.
				if special, ok := table.Special["kr/krx/"+date]; ok && special.Status == "closed" {
					krxClosed = true
				}
				if op, exists := kisDays[date]; exists && (op == "conflict" || op != "Y" && op != "N" || (op == "N") != krxClosed) {
					status = "unknown"
				}
			} else if h, exists := holidays[date]; exists {
				expected := "full_close"
				if status == "early_close" {
					expected = "early_close"
				}
				if status != "closed" && status != "early_close" || h.Kind != expected || expected == "early_close" && wtsOptionalClock(h.RegularCloseLocal)+":00" != table.USEarlyClose[date] {
					status = "unknown"
				}
			}
			proofMaterial := []any{table, market, venue, date, status, kisDays[date], holidays[date]}
			if market == "kr" && status == "open" && kisDays[date] == "Y" {
				proofMaterial = append(proofMaterial, wtsKISOrdinaryProof, c.hash)
			}
			material, _ := json.Marshal(proofMaterial)
			hash := calendarHash(material)
			e.Proof = marketCalendarProof{ProofID: hash, Kind: "wts-calendar-v1", ProviderRecordRefs: []string{}, RawResponseRefs: []string{}, RequestHashes: []string{}, ResponseHashes: []string{}, EndProofs: []string{}, SourceRefs: []string{"wts:official-and-provider-inputs"}, SourceRowHashes: []string{hash}}
			if status == "unknown" {
				e.State = calendarUnverified
				e.Basis = "unverified"
			} else if status == "closed" {
				e.State = calendarConfirmedClosed
				e.Basis = "confirmed"
			} else if market == "kr" && status == "open" && kisDays[date] == "Y" {
				// SPLIT §7: NXT uses KRX trading dates plus its own schedule;
				// independent NXT closures/special windows were applied above.
				e.State, e.Basis = calendarConfirmedOpen, "confirmed"
				e.Source = "wts:official-calendar+kis:CTCA0903R/opnd_yn"
				e.Proof.Kind = wtsKISOrdinaryProof
			} else if len(windows) > 0 {
				e.State = calendarConfirmedOpen
				e.Basis = "confirmed"
				zone := "Asia/Seoul"
				if market == "us" {
					zone = "America/New_York"
				}
				e.BoundaryOverrides = &boundaryOverrides{SuppressedWindows: suppressed, Timezone: zone, Windows: windows, ContractSHA256: c.hash}
				e.BoundaryOverrides.ProofID = boundaryProofID(market, venue, date, e.BoundaryOverrides, e.Proof.SourceRefs, e.Proof.SourceRowHashes)
			}
			row := wtsDay{status, e}
			if err := validateWTSDay(c, row); err != nil {
				return d, fmt.Errorf("%s/%s/%s: %w", market, venue, date, err)
			}
			d.Entries = append(d.Entries, row)
		}
	}
	return d, nil
}

func (c *wtsSnapshotCache) officialCacheCurrentAt(now time.Time) bool {
	if c == nil || !c.hasOfficial {
		return true
	}
	if now.Before(c.officialCheckedAt) {
		return false
	}
	for p, previous := range c.officialFiles {
		current, err := os.Stat(p)
		if previous == nil {
			if !os.IsNotExist(err) {
				return false
			}
		} else if !sameWTSFile(previous, current) {
			return false
		}
	}
	return true
}

func (c *wtsSnapshotCache) importCacheCurrentAt(now time.Time) bool {
	if c == nil || !c.hasImport {
		return true
	}
	return now.After(c.officialCheckedAt) && now.Before(c.importExpires) && mcalFilesCurrent(c.importFiles)
}
