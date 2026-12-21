package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	viProbeReactiveFileMaxBytes = 64 << 10
	viProbeReactiveFileMaxCodes = 4000
	viProbeReactiveGrace        = 90 * time.Second
)

// VIProbeReactiveConfig is the D543 reactive (KRX VI triggered) read-only VI
// probe. The zero value is disabled; file/all are only selected explicitly.
type VIProbeReactiveConfig struct {
	Mode        string // "" off | "file" | "all"
	Codes       map[string]bool
	MaxSymbols  int
	HoldSeconds int
	UntilHHMM   int // KST HHMM hardstop
	DailyMax    int
}

func (c VIProbeReactiveConfig) Enabled() bool {
	return c.Mode == "file" || c.Mode == "all"
}

func defaultVIProbeReactiveConfig(mode string) VIProbeReactiveConfig {
	return VIProbeReactiveConfig{Mode: mode, MaxSymbols: 2, HoldSeconds: 300, UntilHHMM: 1030, DailyMax: 20}
}

func viProbeReactiveOff(format string, args ...any) VIProbeReactiveConfig {
	log.Printf("LS_FEED_VI_PROBE_REACTIVE: "+format+" — reactive VI probe disabled", args...)
	return VIProbeReactiveConfig{}
}

func parseVIProbeReactiveIntEnv(key string, def, minValue, maxValue int) (int, string) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def, ""
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minValue || n > maxValue {
		return 0, fmt.Sprintf("%s=%q invalid (want %d..%d)", key, raw, minValue, maxValue)
	}
	return n, ""
}

func parseVIProbeReactiveUntilEnv(key string, def int) (int, string) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def, ""
	}
	if len(raw) != 4 {
		return 0, fmt.Sprintf("%s=%q invalid (want HHMM 0901..1530)", key, raw)
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, fmt.Sprintf("%s=%q invalid (want HHMM 0901..1530)", key, raw)
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 901 || n > 1530 || n%100 >= 60 {
		return 0, fmt.Sprintf("%s=%q invalid (want HHMM 0901..1530)", key, raw)
	}
	return n, ""
}

func loadVIProbeReactiveCodes(path string) (map[string]bool, string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, "LS_FEED_VI_PROBE_REACTIVE_CODES_FILE is required in file mode"
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Sprintf("codes file unavailable: %v", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, viProbeReactiveFileMaxBytes+1))
	if err != nil {
		return nil, fmt.Sprintf("codes file read failed: %v", err)
	}
	if len(data) > viProbeReactiveFileMaxBytes {
		return nil, fmt.Sprintf("codes file exceeds %d bytes", viProbeReactiveFileMaxBytes)
	}
	codes := map[string]bool{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !validKRCode(line) {
			return nil, fmt.Sprintf("codes file line %d is not a 6-character code", i+1)
		}
		codes[line] = true
		if len(codes) > viProbeReactiveFileMaxCodes {
			return nil, fmt.Sprintf("codes file exceeds %d codes", viProbeReactiveFileMaxCodes)
		}
	}
	if len(codes) == 0 {
		return nil, "codes file has no codes"
	}
	return codes, ""
}

func loadVIProbeReactiveConfig() VIProbeReactiveConfig {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("LS_FEED_VI_PROBE_REACTIVE")))
	if raw == "" || raw == "0" {
		return VIProbeReactiveConfig{}
	}
	if raw != "file" && raw != "all" {
		return viProbeReactiveOff("invalid mode %q (want unset, 0, file or all)", raw)
	}
	cfg := defaultVIProbeReactiveConfig(raw)
	var reason string
	if cfg.MaxSymbols, reason = parseVIProbeReactiveIntEnv("LS_FEED_VI_PROBE_REACTIVE_MAX_SYMBOLS", cfg.MaxSymbols, 1, 3); reason != "" {
		return viProbeReactiveOff("%s", reason)
	}
	if cfg.HoldSeconds, reason = parseVIProbeReactiveIntEnv("LS_FEED_VI_PROBE_REACTIVE_HOLD_SECONDS", cfg.HoldSeconds, 30, 600); reason != "" {
		return viProbeReactiveOff("%s", reason)
	}
	if cfg.UntilHHMM, reason = parseVIProbeReactiveUntilEnv("LS_FEED_VI_PROBE_REACTIVE_UNTIL", cfg.UntilHHMM); reason != "" {
		return viProbeReactiveOff("%s", reason)
	}
	if cfg.DailyMax, reason = parseVIProbeReactiveIntEnv("LS_FEED_VI_PROBE_REACTIVE_DAILY_MAX", cfg.DailyMax, 1, 40); reason != "" {
		return viProbeReactiveOff("%s", reason)
	}
	if raw == "file" {
		codes, reason := loadVIProbeReactiveCodes(os.Getenv("LS_FEED_VI_PROBE_REACTIVE_CODES_FILE"))
		if reason != "" {
			return viProbeReactiveOff("%s", reason)
		}
		cfg.Codes = codes
	}
	return cfg
}

func logVIProbeReactiveStart(cfg VIProbeReactiveConfig) {
	if !cfg.Enabled() {
		return
	}
	codes := strconv.Itoa(len(cfg.Codes))
	if cfg.Mode == "all" {
		codes = "all"
	}
	log.Printf("ls-market-feed: DIAGNOSTIC READ-ONLY REACTIVE VI PROBE ACTIVE (D543): mode=%s codes=%s max_symbols=%d hold_seconds=%d until=%04d daily_max=%d — entry_safety/bot-demand/order paths untouched",
		cfg.Mode, codes, cfg.MaxSymbols, cfg.HoldSeconds, cfg.UntilHHMM, cfg.DailyMax)
}

// parseVIProbeDateKey accepts only a valid calendar date "YYYYMMDD" (D563).
// Empty/whitespace is silently off; any other malformed value logs a warning
// and fails closed off.
func parseVIProbeDateKey(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	valid := len(s) == 8
	if valid {
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				valid = false
				break
			}
		}
	}
	if valid {
		if _, _, _, ok := parseYYYYMMDD(s); !ok {
			valid = false
		} else if _, err := time.Parse("20060102", s); err != nil {
			valid = false
		}
	}
	if !valid {
		log.Printf("LS_FEED_VI_PROBE_DATE_KEY=%q invalid (want valid calendar YYYYMMDD) — date-key VI probe disabled", s)
		return ""
	}
	return s
}

func logVIProbeDateKeyStart(dateKey string) {
	if dateKey == "" {
		return
	}
	log.Printf("ls-market-feed: DIAGNOSTIC READ-ONLY DATE-KEY VI PROBE ACTIVE (D563): date_key=%s — entry_safety/bot-demand/order paths untouched", dateKey)
}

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
	VIProbeSymbols  []string
	VIProbeReactive VIProbeReactiveConfig
	// VIProbeDateKey is the D563 diagnostic date-key VI subscription key
	// (YYYYMMDD) for H0NXVIC0/H0UNVIC0. Empty means off.
	VIProbeDateKey string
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
	cfg.VIProbeReactive = loadVIProbeReactiveConfig()
	cfg.VIProbeDateKey = parseVIProbeDateKey(os.Getenv("LS_FEED_VI_PROBE_DATE_KEY"))
	if cfg.VIProbeDateKey != "" {
		logVIProbeDateKeyStart(cfg.VIProbeDateKey)
	}
	cfg.KISRESTURL, cfg.KISWSURL, cfg.KISKeys = kisConfigFromEnv()
	cfg.KISHTSID = strings.TrimSpace(os.Getenv("KIS_HTS_ID"))
	return cfg
}

// Enabled reports whether the mandatory central egress boundary is configured.
func (c Config) Enabled() bool { return coordinatorBase() != "" }
