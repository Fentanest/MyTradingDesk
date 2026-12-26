package handlers

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/convutil"
	"github.com/fentanest/mytradingdesk/pkg/svckit/symnorm"
)

func previousBusinessDateKST(now time.Time) time.Time {
	year, month, day := now.In(kstZone).Date()
	date := time.Date(year, month, day, 0, 0, 0, 0, kstZone)
	for {
		date = date.AddDate(0, 0, -1)
		if weekday := date.Weekday(); weekday != time.Saturday && weekday != time.Sunday {
			return date
		}
	}
}

// previousKRXTradingDayKST picks the latest verified KRX trading day before
// `now` from the WTS market calendar. When the calendar is unavailable or has no
// verified earlier open day it returns "" (unavailable); closed or unknown dates are
// never guessed to be trading days.
func previousKRXTradingDayKST(d *Deps, now time.Time) string {
	if d == nil {
		return ""
	}
	reader, err := wtsCalendarForDeps(d).sessionSnapshot()
	if err != nil {
		return ""
	}
	days, ok := reader.(wtsCalendarSnapshot)
	if !ok {
		return ""
	}
	today := now.In(kstZone).Format("20060102")
	best := ""
	for _, day := range days {
		if day.Market != "kr" || day.Venue != "krx" || day.Date >= today || day.Date <= best {
			continue
		}
		if day.State == calendarConfirmedOpen || (day.State == calendarRuleOpen && officialAdmitted(day)) {
			best = day.Date
		}
	}
	return best
}

func investorHistoryQueryDateKST(now time.Time) time.Time {
	current := now.In(kstZone)
	year, month, day := current.Date()
	today := time.Date(year, month, day, 0, 0, 0, 0, kstZone)

	switch current.Weekday() {
	case time.Saturday, time.Sunday:
		return previousBusinessDateKST(current)
	}

	if current.Hour() > 15 || (current.Hour() == 15 && current.Minute() >= 40) {
		return today
	}

	return previousBusinessDateKST(current)
}

// A canonical KR short code starts with a digit and keeps all six characters.
const domesticShortCodePattern = `[0-9][0-9A-Z]{5}`

var domesticShortCode = regexp.MustCompile(`^` + domesticShortCodePattern + `$`)

func normalizeDomesticStockCode(code string) string {
	return symnorm.NormalizeDomesticStockCode(code)
}

// KIS and LS also take the documented Q-prefixed ETN order identifier.
func normalizeDomesticOrderCode(code string) string {
	return symnorm.NormalizeDomesticOrderCode(code)
}

func validDomesticOrderCode(provider, raw string) bool {
	return symnorm.ValidDomesticOrderCode(provider, raw)
}

// normalizeStockCode strips the domestic A prefix only when its suffix is numeric.
// Unconditional stripping was rejected because it corrupts US tickers such as AMZN.
func normalizeStockCode(code string) string {
	return symnorm.NormalizeStockCode(code)
}

// parseInt64Optional — 결측(누락·빈 문자열·숫자 아님)은 nil 로 돌려 0 과 구분한다.
// 기존 parseInt64Loose(결측=0)는 다른 소비자가 쓰므로 그대로 둔다.
func parseInt64Optional(value any) any {
	return parseNumericOptional(value, func(text string) (int64, error) { return strconv.ParseInt(text, 10, 64) })
}

func parseNumericOptional[T any](value any, parse func(string) (T, error)) any {
	text := strings.ReplaceAll(convutil.StringValue(value), ",", "")
	if text == "" {
		return nil
	}
	parsed, err := parse(text)
	if err != nil {
		return nil
	}
	return parsed
}

// parseMillionKRWOptional — 공식 백만원 단위를 원으로. 결측은 nil.
func parseMillionKRWOptional(value any) any {
	parsed, ok := parseInt64Optional(value).(int64)
	if !ok {
		return nil
	}
	return parsed * 1_000_000
}

// parseFloat64Optional — 결측·빈 문자열·숫자 아님·NaN/Inf 는 nil. 화면·거래 입력 DTO 용.
func parseFloat64Optional(value any) any {
	parsed, ok := parseNumericOptional(value, func(text string) (float64, error) { return strconv.ParseFloat(text, 64) }).(float64)
	if !ok || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return nil
	}
	return parsed
}

// parseIntOptional — parseFloat64Optional 을 정수(소수점 버림, asInt 와 같은 규칙)로. 결측은 nil.
func parseIntOptional(value any) any {
	parsed, ok := parseFloat64Optional(value).(float64)
	if !ok {
		return nil
	}
	return int(parsed)
}

// requiredInt — 정수 필드가 반드시 있어야 하는 행(수량·주문 가격). 결측이면 오류.
func requiredInt(row map[string]any, key string) (int, error) {
	return convutil.RequiredInt(row, key)
}

// requiredInts reads several required integer fields in order.
func requiredInts(row map[string]any, keys ...string) ([]int, error) {
	return convutil.RequiredInts(row, keys...)
}

func parseMillionKRW(value any) int64 {
	return parseInt64Loose(value) * 1_000_000
}

func parseInt64Loose(value any) int64 {
	return convutil.ParseInt64String(value)
}

func parseFloat64Loose(value any) float64 {
	return convutil.ParseFloat64Rounded(value)
}

func clampInt(value, minValue, maxValue int) int {
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

// parseBoundedLimit reads a positive integer query limit capped at maxValue.
// Blank, non-positive, or invalid values mean "no limit" (0).
func parseBoundedLimit(raw string, maxValue int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	if n > maxValue {
		return maxValue
	}
	return n
}

// domesticSessionAxis maps a domestic session/venue token to the label for a
// specific axis vocabulary, preserving each caller's fallback and ignoring
// values it does not recognize.
func domesticSessionAxis(value, regular, nxt, unified, fallback string) string {
	switch value {
	case "regular":
		return regular
	case "nxt":
		return nxt
	case "unified":
		return unified
	default:
		return fallback
	}
}
