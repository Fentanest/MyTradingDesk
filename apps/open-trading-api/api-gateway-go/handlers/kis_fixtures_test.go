package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func fixtureBytes(t *testing.T, trID, scenario string) []byte {
	t.Helper()

	path := filepath.Join("..", "..", "tests", "fixtures", "kis", trID, scenario+".json")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	return body
}

// SW-INT2 G1: a missing or blank broker number is never confirmed as 0.
func TestSWINT2KISNormalizersKeepUnknownNumbersUnknown(t *testing.T) {
	t.Parallel()
	holdings, summary, err := balanceParts([]byte(`{"output1":[{"pdno":"005930","hldg_qty":"3","prpr":"","pchs_avg_pric":"70000","evlu_amt":"210000","evlu_pfls_amt":"0","evlu_pfls_rt":"0.00"}],"output2":[{"dnca_tot_amt":"","tot_evlu_amt":"0","pchs_amt_smtl_amt":"210000","evlu_amt_smtl_amt":"210000","evlu_pfls_smtl_amt":"0"}]}`))
	if err != nil || holdings[0]["current_price"] != nil || holdings[0]["profit_loss"] != 0 || summary["deposit"] != nil || summary["deposit_formatted"] != "—" || summary["total_eval"] != 0 {
		t.Fatalf("holdings=%#v summary=%#v err=%v", holdings, summary, err)
	}
	for name, body := range map[string]string{
		"summary missing":  `{"output1":[],"output2":[]}`,
		"quantity missing": `{"output1":[{"pdno":"005930","hldg_qty":""}],"output2":[{"dnca_tot_amt":"1"}]}`,
	} {
		if _, _, err := balanceParts([]byte(body)); err == nil {
			t.Fatalf("%s: expected read failure", name)
		}
	}
	if _, err := normalizedPending("T", []byte(`{"output1":[{"odno":"1","rmn_qty":"2","ord_qty":"2","ord_unpr":"","tot_ccld_qty":"0"}]}`)); err == nil {
		t.Fatal("pending row without an order price must fail the read")
	}
	if _, err := normalizedOrderHistory("T", []byte(`{"output1":[{"odno":"1","ord_qty":"2","ord_unpr":"100","avg_prvs":"0","tot_ccld_amt":"0","tot_ccld_qty":"0"}]}`)); err == nil {
		t.Fatal("history row without an open quantity must fail the read")
	}
	if _, err := normalizedBuyable("T", []byte(`{"rt_cd":"0"}`), "005930", 0); err == nil {
		t.Fatal("buyable without output must fail the read")
	}
}

func TestBalanceFixtureNormalization(t *testing.T) {
	t.Parallel()

	holdings, summary, err := balanceParts(fixtureBytes(t, "VTTC8434R", "success"))
	if err != nil {
		t.Fatalf("balanceParts returned error: %v", err)
	}
	if len(holdings) != 1 {
		t.Fatalf("expected 1 holding after zero-qty filtering, got %d", len(holdings))
	}
	if summary["deposit"] != 1500000 || summary["profit_loss_formatted"] != "+14,400원" {
		t.Fatalf("unexpected balance summary: %#v", summary)
	}
}

func TestPendingFixtureNormalization(t *testing.T) {
	t.Parallel()

	out, err := normalizedPending("VTTC8001R", fixtureBytes(t, "VTTC8001R", "pending"))
	if err != nil {
		t.Fatalf("normalizedPending returned error: %v", err)
	}

	data := out["data"].(fiber.Map)
	orders := data["orders"].([]fiber.Map)
	if len(orders) != 1 {
		t.Fatalf("expected deduped pending order list, got %#v", orders)
	}
	if orders[0]["order_no"] != "1001" || orders[0]["unfilled_qty"] != 6 {
		t.Fatalf("unexpected pending order payload: %#v", orders[0])
	}
}

func TestOrderHistoryFixtureNormalization(t *testing.T) {
	t.Parallel()

	out, err := normalizedOrderHistory("VTTC8001R", fixtureBytes(t, "VTTC8001R", "pending"))
	if err != nil {
		t.Fatalf("normalizedOrderHistory returned error: %v", err)
	}

	data := out["data"].(fiber.Map)
	orders := data["orders"].([]fiber.Map)
	if len(orders) != 2 {
		t.Fatalf("expected deduped order history rows, got %#v", orders)
	}
	if orders[0]["order_no"] != "1002" || orders[0]["status"] != "filled" {
		t.Fatalf("unexpected newest order row: %#v", orders[0])
	}
	if orders[1]["order_no"] != "1001" || orders[1]["status"] != "partial" {
		t.Fatalf("unexpected partial order row: %#v", orders[1])
	}
}

func TestBuyableFixtureNormalization(t *testing.T) {
	t.Parallel()

	out, err := normalizedBuyable("VTTC8908R", fixtureBytes(t, "VTTC8908R", "success"), "005930", 71000)
	if err != nil {
		t.Fatalf("normalizedBuyable returned error: %v", err)
	}

	data := out["data"].(fiber.Map)
	if data["amount"] != 1250000 || data["quantity"] != 17 || data["amount_formatted"] != "1,250,000원" {
		t.Fatalf("unexpected buyable payload: %#v", data)
	}
}

func TestCapturedQuoteFixturesExposeSuccessfulPayloads(t *testing.T) {
	t.Parallel()

	type fixtureExpectation struct {
		trID         string
		scenario     string
		requiredKeys []string
	}

	fixtures := []fixtureExpectation{
		{trID: "FHKST03010100", scenario: "success", requiredKeys: []string{"output2"}},
		{trID: "FHKST03010230", scenario: "success", requiredKeys: []string{"output2"}},
		{trID: "FHKST03010200", scenario: "success", requiredKeys: []string{"output2"}},
		{trID: "HHDFS00000300", scenario: "success", requiredKeys: []string{"output"}},
		{trID: "HHDFS76950200", scenario: "success", requiredKeys: []string{"output2"}},
	}

	for _, fixture := range fixtures {
		fixture := fixture
		t.Run(fixture.trID, func(t *testing.T) {
			t.Parallel()

			var payload map[string]any
			if err := json.Unmarshal(fixtureBytes(t, fixture.trID, fixture.scenario), &payload); err != nil {
				t.Fatalf("unmarshal fixture %s/%s: %v", fixture.trID, fixture.scenario, err)
			}
			if payload["rt_cd"] != "0" {
				t.Fatalf("fixture %s/%s rt_cd=%v", fixture.trID, fixture.scenario, payload["rt_cd"])
			}
			for _, key := range fixture.requiredKeys {
				value, ok := payload[key]
				if !ok {
					t.Fatalf("fixture %s/%s missing %s", fixture.trID, fixture.scenario, key)
				}
				switch typed := value.(type) {
				case []any:
					if len(typed) == 0 {
						t.Fatalf("fixture %s/%s has empty %s", fixture.trID, fixture.scenario, key)
					}
				case map[string]any:
					if len(typed) == 0 {
						t.Fatalf("fixture %s/%s has empty %s", fixture.trID, fixture.scenario, key)
					}
				}
			}
		})
	}
}
