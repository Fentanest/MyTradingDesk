package handlers

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

const (
	buyableCacheTTL      = 8 * time.Second
	buyableCacheStaleTTL = 1 * time.Minute
)

// RegisterAccount wires /api/domestic-stock/account/* endpoints.
// All providers dispatch through the unified AccountBroker interface (brokerFor).
func RegisterAccount(g fiber.Router, d *Deps) {
	g.Get("/info", func(c *fiber.Ctx) error {
		return brokerFor(executionProvider(c, d)).AccountInfo(c, d, executionProfile(c, d))
	})

	// 잔고 조회 — TR TTTC8434R / VTTC8434R
	g.Get("/balance", func(c *fiber.Ctx) error {
		return brokerFor(executionProvider(c, d)).Balance(c, d, executionProfile(c, d))
	})

	// 보유 종목 (잔고 응답의 output1 그대로 노출 — UI에서 필터)
	g.Get("/holdings", func(c *fiber.Ctx) error {
		return brokerFor(executionProvider(c, d)).Holdings(c, d, executionProfile(c, d))
	})

	// 매수가능 조회 — TR TTTC8908R / VTTC8908R
	g.Get("/buyable/:code", func(c *fiber.Ctx) error {
		return brokerFor(executionProvider(c, d)).Buyable(c, d, executionProfile(c, d), c.Params("code"), c.QueryInt("price", 0))
	})

	g.Use("/order-resv-ccnl", domesticReservationGuard(d))
	RegisterDomesticStockAccountGenerated(g, d)
}

// acctNumbers returns the (CANO, ACNT_PRDT_CD) pair.
// 모의 계좌를 쓰지 않으므로 모드와 무관하게 실전 계좌다.
func acctNumbers(cfg *config.Config, _ string) (string, string) {
	prod := cfg.MyProd
	if prod == "" {
		prod = "01"
	}
	return cfg.MyAcctStock, prod
}
