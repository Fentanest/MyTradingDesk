// AUTH-03: run only in the isolated nginx image, with --network none.
// Real auth handlers are wired to a stub business route; production main never runs.
package websession_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/adaptor"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"
)

const origin = "https://wts.example"
const fakeCookie = "__Host-wts-session=fixture"

var client = &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type seen struct {
	Path, Cookie, Method, Upgrade, Origin, Marker, Host string
	Bytes                                               int
}
type fixture struct {
	mu           sync.Mutex
	calls        []seen
	verifyStatus int
	renewCookie  string
}

func (f *fixture) record(r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, seen{r.URL.Path, r.Header.Get("Cookie"), r.Header.Get("X-WTS-Method"), r.Header.Get("X-WTS-Upgrade"), r.Header.Get("Origin"), r.Header.Get("X-WTS-Request"), r.Header.Get("X-WTS-Host"), len(b)})
}
func (f *fixture) snapshot() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.calls...)
}
func (f *fixture) serve(w http.ResponseWriter, r *http.Request) {
	f.record(r)
	if r.URL.Path == "/internal/web-session/verify" {
		if f.verifyStatus != 0 {
			w.WriteHeader(f.verifyStatus)
			return
		}
		if r.Header.Get("Cookie") != fakeCookie {
			w.WriteHeader(401)
			return
		}
		if f.renewCookie != "" {
			w.Header().Set("Set-Cookie", f.renewCookie)
		}
		w.WriteHeader(204)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/trading/api/") || strings.HasPrefix(r.URL.Path, "/watch-live/api/") {
		r.URL.Path = r.URL.Path[strings.Index(r.URL.Path, "/api/"):]
		target, _ := url.Parse("http://127.0.0.1:2997")
		httputil.NewSingleHostReverseProxy(target).ServeHTTP(w, r)
		return
	}
	// Several fields, including Expires' comma, defeat naive single-header maps.
	w.Header().Add("Set-Cookie", "fixture=one; Expires=Wed, 01 Jan 2031 00:00:00 GMT; Path=/")
	w.Header().Add("Set-Cookie", "__Host-wts-session=upstream; Secure; Path=/")
	w.Header().Add("Set-Cookie", "fixture2=two; Path=/")
	if strings.HasPrefix(r.URL.Path, "/auth/") {
		w.WriteHeader(200)
		return
	}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", "websocket")
		w.WriteHeader(101)
		return
	}
	if r.Header.Get("Accept") == "text/event-stream" {
		w.Header().Set("Content-Type", "text/event-stream")
	}
	w.WriteHeader(200)
	_, _ = w.Write([]byte("stub"))
}
func serve(t *testing.T, port string, h http.Handler) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: h}
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
}
func nginx(t *testing.T) {
	t.Helper()
	cmd := exec.Command("nginx", "-p", "/fixture/", "-c", "nginx.conf", "-g", "daemon off;")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Signal(os.Interrupt); _ = cmd.Wait() })
	for i := 0; i < 100; i++ {
		c, err := net.DialTimeout("tcp", "127.0.0.1:8080", 20*time.Millisecond)
		if err == nil {
			c.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("isolated nginx did not start")
}
func request(t *testing.T, method, path, cookie, body string, headers map[string]string, want int) *http.Response {
	t.Helper()
	r, err := http.NewRequest(method, "http://127.0.0.1:8080"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if cookie != "" {
		r.Header.Set("Cookie", cookie)
	}
	for k, v := range headers {
		if k == "Host" {
			r.Host = v
			continue
		}
		r.Header.Set(k, v)
	}
	resp, err := client.Do(r)
	if err != nil {
		t.Fatalf("%s %s transport failed: %v", method, path, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != want {
		t.Fatalf("%s %s got=%d want=%d", method, path, resp.StatusCode, want)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%s: missing no-store", path)
	}
	return resp
}
func envelope(t *testing.T, resp *http.Response, code, message string) {
	t.Helper()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || resp.Header.Get("Location") != "" {
		t.Fatal("error must be JSON without redirect")
	}
	var payload map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal("invalid error JSON:", err)
	}
	details, present := payload["details"]
	if len(payload) != 3 || payload["code"] != code || payload["message"] != message || !present || details != nil {
		t.Fatalf("error envelope mismatch: %#v", payload)
	}
}
func TestFakeBoundaries(t *testing.T) {
	f := &fixture{}
	for _, port := range []string{"2997", "8003", "3000", "3001"} {
		serve(t, port, http.HandlerFunc(f.serve))
	}
	nginx(t)
	nav := map[string]string{"Accept": "text/html", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}
	for _, path := range []string{"/", "/trading", "/watch-live", "/unknown"} {
		resp := request(t, "GET", path, "", "", nav, 302)
		if resp.Header.Get("Location") != "/login" {
			t.Fatal("navigation destination")
		}
	}
	for _, tc := range []struct {
		path string
		h    map[string]string
	}{
		{"/api/fixture", nav}, {"/trading/api/fixture", nav}, {"/context/fixture", nil},
		{"/api/realtime", map[string]string{"Upgrade": "websocket", "Connection": "Upgrade"}},
		{"/api/stream", map[string]string{"Accept": "text/event-stream"}},
		{"/trading/_next/data/build/page.json", nav}, {"/trading", map[string]string{"RSC": "1", "Accept": "text/html", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}},
		{"/health/ready", nil}, {"/_gateway/design/tokens.css", nil}, {"/auth/other", nil},
	} {
		request(t, "GET", tc.path, "", "", tc.h, 401)
	}
	request(t, "OPTIONS", "/api/fixture", "", "", nil, 401)
	for _, v := range f.snapshot() {
		if v.Path != "/internal/web-session/verify" {
			t.Fatal("unauthenticated business upstream reached")
		}
	}
	t.Log("API/Next/context/WS/SSE/data/RSC/default/OPTIONS denied; business calls=0")
	before := len(f.snapshot())
	for _, path := range []string{"/login", "/_gateway/login.js", "/_gateway/login.css", "/health/live"} {
		request(t, "GET", path, "", "", nil, 200)
		request(t, "HEAD", path, "", "", nil, 200)
		request(t, "POST", path, "", "", nil, 405)
	}
	if len(f.snapshot()) != before {
		t.Fatal("static liveness/login contacted upstream")
	}
	request(t, "GET", "/auth/status", "", "", nil, 200)
	request(t, "HEAD", "/auth/status", "", "", nil, 405)
	request(t, "GET", "/auth/login", "", "", nil, 405)
	login := request(t, "POST", "/auth/login", "", "{}", nil, 200)
	if len(login.Header.Values("Set-Cookie")) != 3 {
		t.Fatal("auth cookie response lost")
	}
	request(t, "POST", "/auth/login", "", strings.Repeat("x", 4097), nil, 413)
	request(t, "POST", "/auth/logout", "", "", nil, 401)
	for _, path := range []string{"/core", "/core/fixture", "/api/engine/fixture", "/trading/api/engine/fixture", "/watch-live/api/ENGINE/fixture", "/internal/web-session/verify", "/metrics", "/_gateway/session-verify"} {
		before = len(f.snapshot())
		request(t, "GET", path, fakeCookie, "", nil, 404)
		if len(f.snapshot()) != before {
			t.Fatal("forbidden path reached upstream")
		}
	}
	t.Log("exact public methods, body limit, core/engine/internal/metrics deny verified")
	before = len(f.snapshot())
	forged := map[string]string{"X-WTS-Method": "GET", "X-WTS-Upgrade": "", "X-Web-User": "admin", "Authorization": "Bearer fixture", "Origin": origin, "X-WTS-Request": "1"}
	request(t, "POST", "/api/fixture", "", "unconsumed-body", forged, 401)
	v := f.snapshot()[before]
	if v.Method != "POST" || v.Bytes != 0 || v.Origin != origin || v.Marker != "1" {
		t.Fatal("verify request contract")
	}
	for _, tc := range []struct {
		path string
		h    map[string]string
		code int
	}{
		{"/api/fixture", nil, 200}, {"/trading/api/fixture", nil, 200}, {"/context/fixture", nil, 200},
		{"/api/realtime", map[string]string{"Upgrade": "websocket", "Connection": "Upgrade", "X-WTS-Upgrade": "forged"}, 101},
		{"/api/stream", map[string]string{"Accept": "text/event-stream"}, 200},
	} {
		resp := request(t, "GET", tc.path, fakeCookie, "", tc.h, tc.code)
		if len(resp.Header.Values("Set-Cookie")) != 0 {
			t.Fatal("business cookies escaped nginx")
		}
	}
	calls := f.snapshot()
	var nextCookie, contextStripped, upgrade bool
	for _, v := range calls {
		if v.Path == "/trading/api/fixture" && v.Cookie == fakeCookie {
			nextCookie = true
		}
		if v.Path == "/fixture" && v.Cookie == "" {
			contextStripped = true
		}
		if v.Path == "/internal/web-session/verify" && v.Upgrade == "websocket" {
			upgrade = true
		}
	}
	if !nextCookie || !contextStripped || !upgrade {
		t.Fatal("Next/context/WS forwarding contract")
	}
	if err := os.MkdirAll("/fixture/html/_gateway/design", 0755); err != nil {
		t.Fatal(err)
	}
	resp := request(t, "GET", "/_gateway/design/", fakeCookie, "", nil, 403)
	body, err := io.ReadAll(resp.Body)
	if err != nil || bytes.Contains(body, []byte("csrf_rejected")) || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatal("nginx directory denial must remain a native 403")
	}
	t.Log("valid session + directory listing denied -> native 403, not csrf_rejected")
	// Never retry a verify failure or consume a business request after it.
	f.mu.Lock()
	f.verifyStatus = 503
	f.mu.Unlock()
	before = len(f.snapshot())
	envelope(t, request(t, "GET", "/api/fixture", fakeCookie, "", nil, 503), "web_auth_unavailable", "사용 불가")
	if len(f.snapshot()) != before+1 {
		t.Fatal("verification failure retried or reached business")
	}
	t.Log("cookie/rewrite/forged method+upgrade headers, zero body, multiple Set-Cookie, fail-closed/no retry verified")
}

// Renewal comes exclusively from the trusted auth subrequest, including static
// documents and WS/SSE, never from a business upstream's spoofed Set-Cookie.
func TestVerifyCookieRenewal(t *testing.T) {
	const renewal = "__Host-wts-session=renewed; Path=/; Max-Age=86400; Expires=Wed, 01 Jan 2031 00:00:00 GMT; Secure; HttpOnly; SameSite=Strict"
	f := &fixture{renewCookie: renewal}
	for _, port := range []string{"2997", "8003", "3000", "3001"} {
		serve(t, port, http.HandlerFunc(f.serve))
	}
	nginx(t)
	for _, path := range []string{"/", "/api/fixture", "/trading/api/fixture", "/context/fixture", "/api/stream"} {
		resp := request(t, "GET", path, fakeCookie, "", nil, 200)
		values := resp.Header.Values("Set-Cookie")
		if len(values) != 1 || values[0] != renewal {
			t.Fatalf("trusted renewal lost or spoofed on %s", path)
		}
	}
	resp := request(t, "GET", "/api/realtime", fakeCookie, "", map[string]string{"Upgrade": "websocket", "Connection": "Upgrade"}, 101)
	if resp.Header.Get("Set-Cookie") != renewal {
		t.Fatal("WS renewal lost")
	}
	for _, path := range []string{"/auth/logout", "/auth/logout-all"} {
		resp := request(t, "POST", path, fakeCookie, "{}", nil, 200)
		for _, value := range resp.Header.Values("Set-Cookie") {
			if value == renewal {
				t.Fatal("renewal overwrote logout response")
			}
		}
	}
}

func TestBusinessUnavailable(t *testing.T) {
	f := &fixture{}
	serve(t, "2997", http.HandlerFunc(f.serve))
	// No listener on the business upstream (3000); verify remains available.
	nginx(t)
	nav := map[string]string{"Accept": "text/html", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}
	resp := request(t, "GET", "/trading", fakeCookie, "", nav, 502)
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.Header.Get("Location") != "" || bytes.Contains(body, []byte("web_auth_unavailable")) {
		t.Fatal("business outage must not become an authentication failure")
	}
	calls := f.snapshot()
	if len(calls) != 1 || calls[0].Path != "/internal/web-session/verify" {
		t.Fatal("expected exactly one session verification")
	}
	t.Log("valid session + business upstream down -> 502, no redirect, no web_auth_unavailable; verify calls=1")
}
func TestVerificationUnavailable(t *testing.T) {
	f := &fixture{verifyStatus: 503}
	serve(t, "2997", http.HandlerFunc(f.serve))
	nginx(t)
	nav := map[string]string{"Accept": "text/html", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}
	resp := request(t, "GET", "/trading", "", "", nav, 302)
	if resp.Header.Get("Location") != "/login" {
		t.Fatal("unavailable verify must send document navigation to login")
	}
	// An unexpected non-auth status must also fail closed for data requests.
	f.mu.Lock()
	f.verifyStatus = 418
	f.mu.Unlock()
	envelope(t, request(t, "GET", "/trading/_next/data/build/page.json", "", "", nav, 503), "web_auth_unavailable", "사용 불가")
	calls := f.snapshot()
	if len(calls) != 2 {
		t.Fatal("unavailable verify retried or reached business")
	}
	for _, call := range calls {
		if call.Path != "/internal/web-session/verify" {
			t.Fatal("unavailable verify reached business")
		}
	}
	t.Log("verify 503 navigation -> /login; unexpected verify status Next data -> 503 envelope; business calls=0, retries=0")
}

// Plain-HTTP (LAN) browsers may omit Sec-Fetch-*; nginx forwards the browser Host
// to verify, and a verify 403 sends a document navigation to /login.
func TestHTTPNavigationHostAndForbidden(t *testing.T) {
	f := &fixture{}
	for _, port := range []string{"2997", "8003", "3000", "3001"} {
		serve(t, port, http.HandlerFunc(f.serve))
	}
	nginx(t)
	html := map[string]string{"Accept": "text/html,application/xhtml+xml"}
	if resp := request(t, "GET", "/trading", "", "", html, 302); resp.Header.Get("Location") != "/login" {
		t.Fatal("Sec-Fetch-less HTML navigation must go to /login")
	}
	request(t, "GET", "/api/fixture", "", "", html, 401)
	request(t, "GET", "/auth/other", "", "", html, 401)
	request(t, "GET", "/trading", "", "", map[string]string{"Accept": "text/html", "Next-Router-Prefetch": "1"}, 401)
	request(t, "GET", "/trading", "", "", map[string]string{"Accept": "application/json"}, 401)
	request(t, "GET", "/trading", "", "", map[string]string{"Accept": "text/html", "Sec-Fetch-Mode": "cors"}, 401)
	before := len(f.snapshot())
	request(t, "GET", "/api/fixture", "", "", map[string]string{"Host": "lan.example:8080", "X-WTS-Host": "forged"}, 401)
	if got := f.snapshot()[before].Host; got != "lan.example:8080" {
		t.Fatalf("verify X-WTS-Host=%q", got)
	}
	f.mu.Lock()
	f.verifyStatus = 403
	f.mu.Unlock()
	if resp := request(t, "GET", "/trading", fakeCookie, "", html, 302); resp.Header.Get("Location") != "/login" {
		t.Fatal("verify 403 navigation must go to /login")
	}
	envelope(t, request(t, "GET", "/api/fixture", fakeCookie, "", html, 403), "csrf_rejected", "권한 없음")
}

func TestRealGoVerifyToStub(t *testing.T) {
	// Synthetic secret, in the isolated fixture mount only; never read operator files.
	secret := strings.Repeat("a", 64)
	if err := os.WriteFile("/fixture/operator-fixture", []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	op := handlers.NewOperatorControl("/fixture/operator-fixture", "/fixture/data")
	sessions := handlers.NewWebSessions(op, origin)
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	handlers.RegisterWebSessions(app, &handlers.Deps{Operator: op, WebSessions: sessions})
	calls := 0
	app.All("/api/fixture", op.RequireOperator, func(c *fiber.Ctx) error { calls++; return c.SendStatus(204) })
	serve(t, "2997", adaptor.FiberApp(app))
	nginx(t)
	headers := map[string]string{"Content-Type": "application/json", "Origin": origin, "X-WTS-Request": "1", "Host": "wts.example"}
	envelope(t, request(t, "POST", "/api/fixture", "", "{}", headers, 401), "session_required", "인증 필요")
	login := request(t, "POST", "/auth/login", "", `{"password":"`+secret+`"}`, headers, 200)
	cookies := login.Cookies()
	if len(cookies) != 1 || cookies[0].Name != handlers.WebSessionCookie || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatal("real login cookie contract")
	}
	cookie := cookies[0].Name + "=" + cookies[0].Value
	request(t, "POST", "/api/fixture", cookie, "{}", headers, 204)
	forged := map[string]string{"Content-Type": "application/json", "Origin": "https://other.example", "X-WTS-Request": "1", "X-WTS-Method": "GET", "X-Forwarded-Proto": "https", "X-Forwarded-Host": "wts.example", "Host": "wts.example"}
	envelope(t, request(t, "POST", "/api/fixture", cookie, "{}", forged, 403), "csrf_rejected", "권한 없음")
	request(t, "POST", "/auth/logout", cookie, "{}", headers, 204)
	request(t, "POST", "/api/fixture", cookie, "{}", headers, 401)
	if calls != 1 {
		t.Fatalf("business calls=%d want=1", calls)
	}
	t.Log("real Go login -> nginx verify -> RequireOperator stub=1; rejected/forged/revoked requests consume zero business calls")
}

// U-1: WTS_AUTH_DISABLED keeps the Host check at the nginx verify boundary.
func TestAuthDisabledKeepsHostCheck(t *testing.T) {
	t.Setenv("WTS_AUTH_DISABLED", "true")
	secret := strings.Repeat("a", 64)
	if err := os.WriteFile("/fixture/operator-fixture", []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	op := handlers.NewOperatorControl("/fixture/operator-fixture", "/fixture/data")
	sessions := handlers.NewWebSessionsForMode(op, "lan", "http://192.168.0.10:8080")
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	handlers.RegisterWebSessions(app, &handlers.Deps{Operator: op, WebSessions: sessions})
	calls := 0
	app.All("/api/fixture", op.RequireOperator, func(c *fiber.Ctx) error { calls++; return c.SendStatus(204) })
	serve(t, "2997", adaptor.FiberApp(app))
	nginx(t)
	good := map[string]string{"Host": "192.168.0.10:8080"}
	bad := map[string]string{"Host": "rebind.evil:8080"}
	request(t, "GET", "/api/fixture", "", "", good, 204)
	envelope(t, request(t, "GET", "/api/fixture", "", "", bad, 403), "csrf_rejected", "권한 없음")
	if resp := request(t, "GET", "/trading", "", "", map[string]string{"Host": "rebind.evil:8080", "Accept": "text/html", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}, 302); resp.Header.Get("Location") != "/login" {
		t.Fatal("wrong Host navigation must go to /login")
	}
	if calls != 1 {
		t.Fatalf("business calls=%d want=1", calls)
	}
}

func TestMain(m *testing.M) {
	// Print only configuration diagnostics; never request headers or session IDs.
	for _, args := range [][]string{{"-V"}, {"-p", "/fixture/", "-c", "nginx.conf", "-t"}} {
		out, err := exec.Command("nginx", args...).CombinedOutput()
		os.Stdout.Write(out)
		if err != nil {
			os.Exit(1)
		}
		if args[0] == "-V" && !bytes.Contains(out, []byte("--with-http_auth_request_module")) {
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"external_network": "none", "broker_calls": 0, "order_url_calls": 0})
	os.Exit(code)
}
