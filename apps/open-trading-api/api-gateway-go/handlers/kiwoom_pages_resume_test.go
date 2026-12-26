package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

func resetKiwoomPageJobs() {
	kiwoomPageJobs.Lock()
	kiwoomPageJobs.walks = map[string]*kiwoomPageJob{}
	kiwoomPageJobs.Unlock()
}

// pagedKiwoomServer serves `total` pages of kt00018. summary(page, walk) gives the
// page's total; fail(page, walk) makes that page fail. walk counts page-1 requests.
func pagedKiwoomServer(t *testing.T, total int, summary func(page, walk int) string, fail func(page, walk int) bool) (*kiwoom.Client, map[int]int, *sync.Mutex, func()) {
	var mu sync.Mutex
	fetched := map[int]int{}
	walk := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":3600}`)
			return
		}
		page := 1
		if key := r.Header.Get("next-key"); key != "" {
			page, _ = strconv.Atoi(key)
		}
		mu.Lock()
		fetched[page]++
		if page == 1 {
			walk++
		}
		current := walk
		mu.Unlock()
		if fail != nil && fail(page, current) {
			fmt.Fprint(w, `{"return_code":999,"return_msg":"fixture failure"}`)
			return
		}
		if page < total {
			w.Header().Set("cont-yn", "Y")
			w.Header().Set("next-key", strconv.Itoa(page+1))
		}
		fmt.Fprintf(w, `{"return_code":0,"tot_evlt_amt":%q,"acnt_evlt_remn_indv_tot":[{"stk_cd":"A%06d"}]}`, summary(page, current), page)
	}))
	resetKiwoomPageJobs()
	client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	return client, fetched, &mu, func() { server.Close(); resetKiwoomPageJobs() }
}

var kiwoomBalanceBody = map[string]any{"qry_tp": "2", "dmst_stex_tp": "KRX"}

// G1/G2: the walk is one uninterrupted job. A request whose budget ends first gets
// "진행 중 n쪽" and nothing partial; the walk keeps running and the next request
// receives the finished single-run result without re-reading any page.
func TestKiwoomBalanceJobOutlivesShortBudgetAndNeverReturnsPartial(t *testing.T) {
	const total = 5
	client, fetched, mu, closeAll := pagedKiwoomServer(t, total, func(int, int) string { return "100" }, nil)
	defer closeAll()
	ctx, cancel := context.WithTimeout(context.Background(), 2300*time.Millisecond)
	raw, err := kiwoomDomesticPages(ctx, client, "prod", "kt00018", kiwoomBalanceBody, "acnt_evlt_remn_indv_tot")
	cancel()
	var progress *kiwoomPagesInProgress
	if raw != nil || !errors.As(err, &progress) || progress.Received == 0 || progress.Received >= total {
		t.Fatalf("want nil result + in-progress, got raw=%v err=%v", raw != nil, err)
	}
	if text, ok := kiwoomProgressMessage(err); !ok || text == "" {
		t.Fatal("progress message missing")
	}
	raw, err = kiwoomDomesticPages(context.Background(), client, "prod", "kt00018", kiwoomBalanceBody, "acnt_evlt_remn_indv_tot")
	if err != nil || len(raw["acnt_evlt_remn_indv_tot"].([]any)) != total {
		t.Fatalf("joined job did not finish: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for page, n := range fetched {
		if n != 1 {
			t.Fatalf("page %d fetched %d times", page, n)
		}
	}
}

// G1: pages of different runs are never joined. A failed run drops everything it
// received; the next run starts at page 1.
func TestKiwoomBalanceFailedWalkIsDroppedNotResumed(t *testing.T) {
	client, fetched, mu, closeAll := pagedKiwoomServer(t, 3, func(int, int) string { return "100" },
		func(page, walk int) bool { return page == 3 && walk == 1 })
	defer closeAll()
	client.SetAccountInterval(10 * time.Millisecond) // pages are unchanged; only notice-68 spacing is shortened
	if raw, err := kiwoomDomesticPages(context.Background(), client, "prod", "kt00018", kiwoomBalanceBody, "acnt_evlt_remn_indv_tot"); err == nil || raw != nil {
		t.Fatalf("failed walk must surface the failure with no partial: %v", err)
	}
	raw, err := kiwoomDomesticPages(context.Background(), client, "prod", "kt00018", kiwoomBalanceBody, "acnt_evlt_remn_indv_tot")
	mu.Lock()
	defer mu.Unlock()
	if err != nil || len(raw["acnt_evlt_remn_indv_tot"].([]any)) != 3 || fetched[1] != 2 {
		t.Fatalf("second run must restart at page 1: err=%v fetched=%v", err, fetched)
	}
}

// G1 consistency: totals that differ between pages mean the account changed during
// the walk; the walk restarts, and a result mixing moments is never published.
func TestKiwoomBalanceChangedTotalsRestartThenFail(t *testing.T) {
	client, _, _, closeAll := pagedKiwoomServer(t, 2, func(page, walk int) string {
		if walk == 1 && page == 2 {
			return "200" // changed between pages of the first walk only
		}
		return "100"
	}, nil)
	client.SetAccountInterval(10 * time.Millisecond) // restart consistency is unchanged; only notice-68 spacing is shortened
	raw, err := kiwoomDomesticPages(context.Background(), client, "prod", "kt00018", kiwoomBalanceBody, "acnt_evlt_remn_indv_tot")
	closeAll()
	if err != nil || raw["tot_evlt_amt"] != "100" || len(raw["acnt_evlt_remn_indv_tot"].([]any)) != 2 {
		t.Fatalf("restart did not give a consistent result: %v %v", err, raw)
	}
	client, _, _, closeAll = pagedKiwoomServer(t, 2, func(page, walk int) string { return strconv.Itoa(100 + page*walk) }, nil)
	client.SetAccountInterval(10 * time.Millisecond)
	defer closeAll()
	if raw, err := kiwoomDomesticPages(context.Background(), client, "prod", "kt00018", kiwoomBalanceBody, "acnt_evlt_remn_indv_tot"); err == nil || raw != nil {
		t.Fatalf("permanently inconsistent walk was published: %v", err)
	}
}

// R2-G2T: a result that finished after its requester gave up keeps the time the broker
// responses were actually received; delivery later is not an observation.
func TestKiwoomSharedPagesDeliverOriginalObservationTime(t *testing.T) {
	client, _, _, closeAll := pagedKiwoomServer(t, 3, func(int, int) string { return "100" }, nil)
	defer closeAll()
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	_, _, err := kiwoomSharedPagesObserved(ctx, nil, client, "prod", "kt00018", kiwoomBalanceBody, "acnt_evlt_remn_indv_tot", 20, time.Minute)
	cancel()
	var progress *kiwoomPagesInProgress
	if !errors.As(err, &progress) {
		t.Fatalf("want in-progress, got %v", err)
	}
	time.Sleep(2500 * time.Millisecond) // job finishes; nobody is waiting
	_, observed, err := kiwoomSharedPagesObserved(context.Background(), nil, client, "prod", "kt00018", kiwoomBalanceBody, "acnt_evlt_remn_indv_tot", 20, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if observed.Before(started) || time.Since(observed) < 800*time.Millisecond {
		t.Fatalf("delivery time reported as observation: observed %v ago", time.Since(observed))
	}
}

// The page endpoint keeps its real refresh coordinator and Kiwoom source. A
// test controls parent expiry to exercise the same context path as its 25s cap.
func TestPortfolioPageKiwoomResumesAfterRequestEnds(t *testing.T) {
	const total = 3
	const rowsKey = "acnt_evlt_remn_indv_tot"
	for _, mode := range []string{"deadline", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			// Each mode owns its server, client, coordinator, and data root;
			// the shared job registry is keyed by the client pointer.
			t.Parallel()
			var mu sync.Mutex
			var fetched []int
			secondPage := make(chan struct{}, 1)
			releasePage := make(chan struct{})
			var release sync.Once
			unblock := func() { release.Do(func() { close(releasePage) }) }
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/oauth2/token":
					fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":3600}`)
				case r.URL.Path == "/api/dostk/acnt" && r.Header.Get("api-id") == "kt00018":
					page := 1
					if key := r.Header.Get("next-key"); key != "" {
						page, _ = strconv.Atoi(key)
					}
					mu.Lock()
					fetched = append(fetched, page)
					mu.Unlock()
					if page == 2 {
						select {
						case secondPage <- struct{}{}:
						default:
						}
						select {
						case <-releasePage:
						case <-r.Context().Done():
							return
						}
					}
					if page < total {
						w.Header().Set("cont-yn", "Y")
						w.Header().Set("next-key", strconv.Itoa(page+1))
					}
					fmt.Fprintf(w, `{"return_code":0,"tot_evlt_amt":"300","%s":[{"stk_cd":"A%06d","rmnd_qty":"1","evlt_amt":"100","cur_prc":"100","pur_pric":"90"}]}`, rowsKey, page)
				case r.URL.Path == "/api/dostk/acnt" && r.Header.Get("api-id") == "kt00001":
					fmt.Fprint(w, `{"return_code":0,"d2_entra":"70"}`)
				case r.URL.Path == "/api/us/acnt" && r.Header.Get("api-id") == "ust21070":
					fmt.Fprint(w, `{"return_code":0,"result_list":[]}`)
				case r.URL.Path == "/api/us/acnt" && r.Header.Get("api-id") == "ust21160":
					fmt.Fprint(w, `{"return_code":0,"d0_usd_fx_entr":"0"}`)
				default:
					t.Errorf("unexpected mock call %s %s", r.URL.Path, r.Header.Get("api-id"))
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			defer unblock()

			cfg := &config.Config{
				KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL,
				KiwoomProdAccount: "00000000",
			}
			root := t.TempDir()
			deps := &Deps{DataRoot: root, Kiwoom: kiwoom.NewClient(cfg), Auth: auth.NewManager(cfg)}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := deps.Kiwoom.Reconnect(ctx, "prod"); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			overview := portfoliomodel.NewOverviewStore(root)
			service := portfoliomodel.NewService(newGatewayPortfolioSources(deps), []byte("0123456789abcdef0123456789abcdef"), nil)
			deps.PortfolioSnapshots = portfoliomodel.NewStore(root)
			deps.PortfolioRefresh = portfoliomodel.NewRefreshCoordinator(service, overview, func() time.Time { return now })

			request := func(parent context.Context) portfolioPageDTO {
				t.Helper()
				app := fiber.New()
				app.Use(func(c *fiber.Ctx) error {
					c.SetUserContext(parent)
					return c.Next()
				})
				RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
				res, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/overview", nil), testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				var body struct {
					Data portfolioPageDTO `json:"data"`
				}
				if err := json.NewDecoder(res.Body).Decode(&body); err != nil || res.StatusCode != http.StatusOK {
					t.Fatalf("portfolio page status=%d decode=%v", res.StatusCode, err)
				}
				return body.Data
			}

			var firstCtx context.Context
			var endFirst func()
			if mode == "deadline" {
				deadline := testkit.NewManualDeadline(ctx)
				firstCtx, endFirst = deadline, deadline.Expire
			} else {
				firstCtx, endFirst = context.WithCancel(ctx)
				defer endFirst()
			}
			go func() {
				select {
				case <-secondPage:
					endFirst()
				case <-ctx.Done():
				}
			}()
			first := request(firstCtx)
			wantCause := context.Canceled
			if mode == "deadline" {
				wantCause = context.DeadlineExceeded
			}
			if firstCtx.Err() != wantCause {
				t.Fatalf("first request ended with %v, want %v", firstCtx.Err(), wantCause)
			}
			wantProgress := portfolioPageBrokerError{Broker: "kiwoom", ErrorClass: "in_progress", Detail: "broker portfolio read in progress: 1 pages received"}
			if len(first.BrokerErrors) != 1 || first.BrokerErrors[0] != wantProgress || len(first.Holdings) != 0 || len(first.Valuations) != 0 {
				t.Fatalf("first page must show progress without a partial account: errors=%+v holdings=%+v valuations=%+v", first.BrokerErrors, first.Holdings, first.Valuations)
			}

			key := kiwoomPageJobKey(deps.Kiwoom, "prod", "kt00018", rowsKey, kiwoomBalanceBody)
			kiwoomPageJobs.Lock()
			job := kiwoomPageJobs.walks[key]
			kiwoomPageJobs.Unlock()
			if job == nil {
				t.Fatal("background walk lost when the request ended")
			}
			unblock()
			select {
			case <-job.done:
				if job.err != nil || job.pages.Load() != total {
					t.Fatalf("background walk completed with %d pages: %v", job.pages.Load(), job.err)
				}
			case <-ctx.Done():
				t.Fatal("background walk did not finish without a waiting request")
			}

			// The refresh cache remains in cooldown while the walk completes.
			duringCooldown := request(ctx)
			if len(duringCooldown.BrokerErrors) != 1 || duringCooldown.BrokerErrors[0] != wantProgress || len(duringCooldown.Holdings) != 0 {
				t.Fatalf("cooldown did not retain the pending response: %+v", duringCooldown)
			}
			now = now.Add(portfoliomodel.FastBalanceCooldown + time.Second)
			finished := request(ctx)
			if len(finished.BrokerErrors) != 0 || len(finished.Valuations) != 1 || finished.Valuations[0].HoldingCount != total ||
				len(finished.Valuations[0].InProgress) != 0 || len(finished.Holdings) != total {
				t.Fatalf("next refresh did not deliver the completed account: %+v", finished)
			}
			for i, holding := range finished.Holdings {
				if want := fmt.Sprintf("%06d", i+1); holding.Symbol != want || holding.Quantity == nil || *holding.Quantity != 1 {
					t.Fatalf("holding %d = %+v, want symbol %s with quantity 1", i, holding, want)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if !reflect.DeepEqual(fetched, []int{1, 2, 3}) {
				t.Fatalf("physical requests = %v, want each page exactly once in order", fetched)
			}
		})
	}
}
