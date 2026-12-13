package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	chartCacheSettingsPath = "/settings/chart-cache"
	chartCacheViewsPath    = "/markets/chart-cache/views/"
	chartCacheCorePath     = "/api/history-cache/"
	chartCacheOperation    = "chart_cache_settings_update"
	chartCacheScope        = "settings:chart-cache"
)

var (
	chartViewID      = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,48}$`)
	chartViewSymbol  = regexp.MustCompile(`^[A-Z0-9.\-]{1,20}$`)
	chartCacheClient = &http.Client{
		Timeout: time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
)

type chartCachePolicy struct {
	ReleasePolicy string `json:"release_policy"`
	IdleTTLSec    *int   `json:"idle_ttl_sec"`
}

func (p chartCachePolicy) valid() bool {
	switch p.ReleasePolicy {
	case "close_only", "on_hide":
		return p.IdleTTLSec == nil
	case "idle_ttl":
		return p.IdleTTLSec != nil && (*p.IdleTTLSec == 300 || *p.IdleTTLSec == 900 || *p.IdleTTLSec == 1800)
	default:
		return false
	}
}

func loadChartCachePolicy(path string) (chartCachePolicy, error) {
	var policy chartCachePolicy
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return chartCachePolicy{ReleasePolicy: "close_only"}, nil
	}
	if err == nil {
		err = decodeStrictJSON(body, &policy)
		if err == nil && !policy.valid() {
			err = errors.New("invalid saved chart cache policy")
		}
	}
	return policy, err
}

func saveChartCachePolicy(path string, policy chartCachePolicy) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".chart-cache-policy-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(policy)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func RegisterChartCache(api fiber.Router, d *Deps) {
	requireSession := func(c *fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		session, err := d.WebSessions.Validate(c, c.Method(), "")
		if session == nil {
			return err
		}
		c.Locals("chart-cache-session", session)
		return c.Next()
	}
	path := filepath.Join(d.DataRoot, "settings", "chart-cache-policy.json")
	api.Get(chartCacheSettingsPath, requireSession, getChartCacheSettings(d, path))
	api.Patch(chartCacheSettingsPath, requireSession, d.Operator.RequireOperator, patchChartCacheSettings(d, path))
	for _, operation := range []string{"attach", "renew", "detach"} {
		api.Post(chartCacheViewsPath+operation, requireSession, chartCacheView(d, operation))
	}
	d.WebSessions.SetOnSessionEnd(func(owner string) { releaseChartCacheSession(d, owner) })
}

func getChartCacheSettings(d *Deps, path string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		policy, err := loadChartCachePolicy(path)
		if err != nil {
			return errJSON(c, fiber.StatusServiceUnavailable, "chart cache settings unavailable")
		}
		var status json.RawMessage
		unavailable := false
		if d.RustEngine != "" {
			code, body, err := chartCacheCore(c.UserContext(), d, http.MethodGet, "status", nil)
			if err != nil || code != http.StatusOK {
				unavailable = true
			} else {
				status = body
			}
		}
		return c.JSON(fiber.Map{
			"release_policy": policy.ReleasePolicy, "idle_ttl_sec": policy.IdleTTLSec,
			"disconnect_reclaim_sec": 180, "heartbeat_interval_sec": 30,
			"status": status, "status_unavailable": unavailable,
		})
	}
}

func patchChartCacheSettings(d *Deps, path string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		var body struct {
			chartCachePolicy
			IdempotencyKey string `json:"idempotency_key"`
			ChallengeID    string `json:"challenge_id"`
		}
		if err := decodeStrictJSON(c.Body(), &body); err != nil || !body.chartCachePolicy.valid() {
			return errJSON(c, fiber.StatusBadRequest, "invalid chart cache policy")
		}
		binding := OperatorBinding{
			OperationClass: chartCacheOperation, Scope: OperatorScope{RequestID: chartCacheScope},
			IdempotencyKey: body.IdempotencyKey,
		}
		if _, err := binding.normalized(); err != nil {
			return errJSON(c, fiber.StatusBadRequest, "invalid chart cache operation")
		}
		requestID, replay, authorized := authorizeOperatorOperation(c, d, binding, body.ChallengeID)
		if !authorized {
			if c.Response().StatusCode() == fiber.StatusConflict {
				c.Status(fiber.StatusForbidden)
			}
			return nil
		}
		if replay != nil {
			return writeOperatorReplay(c, replay)
		}
		saveErr := saveChartCachePolicy(path, body.chartCachePolicy)
		result := "success"
		if saveErr != nil {
			result = "storage_failure"
		}
		if err := d.Operator.RecordLedgerResult(operatorPrincipalFrom(c), binding, body.ChallengeID, requestID, result); err != nil {
			return operatorErrorWithRequest(c, fiber.StatusServiceUnavailable, "ledger_result_failed", "storage", "chart cache result could not be durably recorded", true, requestID)
		}
		if saveErr != nil {
			return operatorErrorWithRequest(c, fiber.StatusServiceUnavailable, "chart_cache_save_failed", "storage", "chart cache settings could not be saved", true, requestID)
		}
		return c.JSON(fiber.Map{
			"release_policy": body.ReleasePolicy, "idle_ttl_sec": body.IdleTTLSec,
			"request_id": requestID, "deduplicated": false,
		})
	}
}

func validChartViewKey(key chartCacheKey) bool {
	var krIndex, usIndex bool
	switch key.Symbol {
	case "0001", "1001", "2001":
		krIndex = true
	case "SPI@SPX", "NAS@IXIC", "DJI@DJI", "USI@SOXX":
		usIndex = true
	}
	minute := strings.HasSuffix(key.Timeframe, "m")
	all := key.Market == "us" && (key.Session == "all" || key.Session == "all_with_daytime") && minute && !usIndex
	switch key.Timeframe {
	case "1m", "3m", "5m", "10m", "15m", "30m", "60m", "120m", "240m", "D", "W", "M", "Y":
	default:
		n, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimSuffix(key.Timeframe, "m"), "+"), 10, 32)
		if !all || err != nil || n < 1 || n > 240 {
			return false
		}
	}
	switch key.Market {
	case "kr":
		if key.Axis != key.Session || (key.Axis != "J" && key.Axis != "NX" && key.Axis != "UN") {
			return false
		}
		if krIndex {
			return key.Axis == "J" && key.Adjusted
		}
		return !usIndex && domesticShortCode.MatchString(key.Symbol) && (!minute || !key.Adjusted)
	case "us":
		switch key.Session {
		case "daytime", "premarket", "regular", "after":
		default:
			if !all {
				return false
			}
		}
		if usIndex {
			axis, _, _ := strings.Cut(key.Symbol, "@")
			return key.Adjusted && key.Axis == axis && !(key.Symbol == "USI@SOXX" && key.Timeframe == "Y")
		}
		return !krIndex && (key.Axis == "NAS" || key.Axis == "NYS" || key.Axis == "AMS") &&
			chartViewSymbol.MatchString(key.Symbol) && (!minute || !key.Adjusted)
	default:
		return false
	}
}

func chartCacheView(d *Deps, operation string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		var body struct {
			ViewID     string  `json:"view_id"`
			Generation *uint64 `json:"generation"`
			Keys       *[]struct {
				chartCacheKey
				Adjusted *bool `json:"adjusted"`
			} `json:"keys"`
		}
		if err := decodeStrictJSON(c.Body(), &body); err != nil || !chartViewID.MatchString(body.ViewID) ||
			body.Generation == nil || (operation == "attach") != (body.Keys != nil) {
			return errJSON(c, fiber.StatusBadRequest, "invalid chart cache view")
		}
		wire := map[string]any{"generation": *body.Generation}
		if body.Keys != nil {
			if len(*body.Keys) > 8 {
				return errJSON(c, fiber.StatusBadRequest, "too many chart cache coordinates")
			}
			keys := make([]chartCacheKey, 0, len(*body.Keys))
			for _, input := range *body.Keys {
				if input.Adjusted == nil {
					return errJSON(c, fiber.StatusBadRequest, "invalid chart cache coordinate")
				}
				key := input.chartCacheKey
				key.Adjusted = *input.Adjusted
				if !validChartViewKey(key) {
					return errJSON(c, fiber.StatusBadRequest, "invalid chart cache coordinate")
				}
				keys = append(keys, key)
			}
			wire["keys"] = keys
		}
		session := c.Locals("chart-cache-session").(*WebSession)
		owner := minuteOwner(d.WebSessions, session)
		if owner == "" {
			return errJSON(c, fiber.StatusServiceUnavailable, "chart cache session unavailable")
		}
		select {
		case <-session.Done:
			return webSessionError(c, fiber.StatusUnauthorized, "session_required")
		default:
		}
		wire["owner"] = "view:" + owner + ":" + body.ViewID
		code, result, err := chartCacheCore(c.UserContext(), d, http.MethodPost, "owners/"+operation, wire)
		select {
		case <-session.Done:
			if operation == "attach" {
				go releaseChartCacheSession(d, owner)
			}
			return webSessionError(c, fiber.StatusUnauthorized, "session_required")
		default:
		}
		if err != nil || (code != http.StatusOK && (code < http.StatusBadRequest || code >= http.StatusInternalServerError)) {
			return errJSON(c, fiber.StatusServiceUnavailable, "chart cache protection unavailable")
		}
		if code != http.StatusOK {
			return errJSON(c, code, "chart cache protection rejected")
		}
		c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
		return c.Send(result)
	}
}

func releaseChartCacheSession(d *Deps, owner string) {
	if d.RustEngine != "" {
		code, _, err := chartCacheCore(context.Background(), d, http.MethodPost, "owners/detach",
			map[string]string{"session_prefix": "view:" + owner + ":"})
		if err != nil || code != http.StatusOK {
			log.Print("chart cache session protection release failed")
		}
	}
}

func chartCacheCore(ctx context.Context, d *Deps, method, endpoint string, payload any) (int, json.RawMessage, error) {
	if d.RustEngine == "" {
		return 0, nil, errors.New("chart cache core unavailable")
	}
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(d.RustEngine, "/")+chartCacheCorePath+endpoint, body)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := chartCacheClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil, nil
	}
	const maxBody = 256 << 10
	result, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	result = bytes.TrimSpace(result)
	if err != nil || len(result) == 0 || len(result) > maxBody || result[0] != '{' || !json.Valid(result) {
		return 0, nil, errors.New("invalid chart cache core response")
	}
	return resp.StatusCode, result, nil
}
