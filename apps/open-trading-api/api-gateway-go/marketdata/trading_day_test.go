package marketdata

import (
	"testing"
	"time"
)

func kstAt(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, kstZone)
}

// md:last / md:orderbook TTL 을 26h 로 늘린 뒤 **TTL 은 더 이상 거래일 경계가 아니다**.
// 다음 거래일 개장 시점에 전일 스냅샷이 살아 있으므로, 전일 값이 오늘 실시간으로
// 새어 나가지 않는지가 이 가드의 존재 이유다.
func TestFromTradingDayRejectsPreviousDaySnapshot(t *testing.T) {
	// 8/3 15:30 에 찍힌 마지막 스냅샷을, 8/4 09:00 개장 시점에 읽는다.
	q := Quote{Present: true, Date: "20260803", RecvTs: kstAt(2026, 8, 3, 15, 30).UnixMilli()}
	if q.FromTradingDay(kstAt(2026, 8, 4, 9, 0)) {
		t.Fatal("전일 스냅샷이 오늘 것으로 통과했다")
	}
}

// 반대로 **마감 후 같은 날 저녁**은 통과해야 한다 — 이게 TTL 을 늘린 이유다.
// 종전 1h TTL 에서는 16:30 에 만료돼 그 뒤 데스크가 켜져 있으면 종목마다 KIS 로
// 폴백해 저녁 내내 분당 수십 콜이 나갔다.
func TestFromTradingDayAcceptsSameDayAfterClose(t *testing.T) {
	q := Quote{Present: true, Date: "20260804", RecvTs: kstAt(2026, 8, 4, 15, 30).UnixMilli()}
	if !q.FromTradingDay(kstAt(2026, 8, 4, 22, 10)) {
		t.Fatal("당일 마감 후 스냅샷이 막혔다")
	}
}

// 자정 경계: 같은 스냅샷이 00:00 을 넘기는 순간부터는 전일 것이 된다.
func TestFromTradingDayFlipsAtKSTMidnight(t *testing.T) {
	q := Quote{Present: true, Date: "20260804", RecvTs: kstAt(2026, 8, 4, 15, 30).UnixMilli()}
	if !q.FromTradingDay(kstAt(2026, 8, 4, 23, 59)) {
		t.Fatal("23:59 에 막혔다")
	}
	if q.FromTradingDay(kstAt(2026, 8, 5, 0, 1)) {
		t.Fatal("자정을 넘겼는데 통과했다")
	}
}

// 판정 기준은 **KST 달력일**이지 서버 로컬 타임존이 아니다.
func TestFromTradingDayUsesKSTNotServerLocal(t *testing.T) {
	// UTC 2026-08-03 16:00 == KST 2026-08-04 01:00 → 거래일 키는 20260804.
	utcNow := time.Date(2026, 8, 3, 16, 0, 0, 0, time.UTC)
	if got := TodayKST(utcNow); got != "20260804" {
		t.Fatalf("TodayKST = %q, want 20260804", got)
	}
	q := Quote{Present: true, Date: "20260804"}
	if !q.FromTradingDay(utcNow) {
		t.Fatal("KST 기준 오늘인데 막혔다")
	}
}

// date 필드가 없는 **구버전 피드** 스냅샷은 recv_ts 로 판정한다. 여기서 전부
// 막아 버리면 피드 롤백 시 KIS 폴백 폭주가 난다.
func TestFromTradingDayFallsBackToRecvTsWhenDateMissing(t *testing.T) {
	now := kstAt(2026, 8, 4, 10, 0)
	fresh := Quote{Present: true, RecvTs: now.Add(-30 * time.Minute).UnixMilli()}
	if !fresh.FromTradingDay(now) {
		t.Fatal("30분 전 스냅샷(구버전 피드)이 막혔다")
	}
	old := Quote{Present: true, RecvTs: now.Add(-20 * time.Hour).UnixMilli()}
	if old.FromTradingDay(now) {
		t.Fatal("20시간 전 스냅샷이 통과했다")
	}
}

func TestFromTradingDayRejectsAbsentSnapshot(t *testing.T) {
	if (Quote{}).FromTradingDay(kstAt(2026, 8, 4, 10, 0)) {
		t.Fatal("빈 스냅샷이 통과했다")
	}
	// present 지만 date 도 recv_ts 도 없는 경우 — 판단 근거가 없으면 통과시키지 않는다.
	if (Quote{Present: true}).FromTradingDay(kstAt(2026, 8, 4, 10, 0)) {
		t.Fatal("근거 없는 스냅샷이 통과했다")
	}
}

// 호가도 같은 규약이다(hotime 에 날짜가 없다).
func TestOrderbookFromTradingDayMatchesQuoteContract(t *testing.T) {
	now := kstAt(2026, 8, 4, 9, 0)
	if (Orderbook{Present: true, Date: "20260803"}).FromTradingDay(now) {
		t.Fatal("전일 호가가 통과했다")
	}
	if !(Orderbook{Present: true, Date: "20260804"}).FromTradingDay(now) {
		t.Fatal("당일 호가가 막혔다")
	}
}

// 파서가 date 를 실제로 읽어야 위 가드가 동작한다.
func TestParseSnapshotReadsDate(t *testing.T) {
	q := ParseSnapshot("000660", map[string]string{"date": " 20260804 ", "price": "1528000"})
	if q.Date != "20260804" {
		t.Fatalf("Quote.Date = %q", q.Date)
	}
	ob := ParseOrderbook("000660", map[string]string{"date": "20260804"})
	if ob.Date != "20260804" {
		t.Fatalf("Orderbook.Date = %q", ob.Date)
	}
}

// 국장도 미장과 같은 관문 규약이다: 지난 세션 값은 현재/다가오는 세션 거래일의
// 실시간 관문을 지나지 못한다. 지난 값은 last_known 경로(last_observation)로만
// 날짜와 함께 표시된다.
func TestFromTradingDayKRRejectsPreviousSession(t *testing.T) {
	kr := func(date, clock string) Quote {
		return Quote{Present: true, TZ: krZoneName, Date: date, TradeTime: clock}
	}
	cases := []struct {
		name   string
		quote  Quote
		now    time.Time
		accept bool
	}{
		{"friday rejected on saturday", kr("20260807", "153000"), kstAt(2026, 8, 8, 12, 0), false},
		{"monday rejected on holiday tuesday", kr("20260810", "153000"), kstAt(2026, 8, 11, 12, 0), false},
		{"previous session rejected after midnight", kr("20260810", "195900"), kstAt(2026, 8, 11, 0, 5), false},
		{"same trading day regular", kr("20260811", "090000"), kstAt(2026, 8, 11, 12, 0), true},
		{"same trading day after the close", kr("20260811", "195900"), kstAt(2026, 8, 11, 20, 30), true},
		{"nxt after rejected after midnight", kr("20260811", "195900"), kstAt(2026, 8, 12, 0, 5), false},
		{"pre-boundary clock belongs to the previous session day", kr("20260812", "075900"), kstAt(2026, 8, 12, 7, 59), false},
		{"first boundary opens the session day", kr("20260812", "090000"), kstAt(2026, 8, 12, 8, 0), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.quote.FromTradingDay(tc.now); got != tc.accept {
				t.Fatalf("FromTradingDay = %v want %v", got, tc.accept)
			}
		})
	}
}

// C1: a KR snapshot with a malformed clock must not drop to recv_ts freshness.
// Otherwise a previous-day value with a fresh reception time would pass the live
// gate for up to 12 hours. The legacy date-only rule applies instead.
func TestFromTradingDayKRMalformedClockDoesNotUseRecvTs(t *testing.T) {
	now := kstAt(2026, 8, 11, 0, 5)
	for _, clock := range []string{"1959000", "19590000", "19:59:0x", "abc"} {
		previous := Quote{Present: true, TZ: krZoneName, Date: "20260810", TradeTime: clock, RecvTs: now.Add(-6 * time.Hour).UnixMilli()}
		if previous.FromTradingDay(now) {
			t.Fatalf("malformed clock %q with fresh recv_ts passed the previous day", clock)
		}
	}
	sameDay := Quote{Present: true, TZ: krZoneName, Date: "20260811", TradeTime: "1959000", RecvTs: now.Add(-6 * time.Hour).UnixMilli()}
	if !sameDay.FromTradingDay(now) {
		t.Fatal("same-day date-only legacy rule should still pass")
	}
}
