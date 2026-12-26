package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/redis/go-redis/v9"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

const krIndexStreamPath = "/api/markets/realtime/index-stream"

// krIndexRedisDB 는 이 시험만 쓰는 데이터베이스다. gateway 스위트는
// REDIS_TEST_URL 의 DB 15 를 패키지들이 동시에 공유한다 — marketdata 의
// N14-E0 측정은 실행 내내 200개 캔들 키 + md:feed:status 를 들고 있고,
// DB 14 는 opt-in N14-R13 gate 몫이다. 아래 "빈 DB" 전제는 실제로 비어 있는
// DB 에서만 성립하므로 전제를 약화하지 않고 DB 를 분리한다.
const krIndexRedisDB = 13

// krIndexTestRedisURL 은 공유 시험 서버에서 이 시험 전용 DB 를 가리키는 URL 이다.
func krIndexTestRedisURL(t *testing.T) string {
	t.Helper()
	parsed, err := url.Parse(testkit.RedisURL(t))
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + strconv.Itoa(krIndexRedisDB)
	return parsed.String()
}

func TestKRIndexStreamRequestValidation(t *testing.T) {
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), &Deps{})
	for _, tc := range []struct {
		query  string
		status int
	}{
		{"?upcodes=999", http.StatusBadRequest},
		{"", http.StatusServiceUnavailable},
	} {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, krIndexStreamPath+tc.query, nil))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatalf("%s returned %d, want %d", tc.query, resp.StatusCode, tc.status)
		}
	}
}

func TestKRIndexStreamRedis(t *testing.T) {
	url := krIndexTestRedisURL(t)
	options := mustRedisOptions(t, url)
	if options.DB != krIndexRedisDB {
		t.Fatalf("KR index test must use its own database %d: got %d", krIndexRedisDB, options.DB)
	}
	if strings.HasSuffix(options.Addr, ":6416") {
		t.Fatal("test requires a dynamically allocated Redis port")
	}
	md, err := marketdata.New(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = md.Close() })
	rdb := redis.NewClient(options)
	t.Cleanup(func() { _ = rdb.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if count, err := rdb.DBSize(ctx).Result(); err != nil || count != 0 {
		t.Fatalf("test requires an empty isolated Redis database: keys=%d err=%v", count, err)
	}
	open := func(t *testing.T, query string) *bufio.Reader {
		t.Helper()
		app, _, clock, cookie := webStreamFixture(t)
		RegisterMarketRedis(app.Group("/api/markets/realtime"), &Deps{MarketData: md, SSEHeartbeat: 100 * time.Millisecond})
		base := webStreamServer(t, app)
		req, err := http.NewRequest(http.MethodGet, base+krIndexStreamPath+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Cookie", cookie)
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			resp.Body.Close()
			endWebStreamSession(t, "logout", app, clock, cookie)
		})
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store, no-transform" ||
			resp.Header.Get("X-Accel-Buffering") != "no" || resp.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("status=%v headers=%v", resp.StatusCode, resp.Header)
		}
		reader := bufio.NewReader(resp.Body)
		if frame := readWebSSEFrame(t, reader); frame != ": connected\n\n" {
			t.Fatalf("unexpected stream start: %q", frame)
		}
		return reader
	}
	readIndex := func(t *testing.T, reader *bufio.Reader) marketdata.KRIndexTick {
		t.Helper()
		const prefix = "event: index\ndata: "
		for {
			frame := readWebSSEFrame(t, reader)
			if strings.HasPrefix(frame, "event: hb\n") {
				continue // the short test heartbeat is not an index payload
			}
			var tick marketdata.KRIndexTick
			if !strings.HasPrefix(frame, prefix) {
				t.Fatalf("expected index event, got %q", frame)
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(frame, prefix)), &tick); err != nil {
				t.Fatal(err)
			}
			return tick
		}
	}
	t.Run("empty Redis sends heartbeat only", func(t *testing.T) {
		if frame := readWebSSEFrame(t, open(t, "")); !strings.HasPrefix(frame, "event: hb\ndata: ") {
			t.Fatalf("empty Redis emitted %q", frame)
		}
	})
	t.Run("snapshot then live tick", func(t *testing.T) {
		t.Cleanup(func() { rdb.Del(context.Background(), "md:index:kr:001", "md:index:kr:101", "md:index:kr:301") })
		if err := rdb.HSet(ctx, "md:index:kr:001",
			"kind", "index", "market", "kr", "upcode", "001", "index_id", "kospi", "code", "0001",
			"source", "ls", "tr_cd", "IJ_", "tz", "Asia/Seoul",
			"price", "3821.25", "change", "-3.20", "change_pct", "-0.08", "sign", "5",
			"provider_time", "091502", "received_at", "2026-12-01T00:15:02.123Z", "recv_ts", "1796084102123",
		).Err(); err != nil {
			t.Fatal(err)
		}
		if err := rdb.HSet(ctx, "md:index:kr:101", "upcode", "101", "price", "0").Err(); err != nil {
			t.Fatal(err)
		}
		if err := rdb.Set(ctx, "md:index:kr:301", "corrupt non-hash", 0).Err(); err != nil {
			t.Fatal(err)
		}
		reader := open(t, "?upcodes=001,101,301")
		want := marketdata.KRIndexTick{
			Kind: "index", Market: "kr", Upcode: "001", IndexID: "kospi", Code: "0001",
			Source: "ls", TrCd: "IJ_", TZ: "Asia/Seoul", Price: 3821.25, Change: "-3.20",
			ChangePct: "-0.08", Sign: "5", ProviderTime: "091502",
			ReceivedAt: "2026-12-01T00:15:02.123Z", RecvTS: 1796084102123, EventKind: "snapshot",
		}
		if snap := readIndex(t, reader); snap != want {
			t.Fatalf("snapshot=%+v, want %+v", snap, want)
		}
		if err := rdb.Publish(ctx, "md:indextick:kr:001",
			`{"upcode":"001","price":"3820","received_at":"2026-12-01T00:15:02.122Z"}`).Err(); err != nil {
			t.Fatal(err)
		}
		if err := rdb.Publish(ctx, "md:indextick:kr:301",
			`{"kind":"index","market":"kr","upcode":"301","index_id":"kosdaq","code":"1001","source":"ls","tr_cd":"IJ_","tz":"Asia/Seoul","price":"924.11","change":"4.25","change_pct":"0.46","sign":"2","provider_time":"091503","received_at":"2026-12-01T00:15:03.123Z","recv_ts":"1796084103123"}`).Err(); err != nil {
			t.Fatal(err)
		}
		want.Upcode, want.IndexID, want.Code, want.Price = "301", "kosdaq", "1001", 924.11
		want.Change, want.ChangePct, want.Sign = "4.25", "0.46", "2"
		want.ProviderTime, want.ReceivedAt, want.RecvTS = "091503", "2026-12-01T00:15:03.123Z", 1796084103123
		want.EventKind = "tick"
		if tick := readIndex(t, reader); tick != want {
			t.Fatalf("tick=%+v, want %+v", tick, want)
		}
	})
}
