// Package kiwoom owns Kiwoom token and business HTTP boundaries. Phase-3
// records only their sanitized outcome classes. U2 adds bounded read-only retry
// for 1700/1701/1702 and server-global cooldowns; mutating TRs remain terminal
// on the first broker error so rate handling can never duplicate an order.
// N1 treats body-read failures, a missing/malformed return_code, and an
// incomplete continuation header pair as failures rather than empty success.
package kiwoom

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/brokerauth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/kst"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/netdial"
)

type Client struct {
	// N18 final gate is owned here; admission time is never reused after auth/rate waits.
	OrderGuard *orderguard.Gate
	cfg        *config.Config
	http       *http.Client
	tokenMu    sync.Mutex // Serialize cache miss → issue → publish; issuing again revokes the old token.
	cache      brokerauth.TokenCache
	observerMu sync.RWMutex
	observer   func(logicalCredential, operationClass, resultClass string)
	accountMu  sync.Mutex // Serialize the notice-68 account group, including retries/pages.
	rateMu     sync.Mutex
	globalNext time.Time
	groupNext  map[string]time.Time
	// accountIntervalOverride replaces the production notice-68 spacing of one
	// request/second. Zero keeps the default; only tests set it.
	accountIntervalOverride time.Duration
}

// SetAccountInterval overrides the notice-68 domestic-account request spacing.
// Production keeps the default one-request-per-second cadence; tests may pass a
// shorter positive value. A non-positive value restores the default.
func (c *Client) SetAccountInterval(d time.Duration) {
	c.rateMu.Lock()
	c.accountIntervalOverride = d
	c.rateMu.Unlock()
}

// accountInterval is the effective spacing between notice-68 account requests.
func (c *Client) accountInterval() time.Duration {
	c.rateMu.Lock()
	defer c.rateMu.Unlock()
	if c.accountIntervalOverride > 0 {
		return c.accountIntervalOverride
	}
	return time.Second
}

var tokenExpiryZone = kst.Location()

type tokenResponse struct {
	Token       string `json:"token"`
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
	ExpiresDate string `json:"expires_dt"`
	ReturnCode  *int   `json:"return_code"`
}

// Continuation is the official cont-yn/next-key response pair. Account ledgers
// such as kt00015 can span pages; silently returning page one would make cash
// flow adjustment incomplete.
type Continuation struct {
	More    bool
	NextKey string
}

func NewClient(cfg *config.Config) *Client {
	return NewClientWithTokenCache(cfg, "")
}

func NewClientWithTokenCache(cfg *config.Config, cacheDir string) *Client {
	return &Client{
		OrderGuard: orderguard.NewGate(),
		cfg:        cfg, http: &http.Client{Timeout: 20 * time.Second, Transport: netdial.NewTransport()},
		cache: brokerauth.NewTokenCache(cacheDir, "kiwoom-prod.json"), groupNext: make(map[string]time.Time),
	}
}

func (c *Client) SetCredentialObserver(observer func(logicalCredential, operationClass, resultClass string)) {
	c.observerMu.Lock()
	defer c.observerMu.Unlock()
	c.observer = observer
}

func (c *Client) observeCredential(profile, operationClass, resultClass string) {
	c.observerMu.RLock()
	observer := c.observer
	c.observerMu.RUnlock()
	if observer != nil {
		observer("kiwoom:"+normalizeProfile(profile), operationClass, resultClass)
	}
}

func normalizeProfile(profile string) string {
	if strings.EqualFold(strings.TrimSpace(profile), "prod") {
		return "prod"
	}
	return ""
}

func (c *Client) Available(profile string) bool {
	if c == nil || c.cfg == nil {
		return false
	}
	_, _, err := c.cfg.KiwoomCredsFor(normalizeProfile(profile))
	return err == nil
}

// Reconnect forces a brand-new OAuth token for the profile, discarding any cached
// one. Used by the daily pre-open broker reconnect so the trading day starts on a
// fresh token instead of a stale/near-expiry cache.
func (c *Client) Reconnect(ctx context.Context, profile string) error {
	if c == nil || c.cfg == nil {
		return fmt.Errorf("config not loaded")
	}
	p := normalizeProfile(profile)
	if p == "" {
		return fmt.Errorf("kiwoom profile %q is disabled; only prod is accepted", profile)
	}
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if err := c.cache.Reset(); err != nil {
		return err
	}
	_, err := c.tokenLocked(ctx, p)
	return err
}

func (c *Client) token(ctx context.Context, profile string) (string, error) {
	profile = normalizeProfile(profile)
	if profile == "" {
		return "", fmt.Errorf("kiwoom paper profile is disabled; only prod is accepted")
	}
	if c == nil || c.cfg == nil {
		return "", fmt.Errorf("config not loaded")
	}

	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	return c.tokenLocked(ctx, profile)
}

func (c *Client) tokenLocked(ctx context.Context, profile string) (string, error) {
	appKey, appSecret, err := c.cfg.KiwoomCredsFor(profile)
	if err != nil {
		return "", err
	}
	if token, err := c.cache.Load(appKey, appSecret); token != "" || err != nil {
		return token, err
	}
	baseURL := strings.TrimRight(c.cfg.KiwoomBaseURLFor(profile), "/")
	body, _ := json.Marshal(map[string]string{
		"grant_type": "client_credentials",
		"appkey":     appKey,
		"secretkey":  appSecret,
	})
	var resp *http.Response
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/oauth2/token", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json;charset=UTF-8")
		resp, err = c.http.Do(req)
		if err == nil {
			break
		}
		c.observeCredential(profile, "token", "transport_failure")
		if attempt == 1 || ctx.Err() != nil {
			return "", brokerauth.NewTransportError("kiwoom token request", err)
		}
		// No business request has been sent. Recover one transient token
		// transport failure under tokenMu, shared by both markets, without
		// replaying an order or retrying a broker rejection.
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
	}
	defer resp.Body.Close()
	payload, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		c.observeCredential(profile, "token", "read_failure")
		return "", fmt.Errorf("kiwoom token response read failed: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.observeCredential(profile, "token", "http_failure")
		return "", brokerauth.NewHTTPError("kiwoom token request failed", resp.StatusCode, payload)
	}
	var parsed tokenResponse
	if err := json.Unmarshal(payload, &parsed); err != nil {
		c.observeCredential(profile, "token", "decode_failure")
		return "", fmt.Errorf("kiwoom token decode failed: %w", err)
	}
	if parsed.ReturnCode == nil {
		c.observeCredential(profile, "token", "schema_failure")
		return "", fmt.Errorf("kiwoom token response missing return_code")
	}
	if *parsed.ReturnCode != 0 {
		c.observeCredential(profile, "token", "broker_failure")
		return "", fmt.Errorf("kiwoom token api error: return_code=%d", *parsed.ReturnCode)
	}
	tokenValue := strings.TrimSpace(parsed.Token)
	if tokenValue == "" {
		tokenValue = strings.TrimSpace(parsed.AccessToken)
	}
	if tokenValue == "" {
		c.observeCredential(profile, "token", "broker_failure")
		return "", fmt.Errorf("kiwoom token missing in response")
	}
	expiresIn := parsed.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 24 * 60 * 60
	}
	now := time.Now()
	expiresAt := now.Add(time.Duration(expiresIn) * time.Second)
	if parsed.ExpiresDate != "" {
		// au10001 returns an absolute broker-local timestamp.
		expiresAt, err = time.ParseInLocation("20060102150405", parsed.ExpiresDate, tokenExpiryZone)
		if err != nil || !now.Before(expiresAt) {
			c.observeCredential(profile, "token", "schema_failure")
			return "", fmt.Errorf("kiwoom token response has an invalid expires_dt")
		}
	}
	c.observeCredential(profile, "token", "success")
	if err := c.cache.Store(appKey, appSecret, tokenValue, expiresAt); err != nil {
		return "", err
	}
	return tokenValue, nil
}

func (c *Client) Call(
	ctx context.Context,
	profile string,
	resourceURL string,
	apiID string,
	body map[string]any,
) ([]byte, map[string]any, error) {
	var payload []byte
	var parsed map[string]any
	var err error
	tokenRetried := false
	for attempt := 1; attempt <= 3; attempt++ {
		if waitErr := c.waitRateCooldown(ctx, resourceURL, apiID); waitErr != nil {
			return nil, nil, waitErr
		}
		payload, parsed, _, err = c.callOnce(ctx, profile, resourceURL, apiID, body, "")
		if err == nil {
			return payload, parsed, nil
		}
		if n18OrderCandidate(resourceURL, apiID) {
			var outcome *orderguard.ResponseError
			if errors.As(err, &outcome) && outcome.Decision.Outcome == orderguard.ResponseRejected && outcome.Decision.Category == "quota" {
				if code, parseErr := strconv.Atoi(outcome.Decision.Code); parseErr == nil {
					c.registerRateCooldown(resourceURL, apiID, code, attempt)
				}
			}
			if errors.As(err, &outcome) && outcome.Decision.Outcome == orderguard.ResponseRejected && outcome.Decision.Category == "token_invalid" {
				err = c.refreshAfterOrderRejection(ctx, profile, err)
			}
			return payload, parsed, err
		}
		if kiwoomTokenInvalid(parsed) && !tokenRetried {
			// 캐시 토큰이 키움 측에서 이미 만료됐을 수 있어 딱 한 번 재발급한다.
			tokenRetried = true
			continue
		}
		if code := kiwoomRateCode(parsed); code != 0 {
			c.registerRateCooldown(resourceURL, apiID, code, attempt)
			if kiwoomReadRetryAllowed(resourceURL, apiID) && attempt < 3 {
				continue
			}
		}
		return payload, parsed, err
	}
	return payload, parsed, err
}

// CallWithContinuation performs one official Kiwoom continuation page. An
// empty key sends cont-yn=N; a response key sends cont-yn=Y on the next call.
func (c *Client) CallWithContinuation(
	ctx context.Context,
	profile string,
	resourceURL string,
	apiID string,
	body map[string]any,
	continuationKey string,
) ([]byte, map[string]any, Continuation, error) {
	var payload []byte
	var parsed map[string]any
	var continuation Continuation
	var err error
	tokenRetried := false
	for attempt := 1; attempt <= 3; attempt++ {
		if waitErr := c.waitRateCooldown(ctx, resourceURL, apiID); waitErr != nil {
			return nil, nil, Continuation{}, waitErr
		}
		payload, parsed, continuation, err = c.callOnce(ctx, profile, resourceURL, apiID, body, continuationKey)
		if err == nil {
			return payload, parsed, continuation, nil
		}
		if n18OrderCandidate(resourceURL, apiID) {
			var outcome *orderguard.ResponseError
			if errors.As(err, &outcome) && outcome.Decision.Outcome == orderguard.ResponseRejected && outcome.Decision.Category == "quota" {
				if code, parseErr := strconv.Atoi(outcome.Decision.Code); parseErr == nil {
					c.registerRateCooldown(resourceURL, apiID, code, attempt)
				}
			}
			if errors.As(err, &outcome) && outcome.Decision.Outcome == orderguard.ResponseRejected && outcome.Decision.Category == "token_invalid" {
				err = c.refreshAfterOrderRejection(ctx, profile, err)
			}
			return payload, parsed, continuation, err
		}
		if kiwoomTokenInvalid(parsed) && !tokenRetried {
			tokenRetried = true
			continue
		}
		if code := kiwoomRateCode(parsed); code != 0 {
			c.registerRateCooldown(resourceURL, apiID, code, attempt)
			if kiwoomReadRetryAllowed(resourceURL, apiID) && attempt < 3 {
				continue
			}
		}
		return payload, parsed, continuation, err
	}
	return payload, parsed, continuation, err
}

func (c *Client) invalidateTokenIf(profile, token string) error {
	if normalizeProfile(profile) != "prod" {
		return nil
	}
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	return c.cache.InvalidateIf(token)
}

// A confirmed order rejection is terminal. Refresh prepares the next request,
// and its failure is surfaced without replacing the broker's known rejection.
func (c *Client) refreshAfterOrderRejection(ctx context.Context, profile string, rejection error) error {
	if _, err := c.token(ctx, profile); err != nil {
		return fmt.Errorf("%w (토큰 갱신 실패 · 연결 설정을 확인해 주세요)", rejection)
	}
	return rejection
}

func kiwoomTokenInvalid(parsed map[string]any) bool {
	if parsed == nil {
		return false
	}
	code, err := parseKiwoomReturnCode(parsed)
	// Official error list: 8005 Token이 유효하지 않습니다. 8001/2 are app
	// credential failures; 8003 is lookup failure, not the invalid-token code.
	return err == nil && code == 8005
}
func kiwoomRateCode(parsed map[string]any) int {
	if parsed == nil {
		return 0
	}
	code, err := parseKiwoomReturnCode(parsed)
	if err != nil {
		return 0
	}
	switch code {
	case 1700, 1701, 1702:
		return code
	}
	return 0
}

func kiwoomReadRetryAllowed(resourceURL, apiID string) bool {
	tuple := resourceURL + "\x00" + apiID
	switch tuple {
	case "/api/dostk/acnt\x00kt00001",
		"/api/dostk/acnt\x00kt00018",
		"/api/dostk/acnt\x00kt00015",
		"/api/us/acnt\x00ust21070",
		"/api/us/acnt\x00ust21160":
		return true
	default:
		return false
	}
}

func (c *Client) registerRateCooldown(resourceURL, apiID string, code, attempt int) {
	delay := time.Duration(attempt) * 250 * time.Millisecond
	c.rateMu.Lock()
	defer c.rateMu.Unlock()
	until := time.Now().Add(delay)
	switch code {
	case 1701:
		if until.After(c.globalNext) {
			c.globalNext = until
		}
	case 1700:
		key := resourceURL + "\x00" + apiID
		if until.After(c.groupNext[key]) {
			c.groupNext[key] = until
		}
	case 1702:
		// Kiwoom defines 1702 at the API group/category level. The resource
		// path is that shared category; api-id would make the cooldown too narrow.
		key := resourceURL
		if until.After(c.groupNext[key]) {
			c.groupNext[key] = until
		}
	}
}

func (c *Client) waitRateCooldown(ctx context.Context, resourceURL, apiID string) error {
	key := resourceURL + "\x00" + apiID
	for {
		c.rateMu.Lock()
		until := c.globalNext
		if group := c.groupNext[resourceURL]; group.After(until) {
			until = group
		}
		if domesticAccountTR(resourceURL, apiID) {
			if account := c.groupNext["domestic-account"]; account.After(until) {
				until = account
			}
		}
		if backoff := c.groupNext[key]; backoff.After(until) {
			until = backoff
		}
		c.rateMu.Unlock()
		if !until.After(time.Now()) {
			return nil
		}
		timer := time.NewTimer(time.Until(until))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (c *Client) callOnce(
	ctx context.Context,
	profile string,
	resourceURL string,
	apiID string,
	body map[string]any,
	continuationKey string,
) ([]byte, map[string]any, Continuation, error) {
	encodedBody, err := json.Marshal(body)
	if err != nil {
		return nil, nil, Continuation{}, fmt.Errorf("kiwoom request encode failed: %w", err)
	}
	body = nil
	if json.Unmarshal(encodedBody, &body) != nil {
		return nil, nil, Continuation{}, orderguard.Invalid()
	}
	if err := c.n18Gate(ctx, resourceURL, apiID, body); err != nil {
		return nil, nil, Continuation{}, err
	}
	tokenValue, err := c.token(ctx, profile)
	if err != nil {
		return nil, nil, Continuation{}, err
	}
	// Notice 68 (2026-11-12 18:00): these 19 TRs share one request/second.
	// Acquire after token preparation so token waits cannot consume a send slot.
	// Start the next interval after this response, avoiding concurrent/paged bursts
	// and reserving no future slot for a cancelled waiter. Other TRs are unchanged.
	if domesticAccountTR(resourceURL, apiID) {
		c.accountMu.Lock()
		defer c.accountMu.Unlock()
		if err := c.waitRateCooldown(ctx, resourceURL, apiID); err != nil {
			return nil, nil, Continuation{}, err
		}
		defer func() {
			interval := c.accountInterval()
			c.rateMu.Lock()
			next := time.Now().Add(interval)
			if next.After(c.groupNext["domestic-account"]) {
				c.groupNext["domestic-account"] = next
			}
			c.rateMu.Unlock()
		}()
	}
	baseURL := strings.TrimRight(c.cfg.KiwoomBaseURLFor(profile), "/")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+resourceURL, bytes.NewReader(encodedBody))
	if err != nil {
		return nil, nil, Continuation{}, err
	}
	req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	req.Header.Set("authorization", "Bearer "+tokenValue)
	req.Header.Set("api-id", apiID)
	if strings.TrimSpace(continuationKey) == "" {
		req.Header.Set("cont-yn", "N")
		req.Header.Set("next-key", "")
	} else {
		req.Header.Set("cont-yn", "Y")
		req.Header.Set("next-key", continuationKey)
	}
	if err := c.n18Gate(ctx, resourceURL, apiID, body); err != nil {
		return nil, nil, Continuation{}, err
	}
	if n18OrderCandidate(resourceURL, apiID) && (req.URL.RequestURI() != resourceURL || req.Header.Get("api-id") != apiID) {
		return nil, nil, Continuation{}, orderguard.Invalid()
	}
	client := c.http
	if n18OrderCandidate(resourceURL, apiID) {
		copied := *client
		copied.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &copied
	}
	outcome := "unknown"
	status := 0
	recorded := false
	if n18OrderCandidate(resourceURL, apiID) {
		defer func() {
			if !recorded {
				orderguard.ObserveOrderResponse("kiwoom", orderguard.WindowFromContext(ctx), c.OrderGuard.Now(), status, outcome)
			}
		}()
	}
	if n18OrderCandidate(resourceURL, apiID) {
		if persist := orderguard.SubmissionEvidence(ctx); persist != nil {
			if err := persist(); err != nil {
				return nil, nil, Continuation{}, err
			}
			// Persisting the attempt can wait on storage. Take a fresh reading
			// of the same boundary before the actual HTTP call.
			if err := c.n18Gate(ctx, resourceURL, apiID, body); err != nil {
				return nil, nil, Continuation{}, err
			}
		}
		orderguard.MarkSubmissionDispatched(ctx)
	}
	resp, err := client.Do(req)
	if err != nil {
		c.observeCredential(profile, "business", "transport_failure")
		if n18OrderCandidate(resourceURL, apiID) {
			d := orderguard.ClassifyOrderResponse("kiwoom", resourceURL, apiID, 0, nil, false)
			return nil, nil, Continuation{}, d.Err("kiwoom")
		}
		return nil, nil, Continuation{}, err
	}
	status = resp.StatusCode
	defer resp.Body.Close()
	continuation := Continuation{
		More:    strings.EqualFold(strings.TrimSpace(resp.Header.Get("cont-yn")), "Y"),
		NextKey: strings.TrimSpace(resp.Header.Get("next-key")),
	}
	payload, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		if n18OrderCandidate(resourceURL, apiID) {
			d := orderguard.ClassifyOrderResponse("kiwoom", resourceURL, apiID, status, payload, false)
			return payload, nil, continuation, d.Err("kiwoom")
		}
		c.observeCredential(profile, "business", "read_failure")
		return nil, nil, continuation, fmt.Errorf("kiwoom response read failed: %w", readErr)
	}
	if n18OrderCandidate(resourceURL, apiID) {
		decision := orderguard.ClassifyOrderResponse("kiwoom", resourceURL, apiID, status, payload, true)
		var parsed map[string]any
		_ = json.Unmarshal(payload, &parsed)
		outcome = decision.Outcome
		timing := orderguard.ObserveOrderResponse("kiwoom", orderguard.WindowFromContext(ctx), c.OrderGuard.Now(), status, outcome)
		recorded = true
		if parsed != nil {
			parsed["_order_session"] = timing
			parsed["_order_response"] = decision.PublicProjection()
		}
		rejection := decision.Err("kiwoom")
		if decision.Outcome == orderguard.ResponseRejected && decision.Category == "token_invalid" {
			if err := c.invalidateTokenIf(profile, tokenValue); err != nil {
				return payload, parsed, continuation, errors.Join(rejection, err)
			}
		}
		return payload, parsed, continuation, rejection
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.observeCredential(profile, "business", "http_failure")
		return payload, nil, continuation, brokerauth.NewHTTPError("kiwoom request failed", resp.StatusCode, payload)
	}
	var parsed map[string]any
	if err := json.Unmarshal(payload, &parsed); err != nil {
		c.observeCredential(profile, "business", "decode_failure")
		return payload, nil, continuation, fmt.Errorf("kiwoom response decode failed: %w", err)
	}
	returnCode, err := parseKiwoomReturnCode(parsed)
	if err != nil {
		c.observeCredential(profile, "business", "schema_failure")
		return payload, parsed, continuation, err
	}
	if returnCode != 0 {
		outcome = "rejected"
		c.observeCredential(profile, "business", "broker_failure")
		rejection := fmt.Errorf("kiwoom api error: return_code=%d", returnCode)
		if returnCode == 8005 {
			if err := c.invalidateTokenIf(profile, tokenValue); err != nil {
				return payload, nil, continuation, errors.Join(rejection, err)
			}
		}
		return payload, parsed, continuation, rejection
	}
	if continuation.More && continuation.NextKey == "" {
		c.observeCredential(profile, "business", "schema_failure")
		return payload, parsed, continuation, fmt.Errorf("kiwoom continuation says more but next-key is missing")
	}
	outcome = "accepted"

	c.observeCredential(profile, "business", "success")
	return payload, parsed, continuation, nil
}

func parseKiwoomReturnCode(parsed map[string]any) (int, error) {
	value, ok := parsed["return_code"]
	if !ok {
		return 0, fmt.Errorf("kiwoom response schema: return_code is missing")
	}
	raw := strings.TrimSpace(fmt.Sprintf("%v", value))
	raw = strings.TrimSuffix(raw, ".0")
	code, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("kiwoom response schema: invalid return_code")
	}
	return code, nil
}

func n18OrderCandidate(path, tr string) bool {
	// ust31490 is the documented buying-power read on the order resource.
	// Exempt only this exact read tuple; unknown TRs on order paths stay gated.
	if path == "/api/us/ordr" && tr == "ust31490" {
		return false
	}
	return strings.Contains(path, "ordr") || strings.HasPrefix(tr, "kt100") || strings.HasPrefix(tr, "ust200")
}
func (c *Client) n18Gate(ctx context.Context, path, tr string, body map[string]any) error {
	if !n18OrderCandidate(path, tr) {
		return nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return orderguard.Invalid()
	}
	if err := c.OrderGuard.Wire("kiwoom", http.MethodPost, path, tr, raw, orderguard.WindowFromContext(ctx)); err != nil {
		return err
	}
	// The policy window ending at 20:00 does not revive the abolished 62 code.
	if path == "/api/dostk/ordr" && tr != "kt10003" && body["trde_tp"] == "62" && c.OrderGuard.Now().In(kst.Location()).Format("2006-01-02") >= "2026-09-14" {
		return orderguard.Invalid()
	}
	return nil
}

// Exact target list read from notice_68_target_tr_261109115800727LSKE.png.
func domesticAccountTR(path, apiID string) bool {
	if path != "/api/dostk/acnt" {
		return false
	}
	switch apiID {
	case "kt00001", "kt00002", "kt00003", "kt00004", "kt00005", "kt00007", "kt00008", "kt00009", "kt00013", "kt00015", "kt00016", "kt00017", "kt00018", "kt50020", "kt50021", "kt50030", "kt50031", "kt50032", "kt50075":
		return true
	default:
		return false
	}
}
