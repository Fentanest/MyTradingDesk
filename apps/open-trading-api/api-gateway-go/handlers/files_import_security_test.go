package handlers

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

const importSecurityYAMLFmt = `version: "1.0"
metadata:
  name: "t"
strategy:
  id: %s
  category: custom
`

// importFixture serves validate=ok and the given /api/auto-trading/jobs reply.
func importFixture(t *testing.T, jobsStatus int, jobsBody string, jobsCalls *int) (*fiber.App, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/strategy/validate":
			_, _ = w.Write([]byte(`{"status":"success","report":{"valid":true,"errors":[],"warnings":[],"summary":{"name":"t"}}}`))
		case "/api/auto-trading/jobs":
			if jobsCalls != nil {
				*jobsCalls++
			}
			w.WriteHeader(jobsStatus)
			_, _ = w.Write([]byte(jobsBody))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	root := t.TempDir()
	app := fiber.New()
	RegisterFiles(app.Group("/api/files"), &Deps{RustEngine: srv.URL, DataRoot: root})
	return app, root
}

func postImport(t *testing.T, app *fiber.App, filename, yamlBody, query string) (int, string) {
	t.Helper()
	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(part, strings.NewReader(yamlBody))
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/files/import"+query, body)
	req.Header.Set(fiber.HeaderContentType, w.FormDataContentType())
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, readBody(t, resp.Body)
}

func stratDir(root string) string { return filepath.Join(root, "shared", "strategies") }

func TestImportStrategyRejectsPathEscape(t *testing.T) {
	app, root := importFixture(t, 200, `{}`, nil)
	for _, id := range []string{`../../escape_test`, `a/b`, `a\\b`, `a b`, `.hidden`, `x..y`} {
		code, body := postImport(t, app, "ok.yaml", strings.Replace(importSecurityYAMLFmt, "%s", `"`+id+`"`, 1), "")
		if code != 400 {
			t.Fatalf("id %q: status %d %s", id, code, body)
		}
	}
	code, _ := postImport(t, app, "bad name$.yaml", strings.Replace(importSecurityYAMLFmt, "%s", `""`, 1), "")
	if code != 400 {
		t.Fatalf("bad filename status %d", code)
	}
	// net/http already reduces "../../x.yaml" to its base name; the file must land inside the strategy dir only.
	_, _ = postImport(t, app, "../../escape_file.yaml", strings.Replace(importSecurityYAMLFmt, "%s", `""`, 1), "")
	var found []string
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, _ error) error {
		if fi != nil && !fi.IsDir() {
			found = append(found, p)
		}
		return nil
	})
	for _, p := range found {
		if filepath.Dir(p) != stratDir(root) {
			t.Fatalf("file outside strategy dir: %s", p)
		}
	}
}

func TestImportStrategyRejectsSymlinkTarget(t *testing.T) {
	app, root := importFixture(t, 200, `{}`, nil)
	outside := filepath.Join(t.TempDir(), "victim.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stratDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(stratDir(root), "linked.kis.yaml")); err != nil {
		t.Fatal(err)
	}
	code, _ := postImport(t, app, "x.yaml", strings.Replace(importSecurityYAMLFmt, "%s", "linked", 1), "?on_conflict=overwrite")
	if code != 400 {
		t.Fatalf("status %d", code)
	}
	if b, _ := os.ReadFile(outside); string(b) != "keep" {
		t.Fatalf("symlink target modified: %q", b)
	}
}

func TestImportStrategyConflictPolicies(t *testing.T) {
	app, root := importFixture(t, 200, `{}`, nil)
	y := strings.Replace(importSecurityYAMLFmt, "%s", "dup_strat", 1)
	if code, body := postImport(t, app, "a.yaml", y, ""); code != 200 {
		t.Fatalf("first import %d %s", code, body)
	}
	orig := filepath.Join(stratDir(root), "dup_strat.kis.yaml")
	before, _ := os.ReadFile(orig)
	if code, _ := postImport(t, app, "a.yaml", y+"# changed\n", ""); code != 409 {
		t.Fatalf("default conflict status %d", code)
	}
	code, body := postImport(t, app, "a.yaml", y+"# changed\n", "?on_conflict=new_version")
	if code != 200 || !strings.Contains(body, `"storage_id":"dup_strat_v2"`) {
		t.Fatalf("new_version %d %s", code, body)
	}
	if after, _ := os.ReadFile(orig); !bytes.Equal(before, after) {
		t.Fatal("original changed")
	}
	v2, err := os.ReadFile(filepath.Join(stratDir(root), "dup_strat_v2.kis.yaml"))
	if err != nil || !strings.Contains(string(v2), "id: dup_strat_v2") {
		t.Fatalf("v2 file: %v %s", err, v2)
	}
}

const runningJobs = `{"status":"success","data":{"jobs":[{"id":"j1","strategy_id":"custom:mean_reversion","enabled":true,"status":"running"}]}}`

func seedAndOverwrite(t *testing.T, status int, jobs string) (int, []byte, []byte, int) {
	calls := 0
	app, root := importFixture(t, status, jobs, &calls)
	y := strings.Replace(importSecurityYAMLFmt, "%s", "custom_mean_reversion", 1)
	if code, body := postImport(t, app, "a.yaml", y, ""); code != 200 {
		t.Fatalf("seed %d %s", code, body)
	}
	if calls != 0 {
		t.Fatalf("fresh import must not query jobs, got %d", calls)
	}
	path := filepath.Join(stratDir(root), "custom_mean_reversion.kis.yaml")
	before, _ := os.ReadFile(path)
	code, _ := postImport(t, app, "a.yaml", y+"# new\n", "?on_conflict=overwrite")
	after, _ := os.ReadFile(path)
	return code, before, after, calls
}

func TestImportStrategyOverwriteBlockedByRunningJob(t *testing.T) {
	code, before, after, _ := seedAndOverwrite(t, 200, runningJobs)
	if code != 409 || !bytes.Equal(before, after) {
		t.Fatalf("status %d changed=%v", code, !bytes.Equal(before, after))
	}
}

func TestImportStrategyOverwriteFailsClosedOnLookupError(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{{500, `{}`}, {200, `{"status":"error"}`}, {200, `not json`}} {
		code, before, after, _ := seedAndOverwrite(t, tc.status, tc.body)
		if code != 502 || !bytes.Equal(before, after) {
			t.Fatalf("%+v: status %d changed=%v", tc, code, !bytes.Equal(before, after))
		}
	}
}

func TestImportStrategyOverwriteAllowedWhenStopped(t *testing.T) {
	stopped := `{"status":"success","data":{"jobs":[{"id":"j1","strategy_id":"custom_mean_reversion","enabled":false,"status":"stopped"}]}}`
	code, before, after, calls := seedAndOverwrite(t, 200, stopped)
	if code != 200 || bytes.Equal(before, after) || calls != 4 {
		t.Fatalf("status %d changed=%v calls=%d", code, !bytes.Equal(before, after), calls)
	}
}
