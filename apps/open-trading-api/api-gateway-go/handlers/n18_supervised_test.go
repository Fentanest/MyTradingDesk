package handlers

import (
	"bytes"
	"encoding/json"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestN18OperatorActualPrepareChallengeSubmitReplayAndRestart(t *testing.T) {
	n18OperatorFlow(t, false)
}
func TestOrderWindowOperatorNoSendResultSurvivesRestart(t *testing.T) { n18OperatorFlow(t, true) }
func n18OperatorFlow(t *testing.T, sessionEnds bool) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	control, tokenPath := newTestOperatorControl(t)
	keyPath := filepath.Join(t.TempDir(), "internal-fixture-key")
	if e := os.WriteFile(keyPath, bytes.Repeat([]byte("k"), 64), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", keyPath)
	var sends, oauth, accounts atomic.Int64
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			oauth.Add(1)
			w.Write([]byte(`{"access_token":"fixture-token","expires_in":3600}`))
		case "/api/v1/accounts":
			accounts.Add(1)
			w.Write([]byte(`{"result":[{"accountNo":"fixture-account","accountSeq":77,"accountType":"BROKERAGE"}]}`))
		case "/api/v1/stocks":
			w.Write([]byte(`{"result":[{"symbol":"005930","market":"KOSPI","currency":"KRW","status":"ACTIVE"}]}`))
		case "/api/v1/orders":
			sends.Add(1)
			raw, _ := io.ReadAll(r.Body)
			if !bytes.Contains(raw, []byte(`"quantity":"1"`)) || r.Header.Get("X-Tossinvest-Account") != "77" {
				t.Error("wire binding wrong")
			}
			w.Write([]byte(`{"result":{"orderId":"fixture-order","unexpected_secret":"fixture-token"}}`))
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer broker.Close()
	d := &Deps{Operator: control, DataRoot: control.dataRoot, Toss: toss.NewClient(&config.Config{TossProdAppKey: "fixture-key", TossProdSecretKey: "fixture-secret", TossProdURL: broker.URL})}
	currentNow := time.Now().UTC()
	d.OrderAuthority = &OrderAuthority{Calendar: fullDayOrderFixtureCalendar{}, Now: func() time.Time { return currentNow }}
	ConfigureN18(d)
	app := fiber.New()
	RegisterN18Supervised(app.Group("/ops", control.RequireOperator), d)
	call := func(route string, body any, authorized bool) (int, []byte) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/ops/n18/orders/"+route, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if authorized {
			req.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 64))
		}
		resp, e := app.Test(req, -1)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}
	input := n18PrepareBody{IdempotencyKey: "n18-fixture-command-001", Order: orderguard.Draft{Provider: "toss", Profile: "prod", Venue: "SOR", Phase: "after", Symbol: "005930", Side: "BUY", Operation: orderguard.New, Quantity: 1, Price: 70000, OrderType: "LIMIT"}}
	status, _ := call("prepare", input, false)
	if status != 401 || oauth.Load() != 0 || accounts.Load() != 0 || sends.Load() != 0 {
		t.Fatal("unauthenticated preparation reached broker")
	}
	status, previewRaw := call("prepare", input, true)
	if status != 201 {
		t.Fatalf("prepare %d %s", status, previewRaw)
	}
	if sends.Load() != 0 {
		t.Fatal("prepare mutated")
	}
	var preview map[string]any
	json.Unmarshal(previewRaw, &preview)
	status, repeated := call("prepare", input, true)
	if status != 200 || !bytes.Equal(previewRaw, repeated) || oauth.Load() != 1 || accounts.Load() != 1 {
		t.Fatalf("prepare replay changed %d %s", status, repeated)
	}
	submit := n18SubmitBody{PreparedID: preview["prepared_id"].(string), CommandDigest: preview["command_digest"].(string), IdempotencyKey: input.IdempotencyKey}
	tampered := submit
	tampered.CommandDigest = "changed"
	if status, _ = call("challenge", tampered, true); status < 400 {
		t.Fatal("changed digest armed")
	}
	status, challengeRaw := call("challenge", submit, true)
	if status != 201 {
		t.Fatalf("challenge %d %s", status, challengeRaw)
	}
	var challenge map[string]any
	json.Unmarshal(challengeRaw, &challenge)
	if status, _ = call("challenge", submit, true); status < 400 {
		t.Fatal("duplicate challenge")
	}
	submit.ChallengeID = challenge["challenge_id"].(string)
	// A command prepared and approved while enabled cannot send after locking.
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "false")
	for _, route := range []string{"prepare", "submit"} {
		status, raw := call(route, submit, true)
		var blocked map[string]any
		_ = json.Unmarshal(raw, &blocked)
		if status != 403 || blocked["reason_code"] != liveOrdersDisabledCode || blocked["sent"] != false || blocked["message"] != liveOrdersDisabledMessage || oauth.Load() != 1 || accounts.Load() != 1 || sends.Load() != 0 {
			t.Fatalf("locked %s reached credentials or sender: %d %s", route, status, raw)
		}
	}
	if sessionEnds {
		currentNow = time.Unix(d.N18.records[submit.PreparedID].command.ExecutionWindow.EndUTC+1, 0).UTC()
	}
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	var wg sync.WaitGroup
	for n := 0; n < 16; n++ {
		wg.Add(1)
		go func() { defer wg.Done(); call("submit", submit, true) }()
	}
	wg.Wait()
	wantedSends := int64(1)
	expectedOutcome := `"outcome":"observed"`
	if sessionEnds {
		wantedSends = 0
		expectedOutcome = `"outcome":"not_sent"`
	}
	if sends.Load() != wantedSends {
		t.Fatalf("physical sends %d want=%d", sends.Load(), wantedSends)
	}
	status, result := call("submit", submit, true)
	if status != 200 || !bytes.Contains(result, []byte(expectedOutcome)) || bytes.Contains(result, []byte("fixture-token")) {
		t.Fatalf("result %d %s", status, result)
	}
	d.Operator = NewOperatorControl(tokenPath, control.dataRoot)
	ConfigureN18(d)
	app = fiber.New()
	RegisterN18Supervised(app.Group("/ops", d.Operator.RequireOperator), d)
	status, replayed := call("submit", submit, true)
	if status != 200 || !bytes.Equal(result, replayed) || sends.Load() != wantedSends {
		t.Fatalf("restart replay %d %s", status, replayed)
	}
	if sessionEnds && (!bytes.Contains(replayed, []byte(`"phase":"admission_rejected"`)) || !bytes.Contains(replayed, []byte(`"sent":false`)) || !bytes.Contains(replayed, []byte("전송 안 됨(세션 종료)"))) {
		t.Fatalf("restart UI result lost: %s", replayed)
	}
	status, replayed = call("prepare", input, true)
	if status != 200 || !bytes.Equal(previewRaw, replayed) {
		t.Fatal("restart minted new preview")
	}
	if status, _ = call("challenge", n18SubmitBody{PreparedID: submit.PreparedID, CommandDigest: submit.CommandDigest, IdempotencyKey: submit.IdempotencyKey}, true); status < 400 {
		t.Fatal("restart restored active grant")
	}
	t.Logf("actual operator + Toss sender: OAuth=%d account=%d POST=%d; 16 submit competitors, immutable replay across restart", oauth.Load(), accounts.Load(), sends.Load())
}
