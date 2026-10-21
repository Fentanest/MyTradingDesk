package handlers

import (
	"regexp"
	"strings"

	"github.com/gofiber/fiber/v2"
)

var authUpstreamStatusPattern = regexp.MustCompile(`status=(\d{3})`)

func authErrJSON(c *fiber.Ctx, status int, err error) error {
	message := ""
	if err != nil {
		message = err.Error()
	}
	traceID := ensureMutationTraceID(c)
	payload := fiber.Map{
		"status":   "error",
		"message":  message,
		"trace_id": traceID,
	}

	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "config not loaded"):
		payload["error_code"] = "config_missing"
		payload["retryable"] = false
		payload["hint"] = "한국투자증권 연결 설정을 확인해 주세요."
	case strings.Contains(lower, "appkey/appsecret missing"):
		payload["error_code"] = "missing_credentials"
		payload["retryable"] = false
		// 모의를 쓰지 않으므로 안내할 자격증명은 실전 하나뿐이다.
		payload["hint"] = "한국투자증권 앱키·시크릿 설정을 확인해 주세요."
	case strings.Contains(lower, "token request failed: status="):
		payload["error_code"] = "upstream_rejected"
		payload["retryable"] = false
		if match := authUpstreamStatusPattern.FindStringSubmatch(message); len(match) == 2 {
			payload["upstream_status"] = match[1]
			switch match[1] {
			case "429":
				payload["retryable"] = true
				payload["hint"] = "한국투자증권 토큰 발급 요청 한도 초과. 잠시 후 다시 시도해 주세요."
			case "401", "403":
				payload["hint"] = "한국투자증권 앱키·시크릿·권한을 확인해 주세요."
			default:
				payload["hint"] = "한국투자증권 토큰 발급 거부. 앱키 설정을 확인해 주세요."
			}
		}
	case strings.Contains(lower, "token request:"):
		payload["error_code"] = "upstream_unreachable"
		payload["retryable"] = true
		payload["hint"] = "KIS 토큰 발급 endpoint 연결 상태를 확인해 주세요."
	default:
		payload["error_code"] = "auth_failed"
		payload["retryable"] = false
	}

	return c.Status(status).JSON(payload)
}
