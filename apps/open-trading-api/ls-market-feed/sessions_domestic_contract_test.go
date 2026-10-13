package main

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

// 국장 세션 계약은 숫자 경계를 boundaries에 한 번만 두고, venue/desk
// projection은 경계 이름을 참조한다. 파일이나 참조가 끊기면 skip하지 않는다.
const domesticSessionContractPath = "../contracts/domestic-session-contract.json"

type domesticPhaseWindow struct {
	Phase         string `json:"phase"`
	StartBoundary string `json:"start_boundary"`
	EndBoundary   string `json:"end_boundary"`
}

type domesticDeskWindow struct {
	Code           string `json:"code"`
	StartBoundary  string `json:"start_boundary"`
	EndBoundary    string `json:"end_boundary"`
	RegularOpen    bool   `json:"regular_open"`
	Tradeable      bool   `json:"tradeable"`
	OrderEntryOnly bool   `json:"order_entry_only"`
	ExecutionOpen  bool   `json:"execution_open"`
}

type domesticSessionContract struct {
	Version         int            `json:"version"`
	Timezone        string         `json:"timezone"`
	Boundaries      map[string]int `json:"boundaries"`
	OfficialWindows struct {
		Krx []json.RawMessage `json:"krx"`
		Nxt []json.RawMessage `json:"nxt"`
	} `json:"official_windows"`
	Projections struct {
		VenuePhaseWindows struct {
			Krx []domesticPhaseWindow `json:"krx"`
			Nxt []domesticPhaseWindow `json:"nxt"`
		} `json:"venue_phase_windows"`
		DeskWindows []domesticDeskWindow `json:"desk_windows"`
	} `json:"projections"`
	RequiredBoundaryProbes []string `json:"required_boundary_probes"`
}

func loadDomesticSessionContract(t *testing.T) domesticSessionContract {
	t.Helper()
	raw, err := os.ReadFile(domesticSessionContractPath)
	if err != nil {
		t.Fatalf("국장 계약본을 읽을 수 없다 (%s): %v", domesticSessionContractPath, err)
	}
	var contract domesticSessionContract
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("국장 계약본 JSON 파싱 실패: %v", err)
	}
	if contract.Version != 3 || len(contract.Boundaries) == 0 ||
		len(contract.OfficialWindows.Krx) == 0 || len(contract.OfficialWindows.Nxt) == 0 ||
		len(contract.Projections.VenuePhaseWindows.Krx) == 0 ||
		len(contract.Projections.VenuePhaseWindows.Nxt) == 0 ||
		len(contract.Projections.DeskWindows) == 0 || len(contract.RequiredBoundaryProbes) == 0 {
		t.Fatal("국장 계약본 v2가 비었다")
	}
	return contract
}

func contractBoundary(t *testing.T, contract domesticSessionContract, name string) int {
	t.Helper()
	second, ok := contract.Boundaries[name]
	if !ok {
		t.Fatalf("계약 경계 %q가 없다", name)
	}
	return second
}

func phaseFromContract(t *testing.T, second int, contract domesticSessionContract, windows []domesticPhaseWindow) string {
	t.Helper()
	for _, window := range windows {
		start := contractBoundary(t, contract, window.StartBoundary)
		end := contractBoundary(t, contract, window.EndBoundary)
		if start <= second && second < end {
			return window.Phase
		}
	}
	return "closed"
}

func deskFromContract(t *testing.T, second int, contract domesticSessionContract) domesticDeskWindow {
	t.Helper()
	for _, window := range contract.Projections.DeskWindows {
		start := contractBoundary(t, contract, window.StartBoundary)
		end := contractBoundary(t, contract, window.EndBoundary)
		if start <= second && second < end {
			return window
		}
	}
	t.Fatalf("desk projection이 %d초를 덮지 않는다", second)
	return domesticDeskWindow{}
}

func assertDomesticSecondMatchesContract(t *testing.T, contract domesticSessionContract, second int) {
	t.Helper()
	loc := kstLoc(t)
	at := time.Date(2026, 9, 14, 0, 0, second, 0, loc)
	got := DetectSession(at, loc, nil)
	wantDesk := deskFromContract(t, second, contract)
	if got.KrxPhase != phaseFromContract(t, second, contract, contract.Projections.VenuePhaseWindows.Krx) ||
		got.NxtPhase != phaseFromContract(t, second, contract, contract.Projections.VenuePhaseWindows.Nxt) ||
		got.RegularOpen != wantDesk.RegularOpen || got.Tradeable != wantDesk.Tradeable ||
		got.OrderEntryOnly != wantDesk.OrderEntryOnly || got.ExecutionOpen != wantDesk.ExecutionOpen {
		t.Fatalf("second=%d got=%+v contract_desk=%+v", second, got, wantDesk)
	}
}

func TestDomesticSecondProjectionsMatchContract(t *testing.T) {
	contract := loadDomesticSessionContract(t)
	if contract.Timezone != "Asia/Seoul" {
		t.Fatalf("timezone=%q, want Asia/Seoul", contract.Timezone)
	}
	for second := 0; second < 24*60*60; second++ {
		assertDomesticSecondMatchesContract(t, contract, second)
	}
}

func TestDomesticRequiredBoundariesPlusMinusOneSecond(t *testing.T) {
	contract := loadDomesticSessionContract(t)
	for _, name := range contract.RequiredBoundaryProbes {
		boundary := contractBoundary(t, contract, name)
		for _, offset := range []int{-1, 0, 1} {
			t.Run(fmt.Sprintf("%s%+d", name, offset), func(t *testing.T) {
				assertDomesticSecondMatchesContract(t, contract, boundary+offset)
			})
		}
	}
}

func TestDomesticSessionLabelsAcrossAftermarketEffectiveDate(t *testing.T) {
	loc := kstLoc(t)
	cases := []struct {
		date  string
		time  string
		label string
	}{
		{"2026-09-11", "15:29:59", "동시호가"},
		{"2026-09-11", "15:30:00", "종가매매·애프터접수"},
		{"2026-09-11", "15:30:01", "종가매매·애프터접수"},
		{"2026-09-11", "15:39:59", "종가매매·애프터접수"},
		{"2026-09-11", "15:40:00", "장후시간외"},
		{"2026-09-11", "15:40:01", "장후시간외"},
		{"2026-09-11", "15:59:59", "장후시간외"},
		{"2026-09-11", "16:00:00", "장후시간외"},
		{"2026-09-11", "16:00:01", "장후시간외"},
		{"2026-09-11", "19:59:59", "애프터장"},
		{"2026-09-11", "20:00:00", "장마감"},
		{"2026-09-11", "20:00:01", "장마감"},
		{"2026-09-14", "15:29:59", "동시호가"},
		{"2026-09-14", "15:30:00", "종가매매·애프터접수"},
		{"2026-09-14", "15:30:01", "종가매매·애프터접수"},
		{"2026-09-14", "15:39:59", "종가매매·애프터접수"},
		{"2026-09-14", "15:40:00", "장후시간외"},
		{"2026-09-14", "15:40:01", "장후시간외"},
		{"2026-09-14", "15:59:59", "장후시간외"},
		{"2026-09-14", "16:00:00", "KRX + NXT 애프터마켓"},
		{"2026-09-14", "16:00:01", "KRX + NXT 애프터마켓"},
		{"2026-09-14", "19:59:59", "KRX + NXT 애프터마켓"},
		{"2026-09-14", "20:00:00", "장마감"},
		{"2026-09-14", "20:00:01", "장마감"},
	}
	for _, tc := range cases {
		t.Run(tc.date+"_"+tc.time, func(t *testing.T) {
			at, err := time.ParseInLocation("2006-01-02 15:04:05", tc.date+" "+tc.time, loc)
			if err != nil {
				t.Fatal(err)
			}
			if got := DetectSession(at, loc, nil).Label; got != tc.label {
				t.Fatalf("Label=%q, want %q", got, tc.label)
			}
		})
	}
}
