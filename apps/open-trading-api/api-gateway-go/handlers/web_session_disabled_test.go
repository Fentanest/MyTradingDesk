package handlers

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestWebAuthDisabledSkipsLoginAndCSRF(t *testing.T) {
	t.Setenv("WTS_AUTH_DISABLED", "true")
	app, _, _ := webSessionFixtureMode(t, "lan", "http://192.168.0.10:8080")
	// No cookie, no Origin, no X-WTS-Request; only the matching Host.
	vr := httptest.NewRequest("GET", "/internal/web-session/verify", nil)
	vr.Header.Set("X-WTS-Host", "192.168.0.10:8080")
	webDo(t, app, vr, 204)
	sr := httptest.NewRequest("GET", "/auth/status", nil)
	sr.Host = "192.168.0.10:8080"
	resp := webDo(t, app, sr, 200)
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

// U-1: disabling login/CSRF does not disable the Host (DNS-rebinding) check.
func TestWebAuthDisabledEnforcesHost(t *testing.T) {
	t.Setenv("WTS_AUTH_DISABLED", "true")
	const good, bad = "192.168.0.10:8080", "rebind.evil:8080"
	status := func(app *fiber.App, host string) bool {
		r := httptest.NewRequest("GET", "/auth/status", nil)
		r.Host = host
		resp := webDo(t, app, r, 200)
		var body struct {
			Authenticated bool `json:"authenticated"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body.Authenticated
	}
	check := func(t *testing.T, app *fiber.App) {
		for _, h := range []string{bad, ""} {
			r := httptest.NewRequest("GET", "/internal/web-session/verify", nil)
			if h != "" {
				r.Header.Set("X-WTS-Host", h)
			}
			resp := webDo(t, app, r, 403)
			if b, _ := io.ReadAll(resp.Body); !strings.Contains(string(b), "csrf_rejected") {
				t.Fatalf("verify body %s", b)
			}
		}
		if status(app, bad) {
			t.Fatal("status authenticated on wrong Host")
		}
		for _, path := range []string{"/auth/login", "/auth/logout", "/auth/logout-all"} {
			r := httptest.NewRequest("POST", path, nil)
			r.Host = bad
			resp := webDo(t, app, r, 403)
			if b, _ := io.ReadAll(resp.Body); !strings.Contains(string(b), "csrf_rejected") {
				t.Fatalf("%s body %s", path, b)
			}
		}
		vr := httptest.NewRequest("GET", "/internal/web-session/verify", nil)
		vr.Header.Set("X-WTS-Host", good)
		webDo(t, app, vr, 204)
		if !status(app, good) {
			t.Fatal("status not authenticated on correct Host")
		}
	}
	t.Run("operator", func(t *testing.T) {
		app, _, _ := webSessionFixtureMode(t, "lan", "http://192.168.0.10:8080")
		check(t, app)
	})
	t.Run("no-operator", func(t *testing.T) {
		s := NewWebSessionsForMode(nil, "lan", "http://192.168.0.10:8080")
		if !s.disabled || s.Configured() {
			t.Fatalf("disabled=%v configured=%v", s.disabled, s.Configured())
		}
		app := fiber.New()
		app.Use(StandardizeHTTPErrors)
		RegisterWebSessions(app, &Deps{WebSessions: s})
		check(t, app)
	})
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
