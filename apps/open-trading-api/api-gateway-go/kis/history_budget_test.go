package kis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

const mk4KR = "/uapi/domestic-stock/v1/quotations/inquire-daily-itemchartprice"
const historyIndex = "/uapi/domestic-stock/v1/quotations/inquire-daily-indexchartprice"

// holdForTest seizes the single lease as an in-flight business request would.
// releaseForTest returns it through the same handoff path as production.
func (p *historyBudget) holdForTest() {
	p.mu.Lock()
	p.leased = true
	p.mu.Unlock()
}

func (p *historyBudget) releaseForTest() { p.release() }

func (p *historyBudget) queuedForTest() (foreground, background int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.foreground), len(p.background)
}

func TestMK4PhysicalCredentialsExactTuplesAndOneAttempt(t *testing.T) {
	t.Setenv("KIS_COLLECTION_RPS", "20")
	var mu sync.Mutex
	var keys []string
	tokens := map[string]int{}
	reply := `{"rt_cd":"0"}`
	redirect := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/oauth2/tokenP" {
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b["appsecret"] != "sec-"+b["appkey"] {
				t.Error("token credential mismatch")
			}
			tokens[b["appkey"]]++
			fmt.Fprintf(w, `{"access_token":%q,"access_token_token_expired":%q}`, "token-"+b["appkey"], time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		key := r.Header.Get("appkey")
		if r.Header.Get("appsecret") != "sec-"+key || r.Header.Get("authorization") != "Bearer token-"+key {
			t.Error("business header/token mismatch")
		}
		keys = append(keys, key)
		if redirect {
			w.Header().Set("Location", "/redirect-must-not-send")
			w.WriteHeader(307)
			return
		}
		_, _ = w.Write([]byte(reply))
	}))
	defer server.Close()
	cfg := &config.Config{MyApp: "prod", MySec: "sec-prod", ProdUrl: server.URL}
	client := NewClient(auth.NewManager(cfg))
	call := func(origin, path, tr string, q map[string]string, headers map[string]string, hook func() error) error {
		_, _, err := client.CallWithHeadersLimitBeforeSend(auth.WithKISOrigin(context.Background(), origin), "default", "prod", "GET", path, tr, q, nil, headers, 4, hook)
		return err
	}
	kr := map[string]string{"FID_PERIOD_DIV_CODE": "D"}
	indexDaily := map[string]string{"FID_PERIOD_DIV_CODE": "D"}
	if err := call("history_cache", mk4KR, "FHKST03010100", kr, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := call("history_cache", historyIndex, "FHKUP03500100", indexDaily, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || keys[0] != "prod" || keys[1] != "prod" {
		t.Fatalf("selected keys=%v", keys)
	}
	for _, tc := range []struct{ origin, path, tr string }{
		{"manual", mk4KR, "FHKST03010100"},
		{"execution", historyIndex, "FHKUP03500100"},
		{"portfolio_read", "/uapi/domestic-stock/v1/trading/inquire-balance", "TTTC8434R"},
	} {
		if err := call(tc.origin, tc.path, tc.tr, kr, nil, nil); err != nil {
			t.Fatal(err)
		}
		if keys[len(keys)-1] != "prod" {
			t.Fatalf("outside tuple used pool: %+v", tc)
		}
	}
	reply = `{"rt_cd":"0"}`
	redirect = true
	before := len(keys)
	if err := call("history_cache", historyIndex, "FHKUP03500100", indexDaily, nil, nil); err == nil {
		t.Fatal("redirect accepted")
	}
	if len(keys) != before+1 {
		t.Fatal("redirect caused extra physical send")
	}
	redirect = false
	before = len(keys)
	if err := call("history_cache", mk4KR, "FHKST03010100", kr, map[string]string{"AppKey": "extra"}, nil); err == nil {
		t.Fatal("credential override accepted")
	}
	closed := errors.New("window closed")
	if err := call("history_cache", mk4KR, "FHKST03010100", kr, nil, func() error { return closed }); !errors.Is(err, closed) {
		t.Fatal("window hook lost")
	}
	if len(keys) != before {
		t.Fatal("rejected request physically sent")
	}
	for _, code := range []string{"EGW00201", "EGW00215", "EGW00123"} {
		reply = `{"rt_cd":"1","msg_cd":"` + code + `"}`
		before := len(keys)
		if err := call("history_cache", mk4KR, "FHKST03010100", kr, nil, nil); err == nil {
			t.Fatal("provider failure accepted")
		}
		if len(keys) != before+1 {
			t.Fatal("hidden retry/failover")
		}
	}
	if tokens["prod"] != 1 || tokens["extra"] != 0 {
		t.Fatalf("tokenP counts=%v", tokens)
	}
}

func TestMK4ProdShareAcrossTRsAndDelayedTokenWindow(t *testing.T) {
	t.Setenv("KIS_COLLECTION_RPS", "10")
	t.Setenv("KIS_PROD_COLLECTION_PERCENT", "50")
	var mu sync.Mutex
	var sends []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"t","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		mu.Lock()
		sends = append(sends, time.Now())
		mu.Unlock()
		_, _ = w.Write([]byte(`{"rt_cd":"0"}`))
	}))
	defer server.Close()
	// Duplicate app aliases cannot create an additional budget.
	c := NewClient(auth.NewManager(&config.Config{MyApp: "prod", MySec: "sec", ProdUrl: server.URL}))
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path, tr, q := mk4KR, "FHKST03010100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}
			if i%2 == 1 {
				path, tr, q = historyIndex, "FHKUP03500100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}
			}
			if _, _, err := c.CallWithHeaders(auth.WithKISOrigin(context.Background(), "history_cache"), "", "prod", "GET", path, tr, q, nil, nil); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if len(sends) != 3 || c.historyBudget.owner != c.auth {
		t.Fatal("duplicate budget/physical count")
	}
	for i := 1; i < len(sends); i++ {
		if sends[i].Sub(sends[i-1]) < 195*time.Millisecond {
			t.Fatalf("PROD share exceeded: %v", sends)
		}
	}
	// The window can expire while waiting for the shared TR budget.
	end := time.Now().Add(30 * time.Millisecond)
	_, _, err := c.CallWithHeadersLimitBeforeSend(auth.WithKISOrigin(context.Background(), "history_cache"), "", "prod", "GET", mk4KR, "FHKST03010100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}, nil, nil, 1, func() error {
		if time.Now().After(end) {
			return errors.New("window closed")
		}
		return nil
	})
	if err == nil || len(sends) != 3 {
		t.Fatal("window was checked before budget wait")
	}
	ctx, cancel := context.WithCancel(auth.WithKISOrigin(context.Background(), "history_cache"))
	cancel()
	if _, _, err := c.CallWithHeaders(ctx, "", "prod", "GET", mk4KR, "FHKST03010100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}, nil, nil); err == nil || len(sends) != 3 {
		t.Fatal("cancel sent")
	}
}

func TestMK4BudgetConfiguration(t *testing.T) {
	for _, invalid := range []string{"0", "-1", "NaN", "Inf", "101", "1e-300"} {
		t.Setenv("KIS_PROD_COLLECTION_PERCENT", invalid)
		p := newHistoryBudget(auth.NewManager(&config.Config{}))
		if p.err == nil {
			t.Fatalf("invalid share %s accepted", invalid)
		}
	}
	t.Setenv("KIS_PROD_COLLECTION_PERCENT", "25")
	t.Setenv("KIS_COLLECTION_RPS", "10")
	p := newHistoryBudget(auth.NewManager(&config.Config{MyApp: "prod", MySec: "sec"}))
	if p.err != nil || p.interval != 400*time.Millisecond {
		t.Fatal("budget not key-wide/configured")
	}
}

func TestWTSCollectionPoolHasOneProdMember(t *testing.T) {
	owner := auth.NewManager(&config.Config{MyApp: "prod", MySec: "fixture"})
	pool := newHistoryBudget(owner)
	if pool.err != nil || pool.owner != owner {
		t.Fatal("single-key WTS configuration must retain one PROD REST member")
	}
}

func waitHistoryQueue(t *testing.T, p *historyBudget, foreground, background int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		gotForeground, gotBackground := p.queuedForTest()
		if gotForeground == foreground && gotBackground == background {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("queue=(fg %d, bg %d), want (fg %d, bg %d)", gotForeground, gotBackground, foreground, background)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestHistoryBudgetForegroundBeatsQueuedBackground(t *testing.T) {
	p := newHistoryBudget(auth.NewManager(&config.Config{MyApp: "prod", MySec: "fixture"}))
	if p.err != nil {
		t.Fatal(p.err)
	}
	p.holdForTest()

	granted := make(chan string, 4)
	release := make(chan struct{})
	var wg sync.WaitGroup
	start := func(label string, ctx context.Context) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.acquire(ctx); err != nil {
				granted <- label + ":error"
				return
			}
			granted <- label
			<-release
			p.release()
		}()
	}
	for index := 0; index < 3; index++ {
		start("background", WithHistoryBackground(context.Background()))
	}
	waitHistoryQueue(t, p, 0, 3)
	start("foreground", context.Background())
	waitHistoryQueue(t, p, 1, 3)

	p.releaseForTest()
	if first := <-granted; first != "foreground" {
		t.Fatalf("first released grant = %q, want foreground", first)
	}
	close(release)
	wg.Wait()
}

func TestHistoryBudgetMixedPriorityKeepsOneSendAndInterval(t *testing.T) {
	t.Setenv("KIS_COLLECTION_RPS", "10")
	t.Setenv("KIS_PROD_COLLECTION_PERCENT", "50")
	var mu sync.Mutex
	var inFlight, maxInFlight int
	var sends []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			return
		}
		mu.Lock()
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		sends = append(sends, time.Now())
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		_, _ = w.Write([]byte(`{"rt_cd":"0"}`))
	}))
	defer server.Close()
	client := NewClient(auth.NewManager(&config.Config{MyApp: "prod", MySec: "fixture", ProdUrl: server.URL}))

	var wg sync.WaitGroup
	for index := 0; index < 4; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			ctx := auth.WithKISOrigin(context.Background(), "history_cache")
			if index%2 == 1 {
				ctx = WithHistoryBackground(ctx)
			}
			if _, _, err := client.CallWithHeadersLimitBeforeSend(ctx, "", "prod", "GET", mk4KR, "FHKST03010100",
				map[string]string{"FID_PERIOD_DIV_CODE": "D"}, nil, nil, 1, nil); err != nil {
				t.Error(err)
			}
		}(index)
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(sends) != 4 {
		t.Fatalf("physical sends=%d, want 4", len(sends))
	}
	if maxInFlight != 1 {
		t.Fatalf("max in-flight=%d, want 1", maxInFlight)
	}
	for index := 1; index < len(sends); index++ {
		if gap := sends[index].Sub(sends[index-1]); gap < 190*time.Millisecond {
			t.Fatalf("collection interval weakened: send %d followed after %v", index, gap)
		}
	}
}

func TestHistoryBudgetCancelledWaiterDoesNotStarveFollower(t *testing.T) {
	p := newHistoryBudget(auth.NewManager(&config.Config{MyApp: "prod", MySec: "fixture"}))
	if p.err != nil {
		t.Fatal(p.err)
	}
	p.holdForTest()

	cancelledContext, cancel := context.WithCancel(WithHistoryBackground(context.Background()))
	cancelledResult := make(chan error, 1)
	go func() {
		_, err := p.acquire(cancelledContext)
		cancelledResult <- err
	}()
	waitHistoryQueue(t, p, 0, 1)

	foregroundGranted := make(chan struct{}, 1)
	go func() {
		if _, err := p.acquire(context.Background()); err == nil {
			foregroundGranted <- struct{}{}
		}
	}()
	waitHistoryQueue(t, p, 1, 1)

	cancel()
	if err := <-cancelledResult; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled waiter error = %v", err)
	}
	waitHistoryQueue(t, p, 1, 0)

	p.releaseForTest()
	select {
	case <-foregroundGranted:
	case <-time.After(2 * time.Second):
		t.Fatal("foreground follower starved after cancelled background waiter")
	}
	p.release()
}

func TestNewClientKeepsTransportContracts(t *testing.T) {
	c := NewClient(auth.NewManager(&config.Config{MyApp: "prod", MySec: "sec"}))
	api, ok := c.http.Transport.(*http.Transport)
	if !ok || c.http.Timeout != 15*time.Second || api.DialContext == nil {
		t.Fatalf("api transport contract lost: %T %v", c.http.Transport, c.http.Timeout)
	}
	calendar, ok := c.calendarHTTP.Transport.(*http.Transport)
	if !ok || c.calendarHTTP.Timeout != 15*time.Second || c.calendarHTTP.CheckRedirect == nil ||
		!calendar.DisableKeepAlives || calendar.ForceAttemptHTTP2 || calendar.DialContext == nil {
		t.Fatalf("calendar transport contract lost: %+v", calendar)
	}
}

type roundTripFunc struct {
	roundTrip func(*http.Request) (*http.Response, error)
}

func (f *roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f.roundTrip(request)
}

func TestCollectionHTTPPreservesMockTransportAndHardensRealTransport(t *testing.T) {
	mock := &roundTripFunc{roundTrip: func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	}}
	original := &http.Client{Transport: mock}
	hardened := collectionHTTP(original)
	if hardened == original || hardened.Transport != mock || hardened.CheckRedirect == nil {
		t.Fatal("mock RoundTripper contract not preserved")
	}

	base := &http.Transport{ForceAttemptHTTP2: true}
	real := collectionHTTP(&http.Client{Transport: base})
	guarded, ok := real.Transport.(*singleSendTransport)
	if !ok {
		t.Fatalf("real transport not wrapped: %T", real.Transport)
	}
	transport := guarded.base
	if transport.DisableKeepAlives || transport.ForceAttemptHTTP2 || transport.IdleConnTimeout <= 0 ||
		transport.TLSNextProto == nil || len(transport.TLSNextProto) != 0 || transport.DialContext == nil {
		t.Fatalf("real transport was not hardened for IPv4 single-send: %+v", transport)
	}
	if again := collectionHTTP(&http.Client{Transport: base}); again.Transport != real.Transport {
		t.Fatal("hardened transport must be shared so keep-alive connections are reused across pages")
	}
	if base.DisableKeepAlives || base.MaxIdleConns != 0 {
		t.Fatal("original transport was mutated")
	}
}
