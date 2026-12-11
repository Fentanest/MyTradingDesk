package handlers

// Read-only mtime-cached loader for the overseas futures catalog written by
// core-engine-rust/src/us_fo_master.rs (LS o3101). This file performs zero
// external HTTP calls and zero file writes.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type OverseasFOMaster struct {
	Symbol            string `json:"symbol"`
	Name              string `json:"name"`
	UnderlyingCode    string `json:"underlying_code"`
	UnderlyingName    string `json:"underlying_name"`
	Exchange          string `json:"exchange"`
	ExchangeName      string `json:"exchange_name"`
	Currency          string `json:"currency"`
	TickSize          string `json:"tick_size"`
	TickValue         string `json:"tick_value"`
	Multiplier        string `json:"multiplier"`
	ContractYear      string `json:"contract_year"`
	ContractMonth     string `json:"contract_month"`
	SettlementPrice   string `json:"settlement_price"`
	TradeStartKST     string `json:"trade_start_kst"`
	TradeEndKST       string `json:"trade_end_kst"`
	InitialMargin     string `json:"initial_margin"`
	MaintenanceMargin string `json:"maintenance_margin"`
	SeqNo             int    `json:"seq_no,omitempty"`
}

type usFOStore struct {
	root        string
	mu          sync.RWMutex
	cache       []OverseasFOMaster
	byCode      map[string]OverseasFOMaster
	cachedMtime int64
}

func newUSFOStore(root string) *usFOStore {
	return &usFOStore{root: root}
}

func (s *usFOStore) path() string {
	root := s.root
	if root == "" {
		root = "/app/data"
	}
	return filepath.Join(root, "shared", "catalog", "us", "overseas-fo.json")
}

// load returns cached overseas futures and whether the catalog file is collected/non-empty.
// Missing or unreadable files are never an error; a corrupt file keeps the last good cache.
func (s *usFOStore) load() ([]OverseasFOMaster, bool) {
	path := s.path()
	info, statErr := os.Stat(path)

	s.mu.RLock()
	cachedMtime := s.cachedMtime
	cached := s.cache
	s.mu.RUnlock()

	if statErr == nil && info.ModTime().UnixNano() == cachedMtime && len(cached) > 0 {
		return cached, true
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if statErr != nil {
		if os.IsNotExist(statErr) {
			s.cache = nil
			s.byCode = nil
			s.cachedMtime = 0
			return nil, false
		}
		return s.cache, len(s.cache) > 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s.cache, len(s.cache) > 0
	}
	var list []OverseasFOMaster
	if err := json.Unmarshal(raw, &list); err != nil {
		return s.cache, len(s.cache) > 0
	}
	out := make([]OverseasFOMaster, 0, len(list))
	byCode := make(map[string]OverseasFOMaster, len(list))
	for _, row := range list {
		symbol := strings.ToUpper(strings.TrimSpace(row.Symbol))
		if symbol == "" {
			continue
		}
		row.Symbol = symbol
		row.Name = strings.TrimSpace(row.Name)
		out = append(out, row)
		if _, exists := byCode[symbol]; !exists {
			byCode[symbol] = row
		}
	}
	s.cache = out
	s.byCode = byCode
	s.cachedMtime = info.ModTime().UnixNano()
	return out, len(out) > 0
}

func (s *usFOStore) find(symbol string) (OverseasFOMaster, bool) {
	upper := strings.ToUpper(strings.TrimSpace(symbol))
	if upper == "" {
		return OverseasFOMaster{}, false
	}
	if _, ok := s.load(); !ok {
		return OverseasFOMaster{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	row, found := s.byCode[upper]
	return row, found
}
