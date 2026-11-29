package handlers

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOrderInputKISOriginalProofRoundtripAndReplay(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	now := time.Date(2026, 10, 6, 21, 0, 0, 0, kstZone)
	key := bytes.Repeat([]byte("k"), 64)
	var coreCalls atomic.Int64
	var failRPC atomic.Bool
	var expectedRaw []byte
	var expectedSignature string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		coreCalls.Add(1)
		var req map[string]json.RawMessage
		json.NewDecoder(r.Body).Decode(&req)
		var proof orderInputRoundtrip
		if err := json.Unmarshal(req[orderInputRPCField], &proof); err != nil {
			t.Errorf("private proof missing: %v", err)
		}
		raw, err := base64.StdEncoding.DecodeString(proof.RawBase64)
		if err != nil || !bytes.Equal(raw, expectedRaw) || proof.Signature != expectedSignature || !orderguard.Verify(key, orderInputPurpose, raw, proof.Signature) {
			t.Error("original bytes/signature rewritten")
		}
		var tr string
		json.Unmarshal(req["tr_id_real"], &tr)
		if tr != "TTTT1006U" {
			t.Errorf("explicit US sell TR=%s", tr)
		}
		if req["ord_dv"] != nil || req["order_dv"] != nil {
			t.Error("selector was forwarded to broker body")
		}
		if failRPC.Load() {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
			} else {
				conn.Close()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"error","blocked":true,"code":"order_input_expired","sent":false,"message":"전송 안 됨(판정 입력 만료)"}`)
	}))
	defer core.Close()
	d := &Deps{DataRoot: t.TempDir(), Auth: newDryRunTestManager(t), RustEngine: core.URL, FillStream: &FillStreamControl{key: key}, OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
	app := fiber.New()
	RegisterOrderInputInternal(app, d)
	RegisterOverseasStockOrderGenerated(app.Group("/api/overseas-stock/order"), d)
	order := json.RawMessage(`{"PDNO":"AAPL","OVRS_EXCG_CD":"NASD","ORD_QTY":"1","OVRS_ORD_UNPR":"100.0000","ORD_DVSN":"00","ORD_SVR_DVSN_CD":"0","CTAC_TLNO":"","MGCO_APTM_ODNO":"","SLL_TYPE":"00","ord_dv":"sell","order_dv":"sell","session":"pre"}`)
	expectedRaw, _ = json.MarshalIndent(orderInputEnvelope{Version: 1, RequestID: "kis-us-fixture", IssuedAt: now.Unix(), SessionEnd: now.Add(time.Hour).Unix(), InputEnd: now.Add(time.Second).Unix(), Reason: "decision_input", Market: "us", Provider: "kis", Profile: "prod", UserID: "fixture", Order: order}, "", " ")
	expectedSignature = orderguard.Sign(key, orderInputPurpose, expectedRaw)
	call := func(raw []byte, sig string) (int, []byte) {
		req := httptest.NewRequest("POST", "/internal/watch-bot/order", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(orderInputSignature, sig)
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, body
	}
	_, body := call(expectedRaw, expectedSignature)
	if coreCalls.Load() != 1 || !bytes.Contains(body, []byte(`"sent":false`)) || !bytes.Contains(body, []byte(`order_input_expired`)) {
		t.Fatalf("no-send lost: %s calls=%d", body, coreCalls.Load())
	}
	_, replayed := call(expectedRaw, expectedSignature)
	if coreCalls.Load() != 1 || !bytes.Equal(body, replayed) {
		t.Fatal("replay resubmitted core RPC")
	}
	if bytes.Contains(body, []byte(expectedSignature)) || bytes.Contains(body, []byte("raw_base64")) {
		t.Fatal("signature/proof echoed")
	}
	for _, sig := range []string{"", strings.Repeat("0", 64)} {
		status, out := call(expectedRaw, sig)
		if status != 403 || !bytes.Contains(out, []byte(`"sent":null`)) || coreCalls.Load() != 1 {
			t.Fatal("bad signature became known no-send or dispatched")
		}
	}
	failRPC.Store(true)
	var frame orderInputEnvelope
	json.Unmarshal(expectedRaw, &frame)
	frame.RequestID = "kis-us-rpc-unknown"
	expectedRaw, _ = json.MarshalIndent(frame, "", " ")
	expectedSignature = orderguard.Sign(key, orderInputPurpose, expectedRaw)
	_, unknown := call(expectedRaw, expectedSignature)
	if coreCalls.Load() != 2 || !bytes.Contains(unknown, []byte(`"sent":null`)) || !bytes.Contains(unknown, []byte("outcome_unknown")) {
		t.Fatalf("RPC entry became no-send: %s calls=%d", unknown, coreCalls.Load())
	}
	_, again := call(expectedRaw, expectedSignature)
	if coreCalls.Load() != 2 || !bytes.Equal(unknown, again) {
		t.Fatal("unknown replay was retried")
	}
	filepath.Walk(d.DataRoot, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			data, _ := os.ReadFile(path)
			if bytes.Contains(data, []byte(expectedSignature)) || bytes.Contains(data, []byte("raw_base64")) {
				t.Error("proof leaked into persistent audit/result")
			}
		}
		return err
	})
	// A public caller cannot inject a captured internal proof at either level.
	for _, payload := range []string{`{"ord_dv":"buy","OVRS_EXCG_CD":"NASD","_watch_bot_order_input":{}}`, `{"request":{"ord_dv":"buy","OVRS_EXCG_CD":"NASD","_WATCH_BOT_ORDER_INPUT":{}}}`} {
		_, _, _, err := prepareOrderProxyPayload([]byte(payload), "/uapi/overseas-stock/v1/trading/order", "prod", TRID{})
		if err == nil {
			t.Fatal("public proof injection accepted")
		}
	}
}

func TestKISUSExplicitMatrixSharedDecisions(t *testing.T) {
	for _, tc := range []struct{ path, side, real, paper string }{
		{"order", "buy", "TTTT1002U", "VTTT1002U"}, {"order", "sell", "TTTT1006U", "VTTT1001U"},
		{"daytime-order", "buy", "TTTS6036U", "VTTS6036U"}, {"daytime-order", "sell", "TTTS6037U", "VTTS6037U"},
	} {
		for _, exchange := range []string{"NASD", "NYSE", "AMEX"} {
			raw, _ := json.Marshal(map[string]string{"ord_dv": tc.side, "OVRS_EXCG_CD": exchange})
			_, real, paper, err := prepareOrderProxyPayload(raw, "/uapi/overseas-stock/v1/trading/"+tc.path, "prod", TRID{})
			if err != nil || real != tc.real || paper != tc.paper {
				t.Fatalf("%+v/%s real=%s paper=%s err=%v", tc, exchange, real, paper, err)
			}
		}
	}
}
