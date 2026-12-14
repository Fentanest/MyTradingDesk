package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config is the environment-driven configuration for the feed.
type Config struct {
	WSURL            string
	RedisURL         string
	Markets          []string
	Subscribe        []string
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
	// LS 장운영정보(JIF)·VI(VI_/NVI/UVI)·투자자 매매추이(BMT/UBT/NBT)는 등록하지
	// 않는다(U20·U21, 2026-10-04 사용자 결정). 시장 단위 장운영·VI 는 한투
	// H0ST/NX/UNMKO0·H0ST/NX/UNVIC0(kis_entry_gate.go)만 md:market-status·md:vi 에 쓴다.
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
	IndexObservationDir   string
	SocketJournalDir      string
	SocketJournalDays     int
	SocketJournalMaxBytes int64
	// KIS realtime (F1 B, kis_ws.go). KISKeys holds secrets and is never logged.
	KISRESTURL     string
	KISWSURL       string
	KISKeys        []kisKey
	KISHTSID       string // execution notice subscription key; never log
	FillBudgetMode string // legacy (default) | f2; controls order-key capacity and yield
	// GatewayInternalURL is the compose-internal gateway base. The NXT
	// representative store uses its fixed CTPF1002R bridge (kis_nxt_representatives.go).
	GatewayInternalURL string
	// VIProbeSymbols is the D543 diagnostic read-only VI probe (kis_vi_probe.go).
	VIProbeSymbols []string
}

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

// auctionIndicationEnabled keeps the default on (unset/empty/whitespace), an
// explicit case-insensitive "on" on, and every other value fail-closed off.
func auctionIndicationEnabled(raw string) bool {
	raw = strings.TrimSpace(raw)
	return raw == "" || strings.EqualFold(raw, "on")
}

// LoadConfig reads the configuration from the environment.
func LoadConfig() Config {
	cfg := Config{
		WSURL:                 env("LS_PROD_WS_URL", "wss://openapi.ls-sec.co.kr:9443/websocket"),
		RedisURL:              env("REDIS_URL", "redis://redis:6379/0"),
		Markets:               csv(env("LS_FEED_MARKETS", "kospi,kosdaq")),
		Subscribe:             csv(env("LS_FEED_SUBSCRIBE", "trade,quote")),
		WatchlistRoot:         env("LS_FEED_WATCHLIST_ROOT", "/app/data/shared/market-trends/watchlists"),
		WatchlistPollSec:      envInt("LS_FEED_WATCHLIST_POLL_SECONDS", 15),
		BotDemandPath:         env("LS_FEED_BOT_DEMAND_PATH", defaultBotDemandPath),
		AssignmentPath:        env("LS_FEED_ASSIGNMENT_PATH", defaultAssignmentPath),
		DeskDemandPath:        defaultDeskDemandPath,
		AuctionIndication:     auctionIndicationEnabled(env("FEED_AUCTION_INDICATION", "")),
		OverseasUniverse:      strings.ToLower(strings.TrimSpace(env("LS_FEED_OVERSEAS_UNIVERSE", "manifest"))),
		DataRoot:              env("LS_FEED_DATA_ROOT", "/app/data/shared/catalog/us"),
		OverseasSecurityTypes: csvUpper(env("LS_FEED_OVERSEAS_SECURITY_TYPES", "2,3")),
		// Default domestic axis for the legacy Redis mirror and v1 demand.
		// Explicit registrations select their own KRX, NXT or unified TR.
		FeedMode:          strings.ToLower(strings.TrimSpace(env("LS_FEED_MARKET_MODE", "unified"))),
		IncludeNoncommon:  envBool("LS_FEED_INCLUDE_NONCOMMON", true),
		RegisterIntervalM: envInt("LS_FEED_REGISTER_INTERVAL_MS", 30),
		HealthPort:        envInt("LS_FEED_HEALTH_PORT", 8010),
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
		GatewayInternalURL:  env("API_GATEWAY_INTERNAL_URL", ""),
	}
	cfg.SocketJournalDir = env("LS_FEED_SOCKET_JOURNAL_DIR", filepath.Join(cfg.IndexObservationDir, "socket-journal"))
	cfg.SocketJournalDays = max(1, envInt("LS_FEED_SOCKET_JOURNAL_DAYS", 60))
	cfg.SocketJournalMaxBytes = int64(max(1, envInt("LS_FEED_SOCKET_JOURNAL_MAX_BYTES", 64<<20)))
	cfg.VIProbeSymbols = parseVIProbeSymbols(os.Getenv("LS_FEED_VI_PROBE_SYMBOLS"))
	cfg.KISRESTURL, cfg.KISWSURL, cfg.KISKeys = kisConfigFromEnv()
	cfg.KISHTSID = strings.TrimSpace(os.Getenv("KIS_HTS_ID"))
	return cfg
}

// Enabled reports whether the mandatory central egress boundary is configured.
func (c Config) Enabled() bool { return coordinatorBase() != "" }
