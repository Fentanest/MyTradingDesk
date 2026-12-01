package handlers

// 체결 목록 초기값 — 화면이 종목·축에 진입할 때 한 번 부르는 읽기 전용 경로.
//
// 국장은 LS t8454(통합 시간대별체결, exchgubun K/N/U), 미장은 LS g3102(해외주식
// 시간대별)로 최근 체결을 읽는다. 두 TR 모두 체결번호가 없고, 미장 g3102 는
// 세션 입력이 없어서 각 행의 현지(ET) 체결 시각을 ussession.FromLocal 로 세션에
// 대응시킨다(실시간 체결·마지막 값이 쓰는 같은 세션 모델). 주간거래(daytime)는
// g3102 가 그 구간 체결을 주는지 명세에 근거가 없어 채우지 않고 unsupported 로
// 답한다 — 다른 축 체결을 주간거래로 보이게 하지 않는다.
//
// 증권사 호출은 진입당 **물리 1회**다(연속 조회로 더 읽지 않는다). 같은 종목·축의
// 동시 진입은 그 한 번의 조회에 합류해 모두가 같은 결과를 받고, 직전 성공 결과는
// 짧게 재사용한다(화면 갱신 주기로 다시 묻지 않는다). 실패는 재시도·대체값 없이
// 실패로 돌려준다. 응답 status 는 서로 다른 네 상태다: ok(증권사가 더 없다고 알린 완전한
// 응답의 행) · empty(더 없다고 알린 완전한 응답에 해당 구간 체결 없음) · incomplete(한 번의
// 조회 범위 밖에 이전 체결이 더 있거나, 있는지 알 수 없음 — reason 으로 구분, 얻은 행은 그대로
// 싣는다) · unsupported(조회하지 않음). 미완료·불명을 빈 성공처럼 돌려주지 않는다.
// 획득 범위의 판정은 recentTradesUSPage 옆 주석에 있다.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

const (
	recentTradesMaxRows = 60 // 화면 테이프 최대 행(TAPE_MAX_ROWS)과 같다.
	// g3102 readcnt. 값의 출처는 공식 요청 예시(attachments/ls/apis-public-20261111.json:871 의 30)일 뿐이다.
	// 명세는 readcnt 를 Number·길이 4 로만 정의하고(ls-sec-openapi-tr-field-spec-ko.md:7611) 허용 최대값을
	// 밝히지 않는다 — 상한은 **미확인**이며, 이 값으로 완전·불완전을 가르지 않는다(응답의 연속 표시로만 가른다).
	// 획득 범위 판정(2026-11-13 총괄, 이의 시 변경): 선택한 축의 초기 체결 목록은 「화면 진입당 증권사 물리
	// 조회 1회, 요청 행 수 30(명세의 공식 예시값)」으로 얻은 범위까지만 채운다. 허용 최대 행 수는 명세·보존
	// 응답에서 확인되지 않았으므로 추정으로 늘리지 않는다. 증권사가 「더 있음(Y)」을 알리면 불완전으로 표시하고,
	// 그 뒤는 실시간 체결이 쌓여 채운다. 근거 없는 상한이 아니라 「진입당 1회」 요구에서 나온 획득 범위다.
	recentTradesUSPage  = 30
	recentTradesReuse   = 10 * time.Second
	recentTradesTimeout = 25 * time.Second
)

type recentTrade struct {
	TradingDate string  `json:"trading_date,omitempty"` // 미장만(YYYY-MM-DD, 세션 모델의 거래일). 국장 TR 은 날짜를 주지 않아 생략한다.
	Time        string  `json:"time"`                   // 현지 HH:MM:SS (국장 KST, 미장 ET)
	Price       float64 `json:"price"`
	Qty         float64 `json:"qty"`
}

type recentTradesResult struct {
	Market string        `json:"market"`
	Axis   string        `json:"axis"`
	Code   string        `json:"code"`
	Status string        `json:"status"`           // ok | empty | incomplete | unsupported
	Reason string        `json:"reason,omitempty"` // incomplete 일 때만: more_available | continuation_unknown
	Source string        `json:"source,omitempty"`
	Trades []recentTrade `json:"trades"` // 최신 → 과거
}

type recentTradesFlight struct {
	done chan struct{}
	res  *recentTradesResult
	err  error
}

var (
	recentTradesMu     sync.Mutex
	recentTradesFlying = map[string]*recentTradesFlight{}
	recentTradesCached = map[string]recentTradesCacheEntry{}
)

type recentTradesCacheEntry struct {
	res     *recentTradesResult
	expires time.Time
}

func marketRecentTrades(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		market, axis, ok := lastKnownRequestAxis(c)
		if !ok {
			return errJSON(c, fiber.StatusBadRequest, "market and one explicit axis required")
		}
		code := normalizeRealtimeCode(c.Query("code"))
		if market == "kr" {
			code = normalizeDomesticStockCode(c.Query("code"))
		}
		if code == "" {
			return errJSON(c, fiber.StatusBadRequest, "code required")
		}
		if market == "us" && axis == string(ussession.Daytime) {
			return c.JSON(recentTradesResult{Market: market, Axis: axis, Code: code, Status: "unsupported", Trades: []recentTrade{}})
		}
		exchange := ""
		if market == "us" {
			exchange = lsOverseasExchCDForInput(c.Query("exchange"))
		}
		if d == nil || d.LS == nil {
			return marketLookupFailure(c, fiber.StatusServiceUnavailable, "ls client not configured")
		}
		// The flight and its cached result can outlive this request.
		code = strings.Clone(code)
		exchange = strings.Clone(exchange)
		key := strings.Join([]string{market, axis, code, exchange}, "|")
		var regular lastKnownSessionWindow
		var cutoff time.Time
		var closed bool
		if market == "kr" && axis == "krx" {
			regular, cutoff, closed = recentTradesRegularWindow(d, lastKnownNow(d))
			key += "|" + regular.start.Format(time.RFC3339) + "|" + regular.end.Format(time.RFC3339) + "|" + cutoff.Format(time.RFC3339)
			if closed {
				key += "|closed"
			}
		}
		res, err := recentTradesJoin(c.Context(), key, func(ctx context.Context) (*recentTradesResult, error) {
			if market == "kr" {
				return fetchRecentTradesKR(ctx, d, code, axis, regular, cutoff, closed)
			}
			return fetchRecentTradesUS(ctx, d, code, axis, exchange)
		})
		if err != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "recent trades: "+err.Error())
		}
		return c.JSON(res)
	}
}

// recentTradesJoin: 같은 키의 진행 중 조회에 합류하고, 직전 성공을 짧게 재사용한다.
// 조회 자체는 요청자와 독립된 시간 제한으로 돌아 한 요청자의 취소가 합류자를 깨지 않는다.
func recentTradesJoin(ctx context.Context, key string, fetch func(context.Context) (*recentTradesResult, error)) (*recentTradesResult, error) {
	recentTradesMu.Lock()
	if entry, ok := recentTradesCached[key]; ok && time.Now().Before(entry.expires) {
		recentTradesMu.Unlock()
		return entry.res, nil
	}
	flight, joined := recentTradesFlying[key]
	if !joined {
		flight = &recentTradesFlight{done: make(chan struct{})}
		recentTradesFlying[key] = flight
		go func() {
			runCtx, cancel := context.WithTimeout(context.Background(), recentTradesTimeout)
			defer cancel()
			res, err := fetch(runCtx)
			recentTradesMu.Lock()
			flight.res, flight.err = res, err
			delete(recentTradesFlying, key)
			if err == nil {
				now := time.Now()
				for k, e := range recentTradesCached {
					if now.After(e.expires) {
						delete(recentTradesCached, k)
					}
				}
				recentTradesCached[key] = recentTradesCacheEntry{res: res, expires: now.Add(recentTradesReuse)}
			}
			recentTradesMu.Unlock()
			close(flight.done)
		}()
	}
	recentTradesMu.Unlock()
	select {
	case <-flight.done:
		return flight.res, flight.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// lsContinuation 은 응답 헤더 tr_cont 의 세 값이다. 명세(ls-sec-openapi-tr-field-spec-ko.md:3941 t8454,
// :7655 g3102)는 Y=연속 있음·N=연속 없음만 정의한다. 누락·빈 값·그 밖의 값은 어느 쪽인지 알 수 없으므로
// 「더 없음」으로 뭉개지 않고 unknown 으로 끝까지 가져간다 — 명시적 N 만 「더 없음」이다.
type lsContinuation int

const (
	lsContinuationUnknown lsContinuation = iota
	lsContinuationMore
	lsContinuationNone
)

func parseLSContinuation(v any) lsContinuation {
	s, ok := v.(string)
	if !ok {
		return lsContinuationUnknown
	}
	switch s {
	case "Y":
		return lsContinuationMore
	case "N":
		return lsContinuationNone
	}
	return lsContinuationUnknown
}

// lsTradePage 는 한 TR 의 한 번의 조회 결과다(UseNumber 로 17자리 cts_seq 보존).
type lsTradePage struct {
	out   map[string]any
	rows  []any
	cont  lsContinuation
	cntKy string
}

func lsTradePageCall(ctx context.Context, d *Deps, resource, tr string, input map[string]any, key string) (*lsTradePage, error) {
	payload, raw, err := d.LS.CallWithContinuationSingleAttempt(ctx, "prod", resource, tr, map[string]any{tr + "InBlock": input}, key)
	if err != nil {
		return nil, err
	}
	var decoded map[string]any
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	out := asMap(decoded[tr+"OutBlock"])
	rows, ok := decoded[tr+"OutBlock1"].([]any)
	if !ok && decoded[tr+"OutBlock1"] != nil {
		return nil, fmt.Errorf("%sOutBlock1 is not a list", tr)
	}
	transport := asMap(raw["_ls_transport"])
	return &lsTradePage{out: out, rows: rows, cont: parseLSContinuation(transport["tr_cont"]), cntKy: asString(transport["tr_cont_key"])}, nil
}

func recentTradeNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

func recentTradeClock(v any) (string, bool) {
	digits := asString(v)
	if len(digits) < 6 {
		return "", false
	}
	digits = digits[:6]
	for _, r := range digits {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return digits[0:2] + ":" + digits[2:4] + ":" + digits[4:6], true
}

// recentTradesStatus 는 국장·미장 공용의 단일 완전성 판정이다. 행 수가 아니라 응답 자체가 알리는 연속
// 여부로만 가른다. 증권사가 명시적으로 더 없다고(N) 알렸을 때만 완전하다: 행이 있으면 ok, 없으면 empty.
// 더 있다고(Y) 알리면 얻은 행이 있든 없든 incomplete/more_available(이전 체결이 더 있을 수 있음),
// 연속 여부를 알 수 없으면(누락·빈 값·예상 밖 값) incomplete/continuation_unknown — 어느 쪽도 「체결 없음」이
// 아니다. 얻은 행은 상태와 무관하게 그대로 싣는다(최신 체결 자체는 확인된 값이다).
func recentTradesStatus(found int, cont lsContinuation) (status, reason string) {
	switch cont {
	case lsContinuationNone:
		if found > 0 {
			return "ok", ""
		}
		return "empty", ""
	case lsContinuationMore:
		return "incomplete", "more_available"
	default:
		return "incomplete", "continuation_unknown"
	}
}

func recentTradesRegularWindow(d *Deps, now time.Time) (lastKnownSessionWindow, time.Time, bool) {
	if scope, closed := lastKnownClosedSessionAt(d, "kr", "krx", now); closed {
		// Use KRX execution windows on the close's date, including date
		// overrides. Order entry and other venues do not end the KRX tape.
		_, execution := lastKnownSessionWindows(d, "kr", scope.end.In(kstZone).Format("2006-01-02"))
		var cutoff time.Time
		for _, window := range execution {
			if window.axis == "krx" && !window.start.Before(scope.end) && (cutoff.IsZero() || window.start.Before(cutoff)) {
				cutoff = window.start
			}
		}
		return lastKnownSessionWindow{axis: "krx", start: scope.start, end: scope.end}, cutoff, true
	}
	if open, known := projectionAxisStateAt(projectionCalendarReader(d), "kr", "J", now); known && open {
		windows, _ := lastKnownSessionWindows(d, "kr", now.In(kstZone).Format("2006-01-02"))
		for _, window := range windows {
			if window.axis == "krx" {
				return window, window.end.Add(time.Second), false
			}
		}
	}
	return lastKnownSessionWindow{}, time.Time{}, false
}

func fetchRecentTradesKR(ctx context.Context, d *Deps, code, axis string, regular lastKnownSessionWindow, cutoff time.Time, closed bool) (*recentTradesResult, error) {
	gubun := map[string]string{"krx": "K", "nxt": "N", "unified": "U"}[axis]
	if gubun == "" {
		return nil, fmt.Errorf("unsupported kr axis %q", axis)
	}
	input := map[string]any{"shcode": code, "cvolume": 0, "starttime": "", "endtime": "", "cts_time": "", "exchgubun": gubun}
	unknownCutoff := closed && cutoff.IsZero()
	if unknownCutoff {
		// Without a later execution boundary, keep the proven window through the closing second.
		cutoff = regular.end.Add(time.Second)
	}
	if axis == "krx" && closed && !regular.end.IsZero() {
		// LS time bounds have minute granularity. Cover the whole trading
		// window on the wire and filter the returned rows at second precision.
		input["starttime"] = regular.start.Add(-time.Minute).Format("1504")
		input["endtime"] = cutoff.Add(time.Minute - time.Nanosecond).Format("1504")
	}
	res := &recentTradesResult{Market: "kr", Axis: axis, Code: code, Status: "ok", Source: "ls-t8454", Trades: []recentTrade{}}
	p, err := lsTradePageCall(ctx, d, "/stock/market-data", "t8454", input, "")
	if err != nil {
		return nil, err
	}
	unknownVenue, outsideRegular, unverifiedAfterClose := false, false, false
	startClock, cutoffClock := regular.start.Format("15:04:05"), cutoff.Format("15:04:05")
	for _, item := range p.rows {
		row := asMap(item)
		clock, ok := recentTradeClock(row["chetime"])
		price, okP := recentTradeNumber(row["price"])
		qty, okQ := recentTradeNumber(row["cvolume"])
		if !ok || !okP || !okQ || price <= 0 || qty < 0 {
			return nil, fmt.Errorf("t8454 row malformed")
		}
		if qty == 0 {
			continue // 실시간 경로와 같이 체결량 0 은 체결이 아니다.
		}
		if axis == "krx" {
			if _, err := time.Parse("15:04:05", clock); err != nil {
				return nil, fmt.Errorf("t8454 row malformed")
			}
			if asString(row["exchname"]) != "KRX" {
				unknownVenue = true
				continue
			}
			if regular.end.IsZero() {
				continue
			}
			if clock < startClock || clock >= cutoffClock {
				outsideRegular = true
				unverifiedAfterClose = unverifiedAfterClose || (unknownCutoff && clock >= cutoffClock)
				continue
			}
		}
		res.Trades = append(res.Trades, recentTrade{Time: clock, Price: price, Qty: qty})
	}
	// 한 쪽에 온 최신 체결이 목록이다(더 과거는 연속 조회로 받을 수 있으나 읽지 않는다).
	sort.SliceStable(res.Trades, func(i, j int) bool { return res.Trades[i].Time > res.Trades[j].Time })
	if len(res.Trades) > recentTradesMaxRows {
		res.Trades = res.Trades[:recentTradesMaxRows]
	}
	res.Status, res.Reason = recentTradesStatus(len(res.Trades), p.cont)
	switch {
	case axis == "krx" && (regular.end.IsZero() || unverifiedAfterClose):
		res.Status, res.Reason = "incomplete", "regular_session_unverified"
	case unknownVenue:
		res.Status, res.Reason = "incomplete", "trade_venue_unverified"
	case outsideRegular && len(res.Trades) == 0 && res.Status != "incomplete":
		// The existing one-physical-query budget prohibits walking the
		// continuation to find an earlier regular-session execution.
		res.Status, res.Reason = "incomplete", "regular_trades_missing"
	}
	return res, nil
}

func fetchRecentTradesUS(ctx context.Context, d *Deps, symbol, axis, exchcd string) (*recentTradesResult, error) {
	input := map[string]any{"delaygb": "R", "keysymbol": exchcd + symbol, "exchcd": exchcd, "symbol": symbol, "readcnt": recentTradesUSPage, "cts_seq": json.Number("0")}
	res := &recentTradesResult{Market: "us", Axis: axis, Code: symbol, Status: "ok", Source: "ls-g3102", Trades: []recentTrade{}}
	p, err := lsTradePageCall(ctx, d, "/overseas-stock/market-data", "g3102", input, "")
	if err != nil {
		return nil, err
	}
	runDate := ""
	for _, item := range p.rows {
		row := asMap(item)
		date, clock := asString(row["locdate"]), asString(row["loctime"])
		state, okS := ussession.FromLocal(date, clock)
		c6, okC := recentTradeClock(clock)
		price, okP := recentTradeNumber(row["price"])
		qty, okQ := recentTradeNumber(row["exevol"])
		if !okS || !okC || !okP || !okQ || price <= 0 || qty < 0 {
			return nil, fmt.Errorf("g3102 row malformed")
		}
		if qty == 0 {
			continue
		}
		// 요청 축의 가장 최근 거래일 구간만 쓴다. 최신→과거 순이므로 그 구간이 끝나면 멈춘다.
		if string(state.Code) != axis || (runDate != "" && state.TradingDate != runDate) {
			if runDate != "" {
				break
			}
			continue
		}
		runDate = state.TradingDate
		res.Trades = append(res.Trades, recentTrade{TradingDate: state.TradingDate, Time: c6, Price: price, Qty: qty})
		if len(res.Trades) >= recentTradesMaxRows {
			break
		}
	}
	res.Status, res.Reason = recentTradesStatus(len(res.Trades), p.cont)
	return res, nil
}
