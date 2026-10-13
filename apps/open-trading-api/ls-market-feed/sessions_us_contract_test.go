package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// 미장 세션 시간표 계약본에 이 구현을 묶는다.
//
// contracts/us-session-contract.json 이 정본이고, 게이트웨이(ussession)·프론트
// (us-session.ts)·이 피드 세 구현이 같은 파일을 읽는다. 계약본 자신이 이렇게 적고
// 있다: "구현이 하나 더 생기면(ls-market-feed sessions_us.go 등) 그 구현의 테스트도
// 이 파일을 읽게 해서 3벌째가 조용히 갈라지지 않게 한다."
//
// **파일이 없으면 skip 이 아니라 실패한다** — skip 하면 장치가 아니다.
const usSessionContractPath = "../contracts/us-session-contract.json"

type usSessionContract struct {
	Version  int    `json:"version"`
	Timezone string `json:"timezone"`
	Windows  []struct {
		Code     string `json:"code"`
		Label    string `json:"label"`
		StartMin int    `json:"start_min"`
		EndMin   int    `json:"end_min"`
	} `json:"windows"`
	Cases []struct {
		Why         string `json:"why"`
		ET          string `json:"et"`
		Code        string `json:"code"`
		TradingDate string `json:"trading_date"`
		Open        bool   `json:"open"`
	} `json:"cases"`
}

func loadUsSessionContract(t *testing.T) usSessionContract {
	t.Helper()
	raw, err := os.ReadFile(usSessionContractPath)
	if err != nil {
		t.Fatalf("계약본을 읽을 수 없다 (%s): %v — 이 파일이 세 구현을 묶는 유일한 장치라 skip 하면 안 된다", usSessionContractPath, err)
	}
	var c usSessionContract
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("계약본 파싱 실패: %v", err)
	}
	if len(c.Windows) == 0 || len(c.Cases) == 0 {
		t.Fatal("계약본이 비었다 — windows/cases 가 있어야 한다")
	}
	return c
}

// 이 파일의 ET 상수와 라벨이 계약본 windows 와 같은지.
func TestUsSessionWindowsMatchContract(t *testing.T) {
	c := loadUsSessionContract(t)
	if c.Timezone != tzNewYork {
		t.Fatalf("계약본 timezone=%q, 구현=%q", c.Timezone, tzNewYork)
	}
	for _, w := range c.Windows {
		// 창의 모든 분에서 코드/라벨이 일치해야 한다(경계 포함, 반열림).
		for min := w.StartMin; min < w.EndMin; min++ {
			if got := usSessionCode(min * 60); got != w.Code {
				t.Fatalf("ET %02d:%02d -> %q, 계약본 %q", min/60, min%60, got, w.Code)
			}
		}
		if got := usSessionLabel(w.Code); got != w.Label {
			t.Fatalf("라벨 %q -> %q, 계약본 %q", w.Code, got, w.Label)
		}
	}
}

// 계약본의 모든 케이스를 현지 시각(et) 그대로 먹여 판정을 대조한다.
// 우리는 절대 시각(instant)이 아니라 **프레임이 준 현지 벽시계**로 판정하므로
// et 컬럼이 곧 입력이다 — 타임존 변환을 타지 않는 것이 이 구현의 존재 이유다.
func TestUsSessionCasesMatchContract(t *testing.T) {
	c := loadUsSessionContract(t)
	for _, tc := range c.Cases {
		// et = "2026-08-07 03:59:00"
		parts := strings.Fields(tc.ET)
		if len(parts) != 2 {
			t.Fatalf("계약본 et 형식이 예상과 다르다: %q", tc.ET)
		}
		etDate := strings.ReplaceAll(parts[0], "-", "")
		etTime := strings.ReplaceAll(parts[1], ":", "")

		got, ok := usSessionFromLocal(etDate, etTime)
		if !ok {
			t.Fatalf("%s: usSessionFromLocal(%q,%q) 파싱 실패", tc.Why, etDate, etTime)
		}
		if got.Code != tc.Code {
			t.Errorf("%s\n  et=%s -> code=%q, 계약본 %q", tc.Why, tc.ET, got.Code, tc.Code)
		}
		wantOpen := tc.Code != UsSessionClosed
		if wantOpen != tc.Open {
			t.Errorf("%s: 계약본 자체가 모순이다(code=%q open=%v)", tc.Why, tc.Code, tc.Open)
		}
		if got.TZ != tzNewYork {
			t.Errorf("%s: tz=%q", tc.Why, got.TZ)
		}
	}
}

// 거래일 롤오버(20:00 ET 이후는 익일)도 계약본과 대조한다. 게이트웨이는 이 거래일로
// 스냅샷 신선도를 판정하므로 피드와 규약이 갈리면 미장 시세가 통째로 죽는다.
func TestUsTradingDateMatchesContract(t *testing.T) {
	c := loadUsSessionContract(t)
	for _, tc := range c.Cases {
		parts := strings.Fields(tc.ET)
		etDate := strings.ReplaceAll(parts[0], "-", "")
		etTime := strings.ReplaceAll(parts[1], ":", "")

		y, mo, d, ok := parseYYYYMMDD(etDate)
		if !ok {
			t.Fatalf("%s: 날짜 파싱 실패 %q", tc.Why, etDate)
		}
		secs, ok := parseHHMMSS(etTime)
		if !ok {
			t.Fatalf("%s: 시각 파싱 실패 %q", tc.Why, etTime)
		}
		if got := usTradingDate(y, mo, d, secs).Format("2006-01-02"); got != tc.TradingDate {
			t.Errorf("%s\n  et=%s -> 거래일 %q, 계약본 %q", tc.Why, tc.ET, got, tc.TradingDate)
		}
	}
}

// ★ 계약본이 별표로 표시한 회귀 2건이 실제로 케이스에 남아 있는지. 누가 케이스를
// 지우면 여기서 걸린다 — 한국 월요일 주간거래는 종전 구현이 통째로 누락했던 구간이다.
func TestContractStillCoversKoreanMondayDaytime(t *testing.T) {
	c := loadUsSessionContract(t)
	var found int
	for _, tc := range c.Cases {
		if strings.HasPrefix(tc.ET, "2026-08-09 2") && tc.Code == UsSessionDaytime && tc.TradingDate == "2026-08-10" {
			found++
		}
	}
	if found < 2 {
		t.Fatalf("한국 월요일 주간거래 회귀 케이스가 %d건 — 계약본에서 사라졌다", found)
	}
}
