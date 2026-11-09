package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

// ── `error` / `empty_reason` 계약 ────────────────────────────────────────────
//
// 불변식: **`candles` 가 0행이면 `error` 와 `empty_reason` 중 적어도 하나는 비어
// 있지 않다.** 둘 다 비면 소비자는 "그 축에 봉이 없다"(참말)와 "아무도 안 알려줬다"
// (장애)를 구분할 수 없고, 안전한 쪽(축 폴백)을 택할 수밖에 없다 — 그게 곧
// NXT 탭에 통합/KRX 곡선이 그려지던 경로다(CLAUDE.md 11·12).
//
// 소비자 규칙은 배타가 아니라 **우선순위**다: `error` 가 있으면 폴백,
// 없고 `empty_reason` 만 있으면 폴백을 멈추고 고지. 미장 경로는 홉 실패 시 두
// 필드에 같은 사유를 싣는 계약이 이미 배포돼 있어(market_overseas_chart.go),
// "정확히 하나"로 못박으면 그쪽이 깨진다.

func seriesApp(engine string) *fiber.App {
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), &Deps{RustEngine: engine})
	return app
}

func seriesGet(t *testing.T, app *fiber.App, path string) map[string]any {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), -1)
	if err != nil {
		t.Fatalf("request %s failed: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("%s: bad json %q: %v", path, string(body), err)
	}
	return out
}

func assertEmptyContract(t *testing.T, path string, got map[string]any) {
	t.Helper()
	rows, _ := got["candles"].([]any)
	if len(rows) != 0 {
		return
	}
	errText, _ := got["error"].(string)
	reason, _ := got["empty_reason"].(string)
	if errText == "" && reason == "" {
		t.Fatalf("%s: 0행인데 error 도 empty_reason 도 비었다 — 계약 위반: %+v", path, got)
	}
}

// Public status is short; the original provider reason remains diagnostic.
func TestEmptySeriesReasonPassesThroughBothChartPaths(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p3cCacheWire(t, w, r, []chartCacheBar{}, "provider_not_provided")
	}))
	defer server.Close()
	app := seriesApp(server.URL)

	for _, path := range []string{
		"/api/markets/realtime/daily-candles/002990?market=NX&period=D&limit=6000",
		"/api/markets/realtime/minute-candles/002990?market=NX&period=3m&limit=20000",
	} {
		got := seriesGet(t, app, path)
		assertEmptyContract(t, path, got)
		if got["empty_reason"] != "공급사 데이터 없음" || got["provider_error_message"] != "provider_not_provided" {
			t.Fatalf("%s: 공개 상태 또는 원인 진단이 유실됨: %+v", path, got)
		}
		if got["empty_kind"] != "cache_unavailable" {
			t.Fatalf("%s: 기계 분기 어휘가 통과되지 않았다: %+v", path, got["empty_kind"])
		}
		if errText, _ := got["error"].(string); errText != "" {
			t.Fatalf("%s: 홉은 성공했는데 error 가 채워졌다: %q", path, errText)
		}
	}
}

// **분봉의 진짜 결함**: 코어엔진 장애가 사유 없이 0행으로 접혀, 화면에서 "이 축엔
// 봉이 없다"와 완전히 같아 보였다(응답에 `error` 키 자체가 없었다). 엔진을 죽여 놓고
// 여섯 실패 경로 중 둘(연결 거부·비2xx·파싱 실패)을 실제로 밟는다.
func TestEngineFailureIsNeverReportedAsAnEmptyAxis(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close() // 연결 거부

	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer broken.Close()

	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`not json at all`))
	}))
	defer garbage.Close()

	for _, engine := range []string{deadURL, broken.URL, garbage.URL, ""} {
		app := seriesApp(engine)
		for _, path := range []string{
			"/api/markets/realtime/daily-candles/002990?market=NX&period=D",
			"/api/markets/realtime/minute-candles/002990?market=NX&period=3m",
		} {
			got := seriesGet(t, app, path)
			assertEmptyContract(t, path, got)
			if errText, _ := got["error"].(string); errText == "" {
				t.Fatalf("engine=%q %s: 홉 실패인데 error 가 비었다: %+v", engine, path, got)
			}
			// 홉 실패는 언제나 `fetch_failed` — 프론트는 이 값에서만 축 폴백을
			// 계속한다(`axis_empty` 였다면 폴백이 멈춰 장애가 고지로 둔갑한다).
			if got["empty_kind"] != "fetch_failed" {
				t.Fatalf("engine=%q %s: 홉 실패의 empty_kind 가 %+v", engine, path, got["empty_kind"])
			}
		}
	}
}

// 축 신선도(`latest_bar_date`/`axis_stale_days`)도 통과시킨다. `count>0` 인데 계열이
// 얼어 있는 경우는 `empty_reason` 이 잡지 못하므로(0행이 아니다) 이 두 필드가
// 유일한 근거다 — 실측 nxt/D 비어있지-않은 1,903개 중 1,295개가 중앙값 45일 지연.
func TestCacheGapIsVisibleEvenWhenRowsExist(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p3cCacheWire(t, w, r, []chartCacheBar{p3cBar(time.Now().Add(-time.Minute).Unix(), 3, "Forming")}, "gap")
	}))
	defer server.Close()
	app := seriesApp(server.URL)
	for _, path := range []string{"/api/markets/realtime/daily-candles/000050?market=NX&period=D", "/api/markets/realtime/minute-candles/000050?market=NX&period=3m"} {
		got := seriesGet(t, app, path)
		if len(got["candles"].([]any)) != 1 || got["empty_reason"] != "" || got["provider_failure_reason"] != "일부 구간을 받지 못했습니다" || got["provider_error_class"] != "gap" || got["source"] != "history-cache:KIS" {
			t.Fatal(path, got)
		}
		row := asMap(asArray(got["candles"])[0])
		if parseFloat64Loose(row["c"]) != 70500 || parseFloat64Loose(row["v"]) != 3 {
			t.Fatal("received values changed", row)
		}
	}
}

func TestUnverifiedRowsStayAvailableOnBothChartRoutes(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p3cCacheWire(t, w, r, []chartCacheBar{p3cBar(time.Now().Add(-time.Minute).Unix(), 3, "Forming")}, "unverified")
	}))
	defer core.Close()
	app := seriesApp(core.URL)
	for _, path := range []string{"/api/markets/realtime/daily-candles/000050?market=NX&period=D", "/api/markets/realtime/minute-candles/000050?market=NX&period=3m"} {
		resp, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		rows := asArray(out["candles"])
		if resp.StatusCode != 200 || len(rows) != 1 || parseFloat64Loose(asMap(rows[0])["c"]) != 70500 || parseFloat64Loose(asMap(rows[0])["v"]) != 3 || out["provider_error_class"] != "unverified" || out["empty_reason"] != "" {
			t.Fatal(path, resp.StatusCode, out)
		}
	}
}
