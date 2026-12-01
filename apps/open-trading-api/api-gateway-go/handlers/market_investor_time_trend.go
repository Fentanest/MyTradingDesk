package handlers

// 시장 전체 시간대별 투자자 매매추이.
//
// 원천은 한투 0403(FHPTJ04030000) 현재 스냅샷을 1분마다 영속 기록한 계열 하나다
// (KISInvestorRecorder, U20). 0403 은 KRX 축의 코스피·코스닥 당일 금액만 있다 —
// 한투 공식 명세에 NXT·통합 축이 없고(사용자 10/22 결정 4: 칸 숨김), LS t1602
// 경로는 U20 으로 제거했다. 그 밖의 축(NXT·통합·코스피200·전일·수량)은 요청을
// 받지 않는다(400).

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	investorTimeTrendCacheTTL = 60 * time.Second
	investorTimeTrendStaleTTL = 20 * time.Minute
)

// marketInvestorTimeTrend GET /api/markets/investor-time-trend
//
//	?market=kospi(기본)|kosdaq
//	&unit=value(기본), &day=today(기본), &exchange=K(기본) — 이 값만 받는다.
func marketInvestorTimeTrend(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		market := strings.ToLower(strings.TrimSpace(c.Query("market", "kospi")))
		if market != "kospi" && market != "kosdaq" {
			return errJSON(c, fiber.StatusBadRequest, "market must be kospi | kosdaq")
		}
		if unit := strings.ToLower(strings.TrimSpace(c.Query("unit", "value"))); unit != "value" {
			return errJSON(c, fiber.StatusBadRequest, "unit must be value")
		}
		if day := strings.ToLower(strings.TrimSpace(c.Query("day", "today"))); day != "today" {
			return errJSON(c, fiber.StatusBadRequest, "day must be today")
		}
		if exchange := strings.ToUpper(strings.TrimSpace(c.Query("exchange", "K"))); exchange != "K" {
			return errJSON(c, fiber.StatusBadRequest, "exchange must be K")
		}

		cacheKey := marketCacheKey("investor-time-trend", market)
		if entry, ok := loadFreshMarketCache(cacheKey); ok {
			return c.JSON(successEnvelope(entry.trID, cloneMarketPayload(entry.payload)))
		}
		if d.InvestorKIS == nil {
			return c.JSON(successEnvelope(kisInvestorMarketTRID, unavailableKISInvestorSnapshot(market, "KIS investor recorder is unavailable")))
		}
		result := d.InvestorKIS.Snapshot(c.Context(), strings.Clone(market))
		storeMarketCache(cacheKey, kisInvestorMarketTRID, result, investorTimeTrendCacheTTL, investorTimeTrendStaleTTL)
		return c.JSON(successEnvelope(kisInvestorMarketTRID, cloneMarketPayload(result)))
	}
}
