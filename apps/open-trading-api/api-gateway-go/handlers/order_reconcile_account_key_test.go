package handlers

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func unkeyedRef(provider, profile, account string) string {
	h := sha256.Sum256([]byte(provider + "\x00" + profile + "\x00" + account))
	return hex.EncodeToString(h[:])[:16]
}

// Same golden vector as order-guard-go and core-engine-rust.
func TestAccountRefGoldenVectorMatchesRust(t *testing.T) {
	got := orderguard.AccountRefWithKey(bytes.Repeat([]byte{0x42}, 32), "kis", "prod", "11112222|01")
	if got != "640a436c43759cc0" {
		t.Fatalf("golden vector: %s", got)
	}
}

func TestAccountRefKeyedPersistsAndNeverUnkeyed(t *testing.T) {
	root := t.TempDir()
	svc := NewOrderReconcileService(root)
	keyPath := filepath.Join(root, "order-reconcile-ops", "account-scope.key")
	if info, err := os.Lstat(keyPath); err != nil || info.Mode().Perm() != 0600 || info.Size() != 32 {
		t.Fatalf("key file: %v %v", info, err)
	}
	ref := svc.AccountRef("kis", "prod", "11112222|01")
	if ref == "" || ref == unkeyedRef("kis", "prod", "11112222|01") || ref == unkeyedRef("kis", "prod", "11112222") {
		t.Fatalf("ref must be keyed: %q", ref)
	}
	if again := NewOrderReconcileService(root).AccountRef("kis", "prod", "11112222|01"); again != ref {
		t.Fatalf("restart must reuse key: %q != %q", again, ref)
	}
	other := NewOrderReconcileService(t.TempDir()).AccountRef("kis", "prod", "11112222|01")
	if other == ref {
		t.Fatal("different keys must give different refs")
	}
	var nilSvc *OrderReconcileService
	if nilSvc.AccountRef("kis", "prod", "x") != "" {
		t.Fatal("nil service must not fall back to an unkeyed hash")
	}
	d := &Deps{OrderReconcile: nilSvc}
	if d.reconcileAccountRef("kis", "prod") != "" {
		t.Fatal("fallback without key must be empty")
	}
}

func TestReconcileAPINeverExposesRawOrUnkeyedAccountRef(t *testing.T) {
	root := t.TempDir()
	key := bytes.Repeat([]byte("k"), 32)
	control, _ := newTestOperatorControl(t)
	d := &Deps{DataRoot: root, FillStream: &FillStreamControl{key: key}, Operator: control,
		Auth: auth.NewManager(&config.Config{MyAcctStock: "11112222", MyProd: "01"})}
	d.OrderReconcile = NewOrderReconcileService(root)
	d.OrderAccountRef = DefaultOrderAccountRef(d)
	app := fiber.New()
	RegisterOrderReconcilePublic(app.Group("/api/orders"), d)
	RegisterSystemOps(app.Group("/api/system/ops", control.RequireOperator), d)
	ref := d.reconcileAccountRef("kis", "prod")
	if _, err := d.OrderReconcile.Register(ReconcileRegisterInput{OperationID: "k1", RootID: "k1", Operation: reconcileOperationNew, Provider: "kis", Profile: "prod",
		AccountRef: ref, Market: "kr", Symbol: "005930", Side: "BUY", Quantity: "1", Price: "70000"}); err != nil {
		t.Fatal(err)
	}
	bodies := []string{}
	resp, _ := app.Test(httptest.NewRequest(http.MethodGet, "/api/orders/reconcile/status?provider=kis&profile=prod", nil), -1)
	buf := new(bytes.Buffer)
	buf.ReadFrom(resp.Body)
	bodies = append(bodies, buf.String())
	resp2, raw := operatorJSONRequest(t, app, http.MethodGet, "/api/system/ops/order-reconcile/operations", map[string]any{}, "")
	if resp2.StatusCode != 200 {
		t.Fatalf("operations -> %d", resp2.StatusCode)
	}
	rawJSON, _ := json.Marshal(raw)
	bodies = append(bodies, string(rawJSON))
	for _, body := range bodies {
		for _, bad := range []string{"11112222", unkeyedRef("kis", "prod", "11112222|01"), unkeyedRef("kis", "prod", "11112222"), unkeyedRef("kis", "prod", ""), orderguard.Digest([]byte("11112222"))[:16]} {
			if strings.Contains(body, bad) {
				t.Fatalf("response leaks %q: %s", bad, body)
			}
		}
	}
}
