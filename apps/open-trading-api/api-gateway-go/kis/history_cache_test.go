package kis

import (
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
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

func TestHistoryIndexMinuteAdmissionKeepsExactTuple(t *testing.T) {
	q := map[string]string{"FID_COND_MRKT_DIV_CODE": "U", "FID_ETC_CLS_CODE": "1", "FID_PW_DATA_INCU_YN": "Y"}
	for _, seconds := range []string{"60", "300", "600", "3600"} {
		q["FID_INPUT_HOUR_1"] = seconds
		if !historyCollectionPeriod("FHKUP03500200", q) {
			t.Errorf("confirmed interval %s did not enter the collection budget", seconds)
		}
	}
	for _, seconds := range []string{"180", "301", "900", "1800", "7200", "14400"} {
		q["FID_INPUT_HOUR_1"] = seconds
		if historyCollectionPeriod("FHKUP03500200", q) {
			t.Errorf("unconfirmed interval %s entered the collection budget", seconds)
		}
	}
	q["FID_INPUT_HOUR_1"] = "300"
	q["FID_ETC_CLS_CODE"] = "0"
	if historyCollectionPeriod("FHKUP03500200", q) {
		t.Fatal("after-hours tuple must remain blocked")
	}
	q["FID_ETC_CLS_CODE"] = "1"
	q["FID_PW_DATA_INCU_YN"] = "N"
	if historyCollectionPeriod("FHKUP03500200", q) {
		t.Fatal("prior-data flag N must remain blocked")
	}
}
