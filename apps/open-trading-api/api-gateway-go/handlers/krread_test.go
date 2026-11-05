package handlers

import (
	"context"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestKRREADLSEmptyCurrentBook(t *testing.T) {
	for _, history := range []bool{false, true} {
		name := "pending"
		if history {
			name = "history"
		}
		t.Run(name, func(t *testing.T) {
			calls := 0
			d := sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
				calls++
				if req["tr"] != "t0425" {
					t.Fatal("unexpected TR")
				}
				return map[string]any{"rsp_cd": "00000", "rsp_msg": "조회가 완료되었습니다."}, "", ""
			})
			app := fiber.New()
			app.Get("/", func(c *fiber.Ctx) error {
				if history {
					return lsOrderHistory(c, d, "prod")
				}
				return lsPending(c, d, "prod")
			})
			status, body := sweepResponse(t, app, "/")
			data := asMap(body["data"])
			orders, ok := data["orders"].([]any)
			if status != 200 || !ok || len(orders) != 0 || data["total_count"] != float64(0) || calls != 1 {
				t.Fatalf("empty book: status=%d body=%v calls=%d", status, body, calls)
			}
		})
	}
}

func TestKRREADLSBlocklessReplyStaysStrict(t *testing.T) {
	for _, tc := range []struct {
		name, tr string
		mutate   func(map[string]any)
		later    bool
	}{
		{name: "other-message", tr: "t0425", mutate: func(raw map[string]any) { raw["rsp_msg"] = "일시 오류" }},
		{name: "partial-block", tr: "t0425", mutate: func(raw map[string]any) { raw["t0425OutBlock1"] = []any{} }},
		{name: "other-TR", tr: "t0424"},
		{name: "later-page", tr: "t0425", later: true},
		{name: "continuation-header", tr: "t0425", mutate: func(raw map[string]any) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			d := sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
				calls++
				if tc.later && calls == 1 {
					return map[string]any{"rsp_cd": "00000", "t0425OutBlock": map[string]any{"cts_ordno": "next"}, "t0425OutBlock1": []any{}}, "Y", "page-2"
				}
				raw := map[string]any{"rsp_cd": "00000", "rsp_msg": "조회가 완료되었습니다."}
				if tc.mutate != nil {
					tc.mutate(raw)
				}
				if tc.name == "continuation-header" {
					return raw, "Y", "next"
				}
				return raw, "N", ""
			})
			_, err := lsDomesticPages(context.Background(), d.LS, "prod", tc.tr, map[string]any{tc.tr + "InBlock": map[string]any{"cts_ordno": "", "cts_expcode": ""}})
			wantCalls := 1
			if tc.later {
				wantCalls = 2
			}
			if err == nil || calls != wantCalls {
				t.Fatalf("incomplete/malformed book accepted: err=%v calls=%d", err, calls)
			}
		})
	}
}
