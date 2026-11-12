package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

// 총괄 판정 B(복원): 분류되지 않은 호출은 토큰 캐시 값을 돌려받지도, 발급 네트워크를 쓰지도 못한다.
// 원문: bd782c5b^ auth/auth_test.go TestTokenRejectsUnclassifiedOriginBeforeCacheOrNetwork (그대로).
// 알려진 실패(결함 RB-TOKEN): bd782c5b 가 auth.go Token() 의 출처 거부를 지웠다(현행 시험은 캐시 재사용을 기대).
func TestRestoreRBTokenRejectsUnclassifiedOriginBeforeCacheOrNetwork(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	manager := NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL})
	manager.cache[cacheKey{user: "", mode: "prod"}] = TokenResponse{
		AccessToken:             "must-not-escape",
		AccessTokenTokenExpired: time.Now().In(kstZone).Add(time.Hour).Format("2006-01-02 15:04:05"),
	}
	token, err := manager.Token(context.Background(), "alice", "prod")
	if err == nil || !strings.Contains(err.Error(), "origin \"unclassified\" is denied") || token != "" {
		t.Fatalf("unclassified Token must be denied without returning the cached token: token=%q err=%v", token, err)
	}
	if requests != 0 {
		t.Fatalf("unclassified Token made %d network requests", requests)
	}
}
