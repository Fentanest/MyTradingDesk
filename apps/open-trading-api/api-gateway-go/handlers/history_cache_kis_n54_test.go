package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
)

func TestN54CanceledMinuteHistoryQueryReturns408NotKIS503(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now()
	wire := minuteWire{RequestID: minuteID(), OwnerID: minuteID(), Started: now.UnixMilli(), Deadline: now.Add(minuteLimit).UnixMilli()}
	entry := &minuteEntry{wire: wire, ctx: ctx, cancel: cancel}
	minuteRegistry.Lock()
	minuteRegistry.entries[minuteKey(wire)] = entry
	minuteRegistry.Unlock()
	t.Cleanup(func() {
		entry.stop()
		minuteRegistry.Lock()
		delete(minuteRegistry.entries, minuteKey(wire))
		minuteRegistry.Unlock()
	})

	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oauth2/tokenP":
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(kstZone).Add(time.Hour).Format("2006-01-02 15:04:05"))
		case r.URL.Query().Get("FID_INPUT_ISCD") == "000660":
			// The send gate holds its lock until the HTTP call unblocks.
			go entry.stop()
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"rt_cd":"1","msg1":"fixture failure"}`)
		}
	}))
	t.Cleanup(broker.Close)
	owner := auth.NewManagerWithTokenCache(&config.Config{MyApp: "n54-fixture", MySec: "fixture", ProdUrl: broker.URL}, t.TempDir()+"/tokens")
	app := fiber.New()
	RegisterWTSHistory(app.Group("/internal/candle-ingestion"), &Deps{KIS: kis.NewClient(owner)})

	for _, tc := range []struct {
		name, symbol string
		status       int
		message      string
	}{
		{"broker_failure", "005930", http.StatusServiceUnavailable, "KIS history query failed"},
		{"in_flight_cancel", "000660", http.StatusRequestTimeout, "minute request ended"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uri := fmt.Sprintf("/internal/candle-ingestion/history-cache/%s?axis=J&period=1m&adjusted=false&from=20261201&to=20261201&owner_id=%s&request_id=%s&started_at_ms=%d&deadline_ms=%d",
				tc.symbol, wire.OwnerID, wire.RequestID, wire.Started, wire.Deadline)
			res, err := app.Test(httptest.NewRequest(http.MethodGet, uri, nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			var body httpErrorEnvelope
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != tc.status || body.Message != tc.message {
				t.Fatalf("got HTTP %d %q, want HTTP %d %q", res.StatusCode, body.Message, tc.status, tc.message)
			}
		})
	}
}

func TestN54ServeChartSeriesCancelDoesNotLogQueryFailed(t *testing.T) {
	previousFactory, previousLog := httpClientFactory, log.Writer()
	t.Cleanup(func() {
		httpClientFactory = previousFactory
		log.SetOutput(previousLog)
	})
	var logs bytes.Buffer
	log.SetOutput(&logs)
	now := time.Date(2026, 12, 1, 6, 42, 21, 0, time.UTC)
	in := planChartRequest(context.Background(), chartCacheKey{Market: "kr", Axis: "J", Symbol: "000660", Timeframe: "3m", Session: "J"}, now, now, now)
	for _, tc := range []struct {
		name, failure string
		status        int
	}{
		{"in_flight_cancel", "조회 취소", 0},
		{"core_http_500", "시세 조회 실패", http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			httpClientFactory = func(time.Duration) *http.Client {
				return &http.Client{Transport: webTransport(func(req *http.Request) (*http.Response, error) {
					cancel()
					if tc.status == 0 {
						return nil, req.Context().Err()
					}
					// A known HTTP failure stays a failure even if reading is canceled.
					return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(""))}, nil
				})}
			}
			_, failure := serveChartSeries(ctx, &Deps{RustEngine: "http://core.invalid"}, in, now)
			if failure != tc.failure {
				t.Errorf("got failure %q, want %q", failure, tc.failure)
			}
			for _, marker := range []string{"chart read failure", "symbol=000660", "empty_kind=query_failed"} {
				if strings.Contains(logs.String(), marker) != (tc.status != 0) {
					t.Errorf("unexpected presence of %q in log %q", marker, logs.String())
				}
			}
		})
	}
}
