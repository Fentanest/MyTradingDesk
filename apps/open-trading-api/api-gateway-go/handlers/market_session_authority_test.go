package handlers

// B1/L7-E1 tests register the actual route against loopback core responses,
// never a broker. The gateway adds only the server-clock remaining lifetime.
import (
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func authorityFixtures(t *testing.T, market string) []struct {
	ID       string         `json:"id"`
	Response map[string]any `json:"response"`
} {
	t.Helper()
	raw, err := os.ReadFile("../../contracts/fixtures/session-authority-v1/wire.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Cases []struct {
			ID       string         `json:"id"`
			Response map[string]any `json:"response"`
		} `json:"cases"`
	}
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		ID       string         `json:"id"`
		Response map[string]any `json:"response"`
	}{}
	for _, c := range v.Cases {
		if c.Response["market"] == market {
			cases = append(cases, c)
		}
	}
	want := map[string]int{"us": 5, "kr": 8}[market]
	if len(cases) != want {
		t.Fatal(market, len(cases))
	}
	return cases
}

func TestN15SessionAuthorityWireAndNullable(t *testing.T) {
	for _, c := range authorityFixtures(t, "us") {
		t.Run(c.ID, func(t *testing.T) {
			raw, _ := json.Marshal(c.Response)
			if _, _, ok := validSessionAuthority(raw, "us", "NAS"); !ok {
				t.Fatal(string(raw))
			}
		})
	}
	for _, c := range authorityFixtures(t, "kr") {
		exchange := c.Response["exchange"].(string)
		t.Run(c.ID, func(t *testing.T) {
			raw, _ := json.Marshal(c.Response)
			if _, _, ok := validSessionAuthority(raw, "kr", exchange); !ok {
				t.Fatal(string(raw))
			}
		})
	}
	base := authorityFixtures(t, "us")[0].Response
	for key, value := range map[string]any{"schema_version": 2, "market": "kr", "exchange": "NYS", "state": "future", "reason": "", "as_of": nil, "valid_until": base["as_of"], "active_session": nil, "session_start_ts": nil, "trading_date": "2026-02-30", "calendar_state": "confirmed_closed", "basis": "rule_projected", "slot_generation": "", "calendar_generation": nil, "authority_generation": nil} {
		t.Run(key, func(t *testing.T) {
			v := map[string]any{}
			for k, x := range base {
				v[k] = x
			}
			v[key] = value
			raw, _ := json.Marshal(v)
			if _, _, ok := validSessionAuthority(raw, "us", "NAS"); ok {
				t.Fatal("invalid accepted", string(raw))
			}
		})
	}
	for key := range base {
		v := map[string]any{}
		for k, x := range base {
			v[k] = x
		}
		delete(v, key)
		raw, _ := json.Marshal(v)
		if _, _, ok := validSessionAuthority(raw, "us", "NAS"); ok {
			t.Fatal("missing accepted", key)
		}
	}
}

func TestN15SessionAuthorityActualRoutePassFailureAndNoCache(t *testing.T) {
	response := authorityFixtures(t, "us")[0].Response
	raw, _ := json.Marshal(response)
	var calls atomic.Int32
	var mode atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/session-authority" || r.URL.Query().Get("market") != "us" || r.URL.Query().Get("exchange") == "" || r.URL.Query().Has("symbol") {
			t.Error(r.URL)
		}
		switch mode.Load() {
		case 1:
			w.WriteHeader(404)
		case 2:
			_, _ = w.Write([]byte(`{"state":"closed"}`))
		case 3:
			_, _ = w.Write([]byte(strings.Repeat(" ", 65537)))
		default:
			_, _ = w.Write(raw)
		}
	}))
	defer core.Close()
	now := time.Unix(int64(response["as_of"].(float64))+1, 0)
	app := fiber.New()
	registerSessionAuthority(app.Group("/api/markets"), core.URL, core.Client(), func() time.Time { return now })
	get := func(exchange string, want int) []byte {
		t.Helper()
		r, e := app.Test(httptest.NewRequest("GET", "/api/markets/overseas/session-authority?exchange="+exchange, nil), testWaitLimitMS(t))
		if e != nil {
			t.Fatal(e)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != want || r.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("status=%d body=%s", r.StatusCode, b)
		}
		return b
	}
	for i := 0; i < 2; i++ {
		body := get("NAS", 200)
		expected := string(raw[:len(raw)-1]) + `,"server_remaining_ms":29000}`
		if string(body) != expected {
			t.Fatalf("byte order changed:\n got=%s\nwant=%s", body, expected)
		}
		var got, want map[string]any
		if json.Unmarshal(body, &got) != nil || json.Unmarshal(raw, &want) != nil {
			t.Fatal(string(body))
		}
		remaining, ok := got["server_remaining_ms"].(float64)
		if !ok || remaining != 29000 {
			t.Fatalf("server_remaining_ms=%v body=%s", got["server_remaining_ms"], body)
		}
		delete(got, "server_remaining_ms")
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("core bytes changed: %s", body)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("cached authority")
	}
	before := calls.Load()
	get("unknown", 400)
	if calls.Load() != before {
		t.Fatal("invalid exchange forwarded")
	}
	for _, m := range []int32{1, 2, 3} {
		mode.Store(m)
		b := get("NAS", 503)
		if strings.Contains(string(b), "as_of") {
			t.Fatal("fabricated server clock")
		}
	}
	mode.Store(0)
	now = time.Unix(int64(response["valid_until"].(float64)), 0)
	get("NAS", 503)
	now = time.Unix(int64(response["as_of"].(float64))-1, 0)
	get("NAS", 503)
}

func TestN15SessionAuthorityTransitClockAndFailure(t *testing.T) {
	response := authorityFixtures(t, "us")[0].Response
	raw, _ := json.Marshal(response)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(raw) }))
	defer core.Close()
	at := int64(response["as_of"].(float64))
	for _, step := range []time.Duration{31 * time.Second, -time.Second} {
		calls := 0
		app := fiber.New()
		registerSessionAuthority(app.Group("/api/markets"), core.URL, core.Client(), func() time.Time {
			calls++
			if calls == 1 {
				return time.Unix(at, 0)
			}
			return time.Unix(at, 0).Add(step)
		})
		r, err := app.Test(httptest.NewRequest("GET", "/api/markets/overseas/session-authority?exchange=NAS", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 503 {
			t.Fatal(r.StatusCode)
		}
	}
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closed.Close()
	app := fiber.New()
	registerSessionAuthority(app.Group("/api/markets"), closed.URL, closed.Client(), time.Now)
	r, err := app.Test(httptest.NewRequest("GET", "/api/markets/overseas/session-authority?exchange=NAS", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 503 {
		t.Fatal(r.StatusCode)
	}
}

func TestN15SessionAuthorityNextAuthorityHandoff(t *testing.T) {
	response := authorityFixtures(t, "us")[0].Response
	clone := func() map[string]any {
		v := map[string]any{}
		for k, x := range response {
			v[k] = x
		}
		return v
	}
	asOf := int64(response["as_of"].(float64))
	next := clone()
	next["as_of"] = asOf + 10
	next["valid_until"] = asOf + 30
	next["session_start_ts"] = asOf + 10
	next["active_session"] = "premarket"
	withNext := func(n map[string]any) []byte {
		v := clone()
		v["valid_until"] = asOf + 10
		v["next_authority"] = n
		raw, _ := json.Marshal(v)
		return raw
	}
	raw := withNext(next)
	if at, until, ok := validSessionAuthority(raw, "us", "NAS"); !ok || at != asOf || until != asOf+10 {
		t.Fatalf("valid handoff rejected: %s", raw)
	}
	for name, mutate := range map[string]func(map[string]any){
		"as-of-not-boundary": func(n map[string]any) { n["as_of"] = asOf + 11 },
		"beyond-horizon":     func(n map[string]any) { n["valid_until"] = asOf + 31 },
		"next-unknown":       func(n map[string]any) { n["state"] = "unknown" },
		"nested-handoff":     func(n map[string]any) { n["next_authority"] = clone() },
	} {
		t.Run(name, func(t *testing.T) {
			n := map[string]any{}
			for k, x := range next {
				n[k] = x
			}
			mutate(n)
			invalid := withNext(n)
			if _, _, ok := validSessionAuthority(invalid, "us", "NAS"); ok {
				t.Fatalf("invalid handoff accepted: %s", invalid)
			}
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(invalid)
			}))
			defer core.Close()
			now := time.Unix(asOf, 0)
			app := fiber.New()
			registerSessionAuthority(app.Group("/api/markets"), core.URL, core.Client(), func() time.Time { return now })
			r, err := app.Test(httptest.NewRequest("GET", "/api/markets/session-authority?market=us&exchange=NAS", nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			if r.StatusCode != 503 {
				t.Fatalf("status=%d", r.StatusCode)
			}
		})
	}

	// A well-formed handoff on an unknown/unavailable parent is rejected: only
	// a decided (open|closed) parent section may hand off.
	var unknownParent map[string]any
	for _, c := range authorityFixtures(t, "us") {
		if c.ID == "unknown" {
			unknownParent = c.Response
		}
	}
	if unknownParent == nil {
		t.Fatal("missing unknown fixture")
	}
	parentUnknown := map[string]any{}
	for k, x := range unknownParent {
		parentUnknown[k] = x
	}
	parentUnknown["valid_until"] = asOf + 10
	parentUnknown["next_authority"] = next
	rawUnknown, _ := json.Marshal(parentUnknown)
	if _, _, ok := validSessionAuthority(rawUnknown, "us", "NAS"); ok {
		t.Fatalf("handoff on unknown parent accepted: %s", rawUnknown)
	}
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(rawUnknown)
	}))
	defer core.Close()
	app := fiber.New()
	registerSessionAuthority(app.Group("/api/markets"), core.URL, core.Client(), func() time.Time { return time.Unix(asOf, 0) })
	r, err := app.Test(httptest.NewRequest("GET", "/api/markets/session-authority?market=us&exchange=NAS", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 503 {
		t.Fatalf("unknown-parent handoff status=%d", r.StatusCode)
	}
}

func TestSessionAuthorityServerRemainingIsBoundedByGatewayClock(t *testing.T) {
	response := authorityFixtures(t, "us")[0].Response
	raw, _ := json.Marshal(response)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(raw) }))
	defer core.Close()
	until := int64(response["valid_until"].(float64))
	now := time.Unix(until-1, 0)
	app := fiber.New()
	registerSessionAuthority(app.Group("/api/markets"), core.URL, core.Client(), func() time.Time { return now })
	get := func() (int, map[string]any) {
		t.Helper()
		r, err := app.Test(httptest.NewRequest("GET", "/api/markets/overseas/session-authority?exchange=NAS", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var body map[string]any
		if r.StatusCode == 200 && json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatal("invalid body")
		}
		return r.StatusCode, body
	}
	// The upstream response still advertises 30 seconds, but only one second
	// remains on the gateway clock.
	if status, body := get(); status != 200 {
		t.Fatalf("status=%d", status)
	} else if remaining, ok := body["server_remaining_ms"].(float64); !ok || remaining != 1000 {
		t.Fatalf("server_remaining_ms=%v", body["server_remaining_ms"])
	}
	// A single millisecond before expiry is still positive.
	now = time.Unix(until, 0).Add(-time.Millisecond)
	if status, body := get(); status != 200 {
		t.Fatalf("status=%d", status)
	} else if remaining, ok := body["server_remaining_ms"].(float64); !ok || remaining != 1 {
		t.Fatalf("server_remaining_ms=%v", body["server_remaining_ms"])
	}
	// At or past the boundary the response is refused, not re-extended.
	now = time.Unix(until, 0)
	if status, _ := get(); status != 503 {
		t.Fatalf("status=%d", status)
	}
}

func TestSessionAuthorityKrAndCompatRoutesShareCoreResult(t *testing.T) {
	responses := map[string]map[string]any{}
	for _, c := range authorityFixtures(t, "kr") {
		responses[c.ID] = c.Response
	}
	kr := responses["kr_un_regular"]
	krRaw, _ := json.Marshal(kr)
	us := authorityFixtures(t, "us")[0].Response
	usRaw, _ := json.Marshal(us)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("market") {
		case "kr":
			_, _ = w.Write(krRaw)
		default:
			_, _ = w.Write(usRaw)
		}
	}))
	defer core.Close()
	for _, tc := range []struct {
		name   string
		market string
		raw    []byte
		path   string
		active string
	}{
		{"kr-new", "kr", krRaw, "/api/markets/session-authority?market=kr&exchange=UN", "krx_nxt_regular"},
		{"us-new", "us", usRaw, "/api/markets/session-authority?market=us&exchange=NAS", "regular"},
		{"us-compat", "us", usRaw, "/api/markets/overseas/session-authority?exchange=NAS", "regular"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asOf := int64(kr["as_of"].(float64))
			if tc.market == "us" {
				asOf = int64(us["as_of"].(float64))
			}
			now := time.Unix(asOf+1, 0)
			app := fiber.New()
			registerSessionAuthority(app.Group("/api/markets"), core.URL, core.Client(), func() time.Time { return now })
			r, err := app.Test(httptest.NewRequest("GET", tc.path, nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			b, _ := io.ReadAll(r.Body)
			if r.StatusCode != 200 {
				t.Fatalf("status=%d body=%s", r.StatusCode, b)
			}
			var got, want map[string]any
			if json.Unmarshal(b, &got) != nil || json.Unmarshal(tc.raw, &want) != nil {
				t.Fatal(string(b))
			}
			if got["active_session"] != tc.active || got["server_remaining_ms"] != float64(29000) {
				t.Fatalf("body=%s", b)
			}
			delete(got, "server_remaining_ms")
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("core result changed: %s", b)
			}
		})
	}
	// Unknown markets/exchanges are rejected before any core call.
	app := fiber.New()
	registerSessionAuthority(app.Group("/api/markets"), core.URL, core.Client(), time.Now)
	for _, path := range []string{
		"/api/markets/session-authority?market=kr&exchange=NAS",
		"/api/markets/session-authority?market=us&exchange=KRX",
		"/api/markets/session-authority?market=xx&exchange=KRX",
		"/api/markets/overseas/session-authority?market=kr&exchange=UN",
	} {
		r, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 400 {
			t.Fatalf("%s status=%d", path, r.StatusCode)
		}
	}
	// The legacy and single endpoints return the same body for the same clock.
	now := time.Unix(int64(us["as_of"].(float64))+1, 0)
	app = fiber.New()
	registerSessionAuthority(app.Group("/api/markets"), core.URL, core.Client(), func() time.Time { return now })
	read := func(path string) map[string]any {
		t.Helper()
		r, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var body map[string]any
		if r.StatusCode != 200 || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatalf("%s status=%d", path, r.StatusCode)
		}
		return body
	}
	if newBody, compatBody := read("/api/markets/session-authority?market=us&exchange=NAS"), read("/api/markets/overseas/session-authority?exchange=NAS"); !reflect.DeepEqual(newBody, compatBody) {
		t.Fatalf("routes differ: %v vs %v", newBody, compatBody)
	}
}

func TestSessionAuthorityKrVocabularyMatchesOrderProjection(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/domestic-session-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Projections struct {
			VenuePhaseWindows map[string][]struct {
				Phase string `json:"phase"`
			} `json:"venue_phase_windows"`
			DeskWindows []struct {
				Code string `json:"code"`
			} `json:"desk_windows"`
		} `json:"projections"`
		EffectiveSelector struct {
			LegacyOverrides struct {
				KrxPhase struct {
					Phase string `json:"phase"`
				} `json:"krx_phase"`
				DeskWindow struct {
					Code string `json:"code"`
				} `json:"desk_window"`
			} `json:"legacy_overrides"`
		} `json:"effective_selector"`
	}
	if err = json.Unmarshal(raw, &contract); err != nil {
		t.Fatal(err)
	}
	for venue, windows := range contract.Projections.VenuePhaseWindows {
		exchange := map[string]string{"krx": "KRX", "nxt": "NXT"}[venue]
		if exchange == "" {
			t.Fatalf("unexpected venue %s", venue)
		}
		for _, window := range windows {
			if !sessionAuthorityActive("kr", exchange, window.Phase) {
				t.Fatalf("authority vocabulary missing %s phase %q", exchange, window.Phase)
			}
			// NXT restricted order entry is an active session phase but explicitly
			// not an executable venue; the order authority keeps that distinction.
			if window.Phase == "restricted_order_entry" {
				continue
			}
			if !venueOpen(SessionVenueProjection{State: "KnownOpen", Phase: window.Phase}) {
				t.Fatalf("order authority cannot open contract phase %q", window.Phase)
			}
		}
	}
	legacy := contract.EffectiveSelector.LegacyOverrides.KrxPhase.Phase
	if !sessionAuthorityActive("kr", "KRX", legacy) {
		t.Fatalf("authority vocabulary missing legacy phase %q", legacy)
	}
	for _, window := range contract.Projections.DeskWindows {
		if window.Code == "closed_before" || window.Code == "closed_after" {
			continue
		}
		if !sessionAuthorityActive("kr", "UN", window.Code) {
			t.Fatalf("authority vocabulary missing UN desk code %q", window.Code)
		}
	}
	if legacyDesk := contract.EffectiveSelector.LegacyOverrides.DeskWindow.Code; legacyDesk == "" {
		t.Fatal("legacy desk window missing")
	}
	for _, wrong := range [][2]string{
		{"KRX", "pre"},
		{"KRX", "nxt_pre"},
		{"NXT", "regular"},
		{"NXT", "krx_aftermarket"},
		{"UN", "main"},
		{"UN", "krx_aftermarket"},
	} {
		if sessionAuthorityActive("kr", wrong[0], wrong[1]) {
			t.Fatalf("%s must not accept %q", wrong[0], wrong[1])
		}
	}
}

type officialFixtureReader struct {
	calendar *officialCalendar
	now      time.Time
}

func (r officialFixtureReader) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	return r.calendar.ledgerEntry(venue, date, r.now), nil
}

// Same official fixture and dates as the Rust authority test: an open official
// row whose clock is unpublished must be unknown in both projections.
func TestOfficialUnpublishedScheduleMatchesSessionAuthority(t *testing.T) {
	root, _ := officialTestRoot(t)
	calendar, err := readOfficialCalendar(root, slotContractDir(), os.ReadFile)
	if err != nil {
		t.Fatal(err)
	}
	now, _ := time.Parse(time.RFC3339, "2026-10-18T00:00:00+00:00")
	reader := officialFixtureReader{calendar: calendar, now: now}
	kst := time.FixedZone("KST", 9*3600)
	for _, day := range []time.Time{
		time.Date(2026, 11, 19, 9, 30, 0, 0, kst),
		time.Date(2027, 1, 4, 9, 30, 0, 0, kst),
	} {
		projection := ProjectMarketSession(reader, "kr", day)
		for _, axis := range []string{"krx", "nxt"} {
			if projection.Venues[axis].State != "Unknown" || projection.Venues[axis].Reason != "official_schedule_unverified" {
				t.Fatalf("%s %s: %+v", day.Format("2006-01-02"), axis, projection.Venues[axis])
			}
		}
		if projection.CalendarState != "Unknown" {
			t.Fatalf("%s calendar=%s", day.Format("2006-01-02"), projection.CalendarState)
		}
	}
}

func TestSessionAuthorityRejectsInvalidMarketPayloads(t *testing.T) {
	krCases := authorityFixtures(t, "kr")
	base := krCases[0].Response
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"kr-us-session", func(v map[string]any) { v["active_session"] = "daytime" }},
		{"kr-wrong-market", func(v map[string]any) { v["market"] = "us" }},
		{"kr-wrong-exchange", func(v map[string]any) { v["exchange"] = "NXT" }},
		{"kr-basis", func(v map[string]any) { v["basis"] = "confirmed" }},
		{"kr-calendar", func(v map[string]any) { v["calendar_state"] = "confirmed_closed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := map[string]any{}
			for k, x := range base {
				v[k] = x
			}
			tc.mutate(v)
			raw, _ := json.Marshal(v)
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(raw) }))
			defer core.Close()
			now := time.Unix(int64(v["as_of"].(float64))+1, 0)
			app := fiber.New()
			registerSessionAuthority(app.Group("/api/markets"), core.URL, core.Client(), func() time.Time { return now })
			r, err := app.Test(httptest.NewRequest("GET", "/api/markets/session-authority?market=kr&exchange=UN", nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			if r.StatusCode != 503 {
				t.Fatal(r.StatusCode)
			}
		})
	}
	// A US payload cannot satisfy a KR request and vice versa.
	us := authorityFixtures(t, "us")[0].Response
	usRaw, _ := json.Marshal(us)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(usRaw) }))
	defer core.Close()
	now := time.Unix(int64(us["as_of"].(float64))+1, 0)
	app := fiber.New()
	registerSessionAuthority(app.Group("/api/markets"), core.URL, core.Client(), func() time.Time { return now })
	r, err := app.Test(httptest.NewRequest("GET", "/api/markets/session-authority?market=kr&exchange=UN", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 503 {
		t.Fatal(r.StatusCode)
	}
	// A US request with a KR-only active session is rejected too.
	bad := map[string]any{}
	for k, x := range us {
		bad[k] = x
	}
	bad["active_session"] = "pre"
	badRaw, _ := json.Marshal(bad)
	coreBad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(badRaw) }))
	defer coreBad.Close()
	app = fiber.New()
	registerSessionAuthority(app.Group("/api/markets"), coreBad.URL, coreBad.Client(), func() time.Time { return now })
	r, err = app.Test(httptest.NewRequest("GET", "/api/markets/session-authority?market=us&exchange=NAS", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 503 {
		t.Fatal(r.StatusCode)
	}
}
