package handlers

import (
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestKISNormalizeSplitOrderVenues(t *testing.T) {
	raw := []byte(`{"output1":[
		{"odno":"1001","excg_id_dvsn_Cd":"KRX","ord_qty":"5","ord_unpr":"100","avg_prvs":"100","tot_ccld_amt":"200","tot_ccld_qty":"2","rmn_qty":"3"},
		{"odno":"1001","EXCG_ID_DVSN_CD":" krx ","ord_qty":"5","ord_unpr":"100","avg_prvs":"100","tot_ccld_amt":"100","tot_ccld_qty":"1","rmn_qty":"4"},
		{"odno":"1001","excg_id_dvsn_cd":"NXT","ord_qty":"4","ord_unpr":"100","avg_prvs":"0","tot_ccld_amt":"0","tot_ccld_qty":"0","rmn_qty":"4"},
		{"odno":"1002","ord_qty":"1","ord_unpr":"100","avg_prvs":"0","tot_ccld_amt":"0","tot_ccld_qty":"0","rmn_qty":"1"}
	]}`)
	for _, tc := range []struct {
		name, venueKey string
		normalize      func(string, []byte) (fiber.Map, error)
	}{
		{"pending", "venue", normalizedPending},
		{"history", "order_venue", normalizedOrderHistory},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tc.normalize("VTTC8001R", raw)
			if err != nil {
				t.Fatal(err)
			}
			data := out["data"].(fiber.Map)
			rows := data["orders"].([]fiber.Map)
			if len(rows) != 3 || data["total_count"] != 3 {
				t.Fatalf("expected two venue rows and the unsplit row: %v", data)
			}
			remaining := map[string]int{}
			for _, row := range rows {
				if row["order_no"] == "1002" {
					if row["split_venues"] != nil {
						t.Fatalf("order with no reported venue marked split: %v", row)
					}
					continue
				}
				remaining[asString(row[tc.venueKey])] = row["unfilled_qty"].(int)
				if tc.name == "pending" && row["split_venues"] != true {
					t.Fatalf("split venue metadata missing: %v", row)
				}
			}
			if len(remaining) != 2 || remaining["KRX"] != 3 || remaining["NXT"] != 4 {
				t.Fatalf("split remaining quantities changed: %v", remaining)
			}
		})
	}
}
