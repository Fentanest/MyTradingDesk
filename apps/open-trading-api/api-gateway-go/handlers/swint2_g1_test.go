package handlers

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// SW-INT2 G1: broker numbers that are missing, blank or unreadable are never
// confirmed as 0. Row-defining numbers fail the read; display amounts stay null.
func TestSWINT2BrokerNormalizersKeepUnknownNumbersUnknown(t *testing.T) {
	failures := map[string]func() error{
		"kiwoom pending without price": func() error {
			_, err := kiwoomNormalizePendingOrders(map[string]any{"oso": []any{map[string]any{"ord_no": "1", "ord_qty": "1", "cntr_qty": "0", "oso_qty": "1"}}})
			return err
		},
		"kiwoom balance without quantity": func() error {
			_, _, err := kiwoomNormalizeBalance(map[string]any{"acnt_evlt_remn_indv_tot": []any{map[string]any{"stk_cd": "005930", "rmnd_qty": ""}}})
			return err
		},
		"ls balance without quantity": func() error {
			_, _, err := lsNormalizeBalance(map[string]any{"t0424OutBlock1": []any{map[string]any{"expcode": "005930"}}})
			return err
		},
		"ls balance answered with IGW40011 and no block": func() error {
			_, _, err := lsNormalizeBalance(map[string]any{"rsp_cd": "IGW40011", "rsp_msg": "조회할 자료가 없습니다."})
			return err
		},
		"ls order without open quantity": func() error {
			_, err := lsNormalizeOrders(map[string]any{"t0425OutBlock1": []any{map[string]any{"ordno": "1", "qty": 1, "cheqty": 0, "price": 1000}}}, false)
			return err
		},
		"toss limit order without price": func() error {
			_, err := tossNormalizeOrders(map[string]any{"result": map[string]any{"orders": []any{map[string]any{"symbol": "005930", "orderType": "LIMIT", "quantity": "1", "execution": map[string]any{"filledQuantity": "0"}}}}})
			return err
		},
		"toss holdings without quantity": func() error {
			_, _, err := tossNormalizeHoldings(map[string]any{"result": map[string]any{"items": []any{map[string]any{"symbol": "005930"}}}}, nil, nil)
			return err
		},
	}
	for name, run := range failures {
		if run() == nil {
			t.Errorf("%s: expected a read failure", name)
		}
	}

	holdings, summary, err := lsNormalizeBalance(map[string]any{
		"t0424OutBlock":  map[string]any{"sunamt1": 1000, "tappamt": ""},
		"t0424OutBlock1": []any{map[string]any{"expcode": "005930", "janqty": 1, "price": "", "appamt": 0}},
	})
	if err != nil || holdings[0]["current_price"] != nil || holdings[0]["eval_amount"] != 0 || summary["total_eval"] != nil || summary["deposit"] != 1000 {
		t.Fatalf("ls unknown amounts: holdings=%v summary=%v err=%v", holdings, summary, err)
	}
	orders, err := tossNormalizeOrders(map[string]any{"result": map[string]any{"orders": []any{map[string]any{"symbol": "005930", "orderType": "MARKET", "price": nil, "quantity": "2", "execution": map[string]any{"filledQuantity": "0"}}}}})
	if err != nil || orders[0]["order_price"] != 0 || orders[0]["unfilled_qty"] != 2 {
		t.Fatalf("toss market order: %v err=%v", orders, err)
	}
	_, tossSummary, err := tossNormalizeHoldings(map[string]any{"result": map[string]any{"items": []any{}, "marketValue": map[string]any{}}}, new(int), nil)
	if err != nil || tossSummary["eval_amount"] != nil || tossSummary["total_eval"] != nil || tossSummary["valuation_status"] != "partial" {
		t.Fatalf("toss unknown eval: %v err=%v", tossSummary, err)
	}
}

func TestSWINT2OverseasOrderPriceNeverBecomesMarketByParseFailure(t *testing.T) {
	app := fiber.New()
	app.Post("/prepare", func(c *fiber.Ctx) error {
		for _, provider := range []string{"kiwoom", "ls", "toss"} {
			base := map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NAS", "ORD_QTY": "2", "ord_dv": "buy"}
			for price, wantErr := range map[string]bool{"1,2a": true, "-1": true, "201.25": false, "": false} {
				base["OVRS_ORD_UNPR"] = price
				if _, err := prepareOverseasCall(c, provider, "order", base); (err != nil) != wantErr {
					t.Errorf("%s price=%q err=%v", provider, price, err)
				}
			}
			for _, price := range []any{nil, true, map[string]any{}, []any{"1"}} {
				base["OVRS_ORD_UNPR"] = price
				if _, err := prepareOverseasCall(c, provider, "order", base); err == nil {
					t.Errorf("%s non-string price %#v accepted", provider, price)
				}
			}
			base["OVRS_ORD_UNPR"], base["ORD_QTY"] = "10", "1.5"
			if _, err := prepareOverseasCall(c, provider, "order", base); err == nil {
				t.Errorf("%s fractional quantity accepted", provider)
			}
		}
		return c.SendStatus(http.StatusNoContent)
	})
	resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/prepare", nil), testWaitLimitMS(t))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status=%v err=%v", resp, err)
	}
}

func TestSWINT2MarketDisplayUnknownValuesStayNull(t *testing.T) {
	rows := indexMinuteCandlesToKISOutput([]any{
		map[string]any{"ts": 1_760_000_000, "open": "", "high": 2, "low": 1, "close": 1.5, "volume": 1},
		map[string]any{"ts": 1_760_000_060, "open": 1, "high": 2, "low": 1, "close": 1.5, "volume": ""},
	})
	if len(rows) != 1 {
		t.Fatalf("bar without open must not be drawn: %v", rows)
	}
	row := rows[0].(map[string]any)
	if row["bstp_nmix_prdy_vrss"] != nil || row["cntg_vol"] != nil || row["acml_vol"] != nil {
		t.Fatalf("unknown change/volume became a number: %v", row)
	}
	batch := lsBatchPriceRow("005930", "J", marketdata.Quote{Price: 100}, marketdata.Orderbook{})
	if batch["turnover"] != nil || batch["w52_high"] != nil || batch["ask_price"] != nil {
		t.Fatalf("batch row invented zeros: %v", batch)
	}
	if q := marketdata.ParseSnapshot("AAPL", map[string]string{"price": "1"}); q.Turnover != nil {
		t.Fatalf("absent turnover parsed as %v", *q.Turnover)
	}
}

func TestSWINT2DomesticSymbolListReportsSeedAndStale(t *testing.T) {
	root := t.TempDir()
	store := &symbolStore{root: root}
	if _, err := store.load(); err != nil {
		t.Fatal(err)
	}
	if state := store.searchState(); state["partial"] != true || state["stale"] != false {
		t.Fatalf("seed list must be partial: %v", state)
	}
	if err := os.MkdirAll(filepath.Dir(store.path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.path(), []byte(`[{"code":"005930","name":"삼성전자","market":"KOSPI"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.load(); err != nil {
		t.Fatal(err)
	}
	if state := store.searchState(); state["partial"] != false || state["stale"] != false || state["master_fetched_at"] == nil {
		t.Fatalf("complete list: %v", state)
	}
	if err := os.Remove(store.path()); err != nil {
		t.Fatal(err)
	}
	if list, err := store.load(); err != nil || len(list) != 1 {
		t.Fatalf("previous list must be kept: %v %v", list, err)
	}
	if state := store.searchState(); state["stale"] != true || state["master_fetched_at"] == nil {
		t.Fatalf("unreadable master must be stale: %v", state)
	}
}
