package main

import (
	"os"
	"strconv"
	"strings"
)

// Config is the environment-driven configuration for the feed.
type Config struct {
	WSURL            string
	RedisURL         string
	Markets          []string
	Subscribe        []string
	OverseasSymbols  []string
	WatchlistRoot    string
	WatchlistPollSec int
	// 미장 전종목 유니버스. 자세한 근거는 universe_us.go 모듈 주석.
	//
	//	LS_FEED_OVERSEAS_UNIVERSE           "manifest"(기본) | "off"
	//	LS_FEED_DATA_ROOT                   us-symbols.json 이 있는 볼륨 루트
	//	LS_FEED_OVERSEAS_SECURITY_TYPES     "2"=주식 "3"=ETP. 빈 값 = 전부
	OverseasUniverse string
	// BotDemandPath is core-engine's watch-bot demand export (F1 A0-min).
	BotDemandPath string
	// AssignmentPath holds user moves of symbols between keys (F1 A1).
	AssignmentPath        string
	AuctionIndication     bool
	DeskDemandPath        string
	DataRoot              string
	OverseasSecurityTypes []string
	FeedMode              string // "unified" | "krx" | "nxt"
	IncludeNoncommon      bool
	RegisterIntervalM     int // ms between registrations per socket
	HealthPort            int
	// MarketStatus enables the JIF (장운영정보) realtime registration — a single
	// market-wide subscription (tr_key "0") that carries 사이드카(sidecar)/
	// 서킷브레이커(circuit breaker)/장상태 events for KOSPI/KOSDAQ. Published to
	// md:market-status. The "vi" kind is per-symbol only for KRX VI_; NVI/UVI
	// are one market-wide registration on the system shard.
	MarketStatus bool
	JIFInterp    MarketStatusInterp
	// Investor enables the 투자자 매매추이(BMT/UBT) 전용 샤드 — JIF 와 같은 시장 단위
	// TR 이라 심볼 단위 kinds 축(Subscribe = LS_FEED_SUBSCRIBE)에는 넣지 않는다.
	// 축을 섞으면 .env 에 명시된 LS_FEED_SUBSCRIBE 가 compose 기본값을 무력화하는
	// 기존 함정(vi 누락 사고)이 재발한다.
	//
	//	LS_FEED_INVESTOR               전용 샤드 on/off (기본 true)
	//	LS_FEED_INVESTOR_TARGETS       csv target id ({venue}:{market})
	//	LS_FEED_INVESTOR_VALUE_SCALE   원문(백만원) 유지 배율 (기본 1)
	//	LS_FEED_INVESTOR_VOLUME_SCALE  원문(천주) 유지 (기본 1)
	Investor            bool
	InvestorTargets     []string
	InvestorValueScale  int
	InvestorVolumeScale int
	// ReconnectEnabled / ReconnectAt drive a daily disconnect+reconnect (re-issue
	// the LS token, which expires ~07:00 KST, and rebuild every shard) shortly
	// before the open. ReconnectAt is "HH:MM" in KST. KIS is unaffected — this
	// service only talks to LS.
	ReconnectEnabled   bool
	ReconnectAt        string
	LastKnownQuotesDir string
	WriterAuthorityDir string
	WriterAuthorityUID int
	WriterAuthorityGID int
	WriterReceiptDir   string
	// IndexObservationDir is the narrow feed-owned durable sidecar for IJ_
	// measurement records. Its failure degrades only index observation; it must
	// not stop the existing realtime, candle, or order paths.
	IndexObservationDir string
	// KIS realtime (F1 B, kis_ws.go). KISKeys holds secrets and is never logged.
	KISRESTURL     string
	KISWSURL       string
	KISKeys        []kisKey
	KISHTSID       string // execution notice subscription key; never log
	FillBudgetMode string // legacy (default) | f2; controls order-key capacity and yield
}

const defaultOverseasSymbols = "NAS:AAPL,NAS:NVDA,NAS:MSFT,NAS:AMZN,NAS:META,NAS:GOOGL,NAS:AVGO,NAS:AMD,NAS:MU,NAS:SPCX,NAS:SNDK,NAS:TSLA,NAS:PLTR,NAS:QQQ,NAS:SOXX,NYS:KO,NYS:JPM,NYS:XOM,NYS:WMT,NYS:LLY,AMS:SPY,AMS:DIA,AMS:IWM"

func csv(v string) []string {
	out := []string{}
	for _, p := range strings.Split(v, ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func csvUpper(v string) []string {
	out := []string{}
	for _, p := range strings.Split(v, ",") {
		p = strings.ToUpper(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// LoadConfig reads the configuration from the environment.
func LoadConfig() Config {
	cfg := Config{
		WSURL:                 env("LS_PROD_WS_URL", "wss://openapi.ls-sec.co.kr:9443/websocket"),
		RedisURL:              env("REDIS_URL", "redis://redis:6379/0"),
		Markets:               csv(env("LS_FEED_MARKETS", "kospi,kosdaq")),
		Subscribe:             csv(env("LS_FEED_SUBSCRIBE", "trade,quote,vi")),
		OverseasSymbols:       csvUpper(env("LS_FEED_OVERSEAS_SYMBOLS", defaultOverseasSymbols)),
		WatchlistRoot:         env("LS_FEED_WATCHLIST_ROOT", "/app/data/shared/market-trends/watchlists"),
		WatchlistPollSec:      envInt("LS_FEED_WATCHLIST_POLL_SECONDS", 15),
		BotDemandPath:         env("LS_FEED_BOT_DEMAND_PATH", defaultBotDemandPath),
		AssignmentPath:        env("LS_FEED_ASSIGNMENT_PATH", defaultAssignmentPath),
		DeskDemandPath:        defaultDeskDemandPath,
		AuctionIndication:     strings.EqualFold(strings.TrimSpace(env("FEED_AUCTION_INDICATION", "off")), "on"),
		OverseasUniverse:      strings.ToLower(strings.TrimSpace(env("LS_FEED_OVERSEAS_UNIVERSE", "manifest"))),
		DataRoot:              env("LS_FEED_DATA_ROOT", "/app/data/shared/catalog/us"),
		OverseasSecurityTypes: csvUpper(env("LS_FEED_OVERSEAS_SECURITY_TYPES", "2,3")),
		// Realtime feed scope. "unified" (통합 US3/UH1 = KRX+NXT) recommended; "krx"
		// (S3_/K3_/H1_/HA_) or "nxt" (NS3/NH1). NXT/통합 need a market-prefixed tr_key
		// (N/U + code padded to 10) — see realtimeKey.
		FeedMode:          strings.ToLower(strings.TrimSpace(env("LS_FEED_MARKET_MODE", "unified"))),
		IncludeNoncommon:  envBool("LS_FEED_INCLUDE_NONCOMMON", true),
		RegisterIntervalM: envInt("LS_FEED_REGISTER_INTERVAL_MS", 30),
		HealthPort:        envInt("LS_FEED_HEALTH_PORT", 8010),
		MarketStatus:      envBool("LS_FEED_MARKET_STATUS", true),
		JIFInterp:         LoadMarketStatusInterp(),
		// 투자자 매매추이 전용 축(Subscribe 와 독립). 카탈로그에 없는 target id 는
		// SelectInvestorTargets 가 경고 후 버린다 — 추측한 tr_key 등록 방지.
		Investor:            envBool("LS_FEED_INVESTOR", true),
		InvestorTargets:     csv(env("LS_FEED_INVESTOR_TARGETS", defaultInvestorTargets)),
		InvestorValueScale:  envInt("LS_FEED_INVESTOR_VALUE_SCALE", 1),
		InvestorVolumeScale: envInt("LS_FEED_INVESTOR_VOLUME_SCALE", 1),
		// Shared with the gateway broker reconnect (BROKER_RECONNECT_*); the old
		// LS_FEED_RECONNECT_* names are still honored as a fallback.
		ReconnectEnabled:    envBool("BROKER_RECONNECT_ENABLED", envBool("LS_FEED_RECONNECT_ENABLED", true)),
		ReconnectAt:         env("BROKER_RECONNECT_AT", env("LS_FEED_RECONNECT_AT", "07:55")),
		LastKnownQuotesDir:  env("LAST_KNOWN_QUOTES_DIR", "/app/data/shared/last-known-quotes"),
		WriterAuthorityDir:  env("LS_FEED_AUTHORITY_DIR", "/app/data/authority"),
		WriterAuthorityUID:  envInt("LS_FEED_AUTHORITY_UID", 65532),
		WriterAuthorityGID:  envInt("LS_FEED_AUTHORITY_GID", 65532),
		WriterReceiptDir:    env("LS_FEED_WRITER_RECEIPT_DIR", "/app/data/shared/writer-authority"),
		IndexObservationDir: env("LS_FEED_INDEX_OBSERVATION_DIR", "/app/data/shared/index-observations"),
		FillBudgetMode:      strings.ToLower(strings.TrimSpace(env("FEED_FILL_BUDGET_MODE", "legacy"))),
	}
	cfg.KISRESTURL, cfg.KISWSURL, cfg.KISKeys = kisConfigFromEnv()
	cfg.KISHTSID = strings.TrimSpace(os.Getenv("KIS_HTS_ID"))
	return cfg
}

// Enabled reports whether the mandatory central egress boundary is configured.
func (c Config) Enabled() bool { return coordinatorBase() != "" }
