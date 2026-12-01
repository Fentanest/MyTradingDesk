package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"
)

const (
	n22Lineage = "0123456789abcdef0123456789abcdef"
	n22Hash    = "09f217755c24014578e471c5c005f039ed8300d3feb2e61e305aab955b0d9bbc"
)

// Golden: sha256 of the exact compact JSON the core's window_observation.rs hashes
// (serde_json of (key, day, lo, hi) and of Scope{key,day,lo,hi,until}), computed outside Go.
func TestDailyU9N22HashesMatchCoreBytes(t *testing.T) {
	day := time.Date(2026, 11, 27, 0, 0, 0, 0, kstZone)
	window, view := dailyU9ExpectedObservation("005930", day, time.Date(2026, 11, 27, 17, 0, 0, 0, kstZone))
	if window != n22Hash || view != "218d14f177cd9801b60758e3c401a5d8eeed375966a4340baa9b8301a6ca7fa8" {
		t.Fatalf("window=%s view=%s", window, view)
	}
	_, late := dailyU9ExpectedObservation("005930", day, time.Date(2026, 11, 28, 9, 0, 0, 0, kstZone))
	_, atHi := dailyU9ExpectedObservation("005930", day, time.Date(2026, 11, 27, 20, 0, 0, 0, kstZone))
	if late != atHi {
		t.Fatal("until must be capped at the window end")
	}
}

func n22Observation(t *testing.T, code string, day, asof time.Time, counter string) *windowObservationRevision {
	window, view := dailyU9ExpectedObservation(code, day, asof)
	return &windowObservationRevision{Contract: "after_window_source_v1", Lineage: n22Lineage, Window: window, View: view, Counter: counter, Fingerprint: n22Hash}
}

func n22Fetch(t *testing.T, mutate func(r *chartCacheResponse)) string {
	asof := time.Date(2026, 11, 27, 17, 0, 0, 0, kstZone)
	day := time.Date(2026, 11, 27, 0, 0, 0, 0, kstZone)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := chartCacheResponse{Key: chartCacheKey{"kr", "J", "005930", "30m", false, "J"}, AsOf: asof.UTC().Format(time.RFC3339),
			Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{}, WindowObservation: n22Observation(t, "005930", day, asof, "7")}
		mutate(&r2)
		json.NewEncoder(w).Encode(r2)
	}))
	defer server.Close()
	_, fail := fetchDailyU9Window(context.Background(), &Deps{RustEngine: server.URL}, "005930", "20261127", asof)
	return fail
}

func TestDailyU9N22FetchChecksObservation(t *testing.T) {
	if fail := n22Fetch(t, func(*chartCacheResponse) {}); fail != "" {
		t.Fatalf("valid observation refused: %s", fail)
	}
	bad := map[string]func(r *chartCacheResponse){
		"missing on verified":  func(r *chartCacheResponse) { r.WindowObservation = nil },
		"other contract":       func(r *chartCacheResponse) { r.WindowObservation.Contract = "after_window_source_v2" },
		"short lineage":        func(r *chartCacheResponse) { r.WindowObservation.Lineage = "abc" },
		"upper-case lineage":   func(r *chartCacheResponse) { r.WindowObservation.Lineage = strings.ToUpper(n22Lineage) },
		"window mismatch":      func(r *chartCacheResponse) { r.WindowObservation.Window = strings.Repeat("0", 64) },
		"view mismatch":        func(r *chartCacheResponse) { r.WindowObservation.View = strings.Repeat("0", 64) },
		"counter zero":         func(r *chartCacheResponse) { r.WindowObservation.Counter = "0" },
		"counter not decimal":  func(r *chartCacheResponse) { r.WindowObservation.Counter = "0x7" },
		"counter leading zero": func(r *chartCacheResponse) { r.WindowObservation.Counter = "07" },
		"counter > uint64":     func(r *chartCacheResponse) { r.WindowObservation.Counter = "18446744073709551616" },
		"bad fingerprint":      func(r *chartCacheResponse) { r.WindowObservation.Fingerprint = "xyz" },
		"on unverified answer": func(r *chartCacheResponse) { r.Verified, r.Health = false, "unverified" },
	}
	for name, mutate := range bad {
		if fail := n22Fetch(t, mutate); fail != "시세 응답 확인 실패" {
			t.Errorf("%s: fail=%q", name, fail)
		}
	}
	// A closed verified no-trade window is an authenticated observation too.
	if fail := n22Fetch(t, func(r *chartCacheResponse) { r.Health, r.Reason = "no_trade", "window_no_trade" }); fail != "" {
		t.Fatalf("no-trade observation refused: %s", fail)
	}
	// An open no-trade window is not authenticated and carries none.
	if fail := n22Fetch(t, func(r *chartCacheResponse) {
		r.Health, r.Reason, r.Verified, r.WindowObservation = "no_trade", "window_no_trade_so_far", false, nil
	}); fail != "" {
		t.Fatalf("unauthenticated answer without observation refused: %s", fail)
	}
}

func TestDailyU9N22AdoptionOrder(t *testing.T) {
	obs := func(lineage, counter, fp string) *windowObservationRevision {
		return &windowObservationRevision{Contract: "after_window_source_v1", Lineage: lineage, Window: "w", View: "v", Counter: counter, Fingerprint: fp}
	}
	other := "fedcba9876543210fedcba9876543210"
	adopted := time.Now()
	st := &dailyU9DateState{obs: obs(n22Lineage, "10", "f10"), obsAt: adopted}
	cases := []struct {
		name    string
		o       *windowObservationRevision
		started time.Time
		want    bool
	}{
		{"numeric not lexicographic: 11 > 10", obs(n22Lineage, "11", "f11"), adopted, true},
		{"lower counter 2 < 10 refused", obs(n22Lineage, "2", "f2"), adopted, false},
		{"same counter, other fingerprint is a protocol error", obs(n22Lineage, "10", "other"), adopted, false},
		{"same counter and fingerprint is a re-delivery", obs(n22Lineage, "10", "f10"), adopted, true},
		{"other view: no order between them", &windowObservationRevision{Lineage: n22Lineage, Window: "w", View: "v2", Counter: "1", Fingerprint: "x"}, adopted, true},
		{"other lineage read started before the adopted one: late, refused", obs(other, "99", "x"), adopted.Add(-time.Second), false},
		{"other lineage read started after: taken, no rank by counter", obs(other, "1", "x"), adopted.Add(time.Second), true},
		{"no observation (mock/no contract field)", nil, adopted, true},
	}
	for _, c := range cases {
		if got, why := dailyU9ObservationAdoptable(st, c.o, c.started); got != c.want {
			t.Errorf("%s: got %v (%s)", c.name, got, why)
		}
	}
}

// dailyU9AcquireDate keeps the adopted entry when an older observation arrives, adopts a
// newer one, and still takes a re-delivery (a new official daily correction is combined later).
func TestDailyU9N22AcquireKeepsNewestObservation(t *testing.T) {
	resetDailyU9Store()
	original := dailyU9Fetch
	t.Cleanup(func() { dailyU9Fetch = original; resetDailyU9Store() })
	d := &Deps{RustEngine: "http://core.invalid"}
	code, date := "005930", "20261127"
	wk, key := dailyU9Key(d, code, ""), dailyU9Key(d, code, date)
	day := time.Date(2026, 11, 27, 0, 0, 0, 0, kstZone)
	counter, fp := "5", "fp5"
	dailyU9Fetch = func(ctx context.Context, _ *Deps, code, date string, asof time.Time) (chartCacheResponse, string) {
		o := n22Observation(t, code, day, asof, counter)
		o.Fingerprint = fp
		return chartCacheResponse{Health: "healthy", Verified: true, AsOf: asof.UTC().Format(time.RFC3339), Bars: []chartCacheBar{}, WindowObservation: o}, ""
	}
	acquire := func(asof time.Time) {
		dailyU9Store.Lock()
		st := dailyU9DateFor(key)
		st.seen, st.inRange = true, true
		dailyU9Store.wanted[wk] = map[string]dailyU9Want{date: {asof: asof, lease: time.Now().Add(time.Minute), token: 1, gen: st.gen}}
		dailyU9Store.Unlock()
		dailyU9AcquireDate(d, code, wk, date)
	}
	adoptedCounter := func() string {
		dailyU9Store.Lock()
		defer dailyU9Store.Unlock()
		return dailyU9Store.dates[key].obs.Counter
	}
	asof := time.Date(2026, 11, 27, 20, 30, 0, 0, kstZone) // closed window: same view on every read
	acquire(asof)
	if adoptedCounter() != "5" {
		t.Fatal("first observation not adopted")
	}
	counter, fp = "4", "fp4"
	acquire(asof)
	if adoptedCounter() != "5" {
		t.Fatal("older counter replaced the adopted observation")
	}
	counter, fp = "5", "different"
	acquire(asof)
	if dailyU9Store.entries[key].r.WindowObservation.Fingerprint != "fp5" {
		t.Fatal("same counter with another fingerprint was adopted")
	}
	counter, fp = "5", "fp5"
	acquire(asof)
	counter, fp = "12", "fp12"
	acquire(asof)
	if adoptedCounter() != "12" {
		t.Fatal("higher counter (numeric 12 > 5) not adopted")
	}
}

// fiber's c.Params aliases a reused request buffer. The worker outlives the request, so
// applyDailyU9Range must own its copy: overwriting the caller's bytes afterwards must not
// change the symbol the core is asked for.
func TestDailyU9WorkerOwnsCodeAfterRequestBufferReuse(t *testing.T) {
	resetDailyU9Store()
	original := dailyU9Fetch
	t.Cleanup(func() { dailyU9Fetch = original; resetDailyU9Store() })
	var mu sync.Mutex
	seen := []string{}
	release := make(chan struct{})
	dailyU9Fetch = func(ctx context.Context, _ *Deps, code, date string, asof time.Time) (chartCacheResponse, string) {
		<-release
		mu.Lock()
		seen = append(seen, code)
		mu.Unlock()
		return chartCacheResponse{}, "시세 조회 실패"
	}
	buf := []byte("005930")
	code := unsafe.String(&buf[0], len(buf))
	now := time.Now().In(kstZone)
	date := now.AddDate(0, 0, -1).Format("20060102")
	done := make(chan struct{})
	go func() {
		applyDailyU9Range(&Deps{RustEngine: "http://core.invalid"}, code, []dailyLiveCandle{{Date: date, O: 1, H: 1, L: 1, C: 1, V: 1}}, "")
		close(done)
	}()
	<-done // returns after the bounded wait while the worker is still blocked on the fetch
	copy(buf, "/00066")
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n, first := len(seen), ""
		if n > 0 {
			first = seen[0]
		}
		mu.Unlock()
		if n > 0 {
			if first != "005930" {
				t.Fatalf("worker saw the overwritten buffer: %q", first)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("worker never fetched")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
