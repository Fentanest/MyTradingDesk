package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

// QA-W-FIX-A-F1: the US master refresh reports success with the eligible count, and a
// core failure (one exchange missing, nothing written) becomes a short Korean reason
// without the core's raw text.
func TestSymbolsUSCollectReportsResultWithoutRawCoreText(t *testing.T) {
	coreBody := `{"status":"success","counts":{"eligible":12228}}`
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/us-symbols/collect" || r.URL.RawQuery != "" {
			t.Errorf("unexpected core call %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(coreBody))
	}))
	defer engine.Close()
	app := fiber.New()
	app.Post("/api/symbols/us/collect", symbolsUSCollectHandler(&Deps{DataRoot: t.TempDir(), RustEngine: engine.URL}))

	call := func() map[string]any {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/api/symbols/us/collect", nil), -1)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if out := call(); out["success"] != true || out["total_count"] != float64(12228) {
		t.Fatalf("success result = %v", out)
	}
	coreBody = `{"status":"error","message":"GET https://new.real.download.dws.co.kr/common/master/amsmst.cod.zip: 404","kept_existing":true}`
	out := call()
	text, _ := json.Marshal(out)
	if out["success"] != false || !strings.Contains(string(text), "기존 목록을 유지") || strings.Contains(string(text), "http") {
		t.Fatalf("failure result = %s", text)
	}
}
