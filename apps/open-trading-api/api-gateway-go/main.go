// Go API Gateway for the KIS Open Trading API stack.
// - Manages KIS auth tokens per (user, mode)
// - Implements direct REST routes for quote/order/account
// - Proxies strategy jobs to the Rust core-engine
// - Bridges WebSocket traffic between browser and the Rust engine
//
// Track D conclusion: `/app/data` is the gateway-private root and shared/candle/
// diagnostics/strategy library domains are exact sub-mounts. A monolithic legacy bind
// and compatibility path probing are rejected. A configured credential-file
// boundary is startup-fatal on validation failure; warning-and-continue would
// turn a bad secret mount into a partially configured live gateway.
package main

import (
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/credentialstatus"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/netdial"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	lsbroker "github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func main() {
	// Deployed containers are IPv4-only. Pin the shared default transport too,
	// so handlers that build ad-hoc clients from it never emit AAAA queries.
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		t.DialContext = netdial.WrapDialContext(t.DialContext)
	}
	if err := orderguard.CheckResponseContract(); err != nil {
		log.Fatalf("order response contract startup validation failed: %v", err)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		if os.Getenv("API_GATEWAY_CREDENTIALS_DIR") != "" {
			log.Fatalf("credential-file startup validation failed: %v", err)
		}
		log.Printf("WARN: KIS environment load failed: %v", err)
	}

	dataRoot := defaultDataRoot()
	credentialRecorder := credentialstatus.New(dataRoot)
	authMgr := auth.NewManagerWithTokenCache(cfg, filepath.Join(dataRoot, "kis-runtime-tokens"))
	kisClient := kis.NewClient(authMgr)
	authMgr.SetOutboundObserver(kisClient.ObserveAuthOutbound)
	brokerTokenCacheDir := filepath.Join(dataRoot, "auth-cache")
	kiwoomClient := kiwoom.NewClientWithTokenCache(cfg, brokerTokenCacheDir)
	lsClient := lsbroker.NewClient(cfg)
	tossClient := toss.NewClientWithTokenCache(cfg, brokerTokenCacheDir)
	recordCredential := func(logicalCredential, operationClass, resultClass string) {
		if err := credentialRecorder.Record("api-gateway", logicalCredential, operationClass, resultClass); err != nil {
			log.Printf("credential observation recorder failed: %v", err)
		}
	}
	kisClient.SetCredentialObserver(recordCredential)
	kiwoomClient.SetCredentialObserver(recordCredential)
	tossClient.SetCredentialObserver(recordCredential)
	operatorTokenFile := envDefault("OPERATOR_TOKEN_FILE", "/run/secrets/api-gateway/operator-token")

	deps := &handlers.Deps{
		Auth:       authMgr,
		KIS:        kisClient,
		Kiwoom:     kiwoomClient,
		LS:         lsClient,
		Toss:       tossClient,
		TossWeb:    handlers.NewTossWeb(cfg.TossWebSession, cfg.TossWebSessionError),
		RustEngine: envDefault("RUST_ENGINE_URL", "http://core-engine:2998"),
		// tradingagents-web API는 WEB_BASE_PATH=/agents 로 내부 마운트되므로 접두사 포함이 기본값.
		TradingAgents:      envDefault("TRADINGAGENTS_WEB_URL", "http://tradingagents-web:2999/agents"),
		ContextService:     envDefault("CONTEXT_SERVICE_URL", "http://context-service:8003"),
		LSCoordinator:      envDefault("LS_COORDINATOR_URL", "http://ls-coordinator:2996"),
		LSMarketFeed:       envDefault("LS_MARKET_FEED_URL", "http://ls-market-feed:8010"),
		DataRoot:           dataRoot,
		Operator:           handlers.NewOperatorControl(operatorTokenFile, dataRoot),
		CredentialRecorder: credentialRecorder,
		VISnapshots:        handlers.NewVISnapshotVerifier(),
	}
	deps.RetainedHistory = handlers.NewRetainedHistoryReader(deps.RustEngine)
	deps.LastKnownQuotes = marketdata.NewLastKnownReader(envDefault("LAST_KNOWN_QUOTES_DIR", filepath.Join(dataRoot, "shared", "last-known-quotes")))
	portfolioKeyFile := envDefault("PORTFOLIO_ACCOUNT_HMAC_KEY_FILE", "/run/secrets/api-gateway/portfolio-account-hmac-key")
	if err := handlers.ConfigurePortfolio(deps, portfolioKeyFile); err != nil {
		log.Printf("portfolio snapshots unavailable until HMAC key is provisioned: %v", err)
	}
	deps.ProductMarketData = handlers.NewProductMarketDataAdapter(deps)
	// SPLIT-P3K3: KIS-only display reader; never the Rust candle endpoint.
	deps.HistoricalProductMarket = handlers.NewHistoricalProductMarketReader(deps)
	deps.Trends = handlers.NewMarketTrendRecorder(deps)
	deps.Trends.Start()
	deps.InvestorKIS = handlers.NewKISInvestorRecorder(deps)
	deps.InvestorKIS.Start()
	deps.MarketCalendar = handlers.NewMarketCalendarService(deps)
	wtsCalendar := handlers.NewWTSCalendar(deps.DataRoot)
	deps.WTSCalendar = wtsCalendar
	wtsCalendar.Start(deps)
	deps.OrderAuthority = &handlers.OrderAuthority{Calendar: wtsCalendar, Membership: &handlers.NxtOrderMembership{}}
	deps.OrderAuthority.Membership.Start(deps)

	// Optional LS realtime market-data bus (Redis). Nil when REDIS_URL is unset so
	// the gateway keeps working KIS-only.
	if mdClient, mdErr := marketdata.New(os.Getenv("REDIS_URL")); mdErr != nil {
		log.Printf("market-data bus disabled: %v", mdErr)
	} else if mdClient != nil {
		deps.MarketData = mdClient
		deps.CandleBatchReader = mdClient
		log.Printf("market-data bus (Redis) enabled: %s", os.Getenv("REDIS_URL"))
	}
	deps.CandleBatchPolicy = handlers.CandleBatchPolicyFromEnv()
	deps.RetiredRoutes = handlers.NewRetiredRoutes(os.Getenv("GATEWAY_UNUSED_TR_ROUTES"), dataRoot)
	defer deps.RetiredRoutes.Close()

	app := fiber.New(gatewayFiberConfig())

	app.Use(handlers.StandardizeHTTPErrors)
	app.Use(recover.New())
	deps.WebSessions = handlers.NewWebSessions(deps.Operator, os.Getenv("WTS_PUBLIC_ORIGIN"))
	handlers.RegisterWebSessions(app, deps)
	app.Use(logger.New())
	registerObservedUnusedTRRoutes(app, deps)
	app.Use(gatewayCORS())
	app.Use(handlers.RejectLegacyTradeMode)
	app.Use(handlers.RejectDisplayAcquisition)
	handlers.ConfigureN18(deps)
	handlers.RegisterN18Internal(app, deps)
	handlers.RegisterWTSStockInfoInternal(app, deps)
	// F2-1: 코어 전용 체결통보 SSE — /api 밖, HMAC(FILL_STREAM_SECRET_FILE).
	handlers.ConfigureFillStream(deps)
	handlers.RegisterFillStreamInternal(app, deps)
	handlers.RegisterOrderInputInternal(app, deps)
	handlers.RegisterHealth(app, deps, cfg != nil)
	app.Get("/metrics", func(c *fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, "text/plain; version=0.0.4; charset=utf-8")
		return c.SendString(kisClient.Metrics())
	})

	api := app.Group("/api")
	handlers.RegisterChartCache(api, deps)
	handlers.RegisterMarketCalendarQuery(api, deps)
	// No-token reads: the page/public projections (public-performance, snapshots,
	// overview, performance), the Toss web status GET, pricing settings, the
	// watch-bot order cost schedule (AU-W-COST) and the computation-only
	// projection POST. Every mutation remains behind operator auth and a
	// one-shot challenge.
	handlers.RegisterPortfolioPublic(api.Group("/portfolio"), deps)
	handlers.RegisterPortfolio(api.Group("/portfolio", deps.Operator.RequireOperator), deps)
	handlers.RegisterAuth(api.Group("/auth"), deps)
	domesticStock := api.Group("/domestic-stock")
	handlers.RegisterMarket(domesticStock.Group("/quote"), deps)
	domesticOrder := domesticStock.Group("/order", handlers.RequireExecutionProvider(deps))
	handlers.RegisterOrders(domesticOrder, deps)
	domesticAccount := domesticStock.Group("/account", handlers.RequireExecutionProvider(deps))
	handlers.RegisterAccount(domesticAccount, deps)
	overseasStock := api.Group("/overseas-stock")
	handlers.RegisterOverseasBrokerCapabilities(overseasStock, deps)
	handlers.RegisterOverseasQuoteCustom(overseasStock.Group("/quote"), deps)
	handlers.RegisterOverseasStockQuoteGenerated(overseasStock.Group("/quote"), deps)
	overseasOrder := overseasStock.Group("/order", handlers.RequireExecutionProvider(deps))
	handlers.RegisterOverseasStockOrderGenerated(overseasOrder, deps)
	overseasAccount := overseasStock.Group("/account", handlers.RequireExecutionProvider(deps))
	handlers.RegisterOverseasStockAccountGenerated(overseasAccount, deps)
	registerUnusedTRRoutes(api, deps)
	handlers.RegisterProductMarketData(api.Group("/market-data"), deps)
	handlers.RegisterStrategies(api.Group("/strategies"), deps)
	handlers.RegisterAutoTrading(api.Group("/auto-trading"), deps)
	handlers.RegisterFiles(api.Group("/files"), deps)
	handlers.RegisterSymbols(api.Group("/symbols"), deps)
	handlers.RegisterMarketTrends(api.Group("/markets"), deps)
	handlers.RegisterMarketRedis(api.Group("/markets/realtime"), deps)
	// 미장(해외주식) 차트 — LS g3203/g3204를 코어엔진 경유로. 기존 KIS 해외 차트
	// 라우트와 나란히 추가되는 경로다(프론트 전환은 다음 라운드).
	handlers.RegisterOverseasChart(api.Group("/markets/overseas"), deps)
	handlers.RegisterSessionAuthority(api.Group("/markets"), deps)
	handlers.RegisterExecution(api.Group("/execution"), deps)
	handlers.RegisterWorkspaceState(api.Group("/workspace"), deps)
	handlers.RegisterTradingAgents(api.Group("/trading-agents"), deps)
	handlers.RegisterContextService(api.Group("/context"), deps)
	handlers.RegisterOps(api.Group("/ops"), deps)
	handlers.RegisterBrokerReconnect(api.Group("/brokers"), deps)
	handlers.RegisterSystem(api.Group("/system"), deps, cfg != nil)
	// Authentication is installed on the entire operator group once. Handlers
	// below it cannot accidentally expose a mutation or manual credential probe.
	handlers.RegisterSystemOps(api.Group("/system/ops", deps.Operator.RequireOperator), deps)

	// Core-owned ingestion writer provider adapters. These are service-private
	// read-only market-data routes and never live below /api.
	handlers.RegisterWTSHistory(app.Group("/internal/candle-ingestion"), deps)

	// WebSocket bridge — registered on the root app (path includes /api/ws).
	handlers.RegisterWS(app, deps)

	// Catch-all proxy: anything under /api/engine/* goes straight to Rust.
	app.All("/api/engine/*", func(c *fiber.Ctx) error {
		path := c.Path()[len("/api/engine"):]
		if path == "" {
			path = "/"
		}
		return forwardEngine(c, deps.RustEngine, path)
	})

	// Daily pre-open reconnect of non-KIS broker tokens (kiwoom/ls/toss). KIS
	// self-manages its token, so it is intentionally excluded.
	handlers.StartBrokerReconnectScheduler(deps)
	handlers.StartPortfolioAutomation(deps)

	port := envDefault("PORT", "2997")
	log.Printf("Starting Go API Gateway on :%s", port)
	log.Printf("  RUST_ENGINE_URL=%s", deps.RustEngine)
	log.Printf("  TRADINGAGENTS_WEB_URL=%s", deps.TradingAgents)
	log.Printf("  CONTEXT_SERVICE_URL=%s", deps.ContextService)
	log.Printf("  LS_COORDINATOR_URL=%s", deps.LSCoordinator)
	log.Printf("  DATA_ROOT=%s", deps.DataRoot)
	if deps.Operator.Available() {
		log.Printf("  operator control: enabled (startup-loaded; rotation requires restart)")
	} else {
		log.Printf("  operator control: unavailable (protected mutations fail closed)")
	}
	if cfg == nil {
		log.Printf("  config: NOT LOADED — only health & cached endpoints work")
	}
	go func() {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
		defer signal.Stop(stop)
		<-stop
		_ = app.Shutdown()
	}()
	if err := app.Listen(":" + port); err != nil {
		deps.RetiredRoutes.Close()
		log.Fatal(err)
	}
}

func gatewayFiberConfig() fiber.Config {
	return fiber.Config{
		// Request metadata can outlive the handler in workers and cache entries.
		Immutable:   true,
		AppName:     "open-trading-api gateway",
		ReadTimeout: 30 * time.Second,
		// 실시간 시세·호가·투자자 SSE는 장중 내내 열린다. 전역 WriteTimeout을
		// 30초로 두면 heartbeat가 정상이어도 fasthttp가 본문을 강제로 끊어
		// 브라우저가 REST fallback/reconnect를 반복한다. 개별 상류 REST 호출의
		// timeout은 handlers의 HTTP client에서 별도로 제한한다.
		WriteTimeout:          0,
		DisableStartupMessage: false,
	}
}

func gatewayCORS() fiber.Handler {
	return cors.New(cors.Config{
		AllowOrigins:     "*",
		AllowMethods:     "GET,POST,PUT,DELETE,PATCH,OPTIONS",
		AllowHeaders:     "Origin,Content-Type,Accept,Authorization,X-User-Id,X-Trade-Mode,X-Execution-Broker,X-Execution-Profile",
		AllowCredentials: false,
	})
}

func registerObservedUnusedTRRoutes(app *fiber.App, deps *handlers.Deps) {
	if deps.RetiredRoutes.Mode() != "observe" {
		return
	}
	// LS routes need the same CORS/legacy gates because they run before the
	// catch-all. Retired routes intentionally do not run those gates.
	api := app.Group("/api")
	handlers.RegisterLSFutureMarketData(
		api.Group("/domestic-fo/quote", onlyLSPath("/api/domestic-fo/quote/ls-summary", gatewayCORS()), onlyLSPath("/api/domestic-fo/quote/ls-summary", handlers.RejectLegacyTradeMode)),
		api.Group("/overseas-fo/quote", onlyLSPath("/api/overseas-fo/quote/ls-proxy/", gatewayCORS()), onlyLSPath("/api/overseas-fo/quote/ls-proxy/", handlers.RejectLegacyTradeMode)), deps,
	)
	for _, group := range []string{"domestic-bond", "domestic-fo", "overseas-fo", "elw", "etfetn"} {
		app.All("/api/"+group+"/*", deps.RetiredRoutes.Handler(group))
	}
}

func onlyLSPath(path string, next fiber.Handler) fiber.Handler {
	return func(c *fiber.Ctx) error {
		// Fiber matches using a case-folded path without trailing slashes
		// unless these routing options are enabled. Ctx.Path() is unmodified.
		config := c.App().Config()
		actual := c.Path()
		expected := path
		if !config.CaseSensitive {
			actual = strings.ToLower(actual)
			expected = strings.ToLower(expected)
		}
		if !config.StrictRouting {
			actual = strings.TrimRight(actual, "/")
		}
		if (!strings.HasSuffix(expected, "/") && actual == expected) || (strings.HasSuffix(expected, "/") && strings.HasPrefix(actual, expected) && len(actual) > len(expected) && !strings.Contains(actual[len(expected):], "/")) {
			return next(c)
		}
		return c.Next()
	}
}

// This call sequence is the pre-switch registration order in register mode.
func registerUnusedTRRoutes(api fiber.Router, deps *handlers.Deps) {
	if deps.RetiredRoutes.Mode() != "register" {
		return
	}
	domesticBond := api.Group("/domestic-bond")
	handlers.RegisterDomesticBondQuoteGenerated(domesticBond.Group("/quote"), deps)
	handlers.RegisterDomesticBondOrderGenerated(domesticBond.Group("/order", handlers.RequireExecutionProvider(deps)), deps)
	handlers.RegisterDomesticBondAccountGenerated(domesticBond.Group("/account", handlers.RequireExecutionProvider(deps)), deps)
	domesticFO := api.Group("/domestic-fo")
	overseasFO := api.Group("/overseas-fo")
	handlers.RegisterLSFutureMarketData(domesticFO.Group("/quote"), overseasFO.Group("/quote"), deps)
	handlers.RegisterDomesticFutureoptionQuoteGenerated(domesticFO.Group("/quote"), deps)
	handlers.RegisterDomesticFutureoptionOrderGenerated(domesticFO.Group("/order", handlers.RequireExecutionProvider(deps)), deps)
	handlers.RegisterDomesticFutureoptionAccountGenerated(domesticFO.Group("/account", handlers.RequireExecutionProvider(deps)), deps)
	handlers.RegisterOverseasFutureoptionQuoteGenerated(overseasFO.Group("/quote"), deps)
	handlers.RegisterOverseasFutureoptionOrderGenerated(overseasFO.Group("/order", handlers.RequireExecutionProvider(deps)), deps)
	handlers.RegisterOverseasFutureoptionAccountGenerated(overseasFO.Group("/account", handlers.RequireExecutionProvider(deps)), deps)
	elw := api.Group("/elw")
	handlers.RegisterElwQuoteGenerated(elw.Group("/quote"), deps)
	etfetn := api.Group("/etfetn")
	handlers.RegisterEtfetnQuoteGenerated(etfetn.Group("/quote"), deps)
}

func envDefault(key, def string) string {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	return v
}

func defaultDataRoot() string {
	if v := os.Getenv("DATA_ROOT"); v != "" {
		return v
	}
	if err := os.MkdirAll("/app/data", 0o755); err == nil {
		return "/app/data"
	}
	// Local services share the open-trading-api state root.
	if _, err := os.Stat("../api-gateway-go/go.mod"); err == nil {
		return filepath.Clean("../.data")
	}
	return filepath.Clean(".data")
}

// forwardEngine is a tiny pass-through proxy used by /api/engine/*.
func forwardEngine(c *fiber.Ctx, base, path string) error {
	if base == "" {
		return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{"error": "no upstream"})
	}
	url := base + path
	if q := c.Request().URI().QueryString(); len(q) > 0 {
		url += "?" + string(q)
	}
	c.Request().Header.Set(fiber.HeaderHost, "")
	return c.Redirect(url, fiber.StatusTemporaryRedirect)
}
