package handlers

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
)

func TestHistoryCacheKISExactSourceAxesAndAdjustment(t *testing.T) {
	calls := 0
	var tr, axis, adjustment, interval string
	var fakeTick []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		calls++
		tr = r.Header.Get("tr_id")
		axis = r.URL.Query().Get("FID_COND_MRKT_DIV_CODE")
		adjustment = r.URL.Query().Get("FID_ORG_ADJ_PRC")
		interval = r.URL.Query().Get("FID_INPUT_HOUR_1")
		fakeTick = r.URL.Query()["FID_FAKE_TICK_INCU_YN"]
		fmt.Fprint(w, `{"rt_cd":"0","output2":[]}`)
	}))
	defer server.Close()
	app := fiber.New()
	owner := auth.NewManagerWithTokenCache(&config.Config{MyApp: "p3a-fixture", MySec: "fixture", ProdUrl: server.URL}, t.TempDir()+"/tokens")
	RegisterWTSHistory(app.Group("/internal/candle-ingestion"), &Deps{KIS: kis.NewClient(owner)})
	for _, test := range []struct{ symbol, axis, period, adjusted, tr, wantAxis string }{
		{"005930", "J", "D", "true", domesticEquityChartTR, "J"},
		{"005930", "NX", "D", "false", domesticEquityChartTR, "NX"},
		{"005930", "UN", "1m", "false", domesticMinuteChartTR, "UN"},
		{"0001", "J", "W", "true", "FHKUP03500100", "U"},
		{"1001", "J", "1m", "true", "FHKUP03500200", "U"},
		{"0001", "J", "5m", "true", "FHKUP03500200", "U"},
	} {
		uri := fmt.Sprintf("/internal/candle-ingestion/history-cache/%s?axis=%s&period=%s&adjusted=%s&from=20261002&to=20261002", test.symbol, test.axis, test.period, test.adjusted)
		r, err := app.Test(httptest.NewRequest("GET", uri, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil || string(body) != `{"output2":[],"rt_cd":"0"}` {
			t.Fatalf("history-cache response bytes changed: %s err=%v", body, err)
		}
		if r.StatusCode != 200 || tr != test.tr || axis != test.wantAxis || r.Header.Get("X-MTD-History-Priority") != "prod_collection_share" {
			t.Fatalf("status=%d tr=%s axis=%s", r.StatusCode, tr, axis)
		}
		if test.tr == domesticMinuteChartTR && (len(fakeTick) != 1 || fakeTick[0] != "") {
			t.Fatalf("KIS spec: FID_FAKE_TICK_INCU_YN must be sent blank, got %q", fakeTick)
		}
		if test.period == "5m" && interval != "300" {
			t.Fatalf("native index interval=%s, want 300 seconds", interval)
		}
		if test.symbol == "005930" && test.period == "D" && adjustment != map[string]string{"true": "0", "false": "1"}[test.adjusted] {
			t.Fatal("adjustment lost")
		}
	}
	before := calls
	r, err := app.Test(httptest.NewRequest("GET", "/internal/candle-ingestion/history-cache/0001?axis=NX&period=D&adjusted=true&from=20261002&to=20261002", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 400 || calls != before {
		t.Fatal("invalid benchmark axis was sent")
	}
}
