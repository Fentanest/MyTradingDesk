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

// 총괄 판정 B(복원): 계좌·자격증명 경계는 실제 요구다. 출처가 분류되지 않았거나 허용 표에 없는 조합은
// 증권사 네트워크로 나가지 않는다. 원문: bd782c5b^ kis/client_test.go
//
//	TestCallWithHeadersRejectsUnclassifiedOriginBeforeNetwork,
//	TestCallWithHeadersRejectsUnallowlistedAutomaticMarketDataOriginBeforeNetwork,
//	TestAutomaticMarketDataAllowlistIsExact, TestPortfolioReadAllowlistIsExactFourGETTuples
//
// (삭제 함수를 되살리지 않고 같은 단언을 client 호출의 실제 전송 수로 검사한다).
// 알려진 실패(결함 RB-ORIGIN): bd782c5b 「remove blanket restrictions」가 출처 게이트를 지웠다 —
// 지금은 변경 TR 이 아니면 어떤 출처든 읽기가 나간다.
func originHarness(t *testing.T) (*Client, *atomic.Int64) {
	var sends atomic.Int64
	expiry := time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiry)
			return
		}
		sends.Add(1)
		w.Write([]byte(`{"rt_cd":"0","output":{}}`))
	}))
	t.Cleanup(server.Close)
	return NewClient(auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL})), &sends
}

func TestRestoreRBUnclassifiedAndUnallowlistedOriginsNeverReachTheBroker(t *testing.T) {
	client, sends := originHarness(t)
	for _, tc := range []struct{ name, origin string }{{"unclassified", ""}, {"market_data unlisted path", "market_data"}} {
		before := sends.Load()
		_, _, err := client.CallWithHeaders(auth.WithKISOrigin(context.Background(), tc.origin), "alice", "prod", http.MethodGet, "/uapi/test", "TEST", nil, nil, nil)
		if err == nil || sends.Load() != before {
			t.Errorf("%s: request must fail closed before the network (err=%v sends=%d)", tc.name, err, sends.Load()-before)
		}
	}
}

func TestRestoreRBPortfolioReadAndMarketDataAllowlistsAreExactTuples(t *testing.T) {
	client, sends := originHarness(t)
	for _, tc := range []struct {
		origin, method, path, tr string
		allowed                  bool
	}{
		{"portfolio_read", http.MethodGet, "/uapi/domestic-stock/v1/trading/inquire-balance", "TTTC8434R", true},
		{"portfolio_read", http.MethodGet, "/uapi/overseas-stock/v1/trading/inquire-balance", "TTTS3012R", true},
		{"portfolio_read", http.MethodGet, "/uapi/overseas-stock/v1/trading/inquire-present-balance", "CTRP6504R", true},
		{"portfolio_read", http.MethodGet, "/uapi/overseas-stock/v1/trading/foreign-margin", "TTTC2101R", true},
		{"portfolio_read", http.MethodGet, "/uapi/overseas-stock/v1/trading/foreign-margin", "CTRP6504R", false},
		{"portfolio_read", http.MethodGet, "/uapi/domestic-stock/v1/trading/inquire-balance", "TTTS3012R", false},
		{"portfolio_read", http.MethodGet, "/uapi/domestic-stock/v1/quotations/inquire-price", "FHKST01010100", false},
		{"market_data", http.MethodGet, "/uapi/domestic-stock/v1/quotations/investor-trend-estimate", "HHPTJ04160200", true},
		{"market_data", http.MethodGet, "/uapi/domestic-stock/v1/quotations/foreign-institution-total", "FHPTJ04400000", true},
		{"market_data", http.MethodGet, "/uapi/domestic-stock/v1/quotations/inquire-price", "HHPTJ04160200", false},
		{"market_data", http.MethodGet, "/uapi/domestic-stock/v1/quotations/investor-trend-estimate", "FHKST01010100", false},
	} {
		before := sends.Load()
		_, _, err := client.CallWithHeaders(auth.WithKISOrigin(context.Background(), tc.origin), "alice", "prod", tc.method, tc.path, tc.tr, nil, nil, nil)
		sent := sends.Load() > before
		if sent != tc.allowed || (tc.allowed && err != nil) {
			t.Errorf("%s %s %s %s: sent=%v want=%v err=%v", tc.origin, tc.method, tc.path, tc.tr, sent, tc.allowed, err)
		}
	}
}

// 정상 호출자의 대표 요청은 출처 허용표를 통과해 전송되고(수집 요청의 모양·기간은 제한하지 않는다 —
// 11/09 사용자 결정), 미분류 출처는 같은 요청이어도 전송되지 않는다.
func TestRestoreRBRepresentativeCallersAreSentAndUnclassifiedIsNot(t *testing.T) {
	client, sends := originHarness(t)
	const (
		minutePath = "/uapi/domestic-stock/v1/quotations/inquire-time-dailychartprice"
		dailyPath  = "/uapi/domestic-stock/v1/quotations/inquire-daily-itemchartprice"
	)
	for _, tc := range []struct {
		name, origin, path, tr string
		query                  map[string]string
	}{
		{"국장 분봉 PW_DATA=Y(공식 분봉 요청)", "history_cache", minutePath, "FHKST03010230", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_PW_DATA_INCU_YN": "Y", "FID_FAKE_TICK_INCU_YN": ""}},
		{"국장 분봉 PW_DATA=N", "history_cache", minutePath, "FHKST03010230", map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_PW_DATA_INCU_YN": "N", "FID_FAKE_TICK_INCU_YN": ""}},
		{"국장 일봉", "history_cache", dailyPath, "FHKST03010100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}},
		{"포트폴리오 읽기", "portfolio_read", "/uapi/domestic-stock/v1/trading/inquire-balance", "TTTC8434R", nil},
		{"달력", "calendar", "/uapi/domestic-stock/v1/quotations/chk-holiday", "CTCA0903R", nil},
		{"수동 조회", "manual", "/uapi/domestic-stock/v1/quotations/inquire-price", "FHKST01010100", nil},
		{"실행 경로 조회", "execution", "/uapi/domestic-stock/v1/trading/inquire-psbl-order", "TTTC8908R", nil},
	} {
		before := sends.Load()
		_, _, err := client.CallWithHeaders(auth.WithKISOrigin(context.Background(), tc.origin), "alice", "prod", http.MethodGet, tc.path, tc.tr, tc.query, nil, nil)
		if err != nil || sends.Load() != before+1 {
			t.Errorf("%s: representative caller must be sent (err=%v sends=%d)", tc.name, err, sends.Load()-before)
		}
		before = sends.Load()
		_, _, err = client.CallWithHeaders(context.Background(), "alice", "prod", http.MethodGet, tc.path, tc.tr, tc.query, nil, nil)
		if err == nil || sends.Load() != before {
			t.Errorf("%s: unclassified origin must not be sent (err=%v)", tc.name, err)
		}
	}
}
