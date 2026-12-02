package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
)

func TestW9HistoryPageDeadlineCancelsLeaseWaitAndTransport(t *testing.T) {
	var calls atomic.Int32
	first, release := make(chan struct{}), make(chan struct{})
	active, cancelled := make(chan struct{}), make(chan struct{})
	parentActive, parentCancelled := make(chan struct{}), make(chan struct{})
	var lastDispatch atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(kstZone).Add(time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		calls.Add(1)
		lastDispatch.Store(time.Now().UnixNano())
		switch r.URL.Query().Get("FID_INPUT_ISCD") {
		case "005930":
			close(first)
			<-release
		case "000660":
			close(active)
			<-r.Context().Done()
			close(cancelled)
			return
		case "009151":
			close(parentActive)
			<-r.Context().Done()
			close(parentCancelled)
			return
		}
		fmt.Fprint(w, `{"rt_cd":"0","output2":[]}`)
	}))
	defer server.Close()
	app := fiber.New()
	app.Use(StandardizeHTTPErrors)
	owner := auth.NewManagerWithTokenCache(&config.Config{MyApp: "w9-page-fixture", MySec: "fixture", ProdUrl: server.URL}, t.TempDir()+"/tokens")
	RegisterWTSHistory(app.Group("/internal/candle-ingestion"), &Deps{KIS: kis.NewClient(owner)})
	request := func(symbol string) *http.Request {
		return httptest.NewRequest("GET", "/internal/candle-ingestion/history-cache/"+symbol+"?axis=J&period=D&adjusted=true&from=20261002&to=20261002", nil)
	}
	read := func(req *http.Request, status int, expired bool) {
		t.Helper()
		res, err := app.Test(req, testWaitLimitMS(t))
		if err != nil {
			t.Error(err)
			return
		}
		defer res.Body.Close()
		var payload map[string]any
		if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		if res.StatusCode != status {
			t.Errorf("status=%d want=%d body=%v", res.StatusCode, status, payload)
		}
		if expired && (payload["code"] != "history_page_expired" || payload["message"] != "조회 시간 종료" || res.Header.Get(historyPageDeadlineHeader) != req.Header.Get(historyPageDeadlineHeader)) {
			t.Errorf("unbound expiry: %v %v", res.Header, payload)
		}
		if !expired && payload["code"] == "history_page_expired" {
			t.Errorf("misclassified parent/broker failure: %v", payload)
		}
	}
	// A legacy caller holds the real KIS lease. The second call must disappear
	// from its waiters at pageEnd-250ms and cannot send after release.
	firstDone := make(chan struct{})
	go func() { defer close(firstDone); read(request("005930"), 200, false) }()
	<-first
	queued := request("009150")
	queued.Header.Set(historyPageDeadlineHeader, strconv.FormatInt(time.Now().Add(350*time.Millisecond).UnixMilli(), 10))
	read(queued, 408, true)
	if calls.Load() != 1 {
		t.Fatal("expired waiter sent business request", calls.Load())
	}
	released := time.Now()
	close(release)
	<-firstDone
	read(request("079550"), 200, false)
	if calls.Load() != 2 || time.Unix(0, lastDispatch.Load()).Sub(released) < 200*time.Millisecond {
		t.Fatal("waiter survived or release pacing changed")
	}

	// Once on the socket, the same page context also cancels the business read.
	bounded := request("000660")
	bounded.Header.Set(historyPageDeadlineHeader, strconv.FormatInt(time.Now().Add(700*time.Millisecond).UnixMilli(), 10))
	boundedDone := make(chan struct{})
	go func() { defer close(boundedDone); read(bounded, 408, true) }()
	<-active
	<-boundedDone
	<-cancelled

	// Parent W2 cancellation must remain cancellation, not a partial-page expiry.
	ctx, cancel := context.WithCancel(context.Background())
	wire := minuteWire{RequestID: minuteID(), OwnerID: minuteID(), Started: time.Now().UnixMilli(), Deadline: time.Now().Add(20 * time.Second).UnixMilli()}
	entry := &minuteEntry{wire: wire, ctx: ctx, cancel: cancel}
	minuteRegistry.Lock()
	minuteRegistry.entries[minuteKey(wire)] = entry
	minuteRegistry.Unlock()
	defer func() {
		cancel()
		minuteRegistry.Lock()
		delete(minuteRegistry.entries, minuteKey(wire))
		minuteRegistry.Unlock()
	}()
	parent := request("009151")
	q := parent.URL.Query()
	q.Set("owner_id", wire.OwnerID)
	q.Set("request_id", wire.RequestID)
	q.Set("started_at_ms", strconv.FormatInt(wire.Started, 10))
	q.Set("deadline_ms", strconv.FormatInt(wire.Deadline, 10))
	parent.URL.RawQuery = q.Encode()
	parent.RequestURI = parent.URL.RequestURI() // Fiber Test dumps the server-side RequestURI.
	parent.Header.Set(historyPageDeadlineHeader, strconv.FormatInt(time.Now().Add(2*time.Second).UnixMilli(), 10))
	parentDone := make(chan struct{})
	go func() { defer close(parentDone); read(parent, http.StatusRequestTimeout, false) }()
	<-parentActive
	entry.stop()
	<-parentDone
	<-parentCancelled

	before := calls.Load()
	for _, tc := range []struct {
		name    string
		values  []string
		status  int
		expired bool
	}{
		{"malformed", []string{"no"}, 400, false},
		{"duplicate", []string{"1", "2"}, 400, false},
		{"too far", []string{strconv.FormatInt(time.Now().Add(19*time.Second).UnixMilli(), 10)}, 400, false},
		{"past", []string{strconv.FormatInt(time.Now().Add(-time.Second).UnixMilli(), 10)}, 408, true},
		{"less than margin", []string{strconv.FormatInt(time.Now().Add(100*time.Millisecond).UnixMilli(), 10)}, 408, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := request("009150")
			for _, value := range tc.values {
				req.Header.Add(historyPageDeadlineHeader, value)
			}
			read(req, tc.status, tc.expired)
			if calls.Load() != before {
				t.Fatal("invalid/exhausted header sent business request")
			}
		})
	}
}
