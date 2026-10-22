package handlers

// AU-W-COST-F1: watch-bot order cost schedule. The core cannot form an
// account_ref, so it names the executing broker and the gateway applies that
// broker's portfolio account pricing (account-type profile, user overrides,
// observed commission) exactly as the portfolio projection does. A broker with
// no portfolio account has nothing to override and uses the official default.
// Two accounts of one broker are ambiguous (409): the caller treats it as
// unknown. Symbols are classified from the same core-owned masters.

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	pricingmodel "github.com/koreainvestment/open-trading-api/api-gateway-go/pricing"
)

const maxOrderScheduleSymbols = 200

type orderScheduleItemDTO struct {
	Symbol         string                      `json:"symbol"`
	Status         string                      `json:"status"`
	Reason         string                      `json:"reason,omitempty"`
	ListingBoard   string                      `json:"listing_board,omitempty"`
	InstrumentType string                      `json:"instrument_type,omitempty"`
	Schedule       *pricingmodel.OrderSchedule `json:"schedule,omitempty"`
}

type orderScheduleDTO struct {
	Broker          string                 `json:"broker"`
	Market          string                 `json:"market"`
	AccountStatus   string                 `json:"account_status"`
	PricingRevision string                 `json:"pricing_revision"`
	CalculatedAt    string                 `json:"calculated_at"`
	Items           []orderScheduleItemDTO `json:"items"`
}

func getOrderSchedule(c *fiber.Ctx, deps *Deps) error {
	return getOrderScheduleAt(c, deps, time.Now().UTC())
}

func getOrderScheduleAt(c *fiber.Ctx, deps *Deps, calculatedAt time.Time) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	broker := strings.ToLower(strings.TrimSpace(c.Query("broker")))
	switch broker {
	case "kis", "kiwoom", "ls", "toss":
	default:
		return errJSON(c, fiber.StatusUnprocessableEntity, "broker is invalid")
	}
	market := strings.ToLower(strings.TrimSpace(c.Query("market")))
	if market != "kr" && market != "us" {
		return errJSON(c, fiber.StatusUnprocessableEntity, "market is invalid")
	}
	symbols := []string{}
	for _, raw := range strings.Split(c.Query("symbols"), ",") {
		if symbol := strings.TrimSpace(raw); symbol != "" {
			symbols = append(symbols, symbol)
		}
	}
	if len(symbols) == 0 || len(symbols) > maxOrderScheduleSymbols {
		return errJSON(c, fiber.StatusUnprocessableEntity, "symbols are invalid")
	}
	bundle, release, acquireErr := acquirePortfolioGeneration(c.UserContext(), deps)
	if acquireErr != nil || bundle.PricingContract == nil || bundle.PricingSettings == nil || bundle.Refresh == nil {
		return errJSON(c, fiber.StatusServiceUnavailable, "pricing runtime unavailable")
	}
	defer release()
	cache, found := bundle.Refresh.Latest()
	if !found {
		// Without the account list a saved override cannot be ruled out.
		return errJSON(c, fiber.StatusServiceUnavailable, "latest portfolio overview is unavailable")
	}
	matches := []portfoliomodel.Account{}
	for _, account := range cache.Overview.Accounts {
		if strings.EqualFold(account.Broker, broker) {
			matches = append(matches, account)
		}
	}
	if len(matches) > 1 {
		return errJSON(c, fiber.StatusConflict, "broker has more than one portfolio account")
	}
	for _, failure := range cache.Overview.Errors {
		// This broker's account read failed: its saved settings are unknown.
		if len(matches) == 0 && (failure.Broker == "" || strings.EqualFold(failure.Broker, broker)) {
			return errJSON(c, fiber.StatusServiceUnavailable, "portfolio account list is incomplete")
		}
	}
	contract := bundle.PricingContract
	result := orderScheduleDTO{Broker: broker, Market: strings.ToUpper(market), AccountStatus: "none", PricingRevision: contract.Revision(), CalculatedAt: calculatedAt.Format(time.RFC3339Nano), Items: []orderScheduleItemDTO{}}
	accountType := ""
	var observed *pricingmodel.ObservedCommissionRate
	if len(matches) == 1 {
		account := matches[0]
		bundle.PricingSettings.SetKnownAccountsPinned(knownAccountsFromRefresh(bundle.Refresh))
		resolved, _, err := bundle.PricingSettings.ResolvedContract(account.AccountRef)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, "pricing settings are unavailable")
		}
		revision, err := bundle.PricingSettings.Revision(account.AccountRef)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, "pricing revision is unavailable")
		}
		if overlay, _, err := bundle.PricingSettings.Read(account.AccountRef); err == nil && overlay.PricingProfile != nil {
			accountType = overlay.PricingProfile.AccountType
		}
		contract, observed = resolved, observedAccountCommission(account, market)
		result.AccountStatus, result.PricingRevision = "selected", revision
	}
	holdings := make([]portfoliomodel.Holding, len(symbols))
	for index, symbol := range symbols {
		holdings[index] = portfoliomodel.Holding{Market: market, Symbol: symbol}
	}
	enrichPortfolioHoldings(deps.DataRoot, holdings)
	for _, h := range holdings {
		item := orderScheduleItemDTO{Symbol: h.Symbol, Status: "unclassified", ListingBoard: h.ListingBoard, InstrumentType: h.InstrumentType}
		if h.InstrumentType == "" || (market == "kr" && h.ListingBoard == "") {
			item.Reason = firstNonEmptyString(h.ClassificationReason, "instrument_unclassified")
			result.Items = append(result.Items, item)
			continue
		}
		schedule := contract.OrderSchedule(pricingmodel.ScheduleInput{Broker: broker, Market: market, ListingBoard: h.ListingBoard, InstrumentType: h.InstrumentType, AccountType: accountType, CalculatedAt: calculatedAt, ObservedCommission: observed})
		item.Status, item.Schedule = "classified", &schedule
		result.Items = append(result.Items, item)
	}
	return c.JSON(successEnvelope("PRICING-ORDER-SCHEDULE", result))
}
