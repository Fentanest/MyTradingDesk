package handlers

// Track 12 standardizes HTTP non-2xx responses at the gateway boundary. The
// only bypass is an explicitly marked broker-origin body whose byte-for-byte
// pass-through is itself a contract; path-wide exemptions were rejected
// because they would also hide local validation and authorization failures.

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"

	"github.com/gofiber/fiber/v2"
)

const preserveBrokerErrorLocal = "track12.preserve-broker-error"

type httpErrorEnvelope struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details"`
}

func errorCodeForStatus(status int) string {
	switch status {
	case fiber.StatusBadRequest:
		return "invalid_request"
	case fiber.StatusUnauthorized:
		return "unauthorized"
	case fiber.StatusForbidden:
		return "forbidden"
	case fiber.StatusNotFound:
		return "not_found"
	case fiber.StatusMethodNotAllowed:
		return "method_not_allowed"
	case fiber.StatusConflict:
		return "conflict"
	case fiber.StatusUnprocessableEntity:
		return "validation_error"
	case fiber.StatusTooManyRequests:
		return "rate_limited"
	case fiber.StatusInternalServerError:
		return "internal_error"
	case fiber.StatusBadGateway:
		return "upstream_error"
	case fiber.StatusServiceUnavailable:
		return "service_unavailable"
	case fiber.StatusGatewayTimeout:
		return "upstream_timeout"
	default:
		return "http_error"
	}
}

func errorMessage(details any, status int) string {
	if message, ok := details.(string); ok && strings.TrimSpace(message) != "" {
		return strings.TrimSpace(message)
	}
	if payload, ok := details.(map[string]any); ok {
		for _, key := range []string{"message", "detail", "error"} {
			if message, ok := payload[key].(string); ok && strings.TrimSpace(message) != "" {
				return strings.TrimSpace(message)
			}
		}
	}
	if status == fiber.StatusUnprocessableEntity {
		return "request validation failed"
	}
	if message := http.StatusText(status); message != "" {
		return message
	}
	return "HTTP error"
}

func writeErrorEnvelope(c *fiber.Ctx, status int, message string, details any) error {
	if strings.TrimSpace(message) == "" {
		message = errorMessage(details, status)
	}
	return c.Status(status).JSON(httpErrorEnvelope{
		Code:    errorCodeForStatus(status),
		Message: message,
		Details: details,
	})
}

func preserveBrokerError(c *fiber.Ctx) {
	c.Locals(preserveBrokerErrorLocal, true)
}

func normalizeErrorBody(status int, body []byte) ([]byte, error) {
	var details any
	if len(body) > 0 {
		if err := json.Unmarshal(body, &details); err != nil {
			details = strings.TrimSpace(string(body))
		}
	}
	if payload, ok := details.(map[string]any); ok {
		_, hasDetails := payload["details"]
		if code, codeOK := payload["code"].(string); codeOK && strings.TrimSpace(code) != "" {
			if message, messageOK := payload["message"].(string); messageOK && strings.TrimSpace(message) != "" && hasDetails {
				return body, nil
			}
		}
	}
	return json.Marshal(httpErrorEnvelope{
		Code:    errorCodeForStatus(status),
		Message: errorMessage(details, status),
		Details: details,
	})
}

var (
	hangulText     = regexp.MustCompile(`[가-힣]`)
	httpStatusText = regexp.MustCompile(`\(?\s*HTTP\s*\d{3}\s*\)?`)
)

// publicErrorLabels are the short screen labels for a status whose server text
// is English or internal (SW-INT2 SW-TXT). The original text stays in the log.
var publicErrorLabels = map[int]string{
	fiber.StatusBadRequest:          "요청 확인 필요",
	fiber.StatusUnauthorized:        "인증 필요",
	fiber.StatusForbidden:           "권한 없음",
	fiber.StatusNotFound:            "찾을 수 없음",
	fiber.StatusMethodNotAllowed:    "지원하지 않는 요청",
	fiber.StatusConflict:            "상태 충돌",
	fiber.StatusGone:                "지원 종료",
	fiber.StatusUnprocessableEntity: "입력 확인 필요",
	fiber.StatusTooManyRequests:     "요청 한도 초과",
	fiber.StatusInternalServerError: "처리 실패",
	fiber.StatusBadGateway:          "조회 실패",
	fiber.StatusServiceUnavailable:  "사용 불가",
	fiber.StatusGatewayTimeout:      "응답 지연",
}

// rawErrorForm matches raw transport/runtime error text (Go, Rust, Node,
// browser). Only it, an address/key=value tail, or text with no Korean is
// replaced; names inside a Korean fact (also lowercase names) stay.
var rawErrorForm = regexp.MustCompile(`(?i)(dial tcp|connection (?:refused|reset)|i/o timeout|timed out|timeout (?:exceeded|awaiting)|\bECONN[A-Z]+|\bENOTFOUND\b|Failed to fetch|NetworkError|socket hang up|context deadline exceeded|broken pipe|no such host|Unexpected end of JSON|status code \d{3}|error sending request|error decoding response|invalid character '|cannot unmarshal|x509: |certificate signed by unknown authority)`)

// rawErrorToken is case-sensitive: EOF in capitals is an I/O error, not a word.
var rawErrorToken = regexp.MustCompile(`\bEOF\b`)

var koreanLeadSplit = regexp.MustCompile(`\s*(?:[:：(]|\s[—-]\s)`)

var rawTailAddress = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://|\b(?:localhost|[a-z0-9][\w.-]*):\d{4,5}\b|(?:^|\s)[a-z_]+=\S`)

func isRawError(text string) bool {
	return rawErrorForm.MatchString(text) || rawErrorToken.MatchString(text)
}

// koreanOnlyText returns a showable Korean message; a 「한글: 원문 오류」 keeps
// only its Korean lead. Empty means nothing showable.
func koreanOnlyText(text string) string {
	if !hangulText.MatchString(text) {
		return ""
	}
	if colon := strings.IndexAny(text, ":："); colon >= 0 {
		lead := strings.TrimSpace(text[:colon])
		tail := text[colon+1:]
		if hangulText.MatchString(lead) && !isRawError(lead) && !hangulText.MatchString(tail) &&
			(isRawError(tail) || rawTailAddress.MatchString(tail)) {
			return lead
		}
	}
	if !isRawError(text) {
		return text
	}
	lead := strings.TrimSpace(koreanLeadSplit.Split(text, 2)[0])
	if hangulText.MatchString(lead) && !isRawError(lead) {
		return lead
	}
	return ""
}

// publicErrorMessage keeps a Korean message without HTTP status fragments and
// replaces English/internal text with the status label.
func publicErrorMessage(status int, message string) string {
	cleaned := strings.TrimSpace(httpStatusText.ReplaceAllString(message, ""))
	if korean := koreanOnlyText(cleaned); korean != "" {
		return korean
	}
	if label, ok := publicErrorLabels[status]; ok {
		return label
	}
	return "요청 실패"
}

// publicErrorBody rewrites the envelope message for the screen.
func publicErrorBody(c *fiber.Ctx, status int, body []byte) []byte {
	var envelope map[string]any
	if json.Unmarshal(body, &envelope) != nil {
		return body
	}
	// Order mutation envelopes (error_code) keep their message: the desk
	// classifies send/no-send from it and shows only its Korean hint lines.
	if _, ok := envelope["error_code"]; ok {
		return body
	}
	if details, ok := envelope["details"].(map[string]any); ok {
		if _, ok := details["error_code"]; ok {
			return body
		}
	}
	message, _ := envelope["message"].(string)
	public := publicErrorMessage(status, message)
	if public == message {
		return body
	}
	log.Printf("http %d %s %s: %s", status, c.Method(), c.Path(), message)
	envelope["message"] = public
	rewritten, err := json.Marshal(envelope)
	if err != nil {
		return body
	}
	return rewritten
}

func StandardizeHTTPErrors(c *fiber.Ctx) error {
	if err := c.Next(); err != nil {
		status := fiber.StatusInternalServerError
		message := err.Error()
		var fiberError *fiber.Error
		if errors.As(err, &fiberError) {
			status = fiberError.Code
			message = fiberError.Message
		}
		if public := publicErrorMessage(status, message); public != message {
			log.Printf("http %d %s %s: %s", status, c.Method(), c.Path(), message)
			message = public
		}
		return writeErrorEnvelope(c, status, message, nil)
	}

	status := c.Response().StatusCode()
	if status < 400 || c.Locals(preserveBrokerErrorLocal) == true {
		return nil
	}
	body, err := normalizeErrorBody(status, c.Response().Body())
	if err != nil {
		return writeErrorEnvelope(c, fiber.StatusInternalServerError, "처리 실패", nil)
	}
	body = publicErrorBody(c, status, body)
	c.Response().Header.Del(fiber.HeaderContentLength)
	c.Response().Header.SetContentType(fiber.MIMEApplicationJSONCharsetUTF8)
	c.Response().SetBodyRaw(body)
	return nil
}
