package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestW1PublicationClockPrecision(t *testing.T) {
	root := t.TempDir()
	// Ordinary successful public fixture refresh; no changed source, CSV,
	// revision switch, future verification time or transport error injection.
	now := time.Date(2026, 10, 14, 9, 0, 0, 123456789, time.UTC)
	fetch, _ := w1FixtureFetch(t)
	generation, err := wtsOfficialRefresh(context.Background(), root, fetch, now)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewWTSCalendar(root)
	if err := reader.legacyPublish(&MarketCalendarService{root: t.TempDir()}, now); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(reader.path())
	if err != nil {
		t.Fatal(err)
	}
	var doc wtsCalendarDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	c, err := wtsReadOfficialGeneration(root, doc.OfficialGeneration)
	if err != nil {
		t.Fatal(err)
	}
	_, candidateErr := reader.sessionSnapshot()
	published, err := time.Parse(time.RFC3339Nano, doc.GeneratedAt)
	if err != nil {
		t.Fatal(err)
	}
	var witness officialObject
	mismatchCount := 0
	for _, row := range doc.Entries {
		if !officialTagged(row.Entry) {
			continue
		}
		expected := wtsOfficialRow(c, row.Entry.Venue, row.Entry.Date, published)
		if !oe(row, expected) {
			mismatchCount++
			if witness == nil {
				witness = officialObject{
					"venue": row.Entry.Venue, "date": row.Entry.Date,
					"published_state": row.Entry.State, "replayed_state": expected.Entry.State,
					"last_verified_at": oo(row.Entry.Proof.Official.Entry["proof"])["last_verified_at"],
				}
			}
		}
	}
	originalClock := doc.GeneratedAt
	// Export the actual publisher bytes before the diagnostic rewrite.
	if target := os.Getenv("W1_EXPORT_ROOT"); target != "" {
		if err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			dest := filepath.Join(target, rel)
			if info.IsDir() {
				return os.MkdirAll(dest, 0755)
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(dest, b, 0644)
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Diagnostic correction changes only this temporary artifact's clock.
	// It is not a product source fix or a lower expectation.
	doc.GeneratedAt = now.UTC().Format(time.RFC3339Nano)
	if err := writeCalendarAtomic(reader.path(), doc); err != nil {
		t.Fatal(err)
	}
	_, correctedErr := NewWTSCalendar(root).sessionSnapshot()
	candidateError := ""
	if candidateErr != nil {
		candidateError = candidateErr.Error()
	}
	correctedError := ""
	if correctedErr != nil {
		correctedError = correctedErr.Error()
	}
	fmt.Printf("REVIEW_WTS_CLOCK %s\n", oj(officialObject{
		"refresh_clock": now.UTC().Format(time.RFC3339Nano), "wts_clock": originalClock,
		"official_generated_at": generation["generated_at"], "candidate_error": candidateError,
		"corrected_artifact_error": correctedError, "mismatch_count": mismatchCount,
		"witness": witness, "local_integrity_failures": len(c.localFailures),
	}))
	if correctedErr != nil {
		t.Fatalf("clock-only diagnostic failed: %v", correctedErr)
	}
	if candidateErr != nil {
		t.Fatalf("successful refresh must be readable: %v", candidateErr)
	}
	if originalClock != now.UTC().Format(time.RFC3339Nano) || mismatchCount != 0 || len(c.localFailures) != 0 {
		t.Fatal("publication clock must replay every intact official row exactly")
	}
	// The original truncated clock must still be rejected, not tolerated.
	doc.GeneratedAt = now.UTC().Format(time.RFC3339)
	if err := writeCalendarAtomic(reader.path(), doc); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWTSCalendar(root).sessionSnapshot(); err == nil {
		t.Fatal("truncated publication clock admitted")
	}
}
