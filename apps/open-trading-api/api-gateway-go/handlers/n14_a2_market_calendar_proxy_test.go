package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestP3GMarketCalendarArtifactPreservesUnverifiedAndTypedStatus(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer upstream.Close()
	root := t.TempDir()
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), "fixtures/wts-calendar/parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc wtsCalendarDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	path := NewWTSCalendar(root).path()
	if err := writeCalendarAtomic(path, doc); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterMarketCalendarQuery(app.Group("/api"), &Deps{DataRoot: root, RustEngine: upstream.URL})
	vectors := []struct {
		query         string
		state         string
		basis, reason string
	}{
		{"market=kr&venue=krx&date=20261005", calendarConfirmedClosed, "confirmed", "calendar_evidence"},
		{"market=US&venue=REGULAR&date=2026-11-27", calendarConfirmedOpen, "confirmed", "calendar_evidence"},
		{"market=kr&venue=nxt&date=20260102", calendarConfirmedOpen, "confirmed", "calendar_evidence"},
		{"market=kr&venue=krx&date=20261009", calendarUnverified, "unverified", "evidence_incomplete"},
		{"market=kr&venue=krx&date=20270104", calendarUnverified, "unverified", "evidence_absent"},
	}
	for _, v := range vectors {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/market-calendar?"+v.query, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		err = json.NewDecoder(response.Body).Decode(&got)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || got["state"] != string(v.state) || got["basis"] != v.basis || got["reason"] != v.reason {
			t.Fatalf("%s: status=%d body=%+v err=%v", v.query, response.StatusCode, got, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("artifact query reached the old upstream")
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/market-calendar?market=us&date=20261127", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("invalid artifact status=%d", response.StatusCode)
	}
}

func TestN14A2MarketCalendarProxyRejectsAnythingOutsideFixedQuery(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer upstream.Close()
	app := fiber.New()
	RegisterMarketCalendarQuery(app.Group("/api"), &Deps{RustEngine: upstream.URL})
	for _, query := range []string{
		"market=kr&date=20260919", "market=kr&venue=unified&date=20260919",
		"market=us&venue=nxt&date=20260919", "market=us&date=20260230",
		"market=us&date=20260919&path=/private", "market=us&date=20260919&date=20260920",
	} {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/market-calendar?"+query, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("%q status=%d", query, response.StatusCode)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid query reached upstream %d times", calls.Load())
	}
}
