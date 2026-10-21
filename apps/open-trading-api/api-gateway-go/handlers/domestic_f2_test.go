package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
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
