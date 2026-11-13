package main

import "testing"

// docs/broker-apis LS t8412/t8452: krx_mmk_gubun 은 2026-10-22 부터 필수 1자리 입력이다
// ('Y' 정규장, 공백 등 그 밖은 전체). 항목이 없거나 자릿수가 틀린 요청은 보내기 전에 거절한다.
func TestMinuteChartRequiresKrxMmkGubunBeforeSend(t *testing.T) {
	for _, tr := range []string{"t8412", "t8452"} {
		for _, bad := range []map[string]any{
			{"shcode": "005930", "ncnt": 1},
			{"shcode": "005930", "ncnt": 1, "krx_mmk_gubun": ""},
			{"shcode": "005930", "ncnt": 1, "krx_mmk_gubun": "YY"},
			{"shcode": "005930", "ncnt": 1, "krx_mmk_gubun": 1},
			{"shcode": "005930", "ncnt": 1, "krx_mmk_gubun": "N"},
		} {
			req := executeFixture(tr, "background", map[string]any{tr + "InBlock": bad})
			req.Caller = "repair-w2"
			if err := validateExecuteRequest(req, officialTRContracts()[tr]); err == nil {
				t.Errorf("%s body %v without a valid krx_mmk_gubun was accepted", tr, bad)
			}
		}
		for _, gubun := range []string{"Y", " "} {
			req := executeFixture(tr, "background", map[string]any{
				tr + "InBlock": map[string]any{"shcode": "005930", "ncnt": 1, "krx_mmk_gubun": gubun},
			})
			req.Caller = "repair-w2"
			if err := validateExecuteRequest(req, officialTRContracts()[tr]); err != nil {
				t.Errorf("%s krx_mmk_gubun %q rejected: %v", tr, gubun, err)
			}
		}
	}
}
