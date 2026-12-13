package handlers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestAutoTradingNotificationSettingsProxy(t *testing.T) {
	const body = `{"status":"success","data":{"webhook_configured":true,"webhook_url_masked":"http…(24)"}}`
	var gotMethods []string
	var gotPost string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auto-trading/notification-settings" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		gotMethods = append(gotMethods, r.Method)
		if r.Method == http.MethodPost {
			raw, _ := io.ReadAll(r.Body)
			gotPost = string(raw)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer upstream.Close()
	app := fiber.New()
	RegisterAutoTrading(app.Group("/api/auto-trading"), &Deps{RustEngine: upstream.URL})
	for _, prefix := range []string{"/api/auto-trading", "/api/auto-trading/dry-run", "/api/auto-trading/live-order"} {
		get, err := app.Test(httptest.NewRequest(http.MethodGet, prefix+"/notification-settings", nil))
		if err != nil || get.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %v, err=%v", prefix, get, err)
		}
		get.Body.Close()
		req := httptest.NewRequest(http.MethodPost, prefix+"/notification-settings", strings.NewReader(`{"webhook_enabled":true}`))
		req.Header.Set("Content-Type", "application/json")
		post, err := app.Test(req)
		if err != nil || post.StatusCode != http.StatusOK {
			t.Fatalf("POST %s = %v, err=%v", prefix, post, err)
		}
		post.Body.Close()
	}
	if len(gotMethods) != 6 || !strings.Contains(gotPost, `"webhook_enabled":true`) {
		t.Fatalf("methods=%v post=%s", gotMethods, gotPost)
	}
}
