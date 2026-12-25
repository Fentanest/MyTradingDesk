package handlers

// Read-only mtime-cached loader for the overseas futures catalog written by
// core-engine-rust/src/us_fo_master.rs (LS o3101). This file performs zero
// external HTTP calls and zero file writes.

import (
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
	*diskJSONCatalog[OverseasFOMaster]
	indexMu sync.RWMutex
	byCode  map[string]OverseasFOMaster
}

func newUSFOStore(root string) *usFOStore {
	s := &usFOStore{}
	s.diskJSONCatalog = newDiskJSONCatalog(root, "shared/catalog/us/overseas-fo.json", func(list []OverseasFOMaster) []OverseasFOMaster {
		out := make([]OverseasFOMaster, 0, len(list))
		for _, row := range list {
			symbol := strings.ToUpper(strings.TrimSpace(row.Symbol))
			if symbol == "" {
				continue
			}
			row.Symbol = symbol
			row.Name = strings.TrimSpace(row.Name)
			out = append(out, row)
		}
		return out
	})
	s.diskJSONCatalog.after = func(rows []OverseasFOMaster) {
		var byCode map[string]OverseasFOMaster
		if rows != nil {
			byCode = make(map[string]OverseasFOMaster, len(rows))
			for _, row := range rows {
				if _, exists := byCode[row.Symbol]; !exists {
					byCode[row.Symbol] = row
				}
			}
		}
		s.indexMu.Lock()
		s.byCode = byCode
		s.indexMu.Unlock()
	}
	return s
}

func (s *usFOStore) find(symbol string) (OverseasFOMaster, bool) {
	upper := strings.ToUpper(strings.TrimSpace(symbol))
	if upper == "" {
		return OverseasFOMaster{}, false
	}
	if _, ok := s.load(); !ok {
		return OverseasFOMaster{}, false
	}
	s.indexMu.RLock()
	defer s.indexMu.RUnlock()
	row, found := s.byCode[upper]
	return row, found
}
