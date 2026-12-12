package handlers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

type countingLSOverseasClient struct {
	calls atomic.Int64
	inner fakeLSOverseasUnnamed81Client
}

func (c *countingLSOverseasClient) Call(ctx context.Context, profile, resourceURL, trCD string, body map[string]any) ([]byte, map[string]any, error) {
	c.calls.Add(1)
	return c.inner.Call(ctx, profile, resourceURL, trCD, body)
}

func (c *countingLSOverseasClient) CallWithContinuation(ctx context.Context, profile, resourceURL, trCD string, body map[string]any, key string) ([]byte, map[string]any, error) {
	c.calls.Add(1)
	return c.inner.CallWithContinuation(ctx, profile, resourceURL, trCD, body, key)
}

func natcodeStatus(t *testing.T, app *fiber.App, path, natcode string) int {
	t.Helper()
	q := url.Values{"q": {"NET"}, "natcode": {natcode}}
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, path+"&"+q.Encode(), nil), 10000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func TestOverseasSearchRejectsBadNatcode(t *testing.T) {
	paths := map[string]string{
		"overseas-search":    "/api/symbols/overseas/search?x=1",
		"unified-search":     "/api/symbols/search?market=us&x=1",
		"unified-product-ty": "/api/symbols/search?market=us&product_type=all",
	}
	for name, path := range paths {
		for _, bad := range []string{"../etc", "US/../../x", "ZZ", `a\b`} {
			t.Run(name+"/"+bad, func(t *testing.T) {
				root := t.TempDir()
				client := &countingLSOverseasClient{}
				store := &lsOverseasSymbolStore{root: root, client: client}
				app := fiber.New()
				switch name {
				case "overseas-search":
					app.Get("/api/symbols/overseas/search", lsOverseasSymbolSearchHandler(store))
				default:
					app.Get("/api/symbols/search", func(c *fiber.Ctx) error {
						if strings.TrimSpace(c.Query("product_type")) == "" {
							return lsOverseasSymbolSearchHandler(store)(c)
						}
						return searchUSWithProductType(c, store, sharedCatalogStores(root), c.Query("product_type"))
					})
				}
				if got := natcodeStatus(t, app, path, bad); got != http.StatusBadRequest {
					t.Fatalf("natcode %q: status %d, want 400", bad, got)
				}
				store.mu.RLock()
				refreshes := len(store.refresh)
				store.mu.RUnlock()
				if refreshes != 0 || client.calls.Load() != 0 {
					t.Fatalf("natcode %q: refresh entries %d, LS calls %d, want 0/0", bad, refreshes, client.calls.Load())
				}
			})
		}
	}
}

func TestOverseasSearchAcceptsEmptyAndLowercaseNatcode(t *testing.T) {
	for _, natcode := range []string{"", "us"} {
		root := t.TempDir()
		store := &lsOverseasSymbolStore{root: root, client: &countingLSOverseasClient{}}
		settleLSOverseasStore(t, store)
		app := fiber.New()
		app.Get("/api/symbols/overseas/search", lsOverseasSymbolSearchHandler(store))
		if got := natcodeStatus(t, app, "/api/symbols/overseas/search?x=1", natcode); got != http.StatusOK {
			t.Fatalf("natcode %q: status %d, want 200", natcode, got)
		}
	}
}

func TestStoreDiskAtomicUTC(t *testing.T) {
	root := t.TempDir()
	store := &lsOverseasSymbolStore{root: root}
	local := time.Now().In(time.FixedZone("KST", 9*3600))
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := store.storeDisk("US", "0", []lsOverseasSymbol{{Symbol: "NET"}}, local); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	raw, err := os.ReadFile(filepath.Join(root, "ls_overseas_symbols_US_0.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"fetched_at": "`) || !strings.Contains(string(raw), `Z"`) {
		t.Fatalf("fetched_at must be UTC RFC3339: %s", raw)
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file %s", e.Name())
		}
	}
	if err := store.storeDisk("../x", "0", nil, local); err == nil {
		t.Fatal("invalid natcode must be rejected by storeDisk")
	}
}
