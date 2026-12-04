package brokerauth

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTokenCacheDiscardsExpiredAndExplicitlyInvalidatedTokens(t *testing.T) {
	dir := t.TempDir()
	const file = "fixture.json"
	cache := NewTokenCache(dir, file)
	if err := cache.Store("app", "secret", "expired", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	cache = NewTokenCache(dir, file)
	if token, err := cache.Load("app", "secret"); err != nil || token != "" {
		t.Fatal("expired token was restored")
	}
	if _, err := os.Stat(filepath.Join(dir, file)); !os.IsNotExist(err) {
		t.Fatal("expired cache file was retained")
	}
	if err := cache.Store("app", "secret", "replacement", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := cache.InvalidateIf("expired"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
		t.Fatal("stale response removed the replacement cache file")
	}
	if err := cache.InvalidateIf("replacement"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, file)); !os.IsNotExist(err) {
		t.Fatal("invalidated cache file was retained")
	}
}
