package config

// Owner-specific broker credential files are loaded directly into Config at
// startup. Exact filenames, O_NOFOLLOW, regular-file type, and owner-managed
// 0600/0640 modes form
// the boundary; a whole .env mount and copying secrets into os.Environ were
// rejected because both expose unrelated credentials through /proc.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/fentanest/mytradingdesk/pkg/svckit/fsutil"
)

type credentialSetter func(*Config, string)

var credentialFileAllowlist = map[string]credentialSetter{
	// Finnhub is deliberately read by the calendar collector at collection time.
	// A missing or unreadable optional key must isolate that provider instead of
	// making gateway startup fail.
	"toss-web-session":         func(c *Config, v string) { c.TossWebSession = v },
	"finnhub-api-key":          func(_ *Config, _ string) {},
	"kis-prod-app":             func(c *Config, v string) { c.MyApp = v },
	"kis-prod-sec":             func(c *Config, v string) { c.MySec = v },
	"kis-hts-id":               func(c *Config, v string) { c.MyHtsId = v },
	"kis-prod-account":         func(c *Config, v string) { c.MyAcctStock = v },
	"kis-prod-future-account":  func(c *Config, v string) { c.MyAcctFuture = v },
	"kis-user-agent":           func(c *Config, v string) { c.MyAgent = v },
	"kis-token":                func(c *Config, v string) { c.MyToken = v },
	"kiwoom-prod-app-key":      func(c *Config, v string) { c.KiwoomProdApp = v },
	"kiwoom-prod-secret-key":   func(c *Config, v string) { c.KiwoomProdSec = v },
	"kiwoom-prod-account":      func(c *Config, v string) { c.KiwoomProdAccount = v },
	"ls-prod-account":          func(c *Config, v string) { c.LSProdAccount = v },
	"ls-prod-account-password": func(c *Config, v string) { c.LSProdAccountPassword = v },
	"tossinvest-prod-app-key":  func(c *Config, v string) { c.TossProdAppKey = v },
	"tossinvest-prod-secret-key": func(c *Config, v string) {
		c.TossProdSecretKey = v
	},
	// These two files are consumed by their dedicated startup-only controls.
	// Keeping them in this directory's allowlist lets the directory itself stay
	// closed to arbitrary filenames without duplicating their contents here.
	"operator-token":             func(_ *Config, _ string) {},
	"portfolio-account-hmac-key": func(_ *Config, _ string) {},
}

var deferredCredentialFiles = map[string]bool{
	"finnhub-api-key": true,
}

func parseRequiredCredentialFiles(raw string) ([]string, error) {
	seen := map[string]bool{}
	for _, item := range strings.Split(raw, ",") {
		name := strings.TrimSpace(item)
		if name == "" {
			continue
		}
		if _, ok := credentialFileAllowlist[name]; !ok {
			return nil, fmt.Errorf("credential filename is not allowlisted: %s", name)
		}
		seen[name] = true
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

func readCredentialFile(root, name string) (string, error) {
	path := filepath.Join(root, name)
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", fmt.Errorf("open credential file safely %s: %w", name, err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("stat credential file %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("credential file is not regular: %s", name)
	}
	if name == "toss-web-session" && info.Mode().Perm() != 0o600 {
		return "", fmt.Errorf("toss web session mode must be 0600")
	}
	if perm := info.Mode().Perm(); perm != 0o600 && perm != 0o640 {
		return "", fmt.Errorf("credential file mode must be 0600 or 0640: %s", name)
	}
	payload, err := io.ReadAll(io.LimitReader(file, 65_537))
	if err != nil {
		return "", fmt.Errorf("read credential file %s: %w", name, err)
	}
	if len(payload) > 65_536 {
		return "", fmt.Errorf("credential file is too large: %s", name)
	}
	value := strings.TrimRight(string(payload), "\r\n")
	if value == "" {
		return "", fmt.Errorf("credential file is empty: %s", name)
	}
	return value, nil
}

func loadCredentialFiles(cfg *Config, root string, required []string) error {
	info, err := os.Lstat(root)
	if err != nil {
		return fmt.Errorf("credential directory unavailable: %w", err)
	}
	if fsutil.RejectSymlink(root) != nil || !info.IsDir() {
		return fmt.Errorf("credential directory is not a real directory: %s", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("read credential directory: %w", err)
	}
	present := map[string]bool{}
	cfg.TossWebSession = ""
	cfg.TossWebSessionError = false
	for _, entry := range entries {
		name := entry.Name()
		// Only the login writer's exact temporary-name family is isolated.
		if suffix, ok := strings.CutPrefix(name, ".toss-web-session.tmp-"); ok && suffix != "" && strings.Trim(suffix, "0123456789") == "" {
			cfg.TossWebSessionError = true
			continue
		}
		setter, ok := credentialFileAllowlist[name]
		if !ok {
			return fmt.Errorf("credential directory contains an unallowlisted filename: %s", name)
		}
		if deferredCredentialFiles[name] {
			present[name] = true
			continue
		}
		value, err := readCredentialFile(root, name)
		if name == "toss-web-session" && err != nil {
			cfg.TossWebSessionError = true
			present[name] = true
			continue
		}
		if err != nil {
			return err
		}
		setter(cfg, value)
		present[name] = true
	}
	if cfg.TossWebSessionError {
		cfg.TossWebSession = ""
	}
	for _, name := range required {
		if !present[name] {
			return fmt.Errorf("required credential file is missing: %s", name)
		}
	}
	return nil
}

// LoadCredentialDirOnly loads only the allowlisted owner secret files under root
// into a fresh Config. It deliberately never calls loadDotEnv or reads
// os.Environ for secrets, so the offline key-rotation CLI cannot mix ambient
// credentials into account identity collection.
func LoadCredentialDirOnly(root string) (*Config, error) {
	cfg := &Config{MyProd: "01", KiwoomProductCode: "01"}
	if err := loadCredentialFiles(cfg, root, nil); err != nil {
		return nil, err
	}
	if value := strings.TrimSpace(os.Getenv("KIS_PRODUCT_CODE")); value != "" {
		cfg.MyProd = value
	}
	if value := strings.TrimSpace(os.Getenv("KIWOOM_PRODUCT_CODE")); value != "" {
		cfg.KiwoomProductCode = value
	}
	return cfg, nil
}

// ReadDeferredCredential reads an allowlisted optional owner secret without
// copying it into Config or os.Environ. Only dedicated collectors may use this
// boundary; startup intentionally validates the directory name but not the
// optional file contents so a provider-specific fault stays isolated.
func ReadDeferredCredential(root, name string) (string, error) {
	if !deferredCredentialFiles[name] {
		return "", fmt.Errorf("credential filename is not deferred: %s", name)
	}
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("credential directory is not configured")
	}
	return readCredentialFile(root, name)
}
