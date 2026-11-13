package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sync/atomic"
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

// api-gateway 가 화면 진입 체결 조회에 실제로 보내는 요청(고정 계약 파일 — 게이트웨이 시험이 같은 요청임을 단언)을
// 실제 Egress 에 넣고 증권사만 가짜 503/IGW00201 로 바꾼다. 물리 전송은 정확히 1회여야 한다(재시도로 덮지 않는다).
func TestRecentTradesGatewayRequestIsSinglePhysicalSendAgainstBroker503(t *testing.T) {
	raw, err := os.ReadFile("../../../tests/fixtures/ls/recent-trades-execute-wire.json")
	if err != nil {
		t.Fatal(err)
	}
	var wires map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wires); err != nil {
		t.Fatal(err)
	}
	for _, tr := range []string{"t8454", "g3102"} {
		t.Run(tr, func(t *testing.T) {
			var calls atomic.Int64
			egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
					return
				}
				calls.Add(1)
				w.WriteHeader(503)
				_, _ = w.Write([]byte(`{"rsp_cd":"IGW00201"}`))
			})
			var req ExecuteRequest
			if err := json.Unmarshal(wires[tr], &req); err != nil {
				t.Fatal(err)
			}
			if req.MaxPhysicalAttempts != 1 || req.TR != tr {
				t.Fatalf("fixture request lost its single-attempt limit: %+v", req)
			}
			req.RequestID = "recent-trades-" + tr
			result, err := egress.Execute(context.Background(), req)
			if err != nil || result.Attempts != 1 || calls.Load() != 1 {
				t.Fatalf("%s: result=%+v err=%v physical sends=%d", tr, result, err, calls.Load())
			}
		})
	}
}
