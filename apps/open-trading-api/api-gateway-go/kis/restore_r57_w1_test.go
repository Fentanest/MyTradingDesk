package kis

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

// R57 행 12(복원): 계좌 조회 출처 allowlist(정확히 4개 GET tuple)는 읽기 출처 게이트 폐지로 사라졌지만,
// 그 게이트가 지키던 계좌 안전 요구 — 주문·변경 TR 은 execution/manual 출처가 아니면 어떤 자동 출처로도
// 네트워크에 나가지 않는다 — 는 값으로 남아야 한다. 현행 시험은 출처 "" 하나만 본다.
func TestRestoreR57MutationTRsNeverLeaveForAutomaticOrigins(t *testing.T) {
	var orderSends atomic.Int64
	expiry := time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiry)
			return
		}
		orderSends.Add(1)
		w.Write([]byte(`{"rt_cd":"0","output":{"ODNO":"0000000017"}}`))
	}))
	defer server.Close()
	client := NewClient(auth.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture", ProdUrl: server.URL}))

	const orderPath = "/uapi/domestic-stock/v1/trading/order-cash"
	for _, origin := range []string{"", "portfolio_read", "market_data", "history_cache", "calendar", "ingestion", "unclassified"} {
		for _, method := range []string{http.MethodPost, http.MethodGet} {
			_, err := client.Call(auth.WithKISOrigin(context.Background(), origin), "u", "prod", method, orderPath, "TTTC0802U", nil, nil)
			if err == nil || orderSends.Load() != 0 {
				t.Fatalf("origin=%q method=%s order escaped: sends=%d err=%v", origin, method, orderSends.Load(), err)
			}
		}
	}
	// 양성 대조: 명시 execution 출처는 같은 주문 경로를 보낸다 — 위 0 이 서버 고장 때문이 아님을 보인다.
	if _, err := client.Call(auth.WithKISOrigin(context.Background(), "execution"), "u", "prod", http.MethodPost, orderPath, "TTTC0802U", nil, nil); err != nil || orderSends.Load() != 1 {
		t.Fatalf("execution origin must reach the broker: sends=%d err=%v", orderSends.Load(), err)
	}
}
