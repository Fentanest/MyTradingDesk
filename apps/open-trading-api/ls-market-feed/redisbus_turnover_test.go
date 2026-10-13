package main

import "testing"

// LS 실시간 체결의 누적거래대금(`value`)은 **백만원** 단위다(2026-08-04 장중 실측,
// normalizeTurnoverUnit 주석의 3종목 대조). 버스의 다른 금액 필드는 전부 원이라
// 여기서 원으로 맞춘다. 이 축이 틀어지면 화면의 거래대금이 조용히 1e6 배 어긋난다.
func TestNormalizeTurnoverUnitConvertsMillionsToWon(t *testing.T) {
	// 042660 실측: value 48,759(백만) → 48,759,000,000원.
	snap := map[string]string{"turnover": "48759"}
	normalizeTurnoverUnit(snap)
	if got := snap["turnover"]; got != "48759000000" {
		t.Fatalf("turnover = %q, want 48759000000", got)
	}
}

func TestNormalizeTurnoverUnitKeepsLargeValuesExact(t *testing.T) {
	// 005930 실측: 3,169,667백만 = 3.169667조. float64 정수 정밀도(2^53) 안이라
	// 반올림 오차 없이 떨어져야 한다.
	snap := map[string]string{"turnover": "3169667"}
	normalizeTurnoverUnit(snap)
	if got := snap["turnover"]; got != "3169667000000" {
		t.Fatalf("turnover = %q, want 3169667000000", got)
	}
}

// 값이 없거나 못 읽으면 **지어내지 않고 지운다** — 잘못된 단위로 남기는 것보다
// 없는 편이 낫다(소비층은 turnover 부재를 이미 처리한다).
func TestNormalizeTurnoverUnitDropsUnusableValues(t *testing.T) {
	for _, raw := range []string{"", "N/A", "0", "-1"} {
		snap := map[string]string{"turnover": raw, "price": "100"}
		normalizeTurnoverUnit(snap)
		if _, ok := snap["turnover"]; ok {
			t.Fatalf("raw %q: turnover 가 남았다(%q)", raw, snap["turnover"])
		}
		if snap["price"] != "100" {
			t.Fatalf("raw %q: 다른 필드를 건드렸다", raw)
		}
	}
}

// 필드 자체가 없는 프레임(체결 TR 이 value 를 안 싣는 회차)은 무해하게 지나가야 한다.
func TestNormalizeTurnoverUnitIgnoresMissingField(t *testing.T) {
	snap := map[string]string{"price": "100"}
	normalizeTurnoverUnit(snap)
	if _, ok := snap["turnover"]; ok {
		t.Fatal("없던 turnover 를 만들어냈다")
	}
}

// 별칭 회귀 방지: `tamt` 는 주문/약정 계열 TR 의 필드라 체결 프레임에 없다.
// 체결 TR(US3/S3_/K3_/NS3)의 누적거래대금은 `value` 다.
func TestTradeAliasesIncludeValueForTurnover(t *testing.T) {
	for _, f := range tradeFieldAliases {
		if f.out != "turnover" {
			continue
		}
		for _, a := range f.aliases {
			if a == "value" {
				return
			}
		}
		t.Fatalf("turnover 별칭에 value 가 없다: %v", f.aliases)
	}
	t.Fatal("turnover 별칭 정의를 찾지 못했다")
}
