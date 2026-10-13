package handlers

import (
	"context"
	"strings"

	"github.com/gofiber/fiber/v2"
	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
)

func executionKISContext(c *fiber.Ctx) context.Context {
	return authpkg.WithKISOrigin(c.Context(), "execution")
}

func manualKISContext(c *fiber.Ctx) context.Context {
	return manualKISOperationContext(c.Context())
}

func manualKISOperationContext(ctx context.Context) context.Context {
	return authpkg.WithKISOrigin(ctx, "manual")
}

// marketDataKISContext is not a general quote origin.  The KIS client admits it
// only for the exact 0403/0433/0416/0440 investor tuples approved by the user;
// every other path/TR/method still fails before token/network use.
func marketDataKISContext(ctx context.Context) context.Context {
	return authpkg.WithKISOrigin(ctx, "market_data")
}

// portfolioReadKISContext is limited again by kis.Client's three exact GET
// balance tuples. Reusing broad manual would let an automatic page visit reach
// every generated KIS route, so it is deliberately a distinct origin.
func portfolioReadKISContext(ctx context.Context) context.Context {
	return authpkg.WithKISOrigin(ctx, "portfolio_read")
}

// requestedTradeMode는 RejectLegacyTradeMode를 통과한 요청만 받는다. 거래
// 모드는 prod 하나이며 명시 여부와 무관하게 다른 세션 상태로 대체하지 않는다.
func requestedTradeMode(c *fiber.Ctx) (string, bool) {
	return "prod", true
}

// normalizeTradeMode는 내부 값에도 prod만 승인한다. paper/vps를 prod로
// 바꾸는 호환 동작은 비실전 의도가 실계좌로 향하게 하므로 금지한다.
func normalizeTradeMode(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), "prod") {
		return "prod"
	}
	return ""
}

// RejectLegacyTradeMode rejects the retired broker mock-account selector before
// any handler can obtain a KIS token. Watch-bot dry-run uses execution_profile
// and workspace_kind instead, so it remains a separate contract.
func RejectLegacyTradeMode(c *fiber.Ctx) error {
	for _, candidate := range []string{c.Get("X-Trade-Mode"), c.Query("mode")} {
		if strings.TrimSpace(candidate) != "" && !strings.EqualFold(strings.TrimSpace(candidate), "prod") {
			return errJSON(c, fiber.StatusBadRequest, "broker paper mode is disabled; X-Trade-Mode/mode must be prod")
		}
	}
	return c.Next()
}

func normalizeExecutionProvider(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "kis":
		return "kis"
	case "kiwoom":
		return "kiwoom"
	case "ls":
		return "ls"
	case "toss", "tossinvest":
		return "toss"
	default:
		return ""
	}
}

func normalizeExecutionProfile(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), "paper") || strings.EqualFold(strings.TrimSpace(value), "vps") {
		return "paper"
	}
	return "prod"
}

func executionProvider(c *fiber.Ctx, d *Deps) string {
	raw := c.Query("execution_provider")
	if strings.TrimSpace(raw) == "" {
		raw = c.Get("X-Execution-Broker")
	}
	return normalizeExecutionProvider(raw)
}

// RequireExecutionProvider prevents an account or order request without an
// explicit broker from falling through to KIS. The UI may still initially
// select KIS, but it must send that choice on every execution request.
func RequireExecutionProvider(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if executionProvider(c, d) == "" {
			return errJSON(c, fiber.StatusBadRequest, "execution_provider must explicitly name kis, kiwoom, ls, or toss")
		}
		profile := c.Query("execution_profile")
		if strings.TrimSpace(profile) == "" {
			profile = c.Get("X-Execution-Profile")
		}
		if strings.TrimSpace(profile) != "" && !strings.EqualFold(strings.TrimSpace(profile), "prod") {
			return errJSON(c, fiber.StatusBadRequest, "broker paper accounts are disabled; execution_profile must be prod")
		}
		return c.Next()
	}
}

func executionProfile(c *fiber.Ctx, d *Deps) string {
	raw := c.Query("execution_profile")
	if strings.TrimSpace(raw) == "" {
		raw = c.Get("X-Execution-Profile")
	}
	if strings.TrimSpace(raw) == "" && d != nil && d.Auth != nil {
		if cfg := d.Auth.Config(); cfg != nil {
			raw = cfg.DefaultExecutionProfile()
		}
	}
	if strings.TrimSpace(raw) == "" && mode(c) != "prod" {
		return "paper"
	}
	return normalizeExecutionProfile(raw)
}

func executionTradeMode(c *fiber.Ctx, d *Deps) string {
	if executionProfile(c, d) == "paper" {
		return "vps"
	}
	return "prod"
}

func executionProviderDisplay(provider string) string {
	switch normalizeExecutionProvider(provider) {
	case "kiwoom":
		return "키움증권"
	case "ls":
		return "LS증권"
	case "toss":
		return "토스증권"
	default:
		return "미지정"
	}
}

func executionProfileDisplay(profile string) string {
	if normalizeExecutionProfile(profile) == "paper" {
		return "모의투자계좌"
	}
	return "실전투자계좌"
}

func executionScopeMode(tradeMode, provider, profile string) string {
	return normalizeTradeMode(tradeMode) + "|" + normalizeExecutionProvider(provider) + "|" + normalizeExecutionProfile(profile)
}
