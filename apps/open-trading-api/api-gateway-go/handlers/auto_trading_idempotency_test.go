package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestAutoTradingUpsertJobForwardsClientRequestIdAndPreservesStatusCodes(t *testing.T) {
	var seenBody map[string]any
	upstreamStatus := http.StatusOK
	upstreamBody := `{"status":"success","data":{"config":{"id":"job-1"}}}`

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/auto-trading/jobs" {
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.String())
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream body: %v", err)
		}
		seenBody = map[string]any{}
		if err := json.Unmarshal(raw, &seenBody); err != nil {
			t.Errorf("unmarshal upstream body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(upstreamStatus)
		_, _ = io.WriteString(w, upstreamBody)
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterAutoTrading(app.Group("/api/auto-trading"), &Deps{RustEngine: upstream.URL})

	post := func(payload string) (int, string) {
		req := httptest.NewRequest(
			http.MethodPost,
			"/api/auto-trading/live-order/jobs",
			bytes.NewBufferString(payload),
		)
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(got)
	}

	status, body := post(`{"id":"","name":"idem-job","client_request_id":"req-gw-1","enabled":false}`)
	if status != http.StatusOK || body != upstreamBody {
		t.Fatalf("200 response = %d %s", status, body)
	}
	if seenBody["client_request_id"] != "req-gw-1" {
		t.Fatalf("client_request_id not forwarded: %#v", seenBody)
	}
	if seenBody["workspace_kind"] != "live-order" {
		t.Fatalf("workspace_kind = %#v, want live-order", seenBody["workspace_kind"])
	}

	upstreamStatus = http.StatusConflict
	upstreamBody = `{"status":"error","message":"같은 생성 요청 식별자가 다른 작업 설정으로 이미 사용되었습니다"}`
	status, body = post(`{"id":"","name":"idem-job-2","client_request_id":"req-gw-1","enabled":false}`)
	if status != http.StatusConflict || body != upstreamBody {
		t.Fatalf("409 response = %d %s", status, body)
	}

	upstreamStatus = http.StatusBadRequest
	upstreamBody = `{"status":"error","message":"생성 요청 식별자는 1자 이상 128자 이하여야 합니다"}`
	status, body = post(`{"id":"","name":"idem-job","client_request_id":"","enabled":false}`)
	if status != http.StatusBadRequest || body != upstreamBody {
		t.Fatalf("400 response = %d %s", status, body)
	}
}
