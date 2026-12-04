package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/brokerauth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func TestAuthErrorResponseUsesBrokerAndSanitizedClassification(t *testing.T) {
	const private = "access_token=private-fixture appsecret=private-fixture"
	for _, broker := range []struct {
		id, name, missing string
	}{
		{"kis", "한국투자증권", "appkey/appsecret missing"},
		{"kiwoom", "키움증권", "kiwoom app credentials missing"},
		{"toss", "토스증권", "toss app credentials missing"},
		{"ls", "LS증권", "ls account missing"},
	} {
		t.Run(broker.id, func(t *testing.T) {
			for _, tc := range []struct {
				err       error
				code      string
				status    string
				retryable bool
			}{
				{errors.New("config not loaded: " + private), "config_missing", "", false},
				{errors.New(broker.missing + ": " + private), "missing_credentials", "", false},
				{brokerauth.NewHTTPError("auth rejected", 429, []byte(`{"code":"THROTTLED","access_token":"private-fixture"}`)), "upstream_rejected", "429", true},
				{brokerauth.NewHTTPError("auth rejected", 401, nil), "upstream_rejected", "401", false},
				{brokerauth.NewTransportError("token request", errors.New(private)), "upstream_unreachable", "", true},
				{errors.New("unexpected response: " + private), "auth_failed", "", false},
			} {
				got := authErrorResponse(broker.id, tc.err)
				upstream, _ := got["upstream_status"].(string)
				if got["error_code"] != tc.code || upstream != tc.status || got["retryable"] != tc.retryable {
					t.Fatalf("classification = %+v, want %s/%s/%v", got, tc.code, tc.status, tc.retryable)
				}
				for _, field := range []string{"message", "hint"} {
					value, _ := got[field].(string)
					if !strings.Contains(value, broker.name) || strings.Contains(value, "private-fixture") ||
						strings.Contains(value, "access_token") || strings.Contains(value, "appsecret") {
						t.Fatalf("%s is not a sanitized %s message", field, broker.id)
					}
				}
			}
		})
	}
}

func TestKISAuthErrJSONRetainsLegacyHTTPStatusAndTrace(t *testing.T) {
	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error {
		return authErrJSON(c, http.StatusUnauthorized, errors.New("token request failed: status=429 body=access_token-private-fixture"))
	})
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got fiber.Map
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	trace, _ := got["trace_id"].(string)
	if resp.StatusCode != http.StatusUnauthorized || got["upstream_status"] != "429" ||
		got["retryable"] != true || got["error_code"] != "upstream_rejected" || trace == "" ||
		strings.Contains(got["message"].(string), "private-fixture") {
		t.Fatalf("unexpected legacy auth projection: HTTP %d %+v", resp.StatusCode, got)
	}
}

func TestBrokerHTTPErrorsKeepOnlyStatusAndSafeCode(t *testing.T) {
	const private = `"access_token":"private-fixture","appsecret":"private-fixture","secretkey":"private-fixture","client_secret":"private-fixture","CANO":"private-fixture","accountNo":"private-fixture"`
	for _, broker := range []string{"kiwoom", "toss", "ls"} {
		t.Run(broker, func(t *testing.T) {
			var tokenStatus atomic.Int64
			tokenStatus.Store(http.StatusTooManyRequests)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					status := int(tokenStatus.Load())
					w.WriteHeader(status)
					if status == http.StatusOK {
						fmt.Fprint(w, `{"return_code":0,"access_token":"fixture-auth","expires_in":3600}`)
					} else {
						fmt.Fprint(w, `{"return_code":1700,`+private+`}`)
					}
					return
				}
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"error":{"code":"NO_ACCESS"},`+private+`}`)
			}))
			defer server.Close()
			ctx := context.Background()
			assertError := func(err error, status int, code string) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("status=%d code=%s", status, code)) {
					t.Fatalf("HTTP status/code lost: %v", err)
				}
				for _, field := range []string{"private-fixture", "access_token", "appsecret", "secretkey", "client_secret", "CANO", "accountNo", "body="} {
					if strings.Contains(err.Error(), field) {
						t.Fatalf("HTTP error included private field %s", field)
					}
				}
			}
			switch broker {
			case "kiwoom":
				client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture-app", KiwoomProdSec: "fixture-sec", KiwoomProdURL: server.URL})
				assertError(client.Reconnect(ctx, "prod"), 429, "1700")
				tokenStatus.Store(http.StatusOK)
				_, _, err := client.Call(ctx, "prod", "/api/dostk/mrkcond", "ka10001", nil)
				assertError(err, 403, "NO_ACCESS")
			case "toss":
				client := toss.NewClient(&config.Config{TossProdAppKey: "fixture-app", TossProdSecretKey: "fixture-sec", TossProdURL: server.URL})
				assertError(client.Reconnect(ctx, "prod"), 429, "1700")
				tokenStatus.Store(http.StatusOK)
				_, _, err := client.Call(ctx, "prod", http.MethodGet, "/api/v1/holdings", nil, false)
				assertError(err, 403, "NO_ACCESS")
			case "ls":
				keyFile := filepath.Join(t.TempDir(), "ls-fixture")
				if err := os.WriteFile(keyFile, []byte(strings.Repeat("k", 64)), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("LS_COORDINATOR_URL", server.URL)
				t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", keyFile)
				client := ls.NewClient(&config.Config{})
				_, _, err := client.CallWithContinuationSingleAttempt(ctx, "prod", "/stock/chart", "t8451", nil, "")
				assertError(err, 403, "NO_ACCESS")
			}
		})
	}
}

func TestBrokerDiskTokensSurviveRestartAndRejectChangedCredentials(t *testing.T) {
	for _, broker := range []string{"kiwoom", "toss"} {
		t.Run(broker, func(t *testing.T) {
			dir := t.TempDir()
			cachePath := filepath.Join(dir, broker+"-prod.json")
			var issues atomic.Int64
			var sentToken atomic.Value
			kiwoomExpiry := time.Now().UTC().Truncate(time.Second).Add(90 * time.Minute)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					n := issues.Add(1)
					if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
						t.Error("obsolete cache was present at replacement issuance")
					}
					if n == 4 {
						w.WriteHeader(http.StatusForbidden)
						fmt.Fprint(w, `{"code":"DENIED"}`)
						return
					}
					if broker == "kiwoom" {
						fmt.Fprintf(w, `{"return_code":0,"token":"fixture-%d","expires_dt":%q}`, n,
							kiwoomExpiry.In(time.FixedZone("KST", 9*3600)).Format("20060102150405"))
					} else {
						fmt.Fprintf(w, `{"access_token":"fixture-%d","expires_in":3600}`, n)
					}
					return
				}
				sentToken.Store(r.Header.Get("Authorization"))
				fmt.Fprint(w, `{"return_code":0,"result":[]}`)
			}))
			defer server.Close()
			ctx := context.Background()
			newClient := func(secret string) (func() error, func() error) {
				if broker == "kiwoom" {
					client := kiwoom.NewClientWithTokenCache(&config.Config{KiwoomProdApp: "fixture-app", KiwoomProdSec: secret, KiwoomProdURL: server.URL}, dir)
					return func() error {
						_, _, err := client.Call(ctx, "prod", "/api/dostk/mrkcond", "ka10001", nil)
						return err
					}, func() error { return client.Reconnect(ctx, "prod") }
				}
				client := toss.NewClientWithTokenCache(&config.Config{TossProdAppKey: "fixture-app", TossProdSecretKey: secret, TossProdURL: server.URL}, dir)
				return func() error {
					_, _, err := client.Call(ctx, "prod", http.MethodGet, "/api/v1/holdings", nil, false)
					return err
				}, func() error { return client.Reconnect(ctx, "prod") }
			}
			checkRead := func(read func() error, generation int64) {
				t.Helper()
				if err := read(); err != nil {
					t.Fatal(err)
				}
				if issues.Load() != generation || sentToken.Load() != fmt.Sprintf("Bearer fixture-%d", generation) {
					t.Fatalf("read did not use token generation %d; issues=%d", generation, issues.Load())
				}
			}
			read, _ := newClient("fixture-first-secret")
			checkRead(read, 1)
			info, err := os.Stat(cachePath)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("private cache file missing or misconfigured: %v", err)
			}
			if broker == "kiwoom" {
				raw, err := os.ReadFile(cachePath)
				if err != nil {
					t.Fatal(err)
				}
				var expiration struct {
					Time time.Time `json:"expires_at"`
				}
				if err := json.Unmarshal(raw, &expiration); err != nil || !expiration.Time.Equal(kiwoomExpiry) {
					t.Fatal("Kiwoom cache did not use the broker's KST expiry")
				}
			}
			read, _ = newClient("fixture-first-secret")
			checkRead(read, 1)
			read, reconnect := newClient("fixture-changed-secret")
			checkRead(read, 2)
			if err := reconnect(); err != nil {
				t.Fatal(err)
			}
			checkRead(read, 3)
			if err := reconnect(); err == nil {
				t.Fatal("rejected reconnect was accepted")
			}
			if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
				t.Fatal("rejected reconnect left the superseded token on disk")
			}
			read, _ = newClient("fixture-changed-secret")
			checkRead(read, 5)
		})
	}
}
