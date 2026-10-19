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
	os.Chmod(path, 0640)
	if loadCredentialFiles(&cfg, root, nil) == nil {
		t.Fatal("0640 accepted")
	}
	os.Remove(path)
	os.Symlink("missing", path)
	if loadCredentialFiles(&cfg, root, nil) == nil {
		t.Fatal("symlink accepted")
	}
}
