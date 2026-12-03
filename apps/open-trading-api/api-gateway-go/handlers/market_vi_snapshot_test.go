package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/redis/go-redis/v9"
)

const n58Code = "005930"

type n58VIResponse struct {
	Active []marketdata.VI        `json:"active"`
	Safety marketdata.EntrySafety `json:"entry_safety"`
}

type n58VIFixture struct {
	app   *fiber.App
	rdb   *redis.Client
	reply func(http.ResponseWriter, *http.Request)
	mu    sync.Mutex
	sends []string
}

func newN58VIFixture(t *testing.T, reply func(http.ResponseWriter, *http.Request), verifier func(*VISnapshotVerifier)) *n58VIFixture {
	t.Helper()
	redisURL := os.Getenv("REDIS_TEST_URL")
	if redisURL == "" {
		t.Skip("REDIS_TEST_URL required for isolated VI fixture")
	}
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	f := &n58VIFixture{app: fiber.New(), rdb: redis.NewClient(opts), reply: reply}
	ctx := context.Background()
	today := marketdata.TodayKST(time.Now())
	keys := []string{"md:vi:active", "md:feed:status", marketdata.VIEventKey(today)}
	if err := f.rdb.Del(ctx, keys...).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		f.rdb.Del(ctx, keys...)
		f.rdb.Close()
	})
	t.Setenv("KIS_COLLECTION_RPS", "20")
	t.Setenv("KIS_PROD_COLLECTION_PERCENT", "100")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			expires := time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05")
			fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expires)
			return
		}
		query := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/uapi/domestic-stock/v1/quotations/inquire-price" ||
			r.Header.Get("tr_id") != "FHKST01010100" || r.Header.Get("appkey") != "vi-prod-fixture" || !r.Close {
			t.Error("unexpected KIS VI transport")
		}
		f.mu.Lock()
		f.sends = append(f.sends, query.Get("FID_COND_MRKT_DIV_CODE")+":"+query.Get("FID_INPUT_ISCD"))
		f.mu.Unlock()
		if f.reply == nil {
			io.WriteString(w, `{"rt_cd":"0","output":{"vi_cls_code":"N"}}`)
		} else {
			f.reply(w, r)
		}
	}))
	t.Cleanup(server.Close)
	bus, err := marketdata.New(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close() })
	kisClient := kis.NewClient(auth.NewManager(&config.Config{
		MyApp: "vi-prod-fixture", MySec: "fixture", ProdUrl: server.URL,
	}))
	d := &Deps{MarketData: bus, KIS: kisClient, VISnapshots: NewVISnapshotVerifier()}
	if verifier != nil {
		verifier(d.VISnapshots)
	}
	f.app.Get("/vi", marketRedisVI(d))
	copied := *d
	f.app.Get("/vi-copied", marketRedisVI(&copied))
	nilVerifierDeps := &Deps{MarketData: bus, KIS: kisClient}
	f.app.Get("/vi-nil", marketRedisVI(nilVerifierDeps))
	return f
}

func (f *n58VIFixture) status(t *testing.T, generation, revision uint64, incarnation string, confirmed bool) {
	t.Helper()
	state := "unconfirmed"
	if confirmed {
		state = "confirmed"
	}
	c := marketdata.EntryConfirmation{State: state, Measured: confirmed, RegistrationRevision: revision}
	safety := marketdata.EntrySafety{Provider: "kis", Connected: true, SocketGeneration: generation,
		BusinessDate: marketdata.TodayKST(time.Now()), ObservedAt: time.Now().UnixMilli(),
		VI: map[string]marketdata.EntryConfirmation{
			"krx": c, "nxt:" + n58Code: c, "unified:" + n58Code: c,
		},
	}
	raw, err := json.Marshal(safety)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.rdb.HSet(context.Background(), "md:feed:status", "entry_safety", raw, "bus_contract_v2_incarnation", incarnation).Err(); err != nil {
		t.Fatal(err)
	}
}

func (f *n58VIFixture) get(path, caller string) (n58VIResponse, error) {
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-MTD-Internal-Caller", caller)
	resp, err := f.app.Test(req, -1)
	if err != nil {
		return n58VIResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return n58VIResponse{}, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}
	var out n58VIResponse
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, err
}

func (f *n58VIFixture) read(t *testing.T, path, caller string) n58VIResponse {
	t.Helper()
	out, err := f.get(path, caller)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *n58VIFixture) sent(t *testing.T, want []string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !reflect.DeepEqual(f.sends, want) {
		t.Fatalf("physical requests got %v want %v", f.sends, want)
	}
}

func TestN58VIRequiresCallerScopeAndAcknowledgement(t *testing.T) {
	f := newN58VIFixture(t, nil, nil)
	f.status(t, 1, 2, "feed-a", true)
	for _, request := range []struct{ path, caller string }{
		{"/vi?axis=krx&codes=" + n58Code, ""},
		{"/vi?axis=krx&codes=" + n58Code, "desk"},
		{"/vi", "watch-bot"},
		{"/vi?axis=krx", "watch-bot"},
		{"/vi?codes=" + n58Code, "watch-bot"},
		{"/vi?axis=krx&codes=005930,invalid", "watch-bot"},
		{"/vi?axis=krx&codes=" + strings.Repeat("005930,", 32) + n58Code, "watch-bot"},
	} {
		f.read(t, request.path, request.caller)
	}
	f.status(t, 1, 2, "feed-a", false)
	out := f.read(t, "/vi?axis=krx&codes="+n58Code, "watch-bot")
	if out.Safety.VI["krx"].State != "unconfirmed" {
		t.Fatal(out)
	}
	f.status(t, 1, 0, "feed-a", true)
	f.read(t, "/vi?axis=nxt&codes="+n58Code, "watch-bot")
	f.sent(t, nil)
}

func TestN58VIAxesCacheAndReregister(t *testing.T) {
	for _, tc := range []struct {
		axis, venues string
		divisions    []string
	}{
		{"krx", "krx", []string{"J"}},
		{"nxt", "nxt", []string{"NX"}},
		{"unified", "krx", []string{"J"}},
		{"unified", "nxt", []string{"NX"}},
		{"unified", "krx,nxt", []string{"J", "NX"}},
		{"unified", "", []string{"J", "NX"}},
	} {
		t.Run(tc.axis+"/"+tc.venues, func(t *testing.T) {
			f := newN58VIFixture(t, nil, nil)
			path := "/vi?axis=" + tc.axis + "&venues=" + tc.venues + "&codes=" + n58Code
			key := tc.axis
			if tc.axis != "krx" {
				key += ":" + n58Code
			}
			var want []string
			for _, state := range []struct {
				generation, revision uint64
				incarnation          string
			}{{1, 2, "feed-a"}, {2, 2, "feed-a"}, {2, 3, "feed-a"}, {2, 3, "feed-b"}} {
				f.status(t, state.generation, state.revision, state.incarnation, true)
				for _, div := range tc.divisions {
					want = append(want, div+":"+n58Code)
				}
				for range 2 {
					out := f.read(t, path, "watch-bot")
					if len(out.Active) != 0 || out.Safety.VI[key].State != "confirmed" {
						t.Fatal(out)
					}
					f.sent(t, want)
				}
			}
		})
	}
}

func TestN58VIActiveAndNewerWSWinsOnlyForMatchingSymbolAndVenue(t *testing.T) {
	var f *n58VIFixture
	f = newN58VIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Millisecond) // strictly after snapshotStartedAt
		today := marketdata.TodayKST(time.Now())
		event := fmt.Sprintf(`{"source":"kis","business_date":%q,"recv_ts":%q}`, today, fmt.Sprint(time.Now().UnixMilli()))
		// Release KRX for another symbol and release only the KRX venue on the
		// unified axis for the candidate, before the health ticker can run.
		if err := f.rdb.HSet(r.Context(), marketdata.VIEventKey(today),
			"krx:000660", event, "unified:005930:1", event).Err(); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"rt_cd":"0","output":{"vi_cls_code":"Y"}}`)
	}, nil)
	f.status(t, 1, 1, "feed-a", true)
	krx := f.read(t, "/vi?axis=krx&codes="+n58Code, "watch-bot")
	if len(krx.Active) != 1 || krx.Active[0].Code != n58Code || krx.Active[0].Axis != "krx" {
		t.Fatalf("another symbol must not suppress the KRX halt: %+v", krx)
	}
	fixed := "/vi?axis=unified&venues=krx&codes=" + n58Code
	// Establish both Y results without a same-venue release for NXT.
	both := f.read(t, "/vi?axis=unified&codes="+n58Code, "watch-bot")
	if len(both.Active) != 1 || both.Active[0].Axis != "unified" || both.Active[0].KisExchClsCode != "2" {
		t.Fatalf("live KRX release must not suppress NXT's synthetic halt: %+v", both)
	}
	out := f.read(t, fixed, "watch-bot")
	if len(out.Active) != 0 || out.Safety.VI["unified:"+n58Code].State != "confirmed" {
		t.Fatalf("stale REST result survived matching WS release: %+v", out)
	}
	f.sent(t, []string{"J:005930", "J:005930", "NX:005930"})
}

func TestN58VIActiveResultExpires(t *testing.T) {
	f := newN58VIFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"rt_cd":"0","output":{"vi_cls_code":"Y"}}`)
	}, func(v *VISnapshotVerifier) { v.activeTTL = 20 * time.Millisecond })
	f.status(t, 1, 1, "feed-a", true)
	path := "/vi?axis=unified&venues=krx&codes=" + n58Code
	for range 2 {
		out := f.read(t, path, "watch-bot")
		if len(out.Active) != 1 || out.Active[0].KisExchClsCode != "1" || !out.Active[0].Active {
			t.Fatalf("expected KRX active result: %+v", out)
		}
		time.Sleep(25 * time.Millisecond)
	}
	f.sent(t, []string{"J:005930", "J:005930"})
}

func TestN58VIUnverifiedResponseFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"empty", `{"rt_cd":"0","output":{"vi_cls_code":""}}`, 200},
		{"unknown-0", `{"rt_cd":"0","output":{"vi_cls_code":"0"}}`, 200},
		{"unknown-1", `{"rt_cd":"0","output":{"vi_cls_code":"1"}}`, 200},
		{"rt_cd", `{"rt_cd":"1","output":{"vi_cls_code":"N"}}`, 200},
		{"http", `{"rt_cd":"0","output":{"vi_cls_code":"N"}}`, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newN58VIFixture(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}, nil)
			f.status(t, 1, 1, "feed-a", true)
			for range 3 {
				out := f.read(t, "/vi?axis=nxt&codes="+n58Code, "watch-bot")
				conf := out.Safety.VI["nxt:"+n58Code]
				if conf.State != "unconfirmed" || conf.Reason != viSnapshotUnverified {
					t.Fatalf("unsafe confirmation: %+v", conf)
				}
			}
			f.sent(t, []string{"NX:005930"})
		})
	}
}

func TestN58VIBudgetCooldownAcrossKeys(t *testing.T) {
	for _, name := range []string{"429", "EGW00201", "timeout"} {
		t.Run(name, func(t *testing.T) {
			f := newN58VIFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch name {
				case "429":
					w.WriteHeader(http.StatusTooManyRequests)
				case "EGW00201":
					io.WriteString(w, `{"rt_cd":"1","msg_cd":"EGW00201"}`)
				case "timeout":
					<-r.Context().Done()
				}
			}, func(v *VISnapshotVerifier) { v.timeout = 200 * time.Millisecond })
			f.status(t, 1, 1, "feed-a", true)
			for _, axis := range []string{"krx", "krx", "nxt", "unified"} {
				out := f.read(t, "/vi?axis="+axis+"&codes="+n58Code, "watch-bot")
				key := axis
				if axis != "krx" {
					key += ":" + n58Code
				}
				if conf := out.Safety.VI[key]; conf.State != "unconfirmed" || conf.Reason != viSnapshotBudget {
					t.Fatalf("budget must fail closed: %+v", conf)
				}
			}
			f.sent(t, []string{"J:005930"})
		})
	}
}

func TestN58VIConcurrentRequestsSharePhysicalSend(t *testing.T) {
	started := make(chan struct{}, 8)
	reply := make(chan struct{})
	f := newN58VIFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		started <- struct{}{}
		<-reply
		io.WriteString(w, `{"rt_cd":"0","output":{"vi_cls_code":"N"}}`)
	}, nil)
	f.status(t, 1, 1, "feed-a", true)
	const readers = 8
	var ready sync.WaitGroup
	ready.Add(readers)
	errs := make(chan error, readers)
	for range readers {
		go func() {
			ready.Done()
			out, err := f.get("/vi?axis=nxt&codes="+n58Code, "watch-bot")
			if err == nil && out.Safety.VI["nxt:"+n58Code].State != "confirmed" {
				err = fmt.Errorf("unexpected result: %+v", out)
			}
			errs <- err
		}()
	}
	ready.Wait()
	select {
	case <-started:
	case <-time.After(time.Second):
		close(reply)
		t.Fatal("fixture did not receive a KIS request")
	}
	close(reply)
	for range readers {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	f.sent(t, []string{"NX:005930"})
}

func TestN58DepsCopySharesVISnapshotVerifier(t *testing.T) {
	f := newN58VIFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"rt_cd":"0","output":{"vi_cls_code":"N"}}`)
	}, nil)
	f.status(t, 1, 1, "feed-a", true)
	for _, path := range []string{"/vi?axis=nxt&codes=" + n58Code, "/vi-copied?axis=nxt&codes=" + n58Code} {
		out := f.read(t, path, "watch-bot")
		if out.Safety.VI["nxt:"+n58Code].State != "confirmed" {
			t.Fatalf("%s: unexpected safety %+v", path, out.Safety.VI)
		}
	}
	f.sent(t, []string{"NX:005930"})
}

func TestN58NilVerifierFailsClosedWithoutKISCall(t *testing.T) {
	f := newN58VIFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("KIS REST should not be called when VISnapshots verifier is nil")
		io.WriteString(w, `{"rt_cd":"0","output":{"vi_cls_code":"N"}}`)
	}, nil)
	f.status(t, 1, 1, "feed-a", true)
	for _, tc := range []struct {
		query, key string
	}{
		{"axis=krx&codes=" + n58Code, "krx"},
		{"axis=nxt&codes=" + n58Code, "nxt:" + n58Code},
		{"axis=unified&venues=krx,nxt&codes=" + n58Code, "unified:" + n58Code},
	} {
		for range 2 {
			out := f.read(t, "/vi-nil?"+tc.query, "watch-bot")
			conf := out.Safety.VI[tc.key]
			if conf.State != "unconfirmed" || conf.Reason != viSnapshotUnverified {
				t.Fatalf("%s: expected fail-closed unverified, got %+v", tc.query, conf)
			}
		}
	}
	f.sent(t, nil)
}
