package main

import "testing"

func bar(ts int64, close float64, sess string) *minuteBar {
	return &minuteBar{Ts: ts, Open: close, High: close, Low: close, Cls: close, Vol: 3, Sess: sess}
}

// 빈 분은 **직전 종가로 평평하게, 거래량 0** — 스토어 규약과 같은 모양이어야 한다.
func TestGapFillersShape(t *testing.T) {
	got := gapFillers(bar(60_000, 100, "regular"), 60_000+5*60, "regular")
	if len(got) != 4 {
		t.Fatalf("60,000 과 +5분 사이는 4개여야 한다, got %d", len(got))
	}
	for i, b := range got {
		wantTs := int64(60_000 + (i+1)*60)
		if b.Ts != wantTs {
			t.Fatalf("[%d] ts=%d want %d", i, b.Ts, wantTs)
		}
		if b.Open != 100 || b.High != 100 || b.Low != 100 || b.Cls != 100 {
			t.Fatalf("[%d] OHLC 가 직전 종가로 평평하지 않다: %+v", i, b)
		}
		if b.Vol != 0 {
			t.Fatalf("[%d] 채움 봉의 거래량은 0 이어야 한다, got %v", i, b.Vol)
		}
		if b.Sess != "regular" {
			t.Fatalf("[%d] 세션 라벨이 직전 봉과 달라졌다: %q", i, b.Sess)
		}
	}
}

// 연속한 분은 채울 것이 없다.
func TestGapFillersAdjacentMinuteIsNoop(t *testing.T) {
	if got := gapFillers(bar(60_000, 100, "regular"), 60_060, "regular"); got != nil {
		t.Fatalf("붙어 있는 분은 채우지 않는다, got %d", len(got))
	}
}

// 세션이 바뀌면 채우지 않는다 — 채운 봉에 어느 라벨을 달지가 임의가 된다.
func TestGapFillersStopsAtSessionChange(t *testing.T) {
	if got := gapFillers(bar(60_000, 100, "nxt_pre"), 60_000+10*60, "regular"); got != nil {
		t.Fatalf("세션 경계를 넘어 채웠다: %d개", len(got))
	}
}

// 세션 코드를 모르면 채우지 않는다(라벨을 지어내지 않는다).
func TestGapFillersSkipsUnknownSession(t *testing.T) {
	if got := gapFillers(bar(60_000, 100, ""), 60_000+10*60, ""); got != nil {
		t.Fatalf("세션 미상인데 채웠다: %d개", len(got))
	}
}

// 야간 공백은 세션 코드가 같아도 채우지 않는다. `regular` 는 날마다 반복되므로
// 상한이 없으면 어제 종가와 오늘 시가 사이에 가짜 봉이 밤새 생긴다.
func TestGapFillersRefusesOvernightGap(t *testing.T) {
	overnight := int64(candleFillMaxGap/1e9) + 60
	if got := gapFillers(bar(60_000, 100, "regular"), 60_000+overnight, "regular"); got != nil {
		t.Fatalf("상한을 넘는 공백을 채웠다: %d개", len(got))
	}
	// 상한 바로 아래는 채운다 — 경계가 실제로 그 자리인지 고정한다.
	justUnder := int64(candleFillMaxGap/1e9) - 60
	if got := gapFillers(bar(60_000, 100, "regular"), 60_000+justUnder, "regular"); len(got) == 0 {
		t.Fatalf("상한 미만인데 채우지 않았다")
	}
}

// 채움 봉은 **오름차순**이어야 한다. Lua 는 꼬리 ts 보다 큰 것만 append 하고 작으면
// stale 로 거부하므로, 순서가 뒤집히면 채움이 통째로 버려진다.
func TestGapFillersAscending(t *testing.T) {
	got := gapFillers(bar(60_000, 100, "regular"), 60_000+30*60, "regular")
	for i := 1; i < len(got); i++ {
		if got[i].Ts <= got[i-1].Ts {
			t.Fatalf("오름차순이 아니다: [%d]=%d [%d]=%d", i-1, got[i-1].Ts, i, got[i].Ts)
		}
	}
	if len(got) > 0 && got[0].Ts <= 60_000 {
		t.Fatalf("첫 채움 봉이 직전 봉보다 뒤여야 한다: %d", got[0].Ts)
	}
}
