package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
)

var brokerReadCodePatterns = map[string]*regexp.Regexp{
	"kis":    regexp.MustCompile(`^kis api error: [0-9]+ ([A-Z]{3}[0-9]{5}|[A-Z]{4}[0-9]{4})(?: |$)`),
	"kiwoom": regexp.MustCompile(`^kiwoom api error: return_code=([0-9]{1,6})(?: |$)`),
	"ls":     regexp.MustCompile(`^ls api error: ([0-9]{5}|[A-Z]{3}[0-9]{5})(?: |$)`),
	"toss":   regexp.MustCompile(`^toss api error: ([A-Z][A-Z0-9_]{0,63})(?: |$)`),
}

// kisSafeCodePattern is the exact KIS diagnostic code syntax reused from
// brokerReadCodePatterns["kis"]. Only a whole-string match may cross the log
// boundary, so message text, account numbers or credentials cannot leak.
var kisSafeCodePattern = regexp.MustCompile(`^([A-Z]{3}[0-9]{5}|[A-Z]{4}[0-9]{4})$`)

// kisHTTPFailureReason separates a broker rejection carried by a non-2xx
// response from a transport failure. Out-of-range statuses stay code-shaped but
// never interpolate an arbitrary number.
func kisHTTPFailureReason(statusCode int, brokerRejected bool) string {
	valid := statusCode >= 100 && statusCode <= 599
	switch {
	case brokerRejected && valid:
		return fmt.Sprintf("http_%d_broker_rejected", statusCode)
	case brokerRejected:
		return "http_error_broker_rejected"
	case valid:
		return fmt.Sprintf("http_%d", statusCode)
	default:
		return "http_error"
	}
}

// Never log the upstream error itself: it may contain credentials, account
// identifiers or an entire response. Only known code syntax and fixed reasons
// cross this diagnostic boundary. broker/TR are constants from read call sites.
func logBrokerReadFailure(broker, tr string, cause error) {
	code, reason := "unknown", "read_failed"
	if cause != nil {
		message := cause.Error()
		var statusErr *kis.StatusError
		if broker == "kis" && errors.As(cause, &statusErr) {
			// A non-2xx HTTP response is the broker answering, never a
			// transport failure.
			reason = kisHTTPFailureReason(statusErr.StatusCode, false)
			if match := kisSafeCodePattern.FindStringSubmatch(strings.TrimSpace(statusErr.MsgCD)); len(match) == 2 {
				code, reason = match[1], kisHTTPFailureReason(statusErr.StatusCode, true)
			}
		} else {
			if pattern := brokerReadCodePatterns[broker]; pattern != nil {
				if match := pattern.FindStringSubmatch(message); len(match) == 2 {
					code, reason = match[1], "broker_rejected"
				}
			}
			var transportErr *kis.TransportError
			if code == "unknown" && errors.As(cause, &transportErr) {
				reason = "transport_failed"
			}
			if code == "unknown" {
				switch {
				case errors.Is(cause, context.DeadlineExceeded):
					reason = "timeout"
				case errors.Is(cause, context.Canceled):
					reason = "cancelled"
				case strings.Contains(message, "조회 미완료"), strings.Contains(message, "continuation"), strings.Contains(message, "cursor"):
					reason = "pagination_incomplete"
				case strings.Contains(message, "schema"), strings.Contains(message, "decode"), message == "조회 실패":
					reason = "invalid_response"
				case strings.Contains(message, "credentials"), strings.Contains(message, "config"):
					reason = "configuration_unavailable"
				case strings.Contains(message, "request"), strings.Contains(message, "transport"), strings.Contains(message, "status"):
					reason = "transport_failed"
				}
			}
		}
	}
	log.Printf("broker_read_failed broker=%s tr=%s code=%s reason=%s", broker, tr, code, reason)
}

func successEnvelope(trID string, data any) fiber.Map {
	return fiber.Map{
		"status":   "success",
		"tr_id":    trID,
		"data":     data,
		"warnings": []string{},
	}
}

// fetchKISPagedPayload runs one page of the KIS paged-proxy pipeline
// (CallWithHeaders → describeKISError → parseKISBody → ensureKISResult) that the
// index/time-series proxies re-inlined verbatim. On failure it writes the 502
// errJSON response itself and returns ok=false; callers must `return err`
// unchanged (err is errJSON's return value, so the response semantics stay
// byte-identical to the inlined version).
func fetchKISPagedPayload(
	d *Deps,
	c *fiber.Ctx,
	apiURL string,
	trID string,
	params map[string]string,
	pageHeaders map[string]string,
) (map[string]any, http.Header, bool, error) {
	raw, responseHeaders, err := d.KIS.CallWithHeaders(
		manualKISContext(c),
		user(c),
		mode(c),
		fiber.MethodGet,
		apiURL,
		trID,
		params,
		nil,
		pageHeaders,
	)
	if err != nil {
		return nil, nil, false, errJSON(c, fiber.StatusBadGateway, describeKISError(err, raw))
	}

	payload, err := parseKISBody(raw)
	if err != nil {
		return nil, nil, false, errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	if err := ensureKISResult(payload); err != nil {
		return nil, nil, false, errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	return payload, responseHeaders, true, nil
}

func describeKISError(err error, raw []byte) string {
	base := strings.TrimSpace(err.Error())
	if len(raw) == 0 {
		return base
	}

	doc, parseErr := parseKISBody(raw)
	if parseErr != nil {
		return base
	}

	message := asString(doc["msg1"])
	if message == "" {
		message = asString(doc["message"])
	}
	if message == "" {
		return base
	}

	details := make([]string, 0, 3)
	if strings.HasPrefix(base, "kis status ") {
		details = append(details, "HTTP "+strings.TrimPrefix(base, "kis status "))
	} else if base != "" && !strings.EqualFold(base, message) {
		details = append(details, base)
	}

	if msgCode := asString(doc["msg_cd"]); msgCode != "" {
		details = append(details, "msg_cd="+msgCode)
	}
	if rtCode := asString(doc["rt_cd"]); rtCode != "" {
		details = append(details, "rt_cd="+rtCode)
	}

	if len(details) == 0 {
		return message
	}

	return fmt.Sprintf("%s (%s)", message, strings.Join(details, ", "))
}

func validateConfiguredAccount(mode, acct, prod string) error {
	if strings.TrimSpace(acct) == "" {
		return fmt.Errorf("account number not configured for mode=%s", mode)
	}
	if strings.TrimSpace(prod) == "" {
		return fmt.Errorf("account product code not configured for mode=%s", mode)
	}
	// 모의 계좌 placeholder 검사는 제거했다 — 모의 계좌를 쓰지 않으므로
	// 이 경로로는 계좌가 들어오지 않는다.
	return nil
}

func parseKISBody(raw []byte) (map[string]any, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc, nil
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	if m, ok := v.(fiber.Map); ok {
		return map[string]any(m)
	}
	return nil
}

func asArray(v any) []any {
	if arr, ok := v.([]any); ok {
		return arr
	}
	if arr, ok := v.([]fiber.Map); ok {
		out := make([]any, 0, len(arr))
		for _, item := range arr {
			out = append(out, item)
		}
		return out
	}
	if arr, ok := v.([]map[string]any); ok {
		out := make([]any, 0, len(arr))
		for _, item := range arr {
			out = append(out, item)
		}
		return out
	}
	return nil
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	default:
		return ""
	}
}

func asInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case float32:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(x, ",", ""))
		if s == "" {
			return 0
		}
		if strings.Contains(s, ".") {
			f, _ := strconv.ParseFloat(s, 64)
			return int(f)
		}
		n, _ := strconv.Atoi(s)
		return n
	default:
		return 0
	}
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(x, ",", ""))
		if s == "" {
			return 0
		}
		f, _ := strconv.ParseFloat(s, 64)
		return f
	default:
		return 0
	}
}

func hasValue(v any) bool {
	return asString(v) != ""
}

func modeLabel(mode string) string {
	if mode == "prod" {
		return "실전투자"
	}
	return "모의투자"
}

func maskAccount(acct string) string {
	if len(acct) <= 4 {
		return acct
	}
	return acct[:4] + "****"
}

func accountTypeName(prod string) string {
	switch prod {
	case "01":
		return "위탁"
	case "03":
		return "선물옵션"
	case "08":
		return "해외선물"
	case "22":
		return "개인연금"
	case "29":
		return "퇴직연금"
	default:
		return "기타"
	}
}

func balanceParts(raw []byte) ([]fiber.Map, fiber.Map, error) {
	doc, err := parseKISBody(raw)
	if err != nil {
		return nil, nil, err
	}
	output1 := asArray(doc["output1"])
	output2 := asArray(doc["output2"])
	if output1 == nil {
		output1 = []any{}
	}
	// KIS always returns one summary row; without it every amount is unknown.
	var summaryRow map[string]any
	if len(output2) > 0 {
		summaryRow = asMap(output2[0])
	}
	if summaryRow == nil {
		return nil, nil, fmt.Errorf("KIS balance output2 summary is missing")
	}

	holdings := make([]fiber.Map, 0, len(output1))
	for _, item := range output1 {
		row := asMap(item)
		if row == nil {
			continue
		}
		quantity, err := requiredInt(row, "hldg_qty")
		if err != nil {
			return nil, nil, err
		}
		if quantity <= 0 {
			continue
		}
		holdings = append(holdings, fiber.Map{
			"stock_code":    normalizeDomesticOrderCode(asString(row["pdno"])),
			"stock_name":    asString(row["prdt_name"]),
			"quantity":      quantity,
			"avg_price":     parseIntOptional(row["pchs_avg_pric"]),
			"current_price": parseIntOptional(row["prpr"]),
			"eval_amount":   parseIntOptional(row["evlu_amt"]),
			"profit_loss":   parseIntOptional(row["evlu_pfls_amt"]),
			"profit_rate":   parseFloat64Optional(row["evlu_pfls_rt"]),
		})
	}

	summary := fiber.Map{
		"deposit":         parseIntOptional(summaryRow["dnca_tot_amt"]),
		"total_eval":      parseIntOptional(summaryRow["tot_evlu_amt"]),
		"purchase_amount": parseIntOptional(summaryRow["pchs_amt_smtl_amt"]),
		"eval_amount":     parseIntOptional(summaryRow["evlu_amt_smtl_amt"]),
		"profit_loss":     parseIntOptional(summaryRow["evlu_pfls_smtl_amt"]),
	}
	addSettlementDeposit(summary, summaryRow, "prvs_rcdl_excc_amt")
	summary["deposit_formatted"] = formatWon(summary["deposit"])
	summary["total_eval_formatted"] = formatWon(summary["total_eval"])
	summary["profit_loss_formatted"] = formatSignedWon(summary["profit_loss"])
	return holdings, summary, nil
}

// addSettlementDeposit exposes only whole, non-negative KRW as a JSON integer.
// It deliberately does not change display deposit or total valuation semantics.
func addSettlementDeposit(summary fiber.Map, row map[string]any, keys ...string) {
	summary["settlement_deposit"], summary["settlement_deposit_state"] = nil, "missing"
	value := firstMapValue(row, keys...)
	if value == nil {
		return
	}
	raw := strings.ReplaceAll(strings.TrimSpace(fmt.Sprint(value)), ",", "")
	if number, ok := value.(float64); ok {
		raw = strconv.FormatFloat(number, 'f', -1, 64)
	}
	if raw == "" {
		return
	}
	if strings.HasPrefix(raw, "-") {
		summary["settlement_deposit_state"] = "negative"
		return
	}
	amount, err := strconv.ParseUint(strings.TrimPrefix(raw, "+"), 10, 64)
	if err != nil {
		summary["settlement_deposit_state"] = "invalid"
		return
	}
	summary["settlement_deposit"], summary["settlement_deposit_state"] = amount, "actual"
}

// The cache is shallow-cloned by callers. Copy both nested maps before clearing
// executable cash on a failed refresh, retaining the last display observation.
func clearStaleSettlementDeposit(payload fiber.Map) {
	data := cloneMarketPayload(fiber.Map(asMap(payload["data"])))
	summary := data
	if nested := asMap(data["deposit"]); nested != nil {
		summary = cloneMarketPayload(fiber.Map(nested))
		data["deposit"] = summary
	}
	summary["settlement_deposit"], summary["settlement_deposit_state"] = nil, "unavailable"
	payload["data"] = data
}

func normalizedBuyable(trID string, raw []byte, code string, price int) (fiber.Map, error) {
	doc, err := parseKISBody(raw)
	if err != nil {
		return nil, err
	}
	out := asMap(doc["output"])
	if out == nil {
		return nil, fmt.Errorf("KIS buyable output is missing")
	}
	amount := parseIntOptional(out["nrcvb_buy_amt"])
	return successEnvelope(trID, fiber.Map{
		"stock_code":       code,
		"price":            price,
		"amount":           amount,
		"quantity":         parseIntOptional(out["nrcvb_buy_qty"]),
		"amount_formatted": formatWon(amount),
	}), nil
}

func normalizedPending(trID string, raw []byte) (fiber.Map, error) {
	doc, err := parseKISBody(raw)
	if err != nil {
		return nil, err
	}
	rows := asArray(doc["output1"])
	orders := make([]fiber.Map, 0, len(rows))
	seen := map[string]struct{}{}
	firstVenue := map[string]string{}
	splitOrders := map[string]bool{}
	for _, item := range rows {
		row := asMap(item)
		if row == nil {
			continue
		}
		orderNo := asString(row["odno"])
		if orderNo == "" {
			continue
		}
		venue := kisOrderVenue(row)
		venueKey := strings.ToUpper(venue)
		if venueKey != "" {
			if first := firstVenue[orderNo]; first == "" {
				firstVenue[orderNo] = venueKey
			} else if first != venueKey {
				splitOrders[orderNo] = true
			}
		}
		key := orderNo + "\x00" + venueKey
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unfilled, err := requiredInt(row, "rmn_qty")
		if err != nil {
			return nil, err
		}
		if unfilled <= 0 {
			continue
		}
		numbers, err := requiredInts(row, "ord_qty", "ord_unpr", "tot_ccld_qty")
		if err != nil {
			return nil, err
		}
		orders = append(orders, fiber.Map{
			"order_no":     orderNo,
			"org_no":       asString(row["ord_orgno"]),
			"venue":        venue,
			"stock_code":   normalizeDomesticOrderCode(asString(row["pdno"])),
			"stock_name":   asString(row["prdt_name"]),
			"ord_dvsn_cd":  asString(row["ord_dvsn_cd"]),
			"order_type":   asString(row["sll_buy_dvsn_cd_name"]),
			"order_qty":    numbers[0],
			"order_price":  numbers[1],
			"filled_qty":   numbers[2],
			"unfilled_qty": unfilled,
			"order_time":   asString(row["ord_tmd"]),
		})
	}
	for _, order := range orders {
		if splitOrders[asString(order["order_no"])] {
			order["split_venues"] = true
		}
	}
	return successEnvelope(trID, fiber.Map{
		"orders":      orders,
		"total_count": len(orders),
	}), nil
}

func kisOrderVenue(row map[string]any) string {
	return mapString(row, "excg_id_dvsn_Cd", "excg_id_dvsn_cd", "EXCG_ID_DVSN_CD")
}

func normalizedOrderHistory(trID string, raw []byte) (fiber.Map, error) {
	doc, err := parseKISBody(raw)
	if err != nil {
		return nil, err
	}
	rows := asArray(doc["output1"])
	byOrderVenue := map[string]fiber.Map{}
	for _, item := range rows {
		row := asMap(item)
		if row == nil {
			continue
		}
		orderNo := asString(row["odno"])
		if orderNo == "" {
			continue
		}
		// Quantities and prices decide the order status; a missing one fails the read.
		numbers, err := requiredInts(row, "ord_qty", "ord_unpr", "avg_prvs", "tot_ccld_amt", "tot_ccld_qty", "rmn_qty")
		if err != nil {
			return nil, err
		}
		candidate := fiber.Map{
			"order_no":            orderNo,
			"original_order_no":   asString(row["orgn_odno"]),
			"org_no":              asString(row["ord_orgno"]),
			"stock_code":          normalizeDomesticOrderCode(asString(row["pdno"])),
			"stock_name":          asString(row["prdt_name"]),
			"order_type":          asString(row["sll_buy_dvsn_cd_name"]),
			"order_qty":           numbers[0],
			"order_price":         numbers[1],
			"avg_price":           numbers[2],
			"total_filled_amount": numbers[3],
			"filled_qty":          numbers[4],
			"unfilled_qty":        numbers[5],
			"order_date":          asString(row["ord_dt"]),
			"order_time":          asString(row["ord_tmd"]),
			"cancelled":           strings.EqualFold(asString(row["cncl_yn"]), "Y"),
		}
		candidate["status"] = orderHistoryStatus(candidate)
		venue := kisOrderVenue(row)
		if venue != "" {
			candidate["order_venue"] = venue
		}
		key := orderNo + "\x00" + strings.ToUpper(venue)
		if existing, ok := byOrderVenue[key]; ok {
			if orderHistoryRowRank(candidate) < orderHistoryRowRank(existing) {
				continue
			}
		}
		byOrderVenue[key] = candidate
	}
	orders := make([]fiber.Map, 0, len(byOrderVenue))
	filledCount := 0
	openCount := 0
	cancelledCount := 0
	for _, row := range byOrderVenue {
		status := asString(row["status"])
		switch status {
		case "filled":
			filledCount++
		case "cancelled", "partial_cancelled":
			cancelledCount++
		default:
			openCount++
		}
		orders = append(orders, row)
	}
	sort.SliceStable(orders, func(i, j int) bool {
		leftKey := asString(orders[i]["order_date"]) + asString(orders[i]["order_time"])
		rightKey := asString(orders[j]["order_date"]) + asString(orders[j]["order_time"])
		if leftKey == rightKey {
			leftNo, rightNo := asString(orders[i]["order_no"]), asString(orders[j]["order_no"])
			if leftNo == rightNo {
				return asString(orders[i]["order_venue"]) < asString(orders[j]["order_venue"])
			}
			return leftNo > rightNo
		}
		return leftKey > rightKey
	})
	return successEnvelope(trID, fiber.Map{
		"orders":          orders,
		"total_count":     len(orders),
		"filled_count":    filledCount,
		"open_count":      openCount,
		"cancelled_count": cancelledCount,
	}), nil
}

func orderHistoryStatus(row fiber.Map) string {
	cancelled := false
	if value, ok := row["cancelled"].(bool); ok {
		cancelled = value
	}
	orderQty := asInt(row["order_qty"])
	filledQty := asInt(row["filled_qty"])
	unfilledQty := asInt(row["unfilled_qty"])
	switch {
	case cancelled && filledQty > 0 && unfilledQty > 0:
		return "partial_cancelled"
	case cancelled:
		return "cancelled"
	case orderQty > 0 && filledQty >= orderQty:
		return "filled"
	case filledQty > 0 && unfilledQty > 0:
		return "partial"
	case unfilledQty > 0:
		return "pending"
	default:
		return "submitted"
	}
}

func orderHistoryRowRank(row fiber.Map) int {
	rank := 0
	rank += asInt(row["filled_qty"]) * 100
	rank += asInt(row["avg_price"])
	if asBool, ok := row["cancelled"].(bool); ok && asBool {
		rank++
	}
	return rank
}

// formatWon / formatSignedWon show "—" for an unknown amount, never 0원.
func formatWon(v any) string {
	n, ok := parseIntOptional(v).(int)
	if !ok {
		return "—"
	}
	return formatGrouped(int64(n)) + "원"
}

func formatSignedWon(v any) string {
	n, ok := parseIntOptional(v).(int)
	if !ok {
		return "—"
	}
	if n > 0 {
		return "+" + formatGrouped(int64(n)) + "원"
	}
	return formatGrouped(int64(n)) + "원"
}

func formatGrouped(n int64) string {
	sign := ""
	if n < 0 {
		sign = "-"
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return sign + s
	}
	out := make([]byte, 0, len(s)+len(s)/3)
	prefix := len(s) % 3
	if prefix == 0 {
		prefix = 3
	}
	out = append(out, s[:prefix]...)
	for i := prefix; i < len(s); i += 3 {
		out = append(out, ',')
		out = append(out, s[i:i+3]...)
	}
	return sign + string(out)
}

// A cash ceiling without an order price cannot establish a market-order quantity.
// A positive price yields an estimate, never a broker-confirmed hard limit.
func domesticCashBuyable(code string, price int, amount float64, valid bool) fiber.Map {
	out := fiber.Map{"stock_code": normalizeDomesticStockCode(code), "price": price,
		"amount": nil, "quantity": nil, "amount_state": "unavailable", "quantity_state": "unavailable"}
	if !valid || amount < 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return out
	}
	out["amount"], out["amount_state"] = amount, "actual"
	out["amount_formatted"] = formatWon(int(amount))
	if price > 0 {
		out["quantity"], out["quantity_state"] = math.Floor(amount/float64(price)), "estimated"
	}
	return out
}

// Desktop lists must reach the provider's final page before entering the cache.
func kisDomesticRead(d *Deps, ctx context.Context, userID, mode, path, trID string, params map[string]string, _ any) ([]byte, error) {
	pages, end, err := kisAccountPages(ctx, d, userID, mode, path, trID, params,
		"CTX_AREA_FK100", "CTX_AREA_NK100", "ctx_area_fk100", "ctx_area_nk100")
	if err != nil {
		return nil, err
	}
	if end != "final" {
		return nil, fmt.Errorf("조회 미완료")
	}
	merged := pages[0].doc
	rows := []any{}
	for _, page := range pages {
		values, ok := page.doc["output1"].([]any)
		if !ok {
			return nil, fmt.Errorf("조회 실패")
		}
		for _, value := range values {
			if _, ok := value.(map[string]any); !ok {
				return nil, fmt.Errorf("조회 실패")
			}
		}
		rows = append(rows, values...)
	}
	merged["output1"] = rows
	return json.Marshal(merged)
}
