package handlers

import (
	"net/http"
	"net/http/httptest"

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
	// Public import fixture only: no credentials or old collector initialization.
	served := mcalProducerFiles(t, time.Now())
	calls := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write(served[r.URL.Path[1:]])
	}))
	t.Cleanup(srv.Close)
	calendar.importer = newMcalImporter(calendar.root + "/shared/market-calendar-import")
	calendar.importer.base = srv.URL + "/"
	return systemOpsTestApp(control, &Deps{WTSCalendar: calendar}), calendar, calls
}

func calendarOpsBinding(key string) OperatorBinding {
	return OperatorBinding{OperationClass: "official_calendar_collect", Scope: OperatorScope{RequestID: "official-calendar"}, IdempotencyKey: key}
}

func TestWTSCalendarOpsRejectsUnauthenticated(t *testing.T) {
	app, _, calls := calendarOpsFixture(t)
	response, err := app.Test(httptest.NewRequest(http.MethodPost, calendarCollectPath, nil), testWaitLimitMS(t))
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
		source := oo(oo(status["sources"])["krx/2026"])
		if source["state"] != "verified" || source["last_success"] == "" || status["last_attempt"] == nil {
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
	served := mcalProducerFiles(t, time.Now())
	entered, release := make(chan struct{}), make(chan struct{})
	// Only the first HTTP fetch parks; a duplicate must complete and be counted.
	var first atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if first.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
		calls.Add(1)
		_, _ = w.Write(served[r.URL.Path[1:]])
	}))
	defer srv.Close()
	calendar.importer.base = srv.URL + "/"
	done := make(chan error, 1)
	go func() { _, err := calendar.collectOnce(time.Now()); done <- err }()
	defer func() {
		close(release)
		if err := <-done; err != nil {
			t.Errorf("scheduled collection: %v", err)
		}
	}()
	// Wait for the real HTTP entry signal. A run that ends without fetching
	// fails at once; a hang fails before the test binary deadline.
	var expired <-chan time.Time
	if deadline, ok := t.Deadline(); ok {
		expired = time.After(time.Until(deadline) - 5*time.Second)
	}
	select {
	case <-entered:
	case err := <-done:
		done <- err // keep the result for the deferred check
		t.Fatalf("scheduled collection returned before its first import fetch: %v", err)
	case <-expired:
		t.Fatal("fake collection did not start before the test deadline")
	}
	binding := calendarOpsBinding("calendar-busy-001")
	challenge := issueHTTPChallenge(t, app, binding, "")
	response, result := operatorJSONRequest(t, app, http.MethodPost, calendarCollectPath,
		operatorActionBody{IdempotencyKey: binding.IdempotencyKey, ChallengeID: challenge}, "")
	if response.StatusCode != http.StatusOK || result["result_class"] != "in_progress" || oo(result["official_calendar"])["running"] != true || calls.Load() != 0 {
		t.Fatalf("duplicate collection was not rejected: %d %v fetches=%d", response.StatusCode, result, calls.Load())
	}
}
