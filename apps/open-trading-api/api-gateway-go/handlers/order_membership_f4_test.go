package handlers

import (
	"github.com/gofiber/fiber/v2"
	"net/http/httptest"
	"testing"
)

// Only the fresh read function is invoked; no preview/prepare/submit endpoint.
func TestF4OriginalOrderContinuation(t *testing.T) {
	for _, cont := range []string{"0", "N", "Y", " "} {
		for _, cts := range []string{"", "500"} {
			t.Run(cont+"/cts="+cts, func(t *testing.T) {
				f4OriginalOrderCase(t, cont, cts, false)
			})
		}
	}
	t.Run("middle-failure", func(t *testing.T) { f4OriginalOrderCase(t, "Y", "500", true) })
}

func f4OriginalOrderCase(t *testing.T, cont, cts string, failSecond bool) {
	d, app, transport, _ := n6Harness(t)
	calls := 0
	transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
		calls++
		if req["tr"] != "t0425" {
			t.Fatal("non-read TR")
		}
		input := asMap(asMap(req["body"])["t0425InBlock"])
		rows := []any{map[string]any{"ordno": "123", "expcode": "005930", "medosu": "매수", "exchname": "KRX", "hogagb": "00"}}
		next, header, code := cts, cont, "00000"
		if calls > 1 {
			if calls != 2 || input["cts_ordno"] != "500" || req["continuation_key"] != "page-2" {
				t.Fatal("wrong continuation")
			}
			rows, next, header = []any{}, "", "0"
			if failSecond {
				code = "ERR"
			}
		}
		return map[string]any{"rsp_cd": code, "t0425OutBlock": map[string]any{"cts_ordno": next}, "t0425OutBlock1": rows}, map[string]string{"tr_cont": header, "tr_cont_key": "page-2"}
	}
	app.Get("/f4-original", func(c *fiber.Ctx) error {
		row, err := lsFreshOriginalOrder(c, d, "prod", OrderResolutionRequest{OrderNo: "123", StockCode: "005930", Action: "BUY"})
		if err != nil {
			return err
		}
		return c.JSON(row)
	})
	resp, err := app.Test(httptest.NewRequest("GET", "/f4-original", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	valid := ((cont != "Y" && cts == "") || (cont == "Y" && cts != "")) && !failSecond
	wantCalls := 1
	if cont == "Y" && cts != "" {
		wantCalls = 2
	}
	if (resp.StatusCode == 200) != valid || calls != wantCalls {
		t.Fatalf("status=%d calls=%d want success=%v calls=%d", resp.StatusCode, calls, valid, wantCalls)
	}
}

func TestF4OriginalOrderMatchesAlphanumericCodeAcrossPrefix(t *testing.T) {
	d, app, transport, _ := n6Harness(t)
	transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
		if req["tr"] != "t0425" {
			t.Fatal("non-read TR")
		}
		return map[string]any{
			"rsp_cd":        "00000",
			"t0425OutBlock": map[string]any{},
			"t0425OutBlock1": []any{map[string]any{
				"ordno": "123", "expcode": "A0005D0", "medosu": "매수", "exchname": "KRX", "hogagb": "00",
			}},
		}, map[string]string{"tr_cont": "0"}
	}
	app.Get("/original/:code", func(c *fiber.Ctx) error {
		row, err := lsFreshOriginalOrder(c, d, "prod", OrderResolutionRequest{
			OrderNo: "123", StockCode: c.Params("code"), Action: "BUY",
		})
		if err != nil {
			return err
		}
		return c.JSON(row)
	})
	for code, want := range map[string]int{"0005D0": 200, "000050": 400} {
		res, err := app.Test(httptest.NewRequest("GET", "/original/"+code, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("%s status = %d, want %d", code, res.StatusCode, want)
		}
	}
}
