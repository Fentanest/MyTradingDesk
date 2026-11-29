package handlers

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// 요구 8(복원): 사용자가 고른 축의 가격·등락값(change, change_pct)·원본 거래 시각이 같은 기록에서 나온다.
// 같은 날짜의 전일 종가는 하나(129-7.8=121.2)이므로 각 축 등락값은 그 축 가격 기준이다.
// 원문: 1cea0c2d^ wts_kr_last_trend_test.go (ChangePct == 6.44 단언이 이후 삭제됨). 축마다 서로 다른 등락값을 둬 섞임을 잡는다.
func TestRestoreR8SelectedAxisChangeAndTradeTimeComeFromTheSameRecord(t *testing.T) {
	for _, market := range []string{"kr", "us"} {
		axes := map[string][]string{"kr": {"krx", "nxt", "unified"}, "us": {"regular", "after", "premarket"}}[market]
		early := n14BRecord(market, "005930", axes[0], "2026-11-11", "2026-11-11T06:30:00Z", 121)
		early.Payload["change"], early.Payload["change_pct"] = "-0.2", "-0.17"
		late := n14BRecord(market, "005930", axes[1], "2026-11-11", "2026-11-11T10:59:59Z", 129)
		late.Payload["change"], late.Payload["change_pct"] = "7.8", "6.44"
		d := &Deps{LastKnownQuotes: n14BWriteRecords(t, early, late)}
		for _, tc := range []struct {
			axis, selected, quotedAt string
			price, change, pct       float64
		}{
			{axes[0], axes[0], "2026-11-11T06:30:00Z", 121, -0.2, -0.165},
			{axes[1], axes[1], "2026-11-11T10:59:59Z", 129, 7.8, 6.44},
		} {
			got := selectLastKnownPrice(context.Background(), d, market, tc.axis, "005930", marketdata.Quote{}, time.Date(2026, 11, 14, 0, 0, 0, 0, kstZone))
			if got.Price == nil || *got.Price != tc.price || got.QuoteAxis != tc.selected {
				t.Fatalf("%s/%s price/axis: %+v", market, tc.axis, got)
			}
			if got.Change == nil || math.Abs(*got.Change-tc.change) > 0.01 || got.ChangePct == nil || math.Abs(*got.ChangePct-tc.pct) > 0.01 {
				t.Fatalf("%s/%s change borrowed from another axis: change=%v pct=%v want %v/%v", market, tc.axis, deref(got.Change), deref(got.ChangePct), tc.change, tc.pct)
			}
			if got.QuotedAt == nil || *got.QuotedAt != tc.quotedAt {
				t.Fatalf("%s/%s trade time does not belong to the selected axis: %v", market, tc.axis, got.QuotedAt)
			}
		}
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}
