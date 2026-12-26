package handlers

// Read-only mtime-cached JSON array catalogs. The six product/symbol catalog
// stores share DATA_ROOT path resolution, os.Stat mtime invalidation,
// thread-safe caching, and JSON decode through diskJSONCatalog[T].

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	// keyFuncs build ordered O(1) indexes from the normalized catalog rows.
	keyFuncs   []func(T) string
	keyIndexes []map[string]T
	// after runs under the catalog write lock whenever cache is replaced/cleared.
	after func([]T)
	// keepCacheOnMissing keeps the previous cache when the file disappears.
	keepCacheOnMissing bool
}

func newDiskJSONCatalog[T any](root, relPath string, normalize func([]T) []T, keyFuncs ...func(T) string) *diskJSONCatalog[T] {
	return &diskJSONCatalog[T]{root: root, relPath: relPath, normalize: normalize, keyFuncs: keyFuncs}
}

func newNormalizedDiskJSONCatalog[T any](root, relPath string, clean func(*T) bool, keyFuncs ...func(T) string) *diskJSONCatalog[T] {
	return newDiskJSONCatalog(root, relPath, func(list []T) []T {
		out := make([]T, 0, len(list))
		for _, row := range list {
			if clean(&row) {
				out = append(out, row)
			}
		}
		return out
	}, keyFuncs...)
}

func catalogKey(raw string) string { return strings.ToUpper(strings.TrimSpace(raw)) }

func normalizeCatalogKeyField(key *string) bool {
	*key = catalogKey(*key)
	return *key != ""
}

func normalizeCatalogKeyAndName(key, name *string) bool {
	if !normalizeCatalogKeyField(key) {
		return false
	}
	*name = strings.TrimSpace(*name)
	return true
}

func (c *diskJSONCatalog[T]) rebuildIndexes(rows []T) {
	c.keyIndexes = make([]map[string]T, len(c.keyFuncs))
	for i, keyFunc := range c.keyFuncs {
		index := make(map[string]T, len(rows))
		for _, row := range rows {
			key := catalogKey(keyFunc(row))
			if key != "" {
				if _, exists := index[key]; !exists {
					index[key] = row
				}
			}
		}
		c.keyIndexes[i] = index
	}
}

func (c *diskJSONCatalog[T]) findByKey(raw string) (T, bool) {
	var zero T
	key := catalogKey(raw)
	if key == "" {
		return zero, false
	}
	if _, ok := c.load(); !ok {
		return zero, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, index := range c.keyIndexes {
		if row, found := index[key]; found {
			return row, true
		}
	}
	return zero, false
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
	info, statErr = os.Stat(path)
	if statErr == nil && info.ModTime().UnixNano() == c.cachedMtime && len(c.cache) > 0 {
		return c.cache, true
	}
	if statErr != nil {
		if os.IsNotExist(statErr) && !c.keepCacheOnMissing {
			c.cache = nil
			c.cachedMtime = 0
			c.rebuildIndexes(nil)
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
	c.rebuildIndexes(list)
	if c.after != nil {
		c.after(list)
	}
	return list, len(list) > 0
}
