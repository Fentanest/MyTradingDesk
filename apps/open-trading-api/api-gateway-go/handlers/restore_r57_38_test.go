package handlers

import "testing"

// R57-38: 미검증 NXT 수수료 행이 공시 요율을 갖고 있으면 그 요율은 숨기지 않되,
// 검증된 요율("applied")과 구분해 「참고 계산」(estimated)으로 사용자에게 밝혀야 한다.
func TestRestoreR57Row38UnverifiedNXTRateLabeledEstimated(t *testing.T) {
	deps, _, _ := pricingFixtureDeps(t)
	contract := deps.PricingContract
	rate := "0.002"
	for i := range contract.BrokerPricing {
		row := &contract.BrokerPricing[i]
		if row.RowID == "kis.kr.stock.nxt" {
			row.NotionalRate, row.Rules, row.Fixed, row.PerShare = &rate, nil, nil, nil
			row.Resolution, row.ResolverEligible = "unverified", false
		}
	}
	var nxt, krx *pricingSettingsRowDTO
	rows := pricingSettingsRows(contract, contract, nil, nil)
	for i := range rows {
		switch rows[i].RowID {
		case "kis.kr.stock.nxt":
			nxt = &rows[i]
		case "kis.kr.stock.krx":
			krx = &rows[i]
		}
	}
	if nxt == nil || krx == nil {
		t.Fatal("missing kis kr stock rows")
	}
	if nxt.CalculationBadgeCode != "estimated" || nxt.CalculationBadge != "공식 기본 요율 · 참고 계산" || nxt.Current == nil || nxt.Current.NotionalRate == nil || *nxt.Current.NotionalRate != "0.002" {
		t.Fatalf("unverified NXT row not shown as estimated with its rate: %+v", nxt)
	}
	if krx.CalculationBadgeCode == "estimated" {
		t.Fatalf("verified KRX row must stay distinguishable from the unverified NXT row: %+v", krx)
	}
}
