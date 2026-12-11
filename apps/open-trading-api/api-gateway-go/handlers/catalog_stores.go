package handlers

// AU-W-COST-F3: one mtime-cached store per data root for the KR and US masters.
// Portfolio classification and the watch-bot order schedule run per request;
// re-reading and re-parsing the ~7MB masters each time was the cost.

import (
	"errors"
	"os"
	"sync"
)

type catalogStores struct {
	kr      *symbolStore
	us      *usSymbolStore
	krBonds *krBondStore
	krFO    *krFOStore
	krELW   *krELWStore
	usFO    *usFOStore
}

var catalogStoreRegistry sync.Map // data root -> *catalogStores

func sharedCatalogStores(root string) *catalogStores {
	if stores, ok := catalogStoreRegistry.Load(root); ok {
		return stores.(*catalogStores)
	}
	stores, _ := catalogStoreRegistry.LoadOrStore(root, &catalogStores{
		kr:      &symbolStore{root: root},
		us:      newUSSymbolStore(root),
		krBonds: newKRBondStore(root),
		krFO:    newKRFOStore(root),
		krELW:   newKRELWStore(root),
		usFO:    newUSFOStore(root),
	})
	return stores.(*catalogStores)
}

var errCatalogNotCurrent = errors.New("master is not the current file")

// loadCurrent serves the cached list only when it was read from the current
// file: the search seed or a stale list kept after a read failure is not
// classification evidence.
func (s *symbolStore) loadCurrent() ([]Symbol, error) {
	list, err := s.load()
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.listState != "complete" {
		return nil, errCatalogNotCurrent
	}
	return list, nil
}

func (s *usSymbolStore) loadCurrent() []usSymbol {
	info, err := os.Stat(s.path())
	if err != nil {
		return nil
	}
	list := s.load()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cachedMtime != info.ModTime().UnixNano() {
		return nil
	}
	return list
}
