package kis

import (
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"testing"
	"time"
)

func TestHistoryCacheKeepsProdReservedShareAndReadOnlyTuples(t *testing.T) {
	t.Setenv("KIS_COLLECTION_RPS", "10")
	t.Setenv("KIS_PROD_COLLECTION_PERCENT", "50")
	pool := newHistoryBudget(auth.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture"}))
	if pool.interval != 200*time.Millisecond {
		t.Fatal("history escaped single PROD collection share")
	}
	for _, x := range []struct{ path, tr string }{
		{"/uapi/domestic-stock/v1/quotations/inquire-daily-indexchartprice", "FHKUP03500100"},
		{"/uapi/domestic-stock/v1/quotations/inquire-time-indexchartprice", "FHKUP03500200"},
	} {
		if !historyCollectionTuple("history_cache", "GET", x.path, x.tr) || historyCollectionTuple("history_cache", "POST", x.path, x.tr) {
			t.Fatal("chart is not paced")
		}
	}
	if historyCollectionTuple("execution", "POST", "/uapi/domestic-stock/v1/trading/order-cash", "TTTC0802U") {
		t.Fatal("history reached an order tuple")
	}
}

func TestHistoryIndexFiveMinuteAdmissionKeepsExactTuple(t *testing.T) {
	q := map[string]string{"FID_COND_MRKT_DIV_CODE": "U", "FID_INPUT_HOUR_1": "300", "FID_ETC_CLS_CODE": "1", "FID_PW_DATA_INCU_YN": "Y"}
	if !historyCollectionPeriod("FHKUP03500200", q) {
		t.Fatal("native 5m index must use the existing collection budget")
	}
	q["FID_INPUT_HOUR_1"] = "301"
	if historyCollectionPeriod("FHKUP03500200", q) {
		t.Fatal("arbitrary intervals must remain blocked")
	}
	q["FID_INPUT_HOUR_1"] = "300"
	q["FID_ETC_CLS_CODE"] = "0"
	if historyCollectionPeriod("FHKUP03500200", q) {
		t.Fatal("after-hours tuple must remain blocked")
	}
}
