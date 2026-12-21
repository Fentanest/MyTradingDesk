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
	now := time.Now()
	socket := &marketdata.EntrySocket{Generation: generation, BusinessDate: marketdata.TodayKST(now),
		Connected: true, LastReceivedAt: now.UnixMilli()}
	registration := marketdata.EntryConfirmation{State: "unconfirmed", RegistrationRevision: revision, Socket: socket}
	if confirmed {
		registration.Reason = marketdata.KRXVIWaitingForSnapshot
		registration.RegistrationAckAt = now.UnixMilli()
	}
	// D564: all three axes publish axis-level date-key registration evidence.
	vi := map[string]marketdata.EntryConfirmation{}
	for _, axis := range []string{"krx", "nxt", "unified"} {
		vi[axis] = registration
	}
	safety := marketdata.EntrySafety{Provider: "kis", Connected: true, SocketGeneration: generation,
		BusinessDate: socket.BusinessDate, ObservedAt: now.UnixMilli(), LastReceivedAt: now.UnixMilli(),
		VI: vi,
	}
	f.writeStatus(t, safety, incarnation)
}

func (f *n58VIFixture) writeStatus(t *testing.T, safety marketdata.EntrySafety, incarnation string) {
	t.Helper()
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
			key := tc.axis + ":" + n58Code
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
	if len(out.Active) != 0 || out.Safety.VI["unified:"+n58Code].State != "unconfirmed" ||
		out.Safety.VI["unified:"+n58Code].Reason != viSnapshotActive {
		t.Fatalf("venue-scoped REST Y must keep unified unconfirmed: %+v", out)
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
				key := axis + ":" + n58Code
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
		{"axis=krx&codes=" + n58Code, "krx:" + n58Code},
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

func TestIssue85QuietKRXRecoveryUsesCandidateSnapshotOnEveryRegistration(t *testing.T) {
	const activeCode, unknownCode = "000660", "035420"
	f := newN58VIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("FID_INPUT_ISCD") {
		case n58Code:
			io.WriteString(w, `{"rt_cd":"0","output":{"vi_cls_code":"N"}}`)
		case activeCode:
			io.WriteString(w, `{"rt_cd":"0","output":{"vi_cls_code":"Y"}}`)
		case unknownCode:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}, nil)
	var want []string
	for i, scope := range []string{"feed-a", "feed-a", "feed-b"} {
		revision := uint64(i + 1)
		f.status(t, revision, revision, scope, false)
		if out := f.read(t, "/vi?axis=krx&codes="+n58Code, "watch-bot"); out.Safety.VI["krx:"+n58Code].State != "unconfirmed" {
			t.Fatalf("unacknowledged registration allowed a candidate: %+v", out)
		}
		f.sent(t, want)
		f.status(t, revision, revision, scope, true)
		// An unscoped reply never carries candidate confirmation.
		unscoped := f.read(t, "/vi", "watch-bot")
		if unscoped.Safety.VI["krx"].State != "unconfirmed" || unscoped.Safety.VI["krx:"+n58Code].State != "" {
			t.Fatalf("ACK alone allowed a candidate: %+v", unscoped)
		}
		f.sent(t, want)

		out := f.read(t, "/vi?axis=krx&codes="+n58Code+","+activeCode+","+unknownCode, "watch-bot")
		c := out.Safety.VI["krx:"+n58Code]
		if c.State != "confirmed" || !c.Measured || c.RegistrationRevision != revision ||
			c.LastConfirmedAt < out.Safety.VI["krx"].RegistrationAckAt ||
			out.Safety.VI["krx"].State != "unconfirmed" {
			t.Fatalf("quiet registration did not verify only the inactive candidate: %+v", out)
		}
		if out.Safety.VI["krx:"+activeCode].Reason != viSnapshotActive ||
			out.Safety.VI["krx:"+unknownCode].Reason != viSnapshotUnverified ||
			len(out.Active) != 1 || out.Active[0].Code != activeCode {
			t.Fatalf("active or failed snapshot escaped the KRX gate: %+v", out)
		}
		want = append(want, "J:"+n58Code, "J:"+activeCode, "J:"+unknownCode)
		f.sent(t, want)
	}
}

func TestIssue85KRXSnapshotCannotCrossRegistrationChange(t *testing.T) {
	started := make(chan struct{}, 1)
	reply := make(chan struct{})
	f := newN58VIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-reply:
			io.WriteString(w, `{"rt_cd":"0","output":{"vi_cls_code":"N"}}`)
		case <-r.Context().Done():
		}
	}, nil)
	f.status(t, 1, 1, "feed-a", true)
	type response struct {
		out n58VIResponse
		err error
	}
	done := make(chan response, 1)
	go func() {
		out, err := f.get("/vi?axis=krx&codes="+n58Code, "watch-bot")
		done <- response{out, err}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		close(reply)
		t.Fatal("fixture did not receive KRX snapshot")
	}
	f.status(t, 2, 2, "feed-a", true)
	close(reply)
	result := <-done
	if result.err != nil || result.out.Safety.VI["krx:"+n58Code].State != "unconfirmed" {
		t.Fatalf("retired snapshot confirmed new registration: %+v", result)
	}
	out := f.read(t, "/vi?axis=krx&codes="+n58Code, "watch-bot")
	if c := out.Safety.VI["krx:"+n58Code]; c.State != "confirmed" || c.RegistrationRevision != 2 {
		t.Fatalf("fresh snapshot did not verify current registration: %+v", out)
	}
	f.sent(t, []string{"J:" + n58Code, "J:" + n58Code})
}

func TestIssue85KRXSnapshotResolvesOnlyEarlierCandidateActivation(t *testing.T) {
	f := newN58VIFixture(t, nil, nil)
	f.status(t, 1, 1, "feed-a", true)
	ctx := context.Background()
	now := time.Now().In(kstZone)
	date := marketdata.TodayKST(now)
	path := "/vi?axis=krx&codes=" + n58Code
	writeActivation := func(code string, receipt time.Time) {
		t.Helper()
		row := fmt.Sprintf(`{"source":"kis","business_date":%q,"shcode":%q,"axis":"krx","active":"true","vi_time":%q,"recv_ts":%q}`,
			date, code, receipt.Format("150405"), fmt.Sprint(receipt.UnixMilli()))
		if err := f.rdb.HSet(ctx, "md:vi:active", code, row).Err(); err != nil {
			t.Fatal(err)
		}
	}
	// Use a trading clock safely before the ACK, including at the start of a calendar day.
	old := now.Add(-2 * time.Second)
	if marketdata.TodayKST(old) != date {
		t.Skip("same-date activation needs at least two seconds after midnight")
	}
	writeActivation(n58Code, old)
	writeActivation("000660", old)
	out := f.read(t, path, "watch-bot")
	if len(out.Active) != 1 || out.Active[0].Code != "000660" || out.Safety.VI["krx:"+n58Code].State != "confirmed" ||
		!f.rdb.HExists(ctx, "md:vi:active", n58Code).Val() {
		t.Fatalf("REST verification must be candidate scoped and preserve Redis evidence: %+v", out)
	}
	writeActivation(n58Code, time.Now().In(kstZone))
	out = f.read(t, path, "watch-bot")
	if c := out.Safety.VI["krx:"+n58Code]; len(out.Active) != 2 || c.State != "unconfirmed" || c.Reason != viSnapshotActive {
		t.Fatalf("active event on the current registration must block despite cached REST N: %+v", out)
	}
	f.status(t, 2, 2, "feed-a", false)
	out = f.read(t, path, "watch-bot")
	if c := out.Safety.VI["krx:"+n58Code]; len(out.Active) != 2 || c.State != "unconfirmed" {
		t.Fatalf("retiring damaged registration must preserve the active row and discard cached N: %+v", out)
	}
	f.sent(t, []string{"J:" + n58Code})
}

func TestIssue85NXTUsesItsOwnLiveSocketAndCache(t *testing.T) {
	f := newN58VIFixture(t, nil, nil)
	now := time.Now()
	date := marketdata.TodayKST(now)
	nxtKey := "nxt:" + n58Code
	nxtSocket := marketdata.EntrySocket{Generation: 5, BusinessDate: date, Connected: true, LastReceivedAt: now.UnixMilli()}
	nxtReg := marketdata.EntryConfirmation{State: "unconfirmed", Reason: marketdata.KRXVIWaitingForSnapshot,
		RegistrationRevision: 11, RegistrationAckAt: now.UnixMilli(), Socket: &nxtSocket}
	krxSocket := marketdata.EntrySocket{Generation: 6, BusinessDate: date}
	krxReg := marketdata.EntryConfirmation{State: "unconfirmed", Reason: "socket_disconnected", RegistrationRevision: 12, Socket: &krxSocket}
	safety := marketdata.EntrySafety{Provider: "kis", BusinessDate: date, SocketGeneration: 6,
		ObservedAt: now.UnixMilli(), VI: map[string]marketdata.EntryConfirmation{
			"krx": krxReg, "nxt": nxtReg,
			"unified": {State: "unconfirmed", Reason: "socket_disconnected", RegistrationRevision: 12, Socket: &krxSocket},
		}}
	path := "/vi?axis=nxt&codes=" + n58Code
	f.writeStatus(t, safety, "feed-a")
	if out := f.read(t, path, "watch-bot"); out.Safety.VI[nxtKey].State != "confirmed" {
		t.Fatalf("independent NXT verification blocked: %+v", out)
	}

	// A newer live KRX socket must not evict the independent NXT confirmation.
	krxSocket.Generation = 7
	krxSocket.Connected = true
	krxSocket.LastReceivedAt = time.Now().UnixMilli()
	krxReg.Reason = marketdata.KRXVIWaitingForSnapshot
	krxReg.RegistrationRevision = 13
	krxReg.RegistrationAckAt = krxSocket.LastReceivedAt
	safety.SocketGeneration = 7
	safety.Connected = true
	safety.LastReceivedAt = krxSocket.LastReceivedAt
	safety.ObservedAt = krxSocket.LastReceivedAt
	safety.VI["krx"] = krxReg
	f.writeStatus(t, safety, "feed-a")
	krxOut := f.read(t, "/vi?axis=krx&codes="+n58Code, "watch-bot")
	if krxOut.Safety.VI["krx:"+n58Code].State != "confirmed" {
		t.Fatalf("fresh KRX verification failed: %+v", krxOut)
	}
	if out := f.read(t, path, "watch-bot"); out.Safety.VI[nxtKey].State != "confirmed" {
		t.Fatalf("new KRX generation evicted an independent NXT confirmation: %+v", out)
	}

	// Stale NXT socket fails closed even while KRX stays live.
	nxtSocket.LastReceivedAt = now.Add(-91 * time.Second).UnixMilli()
	f.writeStatus(t, safety, "feed-a")
	out := f.read(t, path, "watch-bot")
	if c := out.Safety.VI[nxtKey]; c.State != "unconfirmed" || c.Reason != viSnapshotUnverified {
		t.Fatalf("NXT used another socket's freshness: %+v", out)
	}
	f.sent(t, []string{"NX:" + n58Code, "J:" + n58Code})
}

func TestIssue84MalformedCandidateVIIsNotAnInactiveSnapshot(t *testing.T) {
	f := newN58VIFixture(t, nil, nil)
	f.status(t, 1, 1, "feed-a", true)
	ctx := context.Background()
	date := marketdata.TodayKST(time.Now())
	bad := fmt.Sprintf(`{"source":"kis","axis":"krx","active":"true","shcode":"005930","business_date":%s}`, date)
	if err := f.rdb.HSet(ctx, "md:vi:active", n58Code, bad).Err(); err != nil {
		t.Fatal(err)
	}
	healthy := f.read(t, "/vi?axis=krx&codes=000660", "watch-bot")
	if healthy.Safety.VI["krx:000660"].State != "confirmed" {
		t.Fatalf("corruption affected another candidate: %+v", healthy)
	}
	req := httptest.NewRequest("GET", "/vi?axis=krx&codes="+n58Code, nil)
	req.Header.Set("X-MTD-Internal-Caller", "watch-bot")
	res, err := f.app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadGateway || f.rdb.HGet(ctx, "md:vi:active", n58Code).Val() != bad {
		t.Fatalf("stored VI corruption became an inactive response: HTTP %d", res.StatusCode)
	}
}

func TestD564ThreeAxisSnapshotVerificationAndUnifiedPartialFailure(t *testing.T) {
	t.Run("three_axes_verified_from_axis_ack", func(t *testing.T) {
		f := newN58VIFixture(t, nil, nil)
		f.status(t, 1, 2, "feed-a", true)
		for _, axis := range []string{"krx", "nxt"} {
			path := "/vi?axis=" + axis + "&codes=" + n58Code
			key := axis + ":" + n58Code
			out := f.read(t, path, "watch-bot")
			c := out.Safety.VI[key]
			if c.State != "confirmed" || !c.Measured || c.LastConfirmedAt <= 0 ||
				c.LastConfirmedAt < out.Safety.VI[axis].RegistrationAckAt {
				t.Fatalf("%s verification=%+v axis ack=%+v", axis, c, out.Safety.VI[axis])
			}
		}
		for _, venues := range []string{"krx", "nxt", "krx,nxt"} {
			path := "/vi?axis=unified&venues=" + venues + "&codes=" + n58Code
			out := f.read(t, path, "watch-bot")
			if c := out.Safety.VI["unified:"+n58Code]; c.State != "confirmed" || !c.Measured {
				t.Fatalf("unified venues=%s verification=%+v", venues, c)
			}
		}
		f.sent(t, []string{"J:" + n58Code, "NX:" + n58Code,
			"J:" + n58Code, "NX:" + n58Code})
	})

	for _, tc := range []struct {
		name, failDivision, body string
		status                   int
		reason                   string
		activeExchange           string
	}{
		{"nxt_venue_active", "NX", `{"rt_cd":"0","output":{"vi_cls_code":"Y"}}`, 200, viSnapshotActive, "2"},
		{"krx_venue_active", "J", `{"rt_cd":"0","output":{"vi_cls_code":"Y"}}`, 200, viSnapshotActive, "1"},
		{"nxt_venue_unverified", "NX", `{"rt_cd":"0","output":{"vi_cls_code":"0"}}`, 200, viSnapshotUnverified, ""},
		{"krx_venue_http_failure", "J", `{}`, 503, viSnapshotUnverified, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newN58VIFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("FID_COND_MRKT_DIV_CODE") == tc.failDivision {
					if tc.status != 200 {
						w.WriteHeader(tc.status)
					}
					io.WriteString(w, tc.body)
					return
				}
				io.WriteString(w, `{"rt_cd":"0","output":{"vi_cls_code":"N"}}`)
			}, nil)
			f.status(t, 1, 1, "feed-a", true)
			out := f.read(t, "/vi?axis=unified&venues=krx,nxt&codes="+n58Code, "watch-bot")
			c := out.Safety.VI["unified:"+n58Code]
			if c.State != "unconfirmed" || c.Reason != tc.reason || c.Measured {
				t.Fatalf("partial venue failure confirmation=%+v want unconfirmed(%s)", c, tc.reason)
			}
			if tc.activeExchange == "" {
				if len(out.Active) != 0 {
					t.Fatalf("failed venue produced active rows: %+v", out.Active)
				}
			} else if len(out.Active) != 1 || out.Active[0].Axis != "unified" ||
				out.Active[0].KisExchClsCode != tc.activeExchange {
				t.Fatalf("verified active venue=%s did not append expected row: %+v", tc.activeExchange, out.Active)
			}
			f.sent(t, []string{"J:" + n58Code, "NX:" + n58Code})
		})
	}
}

func TestD564UnifiedPostAckActiveAndLegacySymbolFallback(t *testing.T) {
	t.Run("post_ack_active_blocks_unified_confirmation", func(t *testing.T) {
		f := newN58VIFixture(t, nil, nil)
		f.status(t, 1, 1, "feed-a", true)
		now := time.Now()
		date := marketdata.TodayKST(now)
		row := fmt.Sprintf(`{"source":"kis","shcode":%q,"axis":"unified","business_date":%q,"active":"true","vi_time":"090001","recv_ts":%q,"kis_exch_cls_code":"2"}`,
			n58Code, date, fmt.Sprint(now.UnixMilli()))
		if err := f.rdb.HSet(context.Background(), "md:vi:active", "unified:"+n58Code+":2", row).Err(); err != nil {
			t.Fatal(err)
		}
		out := f.read(t, "/vi?axis=unified&venues=krx,nxt&codes="+n58Code, "watch-bot")
		if c := out.Safety.VI["unified:"+n58Code]; c.State != "unconfirmed" || c.Reason != viSnapshotActive {
			t.Fatalf("post-ACK active venue must block unified: %+v", c)
		}
	})

	t.Run("legacy_vi_symbol_key_required_fallback", func(t *testing.T) {
		f := newN58VIFixture(t, nil, nil)
		now := time.Now()
		date := marketdata.TodayKST(now)
		socket := &marketdata.EntrySocket{Generation: 2, BusinessDate: date, Connected: true, LastReceivedAt: now.UnixMilli()}
		confirmed := marketdata.EntryConfirmation{State: "confirmed", Measured: true,
			LastConfirmedAt: now.UnixMilli(), RegistrationRevision: 4, Socket: socket}
		safety := marketdata.EntrySafety{Provider: "kis", Connected: true, BusinessDate: date,
			ObservedAt: now.UnixMilli(), SocketGeneration: 2,
			VI: map[string]marketdata.EntryConfirmation{
				"krx": {State: "unconfirmed", Reason: marketdata.KRXVIWaitingForSnapshot,
					RegistrationRevision: 4, RegistrationAckAt: now.UnixMilli(), Socket: socket},
				"nxt":            {State: "unconfirmed", Reason: "vi_symbol_key_required", RegistrationRevision: 4, Socket: socket},
				"nxt:" + n58Code: confirmed,
			}}
		f.writeStatus(t, safety, "feed-a")
		out := f.read(t, "/vi?axis=nxt&codes="+n58Code, "watch-bot")
		if c := out.Safety.VI["nxt:"+n58Code]; c.State != "confirmed" || !c.Measured {
			t.Fatalf("legacy symbol confirmation path broke: %+v", c)
		}
		f.sent(t, []string{"NX:" + n58Code})
	})
}

func TestD564ApplyInitialVINilMapDoesNotPanic(t *testing.T) {
	safety := marketdata.EntrySafety{}
	targets := []viSnapshotTarget{
		{axis: "krx", code: n58Code, division: "J"},
		{axis: "nxt", code: n58Code, division: "NX"},
		{axis: "unified", code: n58Code, division: "J", exchange: "1"},
		{axis: "unified", code: n58Code, division: "NX", exchange: "2"},
	}
	active := applyInitialVI(nil, &safety, targets, nil, nil, nil)
	if len(active) != 0 || safety.VI != nil {
		t.Fatalf("empty entry_safety mutated: active=%v vi=%v", active, safety.VI)
	}
}
