package marketdata

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The KR live-gate rollover boundary must be the domestic contract's
// nxt_pre_open, not an independently drifting constant.
func TestKRFirstSessionBoundaryMatchesContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Clean("../../contracts/domestic-session-contract.json"))
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Boundaries map[string]int `json:"boundaries"`
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatal(err)
	}
	if got := contract.Boundaries["nxt_pre_open"]; got != krFirstSessionBoundarySecs {
		t.Fatalf("nxt_pre_open = %d, gate constant = %d", got, krFirstSessionBoundarySecs)
	}
}
