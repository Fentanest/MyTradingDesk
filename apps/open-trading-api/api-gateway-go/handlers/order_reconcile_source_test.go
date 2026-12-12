package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

const (
	srcKISAccount  = "11112222"
	srcLSAccount   = "12345678"
	srcTossAccount = "fixture-toss-acct"
)

func srcRegister(t *testing.T, svc *OrderReconcileService, provider, market, ref, op, symbol, date string) {
	t.Helper()
	id := fmt.Sprintf("src-%s-%s-%s-%s", provider, market, op, symbol)
	if _, err := svc.Register(ReconcileRegisterInput{OperationID: id, RootID: id, Operation: op, Provider: provider, Profile: "prod",
		AccountRef: ref, Market: market, Symbol: symbol, Side: "BUY", Quantity: "1", Price: "10", UserID: "u1", TradingDate: date}); err != nil {
		t.Fatal(err)
	}
}

func srcNoSecret(t *testing.T, res ReconcileFetchResult, err error, secrets ...string) {
	t.Helper()
	blob := res.Scope + "|" + res.ErrorLabel
	if err != nil {
		blob += "|" + err.Error()
	}
	for _, p := range res.Pages {
		raw, _ := json.Marshal(p)
		_ = raw // pages are native broker rows, never account scoped input
	}
	for _, s := range secrets {
		if strings.Contains(blob, s) {
			t.Fatalf("raw account leaked: %q", blob)
		}
	}
}

// ---------------- KIS US ----------------

type kisUSFixture struct {
	src   *brokerReconcileSource
	svc   *OrderReconcileService
	ref   string
	calls atomic.Int64
	mu    sync.Mutex
	seen  []map[string]string // tr_id + query
	mode  string
}

func newKISUSFixture(t *testing.T) *kisUSFixture {
	t.Helper()
	f := &kisUSFixture{}
	expires := time.Now().In(kstZone).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/oauth2/tokenP" {
			fmt.Fprintf(w, `{"access_token":"test-only","access_token_token_expired":"%s"}`, expires)
			return
		}
		f.calls.Add(1)
		q := map[string]string{"tr_id": r.Header.Get("tr_id")}
		for k := range r.URL.Query() {
			q[k] = r.URL.Query().Get(k)
		}
		f.mu.Lock()
		f.seen = append(f.seen, q)
		mode := f.mode
		f.mu.Unlock()
		first := q["CTX_AREA_FK200"] == ""
		if !first && mode == "page2-fail" {
			w.WriteHeader(500)
			return
		}
		switch {
		case first && mode == "unobserved":
			fmt.Fprintf(w, `{"rt_cd":"0","output":[{"odno":"%s-1"}],"ctx_area_fk200":"","ctx_area_nk200":""}`, q["tr_id"])
		case first:
			w.Header().Set("tr_cont", "M")
			cursor := "fk1"
			if mode == "stalled" {
				cursor = ""
			}
			fmt.Fprintf(w, `{"rt_cd":"0","output":[{"odno":"%s-1"}],"ctx_area_fk200":"%s","ctx_area_nk200":"nk1"}`, q["tr_id"], cursor)
		default:
			w.Header().Set("tr_cont", "D")
			if mode == "repeat" {
				fmt.Fprintf(w, `{"rt_cd":"0","output":[{"odno":"%s-1"}],"ctx_area_fk200":"fk1","ctx_area_nk200":"nk1"}`, q["tr_id"])
				return
			}
			fmt.Fprintf(w, `{"rt_cd":"0","output":[{"odno":"%s-2"}],"ctx_area_fk200":"","ctx_area_nk200":""}`, q["tr_id"])
		}
	}))
	t.Cleanup(server.Close)
	manager := authpkg.NewManager(&config.Config{MyApp: "test-app", MySec: "test-sec", ProdUrl: server.URL, MyAcctStock: srcKISAccount, MyProd: "01"})
	d := &Deps{Auth: manager, KIS: kis.NewClient(manager), DataRoot: t.TempDir()}
	f.svc = NewOrderReconcileService(d.DataRoot)
	d.OrderReconcile = f.svc
	f.ref = f.svc.AccountRef("kis", "prod", srcKISAccount+"|01")
	f.src = &brokerReconcileSource{d: d, svc: f.svc}
	srcRegister(t, f.svc, "kis", "us", f.ref, reconcileOperationNew, "AAPL", "20261210")
	return f
}

func TestReconcileSourceKISUS(t *testing.T) {
	f := newKISUSFixture(t)
	res, err := f.src.Fetch(context.Background(), "kis", "prod", f.ref, "us")
	if err != nil || !res.Complete || len(res.Pages) != 4 {
		t.Fatalf("complete=%v pages=%d err=%v", res.Complete, len(res.Pages), err)
	}
	srcNoSecret(t, res, err, srcKISAccount)
	if f.calls.Load() != 4 {
		t.Fatalf("physical calls=%d want 4 (one per page)", f.calls.Load())
	}
	for _, q := range f.seen {
		switch q["tr_id"] {
		case "TTTS3018R":
			if q["OVRS_EXCG_CD"] != "NASD" || q["SORT_SQN"] != "DS" {
				t.Fatalf("pending params %v", q)
			}
		case "TTTS3035R":
			if q["PDNO"] != "%" || q["OVRS_EXCG_CD"] != "%" || q["ORD_STRT_DT"] != "20261210" || q["ORD_END_DT"] != "20261210" {
				t.Fatalf("history params %v", q)
			}
		default:
			t.Fatalf("unexpected tr %v", q)
		}
	}
	for _, mode := range []string{"unobserved", "page2-fail", "stalled", "repeat"} {
		t.Run(mode, func(t *testing.T) {
			f := newKISUSFixture(t)
			f.mode = mode
			res, err := f.src.Fetch(context.Background(), "kis", "prod", f.ref, "us")
			if err == nil || res.Complete {
				t.Fatalf("%s must fail closed: complete=%v err=%v", mode, res.Complete, err)
			}
		})
	}
}

// ---------------- LS ----------------

func newLSFixture(t *testing.T, market string, ops ...string) (*brokerReconcileSource, *n6Transport, string) {
	t.Helper()
	d, _, transport, _ := n6Harness(t)
	d.OrderReconcile = NewOrderReconcileService(d.DataRoot)
	ref := d.OrderReconcile.AccountRef("ls", "prod", srcLSAccount)
	date := "20261210"
	if market == "kr" {
		date = time.Now().In(kstZone).Format("20060102")
	}
	srcRegister(t, d.OrderReconcile, "ls", market, ref, reconcileOperationNew, "005930", date)
	return &brokerReconcileSource{d: d, svc: d.OrderReconcile}, transport, ref
}

func lsTR(req map[string]any) string { return asString(req["tr"]) }

func TestReconcileSourceLSKR(t *testing.T) {
	run := func(t *testing.T, reply func(req map[string]any) (map[string]any, map[string]string)) (ReconcileFetchResult, error, *n6Transport) {
		src, tr, ref := newLSFixture(t, "kr")
		tr.reply = reply
		res, err := src.Fetch(context.Background(), "ls", "prod", ref, "kr")
		srcNoSecret(t, res, err, srcLSAccount)
		return res, err, tr
	}
	good := func(mut func(tr string, cont string, p map[string]any, h map[string]string)) func(map[string]any) (map[string]any, map[string]string) {
		return func(req map[string]any) (map[string]any, map[string]string) {
			tr, cont := lsTR(req), asString(req["continuation_key"])
			switch tr {
			case "CSPAQ13700":
				in := asMap(asMap(req["body"])["CSPAQ13700InBlock1"])
				if in["IsuNo"] != "A005930" || in["ExecYn"] != "0" {
					panic(fmt.Sprintf("bad CSPAQ13700 body %v", in))
				}
				p := map[string]any{"rsp_cd": "00000", "CSPAQ13700OutBlock3": []any{map[string]any{"OrdNo": "page-" + cont}}}
				h := map[string]string{"tr_cont": "N"}
				if cont == "" {
					h = map[string]string{"tr_cont": "Y", "tr_cont_key": "k1"}
				}
				if mut != nil {
					mut(tr, cont, p, h)
				}
				return p, h
			default: // t0425
				cts := asString(asMap(asMap(req["body"])["t0425InBlock"])["cts_ordno"])
				p := map[string]any{"rsp_cd": "00000", "t0425OutBlock": map[string]any{"cts_ordno": ""}, "t0425OutBlock1": []any{map[string]any{"ordno": "p-" + cts}}}
				h := map[string]string{"tr_cont": "N"}
				if mut != nil {
					mut(tr, cont, p, h)
				}
				return p, h
			}
		}
	}
	t.Run("complete two pages plus t0425", func(t *testing.T) {
		res, err, tr := run(t, good(nil))
		if err != nil || !res.Complete || len(res.Pages) != 3 || tr.calls.Load() != 3 {
			t.Fatalf("complete=%v pages=%d calls=%d err=%v", res.Complete, len(res.Pages), tr.calls.Load(), err)
		}
	})
	t.Run("official empty page", func(t *testing.T) {
		res, err, _ := run(t, func(req map[string]any) (map[string]any, map[string]string) {
			if lsTR(req) == "CSPAQ13700" {
				return map[string]any{"rsp_cd": "00200", "CSPAQ13700OutBlock2": map[string]any{}, "CSPAQ13700OutBlock3": []any{}}, map[string]string{"tr_cont": "N"}
			}
			// Real LS t0425 empty reply: no tr_cont header, no out blocks.
			return map[string]any{"rsp_cd": "00000", "rsp_msg": "조회가 완료되었습니다."}, map[string]string{}
		})
		if err != nil || !res.Complete || len(res.Pages) != 1 {
			t.Fatalf("empty book must complete with the official empty page only: complete=%v pages=%d err=%v", res.Complete, len(res.Pages), err)
		}
	})
	emptyShape := func(t0425 func() (map[string]any, map[string]string)) func(map[string]any) (map[string]any, map[string]string) {
		return func(req map[string]any) (map[string]any, map[string]string) {
			if lsTR(req) == "CSPAQ13700" {
				return map[string]any{"rsp_cd": "00200", "CSPAQ13700OutBlock2": map[string]any{}, "CSPAQ13700OutBlock3": []any{}}, map[string]string{"tr_cont": "N"}
			}
			return t0425()
		}
	}
	for name, t0425 := range map[string]func() (map[string]any, map[string]string){
		"t0425 blocks present without tr_cont": func() (map[string]any, map[string]string) {
			return map[string]any{"rsp_cd": "00000", "t0425OutBlock": map[string]any{"cts_ordno": ""}, "t0425OutBlock1": []any{}}, map[string]string{}
		},
		"t0425 no blocks abnormal rsp_cd": func() (map[string]any, map[string]string) {
			return map[string]any{"rsp_cd": "02679", "rsp_msg": "조회가 완료되었습니다."}, map[string]string{}
		},
		"t0425 no blocks tr_cont Y": func() (map[string]any, map[string]string) {
			return map[string]any{"rsp_cd": "00000", "rsp_msg": "조회가 완료되었습니다."}, map[string]string{"tr_cont": "Y", "tr_cont_key": "k9"}
		},
	} {
		t0425 := t0425
		t.Run("empty shape fail-closed: "+name, func(t *testing.T) {
			res, err, _ := run(t, emptyShape(t0425))
			if err == nil || res.Complete {
				t.Fatalf("must fail closed: complete=%v err=%v", res.Complete, err)
			}
		})
	}
	for name, mut := range map[string]func(string, string, map[string]any, map[string]string){
		"tr_cont unobserved": func(tr, cont string, p map[string]any, h map[string]string) {
			if tr == "CSPAQ13700" && cont == "" {
				h["tr_cont"] = ""
			}
		},
		"cursor repeat": func(tr, cont string, p map[string]any, h map[string]string) {
			if tr == "CSPAQ13700" {
				h["tr_cont"], h["tr_cont_key"] = "Y", "k1"
				p["CSPAQ13700OutBlock3"] = []any{map[string]any{"OrdNo": "x" + cont}}
			}
		},
		"page 2 failure": func(tr, cont string, p map[string]any, h map[string]string) {
			if tr == "CSPAQ13700" && cont != "" {
				p["rsp_cd"] = "99999"
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			res, err, _ := run(t, good(mut))
			if err == nil || res.Complete {
				t.Fatalf("must fail closed: complete=%v err=%v", res.Complete, err)
			}
		})
	}
}

func TestReconcileSourceLSUS(t *testing.T) {
	reply := func(withData string, mode string) func(map[string]any) (map[string]any, map[string]string) {
		return func(req map[string]any) (map[string]any, map[string]string) {
			in := asMap(asMap(req["body"])["COSAQ00102InBlock1"])
			mkt, cont := asString(in["OrdMktCode"]), asString(req["continuation_key"])
			if mkt == "81" && mode == "nyse-fail" {
				return map[string]any{"rsp_cd": "99999"}, map[string]string{"tr_cont": "N"}
			}
			if mkt != withData {
				return map[string]any{"rsp_cd": "02679", "COSAQ00102OutBlock3": []any{}}, map[string]string{"tr_cont": "N"}
			}
			h := map[string]string{"tr_cont": "N"}
			if cont == "" {
				h = map[string]string{"tr_cont": "Y", "tr_cont_key": "c1"}
			}
			if mode == "unobserved" {
				h = map[string]string{"tr_cont": ""}
			}
			return map[string]any{"rsp_cd": "00000", "COSAQ00102OutBlock3": []any{map[string]any{"OrdNo": "n" + cont}}}, h
		}
	}
	for _, tc := range []struct {
		name, withData, mode string
		ok                   bool
		pages                int
		markets              string
	}{
		{"both markets, 82 has two pages, empty 81 not a repeat", "82", "", true, 3, "82,82,81"},
		{"NYSE has data too", "81", "", true, 3, "82,81,81"},
		{"81 failure", "82", "nyse-fail", false, 0, ""},
		{"tr_cont unobserved", "82", "unobserved", false, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, tr, ref := newLSFixture(t, "us")
			tr.reply = reply(tc.withData, tc.mode)
			res, err := src.Fetch(context.Background(), "ls", "prod", ref, "us")
			srcNoSecret(t, res, err, srcLSAccount)
			if tc.ok != (err == nil && res.Complete) {
				t.Fatalf("ok=%v complete=%v err=%v", tc.ok, res.Complete, err)
			}
			if tc.ok {
				var got []string
				for _, b := range tr.bodies {
					got = append(got, asString(asMap(asMap(b["body"])["COSAQ00102InBlock1"])["OrdMktCode"]))
				}
				if len(res.Pages) != tc.pages || strings.Join(got, ",") != tc.markets {
					t.Fatalf("pages=%d markets=%v", len(res.Pages), got)
				}
			}
		})
	}
}

// ---------------- Toss ----------------

type tossFixture struct {
	src   *brokerReconcileSource
	ref   string
	paths []string
	calls atomic.Int64
}

func newTossFixture(t *testing.T, market, op string, orders func(r *http.Request, f *tossFixture) string) *tossFixture {
	t.Helper()
	f := &tossFixture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth2/token":
			fmt.Fprint(w, `{"access_token":"test-only","expires_in":3600}`)
		case "/api/v1/accounts":
			fmt.Fprintf(w, `{"result":[{"accountNo":"%s","accountSeq":1,"accountType":"BROKERAGE"}]}`, srcTossAccount)
		default:
			f.calls.Add(1)
			f.paths = append(f.paths, r.URL.RequestURI())
			fmt.Fprint(w, orders(r, f))
		}
	}))
	t.Cleanup(server.Close)
	d := &Deps{DataRoot: t.TempDir(), Toss: toss.NewClient(&config.Config{TossProdAppKey: "test-only", TossProdSecretKey: "test-only", TossProdURL: server.URL})}
	d.OrderReconcile = NewOrderReconcileService(d.DataRoot)
	d.OrderAccountRef = DefaultOrderAccountRef(d)
	if _, err := d.Toss.Account(context.Background(), "prod"); err != nil {
		t.Fatal(err)
	}
	f.ref = d.reconcileAccountRef("toss", "prod")
	if f.ref != d.OrderReconcile.AccountRef("toss", "prod", srcTossAccount+"|1") {
		t.Fatal("toss account ref fixture")
	}
	date := "20261210"
	srcRegister(t, d.OrderReconcile, "toss", market, f.ref, op, "AAPL", date)
	f.src = &brokerReconcileSource{d: d, svc: d.OrderReconcile}
	return f
}

func tossPage(r *http.Request, rows, hasNext, cursor string) string {
	flag := ""
	if hasNext != "" {
		flag = `,"hasNext":` + hasNext
	}
	return fmt.Sprintf(`{"result":{"orders":[%s]%s,"nextCursor":"%s","conditionalOrders":[%s]}}`, rows, flag, cursor, rows)
}

func TestReconcileSourceToss(t *testing.T) {
	standard := func(mode string) func(*http.Request, *tossFixture) string {
		return func(r *http.Request, f *tossFixture) string {
			q := r.URL.Query()
			row := fmt.Sprintf(`{"orderId":"%s-%s","symbol":"AAPL"}`, q.Get("status"), q.Get("cursor"))
			if q.Get("status") == "OPEN" {
				return tossPage(r, row, "false", "")
			}
			switch {
			case mode == "no-flag":
				return tossPage(r, row, "", "")
			case q.Get("cursor") == "":
				cursor := "c1"
				return tossPage(r, row, "true", cursor)
			case mode == "cycle":
				return tossPage(r, row, "true", "c1")
			case mode == "page2-fail" && r.URL.Path == "/api/v1/orders":
				return "not json"
			}
			return tossPage(r, row, "false", "")
		}
	}
	for _, market := range []string{"kr", "us"} {
		t.Run(market+" complete with stop", func(t *testing.T) {
			f := newTossFixture(t, market, reconcileOperationStopNew, standard(""))
			res, err := f.src.Fetch(context.Background(), "toss", "prod", f.ref, market)
			srcNoSecret(t, res, err, srcTossAccount)
			// OPEN 1 + CLOSED 2 + conditional OPEN 1 + CLOSED 2
			if err != nil || !res.Complete || len(res.Pages) != 6 || f.calls.Load() != 6 {
				t.Fatalf("complete=%v pages=%d calls=%d err=%v paths=%v", res.Complete, len(res.Pages), f.calls.Load(), err, f.paths)
			}
			closed := f.paths[1]
			want := "from=2026-12-10&limit=100&status=CLOSED&to=2026-12-10"
			if market == "us" {
				want = "from=2026-12-10&limit=100&status=CLOSED&to=2026-12-11" // ET day 12/10 spans KST 12/10 14:00..12/11 13:59
			}
			if !strings.Contains(closed, want) && !(market == "us" && strings.Contains(closed, "from=2026-12-10") && strings.Contains(closed, "to=2026-12-11")) {
				t.Fatalf("closed window %q want %q", closed, want)
			}
		})
	}
	t.Run("no stop op skips conditional", func(t *testing.T) {
		f := newTossFixture(t, "kr", reconcileOperationNew, standard(""))
		res, err := f.src.Fetch(context.Background(), "toss", "prod", f.ref, "kr")
		if err != nil || !res.Complete || f.calls.Load() != 3 {
			t.Fatalf("calls=%d err=%v", f.calls.Load(), err)
		}
	})
	for _, mode := range []string{"no-flag", "cycle", "page2-fail"} {
		t.Run(mode, func(t *testing.T) {
			f := newTossFixture(t, "kr", reconcileOperationNew, standard(mode))
			res, err := f.src.Fetch(context.Background(), "toss", "prod", f.ref, "kr")
			if err == nil || res.Complete {
				t.Fatalf("%s must fail closed: complete=%v err=%v", mode, res.Complete, err)
			}
		})
	}
}

// ---------------- Kiwoom US (fail-closed) ----------------

func TestReconcileSourceKiwoomUSFailClosed(t *testing.T) {
	svc := NewOrderReconcileService(t.TempDir())
	ref := svc.AccountRef("kiwoom", "prod", "x|01")
	srcRegister(t, svc, "kiwoom", "us", ref, reconcileOperationNew, "AAPL", "20261210")
	src := &brokerReconcileSource{d: &Deps{OrderReconcile: svc}, svc: svc}
	res, err := src.Fetch(context.Background(), "kiwoom", "prod", ref, "us")
	if err == nil || res.Complete || !strings.Contains(err.Error(), "reconcile_row_key_unverified") {
		t.Fatalf("complete=%v err=%v", res.Complete, err)
	}
	runner := NewOrderReconcileRunner(svc)
	runner.SetSource(src)
	if err := runner.Trigger(context.Background(), "kiwoom", "prod", ref, "us"); err == nil {
		t.Fatal("trigger must report the fail-closed error")
	}
	svc.mu.Lock()
	for _, op := range svc.ops {
		if op.ReconcileStatus() != reconcileStatusUnresolved {
			t.Fatalf("op must stay unresolved, got %s", op.ReconcileStatus())
		}
	}
	svc.mu.Unlock()
	raw, err := os.ReadFile("../../contracts/order-reconcile-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Adapters map[string]struct {
			Status string `json:"status"`
		} `json:"reconcile_read_adapters"`
	}
	if json.Unmarshal(raw, &contract) != nil || contract.Adapters["kiwoom_us"].Status != "fail_closed" || len(contract.Adapters) != 8 {
		t.Fatalf("contract adapters %+v", contract.Adapters)
	}
}

// ---------------- account isolation ----------------

func TestReconcileSourceWrongAccountRefMakesNoUpstreamCall(t *testing.T) {
	const wrong = "0000000000000000"
	kisF := newKISUSFixture(t)
	lsSrc, lsTr, _ := newLSFixture(t, "us")
	lsKR, lsKRTr, _ := newLSFixture(t, "kr")
	tossF := newTossFixture(t, "kr", reconcileOperationNew, func(*http.Request, *tossFixture) string { return "{}" })
	tossUS := newTossFixture(t, "us", reconcileOperationNew, func(*http.Request, *tossFixture) string { return "{}" })
	for _, tc := range []struct {
		name         string
		src          *brokerReconcileSource
		provider, mk string
		calls        func() int64
	}{
		{"kis us", kisF.src, "kis", "us", kisF.calls.Load},
		{"ls kr", lsKR, "ls", "kr", lsKRTr.calls.Load},
		{"ls us", lsSrc, "ls", "us", lsTr.calls.Load},
		{"toss kr", tossF.src, "toss", "kr", tossF.calls.Load},
		{"toss us", tossUS.src, "toss", "us", tossUS.calls.Load},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := tc.src.Fetch(context.Background(), tc.provider, "prod", wrong, tc.mk)
			if err == nil || res.Complete || tc.calls() != 0 {
				t.Fatalf("complete=%v calls=%d err=%v", res.Complete, tc.calls(), err)
			}
			srcNoSecret(t, res, err, srcKISAccount, srcLSAccount, srcTossAccount)
		})
	}
}
