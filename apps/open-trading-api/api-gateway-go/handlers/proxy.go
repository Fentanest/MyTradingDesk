package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"io"
	"net/http"
	"net/textproto"
	"path"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/proxy"
)

var httpClientFactory = func(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}

// proxyToRust forwards the current request to the Rust core-engine.
func proxyToRust(c *fiber.Ctx, d *Deps, method, path string) error {
	err := forward(c, d.RustEngine, method, path, "")
	if err == nil && strings.HasPrefix(path, "/api/ls/") && c.Response().StatusCode() == fiber.StatusBadGateway {
		preserveBrokerError(c)
	}
	return err
}

func forwardJSONWithAuthMutate(
	c *fiber.Ctx,
	base string,
	d *Deps,
	path string,
	mutate func(map[string]any),
) error {
	statusCode, respBody, contentType, err := callJSONWithAuthMutate(c, base, d, path, mutate)
	if err != nil {
		return mutateErrJSON(c, err)
	}
	if contentType != "" {
		c.Set(fiber.HeaderContentType, contentType)
	}
	return c.Status(statusCode).Send(respBody)
}

func callJSONWithAuthMutate(
	c *fiber.Ctx,
	base string,
	d *Deps,
	path string,
	mutate func(map[string]any),
) (int, []byte, string, error) {
	if base == "" {
		return 0, nil, "", fiber.NewError(fiber.StatusBadGateway, "upstream not configured")
	}

	payload := map[string]any{}
	if len(c.Body()) > 0 {
		if err := json.Unmarshal(c.Body(), &payload); err != nil {
			return 0, nil, "", fiber.NewError(fiber.StatusBadRequest, "invalid json body")
		}
	}

	userID := user(c)
	requestMode, explicitMode := requestedTradeMode(c)
	tradeMode := requestMode
	if !explicitMode {
		tradeMode = d.Auth.ActiveMode(userID, requestMode)
	}
	token, err := d.Auth.Token(executionKISContext(c), userID, tradeMode)
	if err != nil {
		code, hint := "auth_failed", "증권사 인증을 확인해 주세요."
		cfg := d.Auth.Config()
		if cfg == nil {
			code, hint = "config_missing", "한국투자증권 연결 설정을 확인해 주세요."
		} else if _, _, credentialErr := cfg.CredsFor(tradeMode); credentialErr != nil {
			code, hint = "missing_credentials", "한국투자증권 앱키·시크릿 설정을 확인해 주세요."
		}
		return 0, nil, "", &mutationPreflightFailure{status: fiber.StatusUnauthorized, code: code, message: err.Error(), hint: hint}
	}

	payload["mode"] = tradeMode
	payload["access_token"] = token
	payload["execution_provider"] = executionProvider(c, d)
	payload["execution_profile"] = executionProfile(c, d)
	if mutate != nil {
		mutate(payload)
	}
	// Public requests never supply proof. Only the authenticated internal
	// receiver creates this Local; append after mutation/audit snapshots.
	delete(payload, orderInputRPCField)
	proof, hasProof := c.Locals(orderInputRoundtripKey{}).(orderInputRoundtrip)
	if hasProof && orderInputProofPath(path) {
		payload[orderInputRPCField] = proof
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, "", fiber.NewError(fiber.StatusInternalServerError, err.Error())
	}

	url := strings.TrimRight(base, "/") + path
	if q := c.Request().URI().QueryString(); len(q) > 0 {
		url += "?" + string(q)
	}
	req, err := http.NewRequestWithContext(c.Context(), c.Method(), url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, "", fiber.NewError(fiber.StatusBadGateway, err.Error())
	}
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	// The core resolves the owner account and original-order venue by user.
	if u := c.Get("X-User-Id"); u != "" {
		req.Header.Set("X-User-Id", u)
	}

	if hasProof && orderInputProofPath(path) {
		bounds, ok := c.Locals(orderInputKey{}).(trustedInputBounds)
		if !ok {
			return 0, nil, "", orderguard.InputUnavailable()
		}
		if err := checkOrderInputBounds(bounds, clockNow(d)); err != nil {
			return 0, nil, "", err
		}
		if persist := orderguard.SubmissionEvidence(c.UserContext()); persist != nil {
			if err := persist(); err != nil {
				return 0, nil, "", err
			}
		}
		orderguard.MarkSubmissionDispatched(c.UserContext())
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, "", fiber.NewError(fiber.StatusBadGateway, err.Error())
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, "", fiber.NewError(fiber.StatusBadGateway, err.Error())
	}
	if ct := resp.Header.Get(fiber.HeaderContentType); ct != "" {
		return resp.StatusCode, respBody, ct, nil
	}
	return resp.StatusCode, respBody, "", nil
}

func orderInputProofPath(path string) bool {
	return path == "/api/orders/proxy" || path == "/api/orders/execute" || path == "/api/orders/cancel"
}

// The signed receiver admits the operation; the physical sender re-checks only
// the deadline that belongs to its reason. A missing or malformed bound blocks
// before any broker RPC is entered.
func checkOrderInputBounds(bounds trustedInputBounds, now time.Time) error {
	switch bounds.Reason {
	case orderguard.DecisionInput:
		return bounds.checkDecision(now)
	case orderguard.DependentStopCancel:
		if bounds.InputEnd <= 0 {
			return orderguard.InputUnavailable()
		}
		window := orderguard.ExecutionWindow{InputValidUntilUTC: bounds.InputEnd, InputValidityReason: orderguard.DependentStopCancel}
		return window.CheckInput(now)
	case orderguard.StopRestore:
		if bounds.SessionEnd <= 0 {
			return orderguard.SessionUnavailable()
		}
		window := orderguard.ExecutionWindow{StartUTC: 1, EndUTC: bounds.SessionEnd}
		return window.Check(now)
	case "orphan_cancel":
		return nil
	default:
		return orderguard.InputUnavailable()
	}
}

func proxyPayloadString(payload map[string]any, key string) string {
	for k, v := range payload {
		if strings.EqualFold(k, key) {
			return strings.TrimSpace(asString(v))
		}
	}
	return ""
}

func proxyPostTR(d *Deps, apiURL string, trID TRID) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if rejectDisabledLiveOrder(c, liveOrderDryRun(c, false)) {
			return nil
		}
		traceID := ensureMutationTraceID(c)
		preparedPayload, realTRID, paperTRID, err := prepareOrderProxyPayload(c.Body(), apiURL, mode(c), trID)
		if err != nil {
			return errJSON(c, fiber.StatusBadRequest, err.Error())
		}
		if strings.HasPrefix(apiURL, "/uapi/domestic-stock/") {
			raw, _ := json.Marshal(preparedPayload)
			cl, err := orderguard.Classify("kis", "POST", apiURL, realTRID, raw)
			if err == nil {
				err = orderguard.DefaultPolicy().Check(clockNow(d), cl.Market, cl.Operation)
			}
			if err != nil {
				return n18Error(c, err)
			}
			if cl.Operation != orderguard.Cancel {
				pdno := proxyPayloadString(preparedPayload, "PDNO")
				if pdno == "" {
					return mutateErrJSON(c, fiber.NewError(fiber.StatusUnprocessableEntity, "국내 주식 주문 요청에 종목코드(PDNO)가 필요합니다"))
				}
				if err := rejectUnsupportedDomesticOrderProduct(d, pdno); err != nil {
					return mutateErrJSON(c, err)
				}
			}
		} else if strings.HasPrefix(apiURL, "/uapi/overseas-stock/") {
			// orderguard.Classify only knows the domestic KIS paths, so plain
			// cancels are recognised here (reservation cancel, or
			// RVSE_CNCL_DVSN_CD "02" on every key spelling); all else is checked.
			maps := overseasStockOrderPayloadMaps(preparedPayload)
			plainCancel := strings.HasSuffix(apiURL, "/order-resv-ccnl") ||
				(strings.HasSuffix(apiURL, "order-rvsecncl") && isExplicitOverseasPlainCancel(maps...))
			if !plainCancel {
				if err := rejectOverseasFOSymbols(d, maps...); err != nil {
					return mutateErrJSON(c, err)
				}
			}
		}
		requestPayload := map[string]any{}
		for key, value := range preparedPayload {
			requestPayload[key] = value
		}
		requestPayload["mode"] = mode(c)
		requestPayload["api_url"] = apiURL
		requestPayload["tr_id_real"] = realTRID
		requestPayload["tr_id_paper"] = paperTRID
		dryRun := false
		if raw, ok := preparedPayload["dry_run"]; ok {
			dryRun = auditBool(raw)
		}
		requestSnapshot := mutationAuditRequestSnapshot(requestPayload)
		if !dryRun {
			if err := requireLiveOrderConfirmation(c); err != nil {
				return err
			}
		}
		if dryRun {
			statusCode, respBody, contentType, err := buildMutationDryRunResponse(
				c,
				d,
				requestSnapshot,
				"generated order proxy",
			)
			if err != nil {
				errorStatus := fiber.StatusBadGateway
				var fiberErr *fiber.Error
				if errors.As(err, &fiberErr) {
					errorStatus = fiberErr.Code
				}
				recordWriteAudit(d, writeAuditEvent{
					TraceID:    traceID,
					Category:   "order",
					Operation:  strings.ReplaceAll(strings.Trim(path.Base(apiURL), "/"), "-", "_"),
					UserID:     user(c),
					Mode:       mode(c),
					Route:      c.Path(),
					Outcome:    "error",
					StatusCode: errorStatus,
					Message:    err.Error(),
					Request:    requestSnapshot,
				})
				return mutateErrJSON(c, err)
			}
			recordWriteAudit(d, writeAuditEvent{
				TraceID:    traceID,
				Category:   "order",
				Operation:  strings.ReplaceAll(strings.Trim(path.Base(apiURL), "/"), "-", "_"),
				UserID:     user(c),
				Mode:       mode(c),
				Route:      c.Path(),
				Outcome:    "success",
				StatusCode: statusCode,
				Request:    requestSnapshot,
				Response:   mutationAuditResponseSnapshot(statusCode, respBody),
			})
			if contentType != "" {
				c.Set(fiber.HeaderContentType, contentType)
			}
			return c.Status(statusCode).Send(respBody)
		}
		opID, regErr := d.preRegisterProxyOrder(c, apiURL, realTRID, preparedPayload, traceID)
		if regErr != nil {
			return reconcileBlockedResponse(c, regErr)
		}
		outboundPayload := map[string]any{}
		statusCode, respBody, contentType, err := callJSONWithAuthMutate(c, d.RustEngine, d, "/api/orders/proxy", func(payload map[string]any) {
			preservedMode := payload["mode"]
			preservedAccessToken := payload["access_token"]
			for key := range payload {
				delete(payload, key)
			}
			for key, value := range preparedPayload {
				payload[key] = value
			}
			payload["mode"] = preservedMode
			payload["access_token"] = preservedAccessToken
			payload["api_url"] = apiURL
			payload["tr_id_real"] = realTRID
			payload["tr_id_paper"] = paperTRID
			delete(payload, "dry_run")
			for key, value := range payload {
				outboundPayload[key] = value
			}
		})
		operation := strings.ReplaceAll(strings.Trim(path.Base(apiURL), "/"), "-", "_")
		if err != nil {
			d.recordReconcileTransportFailure(opID)
			errorStatus := fiber.StatusBadGateway
			var fiberErr *fiber.Error
			if errors.As(err, &fiberErr) {
				errorStatus = fiberErr.Code
			}
			recordWriteAudit(d, writeAuditEvent{
				TraceID:    traceID,
				Category:   "order",
				Operation:  operation,
				UserID:     user(c),
				Mode:       mode(c),
				Route:      c.Path(),
				Outcome:    "error",
				StatusCode: errorStatus,
				Message:    err.Error(),
				Request:    requestSnapshot,
			})
			var denial *orderguard.Denial
			if errors.As(err, &denial) {
				return n18Error(c, denial)
			}
			return mutateErrJSON(c, err)
		}
		d.recordReconcileHttpOutcome(opID, "kis", apiURL, realTRID, statusCode, respBody)
		respBody = normalizeMutationPayloadBytes(respBody, statusCode, traceID)
		outcome := "success"
		if !mutationCallSucceeded(statusCode, respBody) {
			outcome = "error"
		}
		recordWriteAudit(d, writeAuditEvent{
			TraceID:    traceID,
			Category:   "order",
			Operation:  operation,
			UserID:     user(c),
			Mode:       mode(c),
			Route:      c.Path(),
			Outcome:    outcome,
			StatusCode: statusCode,
			Request:    requestSnapshot,
			Response:   mutationAuditResponseSnapshot(statusCode, respBody),
		})
		if contentType != "" {
			c.Set(fiber.HeaderContentType, contentType)
		}
		return c.Status(statusCode).Send(respBody)
	}
}

func forward(c *fiber.Ctx, base, method, path, hint string) error {
	return forwardWithTimeout(c, base, method, path, hint, 0)
}

func forwardWithTimeout(c *fiber.Ctx, base, method, path, hint string, timeout time.Duration) error {
	return forwardWithTimeoutAndRetries(c, base, method, path, hint, timeout, 1, 0)
}

func forwardWithTimeoutAndRetries(
	c *fiber.Ctx,
	base, method, path, hint string,
	timeout time.Duration,
	attempts int,
	retryDelay time.Duration,
) error {
	if base == "" {
		return errJSON(c, fiber.StatusBadGateway, "upstream not configured")
	}
	base = strings.TrimRight(base, "/")
	url := base + path
	if q := c.Request().URI().QueryString(); len(q) > 0 {
		url += "?" + string(q)
	}

	if timeout > 0 {
		return forwardWithHTTPClientRetries(c, url, method, hint, timeout, attempts, retryDelay)
	}

	// Override method on the outgoing request.
	// The gateway session is never a downstream service credential.
	c.Request().Header.DelCookie(WebSessionCookie)
	c.Request().Header.DelCookie(WebSessionLANCookie)
	c.Request().Header.SetMethod(method)
	var err error
	err = proxy.Do(c, url)
	c.Response().Header.DelCookie(WebSessionCookie)
	c.Response().Header.DelCookie(WebSessionLANCookie)
	if err != nil {
		if hint != "" {
			return errJSON(c, fiber.StatusBadGateway, hint)
		}
		return errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	// Strip upstream "Server" header to avoid leakage.
	c.Response().Header.Del(fiber.HeaderServer)
	return nil
}

func forwardWithHTTPClientRetries(
	c *fiber.Ctx,
	url, method, hint string,
	timeout time.Duration,
	attempts int,
	retryDelay time.Duration,
) error {
	if attempts < 1 {
		attempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		statusCode, headers, body, retryable, err := doForwardWithHTTPClient(c, url, method, timeout)
		if err == nil {
			for key := range c.GetRespHeaders() {
				c.Response().Header.Del(key)
			}
			for key, values := range headers {
				for _, value := range values {
					if strings.EqualFold(key, fiber.HeaderSetCookie) {
						name, _, _ := strings.Cut(value, "=")
						if isWebSessionCookieName(name) {
							continue
						}
						c.Response().Header.Add(key, value)
						continue
					}
					c.Append(key, value)
				}
			}
			c.Response().Header.Del(fiber.HeaderServer)
			c.Status(statusCode)
			return c.Send(body)
		}

		lastErr = err
		if !retryable || attempt == attempts {
			break
		}
		if retryDelay > 0 {
			timer := time.NewTimer(retryDelay)
			select {
			case <-timer.C:
			case <-c.Context().Done():
				timer.Stop()
				attempt = attempts
			}
		}
	}

	if hint != "" {
		return errJSON(c, fiber.StatusBadGateway, hint)
	}
	return errJSON(c, fiber.StatusBadGateway, lastErr.Error())
}

func doForwardWithHTTPClient(
	c *fiber.Ctx,
	url, method string,
	timeout time.Duration,
) (int, http.Header, []byte, bool, error) {
	// net/http can finish sending the request body asynchronously.
	req, err := http.NewRequestWithContext(c.Context(), method, url, bytes.NewReader(bytes.Clone(c.Body())))
	if err != nil {
		return 0, nil, nil, false, err
	}

	for key, values := range c.GetReqHeaders() {
		canonicalKey := textproto.CanonicalMIMEHeaderKey(key)
		switch canonicalKey {
		case fiber.HeaderHost, fiber.HeaderContentLength:
			continue
		case fiber.HeaderCookie:
			var cookies []string
			for _, value := range values {
				for _, part := range strings.Split(value, ";") {
					name, _, _ := strings.Cut(strings.TrimSpace(part), "=")
					if !isWebSessionCookieName(name) && strings.TrimSpace(part) != "" {
						cookies = append(cookies, strings.TrimSpace(part))
					}
				}
			}
			if len(cookies) > 0 {
				req.Header.Set(fiber.HeaderCookie, strings.Join(cookies, "; "))
			}
		default:
			for _, value := range values {
				req.Header.Add(strings.Clone(canonicalKey), strings.Clone(value))
			}
		}
	}

	client := httpClientFactory(timeout)
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, true, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, false, err
	}
	return resp.StatusCode, resp.Header.Clone(), body, false, nil
}
