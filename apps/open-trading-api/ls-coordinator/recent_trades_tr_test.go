package main

import (
	"testing"
	"time"
)

// 체결 목록 초기값 TR 의 공식 한도·경로(docs/broker-apis ls-sec-openapi-tr-field-spec-ko.md
// 3890 t8454 초당 1, 7599 g3102 초당 10; apis-public-20261111.json transactionPerSec).
func TestRecentTradeTRsRegisteredAtOfficialLimits(t *testing.T) {
	rates := officialRateTable()
	for tr, perSecond := range map[string]float64{"t8454": 1, "g3102": 10} {
		want := time.Duration(float64(time.Second)/perSecond*1.10 + 0.5)
		if rates[tr] != want {
			t.Fatalf("%s interval=%v want=%v", tr, rates[tr], want)
		}
	}
	paths := map[string]string{"t8454": "/stock/market-data", "g3102": "/overseas-stock/market-data"}
	for tr, path := range paths {
		if got := officialTRContracts()[tr].Path; got != path || officialTRContracts()[tr].Order {
			t.Fatalf("%s contract path=%q", tr, got)
		}
	}
}
