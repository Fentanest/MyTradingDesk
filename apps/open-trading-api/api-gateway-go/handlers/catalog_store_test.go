package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type testCatalogRow struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

func TestDiskJSONCatalogMtimeCacheMissingCorrupt(t *testing.T) {
	root := t.TempDir()
	normalized := 0
	c := newDiskJSONCatalog(root, "shared/catalog/test.json", func(rows []testCatalogRow) []testCatalogRow {
		normalized++
		out := make([]testCatalogRow, 0, len(rows))
		for _, row := range rows {
			row.Code = strings.ToUpper(strings.TrimSpace(row.Code))
			if row.Code != "" {
				out = append(out, row)
			}
		}
		return out
	})
	path := c.path()
	if path != filepath.Join(root, "shared", "catalog", "test.json") {
		t.Fatalf("path = %q", path)
	}
	if rows, ok := c.load(); ok || rows != nil {
		t.Fatalf("missing catalog = %v %#v", ok, rows)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	first, _ := json.Marshal([]testCatalogRow{{Code: " abc "}, {Code: ""}})
	if err := os.WriteFile(path, first, 0o640); err != nil {
		t.Fatal(err)
	}
	rows, ok := c.load()
	if !ok || len(rows) != 1 || rows[0].Code != "ABC" {
		t.Fatalf("load = %v %#v", ok, rows)
	}
	// Same mtime must keep the cached rows.
	info, _ := os.Stat(path)
	second, _ := json.Marshal([]testCatalogRow{{Code: "ABC"}, {Code: "DEF"}})
	if err := os.WriteFile(path, second, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if rows, ok := c.load(); !ok || len(rows) != 1 {
		t.Fatalf("same mtime should hit cache: %v %#v", ok, rows)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	if rows, ok := c.load(); !ok || len(rows) != 2 {
		t.Fatalf("mtime change should reload: %v %#v", ok, rows)
	}
	// Corrupt JSON keeps the last good cache.
	if err := os.WriteFile(path, []byte("{bad"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, future.Add(2*time.Second), future.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if rows, ok := c.load(); !ok || len(rows) != 2 {
		t.Fatalf("corrupt must keep cache: %v %#v", ok, rows)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if rows, ok := c.load(); ok || rows != nil {
		t.Fatalf("delete must clear cache: %v %#v", ok, rows)
	}
}

func TestDiskJSONCatalogKeepCacheOnMissingAndAfterHook(t *testing.T) {
	root := t.TempDir()
	c := newDiskJSONCatalog[testCatalogRow](root, "shared/catalog/keep.json", nil)
	c.keepCacheOnMissing = true
	var snaps [][]testCatalogRow
	c.after = func(rows []testCatalogRow) { snaps = append(snaps, rows) }
	path := c.path()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`[{"code":"X"}]`), 0o640); err != nil {
		t.Fatal(err)
	}
	if rows, ok := c.load(); !ok || len(rows) != 1 {
		t.Fatalf("load = %v %#v", ok, rows)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if rows, ok := c.load(); !ok || len(rows) != 1 || rows[0].Code != "X" {
		t.Fatalf("keepCacheOnMissing = %v %#v", ok, rows)
	}
	if len(snaps) != 1 {
		t.Fatalf("after hook calls = %d, want 1", len(snaps))
	}
}

func TestDiskJSONCatalogConcurrentLoad(t *testing.T) {
	root := t.TempDir()
	c := newDiskJSONCatalog[testCatalogRow](root, "shared/catalog/c.json", nil)
	path := c.path()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`[{"code":"A"}]`), 0o640); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rows, ok := c.load(); !ok || len(rows) != 1 {
				t.Errorf("concurrent load = %v %#v", ok, rows)
			}
		}()
	}
	wg.Wait()
}
