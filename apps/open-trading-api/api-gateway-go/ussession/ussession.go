// Package ussession 은 **미장(미국 주식) 세션 판정의 단일 진실원**이다.
//
// # 왜 별도 패키지인가
//
// 같은 시간표가 4벌 하드코딩돼 있었고 서로 어긋났다:
//   - frontend describeUsSession / describeUsOrderCapabilities
//   - gateway isOverseasTrendSessionOpen / isOverseasDaytimeWindow
//
// 넷 다 **KST 벽시계 + DST 분기**로 인코딩돼 있었는데 분기가 일부 상수에만 걸려
// 있어서, 겨울(EST)에는 정규장이 ET 08:30 에 열린 것으로 판정됐다(KST 22:30 을
// DST 분기 없이 하드코딩한 결과). ET 로 되돌려 보면 EDT/EST 열이 1시간 어긋난다.
// 그래서 이 패키지는 **ET(America/New_York) 벽시계로만** 경계를 정의한다.
//
// 또 marketdata(버스 읽기)와 handlers(트렌드/차트) 양쪽이 같은 판정을 써야 해서,
// 둘 다 의존할 수 있는 하위 패키지가 필요했다(handlers -> marketdata 의존이 이미
// 있으므로 marketdata 안에 두면 층이 뒤집힌다).
//
// # 규칙
//
//  1. 경계는 ET 벽시계로만 정의한다. KST 고정 오프셋(+13/+14) 하드코딩 금지.
//  2. 피드가 현지 시각을 실어 주면(LS GSC 의 ovsdate/trdtm) 타임존 변환 없이
//     FromLocal 로 그대로 판정한다. At() 은 현지 시각이 없는 경로 전용이다.
//  3. 겹치는 구간의 거래소 귀속은 따지지 않는다. LS 는 주간거래/프리/정규/애프터를
//     **같은 GSC 채널·같은 exchcd(81/82)** 로 싣고 세션 필드를 주지 않으므로,
//     시각 외에 귀속을 판정할 근거가 프레임에 없다. 세션 창으로만 자른다.
//
// # 시간표 근거
//
// LS OpenAPI 스펙에는 미장 세션 시각 문서가 없다(해외 TR 전수 확인: GSC/GSH 에
// 세션 필드 없음, JIF 는 시각이 아니라 이벤트, g320x 의 s_time/e_time 은 조회
// 응답값이라 스펙에 예시가 없다). 따라서 아래 표는 **업계 표준값**이다 —
// NYSE/Nasdaq 정규장 09:30~16:00 ET, 확장세션 04:00~20:00 ET, 야간(주간거래)은
// 20:00 ET 개시. 문서 근거가 생기면 이 표 한 곳만 고치면 된다.
package ussession

import (
	"strconv"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/kst"

	// tzdata 임베드: America/New_York 로드가 컨테이너 tzdata 유무에 좌우되면
	// 실패 시 조용히 UTC 로 떨어져 세션 판정이 통째로 틀어진다(종전
	// convertToTimezone 이 에러를 먹고 now 를 그대로 돌려주던 실패 모드).
	_ "time/tzdata"
)

// Code 는 기계 판정용 세션 코드다. 버스 페이로드(session_code), 트렌드 파일 경로,
// 분봉 필터가 전부 이 문자열을 쓴다.
type Code string

const (
	// Closed: 어느 세션 창에도 들지 않거나, 그 거래일이 주말인 구간.
	Closed Code = "closed"
	// Daytime: 한국 주간거래(= 미국 야간/오버나이트). ET 20:00 ~ 익일 04:00.
	Daytime Code = "daytime"
	// Premarket: ET 04:00 ~ 09:30.
	Premarket Code = "premarket"
	// Regular: ET 09:30 ~ 16:00.
	Regular Code = "regular"
	// After: ET 16:00 ~ 20:00.
	After Code = "after"
)

// ZoneName 은 이 패키지가 판정에 쓰는 유일한 타임존이다.
const ZoneName = "America/New_York"

// ET 자정 기준 분. **시간표는 여기 한 곳에서만 정의된다.**
const (
	premarketStartMin = 4 * 60    // 04:00
	regularStartMin   = 9*60 + 30 // 09:30
	afterStartMin     = 16 * 60   // 16:00
	daytimeStartMin   = 20 * 60   // 20:00
	minutesPerDay     = 24 * 60
)

// Window 는 시간표 한 줄이다. StartMin 이상 EndMin 미만(반열림)이다.
// Daytime 은 자정을 넘기므로 [20:00,24:00) 과 [00:00,04:00) 두 줄로 쪼개져 있다 —
// 같은 세션이고, TradingDate 가 두 줄을 하나로 묶는다.
type Window struct {
	Code     Code
	Label    string
	StartMin int
	EndMin   int
}

// Windows 는 미장 세션 시간표 정본이다(ET 벽시계 분).
// contracts/us-session-contract.json 이 이 표의 계약본이고, Go/TS 양쪽 테스트가
// 같은 파일을 읽어 표가 어긋나지 않게 강제한다.
var Windows = []Window{
	{Daytime, "주간거래", 0, premarketStartMin},
	{Premarket, "프리마켓", premarketStartMin, regularStartMin},
	{Regular, "정규장", regularStartMin, afterStartMin},
	{After, "애프터마켓", afterStartMin, daytimeStartMin},
	{Daytime, "주간거래", daytimeStartMin, minutesPerDay},
}

// State 는 한 순간의 미장 세션 판정 결과다.
type State struct {
	// Code 는 세션 코드. 그 거래일이 주말이면 Closed 다.
	Code Code
	// Label 은 화면용 한글 라벨.
	Label string
	// Open 은 Code != Closed 와 같다(가독성용).
	Open bool
	// ETDate/ETTime 은 판정에 실제로 쓴 현지 벽시계(YYYY-MM-DD / HH:MM:SS).
	ETDate string
	ETTime string
	// TradingDate 는 이 순간이 속한 **거래일**(YYYY-MM-DD)이다. 야간(20:00~)은
	// 익일 거래일에 속한다 — ET 월요일 21:00 과 화요일 01:00 은 같은 주간거래
	// 세션이므로 같은 거래일이어야 시계열이 자정에서 두 조각 나지 않는다.
	TradingDate string
}

var nyLoc = func() *time.Location {
	loc, err := time.LoadLocation(ZoneName)
	if err != nil {
		// time/tzdata 를 임베드했으므로 여기 오면 표준 라이브러리 무결성 문제다.
		// 조용히 UTC 로 떨어지면 세션 판정이 전부 틀리므로 기동 시 터뜨린다.
		panic("ussession: " + ZoneName + " 로드 실패: " + err.Error())
	}
	return loc
}()

// Location 은 판정 타임존(America/New_York)이다.
func Location() *time.Location { return nyLoc }

// At 은 **절대 시각**에서 세션을 판정한다. 피드가 현지 시각을 실어 주지 않는
// 경로(시계 기반 스케줄러 등) 전용이다 — 프레임에 ovsdate/trdtm 이 있으면
// FromLocal 을 써서 타임존 변환 자체를 건너뛰는 쪽이 항상 정확하다.
func At(t time.Time) State {
	et := t.In(nyLoc)
	return fromParts(et.Year(), int(et.Month()), et.Day(), et.Hour()*60+et.Minute(), et.Format("15:04:05"))
}

// TradingDateAt 은 절대 시각이 속한 거래일(YYYY-MM-DD)이다.
func TradingDateAt(t time.Time) string { return At(t).TradingDate }

// FromLocal 은 **피드가 실어 준 현지 날짜·시각**으로 세션을 판정한다.
// 타임존 변환도 서머타임 분기도 타지 않는다 — LS GSC 가 ovsdate(YYYYMMDD)와
// trdtm(HHMMSS)을 그대로 주기 때문에 이게 가능하고, 이 경로가 이 패키지의 존재
// 이유다. 지연·재전송 프레임도 수신 시각이 아니라 체결 시각으로 라벨링된다.
//
// etDate 는 "20260807" 또는 "2026-08-07", etTime 은 "175952"/"17:59:52"/"1759"
// 를 받는다. 파싱 실패면 (zero, false).
func FromLocal(etDate, etTime string) (State, bool) {
	y, m, d, ok := parseLocalDate(etDate)
	if !ok {
		return State{}, false
	}
	min, sec, ok := parseLocalTime(etTime)
	if !ok {
		return State{}, false
	}
	hh, mm := min/60, min%60
	return fromParts(y, m, d, min, pad2(hh)+":"+pad2(mm)+":"+pad2(sec)), true
}

func fromParts(year, month, day, minuteOfDay int, etTime string) State {
	// 거래일 계산은 순수 달력 연산이라 UTC 로 해도 안전하다(오프셋/DST 무관).
	base := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	tradingDay := base
	if minuteOfDay >= daytimeStartMin {
		// 야간 주간거래는 익일 거래일에 속한다.
		tradingDay = base.AddDate(0, 0, 1)
	}

	code := codeForMinute(minuteOfDay)
	// 주말 판정은 **거래일** 기준이다. ET 일요일 21:00 은 거래일이 월요일이므로
	// 열려 있고(= 한국 월요일 오전 주간거래), ET 금요일 21:00 은 거래일이
	// 토요일이라 닫혀 있다. 종전 구현은 "요일은 ET, 시각은 KST" 로 기준이 섞여
	// 있어서 ET 일요일을 통째로 막았고, 한국 월요일 주간거래가 누락됐다.
	if wd := tradingDay.Weekday(); wd == time.Saturday || wd == time.Sunday {
		code = Closed
	}

	return State{
		Code:        code,
		Label:       LabelFor(code),
		Open:        code != Closed,
		ETDate:      base.Format("2006-01-02"),
		ETTime:      etTime,
		TradingDate: tradingDay.Format("2006-01-02"),
	}
}

func codeForMinute(minuteOfDay int) Code {
	if minuteOfDay < 0 || minuteOfDay >= minutesPerDay {
		return Closed
	}
	for _, w := range Windows {
		if minuteOfDay >= w.StartMin && minuteOfDay < w.EndMin {
			return w.Code
		}
	}
	return Closed
}

// LabelFor 는 화면용 한글 라벨이다.
func LabelFor(code Code) string {
	for _, w := range Windows {
		if w.Code == code {
			return w.Label
		}
	}
	return "장 마감"
}

// Parse 는 UI 탭 id / 쿼리 토큰을 세션 코드로 바꾼다. 데스크 탭 id("pre")와 버스
// 코드("premarket")를 모두 받는다. 빈 값·미상은 ("", false) — 호출부는 그것을
// "세션 미지정" 으로 다뤄 **종전 동작**을 유지해야 한다(세션 없이 부르는 구 데스크).
func Parse(token string) (Code, bool) {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case "daytime", "day", "daymarket", "overnight":
		return Daytime, true
	case "premarket", "pre", "pre-market":
		return Premarket, true
	case "regular", "reg", "main", "core":
		return Regular, true
	case "after", "aftermarket", "after-market", "post":
		return After, true
	case "closed":
		return Closed, true
	}
	return "", false
}

// DeskID 는 데스크 세션 탭 id(pre|regular|after)로의 매핑이다. 탭 id 는 화면 쪽에
// 이미 고정돼 있어서 버스 코드와 1:1 이 아니다(주간거래 탭은 아직 없다).
func DeskID(code Code) string {
	if code == Premarket {
		return "pre"
	}
	return string(code)
}

/* ── 문자열 파싱 (외부 의존 없음) ─────────────────────────────────────── */

func parseLocalDate(v string) (year, month, day int, ok bool) {
	s := strings.TrimSpace(v)
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, "/", "")
	if len(s) != 8 {
		return 0, 0, 0, false
	}
	y, ok1 := atoiN(s[0:4])
	m, ok2 := atoiN(s[4:6])
	d, ok3 := atoiN(s[6:8])
	if !ok1 || !ok2 || !ok3 || m < 1 || m > 12 || d < 1 || d > 31 {
		return 0, 0, 0, false
	}
	return y, m, d, true
}

// parseLocalTime 은 HHMMSS/HHMM(구분자 허용)을 분·초로 바꾼다.
func parseLocalTime(v string) (minuteOfDay, sec int, ok bool) {
	s := strings.TrimSpace(v)
	s = strings.ReplaceAll(s, ":", "")
	if len(s) == 4 {
		s += "00"
	}
	if len(s) != 6 {
		return 0, 0, false
	}
	h, ok1 := atoiN(s[0:2])
	m, ok2 := atoiN(s[2:4])
	sc, ok3 := atoiN(s[4:6])
	if !ok1 || !ok2 || !ok3 || h > 23 || m > 59 || sc > 59 {
		return 0, 0, false
	}
	return h*60 + m, sc, true
}

func atoiN(s string) (int, bool) {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}

func pad2(n int) string {
	s := strconv.Itoa(n)
	if len(s) == 1 {
		return "0" + s
	}
	return s
}

// ── 브로커 주문창 (시장 세션과 **다른 축**) ────────────────────────────
//
// 시장 세션(Windows/At)은 **시장 사실**이다 — 체결이 오는 구간. 브로커 주문창은
// **브로커 정책**이다. 키움은 2026-12-07 시행 미국주식 23시간 30분 거래에서도
// ET 20:00~20:30 에 정산 공백이 있고(공지 seqid=70), 원장 `ord_dt`/`bus_dt` 는
// ET 20:30 에 다음 날로 넘어간다(seqid=71). 두 축을 한 표에 섞으면 "세션은
// 열렸지만 주문은 못 받는" 구간을 표현할 수 없다.
//
// 표의 정본은 contracts/us-broker-order-window-contract.json 의
// `broker_order_windows` 이고,
// 미등록 브로커는 fail-closed(open=false) 다.

// OrderDateRolloverMode 는 원장 주문일자(ord_dt) 롤오버 규칙이다.
type OrderDateRolloverMode string

const (
	// OrderDateRolloverETMinute: ET 벽시계 분이 rollover_et_min 이상이면 익일.
	OrderDateRolloverETMinute OrderDateRolloverMode = "et_minute"
	// OrderDateRolloverETDate: 롤오버 없이 ET 날짜 그대로.
	OrderDateRolloverETDate OrderDateRolloverMode = "et_date"
)

// BrokerOrderRollover 는 주문일자 롤오버 한 줄이다.
//
// effective_from(YYYY-MM-DD)부터는 mode/rollover_et_min(신 규칙)을, 그 이전
// 거래일에는 legacy_mode/legacy_rollover_et_min(구 규칙)을 쓴다. 비교 기준은
// **session.trading_date** 다 — 시행 첫날 아침(ET 전날 20:15)부터 신 규칙이
// 적용되어야 과거 대사 창이 하루 어긋나지 않는다.
type BrokerOrderRollover struct {
	Mode                OrderDateRolloverMode `json:"mode"`
	RolloverETMin       *int                  `json:"rollover_et_min"`
	EffectiveFrom       *string               `json:"effective_from"`
	LegacyMode          OrderDateRolloverMode `json:"legacy_mode"`
	LegacyRolloverETMin *int                  `json:"legacy_rollover_et_min"`
}

// BrokerOrderPolicy 는 브로커별 주문창 정책이다(계약본과 같은 필드 집합).
type BrokerOrderPolicy struct {
	Source             string              `json:"source"`
	DaytimeEnabled     bool                `json:"daytime_enabled"`
	DaytimeStartETMin  *int                `json:"daytime_start_et_min"`
	DaytimeStartKSTMin *int                `json:"daytime_start_kst_min"`
	DaytimeEndETMin    *int                `json:"daytime_end_et_min"`
	PremarketEnabled   bool                `json:"premarket_enabled"`
	RegularEnabled     bool                `json:"regular_enabled"`
	AfterEnabled       bool                `json:"after_enabled"`
	AfterEndETMin      *int                `json:"after_end_et_min"`
	AfterEndKSTMin     *int                `json:"after_end_kst_min"`
	OrderDateRollover  BrokerOrderRollover `json:"order_date_rollover"`
}

// BrokerOrderWindow 는 한 순간의 브로커 주문창 판정 결과다.
type BrokerOrderWindow struct {
	Open      bool
	Daytime   bool
	General   bool
	Phase     Code
	OrderDate string // YYYY-MM-DD (원장 ord_dt/bus_dt 대사용)
}

func intPtr(v int) *int { return &v }

func stringPtr(v string) *string { return &v }

// kstZone 은 한국 표준시(UTC+9, 서머타임 없음)다. KIS 주간거래 접수 시작처럼
// 브로커 운영 시각이 KST 로만 정의된 값의 변환에만 쓴다.
var kstZone = kst.Location()

// BrokerOrderWindows 는 계약본 `broker_order_windows` 의 Go 사본이다.
// 테스트(contract_test.go)가 같은 JSON 을 읽어 1:1 동치를 강제한다.
var BrokerOrderWindows = map[string]BrokerOrderPolicy{
	"kiwoom": {
		Source:             "kiwoom notice seqid=70 (2026-12-03, effective 2026-12-07) & seqid=71 (2026-12-04)",
		DaytimeEnabled:     true,
		DaytimeStartETMin:  intPtr(1230),
		DaytimeStartKSTMin: nil,
		DaytimeEndETMin:    intPtr(240),
		PremarketEnabled:   true,
		RegularEnabled:     true,
		AfterEnabled:       true,
		AfterEndETMin:      intPtr(1200),
		AfterEndKSTMin:     nil,
		OrderDateRollover: BrokerOrderRollover{
			Mode:                OrderDateRolloverETMinute,
			RolloverETMin:       intPtr(1230),
			EffectiveFrom:       stringPtr("2026-12-07"),
			LegacyMode:          OrderDateRolloverETMinute,
			LegacyRolloverETMin: intPtr(1200),
		},
	},
	"kis": {
		Source:             "kis notice 6caae658-bf12-462b-955a-e44d7770ccab (2026-12-02) & kis-us-reservation-contract.json",
		DaytimeEnabled:     true,
		DaytimeStartETMin:  intPtr(1200),
		DaytimeStartKSTMin: intPtr(600),
		DaytimeEndETMin:    intPtr(240),
		PremarketEnabled:   true,
		RegularEnabled:     true,
		AfterEnabled:       true,
		AfterEndETMin:      intPtr(1200),
		AfterEndKSTMin:     nil,
		OrderDateRollover:  BrokerOrderRollover{Mode: OrderDateRolloverETDate},
	},
	"toss": {
		Source:             "toss openapi 1.2.32 OrderCreateRequest.timeInForce.DAY",
		DaytimeEnabled:     true,
		DaytimeStartETMin:  intPtr(1200),
		DaytimeStartKSTMin: nil,
		DaytimeEndETMin:    intPtr(240),
		PremarketEnabled:   true,
		RegularEnabled:     true,
		AfterEnabled:       true,
		AfterEndETMin:      intPtr(1200),
		AfterEndKSTMin:     nil,
		OrderDateRollover:  BrokerOrderRollover{Mode: OrderDateRolloverETDate},
	},
	"ls": {
		Source:             "ls overseas stock order official spec (daytime unsupported)",
		DaytimeEnabled:     false,
		DaytimeStartETMin:  nil,
		DaytimeStartKSTMin: nil,
		DaytimeEndETMin:    nil,
		PremarketEnabled:   true,
		RegularEnabled:     true,
		AfterEnabled:       true,
		AfterEndETMin:      intPtr(1200),
		AfterEndKSTMin:     nil,
		OrderDateRollover:  BrokerOrderRollover{Mode: OrderDateRolloverETDate},
	},
}

// BrokerOrderPolicyFor 는 브로커 정책을 조회한다. 미등록이면 (zero,false) —
// 호출부는 fail-closed 로 다뤄야 한다.
func BrokerOrderPolicyFor(provider string) (BrokerOrderPolicy, bool) {
	p, ok := BrokerOrderWindows[strings.ToLower(strings.TrimSpace(provider))]
	return p, ok
}

// BrokerDaytimeStart 는 거래일 `tradingDateET`(YYYY-MM-DD)의 브로커 주간거래
// 시작 시각을 절대 시각으로 낸다. ET 시작과 KST 시작 중 **늦은 쪽**이다.
// 미등록/비활성 브로커면 (zero,false) — 후보 창에 넣지 않는다.
func BrokerDaytimeStart(provider, tradingDateET string) (time.Time, bool) {
	p, ok := BrokerOrderPolicyFor(provider)
	if !ok || !p.DaytimeEnabled || p.DaytimeStartETMin == nil {
		return time.Time{}, false
	}
	day, ok := parseETDate(tradingDateET)
	if !ok {
		return time.Time{}, false
	}
	// ET 시작은 **전날** 벽시계다(주간거래가 자정을 넘어 이어지므로).
	prev := day.AddDate(0, 0, -1)
	start := time.Date(prev.Year(), prev.Month(), prev.Day(), *p.DaytimeStartETMin/60, *p.DaytimeStartETMin%60, 0, 0, nyLoc)
	if p.DaytimeStartKSTMin != nil {
		kst := time.Date(day.Year(), day.Month(), day.Day(), *p.DaytimeStartKSTMin/60, *p.DaytimeStartKSTMin%60, 0, 0, kstZone)
		if kst.After(start) {
			start = kst
		}
	}
	return start, true
}

// brokerDaytimeEnd 는 거래일의 주간거래 종료 시각(ET 벽시계)이다.
func brokerDaytimeEnd(p BrokerOrderPolicy, tradingDateET string) (time.Time, bool) {
	if p.DaytimeEndETMin == nil {
		return time.Time{}, false
	}
	day, ok := parseETDate(tradingDateET)
	if !ok {
		return time.Time{}, false
	}
	return time.Date(day.Year(), day.Month(), day.Day(), *p.DaytimeEndETMin/60, *p.DaytimeEndETMin%60, 0, 0, nyLoc), true
}

// parseETDate 는 계약/전사 경로가 주는 YYYY-MM-DD 와 YYYYMMDD 를 모두 받는다.
func parseETDate(value string) (time.Time, bool) {
	for _, layout := range []string{"2006-01-02", "20060102"} {
		if day, err := time.Parse(layout, value); err == nil {
			return day, true
		}
	}
	return time.Time{}, false
}

// BrokerOrderDateAt 는 원장 주문일자(YYYY-MM-DD)다. `et_minute` 롤오버면 ET 분이
// 임계값 이상일 때 익일, `et_date` 면 ET 날짜 그대로다. 주말 여부와 무관한 순수
// 날짜 규칙이다(원장 ord_dt/bus_dt 대사용). 미등록 브로커는 ET 날짜를 쓴다.
//
// 시행일(effective_from) 분기: **session.trading_date** 가 effective_from 보다
// 이전이면 legacy_mode/legacy_rollover_et_min(구 규칙), 이상이면
// mode/rollover_et_min(신 규칙)을 쓴다. et_date 로 비교하면 시행 첫날 아침
// (ET 전날 20:15)이 아직 구 규칙으로 남아 대사 날짜가 하루 어긋난다.
func BrokerOrderDateAt(provider string, instant time.Time) string {
	et := instant.In(nyLoc)
	session := At(instant)
	date := et
	if p, ok := BrokerOrderPolicyFor(provider); ok {
		rollover := p.OrderDateRollover
		mode := rollover.Mode
		minute := rollover.RolloverETMin
		if rollover.EffectiveFrom != nil && session.TradingDate < *rollover.EffectiveFrom {
			mode = rollover.LegacyMode
			minute = rollover.LegacyRolloverETMin
		}
		if mode == OrderDateRolloverETMinute &&
			minute != nil &&
			et.Hour()*60+et.Minute() >= *minute {
			date = date.AddDate(0, 0, 1)
		}
	}
	return date.Format("2006-01-02")
}

// BrokerOrderWindowAt 는 `(provider, instant)` 의 브로커 주문창 판정이다.
// 시장 세션이 닫혔거나 브로커가 그 세션 주문을 받지 않으면 open=false 다.
func BrokerOrderWindowAt(provider string, instant time.Time) BrokerOrderWindow {
	session := At(instant)
	win := BrokerOrderWindow{Phase: Closed, OrderDate: BrokerOrderDateAt(provider, instant)}
	p, ok := BrokerOrderPolicyFor(provider)
	if !ok || !session.Open {
		return win
	}
	switch session.Code {
	case Daytime:
		if !p.DaytimeEnabled {
			return win
		}
		start, okStart := BrokerDaytimeStart(provider, session.TradingDate)
		end, okEnd := brokerDaytimeEnd(p, session.TradingDate)
		if !okStart || !okEnd || instant.Before(start) || !instant.Before(end) {
			return win
		}
		win.Open, win.Daytime, win.Phase = true, true, Daytime
	case Premarket:
		if !p.PremarketEnabled {
			return win
		}
		win.Open, win.General, win.Phase = true, true, Premarket
	case Regular:
		if !p.RegularEnabled {
			return win
		}
		win.Open, win.General, win.Phase = true, true, Regular
	case After:
		if !p.AfterEnabled {
			return win
		}
		et := instant.In(nyLoc)
		if p.AfterEndETMin != nil && et.Hour()*60+et.Minute() >= *p.AfterEndETMin {
			return win
		}
		if p.AfterEndKSTMin != nil {
			kst := instant.In(kstZone)
			if kst.Hour()*60+kst.Minute() >= *p.AfterEndKSTMin {
				return win
			}
		}
		win.Open, win.General, win.Phase = true, true, After
	}
	return win
}

// ── 선택적 보강(미구현, 자리만 남긴다) ─────────────────────────────────
//
// 이 패키지는 **휴장 캘린더 없이도 정확하다.** 라벨링 대상이 "체결"이라 휴장일에는
// 라벨링될 틱이 0건이고, 잘못 라벨링될 대상 자체가 존재하지 않는다. 시계 기반
// 판정(DetectSession(now, holidays))과 달리 캘린더가 논리적으로 불필요하다.
//
// 캘린더가 사 줄 수 있는 것은 "지금 데이터가 없는 이유"뿐이고, 그중 사용자 행동을
// 바꾸는 것(피드 장애)은 md:feed:status 로 이미 구분된다. 그래서 이번 라운드에는
// 넣지 않는다. 넣게 되면 우선순위는 전부 **선택적 보강**이며 없거나 실패해도
// 위 판정은 그대로 동작해야 한다:
//
//	1) LS JIF jangubun=9 (jstatus 55/56/57/58) — 국장 JIF 등록은 U21 로 제거됨, 쓰려면 새 등록 필요
//	2) LS g3103 chedate(영업일자) — 일봉 행이 곧 거래일 목록, 하루 1회 1종목
//	3) LS g3202/g3203/g3204 의 s_time/e_time — 조기폐장 탐지, 차트 호출에 딸려온다
//	4) 토스 GET /api/v1/market-calendar/US — 1~3 이 되면 남는 값어치 없음
//
// 어느 것도 이 함수들의 **필수 의존이 되어서는 안 된다**(CLAUDE.md 7: 브로커 호출
// 최소화, 프리뷰 GET 전용, 가짜 데이터 금지).
