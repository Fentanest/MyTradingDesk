package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"

	// tzdata 임베드: 호가(GSH)는 날짜 필드를 아예 안 줘서 수신 시각을 ET 로 환산해
	// 파생해야 하는데, America/New_York 로드가 컨테이너 tzdata 유무에 좌우되면
	// 실패 시 조용히 UTC 로 떨어져 날짜가 하루 어긋난다. 게이트웨이 ussession 도
	// 같은 이유로 임베드한다. **체결(GSC) 경로는 이 존을 쓰지 않는다** — 프레임이
	// 현지 날짜·시각을 직접 주기 때문이다.
	_ "time/tzdata"
)

// SPLIT P2 F2: 원문 ET 날짜·시각을 기존 WTS reader/projection에 전달한다.
// 특별일 창과 unknown은 게이트웨이와 같은 산출물에서 읽는다. 지연 프레임에
// 현재 세션을 덮어쓰거나 누락된 창을 평일 시간표로 복구하지 않는다.
// 거래소 귀속·주문 가능 여부는 이 피드 라벨에서 판정하지 않는다.
var usCalendar = handlers.NewWTSCalendar("")

// 스냅샷에 싣는 시간대 이름. `tz` 필드는 "이 스냅샷의 현지 벽시계가 어느 존인지"를
// 소비자가 추측하지 않게 하는 단 하나의 자기서술 필드다.
const (
	tzNewYork = "America/New_York"
	tzSeoul   = "Asia/Seoul"
)

// 미장 세션 코드(기계 판정용). `session_code` 필드로 나간다.
//
// **값·경계·라벨은 계약본 contracts/us-session-contract.json 이 정본이고**, 이 파일의
// 표가 그것과 어긋나지 않는지는 sessions_us_contract_test.go 가 계약 파일을 직접
// 읽어 강제한다(파일이 없으면 skip 이 아니라 실패). 게이트웨이 ussession 패키지와
// 프론트 us-session.ts 도 같은 파일에 묶여 있다 — 세 구현이 조용히 갈라지지 않게
// 하는 유일한 장치다(CLAUDE.md 12 "시간표는 한 곳에만 정의한다").
const (
	UsSessionDaytime   = "daytime"   // 주간거래 (한국 낮 = ET 밤)
	UsSessionPremarket = "premarket" // 프리마켓
	UsSessionRegular   = "regular"   // 정규장
	UsSessionAfter     = "after"     // 애프터마켓
	UsSessionClosed    = "closed"    // 거래일이 주말이라 어느 창도 열리지 않음
)

// 기본 ET 경계는 계약 회귀/거래일 롤오버용이다. 실제 프레임 라벨은 WTS 투영을 쓴다.
const (
	usPremarketOpenET = 4 * 3600       // 04:00 ET
	usRegularOpenET   = 9*3600 + 30*60 // 09:30 ET
	usRegularCloseET  = 16 * 3600      // 16:00 ET
	usAfterCloseET    = 20 * 3600      // 20:00 ET
)

// 국장 세션 라벨 -> 기계 코드. 라벨 문자열은 sessions.go 의 sessionLabel()/DetectSession
// 이 만드는 값 그대로다. **라벨 자체는 바꾸지 않는다**(기존 `session` 필드 계약 유지);
// 여기서는 신규 `session_code` 필드만 파생시킨다.
var krSessionCodes = map[string]string{
	"본장":    "regular",
	"동시호가":  "auction",
	"프리장":   "nxt_pre",
	"장후시간외": "krx_post_offhours",
	"애프터장":  "nxt_after",
	// Unified after-hours keeps the existing KR consumer code; it is not a venue assertion.
	"KRX + NXT 애프터마켓": "nxt_after",
	"장마감":             "closed",
	"휴장":              "holiday",
}

// sessionStamp 는 한 틱에 찍을 세션 정보다.
//
// 종전에는 문자열 라벨 하나만 넘겨서 **미장 틱에도 국장 전역 라벨이 그대로 박혔다**
// (실측: md:last:AAPL 의 session="휴장" — KRX 기준 라벨). 시장별로 만드는 주체가
// 다르다는 사실을 타입으로 드러내 그 혼입을 구조적으로 막는다.
type sessionStamp struct {
	Label string // 화면용 라벨 (기존 `session` 필드)
	Code  string // 기계 판정용 코드 (신규 `session_code` 필드)
	TZ    string // Label/Code 를 만든 벽시계의 IANA 존 (신규 `tz` 필드)
}

// krSessionStamp 는 국장 전역 세션 라벨을 스탬프로 감싼다. 라벨을 만드는 경로
// (sessions.go / Feed.sessionTicker / md:session)는 **한 줄도 바뀌지 않는다**.
func krSessionStamp(label string) sessionStamp {
	return sessionStamp{Label: label, Code: krSessionCodes[label], TZ: tzSeoul}
}

// usSessionLabel 은 미장 세션 코드의 화면용 한글 라벨이다(계약본 windows[].label
// 및 게이트웨이 ussession.LabelFor 와 같은 문자열이어야 한다).
func usSessionLabel(code string) string {
	switch code {
	case UsSessionDaytime:
		return "주간거래"
	case UsSessionPremarket:
		return "프리마켓"
	case UsSessionRegular:
		return "정규장"
	case UsSessionAfter:
		return "애프터마켓"
	case UsSessionClosed:
		return "장 마감"
	default:
		return ""
	}
}

// usSessionCode 는 ET 자정 기준 초를 세션 코드로 자른다. 경계는 [start, end) 반열림
// 이라 09:30:00 은 정규장이고 09:29:59 는 프리마켓이다.
//
// 주간거래가 자정을 넘는 구간(20:00→익일 04:00)이라 앞뒤 두 갈래로 갈린다.
var usWindows = sessionWindowTable{Zone: nyLoc, Windows: []sessionWindow{
	{Start: 0, End: usPremarketOpenET, Phase: UsSessionDaytime},
	{Start: usPremarketOpenET, End: usRegularOpenET, Phase: UsSessionPremarket},
	{Start: usRegularOpenET, End: usRegularCloseET, Phase: UsSessionRegular},
	{Start: usRegularCloseET, End: usAfterCloseET, Phase: UsSessionAfter},
	{Start: usAfterCloseET, End: hms(24, 0, 0), Phase: UsSessionDaytime, TradingDateOffset: 1},
}}

func usSessionCode(secOfDayET int) string {
	if window, ok := usWindows.lookupLocal("", secOfDayET); ok {
		return window.Phase
	}
	return UsSessionClosed
}

// usTradingDate 는 현지 달력일 + 자정 기준 초에서 **거래일**을 구한다.
//
// 야간(20:00 ET~)은 익일 거래일에 속한다 — ET 월요일 21:00 과 화요일 01:00 은 같은
// 주간거래 세션이라, 거래일이 갈리면 시계열이 자정에서 두 조각 난다.
// 달력 연산뿐이라 UTC 로 계산해도 안전하다(오프셋·DST 무관).
func usTradingDate(y, mo, d, secOfDayET int) time.Time {
	base := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
	if window, ok := usWindows.lookupLocal(base.Format("2006-01-02"), secOfDayET); ok {
		return base.AddDate(0, 0, window.TradingDateOffset)
	}
	return base
}

// usSessionFromLocal은 프레임의 ET 원문 순간을 날짜별 WTS 창에 투영한다.
// 날짜·산출물·계약이 없거나 손상되면 unknown이며 평일 시간표로 돌아가지 않는다.
func usSessionFromLocal(etDate, etTime string) (sessionStamp, bool) {
	st := sessionStamp{Code: "unknown", TZ: tzNewYork}
	secs, ok := parseHHMMSS(etTime)
	if !ok {
		return st, false
	}
	y, mo, d, ok := parseYYYYMMDD(etDate)
	if !ok || nyLoc == nil {
		return st, false
	}
	at := time.Date(y, time.Month(mo), d, secs/3600, secs/60%60, secs%60, 0, nyLoc)
	if at.Format("20060102") != strings.TrimSpace(etDate) {
		return st, false
	}
	p := handlers.ProjectMarketSession(usCalendar, "us", at)
	if v, ok := p.Venues["regular"]; ok && v.State != "Unknown" {
		st.Code = v.Phase
		st.Label = usSessionLabel(st.Code)
	}
	return st, true
}

// usSessionFromFrame 은 LS 해외 프레임(GSC 체결 / GSH 호가)에서 현지 날짜·시각을
// 뽑아 세션을 판정한다. 체결은 ovsdate/trdtm, 호가는 loctime(날짜 없음)이다.
//
// 현지 날짜·시각을 읽을 수 없으면 라벨 없이 unknown으로 둔다. 그래야 소비자가
// "이 틱의 세션은 알 수 없음"과 "마감"을 구분할 수 있다. TZ 는 그대로 채운다 —
// 존은 종목 성격에서 확정되므로 시각 파싱과 무관하다.
func usSessionFromFrame(body map[string]any) sessionStamp {
	raw, ok := pickField(body, []string{"trdtm", "loctime"})
	if !ok {
		return sessionStamp{Code: "unknown", TZ: tzNewYork}
	}
	date, _ := pickField(body, []string{"ovsdate"})
	st, _ := usSessionFromLocal(date, raw)
	return st
}

// nyLoc 은 호가 날짜 파생에만 쓰는 ET 존이다. 로드에 실패하면 nil 로 두고 호출부가
// 날짜를 **생략**한다 — UTC 로 조용히 떨어져 하루 어긋난 날짜를 싣느니 없는 게 낫다
// (게이트웨이는 date 가 비면 recv_ts 신선도로 폴백한다).
var nyLoc = func() *time.Location {
	loc, err := time.LoadLocation(tzNewYork)
	if err != nil {
		return nil
	}
	return loc
}()

// usLocalDateForFrameTime 은 호가(GSH) 프레임의 현지 시각 문자열과 **짝이 맞는**
// ET 달력일(YYYYMMDD)을 돌려준다. 오직 호가 전용이다 — 체결(GSC)은 ovsdate 를
// 직접 주므로 이 함수를 타지 않는다.
//
// 왜 수신 시각의 달력일을 그대로 쓰지 않는가:
//
//	GSH 응답에는 날짜 필드가 아예 없고 loctime("HHMMSS")만 있다. 종전에는 날짜를
//	time.Now() 의 ET 달력일로 뽑았는데, 그러면 한 스냅샷 안에서 **date 는 수신
//	시각, hotime 은 프레임 시각**이라는 두 기준이 섞인다. ET 자정을 걸친 중계
//	지연 한 번이면 존재하지 않는 순간이 만들어진다 — loctime=235959 프레임이 ET
//	익일 00:00:00.3 에 도착하면 (20260811, 235959) 가 되고, 게이트웨이
//	(ussession.FromLocal)는 235959 를 주간거래로 읽어 거래일을 하루 더 밀어
//	2026-08-12 로 판정한다. 같은 순간의 TradingDateAt(now)=2026-08-11 과 어긋나
//	**당일 호가가 통째로 present:false 로 비워졌다**.
//
// 그래서 날짜를 프레임 시각 기준으로 되돌린다: 프레임 시각과 수신 시각의 ET
// 벽시계 차이가 12시간을 넘으면 자정을 넘긴 것으로 보고 전일/익일로 보정한다
// (= 프레임 시각을 그 수신 시각에서 **가장 가까운 순간**으로 해석한다). 정상
// 지연이 초 단위인 피드에서 이 규칙은 항상 실제 프레임 날짜를 고른다. 12시간을
// 넘게 지연된 프레임은 어차피 어떤 규칙으로도 복원할 수 없다.
//
// 시각을 못 읽으면 날짜도 만들지 않는다(빈 문자열). 근거가 다른 두 값을 짝지어
// 싣느니 게이트웨이가 recv_ts 신선도로 폴백하는 편이 정직하다.
func usLocalDateForFrameTime(recv time.Time, localTime string) string {
	if nyLoc == nil {
		return ""
	}
	frameSecs, ok := parseHHMMSS(localTime)
	if !ok {
		return ""
	}
	et := recv.In(nyLoc)
	recvSecs := et.Hour()*3600 + et.Minute()*60 + et.Second()
	switch delta := frameSecs - recvSecs; {
	case delta > 12*3600:
		// 프레임 시각이 수신 벽시계보다 한참 앞선다 → 전일 늦은 시각 프레임이
		// 자정을 넘겨 도착한 것이다.
		et = et.AddDate(0, 0, -1)
	case delta < -12*3600:
		// 반대 방향. 우리 시계가 프레임보다 뒤처져 아직 전일인 경우로, 대칭으로
		// 보정한다(둘 중 어느 쪽이든 date/hotime 이 같은 순간을 가리키게 된다).
		et = et.AddDate(0, 0, 1)
	}
	return et.Format("20060102")
}

// parseYYYYMMDD 는 "YYYYMMDD" 를 연/월/일로 쪼갠다.
func parseYYYYMMDD(raw string) (y, mo, d int, ok bool) {
	s := strings.TrimSpace(raw)
	if len(s) != 8 {
		return 0, 0, 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, 0, 0, false
		}
	}
	y, _ = strconv.Atoi(s[0:4])
	mo, _ = strconv.Atoi(s[4:6])
	d, _ = strconv.Atoi(s[6:8])
	if y < 1970 || mo < 1 || mo > 12 || d < 1 || d > 31 {
		return 0, 0, 0, false
	}
	return y, mo, d, true
}

// parseHHMMSS 는 LS 시각 필드("HHMMSS", 길이 6)를 자정 기준 초로 바꾼다.
// 길이/범위가 어긋나면 실패를 돌려준다 — 잘못된 시각으로 세션을 찍느니 비우는 게 낫다.
func parseHHMMSS(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if len(s) != 6 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	h, m, sec := n/10000, (n/100)%100, n%100
	if h > 23 || m > 59 || sec > 59 {
		return 0, false
	}
	return h*3600 + m*60 + sec, true
}

// frameInstantKST 는 해외 체결 프레임의 **한국 날짜·시각**(kordate/kortm)을 절대 시각
// (epoch)으로 되돌린다.
//
// 현지 쌍이 아니라 한국 쌍을 쓰는 이유: KST 는 서머타임이 없어 고정 오프셋 +9h 로
// 환산해도 값이 **무조건 정확**하다. ET 로 하려면 tzdata + DST 분기가 필요하다.
// 즉 이 파이프라인은 두 쌍을 각각 다른 용도로 쓴다 —
//
//	절대 시각(봉 버킷) ← kordate/kortm (KST, DST 없음)
//	세션 판정          ← ovsdate/trdtm (ET 벽시계, 비교만 하면 됨)
//
// 어느 쪽도 타임존 환산 코드를 새로 만들지 않는다.
//
// 국장 체결 프레임에는 날짜 필드가 없으므로(chetime 만) 여기서 항상 실패하고,
// 호출부는 종전대로 수신 시각을 쓴다 — 국장 동작 불변.
func frameInstantKST(korDate, korTime string) (time.Time, bool) {
	y, mo, d, ok := parseYYYYMMDD(korDate)
	if !ok {
		return time.Time{}, false
	}
	secs, ok := parseHHMMSS(korTime)
	if !ok {
		return time.Time{}, false
	}
	base := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, kstZone)
	return base.Add(time.Duration(secs) * time.Second), true
}
