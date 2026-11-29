package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// 총괄 판정 D(확인 시험): 「오늘 날짜의 거래량 0 평평한 행은 마지막 값 후보에서 뺀다」는 판정의 결과를,
// 거래정지 종목에서 화면에 무엇이 나오는지 값으로 못 박는다 — 직전 거래일 종가와 그 날짜가 나오고 「-」(값 없음)가 되지 않는다.
func TestRestoreRDHaltedStockShowsPriorTradedCloseAndItsDate(t *testing.T) {
	const code = "005930"
	data := preopenSources{rows: map[string][]chartCacheBar{}}
	for _, axis := range []string{"J", "NX", "UN"} {
		key := preopenKey(chartCacheKey{Market: "kr", Axis: axis, Session: axis, Timeframe: "D"})
		rows := []chartCacheBar{
			preopenBar("2026-11-10T00:00:00Z", 48000, 900),
			preopenBar("2026-11-11T00:00:00Z", 50000, 1000), // 마지막 거래일
			preopenBar("2026-11-12T00:00:00Z", 50000, 0),    // 오늘: 거래정지로 거래량 0 의 평평한 행
		}
		data.rows[key] = rows
		data.rows[key[:len(key)-len("false")]+"true"] = rows
	}
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	defer core.Close()
	d := preopenDeps(t, "kr", core.URL)
	for _, axis := range []string{"krx", "nxt", "unified"} {
		q := selectLastKnownPrice(context.Background(), d, "kr", axis, code, marketdata.Quote{}, d.OrderAuthority.Now())
		if q.Price == nil || *q.Price != 50000 {
			t.Fatalf("%s: halted stock must show the last traded close 50000, got %+v", axis, q)
		}
		if q.PriceDate != "2026-11-11" {
			t.Fatalf("%s: the shown close must carry the last traded date, got %q (%+v)", axis, q.PriceDate, q)
		}
		if !q.DisplayOnly {
			t.Fatalf("%s: stored close must be marked display-only: %+v", axis, q)
		}
	}
}
