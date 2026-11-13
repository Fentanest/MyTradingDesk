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
// 호출은 종목·축당 하나로 합류하고 직전 성공 결과를 짧게 재사용한다(화면 갱신
// 주기로 다시 묻지 않는다). 실패는 재시도·대체값 없이 실패로 돌려준다.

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
	recentTradesMaxRows  = 60 // 화면 테이프 최대 행(TAPE_MAX_ROWS)과 같다.
	recentTradesMaxPages = 6
	recentTradesUSPage   = 30 // 명세 예시 readcnt
	recentTradesReuse    = 10 * time.Second
	recentTradesTimeout  = 25 * time.Second
)

type recentTrade struct {
	Date  string  `json:"date,omitempty"` // 미장만(현지 YYYYMMDD)
	Time  string  `json:"time"`           // 현지 HH:MM:SS (국장 KST, 미장 ET)
	Price float64 `json:"price"`
	Qty   float64 `json:"qty"`
}

type recentTradesResult struct {
	Market    string        `json:"market"`
	Axis      string        `json:"axis"`
	Code      string        `json:"code"`
	Status    string        `json:"status"` // ok | unsupported
	Source    string        `json:"source,omitempty"`
	Trades    []recentTrade `json:"trades"` // 최신 → 과거
	Truncated bool          `json:"truncated,omitempty"`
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
		if code == "" || (market == "kr" && !isSixDigits(code)) {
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
		key := strings.Join([]string{market, axis, code, exchange}, "|")
		res, err := recentTradesJoin(c.Context(), key, func(ctx context.Context) (*recentTradesResult, error) {
			if market == "kr" {
				return fetchRecentTradesKR(ctx, d, code, axis)
			}
			return fetchRecentTradesUS(ctx, d, code, axis, exchange)
		})
		if err != nil {
			return marketLookupFailure(c, fiber.StatusBadGateway, "recent trades: "+err.Error())
		}
		return c.JSON(res)
	}
}

func isSixDigits(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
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

// lsTradePages 는 한 TR 의 연속 조회 한 쪽을 돌려준다(UseNumber 로 17자리 cts_seq 보존).
type lsTradePage struct {
	out   map[string]any
	rows  []any
	cont  bool
	cntKy string
}

func lsTradePageCall(ctx context.Context, d *Deps, resource, tr string, input map[string]any, key string) (*lsTradePage, error) {
	payload, raw, err := d.LS.CallWithContinuation(ctx, "prod", resource, tr, map[string]any{tr + "InBlock": input}, key)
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
	return &lsTradePage{out: out, rows: rows, cont: asString(transport["tr_cont"]) == "Y", cntKy: asString(transport["tr_cont_key"])}, nil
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

func fetchRecentTradesKR(ctx context.Context, d *Deps, code, axis string) (*recentTradesResult, error) {
	gubun := map[string]string{"krx": "K", "nxt": "N", "unified": "U"}[axis]
	if gubun == "" {
		return nil, fmt.Errorf("unsupported kr axis %q", axis)
	}
	input := map[string]any{"shcode": code, "cvolume": 0, "starttime": "", "endtime": "", "cts_time": "", "exchgubun": gubun}
	res := &recentTradesResult{Market: "kr", Axis: axis, Code: code, Status: "ok", Source: "ls-t8454", Trades: []recentTrade{}}
	key := ""
	for page := 0; page < recentTradesMaxPages && len(res.Trades) < recentTradesMaxRows; page++ {
		p, err := lsTradePageCall(ctx, d, "/stock/market-data", "t8454", input, key)
		if err != nil {
			return nil, err
		}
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
			res.Trades = append(res.Trades, recentTrade{Time: clock, Price: price, Qty: qty})
		}
		if !p.cont {
			break
		}
		cursor := asString(p.out["cts_time"])
		if cursor == "" || p.cntKy == "" {
			return nil, fmt.Errorf("t8454 continuation without cursor")
		}
		input["cts_time"], key = cursor, p.cntKy
		if page == recentTradesMaxPages-1 {
			res.Truncated = true
		}
	}
	sort.SliceStable(res.Trades, func(i, j int) bool { return res.Trades[i].Time > res.Trades[j].Time })
	if len(res.Trades) > recentTradesMaxRows {
		res.Trades = res.Trades[:recentTradesMaxRows]
	}
	return res, nil
}

func fetchRecentTradesUS(ctx context.Context, d *Deps, symbol, axis, exchcd string) (*recentTradesResult, error) {
	input := map[string]any{"delaygb": "R", "keysymbol": exchcd + symbol, "exchcd": exchcd, "symbol": symbol, "readcnt": recentTradesUSPage, "cts_seq": json.Number("0")}
	res := &recentTradesResult{Market: "us", Axis: axis, Code: symbol, Status: "ok", Source: "ls-g3102", Trades: []recentTrade{}}
	key, runDate, runEnded := "", "", false
	for page := 0; page < recentTradesMaxPages && len(res.Trades) < recentTradesMaxRows && !runEnded; page++ {
		p, err := lsTradePageCall(ctx, d, "/overseas-stock/market-data", "g3102", input, key)
		if err != nil {
			return nil, err
		}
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
					runEnded = true
					break
				}
				continue
			}
			runDate = state.TradingDate
			res.Trades = append(res.Trades, recentTrade{Date: date, Time: c6, Price: price, Qty: qty})
			if len(res.Trades) >= recentTradesMaxRows {
				break
			}
		}
		if runEnded || len(res.Trades) >= recentTradesMaxRows || !p.cont {
			break
		}
		seq := asString(p.out["cts_seq"])
		if seq == "" || p.cntKy == "" {
			return nil, fmt.Errorf("g3102 continuation without cursor")
		}
		input["cts_seq"], key = json.Number(seq), p.cntKy
		if page == recentTradesMaxPages-1 {
			res.Truncated = true
		}
	}
	return res, nil
}
