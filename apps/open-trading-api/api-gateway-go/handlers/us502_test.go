package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestUS502LSBalanceNoDataUsesSharedReadContract(t *testing.T) {
	for _, tc := range []struct {
		name    string
		missing bool
		code    string
		want    int
	}{
		{"empty", false, "02679", 200},
		{"missing-list", true, "02679", 502},
		{"other-error", false, "99999", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, app, transport, _ := n6Harness(t)
			recovered := false
			transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
				if req["tr"] != "COSOQ00201" {
					t.Error("unexpected TR")
				}
				raw := map[string]any{"rsp_cd": tc.code, "rsp_msg": "조회내역이 없습니다."}
				if !tc.missing {
					raw["COSOQ00201OutBlock4"] = []any{}
				}
				if recovered {
					raw["rsp_cd"] = "00000"
					raw["COSOQ00201OutBlock4"] = []any{map[string]any{"ShtnIsuNo": "AAPL", "AstkBalQty": "1"}}
				}
				return raw, map[string]string{"tr_cont": "N"}
			}
			RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), d)
			read := func() (int, map[string]any) {
				req := httptest.NewRequest("GET", "/api/overseas-stock/account/inquire-balance?OVRS_EXCG_CD=NASD&TR_CRCY_CD=USD", nil)
				req.Header.Set("X-Execution-Broker", "ls")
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
			status, body := read()
			if status != tc.want {
				t.Fatalf("status=%d body=%v", status, body)
			}
			if status == 200 {
				if rows, ok := body["output1"].([]any); !ok || len(rows) != 0 {
					t.Fatal("empty holdings not explicit")
				}
				if asMap(body["output2"])["tot_evlu_pfls_amt"] != "" {
					t.Fatal("unknown amount became zero")
				}
			}
			recovered = true
			status, body = read()
			if status != 200 || len(asArray(body["output1"])) != 1 || transport.calls.Load() != 2 {
				t.Fatal("failure/empty balance cached or retried")
			}
		})
	}
}
