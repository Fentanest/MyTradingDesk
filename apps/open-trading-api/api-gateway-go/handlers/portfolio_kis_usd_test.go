package handlers

// TWR-T2: KIS USD cash/holdings are confirmed only by explicit broker values. Fixture
// shapes follow the 2026-10-19 workbook and a masked live read (CTRP6504R
// output2 [], TTTC2101R USD rows for 미국/영국/홍콩 with frcr_dncl_amt1 "0.000000").
import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

const kisMarginUSDZero = `{"rt_cd":"0","msg_cd":"KIOK0510","output":[` +
	`{"natn_name":"미국","crcy_cd":"USD","frcr_dncl_amt1":"0.000000","ustl_buy_amt":"0.00","ustl_sll_amt":"0.00","frcr_rcvb_amt":"0.00"},` +
	`{"natn_name":"영국","crcy_cd":"USD","frcr_dncl_amt1":"0.000000","ustl_buy_amt":"0.00","ustl_sll_amt":"0.00","frcr_rcvb_amt":"0.00"},` +
	`{"natn_name":"홍콩","crcy_cd":"HKD","frcr_dncl_amt1":"0.000000"},` +
	`{"natn_name":"","crcy_cd":"","frcr_dncl_amt1":"0.000000"}]}`

type kisFixturePage struct{ body, trCont string }

type kisUSDCase struct {
	name                                         string
	domestic, overseas, present, margin          string
	domesticTRCont, overseasTRCont, marginTRCont string
	domesticMore, overseasMore                   []kisFixturePage // pages reached with cursor "P<n>"
	wantStatus, wantUSDCash, wantBasis           string
	wantUSDHoldings, wantKRWHoldings             string
	wantKRRows, wantUSRows                       int
	wantMarginCalls                              int32
	wantWarning                                  string
	wantGate                                     string // TWR-T2-LIVE exact logged gate; "" means no line
	marginStatus                                 int    // non-zero: TTTC2101R HTTP status
}

func kisDomesticPage(next, code string) string {
	return `{"rt_cd":"0","ctx_area_fk100":"F^01","ctx_area_nk100":"` + next + `","output1":[{"pdno":"` + code +
		`","prdt_name":"x","hldg_qty":"1","pchs_avg_pric":"100","prpr":"110","evlu_amt":"110"}],"output2":[{"dnca_tot_amt":"1000","prvs_rcdl_excc_amt":"1000","tot_loan_amt":"0"}]}`
}

func kisOverseasPage(next, symbol string) string {
	return `{"rt_cd":"0","ctx_area_fk200":"F^01","ctx_area_nk200":"` + next + `","output1":[{"ovrs_pdno":"` + symbol +
		`","ovrs_cblc_qty":"1","pchs_avg_pric":"10","now_pric2":"11","ovrs_stck_evlu_amt":"11","tr_crcy_cd":"USD","ovrs_excg_cd":"NASD"}],"output2":{"frcr_pchs_amt1":"10","tot_evlu_pfls_amt":"1"}}`
}

func TestPortfolioKISUSDCashExplicitOnly(t *testing.T) {
	var current kisUSDCase
	var marginCalls atomic.Int32
	serve := func(w http.ResponseWriter, r *http.Request, cursor string, first kisFixturePage, more []kisFixturePage) {
		page := first
		if next := strings.TrimSpace(r.URL.Query().Get(cursor)); next != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(next, "P"))
			if err != nil || n < 1 || n > len(more) || r.Header.Get("tr_cont") != "N" {
				t.Errorf("bad continuation %s=%q tr_cont=%q", cursor, next, r.Header.Get("tr_cont"))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			page = more[n-1]
		}
		if page.trCont != "" {
			w.Header().Set("tr_cont", page.trCont)
		}
		_, _ = w.Write([]byte(page.body))
	}
	expires := time.Now().In(time.FixedZone("KST", 9*3600)).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path + " " + r.Header.Get("tr_id") {
		case "/oauth2/tokenP ":
			_, _ = w.Write([]byte(`{"access_token":"FIXTURE","access_token_token_expired":"` + expires + `"}`))
		case "/uapi/domestic-stock/v1/trading/inquire-balance TTTC8434R":
			serve(w, r, "CTX_AREA_NK100", kisFixturePage{current.domestic, current.domesticTRCont}, current.domesticMore)
		case "/uapi/overseas-stock/v1/trading/inquire-balance TTTS3012R":
			serve(w, r, "CTX_AREA_NK200", kisFixturePage{current.overseas, current.overseasTRCont}, current.overseasMore)
		case "/uapi/overseas-stock/v1/trading/inquire-present-balance CTRP6504R":
			_, _ = w.Write([]byte(current.present))
		case "/uapi/overseas-stock/v1/trading/foreign-margin TTTC2101R":
			marginCalls.Add(1)
			if current.marginTRCont == "<blank>" {
				w.Header()["Tr_cont"] = []string{""} // present but blank, as observed live
			} else if current.marginTRCont != "" {
				w.Header().Set("tr_cont", current.marginTRCont)
			}
			if current.marginStatus != 0 {
				w.WriteHeader(current.marginStatus)
			}
			_, _ = w.Write([]byte(current.margin))
		default:
			t.Errorf("unexpected request %s tr_id=%s", r.URL.Path, r.Header.Get("tr_id"))
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL, MyAcctStock: "12345678", MyProd: "01"})
	source := gatewayPortfolioSource{provider: "kis", deps: &Deps{Auth: manager, KIS: kis.NewClient(manager), DataRoot: t.TempDir()}}

	base := kisUSDCase{
		domestic:       `{"rt_cd":"0","output1":[],"output2":[{"dnca_tot_amt":"1000","prvs_rcdl_excc_amt":"1000","tot_loan_amt":"0"}]}`,
		overseas:       `{"rt_cd":"0","msg_cd":"KIOK0560","output1":[],"output2":{"frcr_pchs_amt1":"0.00","tot_evlu_pfls_amt":"0.00"}}`,
		present:        `{"rt_cd":"0","output1":[],"output2":[],"output3":{"tot_dncl_amt":"0"}}`,
		margin:         kisMarginUSDZero,
		domesticTRCont: "D", overseasTRCont: "E", marginTRCont: "D",
		wantStatus: "complete", wantUSDCash: "complete", wantBasis: "kis_frcr_dncl_amt1", wantUSDHoldings: "complete", wantKRWHoldings: "complete", wantMarginCalls: 1,
	}
	cashPartial := func(c kisUSDCase, gate string) kisUSDCase {
		c.wantStatus, c.wantUSDCash, c.wantBasis, c.wantGate = "partial", "unavailable", "kis_frcr_dncl_amt_2", gate
		return c
	}
	presentPartial := func(c kisUSDCase, gate string) kisUSDCase {
		c = cashPartial(c, gate)
		c.wantMarginCalls = 0
		return c
	}
	holdingsPartial := func(c kisUSDCase) kisUSDCase {
		c.wantStatus, c.wantUSDHoldings = "partial", "partial"
		return c
	}
	var cases []kisUSDCase
	add := func(name string, edit func(*kisUSDCase)) {
		c := base
		c.name = name
		edit(&c)
		cases = append(cases, c)
	}
	add("explicit USD zero confirms cash", func(c *kisUSDCase) {})
	// Error bodies are never evidence, even if they carry a USD row.
	add("service-not-applied error stays partial", func(c *kisUSDCase) {
		c.margin = `{"rt_cd":"1","msg_cd":"OPSQ0002","msg1":"해외주식 서비스 미신청","output":[{"crcy_cd":"USD","frcr_dncl_amt1":"0","ustl_buy_amt":"0","ustl_sll_amt":"0","frcr_rcvb_amt":"0"}]}`
		*c = cashPartial(*c, "margin_call_rt_cd:1:OPSQ0002")
	})
	add("no USD row stays partial", func(c *kisUSDCase) {
		c.margin = `{"rt_cd":"0","output":[{"crcy_cd":"HKD","frcr_dncl_amt1":"0"},{"crcy_cd":"","frcr_dncl_amt1":"0"}]}`
		*c = cashPartial(*c, "usd_row_missing")
	})
	add("margin pending continuation stays partial", func(c *kisUSDCase) { c.marginTRCont = "M"; *c = cashPartial(*c, `tr_cont="M"`) })
	add("margin unobserved continuation stays partial", func(c *kisUSDCase) { c.marginTRCont = ""; *c = cashPartial(*c, "tr_cont=absent") })
	add("margin blank tr_cont confirms cash", func(c *kisUSDCase) { c.marginTRCont = "<blank>" })
	add("margin unknown tr_cont stays partial", func(c *kisUSDCase) { c.marginTRCont = "X"; *c = cashPartial(*c, `tr_cont="X"`) })
	add("margin HTTP error stays partial", func(c *kisUSDCase) {
		c.margin, c.marginStatus = `{"rt_cd":"1","msg_cd":"EGW00500"}`, http.StatusInternalServerError
		*c = cashPartial(*c, "margin_call_http:500")
	})
	// msg_cd's type never changes the class; a non-string rt_cd is a schema
	// error, as kis.validateKISBusinessResponse rules.
	add("margin numeric msg_cd stays rt_cd error", func(c *kisUSDCase) {
		c.margin = `{"rt_cd":"1","msg_cd":123}`
		*c = cashPartial(*c, "margin_call_rt_cd:1:invalid")
	})
	add("margin numeric rt_cd is a schema error", func(c *kisUSDCase) {
		c.margin = `{"rt_cd":1,"msg_cd":"OPSQ0002"}`
		*c = cashPartial(*c, "margin_call_schema")
	})
	add("margin null deposit stays partial", func(c *kisUSDCase) {
		c.margin = `{"rt_cd":"0","output":[{"crcy_cd":"USD","frcr_dncl_amt1":null,"ustl_buy_amt":"0","ustl_sll_amt":"0","frcr_rcvb_amt":"0"}]}`
		*c = cashPartial(*c, "number_null:frcr_dncl_amt1")
	})
	add("margin schema error stays partial", func(c *kisUSDCase) {
		c.margin = `{"output":[]}`
		*c = cashPartial(*c, "margin_call_schema")
	})
	add("margin output object stays partial", func(c *kisUSDCase) {
		c.margin = `{"rt_cd":"0","output":{}}`
		*c = cashPartial(*c, "output_shape:output")
	})
	add("margin blank deposit stays partial", func(c *kisUSDCase) {
		c.margin = `{"rt_cd":"0","output":[{"crcy_cd":"USD","frcr_dncl_amt1":"","ustl_buy_amt":"0","ustl_sll_amt":"0","frcr_rcvb_amt":"0"}]}`
		*c = cashPartial(*c, "number_blank:frcr_dncl_amt1")
	})
	add("margin USD rows disagree stays partial", func(c *kisUSDCase) {
		c.margin = `{"rt_cd":"0","output":[` +
			`{"crcy_cd":"USD","frcr_dncl_amt1":"0","ustl_buy_amt":"0","ustl_sll_amt":"0","frcr_rcvb_amt":"0"},` +
			`{"crcy_cd":"USD","frcr_dncl_amt1":"7","ustl_buy_amt":"0","ustl_sll_amt":"0","frcr_rcvb_amt":"0"}]}`
		*c = cashPartial(*c, "usd_rows_disagree")
	})
	add("present call error stays partial", func(c *kisUSDCase) {
		c.present = `{"rt_cd":"1","msg_cd":"x","msg1":"x"}`
		*c = presentPartial(*c, "present_call_rt_cd:1:x")
	})
	add("present output2 object stays partial", func(c *kisUSDCase) {
		c.present = `{"rt_cd":"0","output2":{}}`
		*c = presentPartial(*c, "present_output_shape:output2")
	})
	add("present blank USD amount stays partial", func(c *kisUSDCase) {
		c.present = `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":""}]}`
		*c = presentPartial(*c, "present_number_blank:frcr_dncl_amt_2")
	})
	add("present USD rows disagree stays partial", func(c *kisUSDCase) {
		c.present = `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"5"},{"crcy_cd":"USD","frcr_dncl_amt_2":"6"}]}`
		*c = presentPartial(*c, "present_usd_rows_disagree")
	})
	add("domestic cash missing stays partial", func(c *kisUSDCase) {
		c.domestic = `{"rt_cd":"0","output1":[],"output2":[{"tot_loan_amt":"0"}]}`
		c.wantStatus = "partial"
	})
	add("domestic loan stays partial", func(c *kisUSDCase) {
		c.domestic = `{"rt_cd":"0","output1":[],"output2":[{"dnca_tot_amt":"1000","prvs_rcdl_excc_amt":"1000","tot_loan_amt":"1"}]}`
		c.wantStatus = "partial"
	})
	// USD cash zero says nothing about USD holdings.
	add("holdings unconfirmed stays partial", func(c *kisUSDCase) {
		c.overseas = `{"rt_cd":"1","msg_cd":"OPSQ0002","msg1":"x"}`
		c.wantStatus, c.wantUSDHoldings = "partial", "unavailable"
	})
	add("holdings pending continuation stays partial", func(c *kisUSDCase) { c.overseasTRCont = "M"; *c = holdingsPartial(*c) })
	add("holdings unobserved continuation stays partial", func(c *kisUSDCase) { c.overseasTRCont = ""; *c = holdingsPartial(*c) })
	add("empty holdings without explicit summary stays partial", func(c *kisUSDCase) {
		c.overseas = `{"rt_cd":"0","output1":[],"output2":{}}`
		*c = holdingsPartial(*c)
	})
	add("unsettled sale beside zero deposit stays partial", func(c *kisUSDCase) {
		c.margin = `{"rt_cd":"0","output":[{"crcy_cd":"USD","frcr_dncl_amt1":"0","ustl_buy_amt":"0","ustl_sll_amt":"5.00","frcr_rcvb_amt":"0"}]}`
		*c = cashPartial(*c, "pending_nonzero:ustl_sll_amt")
	})
	add("repeated nonzero USD rows stay partial", func(c *kisUSDCase) {
		c.margin = `{"rt_cd":"0","output":[` +
			`{"crcy_cd":"USD","frcr_dncl_amt1":"7.00","ustl_buy_amt":"0","ustl_sll_amt":"0","frcr_rcvb_amt":"0"},` +
			`{"crcy_cd":"USD","frcr_dncl_amt1":"7.00","ustl_buy_amt":"0","ustl_sll_amt":"0","frcr_rcvb_amt":"0"}]}`
		*c = cashPartial(*c, "usd_rows_duplicate_nonzero")
	})
	add("existing USD row needs no extra call", func(c *kisUSDCase) {
		c.present = `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"5"}]}`
		c.wantBasis, c.wantMarginCalls = "kis_frcr_dncl_amt_2", 0
	})
	add("domestic two pages are followed to the end", func(c *kisUSDCase) {
		c.domestic, c.domesticTRCont = kisDomesticPage("P1", "005930"), "M"
		c.domesticMore = []kisFixturePage{{kisDomesticPage("", "000660"), "D"}}
		c.wantKRRows = 2
	})
	add("domestic page error after M stays partial", func(c *kisUSDCase) {
		c.domestic, c.domesticTRCont = kisDomesticPage("P1", "005930"), "M"
		c.domesticMore = []kisFixturePage{{`{"rt_cd":"1","msg_cd":"EGW00000","msg1":"x"}`, ""}}
		c.wantStatus, c.wantKRWHoldings, c.wantKRRows = "partial", "partial", 1
	})
	add("overseas two pages are followed to the end", func(c *kisUSDCase) {
		c.overseas, c.overseasTRCont = kisOverseasPage("P1", "AAPL"), "M"
		c.overseasMore = []kisFixturePage{{kisOverseasPage("", "MSFT"), "D"}}
		c.wantUSRows = 2
	})
	// A non-empty listing needs no zero summary.
	add("overseas single final page with holdings is complete", func(c *kisUSDCase) {
		c.overseas, c.overseasTRCont, c.wantUSRows = kisOverseasPage("", "AAPL"), "D", 1
	})
	add("stalled cursor stays partial", func(c *kisUSDCase) {
		c.overseas, c.overseasTRCont = kisOverseasPage("P1", "AAPL"), "M"
		c.overseasMore = []kisFixturePage{{kisOverseasPage("P1", "MSFT"), "M"}}
		*c = holdingsPartial(*c)
		c.wantUSRows, c.wantWarning = 2, "US holdings continuation cursor_stalled"
	})
	add("page limit stays partial", func(c *kisUSDCase) {
		c.overseas, c.overseasTRCont = kisOverseasPage("P1", "S0"), "M"
		for n := 1; n <= kisPortfolioMaxPages+5; n++ {
			c.overseasMore = append(c.overseasMore, kisFixturePage{kisOverseasPage("P"+strconv.Itoa(n+1), "S"+strconv.Itoa(n)), "M"})
		}
		*c = holdingsPartial(*c)
		c.wantUSRows = kisPortfolioMaxPages
	})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			current = tc
			marginCalls.Store(0)
			var logs bytes.Buffer
			log.SetOutput(&logs)
			got, err := source.fetchKIS(context.Background(), "test")
			log.SetOutput(os.Stderr)
			if err != nil {
				t.Fatal(err)
			}
			a := got.Account
			var usd, krw portfoliomodel.NativeSourceCoverage
			for _, c := range a.NativeCoverage {
				if c.Currency == "USD" {
					usd = c
				} else {
					krw = c
				}
			}
			rows := map[string]int{}
			for _, h := range a.Holdings {
				rows[h.Market]++
			}
			if a.ValuationStatus != tc.wantStatus || usd.CashStatus != tc.wantUSDCash || usd.CashBasis != tc.wantBasis || usd.HoldingsStatus != tc.wantUSDHoldings ||
				krw.HoldingsStatus != tc.wantKRWHoldings || rows["kr"] != tc.wantKRRows || rows["us"] != tc.wantUSRows || marginCalls.Load() != tc.wantMarginCalls {
				t.Fatalf("status=%s usd=%+v krw=%+v rows=%v marginCalls=%d warnings=%v", a.ValuationStatus, usd, krw, rows, marginCalls.Load(), a.Warnings)
			}
			// Confirmed USD cash logs nothing; otherwise exactly one line with the
			// exact gate and this refresh's USD coverage.
			var lines []string
			for _, line := range strings.Split(logs.String(), "\n") {
				if strings.Contains(line, "portfolio usd cash unconfirmed") {
					lines = append(lines, line)
				}
			}
			wantLine := "portfolio usd cash unconfirmed broker=kis requested_at=" + usd.AsOf.UTC().Format(time.RFC3339Nano) +
				" gate=" + tc.wantGate + " cash_status=" + usd.CashStatus + " basis=" + usd.CashBasis
			if tc.wantGate == "" && len(lines) != 0 || tc.wantGate != "" && (len(lines) != 1 || !strings.HasSuffix(lines[0], wantLine)) {
				t.Fatalf("gate lines=%q want %q", lines, wantLine)
			}
			if tc.wantWarning != "" && !slices.Contains(a.Warnings, tc.wantWarning) {
				t.Fatalf("warnings=%v want %q", a.Warnings, tc.wantWarning)
			}
			// source -> coverage -> snapshot: only a complete account may pass the partial gate.
			_, errs := portfoliomodel.BuildSnapshots(portfoliomodel.Overview{Accounts: []portfoliomodel.Account{a}},
				portfoliomodel.EvaluationPlan{LogicalDate: "2026-10-16", Eligible: true, Status: "final"},
				portfoliomodel.ExchangeRate{MidRate: 1400})
			partialRejected := len(errs) > 0 && errs[0].ErrorClass == "partial_valuation"
			if partialRejected != (tc.wantStatus == "partial") {
				t.Fatalf("snapshot gate errs=%+v for status %s", errs, tc.wantStatus)
			}
		})
	}
}

// Failures without a response, staged against the real kis.Client.
func TestKISCallGateWithoutResponse(t *testing.T) {
	expires := time.Now().In(time.FixedZone("KST", 9*3600)).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/tokenP" {
			_, _ = w.Write([]byte(`{"access_token":"FIXTURE","access_token_token_expired":"` + expires + `"}`))
			return
		}
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		if r.Header.Get("tr_id") == "READ" {
			_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nab")
			_ = buf.Flush()
		}
		_ = conn.Close()
	}))
	defer server.Close()
	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL, MyAcctStock: "12345678", MyProd: "01"})
	client := kis.NewClient(manager)
	path := "/uapi/overseas-stock/v1/trading/foreign-margin"
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		want, trID string
		ctx        context.Context
	}{
		{"call_transport", "TTTC2101R", portfolioReadKISContext(context.Background())},
		{"call_read", "READ", auth.WithKISOrigin(context.Background(), "manual")},
		{"call_context", "TTTC2101R", portfolioReadKISContext(canceled)},
		{"call_transport", "TTTC2101R", context.Background()}, // W5: an unclassified read reaches the mock transport
	} {
		raw, headers, err := client.CallWithHeaders(tc.ctx, "u", "prod", http.MethodGet, path, tc.trID, nil, nil, nil)
		if got := kisCallGate(raw, headers, err); err == nil || got != tc.want {
			t.Fatalf("%s: err=%v gate=%q", tc.want, err, got)
		}
	}
}
