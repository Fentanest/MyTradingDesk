package pricing

// AU-W-COST-F1: per-order charge schedule for the watch-bot. It applies the
// resolver's row selection and precedence (account overlay > observed broker
// rate > official default) but returns the applicable charge fields, so the
// core prices each fill with the same rate·cap·rounding order. Holding-level
// observed totals do not apply to new orders. Unknown stays unavailable.

import (
	"strings"
	"time"
)

type ScheduleInput struct {
	Broker             string
	Market             string
	ListingBoard       string
	InstrumentType     string
	AccountType        string
	CalculatedAt       time.Time
	ObservedCommission *ObservedCommissionRate
	// AU-W-COST-F4: confirmed exempt ETF -> no pending fund tax.
	FundTaxExempt bool
}

type ScheduledCharge struct {
	ComponentID string        `json:"component_id"`
	Status      string        `json:"status"`
	Source      string        `json:"source,omitempty"`
	Charge      *ChargeFields `json:"charge,omitempty"`
}

type OrderSchedule struct {
	// Commission by execution venue: KRX/NXT for KR, "any" for US.
	Commission  map[string]ScheduledCharge `json:"commission"`
	SellStatus  string                     `json:"sell_status"`
	SellReason  string                     `json:"sell_reason,omitempty"`
	SellCharges []ScheduledCharge          `json:"sell_charges"`
}

func (contract *Contract) OrderSchedule(input ScheduleInput) OrderSchedule {
	input.Market = strings.ToUpper(strings.TrimSpace(input.Market))
	input.Broker = strings.ToLower(strings.TrimSpace(input.Broker))
	if input.Broker == "kis" && input.Market == "KR" && (input.AccountType == "" || input.AccountType == "any" || input.AccountType == "unknown") {
		input.AccountType = "bankis_direct"
	}
	venues := []string{"any"}
	if input.Market == "KR" {
		venues = []string{"KRX", "NXT"}
		if RequiresFundTaxType(input.Market, input.InstrumentType) {
			venues = []string{"KRX"}
		}
	}
	schedule := OrderSchedule{Commission: map[string]ScheduledCharge{}, SellCharges: []ScheduledCharge{}}
	for _, venue := range venues {
		schedule.Commission[venue] = contract.scheduledCommission(input, venue)
	}
	contract.scheduleSellCharges(input, &schedule)
	return schedule
}

func (contract *Contract) scheduledCommission(input ScheduleInput, venue string) ScheduledCharge {
	unavailable := ScheduledCharge{ComponentID: "broker_commission", Status: "unavailable"}
	date, err := marketDate(input.CalculatedAt, input.Market)
	if err != nil {
		return unavailable
	}
	for _, row := range contract.BrokerPricing {
		if !axisMatches(row.Broker, input.Broker) || !axisMatches(row.Market, input.Market) ||
			!axisMatches(row.ExecutionVenue, venue) || !axisMatches(row.InstrumentType, input.InstrumentType) ||
			!axisMatches(row.AccountType, input.AccountType) || !axisMatches(row.Side, "sell") || !activeOn(row.ChargeFields, date) {
			continue
		}
		if !row.ResolverEligible {
			return unavailable
		}
		source := sourceFor(row.Resolution)
		fields := row.ChargeFields
		if source != "overlay" && observedCommissionApplies(input.ObservedCommission, input.Market, input.CalculatedAt) {
			fields = withObservedRate(fields, input.ObservedCommission.Rate)
			return ScheduledCharge{ComponentID: "broker_commission", Status: "observed", Source: "broker", Charge: &fields}
		}
		return ScheduledCharge{ComponentID: "broker_commission", Status: "resolved", Source: source, Charge: &fields}
	}
	return unavailable
}

func (contract *Contract) scheduleSellCharges(input ScheduleInput, schedule *OrderSchedule) {
	resolveInput := ResolveInput{Market: input.Market, ListingBoard: input.ListingBoard, InstrumentType: input.InstrumentType, Side: "sell", CalculatedAt: input.CalculatedAt}
	expected := contract.expectedMarketComponents(resolveInput)
	if len(expected) == 0 {
		schedule.SellStatus, schedule.SellReason = "unavailable", "component_unavailable"
		return
	}
	matched := map[string]MarketChargeRow{}
	for _, row := range contract.matchMarketRows(resolveInput, true) {
		matched[row.ComponentID] = row
	}
	schedule.SellStatus = "available"
	for _, componentID := range expected {
		if DefaultChargeNotApplicable(input.Broker, componentID) {
			schedule.SellCharges = append(schedule.SellCharges, ScheduledCharge{ComponentID: componentID, Status: "not_applicable", Source: "default"})
			continue
		}
		row, ok := matched[componentID]
		if !ok {
			if estimate, found := contract.estimatedMarketRow(resolveInput, componentID); found {
				fields := estimate.ChargeFields
				schedule.SellCharges = append(schedule.SellCharges, ScheduledCharge{ComponentID: componentID, Status: "estimated", Source: "default", Charge: &fields})
				continue
			}
			schedule.SellCharges = append(schedule.SellCharges, ScheduledCharge{ComponentID: componentID, Status: "unavailable"})
			schedule.SellStatus, schedule.SellReason = "unavailable", "component_unavailable"
			continue
		}
		status := "resolved"
		if row.Applicability == "not_applicable" {
			status = "not_applicable"
		}
		fields := row.ChargeFields
		schedule.SellCharges = append(schedule.SellCharges, ScheduledCharge{ComponentID: componentID, Status: status, Source: sourceFor(row.Resolution), Charge: &fields})
	}
	// A transaction-tax exemption cannot establish fund income-tax treatment.
	if schedule.SellStatus == "available" && RequiresFundTaxType(input.Market, input.InstrumentType) && !input.FundTaxExempt {
		schedule.SellCharges = append(schedule.SellCharges, ScheduledCharge{ComponentID: "kr_fund_tax", Status: "unavailable"})
		schedule.SellStatus, schedule.SellReason = "partial", "fund_tax_type_unavailable"
	}
}
