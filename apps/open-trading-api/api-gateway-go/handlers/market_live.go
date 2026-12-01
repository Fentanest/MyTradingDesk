package handlers

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	investorFlowTRID          = "INVESTOR-FLOW-LS-KIS"
	investorTrendEstimateTRID = "HHPTJ04160200"
	investorFlowCacheTTL      = 30 * time.Second
	investorFlowOffHoursTTL   = 10 * time.Minute
	investorFlowCacheStaleTTL = 20 * time.Minute
	investorFlowCallPause     = 350 * time.Millisecond
	// KIS continuation + source-separated WTS disk history (U20).
	investorHistoryLookbackDays = 365 * 5
)

func marketInvestorFlow(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		code := normalizeDomesticStockCode(c.Params("code"))
		if code == "" {
			return errJSON(c, fiber.StatusBadRequest, "stock code required")
		}

		market := strings.ToUpper(strings.TrimSpace(c.Query("market", "J")))
		scope := normalizeInvestorScope(c.Query("scope", "ALL"))
		// Public market data is user/account independent. Sharing this cache also
		// prevents parallel desk users from multiplying the user-approved KIS calls.
		cacheKey := marketCacheKey("investor-flow", market, scope, code)
		cacheTTL := investorFlowCacheTTL
		if !kisInvestorRecordingWindow(time.Now()) {
			cacheTTL = investorFlowOffHoursTTL
		}
		return serveCachedMarket(c, cacheKey, cacheTTL, investorFlowCacheStaleTTL, func() (fiber.Map, string, error) {
			return buildInvestorFlowPayload(d, c, strings.Clone(code), strings.Clone(market), scope)
		})
	}
}

func buildInvestorFlowPayload(d *Deps, c *fiber.Ctx, code, market string, scope string) (fiber.Map, string, error) {
	history, basisDate, historyErr := fetchInvestorTradeHistory(d, c, code, market)
	if historyErr != nil {
		history = []fiber.Map{}
		basisDate = ""
	}
	estimate, estimateErr := fetchInvestorTrendEstimate(d, c, code)
	if estimateErr != nil {
		estimate = fiber.Map{
			"available": false,
			"note":      "장중 가집계 조회 실패",
			"slots":     []fiber.Map{},
			"error":     estimateErr.Error(),
		}
	}
	foreignTrend, foreignTrendErr := fetchKISForeignMemberTrend(d, c, code)
	foreignTrendStatus := "live"
	if foreignTrendErr != nil {
		foreignTrend = []fiber.Map{}
		foreignTrendStatus = "unavailable"
	}
	if basisDate == "" && (foreignTrendStatus == "live" || parseBoolLoose(estimate["available"])) {
		basisDate = investorHistoryQueryDateKST(time.Now()).Format("20060102")
	}
	latestFlows := []fiber.Map{}
	if len(history) > 0 {
		if flows, ok := history[0]["flows"].([]fiber.Map); ok {
			latestFlows = flows
		}
	}
	memberSnapshot, memberSnapshotErr := fetchMemberSnapshotViewLS(d, c, code, market)

	// Short facts only; TR names and procedure explanations stay out of the screen.
	notes := []string{}
	if len(history) > 0 {
		if complete, ok := history[0]["history_complete"].(bool); ok && !complete {
			notes = append(notes, "과거 이력 일부")
		}
		if history[0]["cache_error"] != nil {
			notes = append(notes, "이력 저장 실패")
		}
	}
	if historyErr != nil {
		notes = append(notes, "상세 수급 조회 실패")
	}
	if foreignTrendErr != nil {
		notes = append(notes, "외국계 시간흐름 조회 실패")
	}
	if memberSnapshotErr != nil {
		notes = append(notes, "회원사 조회 실패")
	}

	return fiber.Map{
		"code":                      code,
		"market":                    market,
		"scope":                     scope,
		"scope_label":               investorScopeLabel(scope),
		"basis_date":                basisDate,
		"realtime":                  foreignTrendStatus == "live" || parseBoolLoose(estimate["available"]),
		"flows":                     latestFlows,
		"history":                   history,
		"intraday_estimate":         estimate,
		"foreign_time_trend":        foreignTrend,
		"foreign_time_trend_status": foreignTrendStatus,
		"member_snapshot":           memberSnapshot,
		"note":                      strings.Join(notes, " · "),
	}, investorFlowTRID, nil
}

// fetchInvestorTradeHistory reads KIS net amount/quantity through the existing core route.
// The response is newest-first; the core retains only KIS daily rows, never old LS history.
func fetchInvestorTradeHistory(d *Deps, c *fiber.Ctx, code, market string) ([]fiber.Map, string, error) {
	basis := investorHistoryQueryDateKST(time.Now())
	from := basis.AddDate(0, 0, -investorHistoryLookbackDays).Format("20060102")
	to := basis.Format("20060102")
	base := "/api/ls/investor-flow/" + url.PathEscape(code) +
		"?from=" + from + "&to=" + to +
		"&side=net&exchange=" + lsExchangeForKISMarket(market)

	valuePayload, err := fetchCoreLSPayload(d, c, base+"&unit=value")
	if err != nil {
		return nil, "", err
	}
	volumePayload, err := fetchCoreLSPayload(d, c, base+"&unit=volume")
	if err != nil {
		return nil, "", err
	}

	history := buildInvestorHistoryFromLS(
		asArray(valuePayload["rows"]),
		asArray(volumePayload["rows"]),
	)
	for _, row := range history {
		if complete, ok := valuePayload["history_complete"].(bool); ok {
			row["history_complete"] = complete
		}
		if reason, ok := valuePayload["cache_error"].(string); ok {
			row["cache_error"] = reason
		}
	}
	basisDate := ""
	if len(history) > 0 {
		basisDate = asString(history[0]["date"])
	}
	return history, basisDate, nil
}

func fetchInvestorTrendEstimate(d *Deps, c *fiber.Ctx, code string) (fiber.Map, error) {
	raw, err := callKISInvestorSurface(d, c.Context(), kisInvestorEstimatePath, investorTrendEstimateTRID, map[string]string{
		"MKSC_SHRN_ISCD": code,
	})
	if err != nil {
		return nil, err
	}
	payload := map[string]any{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("KIS 0416 decode: %w", err)
	}
	if err := ensureKISInvestorResult(payload); err != nil {
		return nil, err
	}
	slots := make([]fiber.Map, 0)
	for _, row := range kisOutputRows(payload, "output2") {
		slot := strings.TrimSpace(asString(row["bsop_hour_gb"]))
		if slot == "" {
			continue
		}
		slots = append(slots, fiber.Map{
			"slot":              slot,
			"label":             estimateSlotLabel(slot),
			"foreignNetQty":     parseInt64Optional(row["frgn_fake_ntby_qty"]),
			"institutionNetQty": parseInt64Optional(row["orgn_fake_ntby_qty"]),
			"combinedNetQty":    parseInt64Optional(row["sum_fake_ntby_qty"]),
		})
	}
	sortFiberMaps(slots, func(left, right fiber.Map) bool {
		return parseInt64Loose(left["slot"]) < parseInt64Loose(right["slot"])
	})
	if len(slots) == 0 {
		return nil, fmt.Errorf("KIS 0416 returned empty output2")
	}
	return fiber.Map{
		"available": true,
		"source":    "kis",
		"tr":        investorTrendEstimateTRID,
		"slots":     slots,
	}, nil
}

func estimateSlotLabel(slot string) string {
	switch slot {
	case "1":
		return "1차 (09:30/10:00)"
	case "2":
		return "2차 (11:20)"
	case "3":
		return "3차 (13:20)"
	case "4":
		return "4차 (14:30)"
	default:
		return fmt.Sprintf("%s차", slot)
	}
}

func ensureKISResult(payload map[string]any) error {
	if payload == nil {
		return fmt.Errorf("empty KIS response")
	}
	if rtCode := asString(payload["rt_cd"]); rtCode != "" && rtCode != "0" {
		message := asString(payload["msg1"])
		if message == "" {
			message = "KIS request failed"
		}
		if msgCode := asString(payload["msg_cd"]); msgCode != "" {
			return fmt.Errorf("%s (msg_cd=%s, rt_cd=%s)", message, msgCode, rtCode)
		}
		return fmt.Errorf("%s (rt_cd=%s)", message, rtCode)
	}
	return nil
}
