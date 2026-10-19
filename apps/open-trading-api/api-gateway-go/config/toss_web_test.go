package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTossWebOwnerCredentialBoundary(t *testing.T) {
	root := t.TempDir()
	var cfg Config
	if err := loadCredentialFiles(&cfg, root, nil); err != nil {
		t.Fatal("optional absence", err)
	}
	path := filepath.Join(root, "toss-web-session")
	if err := os.WriteFile(path, []byte(`{"version":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := loadCredentialFiles(&cfg, root, nil); err != nil || cfg.TossWebSession == "" {
		t.Fatal("startup load", err)
	}

	for _, kind := range []string{"0640", "empty", "symlink", "temporary"} {
		t.Run(kind, func(t *testing.T) {
			os.Remove(path)
			os.WriteFile(path, []byte(`{"version":1}`), 0600)
			switch kind {
			case "0640":
				os.Chmod(path, 0640)
			case "empty":
				os.WriteFile(path, nil, 0600)
			case "symlink":
				os.Remove(path)
				os.Symlink("missing", path)
			case "temporary":
				os.WriteFile(filepath.Join(root, ".toss-web-session.tmp-123"), []byte("fixture"), 0600)
			}
			if err := loadCredentialFiles(&cfg, root, nil); err != nil || !cfg.TossWebSessionError || cfg.TossWebSession != "" {
				t.Fatal("optional session stopped startup or was accepted", err)
			}
			// Exercise the startup Config entry point with a synthetic required broker file.
			os.WriteFile(filepath.Join(root, "tossinvest-prod-app-key"), []byte("fixture-key"), 0600)
			t.Setenv("API_GATEWAY_CREDENTIALS_DIR", root)
			t.Setenv("API_GATEWAY_REQUIRED_CREDENTIAL_FILES", "tossinvest-prod-app-key")
			t.Setenv("ORDER_ACCOUNT_PROFILE_DEFAULT", "prod")
			loaded, err := LoadConfig()
			if err != nil || !loaded.TossWebSessionError {
				t.Fatal("startup failed", err)
			}
		})
	}
	// Other owner secrets and unknown filenames retain the fail-closed boundary.
	os.WriteFile(filepath.Join(root, "kis-prod-sec"), nil, 0600)
	if loadCredentialFiles(&cfg, root, nil) == nil {
		t.Fatal("required secret validation weakened")
	}
	os.Remove(filepath.Join(root, "kis-prod-sec"))
	os.WriteFile(filepath.Join(root, ".other.tmp-123"), nil, 0600)
	if loadCredentialFiles(&cfg, root, nil) == nil {
		t.Fatal("unrelated temporary name accepted")
	}
}
