package handlers

// Shared investor-view normalization helpers.
//
// The former file also contained disabled KIS 0403/0440/0441 fetchers and a
// detached per-symbol backfill.  Their callers were removed during the LS/store
// cutover; keeping the dormant transport made reconnection too easy.  Unsupported
// axes are now described by the active LS desk payload instead.

import (
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
)

func normalizeInvestorScope(scope string) string {
	switch strings.ToUpper(strings.TrimSpace(scope)) {
	case "KOSDAQ", "KQ", "KSQ", "1001":
		return "KOSDAQ"
	case "KOSPI", "KP", "KSP", "0001":
		return "KOSPI"
	default:
		return "ALL"
	}
}

func investorScopeLabel(scope string) string {
	switch normalizeInvestorScope(scope) {
	case "KOSDAQ":
		return "KOSDAQ"
	case "KOSPI":
		return "KOSPI"
	default:
		return "전체"
	}
}

func signedIntBySign(sign string, value any) int64 {
	parsed := parseInt64Loose(value)
	switch strings.TrimSpace(sign) {
	case "4", "5", "8", "9":
		return -int64(math.Abs(float64(parsed)))
	default:
		return parsed
	}
}

// signedIntBySignOptional / signedFloatBySignOptional — signed*BySign 과 같은 부호 규칙이되
// 결측은 nil(0 으로 확정하지 않는다). 투자자 집계 화면 전용.
func signedIntBySignOptional(sign string, value any) any {
	if parseInt64Optional(value) == nil {
		return nil
	}
	return signedIntBySign(sign, value)
}

func signedFloatBySignOptional(sign string, value any) any {
	text := strings.TrimSpace(strings.ReplaceAll(asString(value), ",", ""))
	if text == "" {
		return nil
	}
	if _, err := strconv.ParseFloat(text, 64); err != nil {
		return nil
	}
	return signedFloatBySign(sign, value)
}

func signedFloatBySign(sign string, value any) float64 {
	parsed := parseFloat64Loose(value)
	switch strings.TrimSpace(sign) {
	case "4", "5", "8", "9":
		return -math.Abs(parsed)
	default:
		return parsed
	}
}

func sortFiberMaps(items []fiber.Map, less func(left, right fiber.Map) bool) {
	sort.SliceStable(items, func(i, j int) bool {
		return less(items[i], items[j])
	})
}

func nullableFloat(value float64) any {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return value
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
