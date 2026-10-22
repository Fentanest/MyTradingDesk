package main

import (
	"testing"
	"time"
)

// 캔들 ts 는 **진짜 UTC epoch**(절대 시각)여야 한다.
//
// 2026-07-30 정규화 이전에는 KST 벽시계를 UTC 로 인코딩해 실제보다 9시간
// 앞섰다. 그 상태로는 `now()` 와 비교하면 어긋나고, 미장(ET + DST)을 같은
// 저장소에 넣으면 규약이 성립하지 않는다. 여기가 뚫리면 실시간 봉과 저장 봉이
// 다시 갈린다.
func TestMinuteTsKSTReturnsTrueUTCEpoch(t *testing.T) {
	// 2026-05-04 09:00 KST = 2026-05-04 00:00 UTC
	kst := time.FixedZone("KST", 9*3600)
	tick := time.Date(2026, 5, 4, 9, 0, 30, 0, kst)

	got := minuteTsKST(tick)
	want := time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC).Unix()
	if got != want {
		t.Fatalf("minuteTsKST = %d, want %d (차이 %d초)", got, want, got-want)
	}

	// UTC 로 읽으면 00:00, KST 로 읽으면 09:00 이어야 한다.
	if u := time.Unix(got, 0).UTC(); u.Hour() != 0 {
		t.Errorf("UTC 로 %02d시 — 00시여야 한다", u.Hour())
	}
	if k := time.Unix(got, 0).In(kst); k.Hour() != 9 {
		t.Errorf("KST 로 %02d시 — 09시여야 한다", k.Hour())
	}
}

// 초는 버리고 분 경계로 내림해야 한다.
func TestMinuteTsKSTFloorsToMinute(t *testing.T) {
	kst := time.FixedZone("KST", 9*3600)
	a := minuteTsKST(time.Date(2026, 5, 4, 9, 3, 1, 0, kst))
	b := minuteTsKST(time.Date(2026, 5, 4, 9, 3, 59, 0, kst))
	if a != b {
		t.Fatalf("같은 분인데 ts 가 다르다: %d vs %d", a, b)
	}
}

// 거래일은 KST 달력일이다(국장 체결·호가 date, 예상체결 trading_date). UTC 로 읽으면
// 09:00 KST 개장 프레임이 전일로 찍힌다. 장 마감 후(16:46)도 같은 거래일이다.
func TestKSTTradeDateIsKST(t *testing.T) {
	if got := kstTradeDate(time.Date(2026, 8, 3, 0, 30, 0, 0, time.UTC)); got != "20260803" { // 09:30 KST
		t.Errorf("kstTradeDate(09:30 KST)=%q want 20260803", got)
	}
	if got := kstTradeDate(time.Date(2026, 8, 3, 7, 46, 0, 0, time.UTC)); got != "20260803" { // 16:46 KST
		t.Errorf("장 마감 후 거래일=%q want 20260803", got)
	}
	if got := kstTradeDate(time.Date(2026, 8, 3, 23, 30, 0, 0, time.UTC)); got != "20260804" { // 08:30 KST 다음 날
		t.Errorf("KST 자정 이후 거래일=%q want 20260804", got)
	}
}
