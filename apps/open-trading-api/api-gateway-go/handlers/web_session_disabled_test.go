package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestWebAuthDisabledSkipsLoginAndCSRF(t *testing.T) {
	t.Setenv("WTS_AUTH_DISABLED", "true")
	app, _, _ := webSessionFixtureMode(t, "lan", "http://192.168.0.10:8080")
	// No cookie, no Origin, no X-WTS-Request.
	webDo(t, app, httptest.NewRequest("GET", "/internal/web-session/verify", nil), 204)
	resp := webDo(t, app, httptest.NewRequest("GET", "/auth/status", nil), 200)
	var body struct {
		Authenticated bool   `json:"authenticated"`
		AccessMode    string `json:"access_mode"`
		PublicOrigin  string `json:"public_origin"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || !body.Authenticated ||
		body.AccessMode != "lan" || body.PublicOrigin != "http://192.168.0.10:8080" {
		t.Fatalf("status authenticated=%v err=%v", body.Authenticated, err)
	}
}

func TestWebAuthEnabledByDefaultRequiresLogin(t *testing.T) {
	app, _, _ := webSessionFixture(t)
	webDo(t, app, webRequest("GET", "/internal/web-session/verify", "", ""), 401)
	resp := webDo(t, app, httptest.NewRequest("GET", "/auth/status", nil), 200)
	var body struct {
		Authenticated bool `json:"authenticated"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Authenticated {
		t.Fatalf("status authenticated=%v err=%v", body.Authenticated, err)
	}
}

func TestWebAuthDisabledOperatorRouteNeedsNoCookieOrBearer(t *testing.T) {
	t.Setenv("WTS_AUTH_DISABLED", "true")
	app, _, _ := webSessionFixtureMode(t, "lan", "http://192.168.0.10:8080")
	webDo(t, app, httptest.NewRequest("GET", "/fixture", nil), 204)
}

// C4/N9: disabled auth is private-LAN only. Domain, GUA and 100.64/10 stay closed.
func TestWebAuthDisabledGuard(t *testing.T) {
	t.Setenv("WTS_AUTH_DISABLED", "true")
	for _, c := range []struct {
		mode, origin string
		disabled     bool
	}{
		{"lan", "http://192.168.0.10:8080", true},
		{"lan", "http://10.1.2.3:8080", true},
		{"lan", "http://[fd00::1]:8080", true},
		{"lan", "http://100.64.0.5:8080", false},
		{"lan", "http://[2400:1::1]:8080", false},
		{"domain", webTestOrigin, false},
		{"bogus", webTestOrigin, false},
		{"", "", false},
		{"lan", "http://8.8.8.8:8080", false},
		{"lan", "", false},
		{"", "http://8.8.8.8:8080", false},
	} {
		o, _ := newTestOperatorControl(t)
		s := NewWebSessionsForMode(o, c.mode, c.origin)
		if s.disabled != c.disabled || (!c.disabled && s.Configured()) {
			t.Fatalf("%s %s: disabled=%v configured=%v", c.mode, c.origin, s.disabled, s.Configured())
		}
	}
}
