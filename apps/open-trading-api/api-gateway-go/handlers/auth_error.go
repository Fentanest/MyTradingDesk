package handlers

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/brokerauth"
)

var kisAuthUpstreamStatus = regexp.MustCompile(`^token request failed: status=(\d{3})(\s|$)`)

func authErrJSON(c *fiber.Ctx, status int, err error) error {
	payload := authErrorResponse("kis", err)
	payload["trace_id"] = ensureMutationTraceID(c)
	return c.Status(status).JSON(payload)
}

func authErrorResponse(broker string, err error) fiber.Map {
	name := "증권사"
	switch broker {
	case "kis":
		name = "한국투자증권"
	case "kiwoom":
		name = "키움증권"
	case "toss":
		name = "토스증권"
	case "ls":
		name = "LS증권"
	}

	detail := ""
	if err != nil {
		detail = strings.ToLower(err.Error())
	}
	var rejected *brokerauth.HTTPError
	var unreachable *brokerauth.TransportError
	var upstreamStatus int
	if errors.As(err, &rejected) {
		upstreamStatus = rejected.UpstreamStatusError.StatusCode
	} else if broker == "kis" {
		if match := kisAuthUpstreamStatus.FindStringSubmatch(detail); len(match) > 0 {
			upstreamStatus, _ = strconv.Atoi(match[1])
		}
	}

	code, hint, retryable := "auth_failed", " 인증에 실패했습니다. 연결 설정을 확인해 주세요.", false
	switch {
	case upstreamStatus != 0:
		code = "upstream_rejected"
		switch upstreamStatus {
		case http.StatusTooManyRequests:
			hint, retryable = " 토큰 발급 요청 한도 초과. 잠시 후 다시 시도해 주세요.", true
		case http.StatusUnauthorized, http.StatusForbidden:
			hint = " 앱키·시크릿·권한을 확인해 주세요."
		default:
			hint = " 토큰 발급 거부. 앱키 설정을 확인해 주세요."
		}
	case errors.As(err, &unreachable), broker == "kis" && strings.HasPrefix(detail, "token request:"):
		code, hint, retryable = "upstream_unreachable", " 토큰 발급 연결을 확인해 주세요.", true
	case strings.HasPrefix(detail, "config not loaded"),
		strings.HasPrefix(detail, "ls coordinator url is required"),
		strings.HasPrefix(detail, "ls central egress is unavailable"):
		code, hint = "config_missing", " 연결 설정을 확인해 주세요."
	case strings.HasPrefix(detail, "appkey/appsecret missing"),
		strings.HasPrefix(detail, "kiwoom app credentials missing"),
		strings.HasPrefix(detail, "toss app credentials missing"),
		strings.HasPrefix(detail, "ls account missing"),
		strings.HasPrefix(detail, "ls coordinator auth secret is unavailable"):
		code, hint = "missing_credentials", " 앱키·시크릿 설정을 확인해 주세요."
	}

	message := name + hint
	payload := fiber.Map{
		"status":     "error",
		"message":    message,
		"error_code": code,
		"hint":       message,
		"retryable":  retryable,
	}
	if upstreamStatus != 0 {
		payload["upstream_status"] = strconv.Itoa(upstreamStatus)
	}
	return payload
}
