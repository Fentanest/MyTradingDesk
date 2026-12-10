package handlers

// Regression coverage for the order-session latency: the verified calendar is
// an immutable off-lock generation, and a receive never makes an HTTP request
// wait for the 38 MB revalidation.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type wtsLatencyGate struct {
	block       atomic.Bool
	entered     chan struct{}
	release     chan struct{}
	enteredOnce sync.Once
	released    sync.Once
}

func newWTSLatencyGate() *wtsLatencyGate {
	return &wtsLatencyGate{entered: make(chan struct{}), release: make(chan struct{})}
}

func (g *wtsLatencyGate) open() { g.released.Do(func() { close(g.release) }) }

// newWTSLatencyServer parks the first year-file fetch while the gate is open,
// which is after mcalImporter.run rewrote the intermediate freshness.json.
func newWTSLatencyServer(t *testing.T, served map[string][]byte, gate *wtsLatencyGate) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gate != nil && gate.block.Load() && r.URL.Path != "/manifest.json" {
			gate.enteredOnce.Do(func() { close(gate.entered) })
			<-gate.release
		}
		body, ok := served[r.URL.Path[1:]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func warmWTSLatencyCalendar(t *testing.T, s *WTSCalendar, srv *httptest.Server, now time.Time) {
	t.Helper()
	s.importer = newMcalImporter(filepath.Join(s.root, "shared/market-calendar-import"))
	s.importer.base = srv.URL + "/"
	if ran, err := s.collectOnce(now); !ran || err != nil {
		t.Fatalf("warm collect: ran=%t err=%v", ran, err)
	}
	if cache, _ := s.cachedSnapshot(); cache == nil {
		t.Fatal("collect returned without a verified generation")
	}
}

func bumpWTSLatencyManifest(t *testing.T, served map[string][]byte, now time.Time) string {
	t.Helper()
	var m mcalManifest
	if err := json.Unmarshal(served["manifest.json"], &m); err != nil {
		t.Fatal(err)
	}
	m.GenerationID += "-latency"
	for i := range m.Scopes {
		m.Scopes[i].LastCheckedAt = now.Add(-time.Second).Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	served["manifest.json"] = raw
	return m.GenerationID
}

func waitWTSLatencyEntry(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("receive did not reach its slow file fetch")
	}
}

func waitWTSLatencyCollect(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("receive did not finish")
		return nil
	}
}

func TestWTSCalendarServesConfirmedGenerationDuringCollect(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	served := mcalProducerFiles(t, now)
	gate := newWTSLatencyGate()
	defer gate.open()
	s := NewWTSCalendar(t.TempDir())
	srv := newWTSLatencyServer(t, served, gate)
	warmWTSLatencyCalendar(t, s, srv, now)
	at := time.Date(2026, 10, 5, 10, 0, 0, 0, kstZone)
	if got := (&OrderAuthority{Calendar: s}).Session("kr", at); got.Venues["krx"].State == "Unknown" || got.CalendarState == "Unknown" {
		t.Fatalf("warm generation is not confirmed: %+v", got)
	}

	bumped := bumpWTSLatencyManifest(t, served, now)
	gate.block.Store(true)
	done := make(chan error, 1)
	go func() { _, err := s.collectOnce(now.Add(time.Second)); done <- err }()
	waitWTSLatencyEntry(t, gate.entered)

	// Hide the publication while the receive is in flight. A request that still
	// consulted disk would fail instead of serving the confirmed generation.
	path, aside := s.path(), s.path()+".latency-aside"
	if err := os.Rename(path, aside); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	got := (&OrderAuthority{Calendar: s}).Session("kr", at)
	elapsed := time.Since(start)
	if err := os.Rename(aside, path); err != nil {
		t.Fatal(err)
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("session waited %s during a receive", elapsed)
	}
	if got.Venues["krx"].State == "Unknown" || got.CalendarState == "Unknown" {
		t.Fatalf("prior confirmed generation not served: %+v", got)
	}

	gate.open()
	if err := waitWTSLatencyCollect(t, done); err != nil {
		t.Fatalf("receive: %v", err)
	}
	if s.collecting.Load() {
		t.Fatal("collecting flag not cleared after the receive")
	}
	cache, _ := s.cachedSnapshot()
	if cache == nil {
		t.Fatal("receive finished without publishing the new generation")
	}
	entry, err := cache.snapshot.MarketLiveEntry("kr", "krx", "20261005")
	if err != nil || entry.Proof.Import == nil || entry.Proof.Import.GenerationID != bumped {
		t.Fatalf("new generation not visible before collecting cleared: %+v %v", entry.Proof.Import, err)
	}
}

func TestWTSCalendarFailsClosedWithoutGenerationDuringCollect(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	served := mcalProducerFiles(t, now)
	gate := newWTSLatencyGate()
	gate.block.Store(true)
	defer gate.open()
	s := NewWTSCalendar(t.TempDir())
	srv := newWTSLatencyServer(t, served, gate)
	s.importer = newMcalImporter(filepath.Join(s.root, "shared/market-calendar-import"))
	s.importer.base = srv.URL + "/"
	done := make(chan error, 1)
	go func() { _, err := s.collectOnce(now); done <- err }()
	waitWTSLatencyEntry(t, gate.entered)

	start := time.Now()
	_, err := s.sessionSnapshot()
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "wts_calendar_refreshing") {
		t.Fatalf("missing fail-closed error: %v", err)
	}
	if p := (&OrderAuthority{Calendar: s}).Session("kr", now); p.CalendarState != "Unknown" {
		t.Fatalf("unconfirmed generation admitted: %+v", p)
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("session waited %s without a confirmed generation", elapsed)
	}

	gate.open()
	if err := waitWTSLatencyCollect(t, done); err != nil {
		t.Fatalf("receive: %v", err)
	}
	if cache, _ := s.cachedSnapshot(); cache == nil {
		t.Fatal("successful receive did not warm the generation")
	}
}

func TestWTSCalendarExpiredGenerationFailsClosedDuringCollect(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	served := mcalProducerFiles(t, now)
	gate := newWTSLatencyGate()
	defer gate.open()
	s := NewWTSCalendar(t.TempDir())
	srv := newWTSLatencyServer(t, served, gate)
	warmWTSLatencyCalendar(t, s, srv, now)
	at := time.Date(2026, 10, 5, 10, 0, 0, 0, kstZone)
	if got := (&OrderAuthority{Calendar: s}).Session("kr", at); got.Venues["krx"].State == "Unknown" {
		t.Fatalf("warm generation is not confirmed: %+v", got)
	}

	base, _ := s.cachedSnapshot()
	expired := *base
	expired.importExpires = time.Now().Add(-time.Minute)
	s.storeCache(&expired)
	bumpWTSLatencyManifest(t, served, now)
	gate.block.Store(true)
	done := make(chan error, 1)
	go func() { _, err := s.collectOnce(now.Add(time.Second)); done <- err }()
	waitWTSLatencyEntry(t, gate.entered)

	start := time.Now()
	_, err := s.sessionSnapshot()
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "wts_calendar_refreshing") {
		t.Fatalf("expired generation served during receive: %v", err)
	}
	if p := (&OrderAuthority{Calendar: s}).Session("kr", at); p.CalendarState != "Unknown" {
		t.Fatalf("expired generation admitted: %+v", p)
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("session waited %s on an expired generation", elapsed)
	}

	gate.open()
	if err := waitWTSLatencyCollect(t, done); err != nil {
		t.Fatalf("receive: %v", err)
	}
}

func TestWTSCalendarCollectFailureRevokesBeforeReturn(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	served := mcalProducerFiles(t, now)
	s := NewWTSCalendar(t.TempDir())
	srv := newWTSLatencyServer(t, served, nil)
	warmWTSLatencyCalendar(t, s, srv, now)
	at := time.Date(2026, 10, 5, 10, 0, 0, 0, kstZone)
	if got := (&OrderAuthority{Calendar: s}).Session("kr", at); got.Venues["krx"].State == "Unknown" {
		t.Fatalf("warm generation is not confirmed: %+v", got)
	}

	// The manifest revokes krx before the year download fails.
	var m mcalManifest
	if err := json.Unmarshal(served["manifest.json"], &m); err != nil {
		t.Fatal(err)
	}
	m.Scopes[0].Validity = "held"
	m.Files[0].SHA256 = calendarHash([]byte("mismatch"))
	served["manifest.json"], _ = json.Marshal(m)
	if _, err := s.collectOnce(now.Add(time.Second)); err == nil {
		t.Fatal("mismatched receive accepted")
	}
	if s.collecting.Load() {
		t.Fatal("collecting flag not cleared after the failed receive")
	}
	cache, _ := s.cachedSnapshot()
	if cache == nil {
		t.Fatal("failed receive dropped the verified generation")
	}
	if entry := cache.snapshot[[3]string{"kr", "krx", "20261005"}]; entry.State != calendarUnverified {
		t.Fatalf("revocation not in the published generation: %+v", entry)
	}
	if p := (&OrderAuthority{Calendar: s}).Session("kr", at); p.Venues["krx"].State != "Unknown" {
		t.Fatalf("held row retained order authority: %+v", p)
	}
}

// The known import expiry is a market midnight. The boundary generation is
// built with its clock at that expiry, so "today" is already the new market day
// instead of a replay of the old file on the request path.
func TestWTSCalendarBoundaryServesPreparedGeneration(t *testing.T) {
	boundary := time.Date(2026, 10, 6, 0, 0, 0, 0, kstZone)
	base := boundary.Add(-2 * time.Hour)
	served := mcalProducerFiles(t, base)
	s := NewWTSCalendar(t.TempDir())
	srv := newWTSLatencyServer(t, served, nil)
	warmWTSLatencyCalendar(t, s, srv, base)
	// A scope missing from the latest check still settles past dates; the row on
	// the day before the boundary therefore flips exactly at the boundary.
	wtsLatencyMissingScope(t, s.root, "krx/2026")

	key := [3]string{"kr", "krx", "20261005"}
	before, err := s.loadSnapshotAt(base)
	if err != nil {
		t.Fatal(err)
	}
	if !before.importExpires.Equal(boundary) {
		t.Fatalf("expiry is not the KR midnight: %v", before.importExpires)
	}
	if e := before.snapshot[key]; e.State != calendarUnverified {
		t.Fatalf("pre-boundary row is not revoked: %+v", e)
	}
	expected, err := NewWTSCalendar(s.root).loadSnapshotAt(boundary.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if want := expected.snapshot[key]; want.State != calendarConfirmedOpen || !mcalAdmitted(want) {
		t.Fatalf("post-boundary replay is not confirmed: %+v", want)
	}

	// Build the boundary generation off the request path exactly as the
	// maintenance step does: evaluated at the expiry, not at the build clock.
	preparedCache, err := s.loadSnapshotAt(boundary)
	if err != nil {
		t.Fatal(err)
	}
	if !preparedCache.importExpires.After(boundary) {
		t.Fatalf("prepared generation kept the expired clock: %v", preparedCache.importExpires)
	}
	armPrepared := func() *wtsPreparedGeneration {
		s.storeCache(before)
		_, gen := s.cachedSnapshot()
		p := &wtsPreparedGeneration{gen: gen, expiry: boundary, cache: preparedCache}
		s.prepared.Store(p)
		return p
	}

	// Served from its boundary until its own expiry.
	armed := armPrepared()
	start := time.Now()
	got, err := s.snapshotAt(boundary.Add(time.Second))
	elapsed := time.Since(start)
	t.Logf("boundary snapshotAt took %s", elapsed)
	if err != nil {
		t.Fatal(err)
	}
	if got != preparedCache {
		t.Fatal("prepared generation was not served at the boundary")
	}
	if cached, _ := s.cachedSnapshot(); cached != preparedCache {
		t.Fatal("prepared generation was not published at the boundary")
	}
	if served := s.prepared.Load(); served == armed {
		t.Fatal("served prepared generation was not consumed")
	}
	if gotRow, want := preparedCache.snapshot[key], expected.snapshot[key]; !reflect.DeepEqual(gotRow, want) {
		t.Fatalf("boundary result differs from the recomputed instant:\n got %+v\nwant %+v", gotRow, want)
	}

	// Past its own expiry it is never served or published: the call reloads at
	// that instant instead of extending the prepared generation's life.
	armPrepared()
	got, err = s.snapshotAt(preparedCache.importExpires)
	if err != nil {
		t.Fatal(err)
	}
	if got == preparedCache {
		t.Fatal("prepared generation served past its own expiry")
	}
	if cached, _ := s.cachedSnapshot(); cached == preparedCache {
		t.Fatal("expired prepared generation remained published")
	}

	// A boundary already gone when the maintenance step runs is not evaluated
	// at that past instant; the single-flight request reload owns that case.
	late := *before
	late.importExpires = time.Now().Add(-time.Second)
	s.storeCache(&late)
	s.prepared.Store(nil)
	if wait := s.prepareBoundary(); wait == 0 {
		t.Fatal("prepared a generation for a boundary that already passed")
	}
	if s.prepared.Load() != nil {
		t.Fatal("late boundary prepared a past-clock generation")
	}
}

func wtsLatencyMissingScope(t *testing.T, root, key string) {
	t.Helper()
	path := filepath.Join(root, "shared/market-calendar-import/freshness.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f mcalFreshness
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	clock, ok := f.Scopes[key]
	if !ok {
		t.Fatalf("missing scope %s", key)
	}
	clock.Validity = "missing"
	f.Scopes[key] = clock
	if err := writeCalendarAtomic(path, f); err != nil {
		t.Fatal(err)
	}
}

func TestWTSCalendarStaleLoadCannotReplaceNewerGeneration(t *testing.T) {
	s := NewWTSCalendar(t.TempDir())
	stale := &wtsSnapshotCache{snapshot: wtsCalendarSnapshot{}}
	s.storeCache(stale)
	_, staleGen := s.cachedSnapshot()

	fresh := &wtsSnapshotCache{snapshot: wtsCalendarSnapshot{}}
	s.storeCache(fresh)
	_, freshGen := s.cachedSnapshot()
	if freshGen <= staleGen {
		t.Fatalf("generation did not advance: %d -> %d", staleGen, freshGen)
	}

	// A request that started before the newer publication must not roll it back.
	if s.storeCacheIf(staleGen, stale) {
		t.Fatal("stale load replaced the published generation")
	}
	if got, _ := s.cachedSnapshot(); got != fresh {
		t.Fatal("stale store overwrote the published generation")
	}
	if err := s.failedLoad(staleGen, errors.New("wts_calendar_generation_changed")); err == nil {
		t.Fatal("load error was not returned")
	}
	if got, _ := s.cachedSnapshot(); got != fresh {
		t.Fatal("stale failure invalidated the published generation")
	}

	// The generation that observed the error is still invalidated.
	if err := s.failedLoad(freshGen, errors.New("wts_calendar_generation_changed")); err == nil {
		t.Fatal("current failure was not returned")
	}
	if got, _ := s.cachedSnapshot(); got != nil {
		t.Fatal("current failure retained the generation")
	}
}
