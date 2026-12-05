package handlers

import (
	"encoding/json"
	"fmt"
	"github.com/gofiber/fiber/v2"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// The overseas TRs have transport keys, not body CTS fields. Cover the same
// completion rules without treating a terminal transport key as body CTS.
func TestF4LSOverseasContinuation(t *testing.T) {
	for _, balance := range []bool{true, false} {
		for _, cont := range []string{"0", "N", "Y", " "} {
			for _, key := range []string{"", "page-2"} {
				t.Run(fmt.Sprintf("balance=%v/%s/key=%s", balance, cont, key), func(t *testing.T) {
					f4OverseasCase(t, balance, cont, key, "")
				})
			}
		}
		for _, mode := range []string{"middle-failure", "call-budget", "deadline", "repeat-key"} {
			if mode == "deadline" && !balance {
				continue // Existing TestOverseasOrdersDeadlineStopsUpstream covers orders.
			}
			t.Run(fmt.Sprintf("balance=%v/%s", balance, mode), func(t *testing.T) { f4OverseasCase(t, balance, "Y", "page-2", mode) })
		}
	}
}

func f4OverseasCase(t *testing.T, balance bool, cont, key, mode string) {
	d, app, transport, _ := n6Harness(t)
	// The deadline case injects a short request budget and keeps the
	// upstream slower than it; the other cases keep the production budget.
	const deadlineBudget, deadlineFixtureDelay = 300 * time.Millisecond, 600 * time.Millisecond
	if mode == "deadline" {
		d.OverseasRequestTimeout = deadlineBudget
	}
	var calls atomic.Int32
	tr, rowsKey, outputKey := "COSAQ00102", "COSAQ00102OutBlock3", "output"
	if balance {
		tr, rowsKey, outputKey = "COSOQ00201", "COSOQ00201OutBlock4", "output1"
	}
	var originalInput string
	transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
		call := int(calls.Add(1))
		if req["tr"] != tr {
			t.Fatal("unexpected TR")
		}
		input, _ := json.Marshal(req["body"])
		if call == 1 {
			originalInput = string(input)
		} else if string(input) != originalInput {
			t.Error("query changed across pages")
		}
		next, header, code := key, cont, "00000"
		if call > 1 {
			if mapString(req, "continuation_key") != fmt.Sprintf("page-%d", call) {
				t.Error("wrong next key")
			}
			next, header = "", "N"
			if mode == "middle-failure" {
				code = "ERR"
			}
		}
		if mode == "call-budget" {
			next, header = fmt.Sprintf("page-%d", call+1), "Y"
		}
		if mode == "repeat-key" {
			next, header = "page-2", "Y"
		}
		if mode == "deadline" {
			time.Sleep(deadlineFixtureDelay)
		}
		raw := map[string]any{"rsp_cd": code, rowsKey: []any{map[string]any{"ShtnIsuNo": fmt.Sprintf("ROW%d", call), "OrdNo": call, "OrdQty": 1, "AstkBalQty": 1}}}
		if balance {
			raw["COSOQ00201OutBlock2"] = map[string]any{"ConvEvalPnlAmt": 100 * call}
			raw["COSOQ00201OutBlock3"] = []any{}
			if call == 2 {
				raw["COSOQ00201OutBlock3"] = []any{map[string]any{"CrcyCode": "USD", "FcurrBuyAmt": 10}}
			}
		}
		return raw, map[string]string{"tr_cont": header, "tr_cont_key": next}
	}
	// Exercise the request deadline (production 12s, injected shorter here),
	// without a shorter caller timeout.
	app.Get("/f4-overseas", func(c *fiber.Ctx) error {
		var result fiber.Map
		var err error
		if balance {
			result, err = overseasBalance(c, d, "ls", "prod")
		} else {
			result, err = overseasOrders(c, d, "ls", "prod", false)
		}
		if err != nil {
			return c.Status(502).JSON(fiber.Map{"failed": true})
		}
		return c.JSON(result)
	})
	start := time.Now()
	resp, err := app.Test(httptest.NewRequest("GET", "/f4-overseas?ORD_STRT_DT=20261020&OVRS_EXCG_CD=NASD", nil), 15000)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if mode == "deadline" {
		if elapsed >= deadlineFixtureDelay {
			t.Fatalf("request budget was not enforced: %s", elapsed)
		}
		t.Logf("%s fixture cancelled after %s", deadlineFixtureDelay, elapsed)
	}
	var result map[string]any
	if err = json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	valid := (cont != "Y" || key != "") && mode == ""
	wantCalls := 1
	if cont == "Y" && key != "" {
		wantCalls = 2
	}
	if mode == "call-budget" {
		wantCalls = 10
	}
	if mode == "deadline" {
		wantCalls = 1
	}
	if (resp.StatusCode == 200) != valid || int(calls.Load()) != wantCalls {
		t.Fatalf("status=%d calls=%d want success=%v calls=%d", resp.StatusCode, calls.Load(), valid, wantCalls)
	}
	if !valid {
		if result[outputKey] != nil || result["rt_cd"] == "0" {
			t.Fatal("partial success")
		}
		return
	}
	rows := firstArrayObjectsByKeys(result, outputKey)
	if len(rows) != wantCalls || rows[len(rows)-1][map[bool]string{true: "ovrs_pdno", false: "pdno"}[balance]] != fmt.Sprintf("ROW%d", wantCalls) {
		t.Fatalf("lost page rows: count=%d", len(rows))
	}
	if balance && wantCalls == 2 {
		summary := asMap(result["output2"])
		if summary["ovrs_rlzt_pfls_amt2"] != "100" || summary["frcr_buy_amt_smtl2"] != "10" {
			t.Fatal("first totals or later currency lost")
		}
	}
}
