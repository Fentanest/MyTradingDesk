package main

import (
	"testing"
	"time"
)

// 미장 세션 경계는 **ET 현지 시각**으로만 잘려야 한다. KST 고정 오프셋(+13/+14)을
// 쓰면 겨울(EST)에 한 시간씩 어긋난다 — 구 데스크의 describeUsSession 이 정확히 그
// 버그를 갖고 있었다(regularStart 만 DST 분기 없이 22:30 KST 하드코딩이라 EST 기간
// 5개월 동안 정규장이 08:30 ET 에 열린 것으로 판정됐다). 여기 값은 전부 ET 라
// 그 실패 모드가 원천적으로 없다.
func TestUsSessionCodeBoundaries(t *testing.T) {
	cases := []struct {
		hhmmss string
		want   string
	}{
		{"000000", UsSessionDaytime},   // 자정 — 전날 20:00 에 시작한 주간거래의 뒷부분
		{"035959", UsSessionDaytime},   // 프리마켓 1초 전
		{"040000", UsSessionPremarket}, // 프리마켓 개시
		{"092959", UsSessionPremarket}, // 정규장 1초 전
		{"093000", UsSessionRegular},   // 정규장 개시
		{"155959", UsSessionRegular},   // 정규장 마지막 초
		{"160000", UsSessionAfter},     // 애프터 개시
		{"195959", UsSessionAfter},     // 애프터 마지막 초
		{"200000", UsSessionDaytime},   // 주간거래 개시
		{"235959", UsSessionDaytime},
	}
	for _, c := range cases {
		secs, ok := parseHHMMSS(c.hhmmss)
		if !ok {
			t.Fatalf("parseHHMMSS(%q) 실패", c.hhmmss)
		}
		if got := usSessionCode(secs); got != c.want {
			t.Errorf("trdtm %s -> %q, want %q", c.hhmmss, got, c.want)
		}
	}
}

// 세션 판정이 **계절에 의존하지 않는다**는 것이 서머타임 환산을 안 만드는 근거다.
// 같은 현지 시각이면 한여름(EDT)이든 한겨울(EST)이든 같은 세션이어야 한다.
//
// 날짜 자체는 무관하지 않다 — 주말은 거래일 기준으로 닫힌다(계약본 규약). 그래서
// 평일만 고른다: 2026-01-15(목) / 03-06(금) / 08-07(금) / 11-02(월).
// 03-06 은 EST, 08-07 은 EDT, 11-02 는 DST 해제 직후 EST 다.
func TestUsSessionIsIndependentOfSeasonAndDST(t *testing.T) {
	for _, date := range []string{"20260115", "20260306", "20260807", "20261102"} {
		body := map[string]any{"ovsdate": date, "trdtm": "093000"}
		if got := usSessionFromFrame(body); got.Code != UsSessionRegular {
			t.Fatalf("%s 09:30 ET -> %q, want regular (계절에 따라 갈리면 안 된다)", date, got.Code)
		}
	}
}

// ★ 겨울 회귀 고정: KST 22:30 = ET 08:30(EST). 종전 KST 표는 여기서 정규장이라
// 했지만 실제로는 프리마켓이다(regularStart 만 DST 분기 없이 하드코딩된 결과).
func TestUsSessionWinterRegressionEightThirtyIsPremarket(t *testing.T) {
	body := map[string]any{"ovsdate": "20260306", "trdtm": "083000"}
	if got := usSessionFromFrame(body); got.Code != UsSessionPremarket {
		t.Fatalf("EST 08:30 ET -> %q, want premarket", got.Code)
	}
}

// 주말은 **거래일** 기준으로 닫힌다. 금요일 20:00 은 거래일이 토요일이라 닫히고,
// 일요일 20:00 은 거래일이 월요일이라 열린다(= 한국 월요일 오전 주간거래).
func TestUsSessionWeekendUsesTradingDate(t *testing.T) {
	fri := usSessionFromFrame(map[string]any{"ovsdate": "20260807", "trdtm": "200000"})
	if fri.Code != UsSessionClosed {
		t.Fatalf("금요일 20:00 ET -> %q, want closed", fri.Code)
	}
	sun := usSessionFromFrame(map[string]any{"ovsdate": "20260809", "trdtm": "200000"})
	if sun.Code != UsSessionDaytime {
		t.Fatalf("일요일 20:00 ET -> %q, want daytime (한국 월요일 주간거래)", sun.Code)
	}
}

// 현지 시각을 읽을 수 없으면 **지어내지 않는다**. 존은 종목 성격에서 확정되므로 남긴다.
func TestUsSessionRefusesToGuessWithoutLocalTime(t *testing.T) {
	for _, body := range []map[string]any{
		{},
		{"trdtm": ""},
		{"trdtm": "9301"},    // 길이 부족
		{"trdtm": "0930170"}, // 길이 초과
		{"trdtm": "25:00"},
		{"trdtm": "997700"}, // 범위 밖
		{"trdtm": "09301a"},
	} {
		got := usSessionFromFrame(body)
		if got.Code != "unknown" || got.Label != "" {
			t.Fatalf("body %+v -> 세션을 지어냈다: %+v", body, got)
		}
		if got.TZ != tzNewYork {
			t.Fatalf("body %+v -> tz 가 비었다: %+v", body, got)
		}
	}
}

// ★ 회귀 방지의 핵심: 미장 틱에 국장 세션 라벨이 박히면 안 된다.
//
// 실측(2026-08-08) md:last:AAPL 은 session="휴장"(KRX 기준 전역 라벨)이었다. 한국이
// 휴장인 새벽이 미장에는 정규장 한복판이라, 전역 라벨을 그대로 복사하면 미장 세션이
// 통째로 거짓이 된다(CLAUDE.md 12).
func TestOverseasTickNeverCarriesDomesticSessionLabel(t *testing.T) {
	// 한국 시각으로는 "휴장"인 순간. 같은 순간 ET 는 14:30 = 미장 정규장이다.
	sh := &Shard{sessionLabel: func() string { return "휴장" }}
	frame := map[string]any{
		"symbol": "AAPL", "price": "313.0400",
		"ovsdate": "20260807", "trdtm": "143000",
		"kordate": "20260808", "kortm": "033000",
	}

	sess := sh.tickSession(overseasTradeTR, frame)
	if sess.Label == "휴장" || sess.Code == "holiday" {
		t.Fatalf("미장 틱이 국장 라벨을 받았다: %+v", sess)
	}
	if sess.Code != UsSessionRegular || sess.Label != "정규장" || sess.TZ != tzNewYork {
		t.Fatalf("미장 세션 오판: %+v", sess)
	}

	// 같은 샤드의 국장 프레임은 종전 그대로 전역 라벨을 쓴다(국장 동작 불변).
	dom := sh.tickSession("US3", map[string]any{"shcode": "005930", "chetime": "093000"})
	if dom.Label != "휴장" || dom.Code != "holiday" || dom.TZ != tzSeoul {
		t.Fatalf("국장 세션이 바뀌었다: %+v", dom)
	}
}

// 국장 라벨 -> 코드 매핑은 **라벨을 바꾸지 않고** 코드만 파생시킨다.
func TestKrSessionStampKeepsLabelAndAddsCode(t *testing.T) {
	cases := map[string]string{
		"본장": "regular", "동시호가": "auction", "프리장": "nxt_pre",
		"장후시간외": "krx_post_offhours", "애프터장": "nxt_after",
		"장마감": "closed", "휴장": "holiday",
	}
	for label, wantCode := range cases {
		got := krSessionStamp(label)
		if got.Label != label {
			t.Errorf("라벨이 바뀌었다: %q -> %q", label, got.Label)
		}
		if got.Code != wantCode {
			t.Errorf("%q code=%q want %q", label, got.Code, wantCode)
		}
		if got.TZ != tzSeoul {
			t.Errorf("%q tz=%q want %q", label, got.TZ, tzSeoul)
		}
	}
	// 매핑에 없는 라벨은 코드를 지어내지 않는다.
	if got := krSessionStamp("알수없음"); got.Code != "" {
		t.Errorf("미상 라벨에 코드를 지어냈다: %+v", got)
	}
}

// 스냅샷에 현지 날짜·시각이 실제로 실려야 한다(요구사항 1). date 는 KST 기준을
// 유지하되 출처가 프레임의 kordate 여야 한다 — 수신 시각이 아니다.
func TestNormalizeTradeCarriesLocalAndKoreanClocks(t *testing.T) {
	body := map[string]any{
		"symbol": "AAPL", "price": "313.0400", "trdq": "1", "totq": "3494816",
		"ovsdate": "20260807", "trdtm": "175952",
		"kordate": "20260808", "kortm": "065952",
	}
	snap := normalizeTrade("AAPL", "us-nasdaq", body, usSessionFromFrame(body), "unified")

	// 버스 규약: date/trade_time 은 **그 시장의 현지 벽시계**다.
	// 종전에는 date=KST now(20260808) + trade_time=ET(175952) 라, 둘을 붙이면
	// 실제 체결(2026-08-07 17:59:52 EDT)보다 하루 앞선 순간이 만들어졌다.
	if snap["date"] != "20260807" {
		t.Fatalf("date=%q want 20260807(ovsdate·현지) — KST 를 현지인 척 실으면 하루 어긋난다", snap["date"])
	}
	if snap["trade_time"] != "175952" {
		t.Fatalf("trade_time=%q want 175952(현지)", snap["trade_time"])
	}
	if snap["tz"] != tzNewYork {
		t.Fatalf("tz=%q — 소비자가 존을 추측하게 된다", snap["tz"])
	}
	// 절대 시각 환산용 한국 쌍(KST, DST 없음)도 함께 실린다.
	if snap["kor_date"] != "20260808" || snap["kor_time"] != "065952" {
		t.Fatalf("한국 쌍 유실: %+v", snap)
	}
	// ET 17:59 는 애프터마켓이다.
	if snap["session_code"] != UsSessionAfter || snap["session"] != "애프터마켓" {
		t.Fatalf("세션 오판: %+v", snap)
	}
}

// 국장 스냅샷은 한 필드도 달라지면 안 된다(신규 필드 추가만 허용).
func TestNormalizeTradeDomesticUnchanged(t *testing.T) {
	body := map[string]any{"shcode": "005930", "price": "302500", "chetime": "093017", "cvolume": "5"}
	snap := normalizeTrade("005930", "kospi", body, krSessionStamp("본장"), "unified")

	if snap["session"] != "본장" {
		t.Fatalf("국장 라벨이 바뀌었다: %q", snap["session"])
	}
	if snap["trade_time"] != "093017" {
		t.Fatalf("국장 체결시각이 바뀌었다: %q", snap["trade_time"])
	}
	if snap["date"] != investorTradeDate(time.Now()) {
		t.Fatalf("국장 date 는 KST now 여야 한다: %q", snap["date"])
	}
	if snap["tz"] != tzSeoul {
		t.Fatalf("국장 tz=%q want %q", snap["tz"], tzSeoul)
	}
	// 국장은 현지=KST 라 date/trade_time 과 같은 값이다 — 중복이므로 싣지 않는다.
	for _, f := range []string{"kor_date", "kor_time"} {
		if _, ok := snap[f]; ok {
			t.Fatalf("국장 스냅샷에 해외 전용 필드 %q 가 생겼다", f)
		}
	}
}

// 봉의 분 버킷은 **프레임 시각**에서 나와야 한다. kordate/kortm 은 KST 라 고정
// 오프셋 +9h 로 절대 시각이 정확히 나온다(서머타임 없음 → tzdata 불필요).
func TestFrameInstantKSTDrivesMinuteBucket(t *testing.T) {
	// ET 2026-08-07 17:59:52 = KST 2026-08-08 06:59:52
	got, ok := frameInstantKST("20260808", "065952")
	if !ok {
		t.Fatal("frameInstantKST 실패")
	}
	want := time.Date(2026, 8, 8, 6, 59, 52, 0, kstZone)
	if !got.Equal(want) {
		t.Fatalf("frameInstantKST = %s, want %s", got, want)
	}
	// 분 버킷은 초를 버린 06:59 여야 한다.
	if bucket, wantBucket := minuteTsKST(got), time.Date(2026, 8, 8, 6, 59, 0, 0, kstZone).Unix(); bucket != wantBucket {
		t.Fatalf("분 버킷 %d want %d", bucket, wantBucket)
	}
}

// 국장 프레임에는 날짜가 없어(chetime 만) 항상 실패해야 한다 — 호출부가 종전대로
// 수신 시각을 쓰게 되어 국장 동작이 불변이다.
func TestFrameInstantKSTFailsWithoutFrameDate(t *testing.T) {
	for _, c := range [][2]string{
		{"", "093017"}, {"20260808", ""}, {"2026080", "093017"},
		{"20260808", "9301"}, {"abcdefgh", "093017"}, {"20261308", "093017"},
	} {
		if _, ok := frameInstantKST(c[0], c[1]); ok {
			t.Fatalf("frameInstantKST(%q,%q) 가 성공했다 — 국장 경로가 오염된다", c[0], c[1])
		}
	}
}

// ── 호가 date 는 hotime 과 같은 근거에서 나와야 한다 ────────────────────────

// frameInstantET 는 (ET 달력일, ET 시각) 쌍을 절대 시각으로 되돌리는 **테스트 전용**
// 헬퍼다. "한 스냅샷의 date 와 시각이 같은 순간을 가리키는가"를 검사하려면 그 쌍을
// 실제로 붙여 봐야 한다.
func frameInstantET(etDate, etTime string) (time.Time, bool) {
	if nyLoc == nil {
		return time.Time{}, false
	}
	y, mo, d, ok := parseYYYYMMDD(etDate)
	if !ok {
		return time.Time{}, false
	}
	secs, ok := parseHHMMSS(etTime)
	if !ok {
		return time.Time{}, false
	}
	return time.Date(y, time.Month(mo), d, 0, 0, 0, 0, nyLoc).Add(time.Duration(secs) * time.Second), true
}

// ★ 회귀 고정: ET 자정을 걸친 지연 프레임.
//
// 종전에는 date 를 수신 시각의 ET 달력일에서, hotime 을 프레임의 loctime 에서 뽑아
// 두 기준이 섞였다. loctime=235959 프레임이 ET 익일 00:00:00.3 에 도착하면
// (20260811, 235959) 가 되고, 게이트웨이는 235959 를 주간거래로 읽어 거래일을 하루
// 더 밀어 2026-08-12 로 판정한다 — 같은 순간의 거래일(2026-08-11)과 어긋나 당일
// 호가가 통째로 비워졌다. 이제는 프레임 시각 기준으로 전일(20260810)이 나온다.
func TestQuoteDatePairsWithFrameTimeAcrossEtMidnight(t *testing.T) {
	if nyLoc == nil {
		t.Skip("America/New_York 을 못 읽는다")
	}
	recv := time.Date(2026, 8, 11, 0, 0, 0, 300*int(time.Millisecond), nyLoc)
	if got := usLocalDateForFrameTime(recv, "235959"); got != "20260810" {
		t.Fatalf("date=%q want 20260810 — 수신 시각 달력일을 쓰면 하루 앞선다", got)
	}
	// 그 쌍은 실제로 수신 시각 직전의 순간이어야 한다(기준 혼용 판별식).
	inst, ok := frameInstantET("20260810", "235959")
	if !ok {
		t.Fatal("frameInstantET 실패")
	}
	if delta := recv.Sub(inst); delta < 0 || delta > time.Minute {
		t.Fatalf("date+hotime 이 수신 시각과 %s 어긋났다", delta)
	}
	// 그리고 두 값이 같은 거래일을 가리켜야 한다(게이트웨이 판정과 같은 규약).
	if _, _, _, ok := parseYYYYMMDD("20260810"); !ok {
		t.Fatal("전제 어긋남")
	}
	secs, _ := parseHHMMSS("235959")
	pairDay := usTradingDate(2026, 8, 10, secs).Format("2006-01-02")
	recvSecs := recv.Hour()*3600 + recv.Minute()*60 + recv.Second()
	nowDay := usTradingDate(recv.Year(), int(recv.Month()), recv.Day(), recvSecs).Format("2006-01-02")
	if pairDay != nowDay {
		t.Fatalf("호가 거래일=%s, 수신 시각 거래일=%s — 게이트웨이가 호가를 비운다", pairDay, nowDay)
	}
}

// 반대 방향(우리 시계가 프레임보다 뒤처져 아직 전일)도 대칭으로 보정한다.
func TestQuoteDateCorrectsBackwardWrap(t *testing.T) {
	if nyLoc == nil {
		t.Skip("America/New_York 을 못 읽는다")
	}
	recv := time.Date(2026, 8, 10, 23, 59, 59, 0, nyLoc)
	if got := usLocalDateForFrameTime(recv, "000001"); got != "20260811" {
		t.Fatalf("date=%q want 20260811", got)
	}
}

// 평상시(지연 초 단위)에는 수신 시각의 ET 달력일과 같아야 한다 — 이 수리가 정상
// 경로를 건드리지 않는다는 확인.
func TestQuoteDateMatchesRecvDayInSteadyState(t *testing.T) {
	if nyLoc == nil {
		t.Skip("America/New_York 을 못 읽는다")
	}
	for _, hhmmss := range []string{"040000", "093018", "155959", "200000"} {
		secs, ok := parseHHMMSS(hhmmss)
		if !ok {
			t.Fatalf("전제 어긋남: %q", hhmmss)
		}
		recv := time.Date(2026, 8, 10, 0, 0, 0, 0, nyLoc).Add(time.Duration(secs)*time.Second + 400*time.Millisecond)
		if got := usLocalDateForFrameTime(recv, hhmmss); got != "20260810" {
			t.Fatalf("loctime=%s → date=%q want 20260810", hhmmss, got)
		}
	}
}

// 시각을 못 읽으면 날짜를 **지어내지 않는다**. 근거가 다른 두 값을 짝지어 싣느니
// 게이트웨이가 recv_ts 신선도로 폴백하는 편이 정직하다.
func TestQuoteDateOmittedWhenFrameTimeUnreadable(t *testing.T) {
	for _, raw := range []string{"", "9301", "abcdef", "256000", "0930180"} {
		if got := usLocalDateForFrameTime(time.Now(), raw); got != "" {
			t.Fatalf("loctime=%q 인데 date=%q 를 지어냈다", raw, got)
		}
	}
}
