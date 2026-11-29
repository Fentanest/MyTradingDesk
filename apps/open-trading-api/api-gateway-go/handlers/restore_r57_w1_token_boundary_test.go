package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

// R57 행 19(복원): 출처 분류 없는 Token() 반환 거부(bd782c5b 에서 폐지된 수집 출처 게이트)가 아니라,
// 그 게이트의 바탕이던 비밀값 요구 — 발급된 KIS 접근 토큰은 어떤 사용자 응답·감사 기록에도 나가지 않는다 —
// 를 실제 로그인 성공 경로에서 값으로 단언한다. 기존 시험은 오류 경로만 본다.
func TestRestoreR57KISAccessTokenNeverLeavesGatewayResponsesOrAudit(t *testing.T) {
	const secret = "SYNTHETIC-KIS-ACCESS-TOKEN-R57"
	expiry := time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05")
	var issued int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth2/tokenP" {
			t.Errorf("unexpected upstream path %s", r.URL.Path)
		}
		issued++
		fmt.Fprintf(w, `{"access_token":%q,"access_token_token_expired":%q,"token_type":"Bearer"}`, secret, expiry)
	}))
	defer server.Close()

	root := t.TempDir()
	app := fiber.New()
	RegisterAuth(app.Group("/api/auth"), &Deps{
		Auth:     authpkg.NewManager(&config.Config{MyApp: "app", MySec: "sec", ProdUrl: server.URL}),
		DataRoot: root,
	})

	body := func(method, path string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"mode":"prod"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw := mustReadBody(t, resp.Body)
		for name, values := range resp.Header {
			raw += "\n" + name + ": " + strings.Join(values, ",")
		}
		return resp.StatusCode, raw
	}

	status, login := body(http.MethodPost, "/api/auth/login")
	if status != http.StatusOK || issued != 1 || !strings.Contains(login, `"token_issued":true`) {
		t.Fatalf("login did not issue a token: status=%d issued=%d body=%s", status, issued, login)
	}
	_, state := body(http.MethodGet, "/api/auth/status")
	// 토큰을 되돌려주던 옛 경로는 존재하지 않는다.
	missing, _ := body(http.MethodGet, "/api/auth/token")
	if missing != http.StatusNotFound {
		t.Fatalf("raw token route status=%d, want 404", missing)
	}
	audit, err := os.ReadFile(filepath.Join(root, "diagnostics", "api-gateway", "write-audit", "write-events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"login response": login, "status response": state, "audit log": string(audit)} {
		if strings.Contains(text, secret) {
			t.Fatalf("access token leaked into %s", name)
		}
	}
}
