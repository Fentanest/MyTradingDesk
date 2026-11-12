package handlers

import (
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// 장 열림 중 이번 세션 기록이 2점 미만인 종목은 기록기가 건너뛴 사유와 함께 응답에 나온다.
// 장 닫힘에서는 사유를 싣지 않는다(지난 기록은 그대로 보여 준다).
func TestTrendSnapshotReportsSkippedOnlyWhileAxisOpen(t *testing.T) {
	r := &MarketTrendRecorder{root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{}, cache: map[string]marketTrendSeriesFile{}}
	r.config[trendConfigKey("u", "prod")] = marketTrendWatchlistConfig{Domestic: []DomesticTrendWatchlistEntry{{Code: "005930"}, {Code: "000660"}}}
	openAt := time.Date(2026, 11, 10, 1, 0, 0, 0, time.UTC)    // 화 10:00 KST
	closedAt := time.Date(2026, 11, 10, 11, 0, 0, 0, time.UTC) // 화 20:00 KST (NXT 마감)
	// 000660 은 버스에 없어 건너뛰고, 005930 은 기록된다.
	fresh := marketdata.Quote{Present: true, Price: 70000, RecvTs: time.Now().UnixMilli()}
	batchCache := map[string]trendBatchResult{"domestic|J|005930,000660": {quotes: map[string]marketdata.Quote{"005930": fresh}}}
	entries := map[string]trendSeriesEntry{"005930": {symbol: "A005930"}, "000660": {symbol: "A000660"}}
	if err := r.recordTrendBatch("u", "prod", "domestic", "regular", "domestic|J|005930,000660", []string{"005930", "000660"}, entries,
		[]trendRecordTarget{{session: "regular", date: "2026-11-10"}}, "", nil, batchCache); err != nil {
		t.Fatal(err)
	}
	filter := map[string]struct{}{"A005930": {}, "A000660": {}, "A111111": {}}
	open, err := r.todaySnapshotAt(openAt, "u", "prod", "domestic", "regular", filter)
	if err != nil || !open.SessionOpen {
		t.Fatalf("axis must be open: %+v %v", open, err)
	}
	if open.Skipped["A000660"] != "bus_quote_absent" || open.Skipped["A111111"] != "not_configured" {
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
		if err := r.appendSeriesPoint("u", "prod", "domestic", "regular", "A005930", "", "", "2026-11-10", at, 70000); err != nil {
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
