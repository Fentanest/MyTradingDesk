package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type coordinatorExecuteResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Payload json.RawMessage   `json:"payload"`
	Result  string            `json:"result"`
	Error   string            `json:"error"`
}

type coordinatorConfigError struct{ message string }

type universeCatalogError struct{ err error }

func (e *universeCatalogError) Error() string { return fmt.Sprintf("universe catalog: %v", e.err) }
func (e *universeCatalogError) Unwrap() error { return e.err }

func (e *coordinatorConfigError) Error() string { return e.message }

type coordinatorHTTPError struct {
	Path       string
	StatusCode int
	Body       string
}

func (e *coordinatorHTTPError) Error() string {
	return fmt.Sprintf("LS coordinator %s status=%d", e.Path, e.StatusCode)
}

func coordinatorErrorClass(err error) string {
	if err == nil {
		return ""
	}

	var universeErr *universeCatalogError
	if errors.As(err, &universeErr) {
		return "universe_catalog"
	}
	var configErr *coordinatorConfigError
	if errors.As(err, &configErr) {
		return "configuration"
	}
	var httpErr *coordinatorHTTPError
	if errors.As(err, &httpErr) {
		switch {
		case httpErr.StatusCode == http.StatusUnprocessableEntity:
			return "coordinator_not_ready"
		case httpErr.StatusCode == http.StatusTooManyRequests:
			return "coordinator_throttled"
		case httpErr.StatusCode >= http.StatusInternalServerError:
			return "coordinator_server"
		default:
			return "coordinator_rejected"
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "coordinator_timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "stopped"
	}
	return "coordinator_transport"
}

// retryableCoordinatorError is deliberately narrow for local configuration and
// broad for the central fail-closed boundary. Coordinator not-ready returns
// 422; keep the feed process alive while coordinator readiness recovers.
// Missing URL/secret is structural: retrying it
// would only spin and can be fixed only by a new deployment.
func retryableCoordinatorError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var configErr *coordinatorConfigError
	if errors.As(err, &configErr) {
		return false
	}
	var httpErr *coordinatorHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode == http.StatusUnprocessableEntity ||
			httpErr.StatusCode == http.StatusTooManyRequests ||
			httpErr.StatusCode >= http.StatusInternalServerError
	}
	// Dial/TLS/temporary decode failures are safe to retry: every LS request still
	// goes through the coordinator and no direct credential fallback exists.
	return true
}

func coordinatorBase() string {
	return strings.TrimRight(strings.TrimSpace(os.Getenv("LS_COORDINATOR_URL")), "/")
}

func coordinatorSecret() ([]byte, error) {
	path := strings.TrimSpace(os.Getenv("LS_COORDINATOR_AUTH_SECRET_FILE"))
	if path == "" {
		path = "/run/secrets/ls_coordinator_market_feed"
	}
	secret, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("LS coordinator secret: %w", err)
	}
	secret = bytes.TrimSpace(secret)
	if len(secret) < 32 {
		return nil, fmt.Errorf("LS coordinator secret is invalid")
	}
	return secret, nil
}

func coordinatorPost(ctx context.Context, path string, request any, response any) error {
	base := coordinatorBase()
	if base == "" {
		return &coordinatorConfigError{message: "LS coordinator URL is required; standalone LS feed REST is disabled"}
	}
	secret, err := coordinatorSecret()
	if err != nil {
		return &coordinatorConfigError{message: err.Error()}
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-LS-Signature", hex.EncodeToString(mac.Sum(nil)))
	resp, err := (&http.Client{Timeout: 45 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &coordinatorHTTPError{Path: path, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(payload))}
	}
	return json.Unmarshal(payload, response)
}

func issueCoordinatorWSToken(ctx context.Context, key int) (Token, error) {
	return refreshCoordinatorWSToken(ctx, key, "")
}

func refreshCoordinatorWSToken(ctx context.Context, key int, rejectedToken string) (Token, error) {
	var response struct {
		AccessToken     string      `json:"access_token"`
		ExpiresIn       int         `json:"expires_in"`
		Key             int         `json:"key"`
		SharedWithOrder bool        `json:"shared_with_order"`
		WSKeys          []WSKeyInfo `json:"ws_keys"`
	}
	boot, bootErr := lsSocketBoot()
	if bootErr != nil {
		return Token{}, &coordinatorConfigError{message: "LS socket process boot identity unavailable"}
	}
	request := map[string]any{"caller": "ls-market-feed", "profile": "prod", "ws_session_schema_version": 1, "process_boot_id": boot}
	if rejectedToken != "" {
		request["rejected_token"] = rejectedToken // Secret signed body; never log.
	}
	if key != 0 {
		// The key index is part of the signed body, never a query parameter.
		request["key"] = key
	}
	err := coordinatorPost(ctx, "/v2/ws-token", request, &response)
	if err != nil {
		return Token{}, err
	}
	if response.AccessToken == "" {
		return Token{}, fmt.Errorf("LS coordinator returned no websocket token")
	}
	return Token{
		AccessToken: response.AccessToken, ExpiresIn: response.ExpiresIn,
		Key: key, SharedWithOrder: response.SharedWithOrder || key == 0, WSKeys: response.WSKeys,
	}, nil
}

func executeCoordinatorTR(ctx context.Context, tr, lane, workID, cursor string, continuation bool, body any) (coordinatorExecuteResponse, error) {
	requestID := fmt.Sprintf("ls-market-feed-%d", time.Now().UTC().UnixNano())
	request := map[string]any{
		"request_id": requestID, "caller": "ls-market-feed", "tr": tr,
		"lane": lane, "logical_work_id": workID, "cursor": cursor,
		"profile": "prod", "continuation": continuation, "body": body,
	}
	var response coordinatorExecuteResponse
	err := coordinatorPost(ctx, "/v2/execute", request, &response)
	return response, err
}
