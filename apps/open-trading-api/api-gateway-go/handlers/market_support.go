package handlers

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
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
	code = strings.TrimSpace(code)
	// Check ASCII before uppercasing so a Unicode letter cannot alias an ASCII code.
	for _, r := range code {
		if !(r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
			return ""
		}
	}
	code = strings.ToUpper(code)
	if withoutPrefix, prefixed := strings.CutPrefix(code, "A"); prefixed && domesticShortCode.MatchString(withoutPrefix) {
		return withoutPrefix
	}
	code = normalizeStockCode(code)
	if !domesticShortCode.MatchString(code) {
		return ""
	}
	return code
}

// KIS and LS also take the documented Q-prefixed ETN order identifier.
var domesticETNOrderCode = regexp.MustCompile(`^[Qq][0-9]{6}$`)

func normalizeDomesticOrderCode(code string) string {
	code = strings.TrimSpace(code)
	if domesticETNOrderCode.MatchString(code) {
		return strings.ToUpper(code)
	}
	return normalizeDomesticStockCode(code)
}

func validDomesticOrderCode(provider, raw string) bool {
	code := normalizeDomesticOrderCode(raw)
	return code != "" && (code[0] != 'Q' || provider == "kis" || provider == "ls")
}

// normalizeStockCode strips the domestic A prefix only when its suffix is numeric.
// Unconditional stripping was rejected because it corrupts US tickers such as AMZN.
func normalizeStockCode(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return ""
	}
	allDigits := func(value string) bool {
		if value == "" {
			return false
		}
		for _, r := range value {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	if withoutPrefix := strings.TrimPrefix(code, "A"); allDigits(withoutPrefix) {
		code = withoutPrefix
	}
	if !allDigits(code) {
		return code
	}
	if len(code) < 6 {
		code = strings.Repeat("0", 6-len(code)) + code
	}
	if len(code) > 6 {
		return ""
	}
	return code
}

func firstNonEmpty(row map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := asString(row[key]); value != "" {
			return value
		}
	}
	return ""
}

// parseInt64Optional — 결측(누락·빈 문자열·숫자 아님)은 nil 로 돌려 0 과 구분한다.
// 기존 parseInt64Loose(결측=0)는 다른 소비자가 쓰므로 그대로 둔다.
func parseInt64Optional(value any) any {
	text := strings.TrimSpace(strings.ReplaceAll(asString(value), ",", ""))
	if text == "" {
		return nil
	}
	parsed, err := strconv.ParseInt(text, 10, 64)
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
	text := strings.TrimSpace(strings.ReplaceAll(asString(value), ",", ""))
	if text == "" {
		return nil
	}
	parsed, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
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
	parsed, ok := parseIntOptional(row[key]).(int)
	if !ok {
		return 0, fmt.Errorf("required number %s is missing or invalid", key)
	}
	return parsed, nil
}

// requiredInts reads several required integer fields in order.
func requiredInts(row map[string]any, keys ...string) ([]int, error) {
	out := make([]int, len(keys))
	for index, key := range keys {
		parsed, err := requiredInt(row, key)
		if err != nil {
			return nil, err
		}
		out[index] = parsed
	}
	return out, nil
}

func parseMillionKRW(value any) int64 {
	return parseInt64Loose(value) * 1_000_000
}

func parseInt64Loose(value any) int64 {
	text := strings.TrimSpace(strings.ReplaceAll(asString(value), ",", ""))
	if text == "" {
		return 0
	}
	parsed, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}

func parseFloat64Loose(value any) float64 {
	text := strings.TrimSpace(strings.ReplaceAll(asString(value), ",", ""))
	if text == "" {
		return 0
	}
	parsed, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0
	}
	return math.Round(parsed*100) / 100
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
