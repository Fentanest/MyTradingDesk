package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
)

func testWaitLimit(t *testing.T) time.Duration {
	t.Helper()
	return testkit.WaitLimit(t)
}

func executeHTTP(t *testing.T, handler http.Handler, ctx context.Context, req ExecuteRequest) *httptest.ResponseRecorder {
	t.Helper()
	body := testkit.MustJSON(t, req)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/v2/execute", bytes.NewReader(body)).WithContext(ctx))
	return response
}

func assertHTTPError(t *testing.T, response *httptest.ResponseRecorder, status int, code, reason string) {
	t.Helper()
	var payload struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || response.Code != status ||
		payload.Code != code || !strings.Contains(payload.Message, reason) {
		t.Fatalf("want %d %s (%s); got %d %s", status, code, reason, response.Code, response.Body)
	}
}
