package handlers

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// resolveCoreEngineBinary returns the core-engine-rust binary used by the real
// Rust relay test. A non-empty MTD_CORE_BIN is a prebuilt artifact handed in by
// the caller (validate-all.sh / tz-matrix-test.sh): it must be an executable
// regular file or the test fails; it is never ignored and never rebuilt.
// With MTD_CORE_BIN empty the test builds the binary itself via build().
func resolveCoreEngineBinary(rustDir, coreBin, cargoTargetDir string, build func(target string) ([]byte, error)) (path, skipReason string, err error) {
	if configured := strings.TrimSpace(coreBin); configured != "" {
		abs, absErr := filepath.Abs(configured)
		if absErr != nil {
			return "", "", fmt.Errorf("MTD_CORE_BIN %q: %w", configured, absErr)
		}
		info, statErr := os.Stat(abs)
		if statErr != nil {
			return "", "", fmt.Errorf("MTD_CORE_BIN %q is not usable: %w", abs, statErr)
		}
		if !info.Mode().IsRegular() {
			return "", "", fmt.Errorf("MTD_CORE_BIN %q is not a regular file", abs)
		}
		if info.Mode()&0o111 == 0 {
			return "", "", fmt.Errorf("MTD_CORE_BIN %q is not executable", abs)
		}
		return abs, "", nil
	}

	// Use the same artifact directory as an isolated prebuild. Cargo still
	// checks freshness before the test starts the real core binary.
	target := cargoTargetDir
	if !filepath.IsAbs(target) {
		if target == "" {
			target = "target"
		}
		target = filepath.Join(rustDir, target)
	}
	binPath := filepath.Join(target, "debug", "core-engine-rust")
	out, buildErr := build(target)
	if buildErr == nil {
		return binPath, "", nil
	}
	var notFound *exec.Error
	if errors.As(buildErr, &notFound) {
		if _, statErr := os.Stat(binPath); statErr != nil {
			return "", "core-engine-rust binary and cargo unavailable in this environment", nil
		}
		return binPath, "", nil
	}
	return "", "", fmt.Errorf("cargo build core-engine-rust failed: %w\n%s", buildErr, out)
}

func TestResolveCoreEngineBinaryUsesPrebuiltWithoutCargo(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "core-engine-rust")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A failing cargo on PATH proves the prebuilt path never invokes cargo.
	cargoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cargoDir, "cargo"), []byte("#!/bin/sh\nexit 97\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", cargoDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	calls := 0
	got, skip, err := resolveCoreEngineBinary(dir, " "+bin+" ", "", func(string) ([]byte, error) {
		calls++
		return nil, errors.New("must not build")
	})
	if err != nil || skip != "" || got != bin || calls != 0 {
		t.Fatalf("got=%q skip=%q err=%v calls=%d", got, skip, err, calls)
	}
}

func TestResolveCoreEngineBinaryRejectsInvalidPrebuilt(t *testing.T) {
	dir := t.TempDir()
	noExec := filepath.Join(dir, "noexec")
	if err := os.WriteFile(noExec, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"missing":   filepath.Join(dir, "missing"),
		"directory": dir,
		"not-exec":  noExec,
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			_, skip, err := resolveCoreEngineBinary(dir, path, "", func(string) ([]byte, error) {
				calls++
				return nil, nil
			})
			if err == nil || skip != "" || calls != 0 {
				t.Fatalf("expected hard error without fallback: skip=%q err=%v calls=%d", skip, err, calls)
			}
		})
	}
}

func TestResolveCoreEngineBinaryFallsBackToCargoBuild(t *testing.T) {
	rustDir := t.TempDir()
	var target string
	got, skip, err := resolveCoreEngineBinary(rustDir, "  ", "", func(tg string) ([]byte, error) {
		target = tg
		return nil, nil
	})
	want := filepath.Join(rustDir, "target", "debug", "core-engine-rust")
	if err != nil || skip != "" || got != want || target != filepath.Join(rustDir, "target") {
		t.Fatalf("got=%q skip=%q err=%v target=%q", got, skip, err, target)
	}
	_, _, err = resolveCoreEngineBinary(rustDir, "", "", func(string) ([]byte, error) {
		return []byte("boom"), errors.New("exit 101")
	})
	if err == nil {
		t.Fatal("cargo build failure must fail the test, not skip")
	}
}
