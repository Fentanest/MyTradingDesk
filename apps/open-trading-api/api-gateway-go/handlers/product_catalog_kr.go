package handlers

// Read-only mtime-cached loaders for domestic bond and domestic futures/options
// catalogs written by core-engine-rust/src/master.rs. This file performs zero
// external HTTP calls and zero file writes.

import (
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
	*diskJSONCatalog[DomesticBondMaster]
	indexMu sync.RWMutex
	byCode  map[string]DomesticBondMaster
}

func newKRBondStore(root string) *krBondStore {
	s := &krBondStore{}
	s.diskJSONCatalog = newDiskJSONCatalog(root, "shared/catalog/kr/bonds.json", func(list []DomesticBondMaster) []DomesticBondMaster {
		out := make([]DomesticBondMaster, 0, len(list))
		for _, row := range list {
			code := strings.ToUpper(strings.TrimSpace(row.Code))
			if code == "" {
				continue
			}
			row.Code = code
			row.Name = strings.TrimSpace(row.Name)
			out = append(out, row)
		}
		return out
	})
	s.diskJSONCatalog.after = s.rebuildIndex
	return s
}

func (s *krBondStore) rebuildIndex(rows []DomesticBondMaster) {
	var byCode map[string]DomesticBondMaster
	if rows != nil {
		byCode = make(map[string]DomesticBondMaster, len(rows))
		for _, row := range rows {
			if _, exists := byCode[row.Code]; !exists {
				byCode[row.Code] = row
			}
		}
	}
	s.indexMu.Lock()
	s.byCode = byCode
	s.indexMu.Unlock()
}

func (s *krBondStore) find(code string) (DomesticBondMaster, bool) {
	upper := strings.ToUpper(strings.TrimSpace(code))
	if upper == "" {
		return DomesticBondMaster{}, false
	}
	if _, ok := s.load(); !ok {
		return DomesticBondMaster{}, false
	}
	s.indexMu.RLock()
	defer s.indexMu.RUnlock()
	row, found := s.byCode[upper]
	return row, found
}

type krFOStore struct {
	*diskJSONCatalog[DomesticFOMaster]
	indexMu   sync.RWMutex
	byCode    map[string]DomesticFOMaster
	byStdCode map[string]DomesticFOMaster
}

func newKRFOStore(root string) *krFOStore {
	s := &krFOStore{}
	s.diskJSONCatalog = newDiskJSONCatalog(root, "shared/catalog/kr/domestic-fo.json", func(list []DomesticFOMaster) []DomesticFOMaster {
		out := make([]DomesticFOMaster, 0, len(list))
		for _, row := range list {
			code := strings.ToUpper(strings.TrimSpace(row.Code))
			if code == "" {
				continue
			}
			row.Code = code
			row.StandardCode = strings.ToUpper(strings.TrimSpace(row.StandardCode))
			row.Name = strings.TrimSpace(row.Name)
			out = append(out, row)
		}
		return out
	})
	s.diskJSONCatalog.after = s.rebuildIndex
	return s
}

func (s *krFOStore) rebuildIndex(rows []DomesticFOMaster) {
	var byCode, byStdCode map[string]DomesticFOMaster
	if rows != nil {
		byCode = make(map[string]DomesticFOMaster, len(rows))
		byStdCode = make(map[string]DomesticFOMaster, len(rows))
		for _, row := range rows {
			if _, exists := byCode[row.Code]; !exists {
				byCode[row.Code] = row
			}
			if row.StandardCode != "" {
				if _, exists := byStdCode[row.StandardCode]; !exists {
					byStdCode[row.StandardCode] = row
				}
			}
		}
	}
	s.indexMu.Lock()
	s.byCode, s.byStdCode = byCode, byStdCode
	s.indexMu.Unlock()
}

func (s *krFOStore) find(code string) (DomesticFOMaster, bool) {
	upper := strings.ToUpper(strings.TrimSpace(code))
	if upper == "" {
		return DomesticFOMaster{}, false
	}
	if _, ok := s.load(); !ok {
		return DomesticFOMaster{}, false
	}
	s.indexMu.RLock()
	defer s.indexMu.RUnlock()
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
	*diskJSONCatalog[DomesticELWMaster]
	indexMu   sync.RWMutex
	byCode    map[string]DomesticELWMaster
	byStdCode map[string]DomesticELWMaster
}

func newKRELWStore(root string) *krELWStore {
	s := &krELWStore{}
	s.diskJSONCatalog = newDiskJSONCatalog(root, "shared/catalog/kr/elw.json", func(list []DomesticELWMaster) []DomesticELWMaster {
		out := make([]DomesticELWMaster, 0, len(list))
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
		}
		return out
	})
	s.diskJSONCatalog.after = s.rebuildIndex
	return s
}

func (s *krELWStore) rebuildIndex(rows []DomesticELWMaster) {
	var byCode, byStdCode map[string]DomesticELWMaster
	if rows != nil {
		byCode = make(map[string]DomesticELWMaster, len(rows))
		byStdCode = make(map[string]DomesticELWMaster, len(rows))
		for _, row := range rows {
			if _, exists := byCode[row.Code]; !exists {
				byCode[row.Code] = row
			}
			if row.StandardCode != "" {
				if _, exists := byStdCode[row.StandardCode]; !exists {
					byStdCode[row.StandardCode] = row
				}
			}
		}
	}
	s.indexMu.Lock()
	s.byCode, s.byStdCode = byCode, byStdCode
	s.indexMu.Unlock()
}

func (s *krELWStore) find(code string) (DomesticELWMaster, bool) {
	upper := strings.ToUpper(strings.TrimSpace(code))
	if upper == "" {
		return DomesticELWMaster{}, false
	}
	if _, ok := s.load(); !ok {
		return DomesticELWMaster{}, false
	}
	s.indexMu.RLock()
	defer s.indexMu.RUnlock()
	if row, found := s.byCode[upper]; found {
		return row, true
	}
	row, found := s.byStdCode[upper]
	return row, found
}
