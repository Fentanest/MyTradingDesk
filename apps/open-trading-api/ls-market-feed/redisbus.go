package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/redis/go-redis/v9"
)

// Redis contract for the realtime market-data bus (namespaced under md:):
// N16-A0 carries registration ownership only to the roller's in-memory sidecar.
// Pipeline success is counted separately: it cannot prove a candle Lua write,
// and adding ownership fields or diagnostic keys to Redis was rejected.
//   md:last:{shcode}     HASH       latest snapshot per symbol
//   md:tick:{shcode}     Pub/Sub    every normalized tick as JSON (per-symbol)
//   md:session           STRING     current session state JSON (also published)
//   md:feed:status       HASH       feed health
//   md:fill:{ls|kis}     Pub/Sub    account notice JSON (lossy; REST reconciles gaps)
//   md:fill:{ls|kis}:recent LIST    newest 1000 notices, oldest first
//   md:fill:status:{ls|kis} HASH    notice session liveness (TTL 20s)
//   md:vi:active         HASH       code (KRX) or {axis}:code -> JSON for currently-active VIs
//   md:vi:events:{date}  HASH       axis:code[:exchange] -> latest KIS WS receive time (TTL 24h)
//                                   (발동 set / 해제 del; JSON carries shcode·axis·business_date)
//   md:vi                Pub/Sub    every VI 발동/해제 event as JSON
//   md:market-status     HASH       market (KRX) or {axis}:market -> normalized 장운영정보 JSON
//                                   (carries market·axis·business_date)
//   md:market-status:raw STRING     latest raw KIS H0STMKO0 frame JSON
//   md:market-status     Pub/Sub    every 장운영정보(사이드카/서킷/임시정지) event as JSON
//   (md:vi*·md:market-status* 의 유일한 기록자는 한투 H0ST/NX/UNVIC0·H0ST/NX/UNMKO0 — kis_entry_gate.go)
//   md:subscription:status:{tr_cd}:{symbol}        STRING     마지막 해외 체결 구독 ACK/reject JSON (TTL 7d)
//   md:subscription:status                         Pub/Sub    해외 체결 구독 ACK/reject 진단 이벤트
//   md:candle:{shcode}:1m                          LIST       완료+형성 중 서버 권위 1분봉(finality/capture_coverage 독립)
// Consumers (api-gateway, watch-bot, markets UI) read these. Changing them affects
// all consumers.

func lastKey(shcode string) string      { return "md:last:" + shcode }
func tickChannel(shcode string) string  { return "md:tick:" + shcode }
func orderbookKey(shcode string) string { return "md:orderbook:" + shcode }
func obChannel(shcode string) string    { return "md:obtick:" + shcode }

// axisField keeps the KRX field names consumers already read and gives the
// NXT/통합 axes their own field, so one axis never releases another's VI or halt.
func axisField(axis, name string) string {
	if axis == "" || axis == "krx" {
		return name
	}
	return axis + ":" + name
}

func subscriptionStatusKey(trCd, symbol string) string {
	return "md:subscription:status:" + trCd + ":" + symbol
}

const (
	viActiveKey       = "md:vi:active"
	viChannel         = "md:vi"
	marketStatusKey   = "md:market-status"
	marketStatusRaw   = "md:market-status:raw"
	marketStatusTopic = "md:market-status"
	// md:last / md:orderbook 보관 기간. 종전에는 이름 없는 `time.Hour` 리터럴이라
	// **마지막 체결 +1시간**이면 스냅샷이 사라졌고, 그 뒤 데스크가 켜져 있으면
	// 게이트웨이가 종목마다 KIS(FHKST01010100/FHKST01010200)로 폴백해 장 마감 후
	// 저녁 내내 분당 수십 콜을 태웠다(handlers/market.go:39 주석이 그 동작을
	// "LS 버스가 비는 구간"으로 이미 인지하고 있었다). 캔들·수급과 같은 26h 로
	// 맞춰 마감 후에도 당일 마지막 스냅샷을 그대로 읽는다.
	//
	// **TTL 은 거래일 경계가 아니다.** 26h 로 늘리면 다음 거래일 개장 시점에 전일
	// 스냅샷이 살아 있으므로 페이로드 `date`(KST YYYYMMDD) + 게이트웨이 당일
	// 필터가 경계를 담당한다.
	snapshotKeyTTL = 26 * time.Hour

	// md:session/md:feed:status are liveness signals, not durable market facts.
	// Their TTLs deliberately cover several normal publish intervals while making
	// a dead feed disappear quickly enough that order routing cannot reuse a stale
	// session after a process or network failure.
	sessionPublishInterval = 10 * time.Second
	statusPublishInterval  = 5 * time.Second
	sessionStateTTL        = 3 * sessionPublishInterval
	feedStatusTTL          = 4 * statusPublishInterval
	// ACK는 소켓 등록 때만 오므로 다음 미장 자동 observer가 feed 기동보다 늦어도
	// 읽을 수 있어야 한다. 7일은 주말을 넘기되 영구 stale key는 만들지 않는 경계다.
	subscriptionStatusTTL   = 7 * 24 * time.Hour
	subscriptionStatusTopic = "md:subscription:status"
)

// tradeFieldAliases maps the normalized field -> LS body field name candidates
// (xingAPI heritage; validated against live S3_/US3 frames 2026-06-11).
var tradeFieldAliases = []struct {
	out     string
	aliases []string
}{
	{"price", []string{"price", "cur", "현재가"}},
	{"sign", []string{"sign"}},
	{"change", []string{"change", "diff"}},
	{"change_pct", []string{"drate", "rate", "등락율"}},
	{"trade_volume", []string{"cvolume", "trdq", "체결량"}},
	{"acc_volume", []string{"volume", "totq", "누적거래량"}},
	// 누적거래대금. 별칭이 `tamt` 하나뿐이라 **한 번도 매치된 적이 없다** —
	// `tamt` 는 주문/약정 계열 TR 의 합계약정금액이고, 체결 TR(US3/S3_/K3_/NS3)의
	// 누적거래대문 필드명은 `value` 다(ls-sec-openapi-tr-field-spec-ko.md
	// US3 20707 / S3_ 19207 / K3_ 18739 / NS3 20148). 실측으로도 md:last 20종목
	// 전수에서 turnover 만 비어 있었다(같은 프레임의 volume/open/high 는 매치).
	// **해외(GSC)의 `amount`(누적거래대금)는 일부러 별칭에 넣지 않았다.** 아래
	// normalizeTurnoverUnit 이 이 필드를 백만원 → 원으로 1e6 배 스케일하는데, 그
	// 단위는 국장 `value` 에 대해서만 실측으로 확정한 것이다. GSC 스펙에는 `amount`
	// 단위 표기가 없어 그대로 별칭에 넣으면 (a) USD 원값을 1e6 배 부풀리거나
	// (b) 단위 미상 값을 원인 척 내보내게 된다. 둘 다 없느니만 못하다 —
	// 실측으로 단위를 확정한 뒤에 별칭 + 시장별 스케일 분기를 함께 넣어야 한다.
	{"turnover", []string{"value", "tamt"}},
	{"open", []string{"open"}},
	// 시가의 의미를 소비자가 "첫 관측가"로 다시 만들지 않게 LS 프레임의
	// 종목별 기준 시각을 함께 싣는다. 통합 US3에서 open/open_time은 통합체결
	// 시가와 그 시각이고, feed_mode가 그 축을 자기서술한다.
	{"open_time", []string{"opentime"}},
	{"high", []string{"high"}},
	{"low", []string{"low"}},
	// US3의 exchname은 이 체결을 낸 KRX/NXT일 뿐 시가가 어느 거래소에서
	// 만들어졌다는 뜻이 아니다. 그래서 이름부터 last_trade_venue로 제한한다.
	{"last_trade_venue", []string{"exchname"}},
	// 체결시각. 해외(GSC)는 현지 trdtm 이 한국 kortm 보다 앞이라 **현지 벽시계가
	// 이긴다** — 미장 화면이 ET 로 표시돼야 하기 때문이다. 이 필드가 어느 존인지는
	// 같은 스냅샷의 `tz` 가 자기서술한다. 국장은 chetime(KST) 하나뿐이라 무관.
	{"trade_time", []string{"chetime", "time", "trdtm", "kortm"}},
	// 체결강도(LS 체결 실시간 프레임 S3_/K3_/NS3/US3의 chdegree). LS 일원화로
	// KIS inquire-ccnl 폴링을 대체한다. 프레임에 없으면 pickField가 skip(무해).
	{"strength", []string{"chdegree", "cpower"}},
}

func toStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return ""
	default:
		return fmt.Sprint(x)
	}
}

// firstStr 은 별칭 중 처음으로 실린 값을 돌려주고, 하나도 없으면 빈 문자열이다.
// (pickField 와 달리 "있음/없음"을 구분하지 않는 자리 — 종전 toStr(body[x]) 를
// 별칭 목록으로 넓힌 것뿐이라 기존 필드가 1순위면 동작이 그대로다.)
func firstStr(body map[string]any, aliases ...string) string {
	v, _ := pickField(body, aliases)
	return v
}

func pickField(body map[string]any, aliases []string) (string, bool) {
	for _, n := range aliases {
		if v, ok := body[n]; ok {
			s := toStr(v)
			if s != "" {
				return s, true
			}
		}
	}
	return "", false
}

// putField 는 프레임에 그 필드가 실제로 실려 있을 때만 스냅샷에 넣는다.
// 없는 값을 빈 문자열로 지어내지 않는다 — 소비자가 "없음"과 "빈 값"을 구분해야 한다.
func putField(snap map[string]string, out string, body map[string]any, aliases ...string) {
	if v, ok := pickField(body, aliases); ok {
		snap[out] = v
	}
}

// tradeDate 는 스냅샷의 `date` 를 만든다.
//
// **버스 규약: `date`/`trade_time` 은 항상 그 시장의 현지 벽시계이고, `tz` 가 그 존을
// 자기서술한다.** 국장은 현지=KST 라 한 글자도 안 바뀌고, 미장만 의미가 교정된다.
//
// 종전에는 미장 틱에도 `date = kstTradeDate(time.Now())`(KST)를 박아 놓고
// `trade_time` 에는 trdtm(ET)을 실었다. 이 둘을 붙이면 실제로 존재하지 않는 순간이
// 만들어진다 — 실측 `date=20260808` + `trade_time=175952` 는 진짜 체결(2026-08-07
// 17:59:52 EDT)보다 하루 앞선다. 프론트 toKstTimestamp 가 KIS 쪽에서 저지르는 것과
// **정확히 같은 오류를 버스 페이로드가 이미 품고 있었다.**
//
// 소비자(api-gateway-go marketdata.snapshotFromTradingDay)는 tz 가 미장이면
// date+trade_time 을 ussession.FromLocal 에 넣어 **거래일**끼리 비교한다. 그래서 이
// 필드가 ET 여야 ET 월요일 23:50 체결과 화요일 01:30 조회가 같은 주간거래로 통과한다.
//
// 절대 시각이 필요한 소비자는 kor_date+kor_time(KST, DST 없음) 쌍을 쓴다.
func tradeDate(body map[string]any, overseas bool) string {
	if overseas {
		// 현지 체결일자. 없으면 **지어내지 않는다** — 빈 date 를 받은 게이트웨이는
		// recv_ts 신선도로 폴백하지만, KST 날짜를 ET 인 척 실으면 거래일 판정이
		// 조용히 하루 어긋난다.
		v, _ := pickField(body, []string{"ovsdate"})
		return v
	}
	// 국장: 프레임의 chetime 은 "HHMMSS" 라 날짜가 없어 수신 시각(KST)에서 파생한다.
	// 이것 없이는 소비층이 전일 스냅샷을 오늘 실시간과 구분할 수 없다.
	return kstTradeDate(time.Now())
}

// normalizeTrade turns an LS trade(체결) frame body into the bus snapshot fields.
//
// 세션은 **호출부가 만들어 넘긴다**(sessionStamp). 종전에는 국장 전역 라벨 문자열
// 하나를 받아 미장 틱에도 그대로 박았다 — 실측 md:last:AAPL 의 session="휴장" 이
// 그 결과다(KRX 기준 라벨 + KST now 날짜 + ET 체결시각이 한 해시에 섞여 있었다).
func normalizeTrade(shcode, market string, body map[string]any, sess sessionStamp, feedMode string) map[string]string {
	overseas := isOverseasMarket(market)
	snap := map[string]string{
		"shcode":    shcode,
		"market":    market,
		"feed_mode": feedMode,
		"kind":      "trade",
		"session":   sess.Label,
		// 기계 판정용 세션 코드. 국장·미장 공통 필드다 — 시장별로 필드 집합이 갈리면
		// 소비자가 `if market.startsWith("us")` 를 뿌리게 되고, 그게 지금 데스크가
		// 겪는 병이다.
		"session_code": sess.Code,
		// 이 스냅샷의 **현지 거래소 시간대**. date/trade_time 이 이 존의 벽시계이고,
		// kor_date/kor_time 은 (실릴 때) 언제나 KST 다. 이게 없으면 소비자가 시장
		// 접두사로 존을 추측하게 되고, 그게 KST 날짜 + ET 시각을 붙여 하루가
		// 어긋나던 오염의 원인이었다.
		"tz":      sess.TZ,
		"date":    tradeDate(body, overseas),
		"recv_ts": strconv.FormatInt(time.Now().UnixMilli(), 10),
	}
	for _, f := range tradeFieldAliases {
		if v, ok := pickField(body, f.aliases); ok {
			snap[f.out] = v
		}
	}
	if date, present := body["BSOP_DATE"]; present && !overseas {
		snap["business_date"] = toStr(date)
		snap["date"] = toStr(date)
		snap["market_cls_code"] = toStr(body["MARKET_CLS_CODE"])
	}
	if overseas {
		// LS 해외 체결(GSC)은 현지 쌍(ovsdate/trdtm → date/trade_time)과 한국 쌍을
		// **함께** 준다. 한국 쌍은 KST 라 서머타임이 없어 절대 시각 환산이 무조건
		// 정확하므로, 시각 계산이 필요한 소비자(봉 버킷 등)가 이쪽을 쓴다.
		// 국장은 date/trade_time 과 같은 값이라 중복이므로 싣지 않는다.
		putField(snap, "kor_date", body, "kordate")
		putField(snap, "kor_time", body, "kortm")
	}
	normalizeChangeSign(snap)
	normalizeTurnoverUnit(snap)
	return snap
}

// normalizeTurnoverUnit 은 누적거래대금을 **백만원 → 원** 으로 되돌린다.
//
// LS 실시간 체결 TR 스펙에는 `value` 의 단위 표기가 없지만(Number/String 12),
// 같은 문서의 조회형 t1302 는 `value | 누적거래대금(단위:백만)` 이라고 밝힌다.
// 2026-08-04 09:35 장중 실측으로 확정했다 — `value` 를 `price × acc_volume`(원)과
// 대조하면 정확히 1e6 배 차이다:
//
//	042660  84,900 × 573,503     =    48,690 백만 ↔ value 48,759  (비율 1.001)
//	035420 227,500 × 2,489,947   =   566,470 백만 ↔ value 555,929 (비율 0.981)
//	005930 232,500 × 13,143,057  = 3,056,000 백만 ↔ value 3,169,667(비율 1.037)
//
// 오차는 VWAP 과 현재가의 차이라 방향·크기 모두 설명된다(당일 하락 종목은 >1).
// 버스의 다른 금액 필드가 전부 원이므로 여기서 맞춰 둔다 — 소비층
// (marketdata/client.go, fmtKrwCompact) 은 전부 원을 전제한다.
func normalizeTurnoverUnit(snap map[string]string) {
	raw, ok := snap["turnover"]
	if !ok {
		return
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || v <= 0 {
		// 파싱 실패는 지어내지 않고 필드를 지운다 — 잘못된 단위로 남기느니 없는 게 낫다.
		delete(snap, "turnover")
		return
	}
	snap["turnover"] = strconv.FormatInt(int64(v*1e6), 10)
}

func normalizeChangeSign(snap map[string]string) {
	changeText, ok := snap["change"]
	if !ok {
		return
	}
	change := toFloat(changeText)
	changePct := toFloat(snap["change_pct"])
	if changePct < 0 && change > 0 {
		snap["change"] = strconv.FormatFloat(-change, 'f', -1, 64)
	}
	if changePct > 0 && change < 0 {
		snap["change"] = strconv.FormatFloat(-change, 'f', -1, 64)
	}
}

func snapshotJSON(snap map[string]string) string {
	b, _ := json.Marshal(snap)
	return string(b)
}

func toInt(v any) int64 {
	s := toStr(v)
	if s == "" {
		return 0
	}
	// LS quantities/prices are integer strings; tolerate stray decimals.
	if i := indexByte(s, '.'); i >= 0 {
		s = s[:i]
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func toFloat(v any) float64 {
	s := strings.TrimSpace(toStr(v))
	if s == "" {
		return 0
	}
	n, _ := strconv.ParseFloat(s, 64)
	return n
}

func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}

// firstInt returns the first present/non-empty field among names, as int.
func firstInt(body map[string]any, names ...string) int64 {
	for _, n := range names {
		if v, ok := body[n]; ok && toStr(v) != "" {
			return toInt(v)
		}
	}
	return 0
}

func jsonInts(xs []int64) string {
	b, _ := json.Marshal(xs)
	return string(b)
}

func jsonFloats(xs []float64) string {
	b, _ := json.Marshal(xs)
	return string(b)
}

// hasAnyField: 프레임에 그 접두사 계열이 실제로 실려 있는지(빈 문자열은 없는 걸로).
// "값이 전부 0" 과 "필드 자체가 없음" 을 구분하려고 쓴다 — 전자는 그 축 잔량이 진짜
// 0(마감), 후자는 그 축을 이 프레임으로는 알 수 없음(단일거래소 피드)이다.
func hasAnyField(body map[string]any, prefix string) bool {
	for i := 1; i <= 10; i++ {
		si := strconv.Itoa(i)
		if v, ok := body[prefix+"offerrem"+si]; ok && toStr(v) != "" {
			return true
		}
		if v, ok := body[prefix+"bidrem"+si]; ok && toStr(v) != "" {
			return true
		}
	}
	return false
}

// axisInt: 축 접두사 필드가 있으면 그 값, 없으면 접두사 없는 필드.
// 단별 폴백인 이유: 접두사 계열이 **일부 단만** 실려 오는 프레임(해외 호가처럼 잔량은
// 평필드인데 unt_ 키가 몇 개 섞여 오는 경우)에서 그 축 전체를 0으로 만들지 않기 위해서다.
// 진짜 UH1 프레임에는 평필드 자체가 없으므로 이 폴백이 발동하지 않는다 —
// KRX 마감으로 `krx_offerrem1="0"` 인 것은 **존재하는 0**이라 폴백 대상이 아니다.
func axisInt(body map[string]any, prefix, name string) int64 {
	if prefix != "" {
		if v, ok := body[prefix+name]; ok && toStr(v) != "" {
			return toInt(v)
		}
	}
	return toInt(body[name])
}

// axisLevels: 한 축(prefix "krx_"/"nxt_"/"unt_"/"")의 10단 잔량과 총잔량.
func axisLevels(body map[string]any, prefix string) (ask, bid []int64, totAsk, totBid int64) {
	ask = make([]int64, 0, 10)
	bid = make([]int64, 0, 10)
	for i := 1; i <= 10; i++ {
		si := strconv.Itoa(i)
		ask = append(ask, axisInt(body, prefix, "offerrem"+si))
		bid = append(bid, axisInt(body, prefix, "bidrem"+si))
	}
	return ask, bid, axisInt(body, prefix, "totofferrem"), axisInt(body, prefix, "totbidrem")
}

// normalizeQuote turns an LS 호가 frame (통합 UH1 / KRX H1_·HA_ / NXT NH1) into an
// orderbook snapshot.
//
// **통합(UH1) 프레임은 가격 사다리 하나 위에 잔량 3계열을 함께 싣는다** —
// `offerho1..10`/`bidho1..10` 은 공용이고 잔량만 `krx_*` / `nxt_*` / `unt_*` 로
// 갈린다(LS 공식 resExample 에서 10단 전부 `unt_ = krx_ + nxt_` 성립). 예전에는
// `unt_` 만 골라 저장하고 krx_/nxt_ 분해를 버렸기 때문에, 게이트웨이가 J/NX 탭에도
// 통합 책을 줄 수밖에 없었다(CLAUDE.md 12 위반).
//
// 이제 세 축을 전부 보존한다 — **구독도 호출도 늘지 않는다**(이미 한 프레임에 다
// 들어 있다). 소비자가 요청 축을 골라 쓰고, 그 축이 프레임에 없으면(단일거래소 피드)
// `axes` 목록에서 빠지므로 "이 세션 데이터 없음"을 정직하게 판정할 수 있다.
//
// 기본 필드(`ask_prices`/`ask_volumes`/…)는 기존 소비자 호환을 위해 남기고 그 내용은
// `axis` 필드가 자기서술한다.
func normalizeQuote(shcode, market string, body map[string]any, feedMode string) map[string]string {
	return normalizeQuoteAt(shcode, market, body, feedMode, time.Now())
}

func normalizeQuoteAt(shcode, market string, body map[string]any, feedMode string, recvAt time.Time) map[string]string {
	askP := make([]float64, 0, 10)
	bidP := make([]float64, 0, 10)
	for i := 1; i <= 10; i++ {
		si := strconv.Itoa(i)
		askP = append(askP, toFloat(body["offerho"+si]))
		bidP = append(bidP, toFloat(body["bidho"+si]))
	}

	overseas := isOverseasMarket(market)
	// 호가시각. 국장은 hotime, 해외(GSH)는 loctime(현지호가시간)이다 — 종전에는
	// hotime 만 읽어서 **해외 호가 시각이 전량 유실**됐다(실측 md:orderbook:AAPL
	// 의 hotime 이 빈 문자열). hotime 이 1순위라 국장 동작은 불변이다.
	//
	// 아래 date 는 이 값과 **같은 근거**에서 나와야 한다(한 스냅샷의 날짜와 시각이
	// 다른 시계에서 오면 경계에서 존재하지 않는 순간이 만들어진다). 그래서 변수로
	// 뽑아 date 파생에 그대로 넘긴다.
	hotime := firstStr(body, "hotime", "loctime")
	snap := map[string]string{
		"shcode":     shcode,
		"market":     market,
		"feed_mode":  feedMode,
		"kind":       "orderbook",
		"ask_prices": jsonFloats(askP),
		"bid_prices": jsonFloats(bidP),
		"hotime":     hotime,
		// 거래일 — 호가 프레임에는 날짜 필드가 **아예 없다**. 국장 hotime 도, 해외
		// loctime/kortime 도 "HHMMSS" 뿐이라 프레임에서 만들 수 없다.
		//
		// 국장은 수신 시각의 KST 거래일로 파생한다. 적용 범위는 **호가 스냅샷
		// 한정**이고, 국장 호가는 KST 08:00~20:00 에만 흐르므로 프레임이 KST
		// 자정을 걸치지 않는다 — 수신 시각과 프레임 시각이 같은 달력일이라 기준
		// 혼용이 성립할 여지가 없다(CLAUDE.md 13 의 fallback 근거·적용 범위 명시).
		//
		// 미장은 그 전제가 깨진다(주간거래가 ET 자정을 넘어 이어진다). 아래에서
		// **프레임 시각 기준**으로 다시 파생한다.
		"date":    kstTradeDate(recvAt),
		"recv_ts": strconv.FormatInt(recvAt.UnixMilli(), 10),
		"tz":      "Asia/Seoul",
	}
	if overseas {
		snap["tz"] = tzNewYork
		// 미장 date 는 hotime(= 프레임의 loctime)과 짝을 맞춰 파생한다. 수신 시각의
		// ET 달력일을 그대로 쓰면 ET 자정을 걸친 지연 프레임에서 "date=익일 +
		// hotime=23:59" 라는 존재하지 않는 순간이 만들어지고, 게이트웨이가 그걸
		// 다음 거래일로 읽어 당일 호가를 present:false 로 비운다.
		//
		// 파생이 불가능하면(시각을 못 읽거나 ET 존 로드 실패) 날짜를 지어내지 않고
		// 지운다 — 게이트웨이는 date 가 비면 recv_ts 신선도로 폴백한다.
		if d := usLocalDateForFrameTime(recvAt, hotime); d != "" {
			snap["date"] = d
		} else {
			delete(snap, "date")
		}
		putField(snap, "kor_time", body, "kortime")
		// GSH carries a local clock, not a date. Use the same derived date
		// and calendar projection as the quote timestamp, never the KR axis.
		if session, ok := usSessionFromLocal(snap["date"], hotime); ok {
			snap["session_code"] = session.Code
			snap["session"] = session.Label
		}
	}

	// 축별 잔량 — 프레임에 실제로 실린 계열만 쓴다.
	axes := make([]string, 0, 3)
	for _, ax := range []struct{ name, prefix string }{
		{"krx", "krx_"}, {"nxt", "nxt_"}, {"unified", "unt_"},
	} {
		if !hasAnyField(body, ax.prefix) {
			continue
		}
		ask, bid, totAsk, totBid := axisLevels(body, ax.prefix)
		snap[ax.name+"_ask_volumes"] = jsonInts(ask)
		snap[ax.name+"_bid_volumes"] = jsonInts(bid)
		snap[ax.name+"_total_ask_volume"] = strconv.FormatInt(totAsk, 10)
		snap[ax.name+"_total_bid_volume"] = strconv.FormatInt(totBid, 10)
		axes = append(axes, ax.name)
	}
	snap["axes"] = strings.Join(axes, ",")

	// 기본(레거시) 필드 = 통합 우선, 없으면 프레임이 실제로 준 축.
	baseAxis := ""
	switch {
	case snap["unified_ask_volumes"] != "":
		baseAxis = "unified"
	case snap["krx_ask_volumes"] != "":
		baseAxis = "krx"
	case snap["nxt_ask_volumes"] != "":
		baseAxis = "nxt"
	}
	if baseAxis != "" {
		snap["ask_volumes"] = snap[baseAxis+"_ask_volumes"]
		snap["bid_volumes"] = snap[baseAxis+"_bid_volumes"]
		snap["total_ask_volume"] = snap[baseAxis+"_total_ask_volume"]
		snap["total_bid_volume"] = snap[baseAxis+"_total_bid_volume"]
	} else {
		// 접두사 없는 단일거래소 프레임(H1_/HA_/NH1 계열).
		ask, bid, totAsk, totBid := axisLevels(body, "")
		snap["ask_volumes"] = jsonInts(ask)
		snap["bid_volumes"] = jsonInts(bid)
		snap["total_ask_volume"] = strconv.FormatInt(totAsk, 10)
		snap["total_bid_volume"] = strconv.FormatInt(totBid, 10)
		// 이 경우 프레임의 축은 피드 모드가 결정한다.
		baseAxis = feedModeAxis(feedMode)
		if baseAxis != "" {
			snap["axes"] = baseAxis
			snap[baseAxis+"_ask_volumes"] = snap["ask_volumes"]
			snap[baseAxis+"_bid_volumes"] = snap["bid_volumes"]
			snap[baseAxis+"_total_ask_volume"] = snap["total_ask_volume"]
			snap[baseAxis+"_total_bid_volume"] = snap["total_bid_volume"]
		}
	}
	snap["axis"] = baseAxis

	// 축별 동시호가 구분 — UH1 은 krx/nxt 를 따로 준다(단일가 표기에 필요).
	if v := toStr(body["krx_donsigubun"]); v != "" {
		snap["krx_donsigubun"] = v
	}
	if v := toStr(body["nxt_donsigubun"]); v != "" {
		snap["nxt_donsigubun"] = v
	}
	return snap
}

// feedModeAxis maps LS_FEED_MARKET_MODE 를 축 이름으로.
func feedModeAxis(feedMode string) string {
	switch strings.ToLower(strings.TrimSpace(feedMode)) {
	case "krx":
		return "krx"
	case "nxt":
		return "nxt"
	case "unified":
		return "unified"
	default:
		return ""
	}
}

// RedisBus publishes ticks/session/status to Redis.
type RedisBus struct {
	defaultRealtime realtimeDefault
	factsPublishMu  sync.Mutex
	rdb             *redis.Client
	roller          *MinuteRoller
	observations    *observationStore
	lastKnown       *LastKnownWriter
	lastKnownError  string
	authority       *WriterAuthority
}

func (b *RedisBus) AttachWriterAuthority(authority *WriterAuthority) {
	if b == nil {
		return
	}
	b.authority = authority
	if b.roller != nil {
		b.roller.authority = authority
	}
}

// NewRedisBus connects to Redis from a redis:// URL.
func NewRedisBus(url string) (*RedisBus, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	rdb := redis.NewClient(opt)
	observations := newObservationStore()
	return &RedisBus{
		rdb:          rdb,
		roller:       newMinuteRollerWithObservations(rdb, observations),
		observations: observations,
	}, nil
}

// PublishTick writes the latest snapshot and fans the tick out to the per-symbol
// and market channels in one pipeline.
// CandleDrops reports how many ticks/bars the 1m rollup threw away (future-ts
// guard). 경고 로그는 키별 분당 1회로 눌려 있어 개수를 셀 수 없다 — 부하 시험은
// 이 값이 0 인지로 봉 무결성을 판정한다.
func (b *RedisBus) CandleDrops() int64 {
	if b == nil || b.roller == nil {
		return 0
	}
	return b.roller.drops.Load()
}

func (b *RedisBus) MarkCandleCaptureStart(ctx context.Context, shcode string, startedAt time.Time) {
	if b != nil && b.roller != nil {
		b.roller.MarkCaptureStart(ctx, shcode, startedAt)
	}
}

func (b *RedisBus) MarkCandleCaptureGap(ctx context.Context, shcode string, gapAt time.Time) {
	if b != nil && b.roller != nil {
		b.roller.MarkCaptureGap(ctx, shcode, gapAt)
	}
}

func (b *RedisBus) MarkCandleCaptureStartAuthorized(ctx context.Context, shcode string, startedAt time.Time, receipt WriterReceipt) {
	if b != nil && b.roller != nil {
		b.roller.MarkCaptureStartAuthorized(ctx, shcode, startedAt, receipt)
	}
}

func (b *RedisBus) MarkCandleCaptureGapAuthorized(ctx context.Context, shcode string, gapAt time.Time, receipt WriterReceipt) {
	if b != nil && b.roller != nil {
		b.roller.MarkCaptureGapAuthorized(ctx, shcode, gapAt, receipt)
	}
}

func (b *RedisBus) PublishTick(ctx context.Context, snap map[string]string) error {
	return b.publishTickObserved(ctx, snap, observationRef{})
}

// publishTickObserved preserves the registration identity that accepted this
// frame until its in-memory minute bar is flushed. The public wrapper above
// keeps existing callers and fixtures on the byte-for-byte legacy path.
// providerClearedFields names md:last fields the other provider may have left.
// The snapshot hash is merged (HSET), so a symbol moved between LS and KIS
// (F1 B) would otherwise keep the old provider's fields: an LS tick after KIS
// must drop source=kis, and a KIS tick must drop LS-only fields it never sets
// (turnover's KIS unit is unmeasured; KIS has no last trade venue).
func providerClearedFields(snap map[string]string) []string {
	if snap["source"] == providerKIS {
		return []string{"turnover", "last_trade_venue"}
	}
	return []string{"source", "business_date", "market_cls_code"}
}

func (b *RedisBus) publishTickObserved(ctx context.Context, snap map[string]string, owner observationRef) error {
	if b.authority != nil {
		return errWriterAuthorityUnavailable
	}
	shcode := snap["shcode"]
	payload := snapshotJSON(snap)
	key := lastKey(shcode)
	pipe := b.rdb.Pipeline()
	fields := make(map[string]any, len(snap))
	for k, v := range snap {
		fields[k] = v
	}
	pipe.HSet(ctx, key, fields)
	if clears := providerClearedFields(snap); len(clears) > 0 {
		pipe.HDel(ctx, key, clears...)
	}
	pipe.Expire(ctx, key, snapshotKeyTTL)
	pipe.Publish(ctx, tickChannel(shcode), payload)
	_, err := pipe.Exec(ctx)
	if b.lastKnown != nil {
		if persistErr := b.lastKnown.Observe(snap); persistErr != nil {
			b.lastKnown.reportAdmissionError()
		}
	}
	if b.observations != nil {
		b.observations.MarkPipeline(err == nil)
	}
	// Fold the tick into the realtime 1m bar rollup (md:candle:{code}:1m). Best-effort
	// and off the critical path — a rollup error never fails tick publishing.
	if b.roller != nil {
		// 봉의 분 버킷은 **프레임 시각**으로 끊는다. 해외 체결은 kor_date+kor_time
		// (한국 날짜·시각)이 실려 오므로 KST 고정 오프셋으로 정확히 절대 시각이
		// 나온다(서머타임 없음 → tzdata 불필요). 국장 프레임에는 날짜가 없어
		// 실패하고 종전대로 수신 시각을 쓴다 — **국장 동작 불변**.
		tickAt, ok := frameInstantKST(snap["kor_date"], snap["kor_time"])
		if !ok {
			tickAt = time.Now()
		}
		observedAt := snapshotObservedAt(snap)
		b.roller.observeWithOwnerAt(ctx, shcode, atofFeed(snap["price"]), atofFeed(snap["trade_volume"]), tickAt, observedAt, snap["session_code"], owner)
	}
	return err
}

// Both channels use the same incarnation and coordinate-owner checks.
const authorizedSnapshotLua = `
local rootType = redis.call('TYPE', KEYS[1]).ok
local activeType = redis.call('TYPE', KEYS[2]).ok
local incarnationType = redis.call('TYPE', KEYS[5]).ok
if rootType ~= 'string' then return {'authority_unavailable', rootType} end
if activeType ~= 'none' and activeType ~= 'hash' then return {'authority_unavailable', activeType} end
if incarnationType ~= 'string' then return {'authority_unavailable', incarnationType} end
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return {'rejected_retired', 'epoch'} end
if redis.call('GET', KEYS[5]) ~= ARGV[7] then return {'rejected_retired', 'incarnation'} end
if redis.call('HGET', KEYS[2], ARGV[2]) ~= ARGV[3] then return {'rejected_retired', 'token'} end
local fieldCount = tonumber(ARGV[6])
local fields = {}
for i = 1, fieldCount * 2 do fields[i] = ARGV[8 + i] end
local clearAt = 9 + fieldCount * 2
local clearCount = tonumber(ARGV[clearAt]) or 0
local clears = {}
for i = 1, clearCount do clears[i] = ARGV[clearAt + i] end
local function validate(key)
  local kind = redis.call('TYPE', key).ok
  return ARGV[8] == 'orderbook' or kind == 'none' or kind == 'hash'
end
if not validate(KEYS[3]) or (KEYS[6] and not validate(KEYS[6])) then
  return {'authority_unavailable', 'snapshot_type'}
end
local function commit(key, topic)
  if ARGV[8] == 'orderbook' then redis.call('DEL', key) end
  redis.call('HSET', key, unpack(fields))
  if clearCount > 0 then redis.call('HDEL', key, unpack(clears)) end
  redis.call('EXPIRE', key, tonumber(ARGV[4]))
  redis.call('PUBLISH', topic, ARGV[5])
end
commit(KEYS[3], KEYS[4])
if KEYS[6] then commit(KEYS[6], KEYS[7]) end
return {'accepted', ARGV[3]}
`

var authorizedTickCommitScript = redis.NewScript(authorizedSnapshotLua)
var authorizedOrderbookCommitScript = authorizedTickCommitScript

// publishTickAuthorized is the sole production trade ingress. Active-token
// validation, latest-snapshot mutation and the per-symbol fan-out happen in one Redis
// script. A transport error is commit_unknown and is never replayed.
func (b *RedisBus) publishTickAuthorized(ctx context.Context, snap map[string]string, owner observationRef, receipt WriterReceipt, observe ...func() observationRef) (WriterCommitOutcome, error) {
	return b.publishSnapshotAuthorized(ctx, snap, owner, receipt, "trade", observe...)
}

func (b *RedisBus) publishOrderbookAuthorized(ctx context.Context, snap map[string]string, receipt WriterReceipt, observe ...func() observationRef) (WriterCommitOutcome, error) {
	return b.publishSnapshotAuthorized(ctx, snap, observationRef{}, receipt, "orderbook", observe...)
}

func (b *RedisBus) publishSnapshotAuthorized(ctx context.Context, snap map[string]string, owner observationRef, receipt WriterReceipt, channel string, observe ...func() observationRef) (WriterCommitOutcome, error) {
	if b == nil || b.authority == nil || !receipt.valid() {
		return WriterAuthorityUnavailable, errWriterAuthorityUnavailable
	}
	shcode := snap["shcode"]
	market := snap["market"]
	tickAt, tickAtOK := frameInstantKST(snap["kor_date"], snap["kor_time"])
	if !tickAtOK && receipt.Sink.Market == "kr" {
		tickAt, tickAtOK = frameInstantKST(snap["date"], snap["trade_time"])
	}
	if !tickAtOK {
		tickAt = time.Now()
	}
	bucketTS := minuteTsKST(tickAt)
	coordinate := receipt.Sink.coordinate()
	if _, err := coordinate.Identity(); err != nil || shcode != receipt.Sink.Symbol || market != receipt.Sink.ListingExchange ||
		channel != receipt.Sink.Channel || (snap["verified_axis"] != "" && snap["verified_axis"] != coordinate.FeedAxis) {
		b.recordSnapshotFailure(receipt, bucketTS, WriterAuthorityUnavailable)
		return WriterAuthorityUnavailable, writerCommitError(WriterAuthorityUnavailable, "snapshot/sink identity mismatch")
	}
	payload := snapshotJSON(snap)
	fields := make([]any, 0, 7+len(snap)*2)
	fields = append(fields, receipt.Namespace, receipt.Sink.key(), receipt.Token,
		int64(snapshotKeyTTL/time.Second), payload, len(snap), b.authority.incarnation, channel)
	keys := make([]string, 0, len(snap))
	for key := range snap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		fields = append(fields, key, snap[key])
	}
	var clears []string
	if channel == "trade" {
		clears = providerClearedFields(snap)
	}
	fields = append(fields, len(clears))
	for _, field := range clears {
		fields = append(fields, field)
	}

	b.authority.transition.RLock()
	defer b.authority.transition.RUnlock()
	if !b.authority.Ready() || receipt.Namespace != b.authority.ledger.Namespace {
		b.recordSnapshotFailure(receipt, bucketTS, WriterAuthorityUnavailable)
		return WriterAuthorityUnavailable, errWriterAuthorityUnavailable
	}
	// Use the authority's no-retry client. A timeout after Exec is
	// commit_unknown; replaying here could publish the same trade twice.
	dataKey, _ := coordinate.LastKey()
	topic, _ := coordinate.TickChannel()
	legacyKey, legacyTopic := lastKey(shcode), tickChannel(shcode)
	script := authorizedTickCommitScript
	if channel == "orderbook" {
		dataKey, _ = coordinate.OrderbookKey()
		topic, _ = coordinate.OrderbookTickChannel()
		legacyKey, legacyTopic = orderbookKey(shcode), obChannel(shcode)
		script = authorizedOrderbookCommitScript
	}
	redisKeys := []string{writerAuthorityRedisRoot, writerAuthorityRedisActive, dataKey, topic, writerAuthorityRedisIncarnation}
	if b.IsDefaultRealtimeCoordinate(coordinate) {
		redisKeys = append(redisKeys, legacyKey, legacyTopic)
	}
	result, err := script.Run(ctx, b.authority.rdb, redisKeys,
		fields...).Result()
	if err != nil {
		b.authority.ready.Store(false)
		if b.observations != nil {
			b.observations.MarkPipeline(false)
		}
		b.recordSnapshotFailure(receipt, bucketTS, WriterCommitUnknown)
		return WriterCommitUnknown, writerCommitError(WriterCommitUnknown, err.Error())
	}
	status, detail, ok := parseAuthorityPair(result)
	if !ok {
		b.authority.ready.Store(false)
		b.recordSnapshotFailure(receipt, bucketTS, WriterCommitUnknown)
		return WriterCommitUnknown, writerCommitError(WriterCommitUnknown, "malformed Redis result")
	}
	outcome := WriterCommitOutcome(status)
	if outcome != WriterAccepted {
		if outcome == WriterAuthorityUnavailable {
			b.authority.ready.Store(false)
		}
		b.recordSnapshotFailure(receipt, bucketTS, outcome)
		return outcome, writerCommitError(outcome, detail)
	}
	if detail != receipt.Token {
		b.authority.ready.Store(false)
		b.recordSnapshotFailure(receipt, bucketTS, WriterCommitUnknown)
		return WriterCommitUnknown, writerCommitError(WriterCommitUnknown, "token readback mismatch")
	}
	if len(observe) != 0 {
		owner = observe[0]()
	}
	// Persist only the accepted owner. Retired/unknown commits above must
	// never replace the last durable observation.
	if b.lastKnown != nil {
		if persistErr := b.lastKnown.Observe(snap); persistErr != nil {
			b.lastKnown.reportAdmissionError()
		}
	}
	if b.observations != nil {
		b.observations.MarkPipeline(true)
	}
	if channel == "trade" && b.roller != nil {
		observedAt := snapshotObservedAt(snap)
		b.roller.observeWithAuthorityAt(ctx, shcode, atofFeed(snap["price"]), atofFeed(snap["trade_volume"]), tickAt, observedAt, snap["session_code"], owner, receipt)
	}
	return WriterAccepted, nil
}

func (b *RedisBus) recordSnapshotFailure(receipt WriterReceipt, bucket int64, outcome WriterCommitOutcome) {
	if receipt.Sink.Channel == "trade" {
		b.authority.RecordTickFailure(receipt, bucket, outcome)
	}
}

// snapshotObservedAt returns the receive instant stamped by normalizeTrade.
// Invalid/missing input stays unknown: request time and flush time are not
// observation evidence and must not silently activate receipt projection.
func snapshotObservedAt(snap map[string]string) time.Time {
	millis, err := strconv.ParseInt(strings.TrimSpace(snap["recv_ts"]), 10, 64)
	if err != nil || millis <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(millis).UTC()
}

// PublishSubscriptionStatus persists and publishes the bounded, non-secret
// registration result used by the EXT-NASDAQ-1 observer. It deliberately records
// only GSC symbol/TR/result metadata; credentials and raw frames never cross this
// boundary.
func (b *RedisBus) PublishSubscriptionStatus(ctx context.Context, event map[string]string) error {
	trCd := event["tr_cd"]
	symbol := event["symbol"]
	if trCd == "" || symbol == "" {
		return nil
	}
	payload := snapshotJSON(event)
	pipe := b.rdb.Pipeline()
	// Receiver transitions are non-authoritative diagnostics on the topic only.
	// The existing seven-day ACK/reject key keeps its original schema/content.
	if event["event_kind"] != "receiver_fact" {
		pipe.Set(ctx, subscriptionStatusKey(trCd, symbol), payload, subscriptionStatusTTL)
	}
	pipe.Publish(ctx, subscriptionStatusTopic, payload)
	_, err := pipe.Exec(ctx)
	return err
}

// PublishOrderbook writes the latest 10-level orderbook snapshot and fans it out.
func (b *RedisBus) PublishOrderbook(ctx context.Context, snap map[string]string) error {
	if b.authority != nil {
		return errWriterAuthorityUnavailable
	}
	shcode := strings.TrimSpace(snap["shcode"])
	if shcode == "" {
		return fmt.Errorf("orderbook snapshot requires a shcode")
	}
	key := orderbookKey(shcode)
	pipe := b.rdb.TxPipeline()
	fields := make(map[string]any, len(snap))
	for k, v := range snap {
		fields[k] = v
	}
	// Each frame owns the entire hash. Replace it atomically so fields from
	// the previous provider or axis cannot survive a switch.
	pipe.Del(ctx, key)
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, snapshotKeyTTL)
	pipe.Publish(ctx, obChannel(shcode), snapshotJSON(snap))
	_, err := pipe.Exec(ctx)
	if err == nil && b.lastKnown != nil {
		if persistErr := b.lastKnown.Observe(snap); persistErr != nil {
			b.lastKnown.reportAdmissionError()
		}
	}
	return err
}

// Atomically order symbol/venue transitions by the broker's business date,
// trigger time and release time. An activation wins an ambiguous equal second.
var updateKISVIScript = redis.NewScript(`
local function knownTime(value)
  return type(value) == 'string' and string.match(value, '^%d%d%d%d%d%d$') and value ~= '000000'
    and string.sub(value, 1, 2) <= '23' and string.sub(value, 3, 4) <= '59' and string.sub(value, 5, 6) <= '59'
end

local function validDate(date)
  if type(date) ~= 'string' or not string.match(date, '^%d%d%d%d%d%d%d%d$') then return false end
  local year = tonumber(string.sub(date, 1, 4))
  local month = tonumber(string.sub(date, 5, 6))
  local day = tonumber(string.sub(date, 7, 8))
  local days = {31,28,31,30,31,30,31,31,30,31,30,31}
  if year % 4 == 0 and (year % 100 ~= 0 or year % 400 == 0) then days[2] = 29 end
  return year > 0 and days[month] ~= nil and day >= 1 and day <= days[month]
end

local function readRow(key, field)
  local raw = redis.call('HGET', key, field)
  if not raw then return nil, true end
  local ok, row = pcall(cjson.decode, raw)
  if not ok or type(row) ~= 'table' or not string.match(raw, '^%s*{') then return nil, false end
  for _, value in pairs(row) do
    if type(value) ~= 'string' then return nil, false end
  end
  if (row.source == 'kis' or row.business_date ~= nil) and not validDate(row.business_date) then
    return nil, false
  end
  return row, true
end

local date, incomingTime, origin = ARGV[3], ARGV[4], ARGV[6]
local activates = ARGV[5] == 'true'
-- Measured KIS releases carry CNTG_VI_HOUR=000000, so an empty or zero origin
-- is "no origin", not a damaged clock; only a filled origin must parse and must
-- not follow the release clock.
local hasOrigin = origin ~= '' and origin ~= '000000'
if not knownTime(incomingTime) or (not activates and hasOrigin and (not knownTime(origin) or origin > incomingTime)) then
  return redis.error_reply('invalid KIS VI event times')
end
local latest, valid = readRow(KEYS[2], ARGV[2])
if not valid or (latest and (latest.source ~= 'kis' or latest.business_date ~= date)) then
  return redis.error_reply('invalid stored KIS VI event ' .. ARGV[2])
end
if latest and knownTime(latest.vi_time) then
  if incomingTime < latest.vi_time or
      (incomingTime == latest.vi_time and (not activates or latest.active == 'true')) then
    return 0
  end
end

-- Older rows can lack the ordered event tombstone. Protect their active
-- membership using the original activation and the release's matching origin
-- (when the broker filled one; measured releases send 000000).
local function canChange(active)
  if not active or active.source ~= 'kis' then return true end
  if active.business_date ~= date then return active.business_date < date end
  if not knownTime(active.vi_time) then return activates end
  return incomingTime > active.vi_time and (activates or not hasOrigin or origin >= active.vi_time)
end
local active, activeValid = readRow(KEYS[1], ARGV[1])
if not activeValid then return redis.error_reply('invalid stored KIS VI activation ' .. ARGV[1]) end
if not canChange(active) then return 0 end

local legacyField, exchange = ARGV[12], ARGV[13]
if legacyField ~= '' then
  local legacy, legacyValid = readRow(KEYS[1], legacyField)
  if not legacyValid then return redis.error_reply('invalid stored unified VI activation ' .. legacyField) end
  if legacy and legacy.source == 'kis' and legacy.business_date == date and legacy.kis_exch_cls_code == exchange then
    if not canChange(legacy) then return 0 end
    redis.call('HDEL', KEYS[1], legacyField)
  end
end
if activates then
  redis.call('HSET', KEYS[1], ARGV[1], ARGV[7])
else
  redis.call('HDEL', KEYS[1], ARGV[1])
end
redis.call('HSET', KEYS[2], ARGV[2], ARGV[8])
redis.call('EXPIRE', KEYS[2], ARGV[11])
redis.call('SET', KEYS[3], ARGV[9], 'EX', ARGV[11])
redis.call('PUBLISH', ARGV[10], ARGV[7])
return 1
`)

// PublishVI applies one KIS VI event to the symbol and venue's active row and
// transition clock, including releases that remove active membership.
func (b *RedisBus) PublishVI(ctx context.Context, snap map[string]string, raw map[string]any) (bool, error) {
	axis, code, date := snap["axis"], snap["shcode"], snap["business_date"]
	exchange := snap["kis_exch_cls_code"]
	field, legacyField := axisField(axis, code), ""
	if axis == "unified" {
		if exchange != "1" && exchange != "2" {
			return false, fmt.Errorf("unified VI requires a verified exchange")
		}
		legacyField, field = field, field+":"+exchange
	}
	event := snapshotJSON(map[string]string{"source": providerKIS, "business_date": date,
		"recv_ts": snap["recv_ts"], "vi_time": snap["vi_time"], "active": snap["active"]})
	rawJSON, _ := json.Marshal(raw)
	result, err := updateKISVIScript.Run(ctx, b.rdb, []string{viActiveKey, marketdata.VIEventKey(date), "md:vi:raw"},
		field, marketdata.VIEventField(axis, code, exchange), date, snap["vi_time"], snap["active"],
		toStr(raw["CNTG_VI_HOUR"]), snapshotJSON(snap), event, rawJSON, viChannel,
		int64((24*time.Hour)/time.Second), legacyField, exchange).Int()
	return result == 1, err
}

// LoadMarketStatus reads the same-day KIS market-operation row of one axis and
// market. A missing, old-day or legacy-LS row is (nil, false, nil); a Redis or
// JSON failure is returned so the caller never replaces unknown history with an
// empty state.
func (b *RedisBus) LoadMarketStatus(ctx context.Context, axis, market, businessDate string) (map[string]string, bool, error) {
	raw, err := b.rdb.HGet(ctx, marketStatusKey, axisField(axis, market)).Result()
	if err == redis.Nil {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	fields := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return nil, false, fmt.Errorf("market status row is damaged: %w", err)
	}
	if fields["source"] != providerKIS || fields["business_date"] != businessDate {
		return nil, false, nil
	}
	return fields, true, nil
}

// updateMarketStatusScript merges an incoming market-operation snapshot into the
// same-day KIS row atomically: a latched "on" (and a temporary halt, which has no
// release) is never overwritten by an empty or unknown flag.
var updateMarketStatusScript = redis.NewScript(`
local incoming = cjson.decode(ARGV[2])
local merged = incoming
local ok, old = pcall(cjson.decode, redis.call('HGET', KEYS[1], ARGV[1]) or '{}')
if ok and type(old) == 'table' and old.source == 'kis' and old.business_date == incoming.business_date then
  local function flag(o, n)
    if n == 'on' or n == 'off' then return n end
    if o == 'on' then return 'on' end
    if o == 'unknown' or n == 'unknown' then return 'unknown' end
    if o == 'off' then return 'off' end
    return n or o or ''
  end
  if old.temporary_halt == 'on' then
    merged.temporary_halt = 'on'
  elseif incoming.temporary_halt == nil or incoming.temporary_halt == '' then
    merged.temporary_halt = old.temporary_halt
  end
  merged.circuit = flag(old.circuit, incoming.circuit)
  merged.sidecar_sell = flag(old.sidecar_sell, incoming.sidecar_sell)
  merged.sidecar_buy = flag(old.sidecar_buy, incoming.sidecar_buy)
  local a, b = merged.sidecar_sell, merged.sidecar_buy
  if a == 'on' or b == 'on' then merged.sidecar = 'on'
  elseif a == 'unknown' or b == 'unknown' then merged.sidecar = 'unknown'
  elseif a == 'off' or b == 'off' then merged.sidecar = 'off'
  else merged.sidecar = old.sidecar or incoming.sidecar end
end
local payload = cjson.encode(merged)
redis.call('HSET', KEYS[1], ARGV[1], payload)
redis.call('SET', KEYS[1] .. ':raw', ARGV[3], 'EX', 86400)
redis.call('PUBLISH', KEYS[1], payload)
return payload
`)

// PublishMarketStatus stores the latest 장운영정보 per market plus the raw frame
// (for jstatus-legend confirmation against live data) and fans the event out.
// It returns the merged row so the caller mirrors Redis' truth.
func (b *RedisBus) PublishMarketStatus(ctx context.Context, snap map[string]string, raw map[string]any) (map[string]string, error) {
	market := snap["market"]
	if market == "" {
		market = "unknown"
	}
	rawJSON, _ := json.Marshal(raw)
	text, err := updateMarketStatusScript.Run(ctx, b.rdb, []string{marketStatusKey}, axisField(snap["axis"], market), snapshotJSON(snap), string(rawJSON)).Text()
	if err != nil {
		return nil, err
	}
	merged := map[string]string{}
	if err := json.Unmarshal([]byte(text), &merged); err != nil {
		return nil, err
	}
	return merged, nil
}

// SetSession stores and publishes the current session state.
func (b *RedisBus) SetSession(ctx context.Context, state SessionState) error {
	payload, _ := json.Marshal(state)
	if err := b.rdb.Set(ctx, "md:session", payload, sessionStateTTL).Err(); err != nil {
		return err
	}
	return b.rdb.Publish(ctx, "md:session", payload).Err()
}

// SetStatus writes the feed health hash.
func (b *RedisBus) SetStatus(ctx context.Context, status map[string]string) error {
	fields := make(map[string]any, len(status))
	for k, v := range status {
		fields[k] = v
	}
	fields["bus_contract_version"] = "2"
	fields["bus_contract_v2_incarnation"] = ""
	if b.authority != nil {
		fields["bus_contract_v2_incarnation"] = b.authority.incarnation
	}
	fields["bus_contract_v2_observed_at_unix_ms"] = status["observed_at_unix_ms"]
	pipe := b.rdb.Pipeline()
	pipe.HSet(ctx, "md:feed:status", fields)
	pipe.Expire(ctx, "md:feed:status", feedStatusTTL)
	_, err := pipe.Exec(ctx)
	return err
}

// PublishFillNotice keeps the bounded replay list before publishing. The
// gateway subscribes first and removes duplicate (session_id, seq) pairs.
func (b *RedisBus) PublishFillNotice(ctx context.Context, event fillNotice) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	channel := "md:fill:" + event.Provider
	pipe := b.rdb.Pipeline()
	pipe.RPush(ctx, channel+":recent", payload)
	pipe.LTrim(ctx, channel+":recent", -fillRecentLimit, -1)
	pipe.Publish(ctx, channel, payload)
	_, err = pipe.Exec(ctx)
	return err
}

var fillStatusScript = redis.NewScript(`
local current = redis.call('HGET', KEYS[1], 'session_id')
if ARGV[1] == '1' or not current or current == ARGV[2] then
  redis.call('HSET', KEYS[1], unpack(ARGV, 4))
  redis.call('PEXPIRE', KEYS[1], ARGV[3])
  return 1
end
return 0`)

// A closing 07:55 generation must not overwrite the newly registered socket.
// Only beginNotices may replace a different session_id.
func (b *RedisBus) SetFillStatus(ctx context.Context, provider string, fields map[string]string, replace bool) error {
	mode := "0"
	if replace {
		mode = "1"
	}
	args := []any{mode, fields["session_id"], fillStatusTTL.Milliseconds()}
	// fields comes only from noticeSession.fieldsLocked, which always emits the
	// full per-TR set for its provider, so every write refreshes every field.
	names := make([]string, 0, len(fields))
	for field := range fields {
		names = append(names, field)
	}
	sort.Strings(names)
	for _, field := range names {
		args = append(args, field, fields[field])
	}
	return fillStatusScript.Run(ctx, b.rdb, []string{"md:fill:status:" + provider}, args...).Err()
}

// Ping checks Redis connectivity.
func (b *RedisBus) Ping(ctx context.Context) bool {
	return b.rdb.Ping(ctx).Err() == nil
}

// Close releases the Redis client.
func (b *RedisBus) Close() {
	if b.lastKnown != nil {
		b.lastKnown.Close()
	}
	_ = b.rdb.Close()
}
