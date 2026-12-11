package handlers

// S0/S2/S3 protected operator HTTP boundary.
//
// The route group is authenticated once by RequireOperator in main. Every
// operation then consumes a scope-bound challenge, charges the fixed-principal
// rate bucket, and fsyncs its intent before any upstream request. Reusing the
// browser X-User-Id, proxying arbitrary validation URLs, and controlling the
// ingestion worker directly were rejected. Credential validation uses only
// fixed read-only probes, and Kiwoom is deliberately unavailable here because
// it is a real-account surface.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

type operatorActionBody struct {
	Scope          OperatorScope `json:"scope"`
	IdempotencyKey string        `json:"idempotency_key"`
	ChallengeID    string        `json:"challenge_id"`
}

type operatorUpstreamError struct {
	Code      string `json:"code"`
	Category  string `json:"category"`
	Message   string `json:"message"`
	Resumable bool   `json:"resumable"`
}

type OperatorCredentialValidator func(ctx context.Context, credentialID string) string

func RegisterSystemOps(g fiber.Router, d *Deps) {
	RegisterN18Supervised(g, d)
	RegisterOrderReconcileAdmin(g, d)
	g.Post("/challenges", issueOperatorChallenge(d))
	g.Post("/credentials/:credential_id/validate", validateCredentialManually(d))
	g.Post("/official-calendar/collect", collectOfficialCalendarManually(d))
}

func collectOfficialCalendarManually(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if d == nil || d.WTSCalendar == nil {
			return operatorError(c, fiber.StatusServiceUnavailable, "calendar_collector_unavailable", "availability", "calendar collector is unavailable", true)
		}
		var body operatorActionBody
		if err := c.BodyParser(&body); err != nil {
			return operatorError(c, fiber.StatusBadRequest, "invalid_collection_request", "validation", "collection request is invalid", false)
		}
		binding := OperatorBinding{
			OperationClass: "official_calendar_collect",
			Scope:          OperatorScope{RequestID: "official-calendar"},
			IdempotencyKey: body.IdempotencyKey,
		}
		requestID, replay, ok := authorizeOperatorOperation(c, d, binding, body.ChallengeID)
		if !ok {
			return nil
		}
		resultClass := "success"
		if replay != nil {
			if replay.Phase != "result" {
				return writeOperatorReplay(c, replay)
			}
			requestID, resultClass = replay.RequestID, replay.ResultClass
		} else {
			ran, err := d.WTSCalendar.collectOnce(time.Now())
			switch {
			case !ran:
				resultClass = "in_progress"
			case err != nil:
				resultClass = "collection_failure"
			default:
				for _, source := range oo(d.WTSCalendar.collectionStatus()["sources"]) {
					if oo(source)["state"] != "verified" {
						resultClass = "partial_failure"
					}
				}
			}
			if err := d.Operator.RecordLedgerResult(operatorPrincipalFrom(c), binding, body.ChallengeID, requestID, resultClass); err != nil {
				return operatorErrorWithRequest(c, fiber.StatusServiceUnavailable, "ledger_result_failed", "storage", "collection result could not be durably recorded", true, requestID)
			}
		}
		return c.JSON(fiber.Map{
			"request_id": requestID, "result_class": resultClass, "deduplicated": replay != nil,
			"official_calendar": d.WTSCalendar.collectionStatus(),
		})
	}
}

func issueOperatorChallenge(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if d == nil || d.Operator == nil {
			return operatorError(c, fiber.StatusServiceUnavailable, "operator_unavailable", "availability", "operator control is unavailable", true)
		}
		var binding OperatorBinding
		if err := c.BodyParser(&binding); err != nil {
			return operatorError(c, fiber.StatusBadRequest, "invalid_challenge_request", "validation", "challenge binding is invalid", false)
		}
		challenge, err := d.Operator.IssueChallenge(operatorPrincipalFrom(c), binding)
		if err != nil {
			return operatorError(c, fiber.StatusBadRequest, "invalid_challenge_request", "validation", "challenge binding is invalid", false)
		}
		return c.Status(fiber.StatusCreated).JSON(challenge)
	}
}

func validateCredentialManually(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		credentialID := strings.ToLower(strings.TrimSpace(c.Params("credential_id")))
		if credentialID == "kiwoom" || credentialID == "kiwoom:prod" {
			return operatorError(c, fiber.StatusBadRequest, "manual_validation_excluded", "safety", "Kiwoom manual validation is excluded", false)
		}
		if !manualCredentialIDAllowed(credentialID) {
			return operatorError(c, fiber.StatusNotFound, "unknown_credential", "validation", "credential is not registered", false)
		}
		var body operatorActionBody
		if err := c.BodyParser(&body); err != nil {
			return operatorError(c, fiber.StatusBadRequest, "invalid_validation_request", "validation", "validation request is invalid", false)
		}
		binding := OperatorBinding{
			OperationClass: "credential_validation",
			Scope:          OperatorScope{RequestID: credentialID},
			IdempotencyKey: body.IdempotencyKey,
		}
		requestID, replay, ok := authorizeOperatorOperation(c, d, binding, body.ChallengeID)
		if !ok {
			return nil
		}
		if replay != nil {
			return writeOperatorReplay(c, replay)
		}

		resultClass := d.validateOperatorCredential(c.Context(), credentialID)
		if err := d.Operator.RecordLedgerResult(operatorPrincipalFrom(c), binding, body.ChallengeID, requestID, resultClass); err != nil {
			return operatorErrorWithRequest(c, fiber.StatusServiceUnavailable, "ledger_result_failed", "storage", "validation result could not be durably recorded", true, requestID)
		}
		status := fiber.StatusOK
		if resultClass != "success" {
			status = fiber.StatusServiceUnavailable
		}
		return c.Status(status).JSON(fiber.Map{
			"credential_id": credentialID, "result_class": resultClass,
			"checked_at": time.Now().UTC().Format(time.RFC3339Nano),
			"request_id": requestID, "deduplicated": false,
		})
	}
}

func authorizeOperatorOperation(
	c *fiber.Ctx,
	d *Deps,
	binding OperatorBinding,
	challengeID string,
) (string, *OperatorIdempotencyReplay, bool) {
	if d == nil || d.Operator == nil {
		_ = operatorError(c, fiber.StatusServiceUnavailable, "operator_unavailable", "availability", "operator control is unavailable", true)
		return "", nil, false
	}
	// Recheck immediately before consuming the challenge. Admission may have
	// preceded logout/expiry; rejection here must leave challenge/ledger intact.
	if _, present, _ := webSessionID(c); present {
		if session, _ := d.Operator.webSessions.Validate(c, c.Method(), c.Get(fiber.HeaderUpgrade)); session == nil {
			return "", nil, false
		}
	}
	principal := operatorPrincipalFrom(c)
	if err := d.Operator.ConsumeChallenge(principal, binding, challengeID); err != nil {
		code := "challenge_invalid"
		if errors.Is(err, errChallengeExpired) {
			code = "challenge_expired"
		} else if errors.Is(err, errChallengeConsumed) {
			code = "challenge_consumed"
		}
		_ = operatorError(c, fiber.StatusConflict, code, "confirmation", "operator challenge was rejected", true)
		return "", nil, false
	}
	if retryAfter, err := d.Operator.AllowOperation(principal, binding.OperationClass); err != nil {
		seconds := int(retryAfter.Round(time.Second) / time.Second)
		if seconds < 1 {
			seconds = 1
		}
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(seconds))
		_ = c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
			"error": operatorUpstreamError{
				Code: "operator_rate_limited", Category: "rate_limit",
				Message: "operator rate limit exceeded", Resumable: true,
			},
			"retry_after": seconds,
		})
		return "", nil, false
	}
	requestID, err := newOperatorRequestID()
	if err != nil {
		_ = operatorError(c, fiber.StatusServiceUnavailable, "request_id_unavailable", "availability", "operator request id could not be created", true)
		return "", nil, false
	}
	replay, err := d.Operator.BeginLedgerIntent(principal, binding, challengeID, requestID)
	if err != nil {
		_ = operatorError(c, fiber.StatusServiceUnavailable, "ledger_intent_failed", "storage", "operation intent could not be durably recorded", true)
		return "", nil, false
	}
	return requestID, replay, true
}

func manualCredentialIDAllowed(credentialID string) bool {
	switch credentialID {
	case "kis", "ls", "toss", "finnhub", "opendart-context", "sec-client-identity", "alpha-vantage", "opendart-tradingagents":
		return true
	default:
		return false
	}
}

func (d *Deps) validateOperatorCredential(ctx context.Context, credentialID string) string {
	if d == nil {
		return "unavailable"
	}
	if d.OperatorCredentialValidator != nil {
		return sanitizeResultClass(d.OperatorCredentialValidator(ctx, credentialID))
	}
	var err error
	switch credentialID {
	case "kis":
		if d.KIS == nil {
			return "unavailable"
		}
		_, err = d.KIS.Call(manualKISOperationContext(ctx), "default", "prod", http.MethodGet,
			"/uapi/domestic-stock/v1/quotations/inquire-price", "FHKST01010100",
			map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_INPUT_ISCD": "005930"}, nil)
	case "ls":
		if d.LS == nil {
			return "unavailable"
		}
		_, _, err = d.LS.Call(ctx, "prod", "", "t1102", map[string]any{"t1102InBlock": map[string]any{"shcode": "005930"}})
	case "toss":
		if d.Toss == nil {
			return "unavailable"
		}
		_, _, err = d.Toss.MarketIndicatorCandles(ctx, "prod", "KR_BOND_10Y", 1, "")
	case "finnhub", "opendart-context", "sec-client-identity":
		err = callOwnerCredentialValidation(ctx, d.ContextService, "/diagnostics/credentials/"+credentialID+"/validate")
	case "alpha-vantage", "opendart-tradingagents":
		err = callOwnerCredentialValidation(ctx, d.TradingAgents, "/api/credentials/"+credentialID+"/validate")
	default:
		return "unavailable"
	}
	if err != nil {
		return "validation_failure"
	}
	return "success"
}

func callOwnerCredentialValidation(ctx context.Context, baseURL, path string) error {
	if strings.TrimSpace(baseURL) == "" {
		return errors.New("owner unavailable")
	}
	timeoutContext, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(timeoutContext, http.MethodPost, strings.TrimRight(baseURL, "/")+path, nil)
	if err != nil {
		return err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64*1024))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("owner validation failed")
	}
	return nil
}

func sanitizeResultClass(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || len(value) > 64 || !operatorSafePart.MatchString(value) {
		return "validation_failure"
	}
	return value
}

func newOperatorRequestID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return "op-" + hex.EncodeToString(value), nil
}

func writeOperatorReplay(c *fiber.Ctx, replay *OperatorIdempotencyReplay) error {
	if replay.Phase != "result" {
		return operatorErrorWithRequest(c, fiber.StatusConflict, "operation_outcome_unknown", "idempotency", "a prior durable intent has no recorded result", true, replay.RequestID)
	}
	status := fiber.StatusOK
	if replay.ResultClass != "success" {
		status = fiber.StatusServiceUnavailable
	}
	return c.Status(status).JSON(fiber.Map{
		"request_id": replay.RequestID, "result_class": replay.ResultClass,
		"deduplicated": true,
	})
}

func operatorError(c *fiber.Ctx, status int, code, category, message string, resumable bool) error {
	return c.Status(status).JSON(fiber.Map{"error": operatorUpstreamError{
		Code: code, Category: category, Message: message, Resumable: resumable,
	}})
}

func operatorErrorWithRequest(c *fiber.Ctx, status int, code, category, message string, resumable bool, requestID string) error {
	return c.Status(status).JSON(fiber.Map{
		"error":      operatorUpstreamError{Code: code, Category: category, Message: message, Resumable: resumable},
		"request_id": requestID,
	})
}
