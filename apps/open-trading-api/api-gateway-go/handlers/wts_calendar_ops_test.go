package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

const calendarCollectPath = "/api/system/ops/official-calendar/collect"

func calendarOpsFixture(t *testing.T) (*fiber.App, *WTSCalendar, *atomic.Int32) {
	t.Helper()
	control, _ := newTestOperatorControl(t)
	calendar := NewWTSCalendar(t.TempDir())
	// No credentials, broker clients, real transport or background Start loop.
	calendar.collector = &MarketCalendarService{
		root: filepath.Join(calendar.root, "shared/wts-calendar-inputs"), credentialsDir: t.TempDir(),
	}
	fetch, _ := w1FixtureFetch(t)
	calls := &atomic.Int32{}
	calendar.officialFetch = func(ctx context.Context, url string, form map[string]string) ([]byte, error) {
		calls.Add(1)
		return fetch(ctx, url, form)
	}
	return systemOpsTestApp(control, &Deps{WTSCalendar: calendar}), calendar, calls
}

func calendarOpsBinding(key string) OperatorBinding {
	return OperatorBinding{OperationClass: "official_calendar_collect", Scope: OperatorScope{RequestID: "official-calendar"}, IdempotencyKey: key}
}

func TestWTSCalendarOpsRejectsUnauthenticated(t *testing.T) {
	app, _, calls := calendarOpsFixture(t)
	response, err := app.Test(httptest.NewRequest(http.MethodPost, calendarCollectPath, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || calls.Load() != 0 {
		t.Fatalf("status=%d fetches=%d", response.StatusCode, calls.Load())
	}
}

func TestWTSCalendarOpsCollectsOnceWithFakeFetch(t *testing.T) {
	app, calendar, calls := calendarOpsFixture(t)
	binding := calendarOpsBinding("calendar-once-001")
	var firstCalls int32
	for attempt := 0; attempt < 2; attempt++ {
		challenge := issueHTTPChallenge(t, app, binding, "")
		response, result := operatorJSONRequest(t, app, http.MethodPost, calendarCollectPath,
			operatorActionBody{IdempotencyKey: binding.IdempotencyKey, ChallengeID: challenge}, "")
		status := oo(result["official_calendar"])
		if response.StatusCode != http.StatusOK || result["result_class"] != "success" || status["running"] != false || status["last_success"] != status["last_attempt"] {
			t.Fatalf("status=%d result_class=%v last_success=%v", response.StatusCode, result["result_class"], status["last_success"])
		}
		source := oo(oo(status["sources"])["krx-annual-2026"])
		if source["state"] != "verified" || source["last_success"] != status["last_attempt"] || status["last_attempt"] == nil {
			t.Fatalf("missing per-source result: %v", source)
		}
		if attempt == 0 {
			firstCalls = calls.Load()
			if firstCalls == 0 {
				t.Fatal("no fake fetch was made")
			}
		} else if result["deduplicated"] != true || calls.Load() != firstCalls {
			t.Fatal("idempotent replay collected again")
		}
	}
	if _, err := calendar.sessionSnapshot(); err != nil {
		t.Fatalf("shared collector did not publish readable evidence: %v", err)
	}
}

func TestWTSCalendarOpsDoesNotDuplicateScheduledCollection(t *testing.T) {
	app, calendar, calls := calendarOpsFixture(t)
	fetch := calendar.officialFetch
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	calendar.officialFetch = func(ctx context.Context, url string, form map[string]string) ([]byte, error) {
		once.Do(func() { close(entered); <-release })
		return fetch(ctx, url, form)
	}
	done := make(chan error, 1)
	go func() { _, err := calendar.collectOnce(time.Now()); done <- err }()
	defer func() {
		close(release)
		if err := <-done; err != nil {
			t.Errorf("scheduled collection: %v", err)
		}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("fake collection did not start")
	}
	binding := calendarOpsBinding("calendar-busy-001")
	challenge := issueHTTPChallenge(t, app, binding, "")
	response, result := operatorJSONRequest(t, app, http.MethodPost, calendarCollectPath,
		operatorActionBody{IdempotencyKey: binding.IdempotencyKey, ChallengeID: challenge}, "")
	if response.StatusCode != http.StatusOK || result["result_class"] != "in_progress" || oo(result["official_calendar"])["running"] != true || calls.Load() != 0 {
		t.Fatalf("duplicate collection was not rejected: %d %v fetches=%d", response.StatusCode, result, calls.Load())
	}
}
