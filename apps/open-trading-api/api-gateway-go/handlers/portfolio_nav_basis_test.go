package handlers

import (
	p "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"math"
	"testing"
	"time"
)

func TestNAVBasisV3PartialAccountCutoverResetsPublicPeriods(t *testing.T) {
	store := p.NewStore(t.TempDir())
	dates := []string{"2025-12-31", "2026-01-01", "2026-01-02", "2026-01-03"}
	navs := [][]float64{{225, 225}, {125, 225}, {137.5, 125}, {151.25, 137.5}}
	days := []p.CaptureDayState{}
	histories := []p.SnapshotHistory{{Broker: "kis", AccountRef: t4Refs[0]}, {Broker: "kiwoom", AccountRef: t4Refs[1]}}
	for i, date := range dates {
		ts, _ := p.LogicalUTCDate(date)
		day := p.CaptureDayState{LogicalDate: date, ConfigurationGeneration: "unchanged"}
		for j := range histories {
			h := &histories[j]
			basis := "corrected_gross_v2"
			if i > j {
				basis = p.NAVBasisCorrectedGross
			}
			row := p.Snapshot{SchemaVersion: p.SchemaVersion, Broker: h.Broker, AccountRef: h.AccountRef, Scope: "global", LogicalDate: date, TS: ts, AsOf: ts.Add(23 * time.Hour), NAVKRW: finitePortfolioPointer(navs[i][j]), NAVBasis: basis, AdjustmentStatus: "unadjusted"}
			saved, _, err := store.Write(row)
			if err != nil {
				t.Fatal(err)
			}
			h.Snapshots = append(h.Snapshots, saved)
			reg := p.Registration{Broker: h.Broker, AccountRef: h.AccountRef}
			day.Expected = append(day.Expected, reg)
			day.Accounts = append(day.Accounts, p.CaptureAccountState{Registration: reg, PerformanceSnapshot: &saved})
		}
		days = append(days, day)
		for _, result := range []publicPortfolioPerformance{projectPublicPortfolioPerformance(histories), projectPublicPortfolioPerformance(nil, days)} {
			if i < 3 {
				if result.Status != "insufficient_data" || len(result.Curve) != 1 || result.Curve[0].Date != date || result.Curve[0].CumulativeReturnPct != 0 || result.PeriodReturnsPct.OneDay != nil || result.PeriodReturnsPct.All != nil {
					t.Fatal(i, result)
				}
			} else {
				if result.Status != "available_unadjusted" || len(result.Curve) != 2 || result.Curve[0].Date != dates[2] || math.Abs(result.Curve[1].CumulativeReturnPct-10) > 1e-10 {
					t.Fatal(result)
				}
				for _, v := range []*float64{result.PeriodReturnsPct.OneDay, result.PeriodReturnsPct.All} {
					if v == nil || math.Abs(*v-10) > 1e-10 {
						t.Fatal(result)
					}
				}
			}
			if result.PeriodReturnsPct.YTD != nil || result.PeriodReturnsPct.OneMonth != nil {
				t.Fatal("period crossed NAV basis boundary", result)
			}
		}
	}
}
