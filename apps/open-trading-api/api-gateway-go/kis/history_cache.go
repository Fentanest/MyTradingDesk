package kis

import "net/http"

// SPLIT-P3A: narrow chart origin reuses the existing PROD collection limiter.
// Original ledger-ingestion tuples retain their old admission contract.
func historyCollectionTuple(origin, method, path, tr string) bool {
	if origin != "history_cache" || method != http.MethodGet {
		return false
	}
	return (path == "/uapi/domestic-stock/v1/quotations/inquire-daily-itemchartprice" && tr == "FHKST03010100") ||
		(path == "/uapi/domestic-stock/v1/quotations/inquire-time-dailychartprice" && tr == "FHKST03010230") ||
		(path == "/uapi/domestic-stock/v1/quotations/inquire-daily-indexchartprice" && tr == "FHKUP03500100") ||
		(path == "/uapi/domestic-stock/v1/quotations/inquire-time-indexchartprice" && tr == "FHKUP03500200")
}
func historyCollectionPeriod(tr string, q map[string]string) bool {
	if tr == "FHKUP03500200" {
		switch q["FID_INPUT_HOUR_1"] {
		case "60", "300", "600", "3600":
			return q["FID_COND_MRKT_DIV_CODE"] == "U" && q["FID_ETC_CLS_CODE"] == "1" && q["FID_PW_DATA_INCU_YN"] == "Y"
		default:
			return false
		}
	}
	if tr == "FHKST03010230" {
		return (q["FID_COND_MRKT_DIV_CODE"] == "J" || q["FID_COND_MRKT_DIV_CODE"] == "NX" || q["FID_COND_MRKT_DIV_CODE"] == "UN") && q["FID_PW_DATA_INCU_YN"] == "N" && q["FID_FAKE_TICK_INCU_YN"] == ""
	}
	if tr == "FHKST03010100" || tr == "FHKUP03500100" {
		switch q["FID_PERIOD_DIV_CODE"] {
		case "D", "W", "M", "Y":
			return true
		}
	}
	return false
}
