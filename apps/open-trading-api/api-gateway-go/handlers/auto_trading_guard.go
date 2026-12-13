package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

// maxWatchBotStocksPerJob mirrors the Rust single source of truth
// (MAX_WATCH_BOT_STOCKS_PER_JOB, user decision 4).
const maxWatchBotStocksPerJob = 50

// guardWatchBotStocks rejects too many stocks and non-stock order products
// (ELW, bond, futures/options) for every stock of a job payload or stored job.
func guardWatchBotStocks(d *Deps, stocks []map[string]any) error {
	// Same normalization as the Rust engine: trim + upper-case, empty skipped.
	unique := map[string]struct{}{}
	for _, stock := range stocks {
		code, _ := stock["code"].(string)
		if code = strings.ToUpper(strings.TrimSpace(code)); code != "" {
			unique[code] = struct{}{}
		}
	}
	if len(unique) > maxWatchBotStocksPerJob {
		return fiber.NewError(fiber.StatusBadRequest, fmt.Sprintf(
			"작업당 최대 %d종목까지 넣을 수 있습니다. 현재 %d종목이라 저장·시작할 수 없습니다.",
			maxWatchBotStocksPerJob, len(unique)))
	}
	for _, stock := range stocks {
		code, _ := stock["code"].(string)
		exchange, _ := stock["exchange"].(string)
		if err := rejectUnsupportedOrderProduct(d, watchBotStockMarket(code, exchange), code); err != nil {
			return err
		}
	}
	return nil
}

func watchBotStockMarket(code, exchange string) string {
	switch strings.ToLower(strings.TrimSpace(exchange)) {
	case "kospi", "kosdaq", "konex":
		return "kr"
	case "nasdaq", "nyse", "amex", "nas", "nys", "ams":
		return "us"
	}
	code = strings.TrimSpace(code)
	if len(code) == 6 && code[0] >= '0' && code[0] <= '9' {
		return "kr"
	}
	return "us"
}

func stocksFromAny(raw any) []map[string]any {
	list, _ := raw.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if row, ok := item.(map[string]any); ok {
			out = append(out, row)
		}
	}
	return out
}

// guardAutoTradingActivation applies the stock/product guard to the stocks in
// a job upsert body, or to the stored job's stocks for start/run-now.
// It returns the HTTP status and message to send, or 0 when allowed.
func guardAutoTradingActivation(c *fiber.Ctx, d *Deps, upstreamPath string, payload map[string]any, workspaceKind string) (int, string) {
	var stocks []map[string]any
	switch {
	case strings.HasSuffix(upstreamPath, "/jobs"):
		stocks = stocksFromAny(payload["stocks"])
	case strings.HasSuffix(upstreamPath, "/start") || strings.HasSuffix(upstreamPath, "/run-now"):
		stored, err := fetchStoredJobStocks(c, d, upstreamPath, payload, workspaceKind)
		if err != nil {
			return fiber.StatusBadGateway, "저장된 작업의 종목을 확인하지 못해 시작을 차단했습니다: " + err.Error()
		}
		stocks = stored
	default:
		return 0, ""
	}
	if err := guardWatchBotStocks(d, stocks); err != nil {
		var fe *fiber.Error
		if errors.As(err, &fe) {
			return fe.Code, fe.Message
		}
		return fiber.StatusUnprocessableEntity, err.Error()
	}
	return 0, ""
}

func fetchStoredJobStocks(c *fiber.Ctx, d *Deps, upstreamPath string, payload map[string]any, workspaceKind string) ([]map[string]any, error) {
	if d.RustEngine == "" {
		return nil, errors.New("rust engine not configured")
	}
	jobPath := strings.TrimSuffix(strings.TrimSuffix(upstreamPath, "/start"), "/run-now")
	query := url.Values{}
	query.Set("user_id", fmt.Sprint(payload["user_id"]))
	query.Set("mode", fmt.Sprint(payload["mode"]))
	if kind, _ := payload["workspace_kind"].(string); kind != "" {
		query.Set("workspace_kind", kind)
	} else if workspaceKind != "" {
		query.Set("workspace_kind", workspaceKind)
	}
	target := strings.TrimRight(d.RustEngine, "/") + jobPath + "?" + query.Encode()
	req, err := http.NewRequestWithContext(c.Context(), http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpClientFactory(15 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Data    struct {
			Config struct {
				Stocks []map[string]any `json:"stocks"`
			} `json:"config"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound || strings.Contains(parsed.Message, "찾을 수 없") {
		// Unknown job: let the engine produce its own not-found answer.
		return nil, nil
	}
	if resp.StatusCode >= 400 || parsed.Status != "success" {
		return nil, fmt.Errorf("엔진 응답 오류(%d) %s", resp.StatusCode, parsed.Message)
	}
	return parsed.Data.Config.Stocks, nil
}
