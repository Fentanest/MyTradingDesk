package main

import "testing"

// 총괄 판정 B(복원): t8451 의 거래소 구분(exchgubun)이 잘못된 값("", "BAD")이면 증권사로 보내기 전에 거절한다.
// 원문: 9d89a277^ cal0h_test.go TestCAL0hOtherTransportWindowContractUnchanged 의 venue 반복(U·""·BAD 가 창 밖이면 거절).
// 주말 창 게이트(U 포함)는 사용자 결정으로 평일 허용이 되었으므로 U 는 단언하지 않고, 값 자체가 틀린 입력만 단언한다.
// 알려진 실패(결함 RB-EXCHGUBUN): 창 게이트와 함께 이 입력이 막히는 효과도 사라져 지금은 검증 없이 통과한다.
func TestRestoreRBT8451InvalidExchangeCodeIsRejectedBeforeSend(t *testing.T) {
	for _, venue := range []string{"", "BAD"} {
		req := executeFixture("t8451", "background", map[string]any{
			"t8451InBlock": map[string]any{"gubun": "3", "exchgubun": venue},
		})
		if err := validateExecuteRequest(req, officialTRContracts()[req.TR]); err == nil {
			t.Errorf("invalid t8451 exchgubun %q was accepted", venue)
		}
	}
	for _, venue := range []string{"K", "N", "U"} {
		req := executeFixture("t8451", "background", map[string]any{
			"t8451InBlock": map[string]any{"gubun": "3", "exchgubun": venue},
		})
		if err := validateExecuteRequest(req, officialTRContracts()[req.TR]); err != nil {
			t.Errorf("valid t8451 exchgubun %q rejected: %v", venue, err)
		}
	}
}
