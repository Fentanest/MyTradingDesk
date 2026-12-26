package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestN18ReplayWorksInAuthDisabledLANMode(t *testing.T) {
	control := NewOperatorControl(filepath.Join(t.TempDir(), "missing-token"), t.TempDir())
	control.webSessions = &WebSessions{disabled: true}
	if control.Available() {
		t.Fatal("expected Available() == false without startup token")
	}
	if !control.operationsReady() {
		t.Fatal("expected operationsReady() == true in WTS_AUTH_DISABLED LAN mode")
	}
	binding := OperatorBinding{
		OperationClass: "n18_supervised_order",
		Scope:          OperatorScope{RequestID: "prepared"},
		IdempotencyKey: "lan-replay-key-0001",
	}
	if replay, err := control.BeginLedgerIntent(operatorPrincipal, binding, "challenge-1", "req-lan-0001"); err != nil || replay != nil {
		t.Fatalf("BeginLedgerIntent = (%v, %v), want (nil, nil)", replay, err)
	}
	got := control.n18Replay(binding)
	if got == nil || got.RequestID != "req-lan-0001" || got.Phase != "intent" {
		t.Fatalf("n18Replay = %+v, want RequestID=req-lan-0001 Phase=intent", got)
	}
	control.webSessions.disabled = false
	if control.n18Replay(binding) != nil {
		t.Fatal("expected nil replay when operationsReady() == false")
	}
}

func TestZeroValueBrokersPreserveIdentityInProductDispatch(t *testing.T) {
	brokers := []struct {
		name   string
		broker AccountBroker
	}{
		{"kiwoom", kiwoomBroker{}},
		{"ls", lsBroker{}},
		{"toss", tossBroker{}},
	}
	for _, tc := range brokers {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			app.Post("/non-overseas-order", func(c *fiber.Ctx) error {
				return tc.broker.ProductOrder(c, &Deps{}, DomesticBond, "order", nil)
			})
			app.Get("/non-overseas-account", func(c *fiber.Ctx) error {
				return tc.broker.ProductAccount(c, &Deps{}, DomesticBond, "inquire-balance", nil)
			})
			app.Post("/overseas-order-resv", func(c *fiber.Ctx) error {
				return tc.broker.ProductOrder(c, &Deps{}, OverseasStock, "order-resv", nil)
			})
			app.Get("/overseas-account-unsupported", func(c *fiber.Ctx) error {
				return tc.broker.ProductAccount(c, &Deps{}, OverseasStock, "inquire-unknown", nil)
			})

			for _, reqSpec := range []struct {
				method string
				path   string
				status int
			}{
				{http.MethodPost, "/non-overseas-order", fiber.StatusNotImplemented},
				{http.MethodGet, "/non-overseas-account", fiber.StatusNotImplemented},
			} {
				resp, err := app.Test(httptest.NewRequest(reqSpec.method, reqSpec.path, nil))
				if err != nil {
					t.Fatalf("%s %s: %v", reqSpec.method, reqSpec.path, err)
				}
				var payload map[string]any
				_ = json.NewDecoder(resp.Body).Decode(&payload)
				resp.Body.Close()
				if resp.StatusCode != reqSpec.status {
					t.Fatalf("%s %s status = %d, want %d", reqSpec.method, reqSpec.path, resp.StatusCode, reqSpec.status)
				}
				if payload["broker"] != tc.name {
					t.Fatalf("%s %s broker = %v, want %q", reqSpec.method, reqSpec.path, payload["broker"], tc.name)
				}
			}

			// OverseasStock order-resv (with dry_run=true) checks broker.Capabilities().OverseasReservation
			// and returns 501 because none of kiwoom/ls/toss expose KIS reservation routes.
			resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/overseas-order-resv?dry_run=true", strings.NewReader(`{}`)))
			if err != nil {
				t.Fatalf("overseas-order-resv: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode != fiber.StatusNotImplemented {
				t.Fatalf("overseas-order-resv status = %d, want 501", resp.StatusCode)
			}

			// Verify dispatchOverseasProduct passes the real outer broker identity (Name + Capabilities).
			var seenName string
			var seenOverseas bool
			app.Get("/identity-check", func(c *fiber.Ctx) error {
				return dispatchOverseasProduct(c, &Deps{}, tc.broker, OverseasStock, "inquire-balance", func(c *fiber.Ctx, _ *Deps, b overseasProductBrokerIdentity, _ string) error {
					seenName = b.Name()
					seenOverseas = b.Capabilities().Overseas
					return c.SendStatus(fiber.StatusOK)
				})
			})
			resp, err = app.Test(httptest.NewRequest(http.MethodGet, "/identity-check", nil))
			if err != nil {
				t.Fatalf("identity-check: %v", err)
			}
			resp.Body.Close()
			if seenName != tc.name || !seenOverseas {
				t.Fatalf("dispatch identity = (name=%q, overseas=%v), want (%q, true)", seenName, seenOverseas, tc.name)
			}
		})
	}
}

func TestDiskJSONCatalogDoubleCheckAndRaceSafety(t *testing.T) {
	type row struct {
		Code string `json:"code"`
	}
	dir := t.TempDir()
	rel := "catalog.json"
	fullPath := filepath.Join(dir, rel)
	if err := os.WriteFile(fullPath, []byte(`[{"code":"A"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	cat := &diskJSONCatalog[row]{root: dir, relPath: rel}
	rows, ok := cat.load()
	if !ok || len(rows) != 1 || rows[0].Code != "A" {
		t.Fatalf("initial load = (%+v, %v), want [A], true", rows, ok)
	}

	// Simulate stale pre-lock ENOENT: remove file, hold write lock while a reader
	// observes ENOENT before locking, then restore file before releasing lock.
	if err := os.Remove(fullPath); err != nil {
		t.Fatal(err)
	}
	cat.mu.Lock()
	var wg sync.WaitGroup
	var gotRows []row
	var gotOK bool
	wg.Add(1)
	go func() {
		defer wg.Done()
		gotRows, gotOK = cat.load()
	}()
	time.Sleep(20 * time.Millisecond)
	if err := os.WriteFile(fullPath, []byte(`[{"code":"B"}]`), 0o600); err != nil {
		cat.mu.Unlock()
		t.Fatal(err)
	}
	cat.mu.Unlock()
	wg.Wait()
	if !gotOK || len(gotRows) != 1 || gotRows[0].Code != "B" {
		t.Fatalf("stale ENOENT wiped or missed restored file: (%+v, %v), want [B], true", gotRows, gotOK)
	}

	// Concurrent load() + rewrite stress under -race.
	var stress sync.WaitGroup
	for i := 0; i < 8; i++ {
		stress.Add(1)
		go func() {
			defer stress.Done()
			for j := 0; j < 25; j++ {
				cat.load()
			}
		}()
	}
	for j := 0; j < 10; j++ {
		_ = os.WriteFile(fullPath, []byte(`[{"code":"C"}]`), 0o600)
	}
	stress.Wait()
}
