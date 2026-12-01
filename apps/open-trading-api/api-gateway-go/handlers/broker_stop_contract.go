package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

type brokerStopSpec struct {
	Supported           bool     `json:"supported"`
	Status              string   `json:"status"`
	OrderTypeCode       string   `json:"order_type_code"`
	AllowedVenues       []string `json:"allowed_venues"`
	InitialDefaultVenue string   `json:"initial_default_venue"`
	OpenOrderTypeLabels []string `json:"open_order_type_labels"`
	RequiresTrigger     bool     `json:"requires_trigger_price"`
	RequiresLimit       bool     `json:"requires_limit_price"`
	RequiresOrgNo       bool     `json:"requires_org_no"`
}

var loadBrokerStopSpecs = sync.OnceValues(func() (map[string]brokerStopSpec, error) {
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), "broker-stop-contract.json"))
	if err != nil {
		return nil, err
	}
	var specs map[string]brokerStopSpec
	if err := json.Unmarshal(raw, &specs); err != nil {
		return nil, err
	}
	return specs, nil
})

func brokerStopSpecFor(provider, market string) brokerStopSpec {
	specs, err := loadBrokerStopSpecs()
	if err != nil {
		return brokerStopSpec{}
	}
	return specs[provider+"/"+market]
}

func (s brokerStopSpec) allowsVenue(venue string) bool {
	return s.Supported && slices.Contains(s.AllowedVenues, venue)
}

func (s brokerStopSpec) matchesOpenOrderType(label string) bool {
	return s.Supported && slices.Contains(s.OpenOrderTypeLabels, strings.TrimSpace(label))
}
