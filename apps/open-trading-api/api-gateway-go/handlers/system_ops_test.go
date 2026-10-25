package handlers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
)

const testOperatorToken = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func systemOpsTestApp(control *OperatorControl, deps *Deps) *fiber.App {
	app := fiber.New()
	deps.Operator = control
	RegisterSystemOps(app.Group("/api/system/ops", control.RequireOperator), deps)
	return app
}

func operatorJSONRequest(t *testing.T, app *fiber.App, method, path string, payload any, spoofedUser string) (*http.Response, map[string]any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(method, path, bytes.NewReader(body))
	request.Header.Set(fiber.HeaderAuthorization, "Bearer "+testOperatorToken)
	request.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	if spoofedUser != "" {
		request.Header.Set("X-User-Id", spoofedUser)
	}
	response, err := app.Test(request, -1)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.NewDecoder(response.Body).Decode(&decoded); err != nil {
		_ = response.Body.Close()
		t.Fatalf("decode response: %v", err)
	}
	_ = response.Body.Close()
	return response, decoded
}

func issueHTTPChallenge(t *testing.T, app *fiber.App, binding OperatorBinding, spoofedUser string) string {
	t.Helper()
	response, decoded := operatorJSONRequest(t, app, http.MethodPost, "/api/system/ops/challenges", binding, spoofedUser)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("challenge status=%d body=%#v", response.StatusCode, decoded)
	}
	challengeID, _ := decoded["challenge_id"].(string)
	if challengeID == "" {
		t.Fatalf("challenge id missing: %#v", decoded)
	}
	return challengeID
}

func TestSystemOpsValidationFsyncsIntentAndDeduplicates(t *testing.T) {
	control, _ := newTestOperatorControl(t)
	var upstreamCalls atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		upstreamCalls.Add(1)
		paths, _ := filepath.Glob(filepath.Join(control.dataRoot, "audit", "operator-ledger-*.jsonl"))
		if len(paths) != 1 {
			t.Errorf("upstream crossed before ledger intent existed: %v", paths)
		} else {
			body, err := os.ReadFile(paths[0])
			if err != nil || !bytes.Contains(body, []byte(`"phase":"intent"`)) {
				t.Errorf("upstream crossed before fsynced intent: err=%v body=%s", err, body)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"operation":"pause","affected":1,"request_ids":[],"state_authority":"e_ctl"}`)
	}))
	defer core.Close()
	app := systemOpsTestApp(control, &Deps{OperatorCredentialValidator: func(context.Context, string) string {
		response, err := http.Get(core.URL)
		if err != nil {
			return "validation_failure"
		}
		response.Body.Close()
		return "success"
	}})
	binding := validOperatorBinding()
	binding.OperationClass = "credential_validation"
	binding.Scope = OperatorScope{RequestID: "kis"}

	for attempt := 0; attempt < 2; attempt++ {
		challengeID := issueHTTPChallenge(t, app, binding, fmt.Sprintf("spoof-%d", attempt))
		response, decoded := operatorJSONRequest(t, app, http.MethodPost,
			"/api/system/ops/credentials/kis/validate",
			operatorActionBody{Scope: binding.Scope, IdempotencyKey: binding.IdempotencyKey, ChallengeID: challengeID},
			fmt.Sprintf("spoof-%d", attempt),
		)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("mutation status=%d body=%#v", response.StatusCode, decoded)
		}
		if attempt == 1 && decoded["deduplicated"] != true {
			t.Fatalf("second request was not durably deduplicated: %#v", decoded)
		}
	}
	if upstreamCalls.Load() != 1 {
		t.Fatalf("idempotent replay made %d upstream calls", upstreamCalls.Load())
	}
}

func TestSystemOpsLedgerFailurePreventsMutation(t *testing.T) {
	control, _ := newTestOperatorControl(t)
	var upstreamCalls atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer core.Close()
	app := systemOpsTestApp(control, &Deps{OperatorCredentialValidator: func(context.Context, string) string {
		response, err := http.Get(core.URL)
		if err != nil {
			return "validation_failure"
		}
		response.Body.Close()
		return "success"
	}})
	binding := validOperatorBinding()
	binding.OperationClass = "credential_validation"
	binding.Scope = OperatorScope{RequestID: "kis"}
	challengeID := issueHTTPChallenge(t, app, binding, "alice")

	blockedRoot := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blockedRoot, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	control.dataRoot = blockedRoot
	response, decoded := operatorJSONRequest(t, app, http.MethodPost,
		"/api/system/ops/credentials/kis/validate",
		operatorActionBody{Scope: binding.Scope, IdempotencyKey: binding.IdempotencyKey, ChallengeID: challengeID}, "root")
	if response.StatusCode != http.StatusServiceUnavailable || upstreamCalls.Load() != 0 {
		t.Fatalf("ledger failure did not fail before mutation: status=%d calls=%d body=%#v", response.StatusCode, upstreamCalls.Load(), decoded)
	}
}

func TestSystemOpsXUserCannotSplitMutationRateOrLedgerPrincipal(t *testing.T) {
	control, _ := newTestOperatorControl(t)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"operation":"start","affected":0,"request_ids":[],"state_authority":"e_ctl"}`)
	}))
	defer core.Close()
	app := systemOpsTestApp(control, &Deps{OperatorCredentialValidator: func(context.Context, string) string {
		response, err := http.Get(core.URL)
		if err != nil {
			return "validation_failure"
		}
		response.Body.Close()
		return "success"
	}})

	for index := 0; index < 11; index++ {
		binding := OperatorBinding{
			OperationClass: "credential_validation",
			Scope:          OperatorScope{RequestID: "kis"},
			IdempotencyKey: fmt.Sprintf("rate-test-%03d", index),
		}
		spoofed := fmt.Sprintf("spoofed-user-%d", index)
		challengeID := issueHTTPChallenge(t, app, binding, spoofed)
		response, decoded := operatorJSONRequest(t, app, http.MethodPost,
			"/api/system/ops/credentials/kis/validate",
			operatorActionBody{Scope: binding.Scope, IdempotencyKey: binding.IdempotencyKey, ChallengeID: challengeID}, spoofed)
		if index < 10 && response.StatusCode != http.StatusOK {
			t.Fatalf("allowed mutation %d failed: status=%d body=%#v", index, response.StatusCode, decoded)
		}
		if index == 10 && response.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("spoofed X-User-Id split the rate bucket: status=%d body=%#v", response.StatusCode, decoded)
		}
		if index == 10 && (response.Header.Get("Retry-After") == "" || decoded["retry_after"] == nil) {
			t.Fatalf("rate response omitted retry_after: headers=%v body=%#v", response.Header, decoded)
		}
	}

	paths, _ := filepath.Glob(filepath.Join(control.dataRoot, "audit", "operator-ledger-*.jsonl"))
	if len(paths) != 1 {
		t.Fatalf("unexpected ledgers: %v", paths)
	}
	file, err := os.Open(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var event OperatorLedgerEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			t.Fatal(err)
		}
		if event.AuthenticatedPrincipal != operatorPrincipal || strings.Contains(string(scanner.Bytes()), "spoofed-user") {
			t.Fatalf("request identity reached operator ledger: %s", scanner.Bytes())
		}
	}
}

func TestSystemOpsManualValidationIsProtectedAndExcludesKiwoom(t *testing.T) {
	control, _ := newTestOperatorControl(t)
	var validations atomic.Int32
	deps := &Deps{OperatorCredentialValidator: func(_ context.Context, _ string) string {
		validations.Add(1)
		return "success"
	}}
	app := systemOpsTestApp(control, deps)

	unauthenticated, err := app.Test(httptest.NewRequest(http.MethodPost, "/api/system/ops/credentials/kis/validate", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthenticated.Body.Close()
	if unauthenticated.StatusCode != http.StatusUnauthorized {
		t.Fatalf("manual validation was not protected: %d", unauthenticated.StatusCode)
	}

	kiwoomResponse, _ := operatorJSONRequest(t, app, http.MethodPost,
		"/api/system/ops/credentials/kiwoom/validate", operatorActionBody{}, "operator-spoof")
	if kiwoomResponse.StatusCode != http.StatusBadRequest || validations.Load() != 0 {
		t.Fatalf("Kiwoom validation was not excluded: status=%d calls=%d", kiwoomResponse.StatusCode, validations.Load())
	}

	binding := OperatorBinding{
		OperationClass: "credential_validation",
		Scope:          OperatorScope{RequestID: "kis"},
		IdempotencyKey: "validate-kis-001",
	}
	challengeID := issueHTTPChallenge(t, app, binding, "alice")
	response, decoded := operatorJSONRequest(t, app, http.MethodPost,
		"/api/system/ops/credentials/kis/validate",
		operatorActionBody{IdempotencyKey: binding.IdempotencyKey, ChallengeID: challengeID}, "bob")
	if response.StatusCode != http.StatusOK || validations.Load() != 1 || decoded["result_class"] != "success" {
		t.Fatalf("safe manual validation failed: status=%d calls=%d body=%#v", response.StatusCode, validations.Load(), decoded)
	}
}
