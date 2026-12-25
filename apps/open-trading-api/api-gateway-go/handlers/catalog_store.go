package handlers

// Read-only mtime-cached JSON array catalogs. The six product/symbol catalog
// stores share DATA_ROOT path resolution, os.Stat mtime invalidation,
// thread-safe caching, and JSON decode through diskJSONCatalog[T].

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

type diskJSONCatalog[T any] struct {
	root        string
	relPath     string
	mu          sync.RWMutex
	cache       []T
	cachedMtime int64
	// normalize filters and canonicalizes decoded rows before caching.
	normalize func([]T) []T
	// after runs under the catalog write lock whenever cache is replaced/cleared.
	after func([]T)
	// keepCacheOnMissing keeps the previous cache when the file disappears.
	keepCacheOnMissing bool
}

func newDiskJSONCatalog[T any](root, relPath string, normalize func([]T) []T) *diskJSONCatalog[T] {
	return &diskJSONCatalog[T]{root: root, relPath: relPath, normalize: normalize}
}

// path resolves the catalog path under DATA_ROOT (default /app/data).
func (c *diskJSONCatalog[T]) path() string {
	root := c.root
	if root == "" {
		root = "/app/data"
	}
	return filepath.Join(root, filepath.FromSlash(c.relPath))
}

func (c *diskJSONCatalog[T]) readRows(path string, info os.FileInfo) ([]T, int64, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	var list []T
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, 0, err
	}
	if c.normalize != nil {
		list = c.normalize(list)
	}
	return list, info.ModTime().UnixNano(), nil
}

// load returns cached rows and whether the file has non-empty collected rows.
// Missing files clear the cache unless keepCacheOnMissing is set; read/decode
// failures keep the last good cache.
func (c *diskJSONCatalog[T]) load() ([]T, bool) {
	path := c.path()
	info, statErr := os.Stat(path)

	c.mu.RLock()
	cachedMtime := c.cachedMtime
	cached := c.cache
	c.mu.RUnlock()

	if statErr == nil && info.ModTime().UnixNano() == cachedMtime && len(cached) > 0 {
		return cached, true
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if statErr != nil {
		if os.IsNotExist(statErr) && !c.keepCacheOnMissing {
			c.cache = nil
			c.cachedMtime = 0
			if c.after != nil {
				c.after(nil)
			}
			return nil, false
		}
		return c.cache, len(c.cache) > 0
	}
	list, mtime, err := c.readRows(path, info)
	if err != nil {
		return c.cache, len(c.cache) > 0
	}
	c.cache = list
	c.cachedMtime = mtime
	if c.after != nil {
		c.after(list)
	}
	return list, len(list) > 0
}
