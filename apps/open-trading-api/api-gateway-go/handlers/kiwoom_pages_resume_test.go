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

// Domestic account TRs are 1 request/second, so a multi-page balance cannot finish
// inside one short refresh budget. Received pages must be kept and resumed, a short
// walk must never be returned as complete, and no page may be fetched twice.
func TestKiwoomBalancePagesResumeAcrossShortBudgets(t *testing.T) {
	const total = 5
	var mu sync.Mutex
	fetched := map[int]int{}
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
		mu.Unlock()
		if page < total {
			w.Header().Set("cont-yn", "Y")
			w.Header().Set("next-key", strconv.Itoa(page+1))
		}
		fmt.Fprintf(w, `{"return_code":0,"acnt_evlt_remn_indv_tot":[{"stk_cd":"A%06d"}]}`, page)
	}))
	defer server.Close()
	client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	body := map[string]any{"qry_tp": "2", "dmst_stex_tp": "KRX"}
	sawInProgress := false
	for attempt := 0; attempt < 10; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2300*time.Millisecond)
		raw, err := kiwoomDomesticPages(ctx, client, "prod", "kt00018", body, "acnt_evlt_remn_indv_tot")
		cancel()
		if err == nil {
			rows, _ := raw["acnt_evlt_remn_indv_tot"].([]any)
			if len(rows) != total || !sawInProgress {
				t.Fatalf("rows=%d sawInProgress=%v", len(rows), sawInProgress)
			}
			for page, n := range fetched {
				if n != 1 {
					t.Fatalf("page %d fetched %d times", page, n)
				}
			}
			return
		}
		var progress *kiwoomPagesInProgress
		if !errors.As(err, &progress) || progress.Received == 0 || progress.Received >= total {
			t.Fatalf("expected in-progress error, got %v", err)
		}
		sawInProgress = true
	}
	t.Fatal("balance never completed")
}
