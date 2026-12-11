package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func overseasHistoryRequest(t *testing.T, app *fiber.App, provider, query string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/inquire-ccnl?"+query, nil)
	req.Header.Set("X-Execution-Broker", provider)
	req.Header.Set("X-Execution-Profile", "prod")
	resp, err := app.Test(req, 15000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func overseasTossFixture(t *testing.T, orders http.HandlerFunc) *fiber.App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth2/token":
			fmt.Fprint(w, `{"access_token":"test-only","expires_in":3600}`)
		case "/api/v1/accounts":
			fmt.Fprint(w, `{"result":[{"accountNo":"fixture","accountSeq":1,"accountType":"BROKERAGE"}]}`)
		case "/api/v1/orders":
			if r.Method != http.MethodGet {
				t.Fatal("read-only fixture")
			}
			orders(w, r)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	app := fiber.New()
	RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), &Deps{
		Toss: toss.NewClient(&config.Config{TossProdAppKey: "test-only", TossProdSecretKey: "test-only", TossProdURL: server.URL}),
	})
	return app
}

func overseasTossOrder(id int, symbol, at string) map[string]any {
	return map[string]any{"orderId": fmt.Sprint(id), "symbol": symbol, "currency": "USD", "side": "BUY",
		"quantity": "1", "price": "10", "status": "FILLED", "orderedAt": at,
		"execution": map[string]any{"filledQuantity": "1", "averageFilledPrice": "10"}}
}

func TestOverseasOrdersTossPaginationAndRetry(t *testing.T) {
	for _, mode := range []string{"complete", "second-page-failure", "cursor-cycle", "missing-list"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			fail := mode != "complete"
			app := overseasTossFixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				cursor := r.URL.Query().Get("cursor")
				if cursor != "" && cursor != "page+2/=" {
					t.Errorf("cursor corrupted: %q", cursor)
				}
				if fail && cursor != "" && mode == "second-page-failure" {
					w.WriteHeader(503)
					fmt.Fprint(w, `{"message":"fixture failure"}`)
					return
				}
				if fail && mode == "missing-list" {
					fmt.Fprint(w, `{"result":{"hasNext":false}}`)
					return
				}
				rows := []any{}
				start, end := 1, 100
				if cursor != "" {
					start, end = 101, 101
				}
				for id := start; id <= end; id++ {
					rows = append(rows, overseasTossOrder(id, "AAPL", "2026-10-21T00:15:00+09:00"))
				}
				more := cursor == "" || (fail && mode == "cursor-cycle")
				json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"orders": rows, "hasNext": more, "nextCursor": "page+2/="}})
			})
			status, body := overseasHistoryRequest(t, app, "toss", "")
			if fail {
				if status != 502 || body["rt_cd"] == "0" || body["output"] != nil || strings.Contains(fmt.Sprint(body), "fixture failure") {
					t.Fatalf("incomplete query exposed as success/raw error: HTTP %d %v", status, body)
				}
				fail = false
				status, body = overseasHistoryRequest(t, app, "toss", "")
			}
			rows := firstArrayObjectsByKeys(body, "output")
			if status != 200 || len(rows) != 101 || rows[100]["odno"] != "101" || rows[100]["ord_dt"] != "20261020" {
				t.Fatalf("101st CLOSED order/date lost: HTTP %d rows=%d body=%v", status, len(rows), body)
			}
			if mode == "complete" && calls != 2 {
				t.Fatalf("calls=%d want 2", calls)
			}
		})
	}
}

func TestOverseasOrdersTossScopeAndDate(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(fmt.Sprint(empty), func(t *testing.T) {
			app := overseasTossFixture(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if q.Get("symbol") != "AAPL" || q.Get("from") != "2026-10-20" || q.Get("to") != "2026-10-21" {
					t.Errorf("ET range must cover its KST days and symbol: %v", q)
				}
				rows := []any{}
				if !empty {
					// Both sides of KST midnight belong to the same requested ET date.
					rows = []any{
						overseasTossOrder(1, "AAPL", "2026-10-20T23:30:00+09:00"),
						overseasTossOrder(2, "AAPL", "2026-10-21T00:30:00+09:00"),
						overseasTossOrder(3, "MSFT", "2026-10-21T00:30:00+09:00"),
						overseasTossOrder(4, "AAPL", "2026-10-20T00:30:00+09:00"),
						overseasTossOrder(5, "AAPL", "2026-10-21T23:30:00+09:00"),
					}
				}
				json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"orders": rows, "hasNext": false}})
			})
			status, body := overseasHistoryRequest(t, app, "toss", "PDNO=AAPL&ORD_STRT_DT=20261020&ORD_END_DT=20261020")
			want := 2
			if empty {
				want = 0
			}
			rows := firstArrayObjectsByKeys(body, "output")
			if status != 200 || len(rows) != want {
				t.Fatalf("HTTP %d rows=%d want=%d", status, len(rows), want)
			}
			for _, row := range rows {
				if row["ord_dt"] != "20261020" || row["pdno"] != "AAPL" {
					t.Fatalf("scope/date lost: %v", row)
				}
			}
		})
	}
}

func TestOverseasOrdersDailyRange(t *testing.T) {
	for _, provider := range []string{"kiwoom", "ls"} {
		for _, days := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/%d", provider, days), func(t *testing.T) {
				calls := []string{}
				failLastDay := days == 2
				reply := func(date, symbol, cursor string) map[string]any {
					calls = append(calls, date)
					if symbol != "AAPL" {
						t.Errorf("symbol=%q", symbol)
					}
					if failLastDay && date == "20261021" {
						return map[string]any{"rsp_cd": "99999", "return_code": 99999}
					}
					orderNo := "1"
					if cursor != "" {
						orderNo = "2"
					}
					if provider == "ls" {
						return map[string]any{"rsp_cd": "00000", "COSAQ00102OutBlock1": map[string]any{"OrdDt": date},
							"COSAQ00102OutBlock3": []any{map[string]any{"OrdNo": orderNo, "ShtnIsuNo": "AAPL", "OrdQty": 1, "OrdTime": "003000"}}}
					}
					return map[string]any{"return_code": 0, "result_list": []any{map[string]any{"ord_no": orderNo, "stk_cd": "AAPL", "ord_qty": "1", "ord_time": "00:30:00"}}}
				}
				var app *fiber.App
				if provider == "ls" {
					d, a, transport, _ := n6Harness(t)
					app = a
					transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
						body := asMap(asMap(req["body"])["COSAQ00102InBlock1"])
						cursor := mapString(req, "continuation_key")
						headers := map[string]string{"tr_cont": "N"}
						if days == 2 && body["OrdDt"] == "20261020" && cursor == "" {
							headers = map[string]string{"tr_cont": "Y", "tr_cont_key": "day-page-2"}
						}
						return reply(mapString(body, "OrdDt"), mapString(body, "IsuNo"), cursor), headers
					}
					RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), d)
				} else {
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.URL.Path == "/oauth2/token" {
							fmt.Fprint(w, `{"token":"fixture-token","expires_in":3600,"return_code":0}`)
							return
						}
						if r.URL.Path != "/api/us/acnt" {
							t.Errorf("unexpected path %s", r.URL.Path)
						}
						var body map[string]any
						json.NewDecoder(r.Body).Decode(&body)
						cursor := r.Header.Get("next-key")
						if days == 2 && body["ord_dt"] == "20261020" && cursor == "" {
							w.Header().Set("cont-yn", "Y")
							w.Header().Set("next-key", "day-page-2")
						}
						json.NewEncoder(w).Encode(reply(mapString(body, "ord_dt"), mapString(body, "stk_cd"), cursor))
					}))
					t.Cleanup(server.Close)
					app = fiber.New()
					RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), &Deps{
						Kiwoom: kiwoom.NewClient(&config.Config{KiwoomProdApp: "test-only", KiwoomProdSec: "test-only", KiwoomProdURL: server.URL}),
					})
				}
				query := fmt.Sprintf("PDNO=AAPL&ORD_STRT_DT=20261020&ORD_END_DT=202610%d&OVRS_EXCG_CD=NASD", 19+days)
				status, body := overseasHistoryRequest(t, app, provider, query)
				if failLastDay {
					if status != 502 || body["output"] != nil {
						t.Fatalf("earlier days leaked as complete: HTTP %d %v", status, body)
					}
					failLastDay = false
					calls = nil
					status, body = overseasHistoryRequest(t, app, provider, query)
				}
				rows := firstArrayObjectsByKeys(body, "output")
				want := 2*days - 1
				if provider == "kiwoom" {
					want++ // gateway-added KST covering day (one single-page call/row)
				}
				if status != 200 || len(rows) != want || len(calls) != want {
					t.Fatalf("HTTP %d rows=%d calls=%v body=%v", status, len(rows), calls, body)
				}
				for i, row := range rows {
					if row["ord_dt"] != calls[i] {
						t.Fatalf("daily response date lost: row=%v requested=%s", row, calls[i])
					}
				}
			})
		}
	}
}

func TestOverseasOrdersUnknownDateAndInvalidRange(t *testing.T) {
	app := overseasTossFixture(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{
			"orders": []any{overseasTossOrder(1, "AAPL", "")}, "hasNext": false,
		}})
	})
	status, body := overseasHistoryRequest(t, app, "toss", "")
	rows := firstArrayObjectsByKeys(body, "output")
	if status != 200 || len(rows) != 1 || rows[0]["ord_dt"] != "" {
		t.Fatalf("unknown date fabricated: HTTP %d %v", status, body)
	}
	status, _ = overseasHistoryRequest(t, app, "toss", "ORD_STRT_DT=20261020&ORD_END_DT=20261021")
	if status != 502 {
		t.Fatalf("unknown scoped row must fail: HTTP %d", status)
	}
	status, body = overseasHistoryRequest(t, app, "toss", "ORD_STRT_DT=20261021&ORD_END_DT=20261020")
	if status != 400 || body["message"] != "조회 기간 확인" {
		t.Fatalf("reversed range: HTTP %d %v", status, body)
	}
}

// Both fixtures exercise the production clients. LS substitutes only the
// coordinator HTTP endpoint, never a direct broker endpoint.
func overseasDailyFixture(t *testing.T, provider string, reply func(map[string]any, string) (map[string]any, bool)) *fiber.App {
	t.Helper()
	if provider == "ls" {
		d, app, transport, _ := n6Harness(t)
		transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
			body, more := reply(asMap(asMap(req["body"])["COSAQ00102InBlock1"]), mapString(req, "continuation_key"))
			headers := map[string]string{"tr_cont": "N"}
			if more {
				headers = map[string]string{"tr_cont": "Y", "tr_cont_key": mapString(body, "fixture_cursor")}
			}
			return body, headers
		}
		RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), d)
		return app
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			fmt.Fprint(w, `{"token":"fixture-token","expires_in":3600,"return_code":0}`)
			return
		}
		if r.URL.Path != "/api/us/acnt" || (r.Header.Get("api-id") != "ust21150" && r.Header.Get("api-id") != "ust21050") {
			t.Errorf("unexpected read path/TR: %s %s", r.URL.Path, r.Header.Get("api-id"))
		}
		var request map[string]any
		json.NewDecoder(r.Body).Decode(&request)
		body, more := reply(request, r.Header.Get("next-key"))
		if more {
			w.Header().Set("cont-yn", "Y")
			w.Header().Set("next-key", mapString(body, "fixture_cursor"))
		}
		json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(server.Close)
	app := fiber.New()
	RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), &Deps{
		Kiwoom: kiwoom.NewClient(&config.Config{KiwoomProdApp: "test-only", KiwoomProdSec: "test-only", KiwoomProdURL: server.URL}),
	})
	return app
}

func overseasDailyResponse(provider string, rows any) map[string]any {
	if provider == "ls" {
		return map[string]any{"rsp_cd": "00000", "COSAQ00102OutBlock1": map[string]any{}, "COSAQ00102OutBlock3": rows}
	}
	return map[string]any{"return_code": 0, "result_list": rows}
}

func TestOverseasOrdersLSMarketScope(t *testing.T) {
	var scopes []string
	failNYSE := false
	app := overseasDailyFixture(t, "ls", func(body map[string]any, cursor string) (map[string]any, bool) {
		market := mapString(body, "OrdMktCode")
		scopes = append(scopes, market+"/"+cursor)
		if market == "81" && failNYSE {
			return map[string]any{"rsp_cd": "99999"}, false
		}
		response := overseasDailyResponse("ls", []any{map[string]any{
			"OrdNo": 17, "OrdMktCode": market, "OrdQty": 2, "UnercQty": 1,
		}})
		response["fixture_cursor"] = "page-2"
		return response, cursor == ""
	})
	for _, tc := range []struct {
		query, scopes, exchanges string
	}{
		{"", "82/,82/page-2,81/,81/page-2", "NAS,NYS"},
		{"&OVRS_EXCG_CD=%25", "82/,82/page-2,81/,81/page-2", "NAS,NYS"},
		{"&OVRS_EXCG_CD=ALL", "82/,82/page-2,81/,81/page-2", "NAS,NYS"},
		{"&OVRS_EXCG_CD=NASD", "82/,82/page-2", "NAS"},
		{"&OVRS_EXCG_CD=NYSE", "81/,81/page-2", "NYS"},
	} {
		scopes = nil
		status, result := overseasHistoryRequest(t, app, "ls", "ORD_STRT_DT=20261018"+tc.query)
		var exchanges []string
		for _, row := range firstArrayObjectsByKeys(result, "output") {
			if row["odno"] != "17" {
				t.Fatalf("order number lost: %v", row)
			}
			exchanges = append(exchanges, mapString(row, "ovrs_excg_cd"))
		}
		if status != 200 || strings.Join(scopes, ",") != tc.scopes || strings.Join(exchanges, ",") != tc.exchanges {
			t.Fatalf("%q: HTTP %d scopes=%v result=%v", tc.query, status, scopes, result)
		}
	}
	scopes = nil
	status, result := overseasHistoryRequest(t, app, "ls", "OVRS_EXCG_CD=unknown")
	if status != 400 || len(scopes) != 0 || result["message"] != "조회 거래소 확인" || result["output"] != nil {
		t.Fatalf("unknown exchange reached broker: HTTP %d scopes=%v result=%v", status, scopes, result)
	}
	failNYSE = true
	status, result = overseasHistoryRequest(t, app, "ls", "ORD_STRT_DT=20261018")
	if status != 502 || strings.Join(scopes, ",") != "82/,82/page-2,81/" || result["output"] != nil {
		t.Fatalf("NYSE failure exposed a partial result: HTTP %d scopes=%v result=%v", status, scopes, result)
	}
}

func TestOverseasOrdersRequestWideLimits(t *testing.T) {
	for _, provider := range []string{"ls", "kiwoom"} {
		t.Run(provider, func(t *testing.T) {
			calls := 0
			app := overseasDailyFixture(t, provider, func(_ map[string]any, cursor string) (map[string]any, bool) {
				calls++
				body := overseasDailyResponse(provider, []any{})
				body["fixture_cursor"] = fmt.Sprint(calls)
				// Two pages per day: the cap must not reset on each new date.
				return body, cursor == ""
			})
			status, body := overseasHistoryRequest(t, app, provider, "ORD_STRT_DT=20200101&ORD_END_DT=20261021")
			if status != 422 || calls != 0 || body["output"] != nil || body["message"] != "조회 기간을 줄여 주세요" {
				t.Fatalf("long range must reject before upstream: HTTP %d calls=%d %v", status, calls, body)
			}
			start := "20261014"
			if provider == "ls" {
				status, body = overseasHistoryRequest(t, app, provider, "ORD_STRT_DT=20261016&ORD_END_DT=20261021")
				if status != 422 || calls != 0 || body["output"] != nil {
					t.Fatalf("six dates across two markets cannot fit: HTTP %d calls=%d %v", status, calls, body)
				}
				start = "20261017" // Five dates across two markets fit before pagination.
			}
			status, body = overseasHistoryRequest(t, app, provider, "ORD_STRT_DT="+start+"&ORD_END_DT=20261021")
			if status != 422 || calls != 10 || body["output"] != nil || body["rt_cd"] == "0" {
				t.Fatalf("request-wide page cap: HTTP %d calls=%d %v", status, calls, body)
			}
		})
	}
}

func TestOverseasOrdersKiwoomImplicitDate(t *testing.T) {
	app := overseasDailyFixture(t, "kiwoom", func(body map[string]any, _ string) (map[string]any, bool) {
		if body["ord_dt"] != "" {
			t.Errorf("implicit ledger date fabricated in request: %v", body)
		}
		return overseasDailyResponse("kiwoom", []any{map[string]any{
			"ord_no": "1", "stk_cd": "AAPL", "ord_time": "00:30:00",
		}}), false
	})
	status, body := overseasHistoryRequest(t, app, "kiwoom", "")
	rows := firstArrayObjectsByKeys(body, "output")
	if status != 200 || len(rows) != 1 || rows[0]["ord_dt"] != "" {
		t.Fatalf("implicit ledger date fabricated in response: HTTP %d %v", status, body)
	}
}

func TestOverseasOrdersKiwoomETToKSTCoveringDay(t *testing.T) {
	// EST (winter) and EDT (summer): ET day D ends on KST D+1 in both.
	for _, tc := range []struct{ name, et, want string }{
		{"EST", "20260115", "20260115,20260116"},
		{"EDT", "20260924", "20260924,20260925"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dates []string
			app := overseasDailyFixture(t, "kiwoom", func(body map[string]any, _ string) (map[string]any, bool) {
				dates = append(dates, mapString(body, "ord_dt"))
				return overseasDailyResponse("kiwoom", []any{}), false
			})
			status, _ := overseasHistoryRequest(t, app, "kiwoom", "ORD_STRT_DT="+tc.et+"&ORD_END_DT="+tc.et)
			if status != 200 || strings.Join(dates, ",") != tc.want {
				t.Fatalf("ET->KST covering day: HTTP %d dates=%v want %s", status, dates, tc.want)
			}
		})
	}
	var dates []string
	app := overseasDailyFixture(t, "kiwoom", func(body map[string]any, _ string) (map[string]any, bool) {
		dates = append(dates, mapString(body, "ord_dt"))
		return overseasDailyResponse("kiwoom", []any{}), false
	})
	if status, _ := overseasHistoryRequest(t, app, "kiwoom", ""); status != 200 || strings.Join(dates, ",") != "" || len(dates) != 1 {
		t.Fatalf("implicit date must stay a single empty date: HTTP %d %q", status, dates)
	}
}

func TestKiwoomOrderReadsPairSymbolAndExchange(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprint(pending), func(t *testing.T) {
			var ledgerDates []string
			app := overseasDailyFixture(t, "kiwoom", func(body map[string]any, _ string) (map[string]any, bool) {
				ledgerDates = append(ledgerDates, mapString(body, "ord_dt"))
				if (body["stk_cd"] != "AAPL" || body["stex_tp"] != "ND") && (body["stk_cd"] != "" || body["stex_tp"] != "") {
					return map[string]any{"return_code": 2, "return_msg": "fixture invalid symbol/exchange pair"}, false
				}
				return map[string]any{"return_code": 20, "return_msg": "[2000](571758:fixture no history)"}, false
			})
			request := func(query string) int {
				route := "inquire-ccnl"
				if pending {
					route = "inquire-nccs"
				}
				req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/"+route+"?"+query, nil)
				req.Header.Set("X-Execution-Broker", "kiwoom")
				req.Header.Set("X-Execution-Profile", "prod")
				resp, err := app.Test(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				var body map[string]any
				if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode == 200 && (body["rt_cd"] != "0" || len(asArray(body["output"])) != 0) {
					t.Fatalf("no history was not an empty success: %v", body)
				}
				return resp.StatusCode
			}
			for _, query := range []string{"PDNO=AAPL&OVRS_EXCG_CD=NASD&ORD_STRT_DT=20261020&ORD_END_DT=20261021", "OVRS_EXCG_CD=NASD"} {
				if status := request(query); status != 200 {
					t.Fatalf("read returned HTTP %d", status)
				}
			}
			for _, query := range []string{"PDNO=AAPL&OVRS_EXCG_CD=unknown", "PDNO=AAPL"} {
				if status := request(query); status != 400 {
					t.Fatalf("invalid or missing exchange accepted: HTTP %d", status)
				}
			}
			// Gateway adds the KST covering day (ET 20261021 ends 20261022 KST) after the ET range.
			if strings.Join(ledgerDates, ",") != "20261020,20261021,20261022," {
				t.Fatalf("requested ledger dates changed or invalid request reached broker: %q", ledgerDates)
			}
		})
	}
}

func TestOverseasOrdersEmptyVersusUnverifiedDay(t *testing.T) {
	for _, provider := range []string{"ls", "kiwoom"} {
		t.Run(provider, func(t *testing.T) {
			rows := any([]any{})
			app := overseasDailyFixture(t, provider, func(_ map[string]any, _ string) (map[string]any, bool) {
				return overseasDailyResponse(provider, rows), false
			})
			status, body := overseasHistoryRequest(t, app, provider, "ORD_STRT_DT=20261018")
			if status != 200 || len(firstArrayObjectsByKeys(body, "output")) != 0 || body["output"] == nil {
				t.Fatalf("explicit empty list: HTTP %d %v", status, body)
			}
			// No successful live evidence establishes null/omitted as zero.
			rows = nil
			status, body = overseasHistoryRequest(t, app, provider, "ORD_STRT_DT=20261018")
			if status != 502 || body["output"] != nil || body["message"] != "주문 조회 실패" {
				t.Fatalf("unverified list exposed as empty: HTTP %d %v", status, body)
			}
		})
	}
}

func TestOverseasOrdersLSNoHistoryResponse(t *testing.T) {
	// Sanitized production shape (2026-10-20): HTTP 200, 02679, empty
	// OutBlock3, tr_cont N. Do not infer zero from the error text alone.
	for _, tc := range []struct {
		name string
		code string
		rows any
		more bool
		want int
	}{
		{"observed-empty", "02679", []any{}, false, 200},
		{"other-business-error", "99999", []any{}, false, 502},
		{"unverified-null", "02679", nil, false, 502},
		{"contradictory-rows", "02679", []any{map[string]any{"OrdNo": 1}}, false, 502},
		{"incomplete-page", "02679", []any{}, true, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			app := overseasDailyFixture(t, "ls", func(_ map[string]any, _ string) (map[string]any, bool) {
				calls++
				return map[string]any{"rsp_cd": tc.code, "rsp_msg": "조회내역이 없습니다.",
					"COSAQ00102OutBlock3": tc.rows, "fixture_cursor": "next-page"}, tc.more
			})
			for _, route := range []string{"inquire-ccnl", "inquire-nccs"} {
				req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/"+route+"?ORD_STRT_DT=20261018", nil)
				req.Header.Set("X-Execution-Broker", "ls")
				req.Header.Set("X-Execution-Profile", "prod")
				resp, err := app.Test(req, testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				var body map[string]any
				json.NewDecoder(resp.Body).Decode(&body)
				resp.Body.Close()
				if resp.StatusCode != tc.want {
					t.Fatalf("%s: HTTP %d want %d: %v", route, resp.StatusCode, tc.want, body)
				}
				if tc.want == 200 {
					rows, ok := body["output"].([]any)
					if !ok || len(rows) != 0 || body["rt_cd"] != "0" {
						t.Fatalf("verified empty day: %v", body)
					}
				} else if body["output"] != nil || body["message"] != "주문 조회 실패" {
					t.Fatalf("unverified response exposed as empty/raw error: %v", body)
				}
			}
			wantCalls := 2
			if tc.want == 200 {
				wantCalls = 4 // Two routes, each requiring both markets.
			}
			if calls != wantCalls {
				t.Fatalf("unexpected retry/page calls: %d", calls)
			}
		})
	}
}

func TestOverseasOrdersLSNoHistoryRange(t *testing.T) {
	fail := false
	calls := 0
	app := overseasDailyFixture(t, "ls", func(body map[string]any, _ string) (map[string]any, bool) {
		calls++
		if mapString(body, "OrdDt") == "20261018" {
			return map[string]any{"rsp_cd": "02679", "rsp_msg": "조회내역이 없습니다.", "COSAQ00102OutBlock3": []any{}}, false
		}
		if fail {
			return map[string]any{"rsp_cd": "99999", "rsp_msg": "fixture failure"}, false
		}
		if mapString(body, "OrdMktCode") == "81" {
			return overseasDailyResponse("ls", []any{}), false
		}
		return overseasDailyResponse("ls", []any{map[string]any{"OrdNo": 1, "ShtnIsuNo": "AAPL", "OrdQty": 1}}), false
	})
	status, body := overseasHistoryRequest(t, app, "ls", "ORD_STRT_DT=20261018&ORD_END_DT=20261019")
	rows := firstArrayObjectsByKeys(body, "output")
	if status != 200 || len(rows) != 1 || rows[0]["ord_dt"] != "20261019" || calls != 4 {
		t.Fatalf("empty day stopped range or lost date: HTTP %d calls=%d %v", status, calls, body)
	}
	fail, calls = true, 0
	status, body = overseasHistoryRequest(t, app, "ls", "ORD_STRT_DT=20261018&ORD_END_DT=20261019")
	if status != 502 || body["output"] != nil || calls != 3 {
		t.Fatalf("later failure converted to empty success: HTTP %d calls=%d %v", status, calls, body)
	}
}

func TestOverseasOrdersKiwoomNoHistoryResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		code   int
		detail string
		rows   any
		omit   bool
		want   int
	}{
		{"empty", 20, "571758", []any{}, false, 200},
		{"null", 20, "571758", nil, false, 200},
		{"missing", 20, "571758", nil, true, 200},
		{"other-detail", 20, "571759", []any{}, false, 502},
		{"detail-prefix", 20, "5717580", []any{}, false, 502},
		{"detail-suffix", 20, "1571758", []any{}, false, 502},
		{"other-code", 21, "571758", []any{}, false, 502},
		{"contradictory-rows", 20, "571758", []any{map[string]any{"ord_no": "1"}}, false, 502},
		{"malformed-list", 20, "571758", map[string]any{}, false, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			message := "해당 계좌의 체결내역이 없습니다."
			app := overseasDailyFixture(t, "kiwoom", func(_ map[string]any, _ string) (map[string]any, bool) {
				calls++
				raw := map[string]any{"return_code": tc.code, "return_msg": "[2000](" + tc.detail + ":" + message + ")"}
				if !tc.omit {
					raw["result_list"] = tc.rows
				}
				return raw, false
			})
			for _, route := range []string{"inquire-ccnl", "inquire-nccs"} {
				if route == "inquire-nccs" {
					message = "해당 계좌의미체결내역이 없습니다."
				}
				req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/"+route+"?ORD_STRT_DT=20261018", nil)
				req.Header.Set("X-Execution-Broker", "kiwoom")
				req.Header.Set("X-Execution-Profile", "prod")
				resp, err := app.Test(req, testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				var body map[string]any
				if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != tc.want {
					t.Fatalf("%s: HTTP %d want %d: %v", route, resp.StatusCode, tc.want, body)
				}
				if tc.want == 200 {
					rows, ok := body["output"].([]any)
					if !ok || len(rows) != 0 || body["rt_cd"] != "0" {
						t.Fatalf("no-history response: %v", body)
					}
				} else if body["output"] != nil || body["message"] != "주문 조회 실패" {
					t.Fatalf("invalid response exposed as success/raw error: %v", body)
				}
			}
			// 2 routes x one page per day: success covers ET day 20261018 + KST covering day
			// 20261019 (4 calls); an invalid response aborts at the first day (2 calls).
			wantCalls := 4
			if tc.want != 200 {
				wantCalls = 2
			}
			if calls != wantCalls {
				t.Fatalf("unexpected retry/page calls: %d", calls)
			}
		})
	}
}

func TestOverseasOrdersKiwoomNoHistoryRangeAndMiddlePage(t *testing.T) {
	calls := 0
	failLastPage := false
	app := overseasDailyFixture(t, "kiwoom", func(request map[string]any, cursor string) (map[string]any, bool) {
		calls++
		date := mapString(request, "ord_dt")
		if date == "20261018" || cursor == "page2" {
			return map[string]any{"return_code": 20, "return_msg": "[2000](571758:해당 계좌의 체결내역이 없습니다.)",
				"fixture_cursor": "page3"}, cursor == "page2"
		}
		if failLastPage && cursor == "page3" {
			return map[string]any{"return_code": 20, "return_msg": "[2000](571759:fixture failure)"}, false
		}
		raw := overseasDailyResponse("kiwoom", []any{map[string]any{"ord_no": cursor + "1", "stk_cd": "AAPL", "ord_qty": "1"}})
		raw["fixture_cursor"] = "page2"
		return raw, cursor == ""
	})
	query := "ORD_STRT_DT=20261018&ORD_END_DT=20261019"
	status, body := overseasHistoryRequest(t, app, "kiwoom", query)
	rows := firstArrayObjectsByKeys(body, "output")
	// Dates 18 (empty), 19 (3 pages) plus the KST covering day 20 (3 pages): 7 calls.
	if status != 200 || calls != 7 || len(rows) != 4 || rows[0]["odno"] != "1" || rows[1]["odno"] != "page31" ||
		rows[0]["ord_dt"] != "20261019" || rows[1]["ord_dt"] != "20261019" ||
		rows[2]["ord_dt"] != "20261020" || rows[3]["ord_dt"] != "20261020" {
		t.Fatalf("empty day/page lost traversal or rows: HTTP %d calls=%d %v", status, calls, body)
	}
	failLastPage, calls = true, 0
	status, body = overseasHistoryRequest(t, app, "kiwoom", query)
	if status != 502 || body["output"] != nil || calls != 4 {
		t.Fatalf("later failure hidden by no-history page: HTTP %d calls=%d %v", status, calls, body)
	}
}

func TestOverseasOrdersEightDayBudget(t *testing.T) {
	for _, provider := range []string{"ls", "kiwoom"} {
		t.Run(provider, func(t *testing.T) {
			calls := 0
			dates := []string{}
			app := overseasDailyFixture(t, provider, func(body map[string]any, _ string) (map[string]any, bool) {
				calls++
				if provider == "ls" {
					// Conservative synthetic coordinator wait of 1.1s on EVERY
					// call (including the first), plus 100ms broker latency.
					time.Sleep(1200 * time.Millisecond)
					dates = append(dates, mapString(body, "OrdDt"))
				} else {
					time.Sleep(100 * time.Millisecond)
					if calls == 4 {
						return map[string]any{"return_code": 1700, "return_msg": "fixture rate limit"}, false
					}
					dates = append(dates, mapString(body, "ord_dt"))
				}
				return overseasDailyResponse(provider, []any{}), false
			})
			start := time.Now()
			status, body := overseasHistoryRequest(t, app, provider, "ORD_STRT_DT=20261014&ORD_END_DT=20261021&OVRS_EXCG_CD=NASD")
			elapsed := time.Since(start)
			wantCalls := 8
			if provider == "kiwoom" {
				wantCalls = 10 // 8 ET days + 1 KST covering day, one date retried after the real client cooldown (== maxCalls)
			}
			if status != 200 || body["rt_cd"] != "0" || calls != wantCalls || elapsed >= 15*time.Second {
				t.Fatalf("eight-day budget: HTTP %d calls=%d elapsed=%s %v", status, calls, elapsed, body)
			}
			wantDates := "20261014,20261015,20261016,20261017,20261018,20261019,20261020,20261021"
			if provider == "kiwoom" {
				wantDates += ",20261022" // KST covering day
			}
			if strings.Join(dates, ",") != wantDates {
				t.Fatalf("retry lost or duplicated ledger dates: %v", dates)
			}
			t.Logf("eight days complete: calls=%d elapsed=%s caller_budget=15s", calls, elapsed)
		})
	}
}

func TestOverseasOrdersDeadlineStopsUpstream(t *testing.T) {
	d, app, transport, _ := n6Harness(t)
	// Inject a short request budget while the upstream stays slower than it.
	const budget, fixtureDelay = 300 * time.Millisecond, 600 * time.Millisecond
	d.OverseasRequestTimeout = budget
	transport.reply = func(_ map[string]any) (map[string]any, map[string]string) {
		time.Sleep(fixtureDelay)
		return overseasDailyResponse("ls", []any{}), map[string]string{"tr_cont": "N"}
	}
	RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), d)
	start := time.Now()
	status, body := overseasHistoryRequest(t, app, "ls", "ORD_STRT_DT=20261014&ORD_END_DT=20261021&OVRS_EXCG_CD=NASD")
	elapsed := time.Since(start)
	if status != 504 || elapsed >= fixtureDelay || transport.calls.Load() != 1 || body["output"] != nil ||
		body["message"] != "주문 조회 시간 초과. 다시 조회해 주세요" {
		t.Fatalf("deadline must cancel upstream without next date/retry: HTTP %d calls=%d elapsed=%s %v", status, transport.calls.Load(), elapsed, body)
	}
	t.Logf("slow upstream cancelled: calls=%d elapsed=%s injected_budget=%s", transport.calls.Load(), elapsed, budget)
}

func TestOverseasOrdersKISWildcardNormalization(t *testing.T) {
	var seenPath, seenTRID, seenExcg, seenPDNO string
	expires := time.Now().In(time.FixedZone("KST", 9*3600)).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"test-only","access_token_token_expired":"%s"}`, expires)
			return
		}
		seenPath = r.URL.Path
		seenTRID = r.Header.Get("tr_id")
		seenExcg = r.URL.Query().Get("OVRS_EXCG_CD")
		seenPDNO = r.URL.Query().Get("PDNO")
		fmt.Fprint(w, `{"rt_cd":"0","msg1":"OK","output":[]}`)
	}))
	defer server.Close()

	manager := auth.NewManager(&config.Config{
		MyApp: "test-app", MySec: "test-sec", ProdUrl: server.URL,
		MyAcctStock: "00000000", MyProd: "01",
	})
	deps := &Deps{Auth: manager, KIS: kis.NewClient(manager), DataRoot: t.TempDir()}
	app := fiber.New()
	RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), deps)

	// 1. KIS inquire-nccs (TTTS3018R, inquire_nccs.py:49): NASD queries all US markets
	// (NASDAQ/NYSE/AMEX) and blank breaks pagination; "" / "%" / "ALL" -> "NASD", explicit exchange preserved.
	for _, tc := range []struct {
		name     string
		query    string
		wantExcg string
	}{
		{"percent-to-NASD-all-US", "OVRS_EXCG_CD=%25&SORT_SQN=DS", "NASD"},
		{"all-to-NASD-all-US", "OVRS_EXCG_CD=ALL&SORT_SQN=DS", "NASD"},
		{"lower-all-to-NASD-all-US", "ovrs_excg_cd=%20all%20&SORT_SQN=DS", "NASD"},
		{"blank-to-NASD-all-US", "OVRS_EXCG_CD=&SORT_SQN=DS", "NASD"},
		{"explicit-nyse-preserved", "OVRS_EXCG_CD=NYSE&SORT_SQN=DS", "NYSE"},
		{"explicit-sehk-preserved", "OVRS_EXCG_CD=SEHK&SORT_SQN=DS", "SEHK"},
	} {
		t.Run("inquire-nccs_TTTS3018R_NASD_all_US/"+tc.name, func(t *testing.T) {
			seenPath, seenTRID, seenExcg, seenPDNO = "", "", "", ""
			req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/inquire-nccs?"+tc.query, nil)
			req.Header.Set("X-Execution-Broker", "kis")
			req.Header.Set("X-Execution-Profile", "prod")
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 200 || seenPath != "/uapi/overseas-stock/v1/trading/inquire-nccs" || seenTRID != "TTTS3018R" || seenExcg != tc.wantExcg {
				t.Fatalf("HTTP %d path=%q tr=%q OVRS_EXCG_CD=%q want=%q", resp.StatusCode, seenPath, seenTRID, seenExcg, tc.wantExcg)
			}
		})
	}

	// 2. KIS inquire-ccnl: prod normalizes wildcards to "%"; explicit values stay intact.
	baseCCNL := "ORD_STRT_DT=20261210&ORD_END_DT=20261210&SLL_BUY_DVSN=00&CCLD_NCCS_DVSN=00&SORT_SQN=DS"
	for _, tc := range []struct {
		name     string
		profile  string
		query    string
		wantPDNO string
		wantExcg string
	}{
		{"prod-blank-and-percent", "prod", baseCCNL + "&PDNO=&OVRS_EXCG_CD=%25", "%", "%"},
		{"prod-all", "prod", baseCCNL + "&PDNO=ALL&OVRS_EXCG_CD=all", "%", "%"},
		{"prod-explicit", "prod", baseCCNL + "&PDNO=AAPL&OVRS_EXCG_CD=NYSE", "AAPL", "NYSE"},
		{"vps-percent-to-blank", "paper", baseCCNL + "&PDNO=%25&OVRS_EXCG_CD=%25", "", ""},
		{"vps-all-to-blank", "paper", baseCCNL + "&PDNO=ALL&OVRS_EXCG_CD=ALL", "", ""},
		{"vps-explicit", "paper", baseCCNL + "&PDNO=AAPL&OVRS_EXCG_CD=NYSE", "AAPL", "NYSE"},
	} {
		t.Run("ccnl/"+tc.name, func(t *testing.T) {
			seenPath, seenTRID, seenExcg, seenPDNO = "", "", "", ""
			req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/inquire-ccnl?"+tc.query, nil)
			req.Header.Set("X-Execution-Broker", "kis")
			req.Header.Set("X-Execution-Profile", tc.profile)
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 200 || seenPath != "/uapi/overseas-stock/v1/trading/inquire-ccnl" || seenPDNO != tc.wantPDNO || seenExcg != tc.wantExcg {
				t.Fatalf("HTTP %d path=%q PDNO=%q (want %q) OVRS_EXCG_CD=%q (want %q)", resp.StatusCode, seenPath, seenPDNO, tc.wantPDNO, seenExcg, tc.wantExcg)
			}
		})
	}
}

func TestOverseasOrdersAllBrokerWildcardAccountScope(t *testing.T) {
	t.Run("ls-inquire-nccs-wildcard", func(t *testing.T) {
		var seen []string
		app := overseasDailyFixture(t, "ls", func(body map[string]any, _ string) (map[string]any, bool) {
			market := mapString(body, "OrdMktCode")
			seen = append(seen, market+":"+mapString(body, "IsuNo"))
			symbol := "AAPL"
			if market == "81" {
				symbol = "IBM"
			}
			return overseasDailyResponse("ls", []any{map[string]any{
				"OrdNo": market, "OrdMktCode": market, "ShtnIsuNo": symbol, "OrdQty": 2, "UnercQty": 1,
			}}), false
		})
		req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/inquire-nccs?OVRS_EXCG_CD=%25&PDNO=%25&SORT_SQN=DS", nil)
		req.Header.Set("X-Execution-Broker", "ls")
		req.Header.Set("X-Execution-Profile", "prod")
		resp, err := app.Test(req, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		rows := firstArrayObjectsByKeys(body, "output")
		if resp.StatusCode != 200 || strings.Join(seen, ",") != "82:,81:" || len(rows) != 2 ||
			rows[0]["pdno"] != "AAPL" || rows[1]["pdno"] != "IBM" {
			t.Fatalf("LS wildcard nccs failed: HTTP %d seen=%v body=%v", resp.StatusCode, seen, body)
		}
	})

	t.Run("kiwoom-wildcard-both-routes", func(t *testing.T) {
		for _, route := range []string{"inquire-nccs", "inquire-ccnl"} {
			var seenPairs []string
			app := overseasDailyFixture(t, "kiwoom", func(body map[string]any, _ string) (map[string]any, bool) {
				seenPairs = append(seenPairs, mapString(body, "stk_cd")+"|"+mapString(body, "stex_tp"))
				return overseasDailyResponse("kiwoom", []any{
					map[string]any{"ord_no": "1", "stk_cd": "AAPL", "ord_qty": "2", "ord_remnq": "1", "ord_time": "10:00:00"},
					map[string]any{"ord_no": "2", "stk_cd": "MSFT", "ord_qty": "3", "ord_remnq": "2", "ord_time": "10:01:00"},
				}), false
			})
			req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/"+route+"?PDNO=%25&OVRS_EXCG_CD=%25&ORD_STRT_DT=20261210&ORD_END_DT=20261210", nil)
			req.Header.Set("X-Execution-Broker", "kiwoom")
			req.Header.Set("X-Execution-Profile", "prod")
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			var body map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			rows := firstArrayObjectsByKeys(body, "output")
			// Two ledger calls (ET day + KST covering day), each with the wildcard pair omitted ("|").
			// The fixture returns the same two rows for each call, hence four rows.
			if resp.StatusCode != 200 || strings.Join(seenPairs, ",") != "|,|" || len(rows) != 4 ||
				rows[0]["pdno"] != "AAPL" || rows[1]["pdno"] != "MSFT" {
				t.Fatalf("kiwoom %s wildcard failed: HTTP %d seen=%v body=%v", route, resp.StatusCode, seenPairs, body)
			}
		}
	})

	t.Run("toss-wildcard-symbol-omitted-and-empty-venue", func(t *testing.T) {
		var seenSymbol string
		app := overseasTossFixture(t, func(w http.ResponseWriter, r *http.Request) {
			seenSymbol = r.URL.Query().Get("symbol")
			json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{
				"orders": []any{
					overseasTossOrder(1, "AAPL", "2026-10-20T23:30:00+09:00"),
					overseasTossOrder(2, "MSFT", "2026-10-20T23:31:00+09:00"),
				},
				"hasNext": false,
			}})
		})
		status, body := overseasHistoryRequest(t, app, "toss", "PDNO=%25&OVRS_EXCG_CD=%25&ORD_STRT_DT=20261020&ORD_END_DT=20261020")
		rows := firstArrayObjectsByKeys(body, "output")
		if status != 200 || seenSymbol != "" || len(rows) != 2 {
			t.Fatalf("toss wildcard failed: HTTP %d seenSymbol=%q rows=%d body=%v", status, seenSymbol, len(rows), body)
		}
		if v, ok := rows[0]["ovrs_excg_cd"]; !ok || v != "" {
			t.Fatalf("toss row must expose explicit empty ovrs_excg_cd, got %#v (ok=%v)", v, ok)
		}
	})
}

func TestOverseasOrdersLateResponseKeepsRequestScope(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	app := overseasTossFixture(t, func(w http.ResponseWriter, r *http.Request) {
		symbol := r.URL.Query().Get("symbol")
		if symbol == "AAPL" {
			close(started)
			<-release
		}
		json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{
			"orders": []any{overseasTossOrder(1, symbol, "2026-10-20T23:30:00+09:00")}, "hasNext": false,
		}})
	})
	done := make(chan map[string]any, 1)
	go func() {
		_, body := overseasHistoryRequest(t, app, "toss", "PDNO=AAPL")
		done <- body
	}()
	select {
	case <-started:
	case <-time.After(testWaitLimit(t)):
		close(release)
		t.Fatal("first request never started")
	}
	_, newer := overseasHistoryRequest(t, app, "toss", "PDNO=MSFT")
	close(release)
	older := <-done
	for symbol, body := range map[string]map[string]any{"AAPL": older, "MSFT": newer} {
		rows := firstArrayObjectsByKeys(body, "output")
		if len(rows) != 1 || rows[0]["pdno"] != symbol {
			t.Fatalf("late response scope mixed: %s %v", symbol, body)
		}
	}
}

func TestF4LSNoHistoryOnContinuationFails(t *testing.T) {
	calls := 0
	app := overseasDailyFixture(t, "ls", func(_ map[string]any, cursor string) (map[string]any, bool) {
		calls++
		if cursor == "" {
			return map[string]any{"rsp_cd": "00000", "COSAQ00102OutBlock3": []any{map[string]any{"OrdNo": 1, "ShtnIsuNo": "AAPL"}}, "fixture_cursor": "page-2"}, true
		}
		return map[string]any{"rsp_cd": "02679", "rsp_msg": "조회내역이 없습니다.", "COSAQ00102OutBlock3": []any{}}, false
	})
	status, body := overseasHistoryRequest(t, app, "ls", "ORD_STRT_DT=20261020")
	if status != 502 || calls != 2 || body["output"] != nil || body["rt_cd"] == "0" {
		t.Fatalf("status=%d calls=%d partial=%v", status, calls, body["output"] != nil)
	}
}
