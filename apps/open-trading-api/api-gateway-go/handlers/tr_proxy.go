package handlers

import (
	"encoding/json"
	"fmt"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

// TRID stores the real/paper transaction ids for a KIS route.
type TRID struct {
	Real  string
	Paper string
}

func (t TRID) ForMode(mode string) string {
	if mode == "prod" {
		if t.Real != "" {
			return t.Real
		}
		return t.Paper
	}
	if t.Paper != "" {
		return t.Paper
	}
	return t.Real
}

// ParamResolver derives a KIS query parameter value from the current request.
type ParamResolver func(*fiber.Ctx, *Deps) (string, error)

func Static(value string) ParamResolver {
	return func(*fiber.Ctx, *Deps) (string, error) {
		return value, nil
	}
}

func PathParam(name string) ParamResolver {
	return func(c *fiber.Ctx, _ *Deps) (string, error) {
		return c.Params(name), nil
	}
}

func QueryParam(name, fallback string) ParamResolver {
	return func(c *fiber.Ctx, _ *Deps) (string, error) {
		return c.Query(name, fallback), nil
	}
}

func AnyQueryParam(fallback string, names ...string) ParamResolver {
	return func(c *fiber.Ctx, _ *Deps) (string, error) {
		if value, ok := firstQueryValue(c, names...); ok {
			return value, nil
		}
		return fallback, nil
	}
}

func RequiredQueryParam(names ...string) ParamResolver {
	return func(c *fiber.Ctx, _ *Deps) (string, error) {
		if value, ok := firstQueryValue(c, names...); ok {
			return value, nil
		}
		return "", fmt.Errorf("missing required query parameter: %s", strings.Join(names, " or "))
	}
}

func ConfiguredAccountParam(names ...string) ParamResolver {
	return func(c *fiber.Ctx, d *Deps) (string, error) {
		if value, ok := firstQueryValue(c, names...); ok {
			return value, nil
		}
		cfg := d.Auth.Config()
		if cfg == nil {
			return "", fmt.Errorf("config not loaded")
		}
		acct, _ := acctNumbers(cfg, mode(c))
		if strings.TrimSpace(acct) == "" {
			return "", fmt.Errorf("account number not configured for mode=%s", mode(c))
		}
		return acct, nil
	}
}

func ConfiguredProductParam(names ...string) ParamResolver {
	return func(c *fiber.Ctx, d *Deps) (string, error) {
		if value, ok := firstQueryValue(c, names...); ok {
			return value, nil
		}
		cfg := d.Auth.Config()
		if cfg == nil {
			return "", fmt.Errorf("config not loaded")
		}
		_, prod := acctNumbers(cfg, mode(c))
		if strings.TrimSpace(prod) == "" {
			return "", fmt.Errorf("account product code not configured for mode=%s", mode(c))
		}
		return prod, nil
	}
}

func firstQueryValue(c *fiber.Ctx, names ...string) (string, bool) {
	for _, name := range names {
		if c.Request().URI().QueryArgs().Has(name) {
			return c.Query(name), true
		}
		if value := strings.TrimSpace(c.Query(name)); value != "" {
			return value, true
		}
	}
	return "", false
}

type TRSpec struct {
	APIURL      string
	TRID        TRID
	Params      map[string]ParamResolver
	Preflight   func(*fiber.Ctx, *Deps) error
	ResolveTRID ParamResolver
	Normalize   func(*fiber.Ctx, string, []byte) (fiber.Map, error)
}

func proxyGetTR(d *Deps, spec *TRSpec) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if spec.Preflight != nil {
			if err := spec.Preflight(c, d); err != nil {
				return errJSON(c, fiber.StatusBadRequest, err.Error())
			}
		}
		trID := spec.TRID.ForMode(mode(c))
		if spec.ResolveTRID != nil {
			var err error
			trID, err = spec.ResolveTRID(c, d)
			if err != nil {
				return errJSON(c, fiber.StatusBadRequest, err.Error())
			}
		}
		if kis.RetiredFinancialTR(trID) {
			return errJSON(c, fiber.StatusGone, "한국투자증권 재무분석 API 서비스 종료 (2026-11-11)")
		}
		params := make(map[string]string, len(spec.Params))
		for key, resolver := range spec.Params {
			value, err := resolver(c, d)
			if err != nil {
				return errJSON(c, fiber.StatusBadRequest, err.Error())
			}
			params[key] = value
		}

		raw, err := d.KIS.Call(
			manualKISContext(c),
			user(c),
			mode(c),
			fiber.MethodGet,
			spec.APIURL,
			trID,
			params,
			nil,
		)
		if err != nil {
			return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
				"status":   "error",
				"tr_id":    trID,
				"message":  err.Error(),
				"kis_body": string(raw),
			})
		}

		if spec.Normalize == nil || c.Query("raw") == "1" {
			c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
			return c.Send(raw)
		}

		out, err := spec.Normalize(c, trID, raw)
		if err != nil {
			return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
				"status":  "error",
				"tr_id":   trID,
				"message": err.Error(),
			})
		}
		return c.JSON(out)
	}
}

// kisOverseasBalancePassthrough keeps the broker's single-page body untouched
// and only marks the account equity as unconfirmed.
func kisOverseasBalancePassthrough(c *fiber.Ctx, d *Deps, params map[string]string) error {
	tradeMode := executionTradeMode(c, d)
	trID := TRID{Real: "TTTS3012R", Paper: "VTTS3012R"}.ForMode(tradeMode)
	raw, err := d.KIS.Call(manualKISContext(c), user(c), tradeMode, fiber.MethodGet,
		"/uapi/overseas-stock/v1/trading/inquire-balance", trID, params, nil)
	observed := time.Now()
	if err != nil {
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{"status": "error", "tr_id": trID, "message": err.Error(), "kis_body": string(raw)})
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) == nil && doc != nil && asString(doc["rt_cd"]) == "0" {
		if summary := asMap(doc["output2"]); summary != nil {
			copied := map[string]any{}
			for key, value := range summary {
				copied[key] = value
			}
			overseasEquityFields(copied, nil, nil, "", observed)
			delete(copied, "cash_basis")
			doc["output2"] = copied
			return c.JSON(doc)
		}
	}
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(raw)
}
