package handlers

// SPLIT-P3A transport only: core owns the cache. Four fixed, read-only KIS
// chart tuples share the existing ingestion pacing/PROD collection allowance
// and token-issuance flock. No caller-supplied TR, path, credential or retry.
import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
)

const historyIndexDailyPath = "/uapi/domestic-stock/v1/quotations/inquire-daily-indexchartprice"
const historyIndexMinutePath = "/uapi/domestic-stock/v1/quotations/inquire-time-indexchartprice"
const historyPageDeadlineHeader = "X-MTD-History-Page-Deadline-Ms"

var historyPageExpired = errors.New("history_page_expired")

var historyIndexMinuteIntervals = map[string]string{
	"1m":  "60",
	"5m":  "300",
	"10m": "600",
	"60m": "3600",
}

// Core consumes the code, not the display message rewritten by the public
// error middleware. Keep the exact page binding even when no broker send ran.
func historyPageExpiry(c *fiber.Ctx, deadline string) error {
	c.Set(historyPageDeadlineHeader, deadline)
	return c.Status(fiber.StatusRequestTimeout).JSON(httpErrorEnvelope{
		Code: historyPageExpired.Error(), Message: "조회 시간 종료", Details: nil,
	})
}

func privateHistoryCacheKIS(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		entry, controlErr := internalMinute(c)
		if controlErr != nil {
			return errJSON(c, 408, "minute request ended")
		}
		var callContext context.Context
		if entry != nil {
			callContext = kis.WithHistorySendGate(entry.ctx, entry.wire.RequestID, entry.send)
		} else {
			callContext = c.Context()
		}
		// fasthttp's request context does not end on peer disconnect. Bound
		// queue/token/transport work to the exact page lifetime supplied by Core.
		pageDeadline := c.Request().Header.PeekAll(historyPageDeadlineHeader)
		if len(pageDeadline) != 0 {
			now := time.Now()
			if len(pageDeadline) != 1 {
				return errJSON(c, 400, "invalid history page deadline")
			}
			value := string(pageDeadline[0])
			ms, err := strconv.ParseInt(value, 10, 64)
			if err != nil || ms <= 0 || strconv.FormatInt(ms, 10) != value || ms > now.Add(18*time.Second).UnixMilli() {
				return errJSON(c, 400, "invalid history page deadline")
			}
			// A valid budget with <=250ms left is exhausted, not malformed.
			var cancel context.CancelFunc
			callContext, cancel = context.WithDeadlineCause(callContext, time.UnixMilli(ms).Add(-250*time.Millisecond), historyPageExpired)
			defer cancel()
			if errors.Is(context.Cause(callContext), historyPageExpired) {
				return historyPageExpiry(c, value)
			}
		}
		// Core's after-hours U9 1m display read marks itself background so the
		// shared KIS collection lease can prefer foreground chart/repair waits.
		// A missing header (older core during rollout) stays foreground.
		if strings.EqualFold(strings.TrimSpace(c.Get("X-MTD-History-Class")), "background") {
			callContext = kis.WithHistoryBackground(callContext)
		}
		symbol, axis, period := c.Params("symbol"), c.Query("axis"), c.Query("period")
		from, to, at, adjusted := c.Query("from"), c.Query("to"), c.Query("time", "235959"), c.Query("adjusted")
		// KIS official inquire_index_price: 0001 KOSPI, 1001 KOSDAQ, 2001 KOSPI200.
		index := symbol == "0001" || symbol == "1001" || symbol == "2001"
		indexMinuteInterval := ""
		if index {
			indexMinuteInterval = historyIndexMinuteIntervals[period]
		}
		minute := period == "1m" || indexMinuteInterval != ""
		if (!index && !domesticShortCode.MatchString(symbol)) || (axis != "J" && axis != "NX" && axis != "UN") ||
			(index && axis != "J") || !validYYYYMMDD(from) || !validYYYYMMDD(to) || from > to ||
			(adjusted != "true" && adjusted != "false") || (!index && period == "1m" && adjusted != "false") ||
			(!minute && period != "D" && period != "W" && period != "M" && period != "Y") {
			return errJSON(c, fiber.StatusBadRequest, "invalid history-cache coordinate")
		}
		start, _ := time.Parse("20060102", from)
		end, _ := time.Parse("20060102", to)
		if end.Sub(start) > 7300*24*time.Hour || (minute && (from != to || len(at) != 6)) {
			return errJSON(c, fiber.StatusBadRequest, "invalid history-cache page range")
		}
		if _, err := time.Parse("150405", at); err != nil {
			return errJSON(c, fiber.StatusBadRequest, "invalid history-cache time")
		}
		q := map[string]string{"FID_COND_MRKT_DIV_CODE": axis, "FID_INPUT_ISCD": symbol,
			"FID_INPUT_DATE_1": from, "FID_INPUT_DATE_2": to, "FID_PERIOD_DIV_CODE": period,
			"FID_ORG_ADJ_PRC": "1"}
		if adjusted == "true" {
			q["FID_ORG_ADJ_PRC"] = "0"
		}
		path, tr := domesticEquityChartPath, domesticEquityChartTR
		if index {
			q["FID_COND_MRKT_DIV_CODE"] = "U"
			delete(q, "FID_ORG_ADJ_PRC")
			path, tr = historyIndexDailyPath, "FHKUP03500100"
			if minute {
				path, tr = historyIndexMinutePath, "FHKUP03500200"
				q = map[string]string{"FID_COND_MRKT_DIV_CODE": "U", "FID_INPUT_ISCD": symbol,
					"FID_INPUT_HOUR_1": indexMinuteInterval, "FID_ETC_CLS_CODE": "1", "FID_PW_DATA_INCU_YN": "Y"}
			}
		} else if period == "1m" {
			path, tr = domesticMinuteChartPath, domesticMinuteChartTR
			q = map[string]string{"FID_COND_MRKT_DIV_CODE": axis, "FID_INPUT_ISCD": symbol,
				"FID_INPUT_DATE_1": from, "FID_INPUT_HOUR_1": at, "FID_PW_DATA_INCU_YN": "N", "FID_FAKE_TICK_INCU_YN": ""}
		}
		if d == nil || d.KIS == nil {
			return errJSON(c, fiber.StatusServiceUnavailable, "KIS history client unavailable")
		}
		raw, _, err := d.KIS.CallWithHeadersLimitBeforeSend(auth.WithKISOrigin(callContext, "history_cache"), "default", "prod", http.MethodGet, path, tr, q, nil, nil, 1, callContext.Err)
		if err != nil {
			if errors.Is(context.Cause(callContext), historyPageExpired) {
				return historyPageExpiry(c, string(pageDeadline[0]))
			}
			if entry != nil && entry.ctx.Err() != nil {
				return errJSON(c, fiber.StatusRequestTimeout, "minute request ended")
			}
			return errJSON(c, fiber.StatusServiceUnavailable, "KIS history query failed")
		}
		payload, err := parseKISBody(raw)
		if err != nil {
			return errJSON(c, fiber.StatusBadGateway, "KIS history response invalid")
		}
		if err := ensureKISResult(payload); err != nil {
			return errJSON(c, fiber.StatusServiceUnavailable, "KIS history query failed")
		}
		if _, ok := payload["output2"]; !ok {
			return errJSON(c, fiber.StatusBadGateway, "KIS history rows missing")
		}
		c.Set("X-MTD-History-Priority", "prod_collection_share")
		return c.JSON(payload)
	}
}

func validYYYYMMDD(value string) bool {
	if len(value) != 8 {
		return false
	}
	if _, err := time.Parse("20060102", value); err != nil {
		return false
	}
	return true
}

const domesticEquityChartPath = "/uapi/domestic-stock/v1/quotations/inquire-daily-itemchartprice"
const domesticEquityChartTR = "FHKST03010100"
const domesticMinuteChartPath = "/uapi/domestic-stock/v1/quotations/inquire-time-dailychartprice"
const domesticMinuteChartTR = "FHKST03010230"

// WTS retains the exact core cache URL; no ingestion writer routes are mounted.
func RegisterWTSHistory(g fiber.Router, d *Deps) {
	g.Get("/history-cache/:symbol", privateHistoryCacheKIS(d))
	g.Get("/domestic-halt/ready", privateHaltReady(d))
	g.Get("/domestic-halt/:symbol", privateHaltStatus(d))
}
