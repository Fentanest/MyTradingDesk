package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/atomicfile"
	svcket "github.com/fentanest/mytradingdesk/pkg/svckit/et"
	svckst "github.com/fentanest/mytradingdesk/pkg/svckit/kst"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"

	"github.com/gofiber/fiber/v2"
)

const (
	marketTrendSyncTRID     = "MARKET-TREND-SYNC"
	marketTrendSnapshotTRID = "MARKET-TREND-SNAPSHOT"
	marketTrendHistoryTRID  = "MARKET-TREND-HISTORY"
	marketTrendTickInterval = 30 * time.Second
	marketTrendBucketMS     = 30_000
	// 종목당 하루 보관 상한. 30초 간격이므로 2,880 = **24시간**이다.
	//
	// 종전 2,000 은 16.7시간이라 미장이 매일 상한에 닿았다 — 미장은 KST 기준
	// 프리마켓·정규장·애프터가 밤새 이어지고 국내 주간거래까지 붙어 닫힌 구간이
	// KST 09:00~10:00 한 시간뿐이라 하루 약 23시간(2,760점)을 기록한다. 상한을
	// 넘으면 :629-631 이 **기록 시점에 오래된 앞쪽을 잘라 파일에 저장**하므로
	// 디스크에서 영구히 사라졌고, 사이드바 곡선의 왼쪽 끝이 "세션 시작가"가 아니라
	// 굴러가는 창의 경계가 됐다(조회 파라미터로는 복구할 수 없다 — 없는 값이다).
	// 국장은 08:00~20:00 = 1,440점이라 종전에도 상한 안이었다.
	marketTrendMaxPoints = 2_880
)

type DomesticTrendWatchlistEntry struct {
	Code         string `json:"code"`
	Name         string `json:"name"`
	Exchange     string `json:"exchange,omitempty"`
	ExchangeName string `json:"exchange_name,omitempty"`
}

type domesticTrendWatchlistRow struct {
	DomesticTrendWatchlistEntry
	SymbolVerified bool `json:"symbol_verified"`
}

func domesticTrendWatchlistRows(root string, entries []DomesticTrendWatchlistEntry) []domesticTrendWatchlistRow {
	names := map[string]string{}
	if len(entries) > 0 {
		if symbols, err := sharedCatalogStores(root).kr.loadCurrent(); err == nil {
			for _, symbol := range symbols {
				names[normalizeDomesticStockCode(symbol.Code)] = strings.Join(strings.Fields(symbol.Name), " ")
			}
		}
	}
	rows := make([]domesticTrendWatchlistRow, 0, len(entries))
	for _, entry := range entries {
		masterName := names[normalizeDomesticStockCode(entry.Code)]
		rows = append(rows, domesticTrendWatchlistRow{
			DomesticTrendWatchlistEntry: entry,
			SymbolVerified:              masterName != "" && strings.EqualFold(strings.Join(strings.Fields(entry.Name), " "), masterName),
		})
	}
	return rows
}

type OverseasTrendWatchlistEntry struct {
	Symbol   string `json:"symbol"`
	Name     string `json:"name"`
	Exchange string `json:"exchange"`
	Sector   string `json:"sector,omitempty"`
}

type MarketTrendPoint struct {
	Timestamp   int64   `json:"timestamp"`
	Price       float64 `json:"price"`
	SourceVenue string  `json:"source_venue,omitempty"`
}

type marketTrendSeriesFile struct {
	Market    string             `json:"market"`
	Session   string             `json:"session,omitempty"`
	Symbol    string             `json:"symbol"`
	Name      string             `json:"name,omitempty"`
	Exchange  string             `json:"exchange,omitempty"`
	Date      string             `json:"date"`
	UpdatedAt string             `json:"updated_at,omitempty"`
	Points    []MarketTrendPoint `json:"points"`
}

type marketTrendWatchlistConfig struct {
	User      string                        `json:"user"`
	Mode      string                        `json:"mode"`
	UpdatedAt string                        `json:"updated_at,omitempty"`
	Domestic  []DomesticTrendWatchlistEntry `json:"domestic"`
	Overseas  []OverseasTrendWatchlistEntry `json:"overseas"`
}

type marketTrendSnapshot struct {
	Market  string                  `json:"market"`
	Session string                  `json:"session,omitempty"`
	Date    string                  `json:"date"`
	Series  []marketTrendSeriesFile `json:"series"`
	// SessionOpen 은 요청한 축이 **서버 시계·세션 권위로** 지금 열려 있는가다.
	// 화면은 브라우저 시계가 아니라 이 값으로 "장중 수신 장애"와 "장 닫힘의 지난 기록"을 가른다.
	SessionOpen bool `json:"session_open"`
	// Skipped 는 축이 열려 있을 때 기록기가 **지금** 건너뛰고 있는 종목의 사유다
	// (심볼 → 사유 또는 not_configured). 기록된 점 개수와 무관하다 — 기록에 성공하면
	// 사유가 지워지므로 남아 있다는 것이 현재 실패 중이라는 뜻이다.
	Skipped map[string]string `json:"skipped,omitempty"`
}

type marketTrendHistory struct {
	Market       string                 `json:"market"`
	Session      string                 `json:"session,omitempty"`
	Symbol       string                 `json:"symbol"`
	Exchange     string                 `json:"exchange,omitempty"`
	SelectedDate string                 `json:"selected_date,omitempty"`
	Dates        []string               `json:"dates"`
	Series       *marketTrendSeriesFile `json:"series"`
}

type trendBatchResult struct {
	quotes      map[string]marketdata.Quote
	err         error
	sourceVenue string
}

type MarketTrendRecorder struct {
	deps   *Deps
	root   string
	mu     sync.RWMutex
	config map[string]marketTrendWatchlistConfig
	cache  map[string]marketTrendSeriesFile

	symbolsOnce sync.Once
	symbols     *symbolStore

	// skips 는 기록기가 종목을 건너뛴 마지막 사유다(키: 사용자|모드|시장|계열|종목).
	// 사유가 바뀔 때만 로그를 남기고, 기록에 성공하면 지운다. 조회 응답의 Skipped 원천.
	skipMu sync.Mutex
	skips  map[string]string
}

// noteTrendSkip 은 건너뛴 사유를 기억하고 바뀐 때만 기존 log 로 남긴다.
// reason=="" 이면 정상 기록이므로 사유를 지운다. 계좌·사용자 식별 정보는 로그에 넣지 않는다.
func (r *MarketTrendRecorder) noteTrendSkip(key, market, session, symbol, reason string) {
	r.skipMu.Lock()
	defer r.skipMu.Unlock()
	if r.skips == nil {
		r.skips = map[string]string{}
	}
	if r.skips[key] == reason {
		return
	}
	if reason == "" {
		delete(r.skips, key)
		return
	}
	r.skips[key] = reason
	log.Printf("market trends skip %s/%s %s: %s", market, session, symbol, reason)
}

func (r *MarketTrendRecorder) trendSkipReason(key string) string {
	r.skipMu.Lock()
	defer r.skipMu.Unlock()
	return r.skips[key]
}

func trendSkipKey(userID, tradeMode, market, session, symbol string) string {
	return userID + "|" + tradeMode + "|" + market + "|" + session + "|" + symbol
}

func NewMarketTrendRecorder(d *Deps) *MarketTrendRecorder {
	return &MarketTrendRecorder{
		deps:   d,
		root:   filepath.Join(defaultDataRootValue(d.DataRoot), "shared", "market-trends"),
		config: map[string]marketTrendWatchlistConfig{},
		cache:  map[string]marketTrendSeriesFile{},
	}
}

func RegisterMarketTrends(g fiber.Router, d *Deps) {
	// 시장 전체 일별 투자자 매매추이(한투 FHPTJ04040000) — 0404 의미와 실제 거래일 보존.
	g.Get("/investor-daily-trend", marketInvestorDailyTrend(d))
	// 시장 전체 시간대별 투자자 매매추이(한투 0403 기록, KRX 축) — market_investor_time_trend.go
	g.Get("/investor-time-trend", marketInvestorTimeTrend(d))

	g.Get("/watchlists/domestic", func(c *fiber.Ctx) error {
		if d.Trends == nil {
			return errJSON(c, fiber.StatusBadGateway, "trend recorder not configured")
		}

		cfg := d.Trends.configFor(user(c), mode(c))
		return c.JSON(successEnvelope(marketTrendSyncTRID, fiber.Map{
			"market":     "domestic",
			"configured": cfg.User != "" && cfg.Mode != "",
			"count":      len(cfg.Domestic),
			"entries":    domesticTrendWatchlistRows(d.DataRoot, d.Trends.normalizeDomestic(cfg.Domestic)),
		}))
	})

	g.Post("/watchlists/domestic", func(c *fiber.Ctx) error {
		if d.Trends == nil {
			return errJSON(c, fiber.StatusBadGateway, "trend recorder not configured")
		}

		var body struct {
			Entries []DomesticTrendWatchlistEntry `json:"entries"`
		}
		if err := json.Unmarshal(c.Body(), &body); err != nil || body.Entries == nil {
			var entries []DomesticTrendWatchlistEntry
			if err := json.Unmarshal(c.Body(), &entries); err != nil {
				return errJSON(c, fiber.StatusBadRequest, "invalid domestic watchlist payload")
			}
			body.Entries = entries
		}

		if err := d.Trends.SyncDomestic(user(c), mode(c), body.Entries); err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		return c.JSON(successEnvelope(marketTrendSyncTRID, fiber.Map{
			"market": "domestic",
			"count":  len(body.Entries),
		}))
	})

	g.Get("/watchlists/overseas", func(c *fiber.Ctx) error {
		if d.Trends == nil {
			return errJSON(c, fiber.StatusBadGateway, "trend recorder not configured")
		}

		cfg := d.Trends.configFor(user(c), mode(c))
		return c.JSON(successEnvelope(marketTrendSyncTRID, fiber.Map{
			"market":     "overseas",
			"configured": cfg.User != "" && cfg.Mode != "",
			"count":      len(cfg.Overseas),
			"entries":    normalizeOverseasTrendEntries(cfg.Overseas),
		}))
	})

	g.Post("/watchlists/overseas", func(c *fiber.Ctx) error {
		if d.Trends == nil {
			return errJSON(c, fiber.StatusBadGateway, "trend recorder not configured")
		}

		var body struct {
			Entries []OverseasTrendWatchlistEntry `json:"entries"`
		}
		if err := json.Unmarshal(c.Body(), &body); err != nil || body.Entries == nil {
			var entries []OverseasTrendWatchlistEntry
			if err := json.Unmarshal(c.Body(), &entries); err != nil {
				return errJSON(c, fiber.StatusBadRequest, "invalid overseas watchlist payload")
			}
			body.Entries = entries
		}

		if err := d.Trends.SyncOverseas(user(c), mode(c), body.Entries); err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		return c.JSON(successEnvelope(marketTrendSyncTRID, fiber.Map{
			"market": "overseas",
			"count":  len(body.Entries),
		}))
	})

	g.Get("/trends/today", func(c *fiber.Ctx) error {
		if d.Trends == nil {
			return errJSON(c, fiber.StatusBadGateway, "trend recorder not configured")
		}

		market := normalizeTrendMarket(c.Query("market", "domestic"))
		session := normalizeTrendSession(market, c.Query("session", ""))
		symbolFilter := parseTrendSymbolFilter(c.Query("symbols", ""))
		snapshot, err := d.Trends.TodaySnapshot(user(c), mode(c), market, session, symbolFilter)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		// `?points=N` — 종목당 최근 N개만. 사이드바 스파크라인처럼 64px 곡선을
		// 그리는 소비자는 수십 점이면 충분한데, 전량(종목당 최대 2000점)을 주면
		// 미장 워치리스트 기준 응답이 1.2MB 가 되고 30초 폴이 그걸 통째로 반복
		// 수신한다. 자르는 쪽은 **최근**이다 — 곡선의 오른쪽 끝(최신)이 잘리면
		// 안 되고, 왼쪽이 짧아지는 건 소비자가 감수하는 트레이드오프다.
		// 파라미터가 없으면 종전대로 전량이라 기존 소비자(구 데스크)는 무영향.
		if limit := parseTrendPointLimit(c.Query("points", "")); limit > 0 {
			snapshot.Series = trimTrendSeriesPoints(snapshot.Series, limit)
		}
		return c.JSON(successEnvelope(marketTrendSnapshotTRID, fiber.Map{
			"market":  snapshot.Market,
			"session": snapshot.Session,
			"date":    snapshot.Date,
			"series":  snapshot.Series,
			// 서버 시계 기준 축 열림 + 열린 축에서 기록이 안 쌓인 종목의 사유.
			"session_open": snapshot.SessionOpen,
			"skipped":      snapshot.Skipped,
		}))
	})

	g.Get("/trends/history", func(c *fiber.Ctx) error {
		if d.Trends == nil {
			return errJSON(c, fiber.StatusBadGateway, "trend recorder not configured")
		}

		market := normalizeTrendMarket(c.Query("market", "domestic"))
		symbol := normalizeTrendSymbol(market, c.Query("symbol", ""))
		if symbol == "" {
			return errJSON(c, fiber.StatusBadRequest, "symbol query required")
		}
		session := normalizeTrendSession(market, c.Query("session", ""))
		exchange := strings.ToUpper(strings.TrimSpace(c.Query("exchange", "")))
		selectedDate := strings.TrimSpace(c.Query("date", ""))
		history, err := d.Trends.History(user(c), mode(c), market, session, symbol, exchange, selectedDate)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		return c.JSON(successEnvelope(marketTrendHistoryTRID, fiber.Map{
			"market":        history.Market,
			"session":       history.Session,
			"symbol":        history.Symbol,
			"exchange":      history.Exchange,
			"selected_date": history.SelectedDate,
			"dates":         history.Dates,
			"series":        history.Series,
		}))
	})
}

func (r *MarketTrendRecorder) Start() {
	if r == nil {
		return
	}
	if err := os.MkdirAll(r.root, 0o755); err != nil {
		log.Printf("market trends mkdir failed: %v", err)
		return
	}
	if err := r.loadConfigs(); err != nil {
		log.Printf("market trends config load failed: %v", err)
	}

	go func() {
		r.recordOnce()
		ticker := time.NewTicker(marketTrendTickInterval)
		defer ticker.Stop()
		for range ticker.C {
			r.recordOnce()
		}
	}()
}

func (r *MarketTrendRecorder) SyncDomestic(userID, tradeMode string, entries []DomesticTrendWatchlistEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	cfg := r.config[trendConfigKey(userID, tradeMode)]
	cfg.User = userID
	cfg.Mode = tradeMode
	cfg.UpdatedAt = time.Now().Format(time.RFC3339)
	cfg.Domestic = r.normalizeDomestic(entries)
	r.config[trendConfigKey(userID, tradeMode)] = cfg
	return r.saveConfigLocked(cfg)
}

func (r *MarketTrendRecorder) SyncOverseas(userID, tradeMode string, entries []OverseasTrendWatchlistEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	cfg := r.config[trendConfigKey(userID, tradeMode)]
	cfg.User = userID
	cfg.Mode = tradeMode
	cfg.UpdatedAt = time.Now().Format(time.RFC3339)
	cfg.Overseas = normalizeOverseasTrendEntries(entries)
	r.config[trendConfigKey(userID, tradeMode)] = cfg
	return r.saveConfigLocked(cfg)
}

// trendSeriesEntry is the normalized file identity; source watchlist formats stay separate.
type trendSeriesEntry struct {
	symbol, name, exchange string
}

func (r *MarketTrendRecorder) TodaySnapshot(userID, tradeMode, market, session string, symbolFilter map[string]struct{}) (marketTrendSnapshot, error) {
	return r.todaySnapshotAt(lastKnownNow(r.deps), userID, tradeMode, market, session, symbolFilter)
}

func (r *MarketTrendRecorder) todaySnapshotAt(now time.Time, userID, tradeMode, market, session string, symbolFilter map[string]struct{}) (marketTrendSnapshot, error) {
	requestedSession := session
	configured := map[string]struct{}{}
	cfg := r.configFor(userID, tradeMode)
	date := now.In(kstZone).Format("2006-01-02")
	entries := make([]trendSeriesEntry, 0, len(cfg.Domestic))
	if market == "overseas" {
		date = overseasTrendDate(now, session)
		entries = make([]trendSeriesEntry, 0, len(cfg.Overseas))
		for _, entry := range cfg.Overseas {
			entries = append(entries, trendSeriesEntry{symbol: normalizeTrendSymbol("overseas", entry.Symbol), exchange: entry.Exchange})
		}
	} else {
		for _, entry := range cfg.Domestic {
			// Domestic readers historically resolve without an exchange path component.
			entries = append(entries, trendSeriesEntry{symbol: normalizeTrendSymbol("domestic", entry.Code)})
		}
	}
	series := make([]marketTrendSeriesFile, 0, len(entries))
	for _, entry := range entries {
		if len(symbolFilter) > 0 {
			if _, ok := symbolFilter[entry.symbol]; !ok {
				continue
			}
		}
		configured[entry.symbol] = struct{}{}
		file, ok := r.loadSeriesFile(userID, tradeMode, market, session, entry.exchange, entry.symbol, date)
		if !ok || len(file.Points) < 2 {
			// Show the newest available curve when the requested window lacks a curve.
			// Each series retains its actual session/date; never relabel old points as today.
			recordedSessions := map[string][]string{
				"domestic": {"", "regular", "nxt", "integrated"},
				"overseas": {"", "daytime", "premarket", "regular", "after"},
			}[market]
			for _, recordedSession := range recordedSessions {
				dates, err := r.availableDates(userID, tradeMode, market, recordedSession, entry.exchange, entry.symbol)
				if err != nil {
					return marketTrendSnapshot{}, err
				}
				for _, recordedDate := range dates {
					candidate, found := r.loadSeriesFile(userID, tradeMode, market, recordedSession, entry.exchange, entry.symbol, recordedDate)
					if !found || len(candidate.Points) < 2 {
						continue
					}
					if !ok || len(file.Points) < 2 {
						file, ok = candidate, true
						break
					}
					newest := candidate.Points[len(candidate.Points)-1].Timestamp
					current := file.Points[len(file.Points)-1].Timestamp
					candidateMatches := candidate.Session == requestedSession
					currentMatches := file.Session == requestedSession
					// Compare freshness across dates and preserve the requested session
					// when both curves describe the same trading date.
					preferCandidate := newest > current || (newest == current && candidateMatches && !currentMatches)
					if candidate.Date == file.Date && candidateMatches != currentMatches {
						preferCandidate = candidateMatches
					}
					if preferCandidate {
						file = candidate
					}
					break
				}
			}
		}
		if ok && len(file.Points) > 0 {
			series = append(series, file)
		}
	}
	sort.Slice(series, func(i, j int) bool { return series[i].Symbol < series[j].Symbol })
	open := trendAxisOpen(now, market, requestedSession)
	skipSession := requestedSession
	if market == "overseas" {
		skipSession = ""
	}
	var skipped map[string]string
	if open {
		for _, entry := range entries {
			if len(symbolFilter) > 0 {
				if _, ok := symbolFilter[entry.symbol]; !ok {
					continue
				}
			}
			// 점 개수와 무관하다 — 기록기가 지금 건너뛰고 있으면(성공하면 사유가 지워진다) 사유를 싣는다.
			if reason := r.trendSkipReason(trendSkipKey(userID, tradeMode, market, skipSession, entry.symbol)); reason != "" {
				if skipped == nil {
					skipped = map[string]string{}
				}
				skipped[entry.symbol] = reason
			}
		}
		for symbol := range symbolFilter {
			if _, known := configured[symbol]; known {
				continue
			}
			if skipped == nil {
				skipped = map[string]string{}
			}
			skipped[symbol] = "not_configured"
		}
	}
	if len(skipped) > 0 {
		r.refineWaitingSkips(now, market, session, skipped)
	}
	if len(series) > 0 {
		date, session = series[0].Date, series[0].Session
		for _, file := range series[1:] {
			if file.Date != date {
				date = ""
			}
			if file.Session != session {
				session = ""
			}
		}
	}
	return marketTrendSnapshot{Market: market, Session: session, Date: date, Series: series, SessionOpen: open, Skipped: skipped}, nil
}

// trendAxisOpen 은 요청 축이 서버 시계 기준으로 열려 있는지 본다. 기록기가 쓰는
// 판정(describeDomesticTrendSessions·ussession)과 같은 함수라 둘이 어긋나지 않는다.
func trendAxisOpen(now time.Time, market, session string) bool {
	if market == "overseas" {
		state := overseasTrendSession(now)
		return state.Open && (session == "" || session == string(state.Code))
	}
	regularOpen, nxtOpen := describeDomesticTrendSessions(now)
	switch session {
	case "regular":
		return regularOpen
	case "nxt":
		return nxtOpen
	default:
		return regularOpen || nxtOpen
	}
}

func (r *MarketTrendRecorder) History(userID, tradeMode, market, session, symbol, exchange, selectedDate string) (marketTrendHistory, error) {
	result := marketTrendHistory{
		Market:   market,
		Session:  session,
		Symbol:   symbol,
		Exchange: exchange,
		Dates:    []string{},
		Series:   nil,
	}

	dates, err := r.availableDates(userID, tradeMode, market, session, exchange, symbol)
	if err != nil {
		return result, err
	}
	result.Dates = dates
	if len(dates) == 0 {
		return result, nil
	}

	if selectedDate == "" {
		selectedDate = dates[0]
	}
	result.SelectedDate = selectedDate
	file, ok := r.loadSeriesFile(userID, tradeMode, market, session, exchange, symbol, selectedDate)
	if ok {
		result.Series = &file
		if result.Exchange == "" {
			result.Exchange = file.Exchange
		}
	}
	return result, nil
}

func (r *MarketTrendRecorder) recordOnce() {
	configs := r.snapshotConfigs()
	if len(configs) == 0 || r.deps == nil || r.deps.MarketData == nil {
		return
	}

	now := lastKnownNow(r.deps)
	regularOpen, nxtOpen := describeDomesticTrendSessions(now)
	usSession := overseasTrendSession(now)
	// 같은 30초 tick에서 prod/paper 또는 여러 사용자 config가 같은 종목 묶음을
	// 공유하면 Redis BatchLast를 한 번만 읽는다. 저장 파일은 사용자/모드별로 계속
	// 분리하며 캐시는 이 recordOnce 호출을 벗어나지 않는다.
	batchCache := map[string]trendBatchResult{}

	for _, cfg := range configs {
		if len(cfg.Domestic) > 0 {
			if regularOpen {
				if err := r.recordDomesticBatch(now, cfg.User, cfg.Mode, "regular", "J", cfg.Domestic, batchCache); err != nil {
					log.Printf("market trends domestic regular failed (%s/%s): %v", cfg.User, cfg.Mode, err)
				}
			}
			if nxtOpen {
				if err := r.recordDomesticBatch(now, cfg.User, cfg.Mode, "nxt", "NX", cfg.Domestic, batchCache); err != nil {
					log.Printf("market trends domestic nxt failed (%s/%s): %v", cfg.User, cfg.Mode, err)
				}
			}
			if regularOpen || nxtOpen {
				if err := r.recordDomesticBatch(now, cfg.User, cfg.Mode, "integrated", "UN", cfg.Domestic, batchCache); err != nil {
					log.Printf("market trends domestic integrated failed (%s/%s): %v", cfg.User, cfg.Mode, err)
				}
			}
		}

		// 미장도 국장처럼 **세션별로** 기록한다. 국장이 regular/nxt/integrated 세
		// 계열을 각자 열린 구간에만 적는 것과 같은 규약이고, 세션 코드는
		// usSession 하나에서 나오므로 닫힌 세션에 값이 섞일 수 없다.
		if usSession.Open && len(cfg.Overseas) > 0 {
			if err := r.recordOverseasQuotes(now, cfg.User, cfg.Mode, cfg.Overseas, usSession, batchCache); err != nil {
				log.Printf("market trends overseas failed (%s/%s): %v", cfg.User, cfg.Mode, err)
			}
		}
	}
}

// recordDomesticBatch records one sparkline point per watchlist symbol for the given
// session from the LS realtime bus. 누락 종목은 건너뛰며 KIS로 보강하지 않는다.
//
// 각 계열은 열린 기록 창에서만 쓴다. 국내 피드가 통합 모드라면 곡선에 한해
// 정규장·NXT 창도 그 스냅샷을 기록하며 점마다 실제 원천 축을 보존한다.
func (r *MarketTrendRecorder) recordDomesticBatch(now time.Time, userID, tradeMode, session, market string, entries []DomesticTrendWatchlistEntry, batchCache map[string]trendBatchResult) error {
	codes := make([]string, 0, len(entries))
	names := make(map[string]DomesticTrendWatchlistEntry, len(entries))
	for _, entry := range entries {
		code := normalizeTrendSymbol("domestic", entry.Code)
		trimmedCode := strings.TrimPrefix(code, "A")
		if len(trimmedCode) != 6 {
			r.noteTrendSkip(trendSkipKey(userID, tradeMode, "domestic", session, code), "domestic", session, code, "symbol_normalize_failed")
			continue
		}
		codes = append(codes, trimmedCode)
		names[code] = entry
	}
	if len(codes) == 0 {
		return nil
	}

	targets := []trendRecordTarget{{session: session, date: now.In(kstZone).Format("2006-01-02")}}
	identities := make(map[string]trendSeriesEntry, len(names))
	for code, entry := range names {
		identities[strings.TrimPrefix(code, "A")] = trendSeriesEntry{symbol: code, name: entry.Name, exchange: entry.Exchange}
	}
	return r.recordTrendBatch(now, userID, tradeMode, "domestic", session, "domestic|"+strings.Join(codes, ","),
		codes, identities, targets, venueForMarket(market), nil, batchCache)
}

// recordOverseasQuotes 는 워치리스트 종목마다 스파크라인 점 하나를 적는다.
//
// 계열을 **둘** 쓰되 LS Redis batch snapshot은 설정 묶음당 한 번만 읽는다:
//
//  1. session=""  … 종전 계열. 세션 구분 없이 하루가 이어 붙는다. 세션 파라미터
//     없이 부르는 구 데스크(OverseasStocksPage)가 이걸 그대로 읽으므로 경로도
//     날짜(ET 달력일)도 바꾸지 않는다.
//  2. session=<code> … 신규. 세션별로 갈라 적고 날짜는 **거래일**을 쓴다.
//     야간 주간거래는 ET 자정을 넘기므로 달력일로 적으면 한 세션이 두 파일로
//     쪼개진다(월요일 21:00~24:00 과 화요일 00:00~04:00 이 다른 날짜가 된다).
func (r *MarketTrendRecorder) recordOverseasQuotes(now time.Time, userID, tradeMode string, entries []OverseasTrendWatchlistEntry, sess ussession.State, batchCache map[string]trendBatchResult) error {
	codes := make([]string, 0, len(entries))
	identities := make(map[string]trendSeriesEntry, len(entries))
	for _, entry := range entries {
		symbol := normalizeTrendSymbol("overseas", entry.Symbol)
		if symbol == "" || entry.Exchange == "" {
			reason := "symbol_normalize_failed"
			if symbol != "" {
				reason = "exchange_missing"
			}
			r.noteTrendSkip(trendSkipKey(userID, tradeMode, "overseas", "", symbol), "overseas", "", symbol, reason)
			continue
		}
		codes = append(codes, symbol)
		identities[symbol] = trendSeriesEntry{symbol: symbol, name: entry.Name, exchange: entry.Exchange}
	}
	quoteSession := string(sess.Code)
	targets := []trendRecordTarget{{date: now.In(ussession.Location()).Format("2006-01-02")}}
	if sess.Open && sess.TradingDate != "" {
		targets = append(targets, trendRecordTarget{session: string(sess.Code), date: sess.TradingDate})
	}
	return r.recordTrendBatch(now, userID, tradeMode, "overseas", "", "overseas|"+strings.Join(codes, ","),
		codes, identities, targets, "", &quoteSession, batchCache)
}

type trendRecordTarget struct{ session, date string }

// One cache read, common eligibility guards, and the same append pipeline for every target.
// Domestic venue is the recording window; overseas quoteSession is the source gate.
func (r *MarketTrendRecorder) recordTrendBatch(recordedAt time.Time, userID, tradeMode, market, skipSession, cacheKey string,
	codes []string, entries map[string]trendSeriesEntry, targets []trendRecordTarget,
	venue string, quoteSession *string, batchCache map[string]trendBatchResult) error {
	if len(codes) == 0 {
		return nil
	}
	skip := func(code, reason string) {
		if e, ok := entries[code]; ok {
			code = e.symbol // 조회 쪽(TodaySnapshot)과 같은 표기(국장 A 접두)로 키를 맞춘다
		}
		r.noteTrendSkip(trendSkipKey(userID, tradeMode, market, skipSession, code), market, skipSession, code, reason)
	}
	// Coordinate-backed windows require separate cache entries. A legacy
	// unified snapshot can still serve the recorder's existing display windows.
	exactKey := cacheKey + "|" + venue
	scope := "kr"
	if quoteSession != nil {
		scope = "us"
	}
	batch, cached := batchCache[exactKey]
	if !cached {
		batch, cached = batchCache[cacheKey]
	}
	if !cached {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		route, err := realtimeRoute(ctx, r.deps, scope, venue, "", codes)
		if err != nil {
			for _, code := range codes {
				skip(code, "bus_read_failed")
			}
			return err
		}
		if route.v2 {
			cacheKey = exactKey
			batch.sourceVenue = venue
		} else {
			batch.sourceVenue = route.busVenue
			if scope == "kr" {
				route.venue = route.busVenue
			}
		}
		batch.quotes, batch.err = route.quotes(ctx, r.deps.MarketData)
		batchCache[cacheKey] = batch
	}
	if venue != "" && batch.sourceVenue != venue && batch.sourceVenue != "unified" {
		for _, code := range codes {
			skip(code, "bus_venue_not_served")
		}
		return nil
	}
	if batch.err != nil {
		for _, code := range codes {
			skip(code, "bus_read_failed")
		}
		return batch.err
	}
	for _, code := range codes {
		quote := batch.quotes[code]
		if !quote.Present {
			skip(code, "bus_quote_absent")
			continue
		}
		if quote.Price <= 0 {
			skip(code, "bus_price_invalid")
			continue
		}
		if !quote.FromTradingDay(recordedAt) {
			skip(code, "bus_quote_not_from_trading_day")
			continue
		}
		if quoteSession != nil && quote.SessionCode != "" && quote.SessionCode != *quoteSession {
			skip(code, "bus_quote_other_session")
			continue
		}
		sourceVenue := ""
		if venue != "" {
			sourceVenue = normalizeFeedModeToVenue(quote.FeedMode)
			// A persisted hash may predate a receiver mode change. Require the
			// tick itself to confirm a cross-window unified observation.
			if (sourceVenue != "" && sourceVenue != batch.sourceVenue) ||
				(sourceVenue == "" && batch.sourceVenue != venue) {
				skip(code, "bus_venue_not_served")
				continue
			}
		}
		entry, ok := entries[code]
		if !ok {
			skip(code, "symbol_normalize_failed")
			continue
		}
		skip(code, "")
		for _, target := range targets {
			if err := r.appendSeriesPoint(userID, tradeMode, market, target.session, entry.symbol, entry.name, entry.exchange, target.date, recordedAt, quote.Price, sourceVenue); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *MarketTrendRecorder) appendSeriesPoint(userID, tradeMode, market, session, symbol, name, exchange, date string, recordedAt time.Time, price float64, sourceVenue string) error {
	if price <= 0 {
		return nil
	}

	series, ok := r.loadSeriesFile(userID, tradeMode, market, session, exchange, symbol, date)
	if !ok {
		series = marketTrendSeriesFile{
			Market:   market,
			Session:  session,
			Symbol:   symbol,
			Name:     name,
			Exchange: strings.ToUpper(strings.TrimSpace(exchange)),
			Date:     date,
			Points:   []MarketTrendPoint{},
		}
	}
	if series.Name == "" {
		series.Name = name
	}
	if series.Exchange == "" {
		series.Exchange = strings.ToUpper(strings.TrimSpace(exchange))
	}

	normalizedPoint := MarketTrendPoint{
		Timestamp:   normalizeTrendTimestamp(recordedAt),
		Price:       normalizeTrendPrice(market, price),
		SourceVenue: sourceVenue,
	}
	if normalizedPoint.Price <= 0 {
		return nil
	}

	if size := len(series.Points); size > 0 {
		last := series.Points[size-1]
		if last.Timestamp == normalizedPoint.Timestamp {
			if last == normalizedPoint {
				return nil
			}
			series.Points[size-1] = normalizedPoint
		} else {
			series.Points = append(series.Points, normalizedPoint)
		}
	} else {
		series.Points = append(series.Points, normalizedPoint)
	}
	if len(series.Points) > marketTrendMaxPoints {
		series.Points = series.Points[len(series.Points)-marketTrendMaxPoints:]
	}
	series.UpdatedAt = time.Now().Format(time.RFC3339)
	return r.appendSeriesDelta(userID, tradeMode, series, normalizedPoint)
}

func normalizeTrendMarket(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), "overseas") {
		return "overseas"
	}
	return "domestic"
}

func normalizeTrendSession(market, value string) string {
	if market == "overseas" {
		// 종전에는 미장이면 무조건 "" 를 돌려줘 세션을 죽였다 — 미장 세션 탭이
		// 표시 전용으로 남은 원인 중 하나다. 이제 데스크 탭 id(pre)든 버스
		// 코드(premarket)든 받아서 그 세션 계열로 보낸다.
		//
		// **빈 값·미상은 여전히 ""** 다. 세션 없이 부르는 구 데스크는 종전과
		// 똑같은 레거시 계열(하루 전 구간이 이어 붙은 것)을 그대로 받는다.
		if code, ok := ussession.Parse(value); ok && code != ussession.Closed {
			return string(code)
		}
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "regular":
		return "regular"
	case "nxt":
		return "nxt"
	default:
		return "integrated"
	}
}

func normalizeTrendSymbol(market, value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if market == "overseas" {
		return strings.ToUpper(trimmed)
	}
	trimmed = normalizeDomesticStockCode(trimmed)
	if len(trimmed) != 6 {
		return ""
	}
	return "A" + trimmed
}

func parseTrendSymbolFilter(raw string) map[string]struct{} {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	filter := map[string]struct{}{}
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '|' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	}) {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		normalized := field
		if strings.HasPrefix(strings.ToUpper(field), "A") || len(field) == 6 {
			normalized = normalizeTrendSymbol("domestic", field)
			if normalized == "" {
				normalized = normalizeTrendSymbol("overseas", field)
			}
		} else {
			normalized = normalizeTrendSymbol("overseas", field)
		}
		if normalized != "" {
			filter[normalized] = struct{}{}
		}
	}
	return filter
}

// normalizeDomestic fills a missing/unknown listing market from the domestic
// symbol master. A code the master does not list keeps an empty market
// (unconfirmed) instead of being assumed KOSPI.
func (r *MarketTrendRecorder) normalizeDomestic(entries []DomesticTrendWatchlistEntry) []DomesticTrendWatchlistEntry {
	var marketOf func(code string) string
	if r != nil && r.deps != nil {
		r.symbolsOnce.Do(func() { r.symbols = &symbolStore{root: r.deps.DataRoot} })
		marketOf = func(code string) string {
			list, err := r.symbols.load() // mtime 캐시 — 매 호출 파일을 다시 읽지 않는다
			if err != nil {
				return ""
			}
			want := normalizeDomesticStockCode(code)
			for _, sym := range list {
				if normalizeDomesticStockCode(sym.Code) == want {
					return normalizeExchange(sym.Market)
				}
			}
			return ""
		}
	}
	return normalizeDomesticTrendEntries(entries, marketOf)
}

// normalizeTrendEntries owns validation, first-entry deduplication and ordering.
// Wire fields, identity keys and authoritative exchange resolution are input adapters.
func normalizeTrendEntries[T any](entries []T, keyOf func(T) string, decode func(T) T, less func(T, T) bool) []T {
	seen := map[string]struct{}{}
	normalized := make([]T, 0, len(entries))
	for _, entry := range entries {
		key := keyOf(entry)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, decode(entry))
	}
	sort.Slice(normalized, func(i, j int) bool { return less(normalized[i], normalized[j]) })
	return normalized
}

func normalizeDomesticTrendEntries(entries []DomesticTrendWatchlistEntry, marketOf func(code string) string) []DomesticTrendWatchlistEntry {
	return normalizeTrendEntries(entries,
		func(entry DomesticTrendWatchlistEntry) string { return normalizeTrendSymbol("domestic", entry.Code) },
		func(entry DomesticTrendWatchlistEntry) DomesticTrendWatchlistEntry {
			code := normalizeTrendSymbol("domestic", entry.Code)
			exchange := normalizeDomesticTrendExchange(entry.Exchange)
			// Master identity overrides the saved value; unknown stays unknown.
			if marketOf != nil {
				if m := marketOf(code); m != "" {
					exchange = m
				}
			}
			return DomesticTrendWatchlistEntry{Code: code, Name: strings.TrimSpace(entry.Name), Exchange: exchange, ExchangeName: exchangeName(exchange)}
		},
		func(a, b DomesticTrendWatchlistEntry) bool { return a.Code < b.Code },
	)
}

func normalizeOverseasTrendEntries(entries []OverseasTrendWatchlistEntry) []OverseasTrendWatchlistEntry {
	return normalizeTrendEntries(entries,
		func(entry OverseasTrendWatchlistEntry) string {
			symbol := normalizeTrendSymbol("overseas", entry.Symbol)
			exchange := strings.ToUpper(strings.TrimSpace(entry.Exchange))
			if symbol == "" || exchange == "" {
				return ""
			}
			return exchange + "|" + symbol
		},
		func(entry OverseasTrendWatchlistEntry) OverseasTrendWatchlistEntry {
			return OverseasTrendWatchlistEntry{Symbol: normalizeTrendSymbol("overseas", entry.Symbol), Name: strings.TrimSpace(entry.Name), Exchange: strings.ToUpper(strings.TrimSpace(entry.Exchange)), Sector: strings.TrimSpace(entry.Sector)}
		},
		func(a, b OverseasTrendWatchlistEntry) bool {
			if a.Exchange == b.Exchange {
				return a.Symbol < b.Symbol
			}
			return a.Exchange < b.Exchange
		},
	)
}

// normalizeDomesticTrendExchange returns kospi/kosdaq, or "" when unknown.
func normalizeDomesticTrendExchange(value string) string {
	return normalizeExchange(value)
}

func normalizeTrendTimestamp(recordedAt time.Time) int64 {
	millis := recordedAt.UnixMilli()
	return (millis / marketTrendBucketMS) * marketTrendBucketMS
}

func normalizeTrendPrice(market string, value float64) float64 {
	if value <= 0 {
		return 0
	}
	if market == "domestic" {
		return math.Round(value)
	}
	return math.Round(value*10_000) / 10_000
}

func describeDomesticTrendSessions(now time.Time) (bool, bool) {
	seoul := convertToTimezone(now, "Asia/Seoul")
	weekday := seoul.Weekday()
	if weekday == time.Saturday || weekday == time.Sunday {
		return false, false
	}

	seconds := seoul.Hour()*3600 + seoul.Minute()*60 + seoul.Second()
	regularOpen := seconds >= 9*3600 && seconds < 15*3600+20*60
	nxtOpen := (seconds >= 8*3600 && seconds < 8*3600+50*60) ||
		(seconds >= 9*3600+30 && seconds < 15*3600+20*60) ||
		(seconds >= 15*3600+40*60 && seconds < 20*3600)
	return regularOpen, nxtOpen
}

// overseasTrendSession 은 종전 isOverseasTrendSessionOpen(bool) 을 **세션 enum**
// 으로 확장한 것이다. 판정은 ussession 단일 진실원에 위임한다.
//
// 종전 구현이 왜 틀렸는지(둘 다 이 함수 안에서 사라진다):
//
//  1. 기준 혼용 — weekday 는 ET, minutes 는 KST 였다. 그래서 한국 월요일 10:00
//     (= ET 일요일 21:00) 주간거래가 weekday==Sunday 에 걸려 **통째로 누락**됐다.
//  2. DST 분기가 상수 일부에만 걸려 있었다 — regularStart 만 22:30 KST 로 고정이라
//     겨울(EST)에는 정규장이 ET 08:30 에 열린 것으로 판정됐다(5개월간).
//
// 이제 경계는 ET 벽시계뿐이고 주말 판정도 **거래일** 기준이다.
func overseasTrendSession(now time.Time) ussession.State {
	return ussession.At(now)
}

// isOverseasDaytimeWindow reports whether the US 주간거래(데이마켓) session is the
// active one. 창은 ussession 표(ET 20:00 ~ 익일 04:00) 하나에서만 나온다.
//
// 종전 KST 표(10:00 ~ 17:00 EDT / 18:00 EST)와의 차이: 끝(ET 04:00)은 같고,
// 시작만 여름에 ET 21:00 이었던 것이 ET 20:00 로 한 시간 당겨진다. 세션 사실
// (Blue Ocean ATS 는 20:00 ET 개시)에 맞추는 쪽을 택했고, 이 창이 고르는 것은
// KIS 조회 거래소(BAQ/BAY/BAA)뿐이라 그 한 시간에 주간거래 시세가 아직 없으면
// recordOverseasQuotes 의 `price <= 0 → continue` 가 그냥 건너뛴다 — 없는 값을
// 지어내지 않는다(가짜 데이터 금지).
func isOverseasDaytimeWindow(now time.Time) bool {
	return overseasTrendSession(now).Code == ussession.Daytime
}

// overseasDaytimeExchange maps a regular exchange code to the KIS 주간거래 exchange
// (NYS→BAY, AMS→BAA, NAS→BAQ), matching the live desk's daytime quotes.
func overseasDaytimeExchange(exchange string) string {
	switch strings.ToUpper(strings.TrimSpace(exchange)) {
	case "NYS", "NYSE", "BAY":
		return "BAY"
	case "AMS", "AMEX", "BAA":
		return "BAA"
	default:
		return "BAQ"
	}
}

// overseasTrendDate 는 미장 계열 파일의 날짜 키를 고른다.
//
//	session == ""  → 종전 그대로 ET 달력일. 구 데스크가 이 키로 읽고 있으므로
//	                 한 글자도 바꾸지 않는다.
//	session != ""  → 거래일(TradingDate). 야간 주간거래가 ET 자정을 넘겨도 한
//	                 파일에 이어져야 곡선이 두 조각 나지 않는다.
//
// 기록(recordOverseasQuotes)과 조회(TodaySnapshot)가 같은 함수를 쓰므로 두 쪽이
// 어긋날 수 없다.
func overseasTrendDate(now time.Time, session string) string {
	if strings.TrimSpace(session) == "" {
		return convertToTimezone(now, "America/New_York").Format("2006-01-02")
	}
	return ussession.At(now).TradingDate
}

func convertToTimezone(now time.Time, timezone string) time.Time {
	switch strings.TrimSpace(timezone) {
	case "Asia/Seoul":
		return now.In(svckst.Location())
	case "America/New_York":
		return now.In(svcket.Location())
	default:
		location, err := time.LoadLocation(timezone)
		if err != nil {
			return now
		}
		return now.In(location)
	}
}

// isNewYorkDST 는 삭제했다. 유일한 용도가 "KST 로 인코딩된 미장 시간표를 계절마다
// 밀어 주는 것" 이었고, 그 분기가 상수 일부에만 걸려 있던 것이 겨울 정규장 1시간
// 오차의 원인이었다. 미장 경계는 이제 ussession 의 ET 표에서만 나오므로 서머타임
// 분기 자체가 불필요하다 — 되살리지 말 것.

func sanitizeTrendPathSegment(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "default"
	}
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "..", "_")
	return replacer.Replace(trimmed)
}

func writeJSONAtomically(path string, payload any) error {
	return atomicfile.WriteJSONIndent(path, payload, false, atomicfile.PublicJSONOptions())
}

func defaultDataRootValue(root string) string {
	if strings.TrimSpace(root) != "" {
		return root
	}
	return "/app/data"
}

func formatTrendNumber(value any) string {
	text := strings.TrimSpace(asString(value))
	if text == "" {
		return ""
	}
	cleaned := strings.ReplaceAll(text, ",", "")
	parsed, err := strconv.ParseFloat(cleaned, 64)
	if err != nil {
		return text
	}
	if math.Mod(parsed, 1) == 0 {
		return formatGrouped(int64(math.Round(parsed)))
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", parsed), "0"), ".")
}

// parseTrendPointLimit 은 `?points=` 를 읽는다. 0/빈 값/해석 불가는 "제한 없음"이다
// — 잘못된 값 때문에 조용히 곡선이 잘리는 것보다 전량을 주는 쪽이 안전하다.
func parseTrendPointLimit(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	if n > marketTrendMaxPoints {
		return marketTrendMaxPoints
	}
	return n
}

// trimTrendSeriesPoints 는 각 계열을 **최근 limit 개**로 자른다. 원본 슬라이스를
// 재사용해 복사를 피하되(스냅샷은 이미 호출자 소유의 사본이다) 계열 구조는 유지한다.
func trimTrendSeriesPoints(series []marketTrendSeriesFile, limit int) []marketTrendSeriesFile {
	for i := range series {
		if len(series[i].Points) > limit {
			series[i].Points = series[i].Points[len(series[i].Points)-limit:]
		}
	}
	return series
}

// trendWaitingReasons 는 그 자체로는 정상일 수 있는 사유(첫 체결 전·무거래·세션 전환 직후)다.
// 수신 연결과 구독 한도가 정상이라는 근거가 있을 때만 「대기」로 남기고, 아니면 장애 사유로 바꾼다.
var trendWaitingReasons = map[string]bool{
	"bus_quote_absent":               true,
	"bus_quote_not_from_trading_day": true,
	"bus_quote_other_session":        true,
}

// feedConnectionHealthy 는 수신기(md:feed:status)가 스트리밍 중이고 모든 샤드가 연결됐으며
// 최근에 관측됐는지 본다(domestic 일봉 시드와 같은 기준·필드).
func feedConnectionHealthy(status map[string]string, now time.Time) bool {
	if status["startup_state"] != "streaming" {
		return false
	}
	shards, e1 := strconv.Atoi(strings.TrimSpace(status["shards"]))
	connected, e2 := strconv.Atoi(strings.TrimSpace(status["connected_shards"]))
	observedMS, e3 := strconv.ParseInt(strings.TrimSpace(status["observed_at_unix_ms"]), 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || shards <= 0 || connected != shards || observedMS <= 0 {
		return false
	}
	age := now.Sub(time.UnixMilli(observedMS))
	return age >= -5*time.Second && age <= domesticFeedStatusFreshness
}

// 종목 구독 적용 근거(수신기 계약). 수신기 전체가 정상이어도 그 종목이 실제로 구독됐는지는
// 이 근거로만 안다 — 쓰기 성공·전역 연결·키 없는 응답은 근거가 아니다.
const (
	subscriptionApplied = "applied"
	subscriptionFailed  = "failed"
	subscriptionUnknown = "unknown"
)

// Kept injectable for the recorder's waiting-state tests.
var trendSubscriptionEvidence = func(status map[string]string, market, code, session string) string {
	var facts realtimeRegistrationFacts
	if json.Unmarshal([]byte(status["subscription_facts"]), &facts) != nil {
		return subscriptionUnknown
	}
	if market == "overseas" {
		for _, axis := range candleBatchListings["us"] {
			coord := marketdata.RealtimeCoordinate{Market: "us", Symbol: code, ListingExchange: axis, FeedAxis: axis}
			if evidence := facts.evidence(coord, "trade"); evidence != subscriptionUnknown {
				return evidence
			}
		}
		return subscriptionUnknown
	}
	axis := trendDomesticAxis(session)
	return facts.evidence(marketdata.RealtimeCoordinate{Market: "kr", Symbol: code, FeedAxis: axis}, "trade")
}

func trendDomesticAxis(session string) string {
	switch session {
	case "regular":
		return "krx"
	case "nxt":
		return "nxt"
	default:
		return "unified"
	}
}

// refineWaitingSkips 는 「정상일 수 있는」 사유를 수신기 상태로 확인한다. 상태를 못 읽으면
// feed_status_unknown(확인 불가 = 장애 쪽), 연결이 끊겼거나 낡았으면 feed_disconnected,
// 이 종목이 구독 한도 밖으로 밀렸으면 demand_overflow 로 바꾼다. 그 위에서도 종목 구독이
// 실제 적용됐다는 근거가 있을 때만 「대기」로 남기고, 적용 실패면 subscription_failed(장애),
// 근거가 없으면 subscription_unconfirmed(미확인)로 내린다.
func (r *MarketTrendRecorder) refineWaitingSkips(now time.Time, market, session string, skipped map[string]string) {
	waiting := false
	for _, reason := range skipped {
		waiting = waiting || trendWaitingReasons[reason]
	}
	if !waiting {
		return
	}
	var status map[string]string
	var err error = errors.New("feed status unavailable")
	if r.deps != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		status, err = realtimeFeedStatus(ctx, r.deps)
		cancel()
	}
	overflow := map[string]bool{}
	var tuples []realtimeDemandTuple
	hasTuples := status["demand_overflow_tuples"] != ""
	if hasTuples && json.Unmarshal([]byte(status["demand_overflow_tuples"]), &tuples) != nil {
		tuples = nil
	}
	if err == nil && !hasTuples {
		var listed []string
		if raw := strings.TrimSpace(status["demand_overflow_list"]); raw != "" {
			_ = json.Unmarshal([]byte(raw), &listed)
		}
		for _, id := range listed {
			overflow[id] = true
		}
	}
	for symbol, reason := range skipped {
		if !trendWaitingReasons[reason] {
			continue
		}
		prefix := "kr:"
		code := strings.TrimPrefix(symbol, "A")
		if market == "overseas" {
			prefix, code = "us:", symbol
		}
		if hasTuples {
			coords := realtimeCoordinates(r.deps, strings.TrimSuffix(prefix, ":"), trendDomesticAxis(session), []string{code})
			for _, coord := range coords {
				for _, tuple := range tuples {
					if tuple.matches(coord, "trade", session) {
						overflow[prefix+code] = true
					}
				}
			}
		}
		switch {
		case err != nil:
			skipped[symbol] = "feed_status_unknown"
		case !feedConnectionHealthy(status, now):
			skipped[symbol] = "feed_disconnected"
		case overflow[prefix+code]:
			skipped[symbol] = "demand_overflow"
		default:
			switch trendSubscriptionEvidence(status, market, code, session) {
			case subscriptionApplied:
			case subscriptionFailed:
				skipped[symbol] = "subscription_failed"
			default:
				skipped[symbol] = "subscription_unconfirmed"
			}
		}
	}
}
