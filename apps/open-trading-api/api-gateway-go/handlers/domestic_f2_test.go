package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/fentanest/mytradingdesk/pkg/svckit/httperr"
)

func TestSWP2F2LSContinuation(t *testing.T) {
	for _, tr := range []string{"t0424", "t0425"} {
		for _, cont := range []string{"0", "N", "Y", " "} {
			for _, hasCTS := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/header=%q/cts=%t", tr, cont, hasCTS), func(t *testing.T) {
					cursorField := "cts_expcode"
					if tr == "t0425" {
						cursorField = "cts_ordno"
					}
					calls := 0
					d := sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
						calls++
						cursor, header, key := "", cont, ""
						if hasCTS {
							cursor, key = "next", "transport-next"
						}
						if calls == 2 {
							if mapString(asMap(asMap(req["body"])[tr+"InBlock"]), cursorField) != "next" || req["continuation_key"] != "transport-next" {
								t.Error("body/transport cursor was not forwarded")
							}
							cursor, header, key = "", "0", ""
						}
						return map[string]any{"rsp_cd": "00000", tr + "OutBlock": map[string]any{cursorField: cursor, "sunamt1": "17"},
							tr + "OutBlock1": []any{map[string]any{"ordno": fmt.Sprint(calls), "qty": "1", "cheqty": "0", "ordrem": "1", "price": "1000"}}}, header, key
					})
					app := fiber.New()
					app.Get("/", func(c *fiber.Ctx) error {
						if tr == "t0424" {
							return lsBalance(c, d, "prod")
						}
						return lsPending(c, d, "prod")
					})
					status, body := sweepResponse(t, app, "/")
					want, wantCalls := 200, 1
					if (cont == "Y") != hasCTS {
						want = 502
					}
					if cont == "Y" && hasCTS {
						wantCalls = 2
					}
					if status != want || calls != wantCalls {
						t.Fatalf("status=%d want=%d calls=%d want=%d", status, want, calls, wantCalls)
					}
					if status == 200 && tr == "t0424" && asMap(body["data"])["deposit"] != float64(17) {
						t.Fatal("confirmed cash was lost")
					}
				})
			}
		}
	}
}

func TestSWP2F2LSSummaryRequired(t *testing.T) {
	for _, tr := range []string{"t0424", "t0425"} {
		for _, code := range []string{"02679", "00000"} {
			t.Run(tr+"/"+code, func(t *testing.T) {
				withSummary := false
				d := sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
					raw := map[string]any{"rsp_cd": code, "rsp_msg": "조회내역이 없습니다.", tr + "OutBlock1": []any{}}
					cont := "N"
					if withSummary {
						raw[tr+"OutBlock"] = map[string]any{"sunamt1": "23", "cts_expcode": "", "cts_ordno": ""}
						cont = "0"
					}
					return raw, cont, ""
				})
				app := fiber.New()
				app.Get("/", func(c *fiber.Ctx) error {
					if tr == "t0424" {
						return lsBalance(c, d, "prod")
					}
					return lsPending(c, d, "prod")
				})
				if status, _ := sweepResponse(t, app, "/"); status != 502 {
					t.Fatalf("missing summary accepted: %d", status)
				}
				withSummary = true
				status, body := sweepResponse(t, app, "/")
				if status != 200 {
					t.Fatalf("valid empty list rejected: %d", status)
				}
				if tr == "t0424" && asMap(body["data"])["deposit"] != float64(23) {
					t.Fatal("empty holdings must preserve cash")
				}
			})
		}
	}
}

func TestSWP2F2KISDiagnosticCodes(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	for _, code := range []string{"EGW00201", "APBK0952", "KIOK0560", "OPSQ0002"} {
		output.Reset()
		logBrokerReadFailure("kis", "TTTC0081R", fmt.Errorf("kis api error: 1 %s private-account secret-token\nraw-response", code))
		got := output.String()
		if !strings.Contains(got, "code="+code+" reason=broker_rejected") || strings.Count(got, "\n") != 1 || strings.Contains(got, "private-account") || strings.Contains(got, "secret-token") {
			t.Fatalf("code %s lost or private detail leaked", code)
		}
	}
	output.Reset()
	logBrokerReadFailure("kis", "TTTC0081R", fmt.Errorf("kis api error: 1 EGW00201private-account secret-token"))
	if !strings.Contains(output.String(), "code=unknown") || strings.Contains(output.String(), "private-account") {
		t.Fatal("malformed code must remain unknown")
	}
}

func TestSWP2F2KISPendingVenue(t *testing.T) {
	for _, tr := range []string{"TTTC0081R", "VTTC0081R"} {
		t.Run(tr, func(t *testing.T) {
			rows := []any{}
			for i, field := range []string{"excg_id_dvsn_Cd", "excg_id_dvsn_cd", "EXCG_ID_DVSN_CD", "absent"} {
				venue := []string{"KRX", "NXT", "SOR", ""}[i]
				row := map[string]any{"odno": fmt.Sprint(i + 1), "rmn_qty": "2", "ord_qty": "2", "ord_unpr": "1000", "tot_ccld_qty": "0", field: venue}
				rows = append(rows, row)
			}
			rows = append(rows, rows[0]) // Same order/venue repeated across pages.
			raw, _ := json.Marshal(map[string]any{"rt_cd": "0", "output1": rows})
			out, err := normalizedPending(tr, raw)
			if err != nil {
				t.Fatal(err)
			}
			orders := asMap(out["data"])["orders"].([]fiber.Map)
			if len(orders) != 4 {
				t.Fatalf("duplicate or lost orders: %d", len(orders))
			}
			for i, venue := range []string{"KRX", "NXT", "SOR", ""} {
				if orders[i]["venue"] != venue || orders[i]["unfilled_qty"] != 2 {
					t.Fatalf("original venue/quantity lost at row %d: %v", i, orders[i])
				}
			}
		})
	}
}

// WTS #106: a non-2xx KIS HTTP response is the broker answering, so its safe
// msg_cd is reported as such instead of being hidden as transport_failed.
func TestWTS106KISHTTPStatusClassification(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	for _, tc := range []struct {
		name       string
		statusCode int
		msgCD      string
		wantCode   string
		wantReason string
	}{
		{"valid code", 500, "OPSQ2000", "OPSQ2000", "http_500_broker_rejected"},
		{"rate limit code", 500, "EGW00201", "EGW00201", "http_500_broker_rejected"},
		{"sensitive code", 500, "OPSQ2000private-account", "unknown", "http_500"},
		{"empty code", 500, "", "unknown", "http_500"},
		{"out-of-range status with code", 0, "OPSQ2000", "OPSQ2000", "http_error_broker_rejected"},
		{"out-of-range status", 0, "", "unknown", "http_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output.Reset()
			logBrokerReadFailure("kis", "TTTC8434R", &kis.StatusError{UpstreamStatusError: httperr.UpstreamStatusError{StatusCode: tc.statusCode}, RTCD: "1", MsgCD: tc.msgCD})
			got := output.String()
			if strings.Count(got, "\n") != 1 || !strings.Contains(got, "code="+tc.wantCode+" reason="+tc.wantReason) {
				t.Fatalf("log=%q, want code=%s reason=%s", got, tc.wantCode, tc.wantReason)
			}
			if strings.Contains(got, "transport_failed") || strings.Contains(got, "private-account") {
				t.Fatalf("HTTP status misclassified or leaked: %q", got)
			}
		})
	}
}

func TestWTS106KISTransportErrorsStayTransport(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	for _, tc := range []struct {
		name       string
		deadline   bool
		wantReason string
	}{
		{"connection error", false, "transport_failed"},
		{"deadline", true, "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := wts106TransportError(t, tc.deadline)
			var transportErr *kis.TransportError
			if !errors.As(err, &transportErr) {
				t.Fatalf("err=%v, want *kis.TransportError", err)
			}
			output.Reset()
			logBrokerReadFailure("kis", "TTTC8434R", err)
			got := output.String()
			if !strings.Contains(got, "code=unknown reason="+tc.wantReason) {
				t.Fatalf("log=%q, want reason=%s", got, tc.wantReason)
			}
		})
	}
}

func wts106TransportError(t *testing.T, deadline bool) error {
	t.Helper()
	expiresAt := time.Now().In(time.FixedZone("KST", 9*60*60)).Add(time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiresAt)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Error("test server cannot hijack")
			return
		}
		conn, _, err := hijacker.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if deadline {
			<-r.Context().Done()
		}
	}))
	t.Cleanup(server.Close)
	client := kis.NewClient(auth.NewManager(&config.Config{MyApp: "wts106-" + t.Name(), MySec: "fixture", ProdUrl: server.URL}))
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	_, _, err := client.CallWithHeaders(
		auth.WithKISOrigin(ctx, "manual"),
		"alice", "prod", http.MethodGet,
		"/uapi/domestic-stock/v1/quotations/inquire-price", "FHKST01010100",
		nil, nil, nil,
	)
	if err == nil {
		t.Fatal("transport failure was not reported")
	}
	return err
}

// The account endpoint must keep its existing 502 and send exactly one physical
// business call, while the log names the broker rejection.
func TestWTS106KISOrderAccountHTTP500SingleCallAndDiagnostic(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*60*60)).Add(time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		calls++
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"rt_cd":"1","msg_cd":"OPSQ2000","msg1":"private-account"}`)
	}))
	defer upstream.Close()
	manager := auth.NewManager(&config.Config{MyApp: "wts106-endpoint-" + t.Name(), MySec: "fixture", MyAcctStock: "12345678", MyProd: "01", ProdUrl: upstream.URL})
	d := &Deps{Auth: manager, KIS: kis.NewClient(manager)}
	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error { return (kisBroker{}).OrderAccount(c, d, "prod") })
	status, body := sweepResponse(t, app, "/")
	encoded, _ := json.Marshal(body)
	if status != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s", status, encoded)
	}
	if strings.Contains(string(encoded), "private-account") {
		t.Fatalf("response leaked broker message: %s", encoded)
	}
	if calls != 1 {
		t.Fatalf("physical business calls=%d, want 1", calls)
	}
	want := "broker_read_failed broker=kis tr=TTTC8434R code=OPSQ2000 reason=http_500_broker_rejected"
	if got := output.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, want) {
		t.Fatalf("log=%q, want one %q line", got, want)
	}
}
