// U9 is a display object only. Official J cache bars remain unchanged.
package handlers

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

// KRX after-hours display of the daily chart (display_only; official D/W/M/Y
// prices are never changed).
//
// Cause of the old always-failing append: one 30m lookup spanned the whole daily
// range and was cut at 1s, but the core built 30m bars from the whole 09:00-20:00
// day of 1m provider pages, so a cold lookup could not finish in 1s. Now:
//   - only the visible dates (newest dailyU9VisibleBars, or from the request's
//     daily_display_from) are looked up, newest first;
//   - the core is asked for the 15:30-20:00 window of ONE date, and uses the same
//     axis' stored 1m series when that provably covers the window;
//   - acquisition runs outside the daily request. The response waits at most
//     dailyU9LookupBudget for progress (it must not hold the official daily
//     bars), a date still being acquired is "미확보(불러오는 중)" and finished
//     dates are kept for later requests;
//   - acquisition for a date stops when no request has asked for it for
//     dailyU9Lease (symbol switched, chart closed): the HTTP call to the core is
//     cancelled, which ends the core's provider paging;
//   - at most dailyU9MaxWorkers symbols acquire at once; provider calls still go
//     through the shared KIS history budget.
const dailyU9LookupBudget = time.Second

const (
	dailyU9VisibleBars = 160
	dailyU9MaxWorkers  = 2

	dailyU9WindowStart = "153000" // keeps the 15:30 closing-auction bar for regular_close
	dailyU9WindowEnd   = "200000"
	dailyU9FinalTTL    = 30 * time.Minute
	dailyU9LiveTTL     = 20 * time.Second // after the value was shown once
	// A finished value nobody has fetched yet is kept for several 60s polls: a
	// slow acquisition must not expire before the chart's next poll can take it.
	dailyU9UndeliveredTTL = 3 * time.Minute
	dailyU9FailTTL        = 30 * time.Second
)

// A cold date needs several provider pages at the broker's rate limit.
var dailyU9PerDateBudget = 2 * time.Minute

// How long a wanted date stays alive without a new request asking for it. Longer
// than the chart's 60s daily poll, so acquisition continues between two polls.
var dailyU9Lease = 90 * time.Second

var dailyU9Slots = make(chan struct{}, dailyU9MaxWorkers)

// dailyU9Fetch is replaceable by tests.
var dailyU9Fetch = fetchDailyU9Window

type dailyU9Entry struct {
	r           chartCacheResponse
	fail        string
	stored      time.Time
	asof        time.Time
	deliveredAt time.Time // zero until a response carried it
	ver         uint64    // answer version given when this result was adopted
	gen         uint64    // range generation it was adopted in
}

type dailyU9Want struct {
	asof  time.Time
	lease time.Time
	token uint64 // new token whenever the want asks for a later as_of or a new generation
	gen   uint64
}

// One record per date that outlives cache expiry (after-hours display ordering,
// DESIGN-G4UI-ORDERING v2.2 §1):
//   - gen: range generation, +1 only when the range judgment changes; a result read in an
//     earlier generation is never adopted;
//   - ceil: latest as_of of a finished answer adopted in this generation; no later read
//     asks below it and no result read below it is adopted;
//   - outVer: version of this generation's "beyond range" answer (repeats reuse it).
//
// The version orders what THIS gateway adopted; it is not evidence that the core's source data
// is newer. That evidence is the N22 window_observation (after_window_source_v1) the core
// attaches to a verified window: fetchDailyU9Window checks its format and window/view hashes,
// and dailyU9AcquireDate refuses an observation older than the one already adopted for the
// same lineage/window/view (obs, obsAt).
type dailyU9DateState struct {
	seen    bool
	inRange bool
	gen     uint64
	ceil    time.Time
	outVer  uint64
	obs     *windowObservationRevision // last adopted N22 observation of this date
	obsAt   time.Time                  // when obs was adopted
}

var dailyU9Store = struct {
	sync.Mutex
	entries map[string]dailyU9Entry
	dates   map[string]*dailyU9DateState
	wanted  map[string]map[string]dailyU9Want // symbol key -> date -> want
	running map[string]bool                   // symbol key -> a worker is alive
	changed chan struct{}                     // closed and replaced when an entry is stored
	ver     uint64                            // answer versions of this boot; 0 is never given
	token   uint64
}{entries: map[string]dailyU9Entry{}, dates: map[string]*dailyU9DateState{}, wanted: map[string]map[string]dailyU9Want{}, running: map[string]bool{}, changed: make(chan struct{})}

func resetDailyU9Store() {
	dailyU9Store.Lock()
	dailyU9Store.entries = map[string]dailyU9Entry{}
	dailyU9Store.dates = map[string]*dailyU9DateState{}
	dailyU9Store.wanted = map[string]map[string]dailyU9Want{}
	dailyU9Store.Unlock()
}

// After-hours display protocol: answers carry answer_version (this boot's adoption order)
// and every krx D daily-candles response carries after_display_protocol and boot_id. The
// screen decides which boot is current only through the dedicated check endpoint.
const dailyU9Protocol = 2

// A fresh 128-bit random id per gateway start. If it cannot be made the protocol is off
// (no version fields; the check answers protocol 0) rather than running with an empty id.
var dailyU9BootID = dailyU9NewBootID(rand.Reader)

func dailyU9NewBootID(r io.Reader) string {
	b := make([]byte, 16)
	if _, err := io.ReadFull(r, b); err != nil {
		log.Printf("after-hours display protocol off: boot id: %v", err)
		return ""
	}
	return hex.EncodeToString(b)
}

// dailyU9ResponseMeta marks a krx D daily-candles response, rows or not.
func dailyU9ResponseMeta(out map[string]any) {
	if dailyU9BootID != "" {
		out["after_display_protocol"] = dailyU9Protocol
		out["boot_id"] = dailyU9BootID
	}
}

// marketAfterDisplayProtocol serves the screen's single check of the current gateway boot.
// Never cached: the answer is about this process now.
func marketAfterDisplayProtocol() fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		if dailyU9BootID == "" {
			return c.JSON(fiber.Map{"protocol": 0})
		}
		return c.JSON(fiber.Map{"protocol": dailyU9Protocol, "boot_id": dailyU9BootID})
	}
}

// dailyU9DateFor returns the date's record; the caller holds dailyU9Store.
func dailyU9DateFor(key string) *dailyU9DateState {
	st := dailyU9Store.dates[key]
	if st == nil {
		st = &dailyU9DateState{}
		dailyU9Store.dates[key] = st
	}
	return st
}

// The KIS daily-minute TR (FHKST03010230) keeps "최대 1년 분봉" (official workbook,
// 주식일별분봉조회 overview). A date older than one calendar year before the request
// date is outside what the provider supplies: it is not asked, and asking again
// cannot change that. The exact boundary near one year is not measured.
const dailyU9OutOfProviderRange = "공급자 제공 범위 밖(분봉 보관 1년)"

// dailyU9ProviderRangeStart is the first date still asked: the same month and day one
// year before the request date (KST), or that month's last day when it does not exist
// (Feb 29 -> Feb 28). time.AddDate would normalize Feb 29 to Mar 1 and drop Feb 28.
func dailyU9ProviderRangeStart(now time.Time) string {
	y, m, d := now.In(kstZone).Date()
	if last := time.Date(y-1, m+1, 0, 0, 0, 0, 0, kstZone).Day(); d > last {
		d = last
	}
	return time.Date(y-1, m, d, 0, 0, 0, 0, kstZone).Format("20060102")
}

func dailyU9BeyondProviderRange(date string, now time.Time) bool {
	return date < dailyU9ProviderRangeStart(now)
}

// A completed session is evaluated at that date's fixed 20:30 cutoff.
func dailyU9CompletedAsOf(asof time.Time) bool {
	k := asof.In(kstZone)
	return k.Hour() == 20 && k.Minute() == 30 && k.Second() == 0
}

func dailyU9Key(d *Deps, code, date string) string {
	engine := ""
	if d != nil {
		engine = d.RustEngine
	}
	return engine + "|" + code + "|" + date
}

func dailyU9EntryFresh(e dailyU9Entry, asof time.Time) bool {
	age := time.Since(e.stored)
	switch {
	case e.fail != "":
		return age < dailyU9FailTTL
	case e.asof.Equal(asof) && dailyU9CompletedAsOf(asof) && e.r.Verified:
		// Only a verified finished session (a confirmed no-trade window included) is
		// kept long.
		return age < dailyU9FinalTTL
	case e.asof.Equal(asof) && dailyU9CompletedAsOf(asof):
		// An unverified answer for a past session is a failure to read, not a result:
		// it stays unverified (shown with its reason, never as finished) and is asked
		// again after dailyU9UndeliveredTTL, not on every 60s poll, so many unverified
		// dates cannot use up the shared history budget. A forming day keeps the live
		// lifetime below (its "so far" answer is a real-time value).
		return age < dailyU9UndeliveredTTL
	case e.deliveredAt.IsZero():
		return age < dailyU9UndeliveredTTL
	default:
		return time.Since(e.deliveredAt) < dailyU9LiveTTL
	}
}

// fetchDailyU9Window asks the core for one date's after-hours window of 30m bars.
func fetchDailyU9Window(ctx context.Context, d *Deps, code, date string, asof time.Time) (out chartCacheResponse, failure string) {
	if d == nil || d.RustEngine == "" {
		return out, "core-engine 미설정"
	}
	day, err := time.ParseInLocation("20060102", date, kstZone)
	if err != nil {
		return out, "조회 종료일 오류"
	}
	key := chartCacheKey{"kr", "J", code, "30m", false, "J"}
	iso := day.Format("2006-01-02")
	body, _ := json.Marshal(map[string]any{
		"key": key, "from": iso, "to": iso, "as_of": asof.UTC().Format(time.RFC3339), "min_bars": 1,
		"window_start": dailyU9WindowStart, "window_end": dailyU9WindowEnd,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(d.RustEngine, "/")+"/api/history-cache/window", bytes.NewReader(body))
	if err != nil {
		return out, "요청 생성 실패"
	}
	req.Header.Set("Content-Type", "application/json")
	raw, status, err := readChartResponse(req, dailyU9PerDateBudget)
	if err != nil || status != http.StatusOK {
		log.Printf("daily after-hours window failed symbol=%s date=%s status=%d", code, date, status)
		return out, "시세 조회 실패"
	}
	if json.Unmarshal(raw, &out) != nil || out.Key != key || out.Source != "KIS" || out.AsOf != asof.UTC().Format(time.RFC3339) || out.Bars == nil || out.Health == "" {
		return chartCacheResponse{}, "시세 응답 확인 실패"
	}
	if !dailyU9ObservationValid(out, code, day, asof) {
		return chartCacheResponse{}, "시세 응답 확인 실패"
	}
	return out, ""
}

func dailyU9Authenticated(r chartCacheResponse) bool {
	return r.Verified && (r.Health == "healthy" || (r.Health == "no_trade" && r.Reason == "window_no_trade"))
}

func dailyU9IsLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// dailyU9ObservationValid checks the N22 contract on a core window answer: an authenticated
// answer carries window_observation whose window/view hashes are those of the requested native
// 1m key, day, [lo,hi) and until=min(as_of,hi) (same bytes as core window_observation.rs);
// any other answer carries none.
func dailyU9ObservationValid(r chartCacheResponse, code string, day time.Time, asof time.Time) bool {
	o := r.WindowObservation
	if !dailyU9Authenticated(r) {
		return o == nil
	}
	if o == nil || o.Contract != "after_window_source_v1" || !dailyU9IsLowerHex(o.Lineage, 32) ||
		!dailyU9IsLowerHex(o.Window, 64) || !dailyU9IsLowerHex(o.View, 64) || !dailyU9IsLowerHex(o.Fingerprint, 64) {
		return false
	}
	if n, err := strconv.ParseUint(o.Counter, 10, 64); err != nil || n < 1 || strconv.FormatUint(n, 10) != o.Counter {
		return false
	}
	window, view := dailyU9ExpectedObservation(code, day, asof)
	return o.Window == window && o.View == view
}

func dailyU9ExpectedObservation(code string, day time.Time, asof time.Time) (window, view string) {
	iso := day.Format("2006-01-02")
	at := func(hms string) int64 {
		h, _ := strconv.Atoi(hms[0:2])
		m, _ := strconv.Atoi(hms[2:4])
		sec, _ := strconv.Atoi(hms[4:6])
		return time.Date(day.Year(), day.Month(), day.Day(), h, m, sec, 0, kstZone).Unix()
	}
	lo, hi := at(dailyU9WindowStart), at(dailyU9WindowEnd)
	until := asof.Unix()
	if until > hi {
		until = hi
	}
	native := chartCacheKey{"kr", "J", code, "1m", false, "J"}
	w, _ := json.Marshal([]any{native, iso, lo, hi})
	v, _ := json.Marshal(struct {
		Key   chartCacheKey `json:"key"`
		Day   string        `json:"day"`
		Lo    int64         `json:"lo"`
		Hi    int64         `json:"hi"`
		Until int64         `json:"until"`
	}{native, iso, lo, hi, until})
	return fmt.Sprintf("%x", sha256.Sum256(w)), fmt.Sprintf("%x", sha256.Sum256(v))
}

// dailyU9ObservationAdoptable decides whether a verified answer may replace what is adopted.
// Same lineage + window + view: counter (uint64) below the adopted one is an older
// observation, the same counter with another fingerprint is a protocol error; the same pair
// is a re-delivery of the same observation. A different lineage has no order against the
// adopted one: it is taken only if its read started after the adopted one was stored, so a
// late answer of the earlier lineage cannot overwrite the current one.
func dailyU9ObservationAdoptable(st *dailyU9DateState, o *windowObservationRevision, readStarted time.Time) (bool, string) {
	if o == nil || st.obs == nil {
		return true, ""
	}
	a := st.obs
	if o.Lineage != a.Lineage {
		if readStarted.Before(st.obsAt) {
			return false, "late answer of another lineage"
		}
		return true, ""
	}
	if o.Window != a.Window || o.View != a.View {
		return true, ""
	}
	n, _ := strconv.ParseUint(o.Counter, 10, 64)
	cur, _ := strconv.ParseUint(a.Counter, 10, 64)
	switch {
	case n < cur:
		return false, "older observation counter"
	case n == cur && o.Fingerprint != a.Fingerprint:
		return false, "protocol error: same counter, different fingerprint"
	}
	return true, ""
}

type dailyU9 struct {
	RegularClose *float64 `json:"regular_close"`
	// after_high/after_low replace the daily candle's high/low in the after-hours view
	// (kr-daily-display.ts): the regular-session high/low extended by traded after-hours
	// bars, never the after-hours range alone. after_close is the last traded after bar's close.
	AfterHigh  *float64 `json:"after_high"`
	AfterLow   *float64 `json:"after_low"`
	AfterClose *float64 `json:"after_close"`
	Reason     string   `json:"reason"`
	QuotedAt   *string  `json:"quoted_at"` // trade time of the last after-hours row; null when unknown
	// QueryAsOf is the as_of of the core query this display came from, unchanged
	// however long the finished value was kept; null when no query answered yet.
	QueryAsOf   *string `json:"query_as_of"`
	DisplayOnly bool    `json:"display_only"`
	// AfterObs is the after-hours observation alone (positive-volume after bars; omitted when
	// none). AnswerVersion identifies that observation (not the regular-session bar it is shown
	// with): the screen combines it with the current official row. Both only with the protocol.
	AfterObs      *dailyU9Obs `json:"after_obs,omitempty"`
	AnswerVersion uint64      `json:"answer_version,omitempty"`
}

type dailyU9Obs struct {
	High     float64 `json:"high"`
	Low      float64 `json:"low"`
	Close    float64 `json:"close"`
	QuotedAt *string `json:"quoted_at"`
}

// 30m cache bars are complete aggregates of KIS 1m, and 16:00/20:00
// are exact grid boundaries. Only after-window prices contribute. The daily V
// is already the whole trading day (2026-10-22) and the official KIS spec has
// no regular-only volume, so no volume is derived here.
func dailyU9FromMinutes(b dailyLiveCandle, r chartCacheResponse, fetchError string) *dailyU9 {
	out := &dailyU9{Reason: fetchError, DisplayOnly: true}
	if fetchError == "" && r.AsOf != "" {
		asOf := r.AsOf
		out.QueryAsOf = &asOf
	}
	// The core proved the window by a successful walk below its start and found no
	// trade: no after-hours value (never a regular-session price or a made-up bar),
	// and not "미확보". While the window is still open that is only "so far".
	if out.Reason == "" && r.Health == "no_trade" {
		if r.Verified && r.Reason == "window_no_trade" {
			out.Reason = "장후 거래 없음"
		} else {
			out.Reason = "장후 거래 아직 없음"
		}
		return out
	}
	if out.Reason == "" {
		out.Reason = chartCacheNote(r)
	}
	if out.Reason != "" {
		out.Reason = "미확보(" + out.Reason + ")"
		return out
	}
	day, err := time.ParseInLocation("20060102", b.Date, kstZone)
	if err != nil {
		out.Reason = "애프터 거래일 확인 실패"
		return out
	}
	out.RegularClose, _ = regularCloseFromMinutes(b.Date, r)
	start := day.Add(16 * time.Hour).Unix()
	end := day.Add(20 * time.Hour).Unix()
	asof, err := time.Parse(time.RFC3339, r.AsOf)
	if err != nil {
		out.Reason = "애프터 조회 시각 확인 실패"
		return out
	}
	h, l, c := b.H, b.L, b.C
	obs := dailyU9Obs{High: math.Inf(-1), Low: math.Inf(1)}
	count := 0
	var quoted *string
	for _, bar := range r.Bars {
		m := bar.Candle
		// A zero-volume bar is the provider's no-trade row (kept by the core as
		// received); its price is not an after-hours trade, so it never makes a value.
		if m.Ts < start || m.Ts >= end || m.Ts > asof.Unix() || !(m.Volume > 0) {
			continue
		}
		h = math.Max(h, m.High)
		l = math.Min(l, m.Low)
		c = m.Close
		obs.High, obs.Low, obs.Close = math.Max(obs.High, m.High), math.Min(obs.Low, m.Low), m.Close
		count++
		quoted = bar.QuotedAt
	}
	// A healthy cache proves its selected window; no traded after-hours bar during
	// elapsed trading time is no after-market price (shown as no trade, value "-").
	if count == 0 {
		out.Reason = "장후 거래 아직 없음"
		if asof.Unix() >= end {
			out.Reason = "장후 거래 없음"
		}
		return out
	}
	out.AfterHigh = &h
	out.AfterLow = &l
	out.AfterClose = &c
	out.QuotedAt = quoted
	obs.QuotedAt = quoted
	out.AfterObs = &obs
	return out
}

// applyDailyU9 fills DailyDisplay for the visible dates only. from (YYYYMMDD,
// optional) is the first visible date; default is the newest dailyU9VisibleBars.
func applyDailyU9(d *Deps, code string, bars []dailyLiveCandle) {
	applyDailyU9Range(d, code, bars, "")
}

func applyDailyU9Range(d *Deps, code string, bars []dailyLiveCandle, from string) {
	if len(bars) == 0 {
		return
	}
	// code comes from fiber's c.Params, which aliases a reused request buffer; the background
	// worker outlives the request, so it must own its copy.
	code, from = strings.Clone(code), strings.Clone(from)
	first := 0
	if from != "" {
		for first < len(bars) && bars[first].Date < from {
			first++
		}
	} else if len(bars) > dailyU9VisibleBars {
		first = len(bars) - dailyU9VisibleBars
	}
	wk := dailyU9Key(d, code, "")
	asofs := make([]time.Time, len(bars))
	beyond := make([]bool, len(bars))
	start := false
	dailyU9Store.Lock()
	// The range judgment and an open date's as_of use one instant taken under the lock,
	// so their order is the lock order: a request that read its clock earlier cannot move
	// a date back into range after a later request judged it out.
	now := lastKnownNow(d)
	for i := first; i < len(bars); i++ {
		date := bars[i].Date
		day, err := time.ParseInLocation("20060102", date, kstZone)
		if err != nil {
			continue
		}
		key := dailyU9Key(d, code, date)
		st := dailyU9DateFor(key)
		if dailyU9BeyondProviderRange(date, now) {
			beyond[i] = true
			if !st.seen || st.inRange {
				// First judgment, or in -> out: a new generation. The kept answer and any want
				// are dropped; a read already running is refused when it completes (gen).
				st.seen, st.inRange, st.ceil = true, false, time.Time{}
				st.gen++
				delete(dailyU9Store.entries, key)
				delete(dailyU9Store.wanted[wk], date)
				dailyU9Store.ver++
				st.outVer = dailyU9Store.ver
			}
			continue
		}
		if !st.seen {
			st.seen, st.inRange = true, true
		} else if !st.inRange {
			// out -> in (the server clock went back): a new generation, read afresh.
			st.inRange, st.ceil = true, time.Time{}
			st.gen++
		}
		// Historical display is evaluated through that date's completed session;
		// a forming day uses the current instant, never below an adopted observation.
		asofs[i] = now
		if cutoff := day.Add(20*time.Hour + 30*time.Minute); cutoff.Before(now) {
			asofs[i] = cutoff
		}
		if asofs[i].Before(st.ceil) {
			asofs[i] = st.ceil
		}
		if e, ok := dailyU9Store.entries[key]; ok && e.gen == st.gen && dailyU9EntryFresh(e, asofs[i]) {
			continue
		}
		if dailyU9Store.wanted[wk] == nil {
			dailyU9Store.wanted[wk] = map[string]dailyU9Want{}
		}
		w, ok := dailyU9Store.wanted[wk][date]
		if !ok || w.gen != st.gen || asofs[i].After(w.asof) {
			dailyU9Store.token++
			w = dailyU9Want{asof: maxTime(asofs[i], w.asof), token: dailyU9Store.token, gen: st.gen}
		}
		w.lease = time.Now().Add(dailyU9Lease)
		dailyU9Store.wanted[wk][date] = w
		start = true
	}
	if start && !dailyU9Store.running[wk] {
		dailyU9Store.running[wk] = true
		go dailyU9Worker(d, code)
	}
	dailyU9Store.Unlock()
	// Wait (bounded) for progress; the official daily bars are never held longer.
	timer := time.NewTimer(dailyU9LookupBudget)
	defer timer.Stop()
	for {
		dailyU9Store.Lock()
		complete := true
		for i := first; i < len(bars); i++ {
			if asofs[i].IsZero() {
				continue
			}
			key := dailyU9Key(d, code, bars[i].Date)
			if e, ok := dailyU9Store.entries[key]; !ok || e.gen != dailyU9Store.dates[key].gen || !dailyU9EntryFresh(e, asofs[i]) {
				complete = false
			}
		}
		changed := dailyU9Store.changed
		dailyU9Store.Unlock()
		if complete {
			break
		}
		select {
		case <-changed:
			continue
		case <-timer.C:
		}
		break
	}
	dailyU9Store.Lock()
	defer dailyU9Store.Unlock()
	protocol := dailyU9BootID != ""
	for i := first; i < len(bars); i++ {
		key := dailyU9Key(d, code, bars[i].Date)
		if beyond[i] {
			// A fixed fact, not a failure to retry: no value, no query time.
			bars[i].DailyDisplay = &dailyU9{Reason: dailyU9OutOfProviderRange, DisplayOnly: true}
			if protocol {
				bars[i].DailyDisplay.AnswerVersion = dailyU9Store.dates[key].outVer
			}
			continue
		}
		if asofs[i].IsZero() {
			bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], chartCacheResponse{}, "애프터 거래일 확인 실패")
			continue
		}
		e, ok := dailyU9Store.entries[key]
		if !ok || e.gen != dailyU9Store.dates[key].gen || !dailyU9EntryFresh(e, asofs[i]) {
			// A date that is not stored yet is wanted by the live worker started
			// (or already running) above; it is being acquired.
			bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], chartCacheResponse{}, "불러오는 중")
			continue
		}
		if e.deliveredAt.IsZero() && e.fail == "" {
			e.deliveredAt = time.Now()
			dailyU9Store.entries[key] = e
		}
		bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], e.r, e.fail)
		if protocol {
			bars[i].DailyDisplay.AnswerVersion = e.ver
		} else {
			bars[i].DailyDisplay.AfterObs = nil
		}
	}
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// dailyU9Worker acquires wanted dates newest first. It ends when no date is
// wanted (leases lapse when requests stop), and it deregisters itself under the
// same lock that found the queue empty, so a later request always starts a new
// worker instead of waiting on a finished one.
func dailyU9Worker(d *Deps, code string) {
	wk := dailyU9Key(d, code, "")
	for {
		dailyU9Store.Lock()
		now := time.Now()
		dates := []string{}
		for date, want := range dailyU9Store.wanted[wk] {
			if want.lease.Before(now) {
				delete(dailyU9Store.wanted[wk], date)
				continue
			}
			dates = append(dates, date)
		}
		if len(dates) == 0 {
			delete(dailyU9Store.running, wk)
			delete(dailyU9Store.wanted, wk)
			dailyU9Store.Unlock()
			return
		}
		sort.Sort(sort.Reverse(sort.StringSlice(dates)))
		dailyU9Store.Unlock()
		date := dates[0]
		dailyU9AcquireDate(d, code, wk, date)
	}
}

func dailyU9WantAlive(wk, date string) (dailyU9Want, bool) {
	dailyU9Store.Lock()
	defer dailyU9Store.Unlock()
	want, ok := dailyU9Store.wanted[wk][date]
	return want, ok && want.lease.After(time.Now())
}

func dailyU9AcquireDate(d *Deps, code, wk, date string) {
	// Concurrent symbols are capped; waiting for a slot also ends when the want lapses.
	for acquired := false; !acquired; {
		select {
		case dailyU9Slots <- struct{}{}:
			acquired = true
		case <-time.After(time.Second):
			if _, alive := dailyU9WantAlive(wk, date); !alive {
				dailyU9Store.Lock()
				delete(dailyU9Store.wanted[wk], date)
				dailyU9Store.Unlock()
				return
			}
		}
	}
	defer func() { <-dailyU9Slots }()
	want, alive := dailyU9WantAlive(wk, date)
	if !alive {
		dailyU9Store.Lock()
		delete(dailyU9Store.wanted[wk], date)
		dailyU9Store.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dailyU9PerDateBudget)
	defer cancel()
	stop := make(chan struct{})
	defer close(stop)
	go func() { // cancel the core call when nobody asks for this date any more
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if _, alive := dailyU9WantAlive(wk, date); !alive {
					cancel()
					return
				}
			}
		}
	}()
	readStarted := time.Now()
	r, fail := dailyU9Fetch(ctx, d, code, date, want.asof)
	dailyU9Store.Lock()
	defer dailyU9Store.Unlock()
	key := dailyU9Key(d, code, date)
	current, wantedNow := dailyU9Store.wanted[wk][date]
	if wantedNow && current.token == want.token {
		delete(dailyU9Store.wanted[wk], date) // a newer want (later as_of or generation) stays
	}
	if fail != "" && (!wantedNow || !current.lease.After(time.Now())) {
		return // abandoned (nobody asks for it any more): nothing stored, nothing claimed
	}
	st := dailyU9Store.dates[key]
	if st == nil || st.gen != want.gen || !st.inRange {
		return // read in an earlier range generation: the newer judgment stands (success or failure)
	}
	if want.asof.Before(st.ceil) {
		return // never adopt an observation read below one already adopted
	}
	if fail == "" {
		if ok, why := dailyU9ObservationAdoptable(st, r.WindowObservation, readStarted); !ok {
			log.Printf("daily after-hours window not adopted symbol=%s date=%s: %s", code, date, why)
			return // the adopted observation stands
		}
		if r.WindowObservation != nil {
			o := *r.WindowObservation
			st.obs, st.obsAt = &o, time.Now()
		}
	}
	dailyU9Store.ver++
	dailyU9Store.entries[key] = dailyU9Entry{r: r, fail: fail, stored: time.Now(), asof: want.asof, ver: dailyU9Store.ver, gen: st.gen}
	if fail == "" && r.Verified && want.asof.After(st.ceil) {
		st.ceil = want.asof
	}
	close(dailyU9Store.changed)
	dailyU9Store.changed = make(chan struct{})
}

// The cache preserves the 15:30 closing-auction label. A 15:00 aggregate,
// a 15:00 aggregate or an incomplete auction is no substitute.
func regularCloseFromMinutes(date string, r chartCacheResponse) (*float64, *string) {
	day, err := time.ParseInLocation("20060102", date, kstZone)
	if err != nil {
		return nil, nil
	}
	return regularCloseFromBars(day.Add(15*time.Hour+30*time.Minute), r)
}

func regularCloseFromBars(closeAt time.Time, r chartCacheResponse) (*float64, *string) {
	asof, err := time.Parse(time.RFC3339, r.AsOf)
	if err != nil || !r.Verified || r.Health != "healthy" || r.Key.Axis != "J" {
		return nil, nil
	}
	for _, bar := range r.Bars {
		if bar.Candle.Ts == closeAt.Unix() && bar.State == "Closed" && bar.Settlement > 0 && bar.Settlement <= asof.Unix() && !closeAt.After(asof) && finiteQuoteNumber(bar.Candle.Close) && bar.Candle.Close > 0 {
			price := bar.Candle.Close
			quoted := closeAt.UTC().Format(time.RFC3339)
			return &price, &quoted
		}
	}
	return nil, nil
}
