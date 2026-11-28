package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
)

func TestCommonUnknownOriginalIsPrivateAndPublicReferenceIsReadable(t *testing.T) {
	root := t.TempDir()
	raw := []byte(`{"return_code":0,"ord_no":"private-invalid-candidate","message":"private-body"}`)
	decision := orderguard.ClassifyOrderResponse("kiwoom", "/api/dostk/ordr", "kt10000", 200, raw, true)
	err := preserveCommonOrderResponse(&Deps{DataRoot: root}, raw, decision.Err("kiwoom"))
	response := err.(*orderguard.ResponseError)
	public, e := json.Marshal(response.Decision.ErrorPayload())
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(public), "private-invalid-candidate") || strings.Contains(string(public), "private-body") || !response.Decision.InvalidIdentifier || response.Decision.Outcome != orderguard.ResponseUnknown {
		t.Fatalf("invalid projection: %s", public)
	}
	name := strings.TrimPrefix(response.Decision.EvidenceRef, "gateway:")
	if name == "" || name == response.Decision.EvidenceRef {
		t.Fatal("missing actual private reference")
	}
	path := filepath.Join(root, "order-response-private", name)
	saved, e := os.ReadFile(path)
	if e != nil || string(saved) != string(raw) {
		t.Fatalf("unreadable reconciliation evidence: %v", e)
	}
	for path, mode := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
		info, e := os.Stat(path)
		if e != nil || info.Mode().Perm() != mode {
			t.Fatalf("private permissions: %s %v", path, e)
		}
	}
	// A persistence failure cannot fabricate a reference or change Unknown to NoSend.
	blocked := t.TempDir()
	if e = os.Chmod(blocked, 0000); e != nil {
		t.Fatal(e)
	}
	defer os.Chmod(blocked, 0700)
	denied := decision.Err("kiwoom").(*orderguard.ResponseError)
	preserveCommonOrderResponse(&Deps{DataRoot: blocked}, raw, denied)
	if !denied.Decision.EvidenceUnavailable || denied.Decision.EvidenceRef != "" || denied.Decision.ErrorPayload()["sent"] != nil {
		t.Fatalf("false preservation proof: %+v", denied.Decision)
	}
}
