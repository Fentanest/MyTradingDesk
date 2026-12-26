package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"github.com/gofiber/fiber/v2"
)

func testWaitLimit(t *testing.T) time.Duration {
	t.Helper()
	return testkit.WaitLimit(t)
}

func testWaitLimitMS(t *testing.T) int {
	t.Helper()
	return testkit.WaitLimitMS(t)
}

func readBody(t *testing.T, body io.Reader) string {
	t.Helper()
	return testkit.ReadBody(t, body)
}

func kstAt(y int, m time.Month, d, h, min int) time.Time {
	return testkit.KST(y, m, d, h, min, 0)
}

func atET(y int, m time.Month, d, h, min int) time.Time {
	return testkit.ET(nil, y, m, d, h, min, 0)
}

func fiberGetJSONAs[T any](t *testing.T, app *fiber.App, path string) (int, T) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func fiberGetJSON(t *testing.T, app *fiber.App, path string) (int, map[string]any) {
	t.Helper()
	return fiberGetJSONAs[map[string]any](t, app, path)
}

func fiberGetJSONOK(t *testing.T, app *fiber.App, path string) map[string]any {
	t.Helper()
	status, doc := fiberGetJSON(t, app, path)
	if status != http.StatusOK {
		t.Fatalf("%s: status=%d response=%v", path, status, doc)
	}
	return doc
}

func fiberGetJSONDoc(t *testing.T, app *fiber.App, path string) map[string]any {
	t.Helper()
	_, doc := fiberGetJSON(t, app, path)
	return doc
}

func searchSymbolsDoc(t *testing.T, app *fiber.App, query string) map[string]any {
	t.Helper()
	return fiberGetJSONDoc(t, app, "/api/symbols/search?"+query)
}
