package handlers

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// 장 열림 중 이번 세션 기록이 2점 미만인 종목은 기록기가 건너뛴 사유와 함께 응답에 나온다.
// 장 닫힘에서는 사유를 싣지 않는다(지난 기록은 그대로 보여 준다).
func TestTrendSnapshotReportsSkippedOnlyWhileAxisOpen(t *testing.T) {
	r := &MarketTrendRecorder{deps: &Deps{}, root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{}, cache: map[string]marketTrendSeriesFile{}}
	previousStatus := realtimeFeedStatus
	t.Cleanup(func() { realtimeFeedStatus = previousStatus })
	realtimeFeedStatus = func(context.Context, *Deps) (map[string]string, error) {
		return map[string]string{"startup_state": "streaming", "shards": "1", "connected_shards": "1",
			"observed_at_unix_ms": strconv.FormatInt(time.Date(2026, 11, 10, 1, 0, 0, 0, time.UTC).UnixMilli(), 10)}, nil
	}
	r.config[trendConfigKey("u", "prod")] = marketTrendWatchlistConfig{Domestic: []DomesticTrendWatchlistEntry{{Code: "005930"}, {Code: "000660"}}}
	openAt := time.Date(2026, 11, 10, 1, 0, 0, 0, time.UTC)    // 화 10:00 KST
	closedAt := time.Date(2026, 11, 10, 11, 0, 0, 0, time.UTC) // 화 20:00 KST (NXT 마감)
	// 000660 은 버스에 없어 건너뛰고, 005930 은 기록된다.
	fresh := marketdata.Quote{Present: true, Price: 70000, RecvTs: openAt.UnixMilli()}
	batchCache := map[string]trendBatchResult{"domestic|005930,000660": {quotes: map[string]marketdata.Quote{"005930": fresh}}}
	entries := map[string]trendSeriesEntry{"005930": {symbol: "A005930"}, "000660": {symbol: "A000660"}}
	if err := r.recordTrendBatch(openAt, "u", "prod", "domestic", "regular", "domestic|005930,000660", []string{"005930", "000660"}, entries,
		[]trendRecordTarget{{session: "regular", date: "2026-11-10"}}, "", nil, batchCache); err != nil {
		t.Fatal(err)
	}
	filter := map[string]struct{}{"A005930": {}, "A000660": {}, "A111111": {}}
	open, err := r.todaySnapshotAt(openAt, "u", "prod", "domestic", "regular", filter)
	if err != nil || !open.SessionOpen {
		t.Fatalf("axis must be open: %+v %v", open, err)
	}
	// 000660 의 원래 기록 사유는 bus_quote_absent 지만, 수신기가 그 종목 구독 적용을 확인해 주지 않으므로
	// 응답에서는 「대기」가 아니라 미확인으로 나간다(R3-1).
	if open.Skipped["A000660"] != "subscription_unconfirmed" || open.Skipped["A111111"] != "not_configured" {
		t.Fatalf("skip reasons missing: %+v", open.Skipped)
	}
	if _, bad := open.Skipped["A005930"]; bad {
		t.Fatalf("recorded symbol must not be reported: %+v", open.Skipped)
	}
	closed, _ := r.todaySnapshotAt(closedAt, "u", "prod", "domestic", "regular", filter)
	if closed.SessionOpen || len(closed.Skipped) != 0 {
		t.Fatalf("closed axis must keep the plain past record: %+v", closed)
	}
}

func TestTrendAxisOpenFollowsServerSessions(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 11, 10, h, 0, 0, 0, time.UTC) }
	if !trendAxisOpen(at(1), "domestic", "regular") || trendAxisOpen(at(7), "domestic", "regular") {
		t.Fatal("regular boundary")
	}
	if !trendAxisOpen(at(10), "domestic", "nxt") || trendAxisOpen(at(11), "domestic", "nxt") {
		t.Fatal("nxt boundary")
	}
}

// 이번 세션 점이 2개 이상이어도 기록기가 지금 건너뛰고 있으면 사유를 싣는다(2점 덮개 금지).
func TestTrendSnapshotReportsSkipEvenWithTwoPoints(t *testing.T) {
	r := &MarketTrendRecorder{root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{}, cache: map[string]marketTrendSeriesFile{}}
	r.config[trendConfigKey("u", "prod")] = marketTrendWatchlistConfig{Domestic: []DomesticTrendWatchlistEntry{{Code: "005930"}}}
	now := time.Date(2026, 11, 10, 1, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{now.Add(-time.Minute), now.Add(-30 * time.Second)} {
		if err := r.appendSeriesPoint("u", "prod", "domestic", "regular", "A005930", "", "", "2026-11-10", at, 70000, ""); err != nil {
			t.Fatal(err)
		}
	}
	r.noteTrendSkip(trendSkipKey("u", "prod", "domestic", "regular", "A005930"), "domestic", "regular", "A005930", "bus_read_failed")
	s, err := r.todaySnapshotAt(now, "u", "prod", "domestic", "regular", map[string]struct{}{"A005930": {}})
	if err != nil || s.Skipped["A005930"] != "bus_read_failed" {
		t.Fatalf("현재 기록 실패가 2점 때문에 숨겨짐: %+v %v", s.Skipped, err)
	}
	r.noteTrendSkip(trendSkipKey("u", "prod", "domestic", "regular", "A005930"), "domestic", "regular", "A005930", "")
	s, _ = r.todaySnapshotAt(now, "u", "prod", "domestic", "regular", map[string]struct{}{"A005930": {}})
	if len(s.Skipped) != 0 {
		t.Fatalf("기록에 성공하면 사유가 사라져야 한다: %+v", s.Skipped)
	}
}

// 「정상일 수 있는」 사유는 수신기 상태로 확인한다: 연결 정상 + 그 종목 구독 적용 확인 → 대기 유지,
// 연결 끊김·한도 밖·상태 불명·적용 실패 → 장애 사유, 적용 근거 없음 → 미확인.
func TestWaitingSkipsAreConfirmedAgainstFeedState(t *testing.T) {
	now := time.Date(2026, 11, 10, 1, 0, 0, 0, time.UTC)
	healthy := map[string]string{"startup_state": "streaming", "shards": "2", "connected_shards": "2",
		"observed_at_unix_ms": strconv.FormatInt(now.UnixMilli(), 10), "demand_overflow_list": `["kr:000660"]`}
	previous, previousEvidence := realtimeFeedStatus, trendSubscriptionEvidence
	t.Cleanup(func() { realtimeFeedStatus, trendSubscriptionEvidence = previous, previousEvidence })
	evidence := map[string]string{"005930": subscriptionApplied, "222222": subscriptionFailed}
	trendSubscriptionEvidence = func(_ map[string]string, market, code, session string) string {
		if market != "domestic" || session != "regular" {
			return subscriptionUnknown
		}
		if e, ok := evidence[code]; ok {
			return e
		}
		return subscriptionUnknown
	}
	run := func(status map[string]string, err error) map[string]string {
		realtimeFeedStatus = func(context.Context, *Deps) (map[string]string, error) { return status, err }
		r := &MarketTrendRecorder{deps: &Deps{}}
		skipped := map[string]string{"A005930": "bus_quote_absent", "A000660": "bus_quote_absent", "A111111": "bus_read_failed",
			"A222222": "bus_quote_absent", "A333333": "bus_quote_absent"}
		r.refineWaitingSkips(now, "domestic", "regular", skipped)
		return skipped
	}
	got := run(healthy, nil)
	if got["A005930"] != "bus_quote_absent" || got["A000660"] != "demand_overflow" || got["A111111"] != "bus_read_failed" ||
		got["A222222"] != "subscription_failed" || got["A333333"] != "subscription_unconfirmed" {
		t.Fatalf("healthy feed: %+v", got)
	}
	down := map[string]string{"startup_state": "streaming", "shards": "2", "connected_shards": "1", "observed_at_unix_ms": healthy["observed_at_unix_ms"]}
	if got := run(down, nil); got["A005930"] != "feed_disconnected" {
		t.Fatalf("disconnected: %+v", got)
	}
	stale := map[string]string{"startup_state": "streaming", "shards": "2", "connected_shards": "2", "observed_at_unix_ms": strconv.FormatInt(now.Add(-time.Minute).UnixMilli(), 10)}
	if got := run(stale, nil); got["A005930"] != "feed_disconnected" {
		t.Fatalf("stale: %+v", got)
	}
	if got := run(nil, errors.New("redis down")); got["A005930"] != "feed_status_unknown" || got["A111111"] != "bus_read_failed" {
		t.Fatalf("unknown: %+v", got)
	}
}

// 응답 경로 전체: 수신기 연결이 끊겨 있으면 「버스에 없음」은 대기가 아니라 feed_disconnected 로 나간다.
func TestTrendSnapshotMarksBusAbsenceAsOutageWhenFeedIsDown(t *testing.T) {
	r := &MarketTrendRecorder{deps: &Deps{}, root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{}, cache: map[string]marketTrendSeriesFile{}}
	previous := realtimeFeedStatus
	t.Cleanup(func() { realtimeFeedStatus = previous })
	realtimeFeedStatus = func(context.Context, *Deps) (map[string]string, error) {
		return map[string]string{"startup_state": "reconnecting", "shards": "1", "connected_shards": "0"}, nil
	}
	r.config[trendConfigKey("u", "prod")] = marketTrendWatchlistConfig{Domestic: []DomesticTrendWatchlistEntry{{Code: "005930"}}}
	r.noteTrendSkip(trendSkipKey("u", "prod", "domestic", "regular", "A005930"), "domestic", "regular", "A005930", "bus_quote_absent")
	s, err := r.todaySnapshotAt(time.Date(2026, 11, 10, 1, 0, 0, 0, time.UTC), "u", "prod", "domestic", "regular", map[string]struct{}{"A005930": {}})
	if err != nil || s.Skipped["A005930"] != "feed_disconnected" {
		t.Fatalf("끊긴 수신기 뒤의 버스 부재가 대기로 남음: %+v %v", s.Skipped, err)
	}
}

// 검수 반례(R3-1): 수신기 연결 2/2·최신·overflow 없음, 수신기 keys 에는 다른 종목(000660)만,
// 대상 005930 은 버스에 없음·저장점 2개. 종목 구독 적용 근거가 없으므로 「새 체결 대기」가 아니다.
func TestHealthyReceiverWithoutTargetSubscriptionEvidenceIsNotWaiting(t *testing.T) {
	now := time.Date(2026, 11, 10, 1, 0, 0, 0, time.UTC)
	previous := realtimeFeedStatus
	t.Cleanup(func() { realtimeFeedStatus = previous })
	realtimeFeedStatus = func(context.Context, *Deps) (map[string]string, error) {
		return map[string]string{"startup_state": "streaming", "shards": "2", "connected_shards": "2",
			"observed_at_unix_ms": strconv.FormatInt(now.UnixMilli(), 10), "demand_overflow_list": "[]", "demand_symbols": "1",
			"keys": `[{"sessions":[{"symbols":[{"id":"kr:000660","code":"000660","market":"KRX"}]}]}]`}, nil
	}
	r := &MarketTrendRecorder{deps: &Deps{}, root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{}, cache: map[string]marketTrendSeriesFile{}}
	r.config[trendConfigKey("u", "prod")] = marketTrendWatchlistConfig{Domestic: []DomesticTrendWatchlistEntry{{Code: "005930"}}}
	for _, at := range []time.Time{now.Add(-time.Minute), now.Add(-30 * time.Second)} {
		if err := r.appendSeriesPoint("u", "prod", "domestic", "regular", "A005930", "", "", "2026-11-10", at, 70000, ""); err != nil {
			t.Fatal(err)
		}
	}
	r.noteTrendSkip(trendSkipKey("u", "prod", "domestic", "regular", "A005930"), "domestic", "regular", "A005930", "bus_quote_absent")
	s, err := r.todaySnapshotAt(now, "u", "prod", "domestic", "regular", map[string]struct{}{"A005930": {}})
	if err != nil || !s.SessionOpen {
		t.Fatalf("open snapshot expected: %+v %v", s, err)
	}
	if trendWaitingReasons[s.Skipped["A005930"]] || s.Skipped["A005930"] != "subscription_unconfirmed" {
		t.Fatalf("전역 수신기 정상·overflow 없음만으로 종목 구독 성공을 가정함: %+v", s.Skipped)
	}
}
