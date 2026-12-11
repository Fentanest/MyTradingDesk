// Package handlers wires HTTP routes to auth/kis/proxy logic.
package handlers

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/credentialstatus"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	lsbroker "github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	pricingmodel "github.com/koreainvestment/open-trading-api/api-gateway-go/pricing"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

// Deps groups shared dependencies passed to every handler factory.
type Deps struct {
	N18            *N18Control
	Auth           *auth.Manager
	KIS            *kis.Client
	Kiwoom         *kiwoom.Client
	LS             *lsbroker.Client
	Toss           *toss.Client
	TossWeb        *TossWeb
	RustEngine     string // base URL e.g. http://core-engine:2998
	TradingAgents  string // base URL e.g. http://tradingagents-web:2999
	ContextService string // base URL e.g. http://context-service:8003
	LSCoordinator  string // base URL e.g. http://ls-coordinator:2996
	LSMarketFeed   string // explicit health API only; no Docker socket discovery
	DataRoot       string // gateway app root with exact shared/candle/diagnostics mounts
	Trends         *MarketTrendRecorder
	InvestorKIS    *KISInvestorRecorder // exact user-approved KIS investor surface recorder
	// ProductMarketData is deliberately separate from AccountBroker: normalized
	// public market-data reads must not inherit order/account selection semantics.
	ProductMarketData ProductMarketDataAdapter
	// HistoricalProductMarket is the store-only chart boundary. It deliberately
	// has no broker client and is not a fallback behind ProductMarketData.
	HistoricalProductMarket HistoricalProductMarketReader
	// MarketData is the LS realtime bus (Redis). Nil when REDIS_URL is unset;
	// market-data routes then fail closed while explicit broker execution remains.
	MarketData  *marketdata.Client
	VISnapshots *VISnapshotVerifier
	// The POST candle batch remains unavailable until an E0-reviewed policy is
	// explicitly loaded; the legacy GET contract does not depend on this seam.
	CandleBatchReader CandleBatchReader
	CandleBatchPolicy *CandleBatchPolicy
	// LastKnownQuotes reads only the feed-owned narrow durable mount.
	LastKnownQuotes *marketdata.LastKnownReader
	// Operator is the optional, startup-loaded control-plane principal. Its
	// absence must not affect gateway readiness; protected mutations fail closed.
	Operator                    *OperatorControl
	WebSessions                 *WebSessions
	CredentialRecorder          *credentialstatus.Recorder
	OperatorCredentialValidator OperatorCredentialValidator
	// Portfolio is the Fiber-free all-account read model. PortfolioSnapshots
	// writes only under the gateway-private DATA_ROOT.
	Portfolio           *portfoliomodel.Service
	PortfolioSnapshots  *portfoliomodel.Store
	PortfolioOverview   *portfoliomodel.OverviewStore
	PortfolioRefresh    *portfoliomodel.RefreshCoordinator
	PortfolioAutomation *PortfolioAutomation
	PortfolioGeneration *PortfolioGeneration
	PricingContract     *pricingmodel.Contract
	PricingSettings     *pricingmodel.Store
	projectionCloses    *projectionCloseCache
	RetainedHistory     *RetainedHistoryReader // cache-only native price observations; no provider client
	// MarketCalendar owns durable provider evidence and is the only calendar
	// boundary read by product freshness checks.
	MarketCalendar *MarketCalendarService
	WTSCalendar    *WTSCalendar // shared publisher and operator collection control
	OrderAuthority *OrderAuthority
	// OrderReconcile is the shared persistent intent/reconcile ledger. It is
	// always injected in main; unit tests may leave it nil to keep their
	// in-memory Deps behavior unchanged.
	OrderReconcile *OrderReconcileService
	// OrderAccountRef supplies the non-secret account scope when a broker
	// configuration exposes a stable account identifier.
	OrderAccountRef func(provider, profile string) string
	// FillStream 은 내부 체결통보 SSE(/internal/fills/stream)의 공유 비밀·주입점.
	// FillBus 가 nil 이면 MarketData 를 쓴다(테스트는 가짜를 넣는다).
	FillStream *FillStreamControl
	FillBus    FillBus
	// OverseasRequestTimeout 은 해외 잔고·주문 읽기 한 요청의 상한이다.
	// 0 이면 운영 기본값(12s). 시험만 더 짧은 값을 주입한다.
	OverseasRequestTimeout time.Duration
	// SSEHeartbeat 은 SSE 스트림 하트비트 주기의 시험 주입점이다.
	// 0 이면 운영 기본값(sseHeartbeatInterval, 5s).
	SSEHeartbeat time.Duration
}

// mode extracts the trading mode from query or defaults to production.
func mode(c *fiber.Ctx) string {
	m, _ := requestedTradeMode(c)
	return m
}

// user extracts the logical user-id from a header. Default "default".
// Multi-account support per implementation_plan §3 Phase 1.
func user(c *fiber.Ctx) string {
	u := c.Get("X-User-Id")
	if u == "" {
		return "default"
	}
	// Auth state retains this logical user ID as a map key.
	return strings.Clone(u)
}

func errJSON(c *fiber.Ctx, status int, message string) error {
	return writeErrorEnvelope(c, status, message, nil)
}
