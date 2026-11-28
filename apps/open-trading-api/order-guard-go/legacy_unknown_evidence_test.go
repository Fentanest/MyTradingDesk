package orderguard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyObservedUnknownReceiptHaltsOnEveryRestart(t *testing.T) {
	for _, tc := range []struct {
		raw       string
		available bool
	}{{`{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":17}}`, true}, {`{"rsp_cd":"00000"}`, false}} {
		legacyRaw := tc.raw
		t.Run(legacyRaw, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(`{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":17}}`))
			}))
			defer server.Close()
			book, issuer, submission, clock := preparedFixture(t, server.URL)
			attempt, request, err := book.Claim(context.Background(), submission)
			if err != nil {
				t.Fatal(err)
			}
			result, err := attempt.Send(server.Client(), request, issuer.Consume)
			if err != nil || !book.Available() {
				t.Fatalf("positive control failed: %+v %v", result, err)
			}
			dir := filepath.Join(book.store.root, submission.Command.ID)
			// Model an old writer accurately: observed result, complete matching raw/hash,
			// no Decision field and no existing HALTED marker to mask the reader check.
			result.Decision = nil
			result.Outcome = "observed"
			result.Code = ""
			result.ResponseSHA = Digest([]byte(legacyRaw))
			encoded, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dir, "response.private.bin"), []byte(legacyRaw), 0600); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dir, "result.json"), encoded, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(filepath.Join(book.store.root, "HALTED")); !os.IsNotExist(err) {
				t.Fatal("legacy fixture already halted", err)
			}
			wantAvailable := tc.available
			for boot := 0; boot < 2; boot++ {
				restored, err := NewEvidenceStore(book.store.root, clock)
				if err != nil {
					t.Fatal(err)
				}
				if restored.Available() != wantAvailable {
					t.Fatalf("restart%d available=%v want=%v legacy=%s", boot, restored.Available(), wantAvailable, legacyRaw)
				}
			}
			t.Logf("legacy observed/Decision absent/HALTED absent; response %s; restart available=%v", legacyRaw, wantAvailable)
		})
	}
}
