package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

// Ordering of after-hours display answers (DESIGN-G4UI-ORDERING v2.2 §1, §2).

type u9Gate struct {
	mu      sync.Mutex
	asofs   []time.Time
	release chan struct{}
	answer  func(asof time.Time) chartCacheResponse
}

func (g *u9Gate) install(t *testing.T) {
	resetDailyU9Store()
	original := dailyU9Fetch
	t.Cleanup(func() { dailyU9Fetch = original; u9WaitWorkers(); resetDailyU9Store() })
	dailyU9Fetch = func(ctx context.Context, d *Deps, code, date string, asof time.Time) (chartCacheResponse, string) {
		g.mu.Lock()
		g.asofs = append(g.asofs, asof)
		release := g.release
		g.mu.Unlock()
		if release != nil {
			select {
			case <-release:
			case <-ctx.Done():
				return chartCacheResponse{}, "시세 조회 실패"
			}
		}
		return g.answer(asof), ""
	}
}

func (g *u9Gate) seen() []time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]time.Time(nil), g.asofs...)
}

func u9WaitWorkers() {
	for i := 0; i < 200; i++ {
		dailyU9Store.Lock()
		n := len(dailyU9Store.running)
		dailyU9Store.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func u9Value(date string, close float64) func(time.Time) chartCacheResponse {
	return func(asof time.Time) chartCacheResponse {
		day, _ := time.ParseInLocation("20060102", date, kstZone)
		bar := p3cBar(day.Add(17*time.Hour).Unix(), 5, "Closed")
		bar.Candle.High, bar.Candle.Low, bar.Candle.Close = close+5, 85, close
		return chartCacheResponse{Health: "healthy", Verified: true, AsOf: asof.UTC().Format(time.RFC3339), Bars: []chartCacheBar{bar}}
	}
}

// D1 / C13 / C4: a read started before the date moved out of range is refused when it
// completes (success included); "beyond range" has a real version from its first judgment
// and repeats reuse it.
func TestDailyU9ReadStartedBeforeRangeExitIsNotAdopted(t *testing.T) {
	g := &u9Gate{release: make(chan struct{}), answer: u9Value("20251113", 180)}
	g.install(t)
	d := &Deps{RustEngine: "http://core.invalid"}
	before := time.Date(2026, 11, 13, 23, 59, 59, 900_000_000, kstZone)
	after := time.Date(2026, 11, 14, 0, 0, 0, 100_000_000, kstZone)
	rows := u9Rows("20251113")
	applyDailyU9(u9At(d, before), "005930", rows) // starts the read, which waits on the gate
	rows = u9Rows("20251113")
	applyDailyU9(u9At(d, after), "005930", rows)
	outVer := rows[0].DailyDisplay.AnswerVersion
	if rows[0].DailyDisplay.Reason != dailyU9OutOfProviderRange || outVer == 0 {
		t.Fatalf("beyond range answer: %+v", rows[0].DailyDisplay)
	}
	close(g.release)
	u9WaitWorkers()
	rows = u9Rows("20251113")
	applyDailyU9(u9At(d, after), "005930", rows)
	if got := rows[0].DailyDisplay; got.Reason != dailyU9OutOfProviderRange || got.AnswerVersion != outVer || got.AfterClose != nil {
		t.Fatalf("read from before the range exit was adopted or the version moved: %+v (first %d)", got, outVer)
	}
	// out -> back in (server clock went back) while a read of the FIRST generation is still
	// running: that read is refused too; only the new generation's read can be adopted.
	g2 := &u9Gate{answer: u9Value("20251113", 180)}
	g2.install(t)
	first := make(chan struct{})
	g2.mu.Lock()
	g2.release = first
	g2.mu.Unlock()
	applyDailyU9(u9At(d, before), "005930", u9Rows("20251113")) // gen 1 read waits
	applyDailyU9(u9At(d, after), "005930", u9Rows("20251113"))  // gen 2: beyond range
	second := make(chan struct{})
	g2.mu.Lock()
	g2.release = second // the next read (gen 3) waits on its own gate
	g2.mu.Unlock()
	applyDailyU9(u9At(d, before), "005930", u9Rows("20251113")) // gen 3: back in range
	close(first)
	for i := 0; i < 100 && len(g2.seen()) < 2; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	dailyU9Store.Lock()
	_, adopted := dailyU9Store.entries[dailyU9Key(d, "005930", "20251113")]
	dailyU9Store.Unlock()
	close(second)
	if adopted || len(g2.seen()) != 2 {
		t.Fatalf("first-generation read adopted after re-entry (adopted=%v, reads=%d)", adopted, len(g2.seen()))
	}
	u9WaitWorkers()
	// A date judged beyond range at its first request also has a real version.
	resetDailyU9Store()
	rows = u9Rows("20251110")
	applyDailyU9(u9At(d, after), "005930", rows)
	if rows[0].DailyDisplay.AnswerVersion == 0 {
		t.Fatalf("first judgment beyond range has no version: %+v", rows[0].DailyDisplay)
	}
}

// C11/C12 (token): a request that asks for a later as_of while a read is running keeps its
// want; the running read's completion does not delete it, so the later as_of is read next.
func TestDailyU9NewerWantSurvivesTheRunningRead(t *testing.T) {
	g := &u9Gate{release: make(chan struct{}), answer: u9Value("20261113", 150)}
	g.install(t)
	d := &Deps{RustEngine: "http://core.invalid"}
	at1700 := time.Date(2026, 11, 13, 17, 0, 0, 0, kstZone)
	at1701 := at1700.Add(time.Minute)
	applyDailyU9(u9At(d, at1700), "005930", u9Rows("20261113"))
	applyDailyU9(u9At(d, at1701), "005930", u9Rows("20261113"))
	close(g.release)
	u9WaitWorkers()
	seen := g.seen()
	if len(seen) != 2 || !seen[0].Equal(at1700) || !seen[1].Equal(at1701) {
		t.Fatalf("reads by as_of = %v, want 17:00 then 17:01", seen)
	}
}

// D2: once an observation is adopted, a later request whose clock is earlier (clock step
// back, or after the kept answer expired) never asks below it.
func TestDailyU9NeverAsksBelowAnAdoptedObservation(t *testing.T) {
	g := &u9Gate{answer: u9Value("20261113", 180)}
	g.install(t)
	d := &Deps{RustEngine: "http://core.invalid"}
	at1701 := time.Date(2026, 11, 13, 17, 1, 0, 0, kstZone)
	applyDailyU9(u9At(d, at1701), "005930", u9Rows("20261113"))
	u9Backdate(10 * time.Minute) // the kept answer expired
	dailyU9Store.Lock()
	for k, e := range dailyU9Store.entries {
		e.deliveredAt = e.stored
		dailyU9Store.entries[k] = e
	}
	dailyU9Store.Unlock()
	applyDailyU9(u9At(d, at1701.Add(-61*time.Second)), "005930", u9Rows("20261113"))
	u9WaitWorkers()
	seen := g.seen()
	if len(seen) != 2 || seen[1].Before(at1701) {
		t.Fatalf("read below the adopted observation: %v", seen)
	}
}

// C5/C6: in range -> beyond range (kept answer dropped) -> back in range after the server
// clock went back: a new generation, and its new read is adopted with a larger version.
func TestDailyU9RangeReentryReadsAfreshWithALargerVersion(t *testing.T) {
	g := &u9Gate{answer: u9Value("20251113", 180)}
	g.install(t)
	d := &Deps{RustEngine: "http://core.invalid"}
	before := time.Date(2026, 11, 13, 23, 59, 59, 0, kstZone)
	after := time.Date(2026, 11, 14, 0, 0, 1, 0, kstZone)
	versions := []uint64{}
	for _, at := range []time.Time{before, after, before} {
		rows := u9Rows("20251113")
		applyDailyU9(u9At(d, at), "005930", rows)
		versions = append(versions, rows[0].DailyDisplay.AnswerVersion)
		if at.Equal(after) != (rows[0].DailyDisplay.Reason == dailyU9OutOfProviderRange) {
			t.Fatalf("at %s: %+v", at, rows[0].DailyDisplay)
		}
	}
	if !(versions[0] < versions[1] && versions[1] < versions[2]) || len(g.seen()) != 2 {
		t.Fatalf("versions %v, reads %d: want increasing and a fresh read after re-entry", versions, len(g.seen()))
	}
}

// D3: one kept observation (one version) shown with two official bars: after_obs is the
// same; after_high (regular range included) follows the official bar given.
func TestDailyU9VersionIdentifiesTheAfterObservationOnly(t *testing.T) {
	g := &u9Gate{answer: u9Value("20261002", 150)}
	g.install(t)
	d := &Deps{RustEngine: "http://core.invalid"}
	at := time.Date(2026, 10, 6, 12, 0, 0, 0, kstZone)
	low, high := u9Rows("20261002"), u9Rows("20261002")
	low[0].H, high[0].H = 110, 170
	applyDailyU9(u9At(d, at), "005930", low)
	applyDailyU9(u9At(d, at), "005930", high)
	a, b := low[0].DailyDisplay, high[0].DailyDisplay
	if a.AnswerVersion == 0 || a.AnswerVersion != b.AnswerVersion || a.AfterObs == nil || *a.AfterObs != *b.AfterObs || a.AfterObs.High != 155 {
		t.Fatalf("observation not identified by its version: %+v %+v", a, b)
	}
	if *a.AfterHigh != 155 || *b.AfterHigh != 170 {
		t.Fatalf("after_high lost its regular-range meaning: %v %v", *a.AfterHigh, *b.AfterHigh)
	}
}

// §2: the check endpoint is never cached and answers this boot; a boot id that could not
// be made turns the protocol off everywhere (no empty id, no version fields).
func TestDailyU9ProtocolCheckAndBootIDFailure(t *testing.T) {
	app := fiber.New()
	app.Get("/p", marketAfterDisplayProtocol())
	read := func() (string, map[string]any) {
		res, err := app.Test(httptest.NewRequest(http.MethodGet, "/p", nil))
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		json.NewDecoder(res.Body).Decode(&body)
		return res.Header.Get("Cache-Control"), body
	}
	cache, body := read()
	if cache != "no-store" || body["protocol"] != float64(2) || len(body["boot_id"].(string)) != 32 {
		t.Fatalf("check answer: %s %v", cache, body)
	}
	if id := dailyU9NewBootID(io.MultiReader(strings.NewReader("short"), errReader{})); id != "" {
		t.Fatalf("boot id from a failed read: %q", id)
	}
	saved := dailyU9BootID
	dailyU9BootID = ""
	t.Cleanup(func() { dailyU9BootID = saved })
	cache, body = read()
	if cache != "no-store" || body["protocol"] != float64(0) || body["boot_id"] != nil {
		t.Fatalf("protocol off answer: %s %v", cache, body)
	}
	g := &u9Gate{answer: u9Value("20261002", 150)}
	g.install(t)
	rows := u9Rows("20261002")
	applyDailyU9(u9At(&Deps{RustEngine: "http://core.invalid"}, u9Now), "005930", rows)
	meta := map[string]any{}
	dailyU9ResponseMeta(meta)
	if rows[0].DailyDisplay.AnswerVersion != 0 || rows[0].DailyDisplay.AfterObs != nil || len(meta) != 0 {
		t.Fatalf("protocol off still versioned: %+v %v", rows[0].DailyDisplay, meta)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

// AC6 (server side): a krx D daily-candles response carries the protocol and boot id at the
// top level even with no rows.
func TestDailyCandlesCarryProtocolMetaWithoutRows(t *testing.T) {
	resetDailyU9Store()
	factory := httpClientFactory
	t.Cleanup(func() { httpClientFactory = factory; resetDailyU9Store() })
	httpClientFactory = func(timeout time.Duration) *http.Client {
		return &http.Client{Timeout: timeout, Transport: webTransport(func(r *http.Request) (*http.Response, error) {
			var in chartSeriesRequest
			json.NewDecoder(r.Body).Decode(&in)
			body, _ := json.Marshal(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true,
				Reason: "no rows", Bars: []chartCacheBar{}})
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})}
	}
	app := fiber.New()
	app.Get("/daily-candles/:code", marketDailyLiveCandles(u9At(&Deps{RustEngine: "http://mock-core"}, u9Now)))
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/daily-candles/005930?market=J&period=D&limit=10", nil), 3000)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	if out["after_display_protocol"] != float64(2) || out["boot_id"] != dailyU9BootID || len(out["candles"].([]any)) != 0 {
		t.Fatalf("empty response without protocol meta: %v", out)
	}
}
