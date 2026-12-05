package marketdata

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"testing"

	"github.com/redis/go-redis/v9"
)

// MarketdataTestRedisDB is this package's own test database. The gateway suite
// shares REDIS_TEST_URL DB 15 across packages that run in parallel: DB 13 is
// handlers/TestKRIndexStreamRedis, DB 14 is the opt-in N14-R13 gate, and DB 15
// is the handlers default. This package's fixtures (N14-E0 candles plus
// md:feed:status, axis candle keys, orderbooks) therefore use DB 12.
const MarketdataTestRedisDB = 12

// IsolatedTestRedisURL returns REDIS_TEST_URL redirected to MarketdataTestRedisDB.
// The input must stay the loopback DB 15 test server: anything else could make a
// test write to an operational Redis or to DB 0, so it is rejected instead of
// silently used.
func IsolatedTestRedisURL(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("REDIS_TEST_URL")
	if raw == "" {
		t.Skip("REDIS_TEST_URL is required for the isolated Redis tests")
	}
	isolated, err := isolatedRedisURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	return isolated
}

// isolatedRedisURL validates the shared test URL and moves only its database
// path, preserving host, port, credentials and query.
func isolatedRedisURL(raw string) (string, error) {
	options, err := redis.ParseURL(raw)
	if err != nil {
		return "", fmt.Errorf("REDIS_TEST_URL is invalid: %w", err)
	}
	host, _, err := net.SplitHostPort(options.Addr)
	if err != nil {
		return "", fmt.Errorf("REDIS_TEST_URL address is invalid: %w", err)
	}
	ip := net.ParseIP(host)
	if options.DB != 15 || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
		return "", fmt.Errorf("isolated Redis tests require REDIS_TEST_URL on loopback DB 15; got addr=%s db=%d", options.Addr, options.DB)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("REDIS_TEST_URL is invalid: %w", err)
	}
	parsed.Path = "/" + strconv.Itoa(MarketdataTestRedisDB)
	isolated := parsed.String()
	isolatedOptions, err := redis.ParseURL(isolated)
	if err != nil {
		return "", fmt.Errorf("isolated Redis URL is invalid: %w", err)
	}
	if isolatedOptions.DB != MarketdataTestRedisDB {
		return "", fmt.Errorf("isolated Redis URL must select DB %d; got %d", MarketdataTestRedisDB, isolatedOptions.DB)
	}
	return isolated, nil
}

func TestIsolatedTestRedisURLMovesOnlyTheDatabasePath(t *testing.T) {
	isolated, err := isolatedRedisURL("redis://user:testpass@127.0.0.1:6401/15?dial_timeout=5s")
	if err != nil {
		t.Fatal(err)
	}
	options, err := redis.ParseURL(isolated)
	if err != nil {
		t.Fatal(err)
	}
	if options.DB != MarketdataTestRedisDB {
		t.Fatalf("db=%d", options.DB)
	}
	if options.Addr != "127.0.0.1:6401" || options.Password != "testpass" || options.DialTimeout != 5_000_000_000 {
		t.Fatalf("host/credentials/query not preserved: %#v", options)
	}
}

func TestIsolatedTestRedisURLRejectsNonIsolatedServers(t *testing.T) {
	for _, raw := range []string{
		"redis://10.1.2.3:6401/15",        // not loopback
		"redis://127.0.0.1:6401/0",        // DB 0 instead of the shared DB 15
		"redis://127.0.0.1:6401/14",       // N14-R13 gate database
		"redis://127.0.0.1:6401",          // no database
		"redis://127.0.0.1:6401/15/extra", // not a database path
	} {
		if _, err := isolatedRedisURL(raw); err == nil {
			t.Fatalf("%s must be rejected", raw)
		}
	}
}

func TestIsolatedTestRedisURLSkipsWithoutEnv(t *testing.T) {
	t.Setenv("REDIS_TEST_URL", "")
	if ok := t.Run("unset", func(t *testing.T) { IsolatedTestRedisURL(t) }); !ok {
		t.Fatal("isolated helper must skip when REDIS_TEST_URL is unset")
	}
}
