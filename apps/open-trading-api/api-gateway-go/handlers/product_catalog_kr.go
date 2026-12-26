package handlers

// Read-only mtime-cached loaders for domestic bond and domestic futures/options
// catalogs written by core-engine-rust/src/master.rs. This file performs zero
// external HTTP calls and zero file writes.

import (
	"strings"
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
	}, func(row DomesticBondMaster) string { return row.Code })
	return s
}

func (s *krBondStore) find(code string) (DomesticBondMaster, bool) {
	return s.findByKey(code)
}

type krFOStore struct {
	*diskJSONCatalog[DomesticFOMaster]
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
	}, func(row DomesticFOMaster) string { return row.Code }, func(row DomesticFOMaster) string { return row.StandardCode })
	return s
}

func (s *krFOStore) find(code string) (DomesticFOMaster, bool) {
	return s.findByKey(code)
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
	}, func(row DomesticELWMaster) string { return row.Code }, func(row DomesticELWMaster) string { return row.StandardCode })
	return s
}

func (s *krELWStore) find(code string) (DomesticELWMaster, bool) {
	return s.findByKey(code)
}
