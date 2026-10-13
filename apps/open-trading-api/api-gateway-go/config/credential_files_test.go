package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCredentialForTest(t *testing.T, root, name, value string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte(value), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCredentialFilesLoadOnlyExactOwnerFiles(t *testing.T) {
	root := t.TempDir()
	writeCredentialForTest(t, root, "kis-prod-app", "app\n", 0o600)
	writeCredentialForTest(t, root, "kis-prod-sec", "sec\n", 0o600)
	cfg := &Config{}
	if err := loadCredentialFiles(cfg, root, []string{"kis-prod-app", "kis-prod-sec"}); err != nil {
		t.Fatal(err)
	}
	if cfg.MyApp != "app" || cfg.MySec != "sec" {
		t.Fatalf("secret files not loaded into config: %+v", cfg)
	}
}

func TestCredentialFilesRejectSymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	writeCredentialForTest(t, filepath.Dir(target), filepath.Base(target), "secret", 0o600)
	if err := os.Symlink(target, filepath.Join(root, "kis-prod-app")); err != nil {
		t.Fatal(err)
	}
	if err := loadCredentialFiles(&Config{}, root, nil); err == nil || !strings.Contains(err.Error(), "safely") {
		t.Fatalf("symlink error = %v", err)
	}
}

func TestCredentialFilesRejectLoosePermissions(t *testing.T) {
	root := t.TempDir()
	writeCredentialForTest(t, root, "kis-prod-app", "secret", 0o644)
	if err := loadCredentialFiles(&Config{}, root, nil); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatalf("permission error = %v", err)
	}
}

func TestCredentialFilesRejectMissingRequiredFile(t *testing.T) {
	root := t.TempDir()
	if err := loadCredentialFiles(&Config{}, root, []string{"kis-prod-app"}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing-file error = %v", err)
	}
}

func TestCredentialFilesRejectUnknownFilename(t *testing.T) {
	root := t.TempDir()
	writeCredentialForTest(t, root, "surprise", "secret", 0o600)
	if err := loadCredentialFiles(&Config{}, root, nil); err == nil || !strings.Contains(err.Error(), "unallowlisted") {
		t.Fatalf("allowlist error = %v", err)
	}
}

func TestWTSRejectsAdditionalKISInputs(t *testing.T) {
	t.Setenv("KIS_PROD_APP", "prod")
	t.Setenv("KIS_PROD_SEC", "sec")
	t.Setenv("KIS_WS_APP_2", "obsolete-extra")
	t.Setenv("KIS_WS_SEC_2", "obsolete-secret")
	var cfg Config
	applyEnvOverrides(&cfg)
	key, sec, err := cfg.CredsFor("prod")
	if err != nil || key != "prod" || sec != "sec" {
		t.Fatal("PROD credentials changed")
	}
	for _, name := range []string{"kis-ws-app-2", "kis-ws-sec-2"} {
		dir := t.TempDir()
		writeCredentialForTest(t, dir, name, "obsolete-fixture", 0o600)
		if err := loadCredentialFiles(&cfg, dir, nil); err == nil || !strings.Contains(err.Error(), "unallowlisted") {
			t.Fatalf("obsolete owner file accepted: %v", err)
		}
	}
}
