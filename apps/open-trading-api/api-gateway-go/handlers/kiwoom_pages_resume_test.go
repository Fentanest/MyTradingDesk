package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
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
	raw, err := kiwoomDomesticPages(context.Background(), client, "prod", "kt00018", kiwoomBalanceBody, "acnt_evlt_remn_indv_tot")
	closeAll()
	if err != nil || raw["tot_evlt_amt"] != "100" || len(raw["acnt_evlt_remn_indv_tot"].([]any)) != 2 {
		t.Fatalf("restart did not give a consistent result: %v %v", err, raw)
	}
	client, _, _, closeAll = pagedKiwoomServer(t, 2, func(page, walk int) string { return strconv.Itoa(100 + page*walk) }, nil)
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
