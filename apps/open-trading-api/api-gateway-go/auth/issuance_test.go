package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func TestMK4FingerprintAndReservationFailureRestart(t *testing.T) {
	if got := appKeyFingerprint("abc"); got != "ba7816bf8f01cfea414140de5dae2223" {
		t.Fatalf("fingerprint=%s", got)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer server.Close()
	dir := filepath.Join(t.TempDir(), "tokens")
	cfg := &config.Config{MyApp: "abc", MySec: "synthetic", ProdUrl: server.URL}
	ctx := WithKISOrigin(context.Background(), "execution")
	for i := 0; i < 3; i++ {
		m := NewManagerWithTokenCache(cfg, dir)
		if _, err := m.Token(ctx, "", "prod"); err == nil {
			t.Fatal("failure accepted")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("physical tokenP=%d want 1", calls.Load())
	}
	recordPath := filepath.Join(filepath.Dir(dir), "shared", "kis-token-issuance", appKeyFingerprint("abc")+".json")
	b, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	var record issuanceRecord
	if json.Unmarshal(b, &record) != nil || record.Next-record.Last < 60000 {
		t.Fatal("missing durable minute")
	}
	// Boundary: expired reservation admits a new attempt, whose failure reserves anew.
	record.Last = time.Now().Add(-2 * time.Minute).UnixMilli()
	record.Next = record.Last + 60000
	if err := writeIssuance(recordPath, record); err != nil {
		t.Fatal(err)
	}
	if _, err := NewManagerWithTokenCache(cfg, dir).Token(ctx, "", "prod"); err == nil {
		t.Fatal("503 accepted")
	}
	if calls.Load() != 2 {
		t.Fatal("elapsed minute did not reopen")
	}
	if err := os.WriteFile(recordPath, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewManagerWithTokenCache(cfg, dir).Token(ctx, "", "prod"); err == nil || calls.Load() != 2 {
		t.Fatal("corrupt reservation failed open")
	}
}

func TestMK4KeySingleFlightAndDuplicateOwners(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(15 * time.Millisecond)
		fmt.Fprintf(w, `{"access_token":"synthetic-token","access_token_token_expired":%q}`, time.Now().In(kstZone).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
	}))
	defer server.Close()
	cfg := &config.Config{MyApp: "prod", MySec: "sec", ProdUrl: server.URL}
	m := NewManagerWithTokenCache(cfg, filepath.Join(t.TempDir(), "tokens"))
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.Token(WithKISOrigin(context.Background(), "ingestion"), "", "prod"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("single-flight sends=%d", calls.Load())
	}

}

func TestMK4LegacyCacheMigration(t *testing.T) {
	dir := t.TempDir()
	key := "legacy-synthetic"
	token := TokenResponse{AccessToken: "legacy-token", AccessTokenTokenExpired: time.Now().In(kstZone).Add(2 * time.Hour).Format("2006-01-02 15:04:05")}
	b, _ := json.Marshal(diskTokenCache{Version: 1, AppKeyFingerprint: fmt.Sprintf("%x", sha256.Sum256([]byte(key))), Token: token})
	old := filepath.Join(dir, "api-gateway-prod.json")
	if err := os.WriteFile(old, b, 0600); err != nil {
		t.Fatal(err)
	}
	m := NewManagerWithTokenCache(&config.Config{MyApp: key, MySec: "synthetic"}, dir)
	if _, err := os.Stat(m.tokenCachePath("prod")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("legacy cache can resurrect invalidated token")
	}
	m.Invalidate("", "prod")
	if _, err := os.Stat(m.tokenCachePath("prod")); !os.IsNotExist(err) {
		t.Fatal("invalidation failed")
	}
}

// Starts the compiled Rust test executable as a second OS process. Both real
// auth paths race the same key and shared directory against a loopback mock.
func TestMK4GatewayCoreProcessReservation(t *testing.T) {
	binary := os.Getenv("MK4_RUST_TEST_BIN")
	if binary == "" {
		t.Skip("requires compiled Rust test executable")
	}
	for _, status := range []int{200, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]string
				if json.NewDecoder(r.Body).Decode(&body) != nil || body["appkey"] != "mk4-shared" || body["appsecret"] != "synthetic" || r.URL.Path != "/oauth2/tokenP" {
					t.Error("wrong physical credentials/endpoint")
				}
				calls.Add(1)
				time.Sleep(100 * time.Millisecond)
				w.WriteHeader(status)
				fmt.Fprintf(w, `{"access_token":"mock","expires_in":7200,"access_token_token_expired":%q}`, time.Now().In(kstZone).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
			}))
			defer server.Close()
			root := t.TempDir()
			ready := filepath.Join(root, "ready")
			start := filepath.Join(root, "start")
			cmd := exec.Command(binary, "--exact", "kis_auth::tests::mk4_process_probe", "--ignored", "--nocapture")
			cmd.Env = append(os.Environ(), "MK4_PROBE_ROOT="+root, "MK4_PROBE_URL="+server.URL, "MK4_PROBE_READY="+ready, "MK4_PROBE_START="+start)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("Rust ready timeout")
				}
				time.Sleep(time.Millisecond)
			}
			cfg := &config.Config{MyApp: "mk4-shared", MySec: "synthetic", ProdUrl: server.URL}
			m := NewManagerWithTokenCache(cfg, filepath.Join(root, "gateway-tokens"))
			if err := os.WriteFile(start, []byte("go"), 0600); err != nil {
				t.Fatal(err)
			}
			_, _ = m.Token(WithKISOrigin(context.Background(), "execution"), "", "prod")
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatalf("gateway+core physical tokenP=%d want 1", calls.Load())
			}
			// A fresh gateway and a fresh Rust process cannot bypass a failed reservation.
			_, _ = NewManagerWithTokenCache(cfg, filepath.Join(root, "gateway-restarted")).Token(WithKISOrigin(context.Background(), "execution"), "", "prod")
			again := exec.Command(binary, "--exact", "kis_auth::tests::mk4_process_probe", "--ignored", "--nocapture")
			again.Env = cmd.Env
			if err := again.Run(); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatal("restart bypassed shared reservation")
			}
		})
	}
}
