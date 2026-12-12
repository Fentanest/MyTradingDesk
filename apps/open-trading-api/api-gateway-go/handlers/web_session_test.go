package handlers

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

const webTestOrigin = "https://wts.example:8443"

func webSessionFixture(t *testing.T) (*fiber.App, *WebSessions, *time.Time) {
	return webSessionFixtureMode(t, "domain", webTestOrigin)
}

func webSessionFixtureMode(t *testing.T, mode, origin string) (*fiber.App, *WebSessions, *time.Time) {
	t.Helper()
	o, _ := newTestOperatorControl(t)
	s := NewWebSessionsForMode(o, mode, origin)
	now := time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	o.now = s.now
	app := fiber.New()
	app.Use(StandardizeHTTPErrors)
	RegisterWebSessions(app, &Deps{Operator: o, WebSessions: s})
	app.All("/fixture", o.RequireOperator, func(c *fiber.Ctx) error {
		if operatorPrincipalFrom(c) != operatorPrincipal {
			return c.SendStatus(500)
		}
		return c.SendStatus(204)
	})
	return app, s, &now
}

func webRequest(method, path, body, cookie string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", webTestOrigin)
	r.Header.Set("X-WTS-Request", "1")
	r.Host = "wts.example:8443"
	r.Header.Set("X-WTS-Host", r.Host)
	if cookie != "" {
		r.Header.Set("Cookie", cookie)
	}
	return r
}

func webDo(t *testing.T, app *fiber.App, r *http.Request, want int) *http.Response {
	t.Helper()
	resp, err := app.Test(r, -1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != want {
		t.Fatalf("%s %s status=%d want=%d", r.Method, r.URL.Path, resp.StatusCode, want)
	}
	return resp
}

func webLogin(t *testing.T, app *fiber.App, old string) string {
	t.Helper()
	resp := webDo(t, app, webRequest("POST", "/auth/login", `{"password":"`+strings.Repeat("a", 64)+`"}`, old), 200)
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatal("expected one session cookie")
	}
	c := cookies[0]
	if c.Name != WebSessionCookie || len(c.Value) != 64 || !c.Secure || !c.HttpOnly || c.Domain != "" || c.Path != "/" || c.SameSite != http.SameSiteStrictMode || c.MaxAge != 86400 {
		t.Fatal("session cookie attributes")
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("login cache")
	}
	return c.Name + "=" + c.Value
}

func TestWebSessionLifecycle(t *testing.T) {
	app, s, now := webSessionFixture(t)
	status := func(want bool) {
		resp := webDo(t, app, webRequest("GET", "/auth/status", "", ""), 200)
		var body map[string]any
		if json.NewDecoder(resp.Body).Decode(&body) != nil || body["configured"] != true || body["authenticated"] != want || len(body) != 4 {
			t.Fatal("anonymous status contract")
		}
	}
	status(false)
	first := webLogin(t, app, "")
	firstExpiry := now.Add(24 * time.Hour)
	*now = now.Add(23 * time.Hour)
	resp := webDo(t, app, webRequest("GET", "/auth/status", "", first), 200)
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	if body["authenticated"] != true || body["expires_at"] != firstExpiry.Format(time.RFC3339) || len(body) != 5 {
		t.Fatal("idle status must not count as use")
	}
	if _, ok := body["time_anchor"]; ok {
		t.Fatal("status still hands out a minute anchor")
	}
	webDo(t, app, webRequest("POST", "/fixture", "", first), 204)
	replacement := webLogin(t, app, first)
	if replacement == first {
		t.Fatal("session fixation")
	}
	webDo(t, app, webRequest("GET", "/fixture", "", first), 401)
	r := webRequest("GET", "/internal/web-session/verify", "", replacement)
	r.Header.Set("X-WTS-Method", "POST")
	webDo(t, app, r, 204)
	resp = webDo(t, app, webRequest("POST", "/auth/logout", "", replacement), 204)
	c := resp.Cookies()[0]
	// Deletion carries an expired timestamp and Max-Age=0.
	if c.Value != "" || c.MaxAge > 0 || c.Expires.IsZero() || !c.Expires.Before(*now) || !c.Secure || !c.HttpOnly || c.Domain != "" || c.Path != "/" || c.SameSite != http.SameSiteStrictMode {
		t.Fatal("delete cookie attributes")
	}
	webDo(t, app, webRequest("GET", "/fixture", "", replacement), 401)
	last := webLogin(t, app, "")
	key := sha256.Sum256([]byte(strings.TrimPrefix(last, WebSessionCookie+"=")))
	handle := s.sessions[key]
	*now = now.Add(24 * time.Hour)
	webDo(t, app, webRequest("GET", "/fixture", "", last), 401)
	select {
	case <-handle.Done:
	default:
		t.Fatal("expired session not closed")
	}
	resp = webDo(t, app, webRequest("GET", "/auth/status", "", last), 200)
	if len(resp.Cookies()) != 1 || resp.Cookies()[0].Value != "" || resp.Cookies()[0].Expires.IsZero() || !resp.Cookies()[0].Expires.Before(*now) {
		t.Fatal("dead cookie not cleared")
	}
	fresh := webLogin(t, app, "")
	restarted := fiber.New()
	newStore := NewWebSessions(s.operator, webTestOrigin)
	RegisterWebSessions(restarted, &Deps{WebSessions: newStore})
	r = webRequest("GET", "/internal/web-session/verify", "", fresh)
	r.Header.Set("X-WTS-Method", "GET")
	webDo(t, restarted, r, 401)
}

func TestWebSessionRejections(t *testing.T) {
	for _, tc := range []struct {
		name, body, cookie, origin string
		want                       int
	}{
		{"missing origin", `{"password":"x"}`, "", "", 403},
		{"null origin", `{"password":"x"}`, "", "null", 403},
		{"other port", `{"password":"x"}`, "", "https://wts.example", 403},
		{"malformed json", `{`, "", webTestOrigin, 400},
		{"extra field", `{"password":"x","user":"x"}`, "", webTestOrigin, 400},
		{"duplicate field", `{"password":"x","password":"y"}`, "", webTestOrigin, 400},
		{"oversize", strings.Repeat("x", 1025), "", webTestOrigin, 413},
		{"long cookie", `{}`, WebSessionCookie + "=" + strings.Repeat("a", 65), webTestOrigin, 401},
		{"duplicate cookie", `{}`, WebSessionCookie + "=" + strings.Repeat("a", 64) + "; " + WebSessionCookie + "=" + strings.Repeat("b", 64), webTestOrigin, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, s, _ := webSessionFixture(t)
			r := webRequest("POST", "/auth/login", tc.body, tc.cookie)
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("X-Forwarded-Host", "wts.example:8443")
			r.Header.Set("X-Forwarded-Proto", "https")
			resp := webDo(t, app, r, tc.want)
			wantCookies := 0
			if tc.cookie != "" {
				wantCookies = 1
			}
			if len(s.sessions) != 0 || len(resp.Cookies()) != wantCookies || resp.Header.Get("Cache-Control") != "no-store" {
				t.Fatal("rejection issued session or cached")
			}
			if wantCookies == 1 && (resp.Cookies()[0].Value != "" || !resp.Cookies()[0].Expires.Before(time.Now())) {
				t.Fatal("invalid cookie rejection must only delete the cookie")
			}
		})
	}
	app, _, _ := webSessionFixture(t)
	cookie := webLogin(t, app, "")
	r := webRequest("POST", "/fixture", "", cookie)
	r.Header.Del("X-WTS-Request")
	webDo(t, app, r, 403)
	r = webRequest("GET", "/internal/web-session/verify", "", cookie)
	webDo(t, app, r, 403) // missing original method cannot become GET
	r.Header.Set("X-WTS-Method", "GET")
	r.Header.Set("X-WTS-Upgrade", "websocket")
	r.Header.Set("Origin", "https://other.example")
	webDo(t, app, r, 403)
	r = webRequest("POST", "/fixture", "", WebSessionCookie+"="+strings.Repeat("f", 64))
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 64))
	resp := webDo(t, app, r, 401) // invalid cookie never falls back to Bearer
	var envelope httpErrorEnvelope
	if json.NewDecoder(resp.Body).Decode(&envelope) != nil || envelope.Code != "session_required" {
		t.Fatal("WTS error lost in standard envelope")
	}
	r.Header.Del("Cookie")
	webDo(t, app, r, 204) // internal/manual Bearer unchanged
	r.Header.Del("Authorization")
	r.Header.Set("X-Web-Principal", "operator")
	webDo(t, app, r, 401)
}

func TestWebSessionUnconfigured(t *testing.T) {
	for _, origin := range []string{"", "http://wts.example", webTestOrigin + "/path"} {
		app, s, _ := webSessionFixture(t)
		s.origin = NewWebSessions(s.operator, origin).origin
		webDo(t, app, webRequest("POST", "/auth/login", `{}`, ""), 503)
		webDo(t, app, webRequest("GET", "/internal/web-session/verify", "", ""), 503)
		resp := webDo(t, app, webRequest("GET", "/auth/status", "", ""), 200)
		var body map[string]any
		json.NewDecoder(resp.Body).Decode(&body)
		if body["configured"] != false || body["authenticated"] != false || len(body) != 4 {
			t.Fatal("unconfigured status")
		}
	}
	app, s, _ := webSessionFixture(t)
	s.operator = NewOperatorControl(t.TempDir()+"/missing", t.TempDir())
	webDo(t, app, webRequest("GET", "/internal/web-session/verify", "", ""), 503)
}

func TestWebSessionOriginSerialization(t *testing.T) {
	// The two reported configurations both differ from browser Origin output.
	for _, origin := range []string{"https://WTS.example", "https://wts.example:443"} {
		app, s, _ := webSessionFixture(t)
		s.origin = NewWebSessions(s.operator, origin).origin
		resp := webDo(t, app, webRequest("GET", "/auth/status", "", ""), 200)
		var status map[string]any
		if json.NewDecoder(resp.Body).Decode(&status) != nil || status["configured"] != false || status["authenticated"] != false {
			t.Fatal("nonserialized origin must require configuration")
		}
		webDo(t, app, webRequest("POST", "/auth/login", `{}`, ""), 503)
	}
}

func TestWebSessionInvalidCookieRecovery(t *testing.T) {
	for _, id := range []string{"malformed", strings.Repeat("f", 64)} {
		app, s, now := webSessionFixture(t)
		for _, path := range []string{"/auth/status", "/auth/login"} {
			if path == "/auth/login" && len(id) == 64 {
				cookie := webLogin(t, app, WebSessionCookie+"="+id)
				if cookie == WebSessionCookie+"="+id || len(s.sessions) != 1 || len(s.attempts) != 1 {
					t.Fatal("unregistered cookie must be replaced on the first login attempt")
				}
				webDo(t, app, webRequest("GET", "/fixture", "", cookie), 204)
				continue
			}
			method, want := "GET", 401
			if path == "/auth/login" {
				method = "POST"
			} else if len(id) == 64 {
				want = 200
			}
			resp := webDo(t, app, webRequest(method, path, `{"password":"`+strings.Repeat("a", 64)+`"}`, WebSessionCookie+"="+id), want)
			cookies := resp.Cookies()
			if len(cookies) != 1 {
				t.Fatal("invalid cookie must be cleared")
			}
			c := cookies[0]
			if c.Name != WebSessionCookie || c.Value != "" || c.MaxAge > 0 || c.Expires.IsZero() || !c.Expires.Before(*now) || !c.Secure || !c.HttpOnly || c.Domain != "" || c.Path != "/" || c.SameSite != http.SameSiteStrictMode {
				t.Fatal("recovery deletion cookie attributes")
			}
			if len(s.sessions) != 0 || resp.Header.Get("Cache-Control") != "no-store" {
				t.Fatal("invalid cookie authenticated or cached")
			}
		}
		if len(id) != 64 {
			webLogin(t, app, "") // browser applied the deletion; no automatic POST retry
		}
	}
}

func TestWebSessionUnregisteredCookieWrongPassword(t *testing.T) {
	app, s, now := webSessionFixture(t)
	stale := WebSessionCookie + "=" + strings.Repeat("f", 64)
	resp := webDo(t, app, webRequest("POST", "/auth/login", `{"password":"wrong"}`, stale), 401)
	var envelope httpErrorEnvelope
	if json.NewDecoder(resp.Body).Decode(&envelope) != nil || envelope.Code != "login_rejected" {
		t.Fatal("unregistered cookie must reach password verification")
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 || cookies[0].Name != WebSessionCookie || cookies[0].Value != "" || cookies[0].Expires.IsZero() || !cookies[0].Expires.Before(*now) {
		t.Fatal("failed login must clear the unregistered cookie")
	}
	if len(s.sessions) != 0 || len(s.attempts) != 1 {
		t.Fatal("failed login must consume exactly one attempt without issuing a session")
	}
	webLogin(t, app, "") // user retries after applying the deletion cookie
	if len(s.sessions) != 1 || len(s.attempts) != 2 {
		t.Fatal("retry must consume only its own attempt")
	}
}

// QA-W-FIX-A: a foreign page's login POSTs fail CSRF before the shared budget,
// so they cannot lock the operator out; same-origin guesses stay limited.
func TestWebSessionCrossSiteLoginDoesNotConsumeAttempts(t *testing.T) {
	app, s, _ := webSessionFixture(t)
	for i := 0; i < 40; i++ {
		r := webRequest("POST", "/auth/login", `{"password":"wrong"}`, "")
		r.Header.Set("Origin", "https://attacker.example")
		webDo(t, app, r, 403)
	}
	if len(s.attempts) != 0 {
		t.Fatalf("cross-site rejections consumed %d attempts", len(s.attempts))
	}
	webLogin(t, app, "")
}

func TestWebSessionLoginLimits(t *testing.T) {
	app, _, now := webSessionFixture(t)
	var wg sync.WaitGroup
	results := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := app.Test(webRequest("POST", "/auth/login", `{"password":"wrong"}`, ""), -1)
			if err != nil {
				results <- 0
				return
			}
			defer resp.Body.Close()
			results <- resp.StatusCode
		}()
	}
	wg.Wait()
	close(results)
	counts := map[int]int{}
	for code := range results {
		counts[code]++
	}
	if counts[401] != 5 || counts[429] != 3 {
		t.Fatal("concurrent minute budget")
	}
	for batch := 1; batch < 6; batch++ {
		*now = now.Add(time.Minute)
		for i := 0; i < 5; i++ {
			webDo(t, app, webRequest("POST", "/auth/login", `{"password":"wrong"}`, ""), 401)
		}
	}
	*now = now.Add(time.Minute)
	resp := webDo(t, app, webRequest("POST", "/auth/login", `{}`, ""), 429)
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("missing retry delay")
	}
	*now = now.Add(time.Hour)
	webLogin(t, app, "")
}

type webFailRandom struct{}

func (webFailRandom) Read([]byte) (int, error) { return 0, errors.New("synthetic random failure") }

func TestWebSessionCapacityAndRandomFailure(t *testing.T) {
	app, s, now := webSessionFixture(t)
	var cookies []string
	for i := 0; i < webSessionLimit; i++ {
		*now = now.Add(time.Minute)
		cookies = append(cookies, webLogin(t, app, ""))
	}
	// The earliest issued session was just used; the second is now the LRU.
	webDo(t, app, webRequest("GET", "/fixture", "", cookies[0]), 204)
	victim := s.sessions[sha256.Sum256([]byte(strings.TrimPrefix(cookies[1], WebSessionCookie+"=")))]
	body := `{"password":"` + strings.Repeat("a", 64) + `"}`
	s.random = webFailRandom{}
	resp := webDo(t, app, webRequest("POST", "/auth/login", body, ""), 503)
	if len(s.sessions) != webSessionLimit || len(resp.Cookies()) != 0 {
		t.Fatal("random failure changed sessions")
	}
	select {
	case <-victim.Done:
		t.Fatal("failed issuance evicted a session")
	default:
	}
	s.random = rand.Reader
	fresh := webLogin(t, app, "")
	select {
	case <-victim.Done:
	default:
		t.Fatal("LRU session not closed")
	}
	webDo(t, app, webRequest("GET", "/fixture", "", cookies[1]), 401)
	for i, cookie := range cookies {
		if i != 1 {
			webDo(t, app, webRequest("GET", "/fixture", "", cookie), 204)
		}
	}
	webDo(t, app, webRequest("GET", "/fixture", "", fresh), 204)
	webLogin(t, app, cookies[0]) // re-login replaces itself, not another browser
	for _, cookie := range cookies[2:] {
		webDo(t, app, webRequest("GET", "/fixture", "", cookie), 204)
	}
	webLogin(t, app, "")
	webDo(t, app, webRequest("POST", "/auth/login", body, ""), 429)
	if len(s.sessions) != webSessionLimit {
		t.Fatal("capacity drift")
	}
}

func TestWebSessionRenewalInterval(t *testing.T) {
	app, s, now := webSessionFixture(t)
	cookie := webLogin(t, app, "")
	session := s.sessions[sha256.Sum256([]byte(strings.TrimPrefix(cookie, WebSessionCookie+"=")))]
	initial := session.ExpiresAt
	*now = now.Add(webSessionRenewInterval - time.Second)
	resp := webDo(t, app, webRequest("GET", "/fixture", "", cookie), 204)
	if len(resp.Cookies()) != 0 || !session.ExpiresAt.Equal(initial) || !session.lastUsed.Equal(*now) {
		t.Fatal("under-interval use must only update exact LRU time")
	}
	*now = now.Add(time.Second)
	r := webRequest("GET", "/internal/web-session/verify", "", cookie)
	r.Header.Set("X-WTS-Method", "POST")
	r.Header.Del("Origin")
	webDo(t, app, r, 403)
	if !session.ExpiresAt.Equal(initial) {
		t.Fatal("CSRF failure extended session")
	}
	r.Header.Set("Origin", webTestOrigin)
	resp = webDo(t, app, r, 204)
	want := now.Add(webSessionTTL)
	if !session.ExpiresAt.Equal(want) || len(resp.Cookies()) != 1 {
		t.Fatal("verify did not renew")
	}
	c := resp.Cookies()[0]
	if c.Value != strings.TrimPrefix(cookie, WebSessionCookie+"=") || !c.Expires.Equal(want) || c.MaxAge != 86400 || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Fatal("renewal cookie contract")
	}
	resp = webDo(t, app, webRequest("GET", "/fixture", "", cookie), 204)
	if len(resp.Cookies()) != 0 {
		t.Fatal("duplicate renewal")
	}
	*now = now.Add(webSessionTTL - time.Second)
	resp = webDo(t, app, webRequest("GET", "/auth/status", "", cookie), 200)
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	if body["expires_at"] != want.Format(time.RFC3339) || len(resp.Cookies()) != 0 {
		t.Fatal("status alone extended idle session")
	}
	*now = now.Add(time.Second)
	webDo(t, app, webRequest("GET", "/fixture", "", cookie), 401)
}

func TestWebSessionAbsoluteExpiry(t *testing.T) {
	app, s, now := webSessionFixture(t)
	cookie := webLogin(t, app, "")
	session := s.sessions[sha256.Sum256([]byte(strings.TrimPrefix(cookie, WebSessionCookie+"=")))]
	deadline := now.Add(30 * 24 * time.Hour)
	// Keep using the same issued session, then renew within its final day.
	for now.Before(deadline.Add(-12 * time.Hour)) {
		*now = now.Add(23 * time.Hour)
		resp := webDo(t, app, webRequest("GET", "/fixture", "", cookie), 204)
		want := now.Add(24 * time.Hour)
		if deadline.Before(want) {
			want = deadline
		}
		if !session.ExpiresAt.Equal(want) || len(resp.Cookies()) != 1 ||
			!resp.Cookies()[0].Expires.Equal(want) || resp.Cookies()[0].MaxAge != int(want.Sub(*now).Seconds()) {
			t.Fatal("renewal must publish the earlier idle/30-day expiry and cookie age")
		}
	}
	*now = deadline.Add(-time.Second)
	webDo(t, app, webRequest("GET", "/fixture", "", cookie), 204)
	resp := webDo(t, app, webRequest("GET", "/auth/status", "", cookie), 200)
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	if body["authenticated"] != true || body["expires_at"] != deadline.Format(time.RFC3339) || !session.ExpiresAt.Equal(deadline) {
		t.Fatal("status or public expiry exceeded the issuance limit")
	}
	*now = deadline
	webDo(t, app, webRequest("GET", "/fixture", "", cookie), 401)
	select {
	case <-session.Done:
	default:
		t.Fatal("absolute expiry did not revoke the session")
	}
	resp = webDo(t, app, webRequest("GET", "/auth/status", "", cookie), 200)
	body = nil
	json.NewDecoder(resp.Body).Decode(&body)
	if body["authenticated"] != false || body["expires_at"] != nil || len(resp.Cookies()) != 1 || resp.Cookies()[0].MaxAge != -1 {
		t.Fatal("expired status retained authentication or cookie")
	}
}

// An authenticated use inside the batching interval must not be lost when it
// is the final use: status flushes its exact expiry without extending idle time.
func TestWebSessionPendingRenewal(t *testing.T) {
	app, _, now := webSessionFixture(t)
	cookie := webLogin(t, app, "")
	*now = now.Add(webSessionRenewInterval - time.Second)
	webDo(t, app, webRequest("GET", "/fixture", "", cookie), 204)
	lastUse := *now
	*now = now.Add(time.Second)
	resp := webDo(t, app, webRequest("GET", "/auth/status", "", cookie), 200)
	if len(resp.Cookies()) != 1 || !resp.Cookies()[0].Expires.Equal(lastUse.Add(webSessionTTL)) || resp.Cookies()[0].MaxAge != int(webSessionTTL.Seconds())-1 {
		t.Fatal("batched final use was lost or turned into status activity")
	}
	*now = lastUse.Add(webSessionTTL - time.Second)
	resp = webDo(t, app, webRequest("GET", "/auth/status", "", cookie), 200)
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	if body["authenticated"] != true || len(resp.Cookies()) != 0 {
		t.Fatal("expired before 24 hours since last use")
	}
	*now = now.Add(time.Second)
	webDo(t, app, webRequest("GET", "/fixture", "", cookie), 401)
}

type webBlockedRandom struct{ entered, release chan struct{} }

func (r webBlockedRandom) Read(p []byte) (int, error) {
	close(r.entered)
	<-r.release
	return rand.Read(p)
}

func TestWebSessionLogoutAllRacingLogin(t *testing.T) {
	app, s, _ := webSessionFixture(t)
	old := webLogin(t, app, "")
	random := webBlockedRandom{make(chan struct{}), make(chan struct{})}
	s.random = random
	loginDone := make(chan *http.Response, 1)
	go func() {
		resp, _ := app.Test(webRequest("POST", "/auth/login", `{"password":"`+strings.Repeat("a", 64)+`"}`, ""), -1)
		loginDone <- resp
	}()
	<-random.entered // login has verified the secret while holding the store lock
	logoutDone := make(chan *http.Response, 1)
	go func() { resp, _ := app.Test(webRequest("POST", "/auth/logout-all", "", old), -1); logoutDone <- resp }()
	close(random.release)
	login, logout := <-loginDone, <-logoutDone
	if login == nil || logout == nil {
		t.Fatal("request failed")
	}
	defer login.Body.Close()
	defer logout.Body.Close()
	if login.StatusCode != 200 || logout.StatusCode != 204 || len(s.sessions) != 0 {
		t.Fatal("login resurrected logout-all")
	}
	for _, cookie := range []string{old, WebSessionCookie + "=" + login.Cookies()[0].Value} {
		webDo(t, app, webRequest("GET", "/fixture", "", cookie), 401)
	}
}

func TestWebSessionOperatorConsumptionBoundary(t *testing.T) {
	app, s, _ := webSessionFixture(t)
	cookie := webLogin(t, app, "")
	binding := validOperatorBinding()
	challenge, err := s.operator.IssueChallenge(operatorPrincipal, binding)
	if err != nil {
		t.Fatal(err)
	}
	d := &Deps{Operator: s.operator, WebSessions: s}
	revoke := false
	app.Post("/fixture-action", s.operator.RequireOperator, func(c *fiber.Ctx) error {
		if revoke {
			s.mu.Lock()
			for key := range s.sessions {
				s.remove(key)
			}
			s.mu.Unlock()
		}
		_, _, ok := authorizeOperatorOperation(c, d, binding, challenge.ID)
		if ok {
			return c.SendStatus(204)
		}
		return nil
	})
	r := webRequest("POST", "/fixture-action", "", cookie)
	r.Header.Del("Origin")
	webDo(t, app, r, 403)
	if s.operator.challenges[challenge.ID].Consumed || len(s.operator.idempotency) != 0 {
		t.Fatal("CSRF consumed operator state")
	}
	revoke = true
	webDo(t, app, webRequest("POST", "/fixture-action", "", cookie), 401)
	if s.operator.challenges[challenge.ID].Consumed || len(s.operator.idempotency) != 0 {
		t.Fatal("revocation consumed operator state")
	}
	revoke = false
	cookie = webLogin(t, app, "")
	for i := 0; i < operatorRateLimit(binding.OperationClass); i++ {
		s.operator.AllowOperation(operatorPrincipal, binding.OperationClass)
	}
	webDo(t, app, webRequest("POST", "/fixture-action", "", cookie), 429)
	webDo(t, app, webRequest("POST", "/fixture-action", "", cookie), 409)
	if !s.operator.challenges[challenge.ID].Consumed || len(s.operator.idempotency) != 0 {
		t.Fatal("partial consumption/retry contract")
	}
}

func TestWebSessionProxyCookieIsolation(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie(WebSessionCookie); err == nil {
			w.WriteHeader(500)
			return
		}
		if c, err := r.Cookie("fixture"); err != nil || c.Value != "keep" {
			w.WriteHeader(500)
			return
		}
		if values := r.Header.Values("Cookie"); len(values) != 1 || values[0] != "fixture=keep; second=keep" {
			w.WriteHeader(500)
			return
		}
		w.Header().Add("Set-Cookie", WebSessionCookie+"=upstream; Path=/; Secure")
		w.Header().Add("Set-Cookie", "fixture=returned; Path=/; Expires=Wed, 01 Jan 2031 00:00:00 GMT")
		w.Header().Add("Set-Cookie", "second=returned; Path=/")
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.WriteHeader(204)
	}))
	defer upstream.Close()
	app, _, now := webSessionFixture(t)
	cookie := webLogin(t, app, "") + "; fixture=keep; second=keep"
	app.Get("/fixture-proxy", func(c *fiber.Ctx) error {
		err := forward(c, upstream.URL, "GET", "/", "")
		if len(c.Request().Header.Cookie(WebSessionCookie)) != 0 {
			t.Error("forward restored the gateway credential")
		}
		return err
	})
	app.Get("/fixture-http", func(c *fiber.Ctx) error { return forwardWithTimeout(c, upstream.URL, "GET", "/", "", time.Second) })
	for _, path := range []string{"/fixture-proxy", "/fixture-http"} {
		*now = now.Add(webSessionRenewInterval)
		resp := webDo(t, app, webRequest("GET", path, "", cookie), 204)
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("protected proxy response cache")
		}
		cookies := resp.Cookies()
		if len(resp.Header.Values("Set-Cookie")) != 3 || len(cookies) != 3 || cookies[0].Name != "fixture" || cookies[0].Value != "returned" || cookies[0].Expires.IsZero() || cookies[1].Name != "second" || cookies[1].Value != "returned" {
			t.Fatal("upstream response must preserve non-session cookies as separate headers")
		}
		if cookies[2].Name != WebSessionCookie || !cookies[2].Expires.Equal(now.Add(webSessionTTL)) || cookies[2].Value != strings.Split(strings.TrimPrefix(cookie, WebSessionCookie+"="), ";")[0] {
			t.Fatal("forwarder lost or replaced the gateway renewal")
		}
	}
}

func TestWebSessionInternalHMACWithoutCookie(t *testing.T) {
	app, s, _ := webSessionFixture(t)
	// Unconfigured web access must not change the internal fill HMAC boundary.
	s.origin = ""
	key := bytes.Repeat([]byte("k"), 32)
	path := t.TempDir() + "/fill-key"
	if err := os.WriteFile(path, key, 0600); err != nil {
		t.Fatal(err)
	}
	d := &Deps{FillStream: NewFillStreamControl(path)}
	d.FillStream.Now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	RegisterFillStreamInternal(app, d)
	query := "provider=ls%26kis" // stop at provider validation, before any bus
	r := webRequest("GET", fillStreamPath+"?"+query, "", "")
	webDo(t, app, r, 403)
	r.Header.Set(fillTimestampHeader, "1800000000")
	r.Header.Set(fillSignatureHeader, FillStreamSign(key, "GET", fillStreamPath, query, "1800000000"))
	webDo(t, app, r, 400)
}

func TestWebSessionOriginCanonicalForms(t *testing.T) {
	cases := []struct {
		mode, origin string
		ok           bool
	}{
		{"lan", "http://192.168.0.10:8080", true}, {"lan", "http://10.0.0.1:8080", true},
		{"lan", "http://172.16.0.1", true}, {"lan", "http://100.64.0.1:3000", true},
		{"lan", "http://[fd00::1]:8080", true}, {"lan", "http://[2400:1::1]", true},
		{"lan", "http://192.168.0.10:80", false}, {"lan", "http://192.168.0.10:080", false},
		{"lan", "http://192.168.0.10:08080", false}, {"lan", "http://192.168.0.10/", false},
		{"lan", "https://192.168.0.10:8080", false}, {"lan", "http://wts.example:8080", false},
		{"lan", "http://8.8.8.8:8080", false}, {"lan", "http://127.0.0.1:8080", false},
		{"lan", "http://169.254.1.1:8080", false}, {"lan", "http://0.0.0.0:8080", false},
		{"lan", "http://224.0.0.1:8080", false}, {"lan", "http://192.168.000.010:8080", false},
		{"lan", "http://[::]:8080", false}, {"lan", "http://[::1]:8080", false},
		{"lan", "http://[fe80::1]:8080", false}, {"lan", "http://[fe80::1%25eth0]:8080", false},
		{"lan", "http://[::ffff:192.168.0.1]:8080", false}, {"lan", "http://[2001:db8::1]:8080", false},
		{"lan", "http://[ff02::1]:8080", false}, {"lan", "http://[FD00::1]:8080", false},
		{"domain", "https://wts.example", true}, {"domain", "https://wts.example:8443", true},
		{"domain", "https://wts.example:443", false}, {"domain", "https://wts.example:0443", false},
		{"domain", "https://WTS.example", false}, {"domain", "http://wts.example", false},
		{"domain", "https://u@wts.example", false}, {"domain", "https://wts.example/", false},
		{"", "https://wts.example", false}, {"other", "https://wts.example", false},
	}
	for _, c := range cases {
		if got := validWebOrigin(c.mode, c.origin); got != c.ok {
			t.Errorf("%s %s: got %v want %v", c.mode, c.origin, got, c.ok)
		}
	}
	if WebAccessModeFromEnv("", "https://wts.example") != "domain" || WebAccessModeFromEnv("", "http://192.168.0.10:8080") != "" {
		t.Fatal("empty-mode transition rule")
	}
}

func lanRequest(method, path, body, cookie string) *http.Request {
	r := webRequest(method, path, body, cookie)
	r.Header.Set("Origin", "http://192.168.0.10:8080")
	r.Host = "192.168.0.10:8080"
	r.Header.Set("X-WTS-Host", r.Host)
	return r
}

func TestWebSessionLANCookieAndModeIsolation(t *testing.T) {
	app, s, _ := webSessionFixtureMode(t, "lan", "http://192.168.0.10:8080")
	resp := webDo(t, app, lanRequest("POST", "/auth/login", `{"password":"`+strings.Repeat("a", 64)+`"}`, ""), 200)
	cs := resp.Cookies()
	if len(cs) != 1 || cs[0].Name != WebSessionLANCookie || cs[0].Secure || !cs[0].HttpOnly || cs[0].Path != "/" ||
		cs[0].Domain != "" || cs[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("lan cookie %+v", cs)
	}
	lan := WebSessionLANCookie + "=" + cs[0].Value
	webDo(t, app, lanRequest("GET", "/fixture", "", lan), 204)
	// A domain-mode cookie value never authenticates in lan mode, and must not
	// make the request look cookie-less (Bearer bypass).
	old := WebSessionCookie + "=" + cs[0].Value
	webDo(t, app, lanRequest("GET", "/internal/web-session/verify", "", old), 401)
	r := lanRequest("GET", "/fixture", "", old)
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 64))
	webDo(t, app, r, 401)
	// Current + old cookie: authenticates; verify emits no deletion cookie, /auth/status does.
	both := lan + "; " + old
	vr := lanRequest("GET", "/internal/web-session/verify", "", both)
	vr.Header.Set("X-WTS-Method", "GET")
	if r := webDo(t, app, vr, 204); len(r.Header.Values("Set-Cookie")) > 1 {
		t.Fatal("verify must emit at most one Set-Cookie")
	}
	st := webDo(t, app, lanRequest("GET", "/auth/status", "", both), 200)
	var cleared bool
	for _, c := range st.Cookies() {
		cleared = cleared || (c.Name == WebSessionCookie && c.Value == "" && c.MaxAge < 0)
	}
	if !cleared || len(s.sessions) != 1 {
		t.Fatal("old-mode cookie must be deleted by /auth/status")
	}
}

func TestWebSessionHostBoundary(t *testing.T) {
	app, s, _ := webSessionFixture(t)
	cookie := webLogin(t, app, "")
	bad := func(r *http.Request) *http.Request { r.Host = "evil.example"; return r }
	badVerify := webRequest("GET", "/internal/web-session/verify", "", cookie)
	badVerify.Header.Set("X-WTS-Method", "GET")
	badVerify.Header.Set("X-WTS-Host", "evil.example")
	webDo(t, app, badVerify, 403)
	before := len(s.attempts)
	webDo(t, app, bad(webRequest("POST", "/auth/login", `{"password":"x"}`, "")), 403)
	webDo(t, app, bad(webRequest("POST", "/auth/logout", "", cookie)), 403)
	webDo(t, app, bad(webRequest("POST", "/auth/logout-all", "", cookie)), 403)
	if len(s.attempts) != before || len(s.sessions) != 1 {
		t.Fatal("wrong Host consumed attempts or ended the session")
	}
	resp := webDo(t, app, bad(webRequest("GET", "/auth/status", "", cookie)), 200)
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	if body["authenticated"] != false || body["access_mode"] != "domain" || body["public_origin"] != webTestOrigin || len(resp.Cookies()) != 0 {
		t.Fatalf("status with wrong Host: %v", body)
	}
	// Business routes (Next /trading/api/* path) are not subject to raw Host.
	webDo(t, app, bad(webRequest("GET", "/fixture", "", cookie)), 204)
}
