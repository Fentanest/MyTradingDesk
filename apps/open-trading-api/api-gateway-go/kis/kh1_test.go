package kis

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestKH1MinuteExactTuple(t *testing.T) {
	const path = "/uapi/domestic-stock/v1/quotations/inquire-time-dailychartprice"
	const tr = "FHKST03010230"
	for _, tc := range []struct {
		origin, method, path, tr string
		want                     bool
	}{
		{"history_cache", "GET", path, tr, true}, {"manual", "GET", path, tr, false},
		{"execution", "GET", path, tr, false}, {"history_cache", "POST", path, tr, false},
		{"history_cache", "GET", mk4KR, tr, false}, {"history_cache", "GET", path, "FHKST03010200", false},
	} {
		if got := historyCollectionTuple(tc.origin, tc.method, tc.path, tc.tr); got != tc.want {
			t.Fatalf("%+v got %v", tc, got)
		}
	}
	for _, venue := range []string{"J", "NX", "UN", "B", ""} {
		q := map[string]string{"FID_COND_MRKT_DIV_CODE": venue, "FID_PW_DATA_INCU_YN": "N", "FID_FAKE_TICK_INCU_YN": ""}
		if got := historyCollectionPeriod(tr, q); got != (venue == "J" || venue == "NX" || venue == "UN") {
			t.Fatalf("venue %s", venue)
		}
		for _, v := range []string{"Y", "N"} {
			q["FID_FAKE_TICK_INCU_YN"] = v
			if historyCollectionPeriod(tr, q) {
				t.Fatalf("fake tick %q admitted; spec requires blank", v)
			}
		}
	}
}

func TestKH1MinuteUsesProdKeyWithoutHiddenRetry(t *testing.T) {
	var mu sync.Mutex
	var keys []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			fmt.Fprintf(w, `{"access_token":%q,"access_token_token_expired":%q}`, "token-"+body["appkey"], time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		mu.Lock()
		keys = append(keys, r.Header.Get("appkey"))
		n := len(keys)
		mu.Unlock()
		if n == 3 {
			_, _ = w.Write([]byte(`{"rt_cd":"1","msg_cd":"EGW00201"}`))
			return
		}
		_, _ = w.Write([]byte(`{"rt_cd":"0","output2":[]}`))
	}))
	defer server.Close()
	client := NewClient(auth.NewManager(&config.Config{MyApp: "kh1-prod", MySec: "fixture", ProdUrl: server.URL}))
	q := map[string]string{"FID_COND_MRKT_DIV_CODE": "NX", "FID_PW_DATA_INCU_YN": "N", "FID_FAKE_TICK_INCU_YN": ""}
	for i := 0; i < 3; i++ {
		_, _, err := client.CallWithHeadersLimitBeforeSend(auth.WithKISOrigin(context.Background(), "history_cache"), "default", "prod", "GET", "/uapi/domestic-stock/v1/quotations/inquire-time-dailychartprice", "FHKST03010230", q, nil, nil, 4, nil)
		if (err != nil) != (i == 2) {
			t.Fatalf("page %d err=%v", i, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 3 || keys[0] != "kh1-prod" || keys[1] != "kh1-prod" {
		t.Fatalf("sends/keys=%v", keys)
	}
}

// KIS 주식일별분봉조회 spec: FID_FAKE_TICK_INCU_YN is required and its value is blank.
// The key must survive URL encoding as an empty value, not be dropped.
func TestKH1MinuteSendsBlankFakeTickKey(t *testing.T) {
	var raw string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"t","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		raw = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"rt_cd":"0","output2":[]}`))
	}))
	defer server.Close()
	client := NewClient(auth.NewManager(&config.Config{MyApp: "kh1-prod", MySec: "fixture", ProdUrl: server.URL}))
	q := map[string]string{"FID_COND_MRKT_DIV_CODE": "J", "FID_PW_DATA_INCU_YN": "N", "FID_FAKE_TICK_INCU_YN": ""}
	if _, _, err := client.CallWithHeadersLimitBeforeSend(auth.WithKISOrigin(context.Background(), "history_cache"), "default", "prod", "GET", "/uapi/domestic-stock/v1/quotations/inquire-time-dailychartprice", "FHKST03010230", q, nil, nil, 4, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains("&"+raw+"&", "&FID_FAKE_TICK_INCU_YN=&") {
		t.Fatalf("blank fake-tick key not sent: %s", raw)
	}
}
