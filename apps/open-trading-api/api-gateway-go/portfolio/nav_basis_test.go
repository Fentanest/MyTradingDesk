package portfolio

import (
	"bytes"
	"errors"
	"math"
	"os"
	"testing"
	"time"
)

func TestNAVBasisV3StorePreservesSameDateAndBreaksNextWrite(t *testing.T) {
	s := NewStore(t.TempDir())
	old := twrSnapshot("2026-09-01", 225)
	old.NAVBasis = "corrected_gross_v2"
	if _, _, err := s.Write(old); err != nil {
		t.Fatal(err)
	}
	path := s.path(old.Broker, old.AccountRef, old.Scope, old.LogicalDate)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	current := twrSnapshot(old.LogicalDate, 125)
	if current.NAVBasis != "corrected_gross_v3" {
		t.Fatal(current.NAVBasis)
	}
	saved, reused, err := s.Write(current)
	if err != nil || !reused || saved.NAVBasis != old.NAVBasis || *saved.NAVKRW != 225 || saved.BreakBefore {
		t.Fatal(saved, reused, err)
	}
	for i, nav := range []float64{125, 137.5} {
		saved, reused, err = s.Write(twrSnapshot([]string{"2026-09-02", "2026-09-03"}[i], nav))
		if err != nil || reused || saved.BreakBefore != (i == 0) {
			t.Fatal(saved, reused, err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("v2 bytes changed", err)
	}
	history, err := s.History(old.Broker, old.AccountRef, old.Scope)
	if err != nil || len(history) != 3 {
		t.Fatal(history, err)
	}
	points := CalculateTWR(history)
	if points[1].Reason != "nav_basis_changed" || points[1].DailyReturn != nil || points[1].CumulativeLogReturn == nil || *points[1].CumulativeLogReturn != 0 {
		t.Fatal("225 -> 125 became performance", points[1])
	}
	if points[2].DailyReturn == nil || math.Abs(*points[2].DailyReturn-.1) > 1e-12 || points[2].CumulativeLogReturn == nil || math.Abs(*points[2].CumulativeLogReturn-math.Log(1.1)) > 1e-12 {
		t.Fatal(points[2])
	}
}

func TestNAVBasisV3CaptureRecoveryAndCutoverDayCashFlow(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)
	triplet := func(date string, nav float64, basis string, flows ...CashFlow) []Snapshot {
		rows := []Snapshot{}
		for _, scope := range SnapshotScopes {
			row := twrSnapshot(date, nav, flows...)
			row.Scope = scope
			row.NAVBasis = basis
			rows = append(rows, row)
		}
		return rows
	}
	old := triplet("2026-09-01", 225, "corrected_gross_v2")
	// An interrupted old intent must remain recoverable after the binary upgrade.
	s.captureFailpoint = func(at string) error {
		if at == "scope:global" {
			return errors.New("interrupted")
		}
		return nil
	}
	if _, err := s.CaptureTriplet(old); err == nil {
		t.Fatal("missing failpoint")
	}
	path := s.capturePath(old[0].Broker, old[0].AccountRef, old[0].LogicalDate)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s = NewStore(root)
	recovered, err := s.ResumeTriplet(old[0].Broker, old[0].AccountRef, old[0].LogicalDate)
	if err != nil || recovered.NewScopes != 2 || recovered.ReusedScopes != 1 {
		t.Fatal(recovered, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("old intent rewritten", err)
	}
	if _, err = s.CaptureTriplet(triplet("2026-09-01", 125, NAVBasisCorrectedGross)); err == nil || err.Error() != "capture_input_conflict" {
		t.Fatal("same-date input replaced", err)
	}
	deposit := CashFlow{TransactionID: "cutover-deposit", Direction: "deposit", Currency: "KRW", Amount: 25, OccurredAt: time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)}
	for i, nav := range []float64{150, 165} {
		rows := triplet([]string{"2026-09-02", "2026-09-03"}[i], nav, NAVBasisCorrectedGross, deposit)
		result, err := s.CaptureTriplet(rows)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range result.Snapshots {
			if row.BreakBefore != (i == 0) {
				t.Fatal(row)
			}
		}
		// The frozen intent and scope bytes agree on retry/restart.
		result, err = s.ResumeTriplet(rows[0].Broker, rows[0].AccountRef, rows[0].LogicalDate)
		if err != nil || result.ReusedScopes != 3 {
			t.Fatal(result, err)
		}
	}
	for _, scope := range SnapshotScopes {
		history, err := s.History(old[0].Broker, old[0].AccountRef, scope)
		if err != nil {
			t.Fatal(err)
		}
		points := CalculateTWR(history)
		if points[1].Reason != "nav_basis_changed" || points[1].DailyReturn != nil || points[2].DailyReturn == nil || math.Abs(*points[2].DailyReturn-.1) > 1e-12 {
			t.Fatal(points)
		}
	}
}
