package handlers

// Read-only mtime-cached loaders for domestic bond and domestic futures/options
// catalogs written by core-engine-rust/src/master.rs. This file performs zero
// external HTTP calls and zero file writes.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type DomesticBondMaster struct {
	Code              string `json:"code"`
	Name              string `json:"name"`
	BondType          string `json:"bond_type"`
	BondClassCode     string `json:"bond_class_code"`
	InterestClassCode string `json:"interest_class_code"`
	ListedDate        string `json:"listed_date"`
	IssueDate         string `json:"issue_date"`
	MaturityDate      string `json:"maturity_date"`
}

type DomesticFOMaster struct {
	Code              string `json:"code"`
	StandardCode      string `json:"standard_code"`
	Name              string `json:"name"`
	FOSubtype         string `json:"fo_subtype"`
	OptionType        string `json:"option_type"`
	IsSpread          bool   `json:"is_spread"`
	StrikePrice       string `json:"strike_price"`
	ContractMonthCode string `json:"contract_month_code"`
	UnderlyingCode    string `json:"underlying_code"`
	UnderlyingName    string `json:"underlying_name"`
}

type krBondStore struct {
	root        string
	mu          sync.RWMutex
	cache       []DomesticBondMaster
	byCode      map[string]DomesticBondMaster
	cachedMtime int64
}

func newKRBondStore(root string) *krBondStore {
	return &krBondStore{root: root}
}

func (s *krBondStore) path() string {
	root := s.root
	if root == "" {
		root = "/app/data"
	}
	return filepath.Join(root, "shared", "catalog", "kr", "bonds.json")
}

// load returns cached bonds and whether the catalog file is collected/non-empty.
// Missing or unreadable files are never an error; they report collected=false.
func (s *krBondStore) load() ([]DomesticBondMaster, bool) {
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
	var list []DomesticBondMaster
	if err := json.Unmarshal(raw, &list); err != nil {
		return s.cache, len(s.cache) > 0
	}
	out := make([]DomesticBondMaster, 0, len(list))
	byCode := make(map[string]DomesticBondMaster, len(list))
	for _, row := range list {
		code := strings.ToUpper(strings.TrimSpace(row.Code))
		if code == "" {
			continue
		}
		row.Code = code
		row.Name = strings.TrimSpace(row.Name)
		out = append(out, row)
		if _, exists := byCode[code]; !exists {
			byCode[code] = row
		}
	}
	s.cache = out
	s.byCode = byCode
	s.cachedMtime = info.ModTime().UnixNano()
	return out, len(out) > 0
}

func (s *krBondStore) find(code string) (DomesticBondMaster, bool) {
	upper := strings.ToUpper(strings.TrimSpace(code))
	if upper == "" {
		return DomesticBondMaster{}, false
	}
	_, ok := s.load()
	if !ok {
		return DomesticBondMaster{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	row, found := s.byCode[upper]
	return row, found
}

type krFOStore struct {
	root        string
	mu          sync.RWMutex
	cache       []DomesticFOMaster
	byCode      map[string]DomesticFOMaster
	byStdCode   map[string]DomesticFOMaster
	cachedMtime int64
}

func newKRFOStore(root string) *krFOStore {
	return &krFOStore{root: root}
}

func (s *krFOStore) path() string {
	root := s.root
	if root == "" {
		root = "/app/data"
	}
	return filepath.Join(root, "shared", "catalog", "kr", "domestic-fo.json")
}

// load returns cached domestic FO contracts and whether the catalog file is collected/non-empty.
func (s *krFOStore) load() ([]DomesticFOMaster, bool) {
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
			s.byStdCode = nil
			s.cachedMtime = 0
			return nil, false
		}
		return s.cache, len(s.cache) > 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s.cache, len(s.cache) > 0
	}
	var list []DomesticFOMaster
	if err := json.Unmarshal(raw, &list); err != nil {
		return s.cache, len(s.cache) > 0
	}
	out := make([]DomesticFOMaster, 0, len(list))
	byCode := make(map[string]DomesticFOMaster, len(list))
	byStdCode := make(map[string]DomesticFOMaster, len(list))
	for _, row := range list {
		code := strings.ToUpper(strings.TrimSpace(row.Code))
		if code == "" {
			continue
		}
		row.Code = code
		row.StandardCode = strings.ToUpper(strings.TrimSpace(row.StandardCode))
		row.Name = strings.TrimSpace(row.Name)
		out = append(out, row)
		if _, exists := byCode[code]; !exists {
			byCode[code] = row
		}
		if row.StandardCode != "" {
			if _, exists := byStdCode[row.StandardCode]; !exists {
				byStdCode[row.StandardCode] = row
			}
		}
	}
	s.cache = out
	s.byCode = byCode
	s.byStdCode = byStdCode
	s.cachedMtime = info.ModTime().UnixNano()
	return out, len(out) > 0
}

func (s *krFOStore) find(code string) (DomesticFOMaster, bool) {
	upper := strings.ToUpper(strings.TrimSpace(code))
	if upper == "" {
		return DomesticFOMaster{}, false
	}
	_, ok := s.load()
	if !ok {
		return DomesticFOMaster{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if row, found := s.byCode[upper]; found {
		return row, true
	}
	row, found := s.byStdCode[upper]
	return row, found
}

func krFOProductLabel(row DomesticFOMaster) string {
	if strings.HasSuffix(row.FOSubtype, "_option") || strings.TrimSpace(row.OptionType) != "" {
		return "옵션"
	}
	return "선물"
}

// DomesticELWMaster mirrors core-engine-rust DomesticELWMasterRecord
// (elw.json, ST_ELW_CODE fixed-offset parse).
type DomesticELWMaster struct {
	Code            string   `json:"code"`
	StandardCode    string   `json:"standard_code"`
	Name            string   `json:"name"`
	OptionClassCode string   `json:"option_class_code"`
	KOBarrier       string   `json:"ko_barrier"`
	IsBasket        bool     `json:"is_basket"`
	UnderlyingCodes []string `json:"underlying_codes"`
	IssuerName      string   `json:"issuer_name"`
	IssuerCode      string   `json:"issuer_code"`
	StrikePrice     string   `json:"strike_price"`
	LastTradeDate   string   `json:"last_trade_date"`
	DaysRemaining   string   `json:"days_remaining"`
	RightType       string   `json:"right_type"`
	PaymentDate     string   `json:"payment_date"`
}

type krELWStore struct {
	root        string
	mu          sync.RWMutex
	cache       []DomesticELWMaster
	byCode      map[string]DomesticELWMaster
	byStdCode   map[string]DomesticELWMaster
	cachedMtime int64
}

func newKRELWStore(root string) *krELWStore {
	return &krELWStore{root: root}
}

func (s *krELWStore) path() string {
	root := s.root
	if root == "" {
		root = "/app/data"
	}
	return filepath.Join(root, "shared", "catalog", "kr", "elw.json")
}

// load returns cached ELW rows and whether elw.json is collected/non-empty.
// Read-only: no external HTTP and no file writes.
func (s *krELWStore) load() ([]DomesticELWMaster, bool) {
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
			s.byStdCode = nil
			s.cachedMtime = 0
			return nil, false
		}
		return s.cache, len(s.cache) > 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s.cache, len(s.cache) > 0
	}
	var list []DomesticELWMaster
	if err := json.Unmarshal(raw, &list); err != nil {
		return s.cache, len(s.cache) > 0
	}
	out := make([]DomesticELWMaster, 0, len(list))
	byCode := make(map[string]DomesticELWMaster, len(list))
	byStdCode := make(map[string]DomesticELWMaster, len(list))
	for _, row := range list {
		code := strings.ToUpper(strings.TrimSpace(row.Code))
		if code == "" {
			continue
		}
		row.Code = code
		row.StandardCode = strings.ToUpper(strings.TrimSpace(row.StandardCode))
		row.Name = strings.TrimSpace(row.Name)
		row.IssuerName = strings.TrimSpace(row.IssuerName)
		row.RightType = strings.ToUpper(strings.TrimSpace(row.RightType))
		row.OptionClassCode = strings.TrimSpace(row.OptionClassCode)
		out = append(out, row)
		if _, exists := byCode[code]; !exists {
			byCode[code] = row
		}
		if row.StandardCode != "" {
			if _, exists := byStdCode[row.StandardCode]; !exists {
				byStdCode[row.StandardCode] = row
			}
		}
	}
	s.cache = out
	s.byCode = byCode
	s.byStdCode = byStdCode
	s.cachedMtime = info.ModTime().UnixNano()
	return out, len(out) > 0
}

func (s *krELWStore) find(code string) (DomesticELWMaster, bool) {
	upper := strings.ToUpper(strings.TrimSpace(code))
	if upper == "" {
		return DomesticELWMaster{}, false
	}
	if _, ok := s.load(); !ok {
		return DomesticELWMaster{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if row, found := s.byCode[upper]; found {
		return row, true
	}
	row, found := s.byStdCode[upper]
	return row, found
}
