package portfolio

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func twrSnapshot(date string, nav float64, flows ...CashFlow) Snapshot {
	ts, _ := LogicalUTCDate(date)
	return Snapshot{
		FlowCoverage:  &FlowCoverage{Status: "complete", From: ts.AddDate(0, 0, -35).Format("2006-01-02"), To: ts.AddDate(0, 0, 1).Format("2006-01-02")},
		SchemaVersion: SchemaVersion, Broker: "kiwoom", AccountRef: "acct_123456789012345678901234",
		Scope: "global", LogicalDate: date, TS: ts, AsOf: ts.Add(23 * time.Hour), NAVKRW: floatPtr(nav), NAVBasis: NAVBasisCorrectedGross, CashFlows: flows,
		ExchangeRate: &ExchangeRate{MidRate: 1400}, AdjustmentStatus: "adjusted",
	}
}

func TestTWRBreakBeforeResetsChainAtCorrectedNAVBasis(t *testing.T) {
	first := twrSnapshot("2026-09-01", 100)
	cutover := twrSnapshot("2026-09-02", 200)
	cutover.BreakBefore = true
	next := twrSnapshot("2026-09-03", 220)
	points := CalculateTWR([]Snapshot{first, cutover, next})
	if points[1].Status != "unavailable" || points[1].Reason != "nav_basis_changed" || points[1].DailyReturn != nil || points[1].CumulativeLogReturn == nil || *points[1].CumulativeLogReturn != 0 {
		t.Fatalf("cutover point=%#v", points[1])
	}
	if points[2].DailyReturn == nil || math.Abs(*points[2].DailyReturn-0.1) > 1e-12 || points[2].CumulativeLogReturn == nil || math.Abs(*points[2].CumulativeLogReturn-math.Log(1.1)) > 1e-12 {
		t.Fatalf("post-cutover point=%#v", points[2])
	}
}

func TestTWRUsesAsymmetricDepositAndWithdrawalWithoutNetting(t *testing.T) {
	deposit := CashFlow{Direction: "deposit", Currency: "KRW", Amount: 20, OccurredAt: time.Date(2026, 9, 2, 10, 0, 0, 0, time.UTC)}
	withdrawal := CashFlow{Direction: "withdrawal", Currency: "KRW", Amount: 10, OccurredAt: time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)}
	points := CalculateTWR([]Snapshot{
		twrSnapshot("2026-09-01", 100),
		twrSnapshot("2026-09-02", 122, deposit, withdrawal),
	})
	want := (122.0+10.0)/(100.0+20.0) - 1
	if points[1].DailyReturn == nil || math.Abs(*points[1].DailyReturn-want) > 1e-12 {
		t.Fatalf("daily return=%v want=%v", points[1].DailyReturn, want)
	}
	if points[1].DailyLogReturn == nil || math.Abs(*points[1].DailyLogReturn-math.Log1p(want)) > 1e-12 {
		t.Fatalf("log return=%v", points[1].DailyLogReturn)
	}
}

func TestTWRRepeatedTransactionRangeAppliesFlowOnce(t *testing.T) {
	flow := CashFlow{TransactionID: "same-row", Direction: "deposit", Currency: "KRW", Amount: 10, OccurredAt: time.Date(2026, 9, 2, 10, 0, 0, 0, time.UTC)}
	points := CalculateTWR([]Snapshot{
		twrSnapshot("2026-09-01", 100),
		twrSnapshot("2026-09-02", 110, flow),
		twrSnapshot("2026-09-03", 121, flow),
	})
	if points[1].DailyReturn == nil || math.Abs(*points[1].DailyReturn) > 1e-12 {
		t.Fatalf("deposit day=%#v", points[1])
	}
	if points[2].DailyReturn == nil || math.Abs(*points[2].DailyReturn-0.1) > 1e-12 {
		t.Fatalf("repeated row counted twice: %#v", points[2])
	}
}

func TestTWRBoundaryValuesAreUnavailableAndNeverInfinite(t *testing.T) {
	zeroDenominator := CalculateTWR([]Snapshot{twrSnapshot("2026-09-01", 0), twrSnapshot("2026-09-02", 10)})
	if zeroDenominator[1].Status != "unavailable" || zeroDenominator[1].Reason != "non_positive_denominator" {
		t.Fatalf("zero denominator = %#v", zeroDenominator[1])
	}
	minusOne := CalculateTWR([]Snapshot{twrSnapshot("2026-09-01", 100), twrSnapshot("2026-09-02", 0)})
	if minusOne[1].Status != "unavailable" || minusOne[1].Reason != "return_out_of_domain" {
		t.Fatalf("r=-1 = %#v", minusOne[1])
	}
}

func TestTWRDoesNotReconstructBeforeFirstSnapshot(t *testing.T) {
	points := CalculateTWR([]Snapshot{twrSnapshot("2026-09-02", 100)})
	if len(points) != 1 || points[0].Status != "unavailable" || points[0].Reason != "no_prior_snapshot" || points[0].DailyLogReturn != nil {
		t.Fatalf("first point = %#v", points)
	}
}

func TestW6TWRNullNAVBreaksThenResumesWithActualAmounts(t *testing.T) {
	for _, withFlows := range []bool{false, true} {
		t.Run(map[bool]string{false: "no_flows", true: "deposit_and_withdrawal"}[withFlows], func(t *testing.T) {
			rows := []Snapshot{twrSnapshot("2026-11-02", 100), twrSnapshot("2026-11-03", 0), twrSnapshot("2026-11-04", 110), twrSnapshot("2026-11-05", 121)}
			rows[1].NAVKRW = nil
			if withFlows {
				rows[3].NAVKRW = floatPtr(133)
				rows[3].CashFlows = []CashFlow{
					{Direction: "deposit", Currency: "KRW", Amount: 20, OccurredAt: rows[3].TS.Add(10 * time.Hour)},
					{Direction: "withdrawal", Currency: "KRW", Amount: 10, OccurredAt: rows[3].TS.Add(12 * time.Hour)},
				}
			}
			points := CalculateTWR(rows)
			if len(points) != 4 {
				t.Fatal(points)
			}
			for _, i := range []int{1, 2} {
				if points[i].Status != "unavailable" || points[i].Reason != "valuation_unavailable" || points[i].DailyReturn != nil || points[i].DailyLogReturn != nil || points[i].CumulativeLogReturn != nil {
					t.Fatalf("null boundary %d: %+v", i, points[i])
				}
			}
			if points[3].Status != "available" || points[3].DailyReturn == nil || math.Abs(*points[3].DailyReturn-0.1) > 1e-12 || points[3].CumulativeLogReturn == nil || math.Abs(*points[3].CumulativeLogReturn-math.Log(1.1)) > 1e-12 {
				t.Fatal(points[3])
			}
			raw, err := json.Marshal(points)
			var wire []map[string]any
			if err != nil || json.Unmarshal(raw, &wire) != nil {
				t.Fatal(string(raw), err)
			}
			if wire[0]["nav_krw"] != float64(100) || wire[1]["nav_krw"] != nil || wire[2]["nav_krw"] != float64(110) || wire[3]["nav_krw"] != *rows[3].NAVKRW {
				t.Fatalf("actual/null NAV lost: %s", raw)
			}
		})
	}
}
