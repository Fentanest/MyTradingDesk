// Package marketdata reads the realtime market-data bus that the ls-market-feed
// container publishes to Redis (keys under md:*). It lets api-gateway serve
// quotes / session data sourced from LS instead of polling KIS.
//
// The bus contract is defined in apps/open-trading-api/ls-market-feed/README.md.
package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/kst"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
	"github.com/redis/go-redis/v9"
)

// Quote is a normalized latest-snapshot for one symbol (from md:last:{code}).
type Quote struct {
	Source      string  `json:"-"`
	Code        string  `json:"code"`
	Market      string  `json:"market"`
	FeedMode    string  `json:"feed_mode,omitempty"`
	Price       float64 `json:"price"`
	PriceBasis  string  `json:"price_basis,omitempty"`
	Change      float64 `json:"change"`
	ChangePct   float64 `json:"change_pct"`
	TradeVolume float64 `json:"trade_volume"`
	AccVolume   float64 `json:"acc_volume"`
	// Turnover is absent on frames without a value field (US GSC); nil, not 0.
	Turnover      *float64 `json:"turnover"`
	Open          float64  `json:"open"`
	High          float64  `json:"high"`
	Low           float64  `json:"low"`
	BusinessDate  string   `json:"business_date,omitempty"`
	MarketClsCode string   `json:"market_cls_code,omitempty"`
	TradeTime     string   `json:"trade_time,omitempty"`
	Session       string   `json:"session"`
	// SessionCode 는 기계 판정용 세션 코드다(국장: regular|nxt_after…, 미장:
	// daytime|premarket|regular|after|closed). Session 은 화면용 한글 라벨이라
	// 문자열 비교로 세션을 가르면 라벨 문구 하나에 로직이 깨진다.
	SessionCode string `json:"session_code,omitempty"`
	// TZ 는 Date/TradeTime 이 **어느 현지 벽시계인지** 자기서술한다
	// (Asia/Seoul | America/New_York). 버스 규약: "date/trade_time 은 항상 그
	// 시장의 현지 벽시계이고, tz 가 그 존을 말한다." 이게 없으면 소비자가
	// 시장 접두사로 존을 추측하게 되고, 그게 미장에서 KST 날짜 + ET 시각을
	// 붙여 하루가 어긋나던 오염의 원인이었다.
	TZ string `json:"tz,omitempty"`
	// Date 는 스냅샷이 찍힌 **현지 거래일(YYYYMMDD)** 이다. 프레임의 trade_time 은
	// "HHMMSS" 라 날짜가 없어, 이것 없이는 전일 스냅샷과 오늘 실시간을 구분할 수 없다.
	// 국장은 KST, 미장은 LS GSC 의 ovsdate(현지 ET).
	Date string `json:"date,omitempty"`
	// KorDate/KorTime 은 미장 전용 — LS GSC 가 현지 쌍(ovsdate/trdtm)과 함께 주는
	// 한국 쌍(kordate/kortm)이다. KST 는 DST 가 없어 절대 시각 환산이 무조건
	// 정확하므로, 시각 계산이 필요한 소비자는 이쪽을 쓴다. 국장은 Date/TradeTime
	// 과 같은 값이라 피드가 싣지 않는다.
	KorDate string `json:"kor_date,omitempty"`
	KorTime string `json:"kor_time,omitempty"`
	RecvTs  int64  `json:"recv_ts"`
	Present bool   `json:"present"`
	// Strength is the LS 체결강도 (chdegree). Pointer so codes whose feed rows carry
	// no strength omit the field entirely — consumers must distinguish "no data"
	// from a real low value, so we never coerce absent to 0.
	Strength *float64 `json:"strength,omitempty"`
}

// kstZone 은 거래일 판정 기준(Asia/Seoul, 서머타임 없음)이다.
var kstZone = kst.Location()

// TodayKST 는 오늘의 KST 거래일 키(YYYYMMDD)다.
func TodayKST(now time.Time) string { return now.In(kstZone).Format("20060102") }

// snapshotMaxAge 는 date 필드가 없는 **구버전 피드** 스냅샷의 폴백 신선도 기준이다.
// 새 피드는 date 를 싣지만, 피드가 아직 갱신 전이거나 롤백된 상황에서 이 가드가
// 스냅샷을 통째로 죽여 KIS 폴백 폭주를 만들면 안 되므로 recv_ts 로 대신 판정한다.
// 종전 TTL(1h)보다 넉넉하되 하루를 넘지 않는 값.
const snapshotMaxAge = 12 * time.Hour

// KR zone and first session boundary. The boundary is the domestic contract's
// `nxt_pre_open` (08:00, seconds) — `kr_contract_boundary_test.go` pins it to the
// contract file so this constant cannot drift silently.
const (
	krZoneName                 = "Asia/Seoul"
	krFirstSessionBoundarySecs = 8 * 3600
)

// FromTradingDay reports whether this snapshot belongs to the market's **current
// or upcoming** session trading day.
//
// md:last / md:orderbook 의 TTL 을 26h 로 늘린 뒤에는 TTL 이 더 이상 거래일 경계가
// 아니다 — 다음 거래일 개장 시점에 전일 스냅샷이 그대로 살아 있다. 소비층이
// 전일 종가를 오늘 실시간인 것처럼 내보내지 않도록 여기서 한 번에 막는다.
// (ls-market-feed/redisbus.go 의 investorKeyTTL·snapshotKeyTTL 주석과 같은 규약:
//
//	TTL 은 보관 기간, 경계는 payload date + 게이트웨이 당일 필터.)
//
// The gate is the **live/current** one; a previous session's value must go through
// the last-known path (kind=snapshot, stale_reason=last_observation), which keeps
// its date and original session. Widening this gate would present an old value as
// the current price.
//
// The market is chosen by the snapshot's own local zone, not by the request's
// market string: US desks omit the market query on the SSE path.
func (q Quote) FromTradingDay(now time.Time) bool {
	return snapshotFromTradingDay(q.Present, q.TZ, q.Date, q.TradeTime, q.RecvTs, now)
}

// FromTradingDay 는 Quote 와 같은 규약이다(호가도 hotime 에 날짜가 없다).
func (ob Orderbook) FromTradingDay(now time.Time) bool {
	return snapshotFromTradingDay(ob.Present, ob.TZ, ob.Date, ob.Hotime, ob.RecvTs, now)
}

func snapshotFromTradingDay(present bool, tz, date, localTime string, recvTs int64, now time.Time) bool {
	if !present {
		return false
	}
	localZone := strings.TrimSpace(tz)
	switch {
	case usTradingZone(localZone):
		// 미장: date 는 ET 달력일(ovsdate), localTime 은 ET 시각(trdtm).
		// 둘을 세션 모델에 넣어 **거래일**끼리 비교한다 — ET 월요일 23:50 체결과
		// 화요일 01:30 조회는 같은 주간거래 세션이라 통과해야 하고, 금요일
		// 종가 스냅샷은 토요일에 막혀야 한다.
		if date != "" {
			if state, ok := ussession.FromLocal(date, localTime); ok {
				return state.TradingDate == ussession.TradingDateAt(now)
			}
		}
		// 현지 시각이 없으면 판정 근거가 모자라다 → 아래 recv_ts 신선도로 폴백.
	case strings.EqualFold(localZone, krZoneName):
		// 국장: 세션 거래일은 그 체결의 KST 날짜다. 08:00 전 스냅샷은 직전 세션
		// 거래일에 속하므로 오늘(또는 다음 세션) 거래일과 다르면 실시간 관문을
		// 지나지 못한다 — 지난 값은 last_observation 경로로만 나간다.
		if date != "" {
			if day, ok := krSessionDateFromLocal(date, localTime); ok {
				return day == TodayKST(now)
			}
			// A malformed clock must not fall through to recv_ts freshness: that
			// would let a previous-day value pass as live for up to 12 hours.
			// Keep the legacy KR date-only rule and fail closed otherwise.
			if day, ok := krSessionDateFromLocal(date, ""); ok {
				return day == TodayKST(now)
			}
			return false
		}
	case date != "":
		// A payload without a zone predates the self-describing bus contract. Keep
		// its old KST calendar-date rule so a feed rollback does not kill quotes.
		return date == TodayKST(now)
	}
	// 판정 근거가 모자라면(현지 시각 없음 등) recv_ts 신선도로 폴백.
	if recvTs <= 0 {
		return false
	}
	return now.Sub(time.UnixMilli(recvTs)) < snapshotMaxAge
}

// usTradingZone: 이 스냅샷이 미장 현지 벽시계로 찍혔는가.
func usTradingZone(tz string) bool {
	return strings.EqualFold(strings.TrimSpace(tz), ussession.ZoneName)
}

// krSessionDateFromLocal maps a KR snapshot's local wall clock to its session
// trading day (YYYYMMDD). All KR venues run inside one KST date; only a clock
// before the contract's first session boundary (08:00) belongs to the previous
// session day. A missing clock keeps the payload date (the old date-only bus).
func krSessionDateFromLocal(date, localTime string) (string, bool) {
	raw := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(date), "-", ""), "/", "")
	if len(raw) != 8 {
		return "", false
	}
	day, err := time.ParseInLocation("20060102", raw, kstZone)
	if err != nil {
		return "", false
	}
	if strings.TrimSpace(localTime) == "" {
		return raw, true
	}
	hour, minute, second, ok := parseFeedClock(localTime)
	if !ok {
		return "", false
	}
	if hour*3600+minute*60+second < krFirstSessionBoundarySecs {
		day = day.AddDate(0, 0, -1)
	}
	return day.Format("20060102"), true
}

// parseFeedClock accepts HHMMSS/HHMM with optional separators.
func parseFeedClock(value string) (hour, minute, second int, ok bool) {
	raw := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(value), ":", ""), " ", "")
	if len(raw) == 4 {
		raw += "00"
	}
	if len(raw) != 6 {
		return 0, 0, 0, false
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0, 0, 0, false
		}
	}
	hour, _ = strconv.Atoi(raw[0:2])
	minute, _ = strconv.Atoi(raw[2:4])
	second, _ = strconv.Atoi(raw[4:6])
	if hour > 23 || minute > 59 || second > 59 {
		return 0, 0, 0, false
	}
	return hour, minute, second, true
}

func atof(s string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return f
}

// ParseSnapshot converts a md:last HASH (string fields) into a Quote. Pure and
// table-tested; tolerant of missing fields.
func ParseSnapshot(code string, h map[string]string) Quote {
	q := Quote{Code: code, Present: len(h) > 0}
	if v, ok := h["market"]; ok {
		q.Market = v
	}
	if v, ok := h["feed_mode"]; ok {
		q.FeedMode = v
	}
	q.Price = atof(h["price"])
	// md:last and md:tick carry native execution prices from the common feed
	// normalizer, without historical price adjustment. Both REST and SSE must
	// describe that basis so chart tails can keep their strict raw-price gate.
	if q.Price > 0 {
		q.PriceBasis = "raw"
	}
	q.Change = atof(h["change"])
	q.ChangePct = atof(h["change_pct"])
	q.TradeVolume = atof(h["trade_volume"])
	q.AccVolume = atof(h["acc_volume"])
	if v, err := strconv.ParseFloat(strings.TrimSpace(h["turnover"]), 64); err == nil {
		q.Turnover = &v
	}
	q.Open = atof(h["open"])
	q.High = atof(h["high"])
	q.Low = atof(h["low"])
	q.Source = h["source"]
	q.BusinessDate = h["business_date"]
	q.MarketClsCode = h["market_cls_code"]
	q.TradeTime = h["trade_time"]
	q.Session = h["session"]
	q.SessionCode = strings.TrimSpace(h["session_code"])
	q.TZ = strings.TrimSpace(h["tz"])
	q.Date = strings.TrimSpace(h["date"])
	q.KorDate = strings.TrimSpace(h["kor_date"])
	q.KorTime = strings.TrimSpace(h["kor_time"])
	if v, ok := h["recv_ts"]; ok {
		q.RecvTs, _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	}
	// 체결강도: 빈 값/미기재는 nil로 남겨 JSON에서 생략된다(0으로 강제하지 않음).
	if v, ok := h["strength"]; ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			q.Strength = &f
		}
	}
	return q
}

func atoiSafe(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

// Orderbook is a normalized 10-level orderbook (from md:orderbook:{code}).
type Orderbook struct {
	SessionCode    string    `json:"session_code,omitempty"`
	Code           string    `json:"stock_code"`
	Market         string    `json:"market"`
	AskPrices      []float64 `json:"ask_prices"`
	AskVolumes     []int64   `json:"ask_volumes"`
	BidPrices      []float64 `json:"bid_prices"`
	BidVolumes     []int64   `json:"bid_volumes"`
	TotalAskVolume int64     `json:"total_ask_volume"`
	TotalBidVolume int64     `json:"total_bid_volume"`
	// Hotime 은 호가 시각(현지 벽시계 HHMMSS). 국장 프레임은 hotime, LS 해외
	// 호가(GSH)는 loctime 으로 준다 — 피드가 별칭을 합쳐 이 한 필드로 싣는다.
	Hotime string `json:"hotime"`
	// TZ 는 Date/Hotime 이 어느 현지 벽시계인지다. Quote.TZ 와 같은 규약.
	TZ string `json:"tz,omitempty"`
	// KorTime 은 미장 전용 — GSH 의 kortime(한국 호가시각).
	KorTime string `json:"kor_time,omitempty"`
	// Date 는 스냅샷이 찍힌 현지 거래일(YYYYMMDD). Quote.Date 와 같은 이유 —
	// hotime 은 "HHMMSS" 라 날짜가 없다.
	//
	// **GSH 에는 날짜 필드가 아예 없다**(loctime/kortime 둘 다 시각만). 그래서
	// 미장 호가의 date 는 피드가 수신 시각을 tz 로 환산해 파생한다 — 적용 범위는
	// 호가 스냅샷 한정이고, 호가는 본질적으로 "지금"이라 안전하다(CLAUDE.md 13
	// 의 fallback 근거 명시).
	Date    string `json:"date,omitempty"`
	RecvTs  int64  `json:"recv_ts"`
	Present bool   `json:"present"`
	// Axis 는 위 잔량 필드가 어느 거래소 축인지다(krx|nxt|unified). 가격 사다리는
	// 통합 프레임에서 세 축 공용이라 잔량만 축을 가진다.
	Axis string `json:"axis,omitempty"`
	// Axes 는 이 스냅샷이 실제로 분해해 갖고 있는 축 목록이다. 통합(UH1) 프레임은
	// krx/nxt/unified 셋 다, 단일거래소 프레임은 하나뿐이다. 요청 축이 여기 없으면
	// **그 축 데이터는 없는 것**이고, 다른 축으로 대신 채우면 CLAUDE.md 12 위반이다.
	Axes []string `json:"axes,omitempty"`
	// perAxis 는 축별 잔량 원본. AxisView 로만 꺼낸다.
	perAxis map[string]axisBook
}

type axisBook struct {
	askVolumes []int64
	bidVolumes []int64
	totalAsk   int64
	totalBid   int64
}

// HasAxis: 이 스냅샷이 그 축의 잔량을 실제로 들고 있는가.
func (ob Orderbook) HasAxis(axis string) bool {
	_, ok := ob.perAxis[axis]
	return ok
}

// AxisView 는 같은 가격 사다리 위에서 **그 축의 잔량만** 얹은 Orderbook 을 돌려준다.
// 축이 없으면 (zero, false) — 호출자는 그때 축별 원본(KIS REST 세션 파라미터)으로
// 가거나 "이 세션 데이터 없음"으로 표시해야 한다. 절대 다른 축으로 채우지 말 것.
func (ob Orderbook) AxisView(axis string) (Orderbook, bool) {
	book, ok := ob.perAxis[axis]
	if !ok {
		return Orderbook{}, false
	}
	out := ob
	out.AskVolumes = book.askVolumes
	out.BidVolumes = book.bidVolumes
	out.TotalAskVolume = book.totalAsk
	out.TotalBidVolume = book.totalBid
	out.Axis = axis
	return out, true
}

// ParseOrderbook converts a md:orderbook HASH (JSON-array string fields) into an
// Orderbook. Tolerant of missing fields.
func ParseOrderbook(code string, h map[string]string) Orderbook {
	ob := Orderbook{Code: code, Present: len(h) > 0}
	if !ob.Present {
		return ob
	}
	_ = json.Unmarshal([]byte(h["ask_prices"]), &ob.AskPrices)
	_ = json.Unmarshal([]byte(h["ask_volumes"]), &ob.AskVolumes)
	_ = json.Unmarshal([]byte(h["bid_prices"]), &ob.BidPrices)
	_ = json.Unmarshal([]byte(h["bid_volumes"]), &ob.BidVolumes)
	if v, ok := h["market"]; ok {
		ob.Market = v
	}
	ob.TotalAskVolume = atoiSafe(h["total_ask_volume"])
	ob.TotalBidVolume = atoiSafe(h["total_bid_volume"])
	ob.Hotime = h["hotime"]
	ob.TZ = strings.TrimSpace(h["tz"])
	ob.KorTime = strings.TrimSpace(h["kor_time"])
	ob.Date = strings.TrimSpace(h["date"])
	ob.RecvTs = atoiSafe(h["recv_ts"])
	ob.Axis = strings.TrimSpace(h["axis"])
	ob.SessionCode = strings.TrimSpace(h["session_code"])

	rawAxes, hasAxes := h["axes"]
	source := strings.ToLower(strings.TrimSpace(h["source"]))
	declaredAxes := map[string]bool{}
	if hasAxes {
		for _, rawAxis := range strings.Split(rawAxes, ",") {
			axis := strings.ToLower(strings.TrimSpace(rawAxis))
			switch axis {
			case "krx", "nxt", "unified":
				declaredAxes[axis] = true
			}
		}
	}
	verifiedAxis := strings.TrimSpace(h["verified_axis"])
	legacyAxes := !hasAxes && (source == "" || source == "ls" || source == "kis")
	ob.perAxis = map[string]axisBook{}
	for _, axis := range []string{"krx", "nxt", "unified"} {
		// Legacy KIS frames only carried the unified book. Native frames
		// also require the writer-verified axis and the declared axes list.
		if (verifiedAxis != "" && axis != verifiedAxis) ||
			(source == "kis" && verifiedAxis == "" && axis != "unified") ||
			(!declaredAxes[axis] && (!legacyAxes || verifiedAxis != "")) {
			continue
		}
		var book axisBook
		if json.Unmarshal([]byte(h[axis+"_ask_volumes"]), &book.askVolumes) != nil ||
			json.Unmarshal([]byte(h[axis+"_bid_volumes"]), &book.bidVolumes) != nil ||
			len(book.askVolumes) == 0 || len(book.bidVolumes) == 0 {
			continue
		}
		book.totalAsk = atoiSafe(h[axis+"_total_ask_volume"])
		book.totalBid = atoiSafe(h[axis+"_total_bid_volume"])
		ob.perAxis[axis] = book
		ob.Axes = append(ob.Axes, axis)
	}
	return ob
}

// Client wraps a Redis connection to the market-data bus.
type Client struct {
	rdb *redis.Client
}

// NewRedisClientFromURL parses a redis:// URL and constructs a Redis client.
func NewRedisClientFromURL(url string) (*redis.Client, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	return redis.NewClient(opt), nil
}

// NewRedisClientFromOptions constructs a Redis client from options.
func NewRedisClientFromOptions(options *redis.Options) *redis.Client {
	return redis.NewClient(options)
}

// New builds a client from a redis URL (redis://host:port/db). Returns nil,nil
// when url is empty so callers can treat the bus as optional.
func New(url string) (*Client, error) {
	if strings.TrimSpace(url) == "" {
		return nil, nil
	}
	rdb, err := NewRedisClientFromURL(url)
	if err != nil {
		return nil, err
	}
	return &Client{rdb: rdb}, nil
}

func (c *Client) Ping(ctx context.Context) error {
	return c.rdb.Ping(ctx).Err()
}

// Close releases the Redis pool owned by this client. Runtime clients live for
// the process lifetime; bounded measurement clients use this to keep one cell
// from changing the connection state of the next cell.
func (c *Client) Close() error {
	if c == nil || c.rdb == nil {
		return nil
	}
	return c.rdb.Close()
}

// BatchLast fetches the latest snapshot for each code via a pipeline of HGETALL.
func (c *Client) BatchLast(ctx context.Context, codes []string) (map[string]Quote, error) {
	pipe := c.rdb.Pipeline()
	cmds := make(map[string]*redis.MapStringStringCmd, len(codes))
	for _, code := range codes {
		cmds[code] = pipe.HGetAll(ctx, "md:last:"+code)
	}
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return nil, err
	}
	out := make(map[string]Quote, len(codes))
	for code, cmd := range cmds {
		h, _ := cmd.Result()
		out[code] = ParseSnapshot(code, h)
	}
	return out, nil
}

// MinuteBar is one realtime 1-minute OHLCV bar rolled up by the feed
// (md:candle:{code}:1m). Ts is a true UTC epoch at the minute boundary.
type MinuteBar struct {
	Ts   int64   `json:"ts"`
	Open float64 `json:"o"`
	High float64 `json:"h"`
	Low  float64 `json:"l"`
	Cls  float64 `json:"c"`
	Vol  float64 `json:"v"`
	// Session 은 이 봉이 속한 세션 코드다(미장: daytime|premarket|regular|after).
	// **ts 에서 도출할 수 없는 유일한 정보**라서 저장한다 — 현지 시각은 ts 로부터
	// 정확히 계산되지만, 조기폐장(추수감사절 다음날 13:00 ET 마감 등)은 시각만
	// 보고 알 수 없고 쓰기 시점의 피드만 안다. 세션 경계(04:00/09:30/16:00/20:00
	// ET)가 전부 분 단위라 1분봉 하나는 항상 한 세션에 온전히 속한다 — 라벨이
	// 모호해질 여지가 없다.
	//
	// 빈 문자열 = 세션 라벨을 싣기 전에 적재된 봉. 세션 필터는 그런 봉을 **버려야**
	// 한다(CLAUDE.md 12: 다른 세션 봉이 섞이면 안 된다). 섞느니 비는 게 맞다.
	Session string `json:"s,omitempty"`
	// N9: 수신 완전성과 마감 여부는 독립 축이다. forming+complete와
	// final+partial이 모두 가능하므로 하나의 boolean으로 접지 않는다.
	CaptureCoverage string `json:"capture_coverage"`
	Finality        string `json:"finality"`
	Source          string `json:"source"`
	// ObservedAt is optional because legacy feed rows predate observation
	// metadata. Readers preserve it when a revised writer supplies it and never
	// substitute request/restore time.
	ObservedAt *string `json:"observed_at,omitempty"`
	// N17 공개 식별자다. allocator token은 노출하지 않고 receipt 결합에 필요한
	// 봉 인스턴스와 생성 원인만 API 경계까지 보존한다.
	OwnerID  string `json:"owner_id,omitempty"`
	FlushSeq uint64 `json:"flush_seq,omitempty"`
	Origin   string `json:"origin,omitempty"`
}

// BatchCandles returns the realtime 1m bars for each code (md:candle:{code}:1m LIST,
// oldest→newest). The feed rolls these from live ticks; consumers merge them with the
// persistent candle store and aggregate to higher timeframes.
func (c *Client) BatchCandles(ctx context.Context, codes []string) (map[string][]MinuteBar, error) {
	pipe := c.rdb.Pipeline()
	cmds := make(map[string]*redis.StringSliceCmd, len(codes))
	for _, code := range codes {
		cmds[code] = pipe.LRange(ctx, "md:candle:"+code+":1m", 0, -1)
	}
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return nil, err
	}
	out := make(map[string][]MinuteBar, len(codes))
	for code, cmd := range cmds {
		rows, _ := cmd.Result()
		bars := make([]MinuteBar, 0, len(rows))
		for _, row := range rows {
			var bar MinuteBar
			if err := json.Unmarshal([]byte(row), &bar); err == nil && bar.Ts > 0 {
				bars = append(bars, bar)
			}
		}
		out[code] = bars
	}
	return out, nil
}

// BatchOrderbook returns the latest orderbook for each code (md:orderbook:{code}).
func (c *Client) BatchOrderbook(ctx context.Context, codes []string) (map[string]Orderbook, error) {
	pipe := c.rdb.Pipeline()
	cmds := make(map[string]*redis.MapStringStringCmd, len(codes))
	for _, code := range codes {
		cmds[code] = pipe.HGetAll(ctx, "md:orderbook:"+code)
	}
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return nil, err
	}
	out := make(map[string]Orderbook, len(codes))
	for code, cmd := range cmds {
		h, _ := cmd.Result()
		out[code] = ParseOrderbook(code, h)
	}
	return out, nil
}

// Session returns the current session state JSON (md:session) as a generic map.
func (c *Client) Session(ctx context.Context) (map[string]any, error) {
	raw, err := c.rdb.Get(ctx, "md:session").Result()
	if err == redis.Nil {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	return m, nil
}

// FeedStatus returns md:feed:status as a string map (health/observability).
func (c *Client) FeedStatus(ctx context.Context) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return c.rdb.HGetAll(ctx, "md:feed:status").Result()
}

// entrySafetySource is the only writer of md:vi* and md:market-status (KIS
// H0ST/NX/UNVIC0 and H0ST/NX/UNMKO0, ls-market-feed kis_entry_gate.go — U21).
// Rows without that source (e.g. left by the removed LS VI/JIF writers) are not
// facts and are skipped, so they can neither show a stale halt nor hide a KIS
// one. Rows of another business date (the hash has no TTL) are skipped too: a
// halt or VI of a previous day never survives into a new one.
const entrySafetySource = "kis"

func currentEntryRow(fields map[string]string, today string) bool {
	return fields["source"] == entrySafetySource && fields["business_date"] == today
}

// VI is a normalized 변동성완화장치(VI) snapshot for one symbol and axis
// (md:vi:active).
type VI struct {
	BusinessDate   string `json:"business_date,omitempty"`
	KisExchClsCode string `json:"kis_exch_cls_code,omitempty"`
	Code           string `json:"code"`
	Market         string `json:"market"`
	Axis           string `json:"axis"` // krx | nxt | unified (KIS TR axis)
	Active         bool   `json:"active"`
	Kind           string `json:"kind"`        // 정적 | 동적 | 정적&동적
	ViGubun        string `json:"vi_gubun"`    // raw 0/1/2/3
	TrgPrice       string `json:"trg_price"`   // VI발동가
	StaticRef      string `json:"static_ref"`  // 정적VI기준가
	DynamicRef     string `json:"dynamic_ref"` // 동적VI기준가
	Time           string `json:"time"`
	RecvTs         int64  `json:"recv_ts"`
}

func parseVI(code string, m map[string]string) VI {
	v := VI{
		BusinessDate:   m["business_date"],
		KisExchClsCode: m["kis_exch_cls_code"],
		Code:           code,
		Market:         m["market"],
		Axis:           m["axis"],
		Active:         strings.TrimSpace(m["active"]) == "true",
		Kind:           m["vi_kind"],
		ViGubun:        m["vi_gubun"],
		TrgPrice:       m["trg_price"],
		StaticRef:      m["static_ref"],
		DynamicRef:     m["dynamic_ref"],
		Time:           m["vi_time"],
		RecvTs:         atoiSafe(m["recv_ts"]),
	}
	return v
}

// ActiveVIs returns every currently-active VI of today's business date on every
// axis (md:vi:active hash: code or axis:code -> JSON carrying shcode and axis).
func (c *Client) ActiveVIs(ctx context.Context) ([]VI, error) {
	h, err := c.rdb.HGetAll(ctx, "md:vi:active").Result()
	if err != nil && err != redis.Nil {
		return nil, err
	}
	return activeVIs(h, TodayKST(time.Now())), nil
}

func activeVIs(h map[string]string, today string) []VI {
	out := make([]VI, 0, len(h))
	for field, payload := range h {
		var fields map[string]string
		if json.Unmarshal([]byte(payload), &fields) != nil || !currentEntryRow(fields, today) {
			continue
		}
		code := fields["shcode"]
		if code == "" {
			code = field
		}
		out = append(out, parseVI(code, fields))
	}
	return out
}

// MarketStatus is a normalized 장운영정보 entry per market (md:market-status hash:
// market -> JSON). Sidecar/Circuit are "on"/"off"/"" (not yet received). Jstatus
// is the raw KIS MKOP_CLS_CODE (ls-market-feed applyKISMarketCode).
type MarketStatus struct {
	BusinessDate  string `json:"business_date,omitempty"`
	Source        string `json:"source"`
	Axis          string `json:"axis"`
	TemporaryHalt string `json:"temporary_halt"`
	Market        string `json:"market"`
	Jstatus       string `json:"jstatus"`
	Sidecar       string `json:"sidecar"`
	Circuit       string `json:"circuit"`
	RecvTs        int64  `json:"recv_ts"`
}

// MarketStatuses returns today's latest 장운영정보 per axis and market
// (md:market-status hash: market or axis:market -> JSON carrying market and axis).
func (c *Client) MarketStatuses(ctx context.Context) ([]MarketStatus, error) {
	h, err := c.rdb.HGetAll(ctx, "md:market-status").Result()
	if err != nil && err != redis.Nil {
		return nil, err
	}
	today := TodayKST(time.Now())
	out := make([]MarketStatus, 0, len(h))
	for field, payload := range h {
		var f map[string]string
		if json.Unmarshal([]byte(payload), &f) != nil || !currentEntryRow(f, today) {
			continue
		}
		market := f["market"]
		if market == "" {
			market = field
		}
		out = append(out, parseMarketStatus(market, f))
	}
	return out, nil
}

func parseMarketStatus(market string, f map[string]string) MarketStatus {
	return MarketStatus{
		BusinessDate: f["business_date"],
		Market:       market,
		Source:       f["source"], Axis: f["axis"], TemporaryHalt: f["temporary_halt"],
		Jstatus: f["jstatus"],
		Sidecar: f["sidecar"],
		Circuit: f["circuit"],
		RecvTs:  atoiSafe(f["recv_ts"]),
	}
}

// TickStream subscribes to the per-symbol tick channels (md:tick:{code}) for the
// given codes and returns a channel of parsed Quotes plus a cleanup func. The feed
// publishes each tick to md:tick:{code} the moment it arrives, so this is the push
// path consumers use instead of polling md:last. The returned channel is closed when
// ctx is cancelled or cleanup is called.
func (c *Client) TickStream(ctx context.Context, codes []string) (<-chan Quote, func()) {
	out, stop, _ := c.SubscribeLegacyTicks(ctx, codes)
	return out, stop
}

func (c *Client) SubscribeLegacyTicks(ctx context.Context, codes []string) (<-chan Quote, func(), error) {
	return subscribeSnapshots(ctx, c, legacyTopics(codes, "md:tick:"), ParseSnapshot)
}

// MinuteBoundaryStream relays a wake-up from the existing candle boundary
// publisher. It carries no trading or coverage authority.
func (c *Client) MinuteBoundaryStream(ctx context.Context) (<-chan int64, func()) {
	sub := c.rdb.Subscribe(ctx, "md:wts:minute-boundary")
	out := make(chan int64)
	go func() {
		defer close(out)
		ch := sub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				end, err := strconv.ParseInt(msg.Payload, 10, 64)
				if err != nil || end <= 0 || end%60 != 0 {
					continue
				}
				select {
				case out <- end:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, func() { _ = sub.Close() }
}

// OrderbookStream subscribes to the per-symbol 호가 update channels (md:obtick:{code})
// for the given codes and returns a channel of parsed Orderbooks plus a cleanup func.
// The feed publishes each 호가 frame the moment it arrives, so this is the push path
// consumers use instead of polling md:orderbook — the 호가창 stays realtime without a
// poll loop. The returned channel is closed when ctx is cancelled or cleanup is called.
func (c *Client) OrderbookStream(ctx context.Context, codes []string) (<-chan Orderbook, func()) {
	out, stop, _ := c.SubscribeLegacyOrderbooks(ctx, codes)
	return out, stop
}

func (c *Client) SubscribeLegacyOrderbooks(ctx context.Context, codes []string) (<-chan Orderbook, func(), error) {
	return subscribeSnapshots(ctx, c, legacyTopics(codes, "md:obtick:"), ParseOrderbook)
}

// RealtimeBusStatus reads the marker and the current authority incarnation
// in one Redis transaction. A legacy HSET leaves the marker fields behind.
func (c *Client) RealtimeBusStatus(ctx context.Context) (map[string]string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	pipe := c.rdb.TxPipeline()
	status := pipe.HGetAll(ctx, "md:feed:status")
	incarnation := pipe.Get(ctx, "md:writer-authority:incarnation")
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return nil, "", err
	}
	return status.Val(), incarnation.Val(), nil
}

func BusContractV2Active(status map[string]string, incarnation string) bool {
	return status["bus_contract_version"] == "2" &&
		incarnation != "" && status["bus_contract_v2_incarnation"] == incarnation &&
		status["bus_contract_v2_observed_at_unix_ms"] != "" &&
		status["bus_contract_v2_observed_at_unix_ms"] == status["observed_at_unix_ms"]
}

func coordinateHashes[T any](ctx context.Context, c *Client, coords []RealtimeCoordinate,
	keyFor func(RealtimeCoordinate) (string, error), parse func(RealtimeCoordinate, map[string]string) T,
) (map[RealtimeCoordinate]T, error) {
	pipe := c.rdb.Pipeline()
	cmds := make(map[RealtimeCoordinate]*redis.MapStringStringCmd, len(coords))
	for _, coord := range coords {
		key, err := keyFor(coord)
		if err != nil {
			return nil, err
		}
		cmds[coord] = pipe.HGetAll(ctx, key)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	out := make(map[RealtimeCoordinate]T, len(cmds))
	for coord, cmd := range cmds {
		out[coord] = parse(coord, cmd.Val())
	}
	return out, nil
}

func coordinateQuote(coord RealtimeCoordinate, fields map[string]string) Quote {
	verified := fields["verified_axis"]
	if (verified != "" && verified != coord.FeedAxis) ||
		(coord.Market == "kr" && fields["feed_mode"] != coord.FeedAxis) {
		return Quote{Code: coord.Symbol}
	}
	return ParseSnapshot(coord.Symbol, fields)
}

func coordinateOrderbook(coord RealtimeCoordinate, fields map[string]string) Orderbook {
	book := ParseOrderbook(coord.Symbol, fields)
	if verified := fields["verified_axis"]; verified != "" && verified != coord.FeedAxis {
		return Orderbook{Code: coord.Symbol}
	}
	if coord.Market == "kr" && book.Present {
		if view, ok := book.AxisView(coord.FeedAxis); ok {
			// A coordinate series carries only its native book, even if a
			// historical unified hash additionally holds split quantities.
			view.Axes = []string{coord.FeedAxis}
			view.perAxis = map[string]axisBook{coord.FeedAxis: book.perAxis[coord.FeedAxis]}
			return view
		}
		return Orderbook{Code: coord.Symbol, Axis: coord.FeedAxis}
	}
	return book
}

func (c *Client) BatchQuotesByCoordinate(ctx context.Context, coords []RealtimeCoordinate) (map[RealtimeCoordinate]Quote, error) {
	return coordinateHashes(ctx, c, coords, RealtimeCoordinate.LastKey, coordinateQuote)
}

func (c *Client) BatchOrderbooksByCoordinate(ctx context.Context, coords []RealtimeCoordinate) (map[RealtimeCoordinate]Orderbook, error) {
	return coordinateHashes(ctx, c, coords, RealtimeCoordinate.OrderbookKey, coordinateOrderbook)
}

func (c *Client) BatchCandlesByCoordinate(ctx context.Context, coords []RealtimeCoordinate) (map[RealtimeCoordinate][]MinuteBar, error) {
	// Same bound as the existing candle batch policy and feed retention.
	out := make(map[RealtimeCoordinate][]MinuteBar, len(coords))
	for _, result := range c.BatchCandlesBounded(ctx, coords, 1560) {
		switch result.Status {
		case CandleBatchOK, CandleBatchEmpty:
			out[result.Coordinate] = result.Bars
		default:
			return nil, fmt.Errorf("realtime candles %s: %s", result.Code, result.Status)
		}
	}
	return out, nil
}

func legacyTopics(codes []string, prefix string) map[string]string {
	topics := make(map[string]string, len(codes))
	for _, code := range codes {
		topics[prefix+code] = code
	}
	return topics
}

func subscribeSnapshots[K, T any](ctx context.Context, c *Client, topics map[string]K,
	parse func(K, map[string]string) T,
) (<-chan T, func(), error) {
	if len(topics) == 0 {
		return nil, func() {}, nil
	}
	channels := make([]string, 0, len(topics))
	for topic := range topics {
		channels = append(channels, topic)
	}
	ctx, cancel := context.WithCancel(ctx)
	sub := c.rdb.Subscribe(ctx, channels...)
	stop := func() { cancel(); _ = sub.Close() }
	out := make(chan T)
	// Wait for every acknowledgement before allowing the caller to read a
	// snapshot. Reading synchronously also avoids the library channel's
	// timed message drop under backpressure.
	for range channels {
		reply, err := sub.ReceiveTimeout(ctx, 2*time.Second)
		ack, ok := reply.(*redis.Subscription)
		if err != nil || !ok || ack.Kind != "subscribe" {
			stop()
			close(out)
			if err == nil {
				err = fmt.Errorf("unexpected Redis SUBSCRIBE reply %T", reply)
			}
			return out, func() {}, err
		}
	}
	go func() {
		defer close(out)
		defer stop()
		for {
			msg, err := sub.ReceiveMessage(ctx)
			if err != nil {
				return
			}
			key, ok := topics[msg.Channel]
			var fields map[string]string
			if !ok || json.Unmarshal([]byte(msg.Payload), &fields) != nil {
				continue
			}
			select {
			case out <- parse(key, fields):
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, stop, nil
}

func coordinateTopics(coords []RealtimeCoordinate, keyFor func(RealtimeCoordinate) (string, error)) map[string]RealtimeCoordinate {
	topics := make(map[string]RealtimeCoordinate, len(coords))
	for _, coord := range coords {
		if key, err := keyFor(coord); err == nil {
			topics[key] = coord
		}
	}
	return topics
}

func (c *Client) TickStreamByCoordinates(ctx context.Context, coords []RealtimeCoordinate) (<-chan Quote, func(), error) {
	return subscribeSnapshots(ctx, c, coordinateTopics(coords, RealtimeCoordinate.TickChannel), coordinateQuote)
}

func (c *Client) OrderbookStreamByCoordinates(ctx context.Context, coords []RealtimeCoordinate) (<-chan Orderbook, func(), error) {
	return subscribeSnapshots(ctx, c, coordinateTopics(coords, RealtimeCoordinate.OrderbookTickChannel), coordinateOrderbook)
}
