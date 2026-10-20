package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func waitLSOverseasRefresh(t *testing.T, store *lsOverseasSymbolStore, group string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		store.mu.RLock()
		state, started := store.refresh["US:"+group]
		store.mu.RUnlock()
		if started && !state.loading {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("background master did not finish")
}

// Preload only tests whose contract needs the complete master, then exercise the
// same production search handler. Cold/nonblocking behavior is tested below.
func preloadLSOverseasMaster(t *testing.T, store *lsOverseasSymbolStore, group string) {
	t.Helper()
	_, _, _ = store.load(context.Background(), "prod", "US", group)
	waitLSOverseasRefresh(t, store, group)
}

type blockedLSOverseasClient struct {
	fakeLSOverseasSymbolClient
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
	fail    bool
}

func (f *blockedLSOverseasClient) CallWithContinuation(ctx context.Context, profile, resourceURL, trCD string, body map[string]any, cursor string) ([]byte, map[string]any, error) {
	f.calls.Add(1)
	select {
	case f.started <- struct{}{}:
	default:
	}
	<-f.release
	if f.fail {
		return nil, nil, fmt.Errorf("fixture master unavailable")
	}
	// No shared mutable counters from the embedded ticker fake.
	return (&fakeLSOverseasSymbolClient{}).CallWithContinuation(ctx, profile, resourceURL, trCD, body, cursor)
}

func TestLSOverseasColdSearchDoesNotWaitAndLoadsOnce(t *testing.T) {
	for _, disk := range []string{"missing", "corrupt"} {
		t.Run(disk, func(t *testing.T) {
			client := &blockedLSOverseasClient{started: make(chan struct{}, 1), release: make(chan struct{})}
			store := &lsOverseasSymbolStore{root: t.TempDir(), client: client}
			if disk == "corrupt" {
				if err := os.WriteFile(store.cachePath("US", "0"), []byte(`{"items":`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { close(client.release); waitLSOverseasRefresh(t, store, "0") })
			app := fiber.New()
			app.Get("/search", lsOverseasSymbolSearchHandler(store))
			// Startup warmup and simultaneous first searches must share one load.
			_, _, _ = store.load(context.Background(), "prod", "US", "0")
			var requests sync.WaitGroup
			for i := 0; i < 8; i++ {
				requests.Add(1)
				go func() {
					defer requests.Done()
					response, err := app.Test(httptest.NewRequest(http.MethodGet, "/search?q=\uC2A4\uD398\uC774\uC2A4&exchange=all", nil), 500)
					if err != nil {
						t.Error("search waited for blocked master:", err)
						return
					}
					defer response.Body.Close()
					var body struct {
						Partial bool `json:"partial"`
						Items   []struct {
							Symbol string `json:"symbol"`
						} `json:"items"`
					}
					if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
						t.Error(err)
						return
					}
					if response.StatusCode != 200 || !body.Partial || len(body.Items) == 0 || body.Items[0].Symbol != "SPCX" {
						t.Errorf("status=%d body=%+v", response.StatusCode, body)
					}
				}()
			}
			requests.Wait()
			select {
			case <-client.started:
			case <-time.After(time.Second):
				t.Fatal("master did not start")
			}
			if got := client.calls.Load(); got != 1 {
				t.Fatalf("concurrent first-page calls=%d want=1", got)
			}
		})
	}
}

func TestLSOverseasExpiredCacheRespondsWhileRefreshing(t *testing.T) {
	client := &blockedLSOverseasClient{started: make(chan struct{}, 1), release: make(chan struct{})}
	store := &lsOverseasSymbolStore{root: t.TempDir(), client: client}
	old := time.Now().Add(-lsOverseasSymbolCacheTTL - time.Second)
	if err := store.storeDisk("US", "2", []lsOverseasSymbol{{Symbol: "OLD", KoreanName: "기존마스터", Exchange: "NAS"}}, old); err != nil {
		t.Fatal(err)
	}
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(client.release) }); waitLSOverseasRefresh(t, store, "2") })
	app := fiber.New()
	app.Get("/search", lsOverseasSymbolSearchHandler(store))
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/search?q=기존마스터&exchange=nasdaq", nil), 500)
	if err != nil {
		t.Fatal("expired cache waited for master:", err)
	}
	defer response.Body.Close()
	var body struct {
		Stale bool `json:"stale"`
		Items []struct {
			Symbol string `json:"symbol"`
		} `json:"items"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 || !body.Stale || len(body.Items) != 1 || body.Items[0].Symbol != "OLD" {
		t.Fatalf("status=%d body=%+v", response.StatusCode, body)
	}
	select {
	case <-client.started:
	case <-time.After(time.Second):
		t.Fatal("expired cache did not start background refresh")
	}
	release.Do(func() { close(client.release) })
	waitLSOverseasRefresh(t, store, "2")
	items, stale, err := store.load(context.Background(), "prod", "US", "2")
	if err != nil || stale || len(items) != 2 || items[0].Symbol != "TSLA" {
		t.Fatalf("refreshed items=%+v stale=%v err=%v", items, stale, err)
	}
	if disk, _, ok := store.loadDisk("US", "2"); !ok || len(disk) != 2 {
		t.Fatalf("refreshed disk=%+v ok=%v", disk, ok)
	}
}

func TestLSOverseasFailedRefreshKeepsCacheAndThrottlesRetry(t *testing.T) {
	client := &blockedLSOverseasClient{started: make(chan struct{}, 1), release: make(chan struct{}), fail: true}
	store := &lsOverseasSymbolStore{root: t.TempDir(), client: client}
	old := time.Now().Add(-lsOverseasSymbolCacheTTL - time.Second)
	if err := store.storeDisk("US", "2", []lsOverseasSymbol{{Symbol: "OLD", KoreanName: "기존마스터", Exchange: "NAS"}}, old); err != nil {
		t.Fatal(err)
	}
	_, _, _ = store.load(context.Background(), "prod", "US", "2")
	close(client.release)
	waitLSOverseasRefresh(t, store, "2")
	for i := 0; i < 8; i++ {
		items, stale, err := store.load(context.Background(), "prod", "US", "2")
		if err == nil || !stale || len(items) != 1 || items[0].Symbol != "OLD" {
			t.Fatalf("failed refresh items=%+v stale=%v err=%v", items, stale, err)
		}
	}
	if client.calls.Load() != 1 {
		t.Fatal("failed refresh retried during cooldown")
	}
	if disk, fetched, ok := store.loadDisk("US", "2"); !ok || len(disk) != 1 || fetched.After(old.Add(time.Second)) {
		t.Fatalf("failed refresh replaced disk: items=%+v fetched=%v ok=%v", disk, fetched, ok)
	}
	// Advance only the cooldown deadline, rather than sleeping for it.
	store.mu.Lock()
	state := store.refresh["US:2"]
	state.retryAt = time.Now().Add(-time.Second)
	store.refresh["US:2"] = state
	store.mu.Unlock()
	_, _, _ = store.load(context.Background(), "prod", "US", "2")
	waitLSOverseasRefresh(t, store, "2")
	if client.calls.Load() != 2 {
		t.Fatal("later request did not retry after cooldown")
	}
}
