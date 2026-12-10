package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRotationCLIRejectsUnsafePathsModesAndSelectors(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "data")
	credentials := filepath.Join(root, "secrets")
	if err := os.MkdirAll(filepath.Join(dataRoot, "portfolio"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(credentials, 0o700); err != nil {
		t.Fatal(err)
	}
	insidePortfolio := filepath.Join(dataRoot, "portfolio", "new-key")
	if err := os.WriteFile(insidePortfolio, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validatePaths(options{dataRoot: dataRoot, newKeyFile: insidePortfolio}); err == nil {
		t.Fatal("key file inside the portfolio root was accepted")
	}
	insideCredentials := filepath.Join(credentials, "out-report.json")
	if err := validatePaths(options{dataRoot: dataRoot, credentialsDir: credentials, outReport: insideCredentials}); err == nil {
		t.Fatal("report inside the credential directory was accepted")
	}

	unsafeMode := filepath.Join(root, "unsafe-key")
	if err := os.WriteFile(unsafeMode, []byte("rotation-cli-fixture-key-0000000000"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readKeyFile(unsafeMode); err == nil {
		t.Fatal("0699/0644 key file was accepted")
	}
	short := filepath.Join(root, "short-key")
	if err := os.WriteFile(short, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readKeyFile(short); err == nil {
		t.Fatal("short key was accepted")
	}
	target := filepath.Join(root, "target-key")
	if err := os.WriteFile(target, []byte("rotation-cli-fixture-key-0000000000"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link-key")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readKeyFile(link); err == nil {
		t.Fatal("symlinked key was accepted")
	}
	if _, err := resolveKeySelector("bad/selector"); err == nil {
		t.Fatal("invalid key selector was accepted")
	}
	selector, err := resolveKeySelector("")
	if err != nil || !keySelectorPattern.MatchString(selector) {
		t.Fatalf("default selector=%q err=%v", selector, err)
	}
}
