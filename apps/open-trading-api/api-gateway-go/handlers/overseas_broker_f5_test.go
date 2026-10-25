package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestF5OverseasBalanceErrorMessage(t *testing.T) {
	for _, mode := range []string{"deadline", "call-budget", "success"} {
		t.Run(mode, func(t *testing.T) {
			d, app, transport, _ := n6Harness(t)
			var logs bytes.Buffer
			previous := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(previous)
			calls := 0
			transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
				calls++
				if req["tr"] != "COSOQ00201" {
					t.Fatal("unexpected TR")
				}
				cont := "N"
				if mode == "call-budget" {
					cont = "Y"
				}
				return map[string]any{"rsp_cd": "00000", "COSOQ00201OutBlock4": []any{}},
					map[string]string{"tr_cont": cont, "tr_cont_key": fmt.Sprintf("page-%d", calls+1)}
			}
			app.Use(func(c *fiber.Ctx) error {
				if mode == "deadline" {
					ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
					defer cancel()
					c.SetUserContext(ctx)
				}
				return c.Next()
			})
			RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), d)
			req := httptest.NewRequest("GET", "/api/overseas-stock/account/inquire-balance", nil)
			req.Header.Set("X-Execution-Broker", "ls")
			req.Header.Set("X-Execution-Profile", "prod")
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var body map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if mode == "success" {
				if resp.StatusCode != 200 || calls != 1 || body["rt_cd"] != "0" || body["output1"] == nil || strings.Contains(logs.String(), "overseas balance failed") {
					t.Fatal("normal balance response changed")
				}
				return
			}
			wantCalls, reason := 0, "context deadline exceeded"
			if mode == "call-budget" {
				wantCalls, reason = 10, "조회 미완료"
			}
			if resp.StatusCode != 502 || calls != wantCalls || body["message"] != "해외 잔고 조회 지연" || body["output1"] != nil || body["rt_cd"] == "0" {
				t.Fatalf("balance error response: status=%d calls=%d message=%v", resp.StatusCode, calls, body["message"])
			}
			lines := 0
			for _, line := range strings.Split(logs.String(), "\n") {
				if strings.Contains(line, "overseas balance failed broker=ls") && strings.Contains(line, reason) {
					lines++
				}
			}
			if lines != 1 {
				t.Fatalf("internal reason log lines=%d, want 1", lines)
			}
		})
	}
}
