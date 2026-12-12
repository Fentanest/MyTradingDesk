package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func waitLSOverseasRefresh(t *testing.T, store *lsOverseasSymbolStore, group string) {
	t.Helper()
	deadline := time.Now().Add(testWaitLimit(t))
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
	_, _, _, _ = store.load(context.Background(), "prod", "US", group)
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
			_, _, _, _ = store.load(context.Background(), "prod", "US", "0")
			var requests sync.WaitGroup
			for i := 0; i < 8; i++ {
				requests.Add(1)
				go func() {
					defer requests.Done()
					response, err := app.Test(httptest.NewRequest(http.MethodGet, "/search?q=\uC2A4\uD398\uC774\uC2A4&exchange=all", nil), testWaitLimitMS(t))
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
			case <-time.After(testWaitLimit(t)):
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
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/search?q=기존마스터&exchange=nasdaq", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal("expired cache waited for master:", err)
	}
	defer response.Body.Close()
	var body struct {
		Stale   bool `json:"stale"`
		Partial bool `json:"partial"`
		Items   []struct {
			Symbol string `json:"symbol"`
		} `json:"items"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	// The expired master is a complete (older) listing: stale, never partial.
	if response.StatusCode != 200 || !body.Stale || body.Partial || len(body.Items) != 1 || body.Items[0].Symbol != "OLD" {
		t.Fatalf("status=%d body=%+v", response.StatusCode, body)
	}
	select {
	case <-client.started:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("expired cache did not start background refresh")
	}
	release.Do(func() { close(client.release) })
	waitLSOverseasRefresh(t, store, "2")
	items, _, stale, err := store.load(context.Background(), "prod", "US", "2")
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
	_, _, _, _ = store.load(context.Background(), "prod", "US", "2")
	close(client.release)
	waitLSOverseasRefresh(t, store, "2")
	for i := 0; i < 8; i++ {
		items, _, stale, err := store.load(context.Background(), "prod", "US", "2")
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
	_, _, _, _ = store.load(context.Background(), "prod", "US", "2")
	waitLSOverseasRefresh(t, store, "2")
	if client.calls.Load() != 2 {
		t.Fatal("later request did not retry after cooldown")
	}
}

type lsOverseasSearchBody struct {
	Stale           bool                                          `json:"stale"`
	Partial         bool                                          `json:"partial"`
	Warning         string                                        `json:"warning"`
	MasterFetchedAt string                                        `json:"master_fetched_at"`
	Total           int                                           `json:"total"`
	Items           []struct{ Symbol, Exchange, Industry string } `json:"items"`
}

func lsOverseasSearch(t *testing.T, app *fiber.App, query string) (int, lsOverseasSearchBody) {
	t.Helper()
	// The handler itself bounds its probe wait (lsOverseasProbeWait); the
	// caller limit only catches a hang, so host load cannot decide the verdict.
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/search?"+query, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body lsOverseasSearchBody
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, body
}

// An expired master whose refresh failed still answers as the older complete
// listing: stale with its fetch time, no partial, and a genuine 0 match is 200.
func TestLSOverseasFailedRefreshAnswersStaleNotPartial(t *testing.T) {
	client := &blockedLSOverseasClient{started: make(chan struct{}, 1), release: make(chan struct{}), fail: true}
	store := &lsOverseasSymbolStore{root: t.TempDir(), client: client}
	old := time.Now().Add(-lsOverseasSymbolCacheTTL - time.Hour).Truncate(time.Second)
	if err := store.storeDisk("US", "0", []lsOverseasSymbol{{Symbol: "OLD", KoreanName: "기존마스터", Exchange: "NAS"}}, old); err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = store.load(context.Background(), "prod", "US", "0")
	close(client.release)
	waitLSOverseasRefresh(t, store, "0")
	app := fiber.New()
	app.Get("/search", lsOverseasSymbolSearchHandler(store))
	status, body := lsOverseasSearch(t, app, "q="+url.QueryEscape("기존마스터")+"&exchange=all")
	if status != 200 || !body.Stale || body.Partial || body.Warning != "" || body.MasterFetchedAt != old.UTC().Format(time.RFC3339) || len(body.Items) != 1 {
		t.Fatalf("status=%d body=%+v", status, body)
	}
	status, body = lsOverseasSearch(t, app, "q="+url.QueryEscape("없는이름")+"&exchange=all")
	if status != 200 || !body.Stale || body.Partial || body.Total != 0 {
		t.Fatalf("no-match status=%d body=%+v", status, body)
	}
}

// A group search filters the all-exchanges master instead of loading its own
// g3190 master; the group file is used only without it (TestLSOverseasExpired
// CacheRespondsWhileRefreshing).
func TestLSOverseasGroupSearchFiltersAllExchangesMaster(t *testing.T) {
	client := &blockedLSOverseasClient{started: make(chan struct{}, 1), release: make(chan struct{})}
	store := &lsOverseasSymbolStore{root: t.TempDir(), client: client}
	t.Cleanup(func() { close(client.release) })
	if err := store.storeDisk("US", "0", []lsOverseasSymbol{
		{Symbol: "NASQ", KoreanName: "시험나스닥", Exchange: "NAS", ExchCD: "82"},
		{Symbol: "NYSQ", KoreanName: "시험뉴욕", Exchange: "NYS", ExchCD: "81"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.Get("/search", lsOverseasSymbolSearchHandler(store))
	for exchange, want := range map[string]string{"nasdaq": "NASQ", "nyse": "NYSQ"} {
		status, body := lsOverseasSearch(t, app, "q="+url.QueryEscape("시험")+"&exchange="+exchange)
		if status != 200 || body.Partial || body.Stale || body.MasterFetchedAt == "" || len(body.Items) != 1 || body.Items[0].Symbol != want {
			t.Fatalf("%s status=%d body=%+v", exchange, status, body)
		}
	}
	if got := client.calls.Load(); got != 0 {
		t.Fatalf("group master loaded although the all-exchanges master exists: calls=%d", got)
	}
}

// g3104 answers once release is closed (nil: at once); only 81VOO exists (VOO
// is absent from g3190). A held probe is slower than any search wait, however
// loaded the host is.
type slowLSOverseasProbeClient struct {
	fakeLSOverseasSymbolClient
	release   chan struct{}
	calls     atomic.Int32
	failUntil atomic.Int32 // calls up to this count fail like a coordinator error
}

func (f *slowLSOverseasProbeClient) Call(ctx context.Context, profile, resourceURL, trCD string, body map[string]any) ([]byte, map[string]any, error) {
	if f.calls.Add(1) <= f.failUntil.Load() {
		return nil, nil, fmt.Errorf("fixture coordinator unavailable")
	}
	if f.release != nil {
		<-f.release
	}
	block, _ := body["g3104InBlock"].(map[string]any)
	payload := map[string]any{"rsp_cd": "00000", "rsp_msg": "해당자료가 없습니다."}
	if block["keysymbol"] == "81VOO" {
		payload = map[string]any{"rsp_cd": "00000", "rsp_msg": "조회완료", "g3104OutBlock": map[string]any{
			"keysymbol": "81VOO", "exchcd": "81", "exchange_name": "NYSE", "symbol": "VOO", "engname": "VANGUARD S&P 500 ETF",
		}}
	}
	raw, _ := json.Marshal(payload)
	return raw, payload, nil
}

func slowProbeSearchApp(t *testing.T, release chan struct{}) (*fiber.App, *lsOverseasSymbolStore, *slowLSOverseasProbeClient) {
	t.Helper()
	client := &slowLSOverseasProbeClient{release: release}
	store := &lsOverseasSymbolStore{root: t.TempDir(), client: client}
	if err := store.storeDisk("US", "0", []lsOverseasSymbol{
		{Symbol: "AAPL", KeySymbol: "82AAPL", EnglishName: "Apple Inc", Exchange: "NAS", ExchCD: "82"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.Get("/search", lsOverseasSymbolSearchHandler(store))
	return app, store, client
}

// F2: a name-like query with no exact ticker in the loaded master still probes,
// but a slow LS must not hold the master's answer; the answer says it is
// incomplete (F4) instead of passing for a final one.
func TestLSOverseasLoadedMasterAnswersWithoutWaitingForSlowProbe(t *testing.T) {
	// The probe is held for the whole search, so any answer at all did not wait for it.
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	app, _, client := slowProbeSearchApp(t, release)
	status, body := lsOverseasSearch(t, app, "q=apple&exchange=all")
	if status != 200 || !body.Partial || len(body.Items) == 0 || body.Items[0].Symbol != "AAPL" {
		t.Fatalf("status=%d body=%+v", status, body)
	}
	if client.calls.Load() != 2 {
		t.Fatalf("probe calls=%d want 2", client.calls.Load())
	}
}

// F2: a listing g3190 omits is still found: a probe slower than the wait is
// kept and merged by the next search, without a second LS call.
func TestLSOverseasLateProbeIsMergedByNextSearch(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	app, store, client := slowProbeSearchApp(t, release)
	// F4: the first answer lacks the late probe, so it is partial, not a
	// final "no such symbol". The probe is held until that answer is in.
	if _, body := lsOverseasSearch(t, app, "q=VOO&exchange=all"); len(body.Items) != 0 || !body.Partial {
		t.Fatalf("first answer without the late probe: %+v", body)
	}
	releaseOnce.Do(func() { close(release) })
	for _, key := range []string{"81VOO", "82VOO"} {
		store.mu.RLock()
		probe := store.probes[key]
		store.mu.RUnlock()
		select {
		case <-probe.done:
		case <-time.After(testWaitLimit(t)):
			t.Fatal("probe did not finish:", key)
		}
	}
	status, body := lsOverseasSearch(t, app, "q=VOO&exchange=all")
	// The probe row carries no sector LS did not give (F4: no placeholder).
	if status != 200 || body.Partial || len(body.Items) == 0 || body.Items[0].Symbol != "VOO" || body.Items[0].Exchange != "NYS" ||
		body.Items[0].Industry != "" || client.calls.Load() != 3 {
		t.Fatalf("status=%d body=%+v calls=%d", status, body, client.calls.Load())
	}
}

// F5: a probe that fails fast is not "no such symbol". The answer is partial,
// the failure is not kept as a 10-minute result, and the next search finds it.
// An empty g3104 reply is not proof of no such symbol (F7); it stays partial.
func TestLSOverseasFailedProbeIsPartialAndRetried(t *testing.T) {
	app, _, client := slowProbeSearchApp(t, nil)
	// F7: g3104 has no confirmed "no such symbol" reply; ZZZQ stays an
	// unconfirmed lookup, partial and asked again by the next search.
	for i := 1; i <= 2; i++ {
		if _, body := lsOverseasSearch(t, app, "q=ZZZQ&exchange=all"); len(body.Items) != 0 || !body.Partial || client.calls.Load() != int32(2*i) {
			t.Fatalf("unconfirmed answer %d: %+v calls=%d", i, body, client.calls.Load())
		}
	}
	client.failUntil.Store(client.calls.Load() + 2)
	if _, body := lsOverseasSearch(t, app, "q=VOO&exchange=all"); len(body.Items) != 0 || !body.Partial {
		t.Fatalf("failed probe answer: %+v", body)
	}
	status, body := lsOverseasSearch(t, app, "q=VOO&exchange=all")
	// Found on 81: a valid exact match is in the answer, so 82's unconfirmed
	// reply does not make it partial.
	if status != 200 || body.Partial || len(body.Items) == 0 || body.Items[0].Symbol != "VOO" || client.calls.Load() != 8 {
		t.Fatalf("retry status=%d body=%+v calls=%d", status, body, client.calls.Load())
	}
}
