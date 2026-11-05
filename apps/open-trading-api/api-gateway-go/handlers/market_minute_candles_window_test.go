package handlers

import (
	"sync"
	"testing"
	"time"
)

// bar: KST 벽시계 → 응답 봉(ts 는 **초**).
func bar(y int, m time.Month, d, h, min int) minuteOutCandle {
	kst := time.FixedZone("KST", 9*60*60)
	return minuteOutCandle{Ts: time.Date(y, m, d, h, min, 0, 0, kst).Unix(), C: 100}
}

// 회귀 고정: `?days=N` 이 실제로 조회 창을 좁힌다.
//
// 예전에는 이 파라미터를 읽는 코드가 게이트웨이에도 엔진에도 없어서 days=1 이든
// 20 이든 매번 같은 3,000봉이 나갔다("최근 며칠만 달라"를 표현할 방법이 아예
// 없었다).
func TestMinuteTradingDayTailKeepsLastNTradingDays(t *testing.T) {
	// 8/13(목) 2봉, 8/14(금) 2봉. 그 뒤 8/15(광복절)·8/16(일)·8/17(월 장전) 은
	// 봉이 없다 — 이게 국장의 실제 모습이다.
	bars := []minuteOutCandle{
		bar(2026, 8, 13, 9, 0), bar(2026, 8, 13, 15, 30),
		bar(2026, 8, 14, 9, 0), bar(2026, 8, 14, 15, 30),
	}

	// **핵심 회귀**: days=1 을 "오늘(=휴장일) 00:00 이후"로 번역하면 0봉이 된다.
	// 데이터 자신에게 물으면 마지막으로 봉이 있던 날(8/14)이 남는다.
	got := minuteTradingDayTail(bars, "1")
	if len(got) != 2 || got[0].Ts != bars[2].Ts {
		t.Fatalf("days=1 은 마지막 거래일(8/14) 2봉이어야 한다: %d봉", len(got))
	}
	if got := minuteTradingDayTail(bars, "2"); len(got) != 4 {
		t.Fatalf("days=2 는 8/13+8/14 = 4봉이어야 한다: %d봉", len(got))
	}
	// 있는 것보다 많이 달라고 해도 있는 만큼만 — 지어내지 않는다.
	if got := minuteTradingDayTail(bars, "30"); len(got) != 4 {
		t.Fatalf("days=30 은 가진 4봉 전부여야 한다: %d봉", len(got))
	}
	// 없거나 잘못된 값은 무필터(기존 동작).
	for _, raw := range []string{"", "  ", "0", "-3", "abc"} {
		if got := minuteTradingDayTail(bars, raw); len(got) != 4 {
			t.Fatalf("days=%q 는 자르지 않아야 한다: %d봉", raw, len(got))
		}
	}
	if got := minuteTradingDayTail(nil, "1"); len(got) != 0 {
		t.Fatalf("빈 입력은 빈 출력이어야 한다: %d봉", len(got))
	}
}

// 경계는 **KST 달력일**이다. 봉 ts 를 서버 로컬 타임존으로 읽으면 15:30 KST 와
// 20:00 KST 가 서로 다른 날로 갈려 days=1 이 반나절만 준다.
func TestMinuteTradingDayTailUsesKSTNotServerLocal(t *testing.T) {
	// 같은 KST 하루 안이지만 UTC 로는 8/13 과 8/14 로 갈리는 두 봉.
	bars := []minuteOutCandle{
		bar(2026, 8, 13, 9, 0),  // UTC 8/13 00:00
		bar(2026, 8, 14, 9, 0),  // UTC 8/14 00:00
		bar(2026, 8, 14, 20, 0), // UTC 8/14 11:00 — KST 로는 여전히 8/14
	}
	got := minuteTradingDayTail(bars, "1")
	if len(got) != 2 || got[0].Ts != bars[1].Ts {
		t.Fatalf("8/14 의 두 봉(09:00·20:00 KST)이 한 날로 묶여야 한다: %d봉", len(got))
	}
}

// 회귀 고정: 수급 호출 게이트는 sleep 동안 잠금을 잡지 않는다.
//
// 예전 구현은 `mu.Lock(); defer Unlock()` 안에서 350ms 를 잤다. 그러면 백필
// goroutine 이 종목 루프를 도는 동안 전경 요청이 전부 그 잠금 뒤에 줄섰다.
// 되돌리면 아래 `TryLock` 이 실패한다.
func TestInvestorFlowSlotDoesNotHoldTheLockWhileSleeping(t *testing.T) {
	// 다음 슬롯을 한 시간 뒤로 잡아 두면 대기자는 반드시 자기 슬롯까지 잔다.
	// 그 잠을 시험 훅이 붙잡아, 대기자가 잠든 동안 잠금이 비어 있는지 확인한다
	// (고정 sleep 뒤 TryLock 으로 상태를 추측하지 않는다).
	investorFlowRateLimiter.mu.Lock()
	investorFlowRateLimiter.nextRun = time.Now().Add(time.Hour)
	investorFlowRateLimiter.mu.Unlock()
	sleeping := make(chan struct{}, 1)
	wake := make(chan struct{})
	realSleep := investorFlowSleep
	investorFlowSleep = func(time.Duration) {
		select {
		case sleeping <- struct{}{}:
		default:
		}
		<-wake
	}
	var wakeOnce sync.Once
	wakeAll := func() { wakeOnce.Do(func() { close(wake) }) }
	t.Cleanup(func() {
		wakeAll()
		investorFlowSleep = realSleep
		investorFlowRateLimiter.mu.Lock()
		investorFlowRateLimiter.nextRun = time.Time{}
		investorFlowRateLimiter.mu.Unlock()
	})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		waitInvestorFlowCallSlot() // 자기 슬롯까지 잔다
	}()
	select {
	case <-sleeping:
	case <-time.After(testWaitLimit(t)):
		wakeAll()
		wg.Wait() // 훅을 되돌리기 전에 대기자가 끝나게 한다
		t.Fatal("대기자가 자기 슬롯 대기에 들어가지 않았다")
	}
	if !investorFlowRateLimiter.mu.TryLock() {
		wakeAll()
		wg.Wait()
		t.Fatal("waitInvestorFlowCallSlot 이 sleep 내내 잠금을 잡고 있다")
	}
	investorFlowRateLimiter.mu.Unlock()
	wakeAll()
	wg.Wait()
}

// 유량은 그대로 — 예약이 pause 간격으로 체인되므로 3콜에 2×pause 가 걸린다.
func TestInvestorFlowSlotStillPacesCalls(t *testing.T) {
	investorFlowRateLimiter.mu.Lock()
	investorFlowRateLimiter.nextRun = time.Time{}
	investorFlowRateLimiter.mu.Unlock()

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			waitInvestorFlowCallSlot()
		}()
	}
	wg.Wait()
	if elapsed := time.Since(start); elapsed < 2*investorFlowCallPause {
		t.Fatalf("3콜은 최소 2×pause(%v) 가 걸려야 한다: %v", 2*investorFlowCallPause, elapsed)
	}
}

// Selection follows provider date input, while explicit ranges retain every
// selected date even if days=1. A provisional history tail is never current.
func TestChartMinuteSelectionPreservesRangeAndCurrentEvidence(t *testing.T) {
	for _, market := range []string{"kr", "us"} {
		t.Run(market, func(t *testing.T) {
			dateOf := chartSeriesPolicies[market].minuteDate
			old := minuteOutCandle{Ts: time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC).Unix(), Finality: "forming", CaptureCoverage: "partial"}
			last := minuteOutCandle{Ts: time.Date(2026, 11, 3, 15, 0, 0, 0, time.UTC).Unix(), Finality: "provisional"}
			rows := []minuteOutCandle{last, old}
			got := selectChartMinuteRows(rows, 10, "20261102", "20261103", "1", dateOf)
			if len(got) != 2 || got[0].Ts != old.Ts || currentMinuteBar(got).Ts != old.Ts {
				t.Fatal("explicit range or row evidence changed", got)
			}
			got = selectChartMinuteRows(rows, 10, "", "", "1", dateOf)
			if len(got) != 1 || got[0].Ts != last.Ts || currentMinuteBar(got) != nil {
				t.Fatal("historical provisional tail became current", got)
			}
			facts := engineSeriesFacts{CurrentBarState: "not_expected"}
			applyCurrentMinuteFacts(&facts, currentMinuteBar(got))
			if facts.CurrentBarState != "not_expected" || facts.CurrentBarTs != nil {
				t.Fatal("missing forming evidence promoted", facts)
			}
		})
	}
}
