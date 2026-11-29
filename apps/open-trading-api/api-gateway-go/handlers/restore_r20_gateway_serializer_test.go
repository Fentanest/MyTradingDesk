package handlers

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// 요구 20(복원): 실제 gateway serializer 가 봉 3개·원본 시각·소유권·축을 보존한다.
// 이 시험이 만든 실제 응답 본문이 contracts/fixtures/r20-gateway-core/candle-batch-response.json 이고,
// core-engine-rust 의 restore_r20 시험이 같은 본문을 실제 decoder 에 넣는다(양쪽 경계를 한 파일로 잇는다).
// 원문: 152548c6^ series_fetch.rs w_a1_gateway_core_actual_http_roundtrip.
// 요청 본문은 core 가 실제로 보내는 형식(as_of 는 RFC3339 +00:00)이다. 갱신: R20_WRITE_FIXTURE=1 로 실행하면 본문을 다시 쓴다.
func TestRestoreR20GatewaySerializerPreservesThreeBarsAndWriterIdentity(t *testing.T) {
	o1, o2, o3 := "2026-09-18T19:01:00Z", "2026-09-18T19:02:00Z", "2026-09-18T19:03:00Z"
	bars := []marketdata.MinuteBar{
		{Ts: 1789758000, Open: 1, High: 2, Low: 1, Cls: 2, Vol: 3, Session: "regular", Source: "ls_realtime_capture", CaptureCoverage: "complete", Finality: "final", ObservedAt: &o1, OwnerID: "owner-old", FlushSeq: 16, Origin: "observed"},
		{Ts: 1789758060, Open: 2, High: 3, Low: 2, Cls: 3, Vol: 4, Session: "regular", Source: "ls_realtime_capture", CaptureCoverage: "complete", Finality: "final", ObservedAt: &o2, OwnerID: "owner-new", FlushSeq: 17, Origin: "observed"},
		{Ts: 1789758120, Open: 3, High: 4, Low: 3, Cls: 4, Vol: 5, Session: "regular", Source: "ls_realtime_capture", CaptureCoverage: "complete", Finality: "forming", ObservedAt: &o3},
	}
	reader := &n14EBatchReader{rows: []marketdata.CandleBatchReadResult{{Code: "AAPL", Status: marketdata.CandleBatchOK, Bars: bars}}}
	policy := n14EPolicy()
	app := fiber.New()
	app.Post("/batch", marketRedisCandleBatch(&Deps{CandleBatchReader: reader, CandleBatchPolicy: &policy}))
	body := `{"codes":["AAPL"],"market_session":"regular","venue":"us","trading_date":"2026-09-18","as_of":"2026-09-18T20:00:00+00:00","max_bars":10}`
	req := httptest.NewRequest("POST", "/batch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("status=%v err=%v", resp, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	results := got["results"].([]any)
	row := results[0].(map[string]any)
	wireBars := row["bars"].([]any)
	if len(wireBars) != 3 || row["code"] != "AAPL" || row["observed_at"] != o3 {
		t.Fatalf("serializer dropped bars/time: %s", raw)
	}
	first, third := wireBars[0].(map[string]any), wireBars[2].(map[string]any)
	if first["owner_id"] != "owner-old" || first["flush_seq"].(float64) != 16 || first["origin"] != "observed" || first["observed_at"] != o1 || first["finality"] != "final" || third["finality"] != "forming" {
		t.Fatalf("serializer lost writer identity/time/finality: %v %v", first, third)
	}
	if _, has := third["owner_id"]; has {
		t.Fatalf("forming bar must not carry a fabricated owner: %v", third)
	}
	if got["venue"] != "us" || got["market_session"] != "regular" || got["trading_date"] != "2026-09-18" {
		t.Fatalf("axis/session not echoed: %s", raw)
	}
	path := filepath.Join("..", "..", "contracts", "fixtures", "r20-gateway-core", "candle-batch-response.json")
	if os.Getenv("R20_WRITE_FIXTURE") == "1" {
		pretty, _ := json.MarshalIndent(got, "", "  ")
		if err := os.WriteFile(path, append(pretty, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("fixture missing: %v", err)
	}
	var wantDoc map[string]any
	if err := json.Unmarshal(want, &wantDoc); err != nil || !reflect.DeepEqual(wantDoc, got) {
		t.Fatalf("gateway response no longer matches the fixture the core decoder is tested against: err=%v\nfixture=%s\nactual=%s", err, want, raw)
	}
}
