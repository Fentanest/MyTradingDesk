package handlers

import (
	"errors"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
	"os"
	"testing"
	"time"
)

// `?points=N` 이 없던 시절 미장 워치리스트 응답이 1.2MB 였고, 사이드바 곡선은
// 그중 수십 점만 썼다. 30초 폴이 그 1.2MB 를 통째로 반복 수신하던 것이 이
// 파라미터를 만든 이유다(CLAUDE.md 7).
func TestParseTrendPointLimit(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{"", 0},      // 미지정 = 제한 없음(기존 소비자 무영향)
		{"0", 0},     // 0 도 제한 없음
		{"-5", 0},    // 음수는 무시 — 조용히 곡선이 잘리는 것보다 전량이 안전
		{"abc", 0},   // 해석 불가도 무시
		{" 72 ", 72}, // 공백 허용
		{"72", 72},
		{"999999", marketTrendMaxPoints}, // 상한으로 접는다
	}
	for _, c := range cases {
		if got := parseTrendPointLimit(c.raw); got != c.want {
			t.Fatalf("parseTrendPointLimit(%q) = %d, want %d", c.raw, got, c.want)
		}
	}
}

// 자르는 쪽은 **최근**이어야 한다. 곡선의 오른쪽 끝(최신가)이 잘리면
// 사이드바가 현재가와 어긋난 끝점을 그린다.
func TestTrimTrendSeriesPointsKeepsMostRecent(t *testing.T) {
	mk := func(n int) []MarketTrendPoint {
		out := make([]MarketTrendPoint, n)
		for i := range out {
			out[i] = MarketTrendPoint{Timestamp: int64(i), Price: float64(1000 + i)}
		}
		return out
	}
	series := []marketTrendSeriesFile{
		{Symbol: "A005930", Points: mk(500)},
		{Symbol: "A000660", Points: mk(10)}, // 상한보다 짧으면 그대로
	}
	out := trimTrendSeriesPoints(series, 72)

	if len(out[0].Points) != 72 {
		t.Fatalf("긴 계열 길이 = %d, want 72", len(out[0].Points))
	}
	last := out[0].Points[len(out[0].Points)-1]
	if last.Timestamp != 499 || last.Price != 1499 {
		t.Fatalf("최신 점이 잘렸다: %+v", last)
	}
	if first := out[0].Points[0]; first.Timestamp != 428 {
		t.Fatalf("최근 72개가 아니다: 첫 점 %+v", first)
	}
	if len(out[1].Points) != 10 {
		t.Fatalf("짧은 계열을 건드렸다: %d", len(out[1].Points))
	}
}

// 빈 계열/빈 포인트에서 패닉하지 않는다.
func TestTrimTrendSeriesPointsHandlesEmpty(t *testing.T) {
	if got := trimTrendSeriesPoints(nil, 10); got != nil {
		t.Fatalf("nil 입력에 %v", got)
	}
	out := trimTrendSeriesPoints([]marketTrendSeriesFile{{Symbol: "A", Points: nil}}, 10)
	if len(out) != 1 || len(out[0].Points) != 0 {
		t.Fatalf("빈 포인트 처리 실패: %+v", out)
	}
}

// 상한이 하루를 덮어야 한다. 30초 간격 × 24시간 = 2,880.
// 종전 2,000(16.7시간)에서는 미장이 매일 상한에 닿아 곡선 왼쪽 끝이 세션 시작이
// 아니게 됐다 — 미장은 KST 기준 닫힌 구간이 09:00~10:00 한 시간뿐이라
// 하루 약 23시간(2,760점)을 기록한다.
func TestMarketTrendMaxPointsCoversAFullDay(t *testing.T) {
	const perDay = int(24 * time.Hour / marketTrendTickInterval)
	if marketTrendMaxPoints < perDay {
		t.Fatalf("marketTrendMaxPoints = %d, 하루치 %d 점을 못 담는다", marketTrendMaxPoints, perDay)
	}
	// 미장 실측 기록 구간(약 23시간)도 상한 안이어야 한다.
	const overseasPerDay = int(23 * time.Hour / marketTrendTickInterval)
	if marketTrendMaxPoints < overseasPerDay {
		t.Fatalf("미장 하루 %d 점이 상한 %d 을 넘는다", overseasPerDay, marketTrendMaxPoints)
	}
}

func TestSnapshotConfigsDropsDormantEmptyProfiles(t *testing.T) {
	recorder := &MarketTrendRecorder{config: map[string]marketTrendWatchlistConfig{}}
	recorder.config["idle|prod"] = marketTrendWatchlistConfig{User: "idle", Mode: "prod"}
	recorder.config["active|prod"] = marketTrendWatchlistConfig{
		User: "active", Mode: "prod",
		Domestic: []DomesticTrendWatchlistEntry{{Code: "005930"}},
	}
	configs := recorder.snapshotConfigs()
	if len(configs) != 1 || configs[0].User != "active" {
		t.Fatalf("dormant config was not filtered: %+v", configs)
	}
}

// N9-6 수치 회귀: 하루치(2,880점) 파일의 다음 점 하나는 전체 JSON이 아니라
// 작은 journal record 하나만 써야 한다. 논리 조회 결과는 종전과 동일하게 최근
// 2,880점이며 가장 오래된 점 하나만 밀려난다.
func TestMarketTrendIncrementalWriteAvoidsWholeFileBurst(t *testing.T) {
	recorder := &MarketTrendRecorder{
		root:   t.TempDir(),
		config: map[string]marketTrendWatchlistConfig{},
		cache:  map[string]marketTrendSeriesFile{},
	}
	points := make([]MarketTrendPoint, marketTrendMaxPoints)
	for index := range points {
		points[index] = MarketTrendPoint{
			Timestamp: int64(index+1) * marketTrendBucketMS,
			Price:     100 + float64(index)/10_000,
		}
	}
	base := marketTrendSeriesFile{
		Market: "overseas", Symbol: "AAPL", Exchange: "NAS", Date: "2026-09-04",
		UpdatedAt: "2026-09-04T20:00:00-04:00", Points: points,
	}
	if err := recorder.storeSeriesFile("default", "prod", base); err != nil {
		t.Fatal(err)
	}
	path := recorder.seriesPath("default", "prod", "overseas", "", "NAS", "AAPL", "2026-09-04")
	baseStat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	nextTimestamp := int64(marketTrendMaxPoints+1) * marketTrendBucketMS
	if err := recorder.appendSeriesPoint(
		"default", "prod", "overseas", "", "AAPL", "Apple", "NAS", "2026-09-04",
		time.UnixMilli(nextTimestamp), 222.25,
	); err != nil {
		t.Fatal(err)
	}
	journalStat, err := os.Stat(marketTrendSeriesJournalPath(path))
	if err != nil {
		t.Fatal(err)
	}
	if journalStat.Size()*20 >= baseStat.Size() {
		t.Fatalf("incremental write is not at least 20x smaller: base=%d journal=%d", baseStat.Size(), journalStat.Size())
	}
	t.Logf("N9-6 market trend write bytes: full=%d delta=%d reduction=%.2f%%", baseStat.Size(), journalStat.Size(), 100*(1-float64(journalStat.Size())/float64(baseStat.Size())))

	recorder.cache = map[string]marketTrendSeriesFile{}
	loaded, ok := recorder.loadSeriesFile("default", "prod", "overseas", "", "NAS", "AAPL", "2026-09-04")
	if !ok {
		t.Fatal("journal-backed series did not reload")
	}
	if len(loaded.Points) != marketTrendMaxPoints {
		t.Fatalf("logical point count=%d, want=%d", len(loaded.Points), marketTrendMaxPoints)
	}
	if loaded.Points[0].Timestamp != 2*marketTrendBucketMS {
		t.Fatalf("oldest point was not trimmed: %+v", loaded.Points[0])
	}
	last := loaded.Points[len(loaded.Points)-1]
	if last.Timestamp != nextTimestamp || last.Price != 222.25 {
		t.Fatalf("latest journal point mismatch: %+v", last)
	}
}

func TestTrendTodaySnapshotSharedFilterAndOrdering(t *testing.T) {
	r := &MarketTrendRecorder{root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{}, cache: map[string]marketTrendSeriesFile{}}
	r.config[trendConfigKey("u", "prod")] = marketTrendWatchlistConfig{
		Domestic: []DomesticTrendWatchlistEntry{{Code: "005930"}, {Code: "000660"}, {Code: "999999"}},
		Overseas: []OverseasTrendWatchlistEntry{{Symbol: "msft", Exchange: "NAS"}, {Symbol: "aapl", Exchange: "NAS"}, {Symbol: "MISSING", Exchange: "NYS"}},
	}
	for _, tc := range []struct {
		market, session, date, exchange string
		symbols                         []string
	}{
		{"domestic", "nxt", currentSeoulTrendDate(), "", []string{"A005930", "A000660"}},
		{"overseas", "daytime", overseasTrendDate(time.Now(), "daytime"), "NAS", []string{"MSFT", "AAPL"}},
	} {
		t.Run(tc.market, func(t *testing.T) {
			// A displayable recorded curve needs two real observations.
			points := []MarketTrendPoint{{Timestamp: 1, Price: 123}, {Timestamp: 2, Price: 124}}
			for _, symbol := range tc.symbols {
				if err := r.storeSeriesFile("u", "prod", marketTrendSeriesFile{Market: tc.market, Session: tc.session, Date: tc.date, Symbol: symbol, Exchange: tc.exchange, Points: points}); err != nil {
					t.Fatal(err)
				}
			}
			all, err := r.TodaySnapshot("u", "prod", tc.market, tc.session, nil)
			if err != nil || all.Date != tc.date || all.Session != tc.session || len(all.Series) != 2 || all.Series[0].Symbol >= all.Series[1].Symbol {
				t.Fatalf("snapshot: %+v %v", all, err)
			}
			selected, err := r.TodaySnapshot("u", "prod", tc.market, tc.session, map[string]struct{}{tc.symbols[0]: {}})
			if err != nil || len(selected.Series) != 1 || selected.Series[0].Symbol != tc.symbols[0] {
				t.Fatalf("filter: %+v %v", selected, err)
			}
			empty, _ := r.TodaySnapshot("u", "prod", tc.market, "other-session", nil)
			if empty.Series == nil || len(empty.Series) != 2 || empty.Session != tc.session || empty.Date != tc.date {
				t.Fatalf("display fallback must retain the actual recorded identity in either market: %+v", empty)
			}
			for _, file := range empty.Series {
				if file.Session != tc.session || file.Date != tc.date || len(file.Points) != 2 || file.Points[0] != points[0] || file.Points[1] != points[1] {
					t.Fatalf("fallback changed the recorded values or basis: %+v", file)
				}
			}
		})
	}
}

// Cache fixtures exercise the actual market wrappers and shared recorder without a broker.
func TestTrendRecorderSharedBatchKeepsGuardsAndLegacyTargets(t *testing.T) {
	r := &MarketTrendRecorder{root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{}, cache: map[string]marketTrendSeriesFile{}}
	fresh := marketdata.Quote{Present: true, Price: 123.456, RecvTs: time.Now().UnixMilli()}
	stale := fresh
	stale.RecvTs = time.Now().Add(-48 * time.Hour).UnixMilli()
	absent := fresh
	absent.Present = false
	zero := fresh
	zero.Price = 0
	for _, tc := range []struct{ market, key, session, date, symbol, exchange string }{
		{"domestic", "domestic|NX|005930,000660,000001,000002,000003", "nxt", currentSeoulTrendDate(), "A005930", "KOSPI"},
		{"overseas", "overseas|AAPL,MSFT,STALE,ZERO,ABSENT", "daytime", "2026-11-06", "AAPL", "NAS"},
	} {
		t.Run(tc.market, func(t *testing.T) {
			good := fresh
			wrong := fresh
			wrong.SessionCode = "after"
			quotes := map[string]marketdata.Quote{"005930": good, "000660": stale, "000001": absent, "000002": zero, "AAPL": good, "MSFT": wrong, "STALE": stale, "ZERO": zero, "ABSENT": absent}
			cache := map[string]trendBatchResult{tc.key: {quotes: quotes}}
			record := func() error {
				if tc.market == "domestic" {
					return r.recordDomesticBatch("u", "prod", "nxt", "NX", []DomesticTrendWatchlistEntry{{Code: "005930", Exchange: "KOSPI"}, {Code: "000660"}, {Code: "000001"}, {Code: "000002"}, {Code: "000003"}}, cache)
				}
				return r.recordOverseasQuotes("u", "prod", []OverseasTrendWatchlistEntry{{Symbol: "AAPL", Exchange: "NAS"}, {Symbol: "MSFT", Exchange: "NAS"}, {Symbol: "STALE", Exchange: "NAS"}, {Symbol: "ZERO", Exchange: "NAS"}, {Symbol: "ABSENT", Exchange: "NAS"}}, ussession.State{Code: ussession.Daytime, Open: true, TradingDate: tc.date}, cache)
			}
			if err := record(); err != nil {
				t.Fatal(err)
			}
			r.cache = map[string]marketTrendSeriesFile{} // read the persisted journal, not just memory
			file, ok := r.loadSeriesFile("u", "prod", tc.market, tc.session, tc.exchange, tc.symbol, tc.date)
			if !ok || len(file.Points) != 1 || file.Points[0].Price != normalizeTrendPrice(tc.market, fresh.Price) {
				t.Fatalf("recorded: %+v %v", file, ok)
			}
			if tc.market == "overseas" {
				legacy, ok := r.loadSeriesFile("u", "prod", "overseas", "", "NAS", "AAPL", currentNewYorkTrendDate())
				if !ok || len(legacy.Points) != 1 {
					t.Fatalf("legacy lost: %+v", legacy)
				}
				if _, ok := r.loadSeriesFile("u", "prod", "overseas", "daytime", "NAS", "MSFT", tc.date); ok {
					t.Fatal("wrong-session quote recorded")
				}
			} else if _, ok := r.loadSeriesFile("u", "prod", "domestic", "nxt", "", "A000660", tc.date); ok {
				t.Fatal("stale quote recorded")
			}
			failure := errors.New("batch failed")
			cache[tc.key] = trendBatchResult{err: failure}
			if err := record(); !errors.Is(err, failure) {
				t.Fatalf("batch failure lost: %v", err)
			}
		})
	}
}
