package handlers

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	testChartSettings = "/api" + chartCacheSettingsPath
	testChartViews    = "/api" + chartCacheViewsPath
	testChartKey      = `{"market":"kr","axis":"J","symbol":"005930","timeframe":"5m","adjusted":false,"session":"J"}`
)

func chartCacheFixture(t *testing.T, coreURL string) (*fiber.App, *Deps) {
	t.Helper()
	app, sessions, _ := webSessionFixture(t)
	d := &Deps{Operator: sessions.operator, WebSessions: sessions, RustEngine: coreURL, DataRoot: t.TempDir()}
	RegisterChartCache(app.Group("/api"), d)
	RegisterSystemOps(app.Group("/api/system/ops", d.Operator.RequireOperator), d)
	return app, d
}

func chartCacheJSON(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("missing no-store")
	}
	return body
}

func TestChartCacheSettingsDefaultAndCoreStatus(t *testing.T) {
	var unavailable atomic.Bool
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/history-cache/status" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if unavailable.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"used_bytes":19,"limit_bytes":4294967296,"protected_bytes":11,"protected_overflow":false}`))
	}))
	defer core.Close()
	app, _ := chartCacheFixture(t, core.URL)
	webDo(t, app, webRequest("GET", testChartSettings, "", ""), 401)
	cookie := webLogin(t, app, "")
	get := func() map[string]any {
		return chartCacheJSON(t, webDo(t, app, webRequest("GET", testChartSettings, "", cookie), 200))
	}
	body := get()
	if body["release_policy"] != "close_only" || body["idle_ttl_sec"] != nil ||
		body["disconnect_reclaim_sec"] != float64(180) || body["heartbeat_interval_sec"] != float64(30) {
		t.Fatalf("settings default %#v", body)
	}
	status := body["status"].(map[string]any)
	if status["used_bytes"] != float64(19) || status["limit_bytes"] != float64(4294967296) ||
		status["protected_bytes"] != float64(11) || status["protected_overflow"] != false {
		t.Fatalf("core status %#v", status)
	}
	unavailable.Store(true)
	if body = get(); body["release_policy"] != "close_only" || body["status"] != nil || body["status_unavailable"] != true {
		t.Fatalf("core unavailable %#v", body)
	}
}

func TestChartCacheSettingsPatchRequiresChallengeAndReplays(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/history-cache/status" {
			t.Errorf("settings write contacted core: %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer core.Close()
	app, d := chartCacheFixture(t, core.URL)
	cookie := webLogin(t, app, "")
	const idem = "chart-settings-test"
	patch := func(body, session string, want int) *http.Response {
		return webDo(t, app, webRequest("PATCH", testChartSettings, body, session), want)
	}
	body := func(challenge string) string {
		return `{"release_policy":"idle_ttl","idle_ttl_sec":900,"idempotency_key":"` + idem + `","challenge_id":"` + challenge + `"}`
	}
	patch(body(""), "", 401)
	patch(body(""), cookie, 403)
	patch(body("wrong"), cookie, 403)
	path := filepath.Join(d.DataRoot, "settings", "chart-cache-policy.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("unauthorized patch wrote settings")
	}
	issue := func() string {
		req := `{"operation_class":"chart_cache_settings_update","scope":{"request_id":"settings:chart-cache"},"idempotency_key":"` + idem + `"}`
		resp := webDo(t, app, webRequest("POST", "/api/system/ops/challenges", req, cookie), 201)
		var challenge OperatorChallenge
		if err := json.NewDecoder(resp.Body).Decode(&challenge); err != nil || challenge.ID == "" {
			t.Fatalf("missing challenge: %v", err)
		}
		return challenge.ID
	}
	challenge := issue()
	updated := chartCacheJSON(t, patch(body(challenge), cookie, 200))
	patch(body(challenge), cookie, 403)
	replay := chartCacheJSON(t, patch(strings.Replace(body(issue()), "900", "300", 1), cookie, 200))
	if updated["release_policy"] != "idle_ttl" || updated["idle_ttl_sec"] != float64(900) ||
		updated["deduplicated"] != false || replay["deduplicated"] != true ||
		replay["request_id"] == nil || replay["request_id"] != updated["request_id"] {
		t.Fatalf("update %#v replay %#v", updated, replay)
	}
	for _, input := range []string{
		`{"release_policy":"invalid","idle_ttl_sec":null}`,
		`{"release_policy":"idle_ttl","idle_ttl_sec":60}`,
		`{"release_policy":"close_only","idle_ttl_sec":300}`,
		`{"release_policy":"on_hide","unexpected":true}`,
	} {
		patch(input, cookie, 400)
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(raw)) != `{"release_policy":"idle_ttl","idle_ttl_sec":900}` {
		t.Fatalf("stored setting %s: %v", raw, err)
	}
	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(files) != 1 {
		t.Fatalf("temporary policy files left: %v %v", files, err)
	}
	fresh := chartCacheJSON(t, webDo(t, app, webRequest("GET", testChartSettings, "", cookie), 200))
	if fresh["release_policy"] != "idle_ttl" || fresh["idle_ttl_sec"] != float64(900) {
		t.Fatalf("reloaded setting %#v", fresh)
	}
}

type chartCoreCall struct {
	path string
	body map[string]any
}

func nextChartCoreCall(t *testing.T, calls <-chan chartCoreCall) chartCoreCall {
	t.Helper()
	select {
	case call := <-calls:
		return call
	case <-time.After(2 * time.Second):
		t.Fatal("missing core protection call")
		return chartCoreCall{}
	}
}

func TestChartCacheViewBindingAndSessionEnd(t *testing.T) {
	calls := make(chan chartCoreCall, 16)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := chartCoreCall{path: r.URL.Path}
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&call.body) != nil {
			t.Errorf("invalid core protection request %s %s", r.Method, r.URL.Path)
		}
		calls <- call
		switch r.URL.Path {
		case "/api/history-cache/owners/attach":
			_, _ = w.Write([]byte(`{"attached":true}`))
		case "/api/history-cache/owners/renew":
			_, _ = w.Write([]byte(`{"renewed":false,"expired":true,"stale":false,"expires_at_ms":null}`))
		case "/api/history-cache/owners/detach":
			_, _ = w.Write([]byte(`{"detached":true}`))
		default:
			t.Errorf("unexpected core path %s", r.URL.Path)
		}
	}))
	defer core.Close()
	app, d := chartCacheFixture(t, core.URL)
	a, b := webLogin(t, app, ""), webLogin(t, app, "")
	const view = `"view_id":"chart_1","generation":2`
	attach := `{` + view + `,"keys":[` + testChartKey + `]}`
	post := func(action, body, session string, want int) *http.Response {
		return webDo(t, app, webRequest("POST", testChartViews+action, body, session), want)
	}
	post("attach", attach, "", 401)
	post("attach", `{`+view+`,"keys":[],"owner":"job:x"}`, a, 400)
	post("attach", `{`+view+`,"keys":[`+strings.Repeat(testChartKey+",", 8)+testChartKey+`]}`, a, 400)
	post("attach", strings.Replace(attach, `"session":"J"`, `"session":"NX"`, 1), a, 400)
	post("attach", strings.Replace(attach, `"adjusted":false,`, "", 1), a, 400)
	post("attach", strings.Replace(attach, "chart_1", "bad:chart", 1), a, 400)
	post("attach", attach, a, 200)
	callA := nextChartCoreCall(t, calls)
	ownerA, _ := callA.body["owner"].(string)
	d.WebSessions.mu.Lock()
	session := d.WebSessions.sessions[sha256.Sum256([]byte(strings.TrimPrefix(a, WebSessionCookie+"=")))]
	wantOwner := "view:" + session.minuteOwner + ":chart_1"
	d.WebSessions.mu.Unlock()
	if callA.path != "/api/history-cache/owners/attach" ||
		ownerA != wantOwner ||
		callA.body["generation"] != float64(2) || len(callA.body["keys"].([]any)) != 1 {
		t.Fatalf("wrong attach %+v", callA)
	}
	post("attach", attach, b, 200)
	callB := nextChartCoreCall(t, calls)
	ownerB, _ := callB.body["owner"].(string)
	if ownerB == ownerA || !strings.HasSuffix(ownerB, ":chart_1") {
		t.Fatalf("session owner collision %+v", callB)
	}
	renew := chartCacheJSON(t, post("renew", `{`+view+`}`, a, 200))
	if renew["renewed"] != false || renew["expired"] != true || renew["stale"] != false || renew["expires_at_ms"] != nil {
		t.Fatalf("renew reply changed: %#v", renew)
	}
	if call := nextChartCoreCall(t, calls); call.path != "/api/history-cache/owners/renew" ||
		!reflect.DeepEqual(call.body, map[string]any{"owner": ownerA, "generation": float64(2)}) {
		t.Fatalf("wrong renew %+v", call)
	}
	req := webRequest("POST", testChartViews+"detach", `{`+view+`}`, a)
	req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	webDo(t, app, req, 200)
	if call := nextChartCoreCall(t, calls); call.path != "/api/history-cache/owners/detach" || call.body["owner"] != ownerA {
		t.Fatalf("wrong detach %+v", call)
	}
	webDo(t, app, webRequest("POST", "/auth/logout", "", a), 204)
	if call := nextChartCoreCall(t, calls); call.path != "/api/history-cache/owners/detach" ||
		!reflect.DeepEqual(call.body, map[string]any{"session_prefix": strings.TrimSuffix(ownerA, "chart_1")}) {
		t.Fatalf("wrong logout release %+v", call)
	}
	// B's view is still addressed by precisely the same owner after A logs out.
	post("renew", `{`+view+`}`, b, 200)
	if call := nextChartCoreCall(t, calls); call.path != "/api/history-cache/owners/renew" || call.body["owner"] != ownerB {
		t.Fatalf("wrong surviving session %+v", call)
	}
}

func TestChartCacheViewLogoutWhileAttachInFlight(t *testing.T) {
	attached, release := make(chan struct{}), make(chan struct{}, 1)
	prefixes := make(chan string, 2)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/history-cache/owners/attach":
			close(attached)
			<-release
			_, _ = w.Write([]byte(`{"attached":true}`))
		case "/api/history-cache/owners/detach":
			var input map[string]string
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			prefixes <- input["session_prefix"]
			_, _ = w.Write([]byte(`{"detached":true}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer core.Close()
	defer close(release)
	app, _ := chartCacheFixture(t, core.URL)
	cookie := webLogin(t, app, "")
	result := make(chan int, 1)
	go func() {
		req := webRequest("POST", testChartViews+"attach", `{"view_id":"late","generation":1,"keys":[`+testChartKey+`]}`, cookie)
		resp, err := app.Test(req, -1)
		if err != nil {
			result <- 0
			return
		}
		resp.Body.Close()
		result <- resp.StatusCode
	}()
	select {
	case <-attached:
	case <-time.After(2 * time.Second):
		t.Fatal("missing attach")
	}
	webDo(t, app, webRequest("POST", "/auth/logout", "", cookie), 204)
	awaitPrefix := func() string {
		select {
		case prefix := <-prefixes:
			return prefix
		case <-time.After(2 * time.Second):
			t.Fatal("missing session prefix")
			return ""
		}
	}
	first := awaitPrefix()
	release <- struct{}{}
	select {
	case status := <-result:
		if status != 401 {
			t.Fatalf("late attach returned %d", status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("attach did not finish")
	}
	if second := awaitPrefix(); first == "" || second != first {
		t.Fatalf("wrong cleanup prefixes %q %q", first, second)
	}
}

// WTS #125 piece 3 (D528): the weekly-daytime-inclusive chronological line is a valid chart
// view key only for US stock minute bars.
func TestValidChartViewKeyAllWithDaytime(t *testing.T) {
	key := func(mutate func(*chartCacheKey)) chartCacheKey {
		k := chartCacheKey{Market: "us", Axis: "NAS", Symbol: "AAPL", Timeframe: "5m", Adjusted: false, Session: "all_with_daytime"}
		mutate(&k)
		return k
	}
	for _, timeframe := range []string{"1m", "5m", "240m", "7m"} {
		if !validChartViewKey(key(func(k *chartCacheKey) { k.Timeframe = timeframe })) {
			t.Fatalf("all_with_daytime %s must be a valid chart view key", timeframe)
		}
		if !validChartViewKey(key(func(k *chartCacheKey) { k.Timeframe = timeframe; k.Session = "all" })) {
			t.Fatalf("all %s must stay valid", timeframe)
		}
	}
	for name, mutate := range map[string]func(*chartCacheKey){
		"us index":       func(k *chartCacheKey) { k.Symbol = "SPI@SPX"; k.Axis = "SPI"; k.Adjusted = true },
		"daily":          func(k *chartCacheKey) { k.Timeframe = "D" },
		"kr market":      func(k *chartCacheKey) { k.Market = "kr"; k.Axis = "J"; k.Symbol = "005930" },
		"adjusted":       func(k *chartCacheKey) { k.Adjusted = true },
		"over 240m":      func(k *chartCacheKey) { k.Timeframe = "241m" },
		"unknown suffix": func(k *chartCacheKey) { k.Session = "all_with_night" },
	} {
		if validChartViewKey(key(mutate)) {
			t.Fatalf("%s must be rejected for all_with_daytime", name)
		}
	}
}
