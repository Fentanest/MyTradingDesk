package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestWebAuthDisabledSkipsLoginAndCSRF(t *testing.T) {
	t.Setenv("WTS_AUTH_DISABLED", "true")
	app, _, _ := webSessionFixture(t)
	// No cookie, no Origin, no X-WTS-Request.
	webDo(t, app, httptest.NewRequest("GET", "/internal/web-session/verify", nil), 204)
	resp := webDo(t, app, httptest.NewRequest("GET", "/auth/status", nil), 200)
	var body struct {
		Authenticated bool `json:"authenticated"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || !body.Authenticated {
		t.Fatalf("status authenticated=%v err=%v", body.Authenticated, err)
	}
}

func TestWebAuthEnabledByDefaultRequiresLogin(t *testing.T) {
	app, _, _ := webSessionFixture(t)
	webDo(t, app, httptest.NewRequest("GET", "/internal/web-session/verify", nil), 401)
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
	app, _, _ := webSessionFixture(t)
	webDo(t, app, httptest.NewRequest("GET", "/fixture", nil), 204)
}
