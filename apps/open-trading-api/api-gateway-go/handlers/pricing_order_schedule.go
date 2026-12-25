package handlers

// AU-W-COST-F1: watch-bot order cost schedule. The core cannot form an
// account_ref, so it names the executing broker and the gateway applies that
// broker's portfolio account pricing (account-type profile, user overrides,
// observed commission) exactly as the portfolio projection does. AU-W-COST-F3
// (coordinator decision b): when the latest overview lacks the broker, an older
// cached overview, then the broker's saved overlay, then the official default
// answer, and the response names that basis, so a fresh install or a failed
// refresh never stops buying. Two accounts of one broker stay ambiguous (409).
// Symbols are classified from the same core-owned masters (shared cache).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	svcket "github.com/fentanest/mytradingdesk/pkg/svckit/et"
	svckst "github.com/fentanest/mytradingdesk/pkg/svckit/kst"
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
	// WTS #33: rate schedule per trade date when the caller names trade_dates.
	SchedulesByDate map[string]*pricingmodel.OrderSchedule `json:"schedules_by_date,omitempty"`
	// AU-W-COST-F4: domestic ETF sell-tax facts (tax type, 과표기준가 by date).
	FundTax *etfTaxFacts `json:"fund_tax,omitempty"`
}

type orderScheduleDTO struct {
	Broker        string `json:"broker"`
	Market        string `json:"market"`
	AccountStatus string `json:"account_status"`
	// latest | previous (older cached overview) | saved_settings (the broker's
	// saved overlay without an overview account) | official_default.
	Basis           string                 `json:"basis"`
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
	// Civil trade dates (YYYYMMDD) whose 과표기준가 the caller needs.
	basisDates := []string{}
	for _, raw := range strings.Split(c.Query("basis_dates"), ",") {
		if date := strings.TrimSpace(raw); len(date) == 8 && strings.Trim(date, "0123456789") == "" {
			basisDates = append(basisDates, date)
		}
	}
	if len(basisDates) > 31 {
		return errJSON(c, fiber.StatusUnprocessableEntity, "basis_dates are invalid")
	}
	// WTS #33: civil trade dates (YYYYMMDD) whose rate schedule the caller needs
	// — same validation as basis_dates.
	tradeDates := []string{}
	for _, raw := range strings.Split(c.Query("trade_dates"), ",") {
		if date := strings.TrimSpace(raw); len(date) == 8 && strings.Trim(date, "0123456789") == "" {
			tradeDates = append(tradeDates, date)
		}
	}
	if len(tradeDates) > 31 {
		return errJSON(c, fiber.StatusUnprocessableEntity, "trade_dates are invalid")
	}
	bundle, release, acquireErr := acquirePortfolioGeneration(c.UserContext(), deps)
	if acquireErr == nil {
		defer release()
	}
	var contract *pricingmodel.Contract
	choice, status := orderScheduleChoice{basis: "official_default"}, 0
	switch {
	case acquireErr == nil && bundle.PricingContract != nil && bundle.PricingSettings != nil && bundle.Refresh != nil:
		contract = bundle.PricingContract
		choice, status = orderScheduleAccount(bundle.Refresh, bundle.PricingSettings, broker)
	case acquireErr == nil && bundle.PricingContract == nil && !pricingOverlaysOnDisk(deps.DataRoot):
		// AU-W-COST-F5 (r3 N2): the portfolio runtime is not configured (no
		// HMAC key), so no overview account and no saved settings exist:
		// decision (b) answers with the official default.
		official, err := pricingmodel.LoadFile(pricingContractPath())
		if err != nil {
			return errJSON(c, fiber.StatusServiceUnavailable, "pricing contract unavailable")
		}
		contract = official
	default:
		return errJSON(c, fiber.StatusServiceUnavailable, "pricing runtime unavailable")
	}
	result := orderScheduleDTO{Broker: broker, Market: strings.ToUpper(market), AccountStatus: "none", Basis: "official_default", PricingRevision: contract.Revision(), CalculatedAt: calculatedAt.Format(time.RFC3339Nano), Items: []orderScheduleItemDTO{}}
	switch status {
	case fiber.StatusConflict:
		return errJSON(c, status, "broker has more than one pricing account")
	case fiber.StatusServiceUnavailable:
		// A saved overlay exists but cannot be read: user input is unknown.
		return errJSON(c, status, "saved pricing settings are unreadable")
	}
	accountType := ""
	var observed *pricingmodel.ObservedCommissionRate
	if choice.ref != "" {
		resolved, _, err := bundle.PricingSettings.ResolvedContract(choice.ref)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, "pricing settings are unavailable")
		}
		revision, err := bundle.PricingSettings.Revision(choice.ref)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, "pricing revision is unavailable")
		}
		if overlay, _, err := bundle.PricingSettings.Read(choice.ref); err == nil && overlay.PricingProfile != nil {
			accountType = overlay.PricingProfile.AccountType
		}
		if choice.account != nil {
			observed = observedAccountCommission(*choice.account, market)
		}
		contract = resolved
		result.AccountStatus, result.PricingRevision = "selected", revision
	}
	result.Basis = choice.basis
	holdings := make([]portfoliomodel.Holding, len(symbols))
	for index, symbol := range symbols {
		holdings[index] = portfoliomodel.Holding{Market: market, Symbol: symbol}
	}
	enrichPortfolioHoldings(deps.DataRoot, holdings)
	// KIS/KOFIA reads for ETF tax facts share one bound so the schedule answers
	// within the core's client timeout; what is not read stays unknown.
	factsCtx, cancelFacts := context.WithTimeout(c.UserContext(), 8*time.Second)
	defer cancelFacts()
	generalAccount := orderScheduleGeneralAccount(deps, broker)
	for _, h := range holdings {
		item := orderScheduleItemDTO{Symbol: h.Symbol, Status: "unclassified", ListingBoard: h.ListingBoard, InstrumentType: h.InstrumentType}
		if h.InstrumentType == "" || (market == "kr" && h.ListingBoard == "") {
			item.Reason = firstNonEmptyString(h.ClassificationReason, "instrument_unclassified")
			result.Items = append(result.Items, item)
			continue
		}
		input := pricingmodel.ScheduleInput{Broker: broker, Market: market, ListingBoard: h.ListingBoard, InstrumentType: h.InstrumentType, AccountType: accountType, CalculatedAt: calculatedAt, ObservedCommission: observed}
		if market == "kr" && h.InstrumentType == "ETF" {
			facts := sharedETFTaxSource(deps).Facts(factsCtx, h.Symbol, basisDates, true)
			if facts.TaxType == "holding_period" && !generalAccount {
				// Decision 13: only an ordinary brokerage account is computed.
				facts = etfTaxFacts{TaxType: "unknown", Code: facts.Code, Reason: "account_tax_type_unconfirmed"}
			}
			item.FundTax, input.FundTaxExempt = &facts, facts.TaxType == "exempt"
		}
		schedule := contract.OrderSchedule(input)
		item.Status, item.Schedule = "classified", &schedule
		if len(tradeDates) > 0 {
			item.SchedulesByDate = make(map[string]*pricingmodel.OrderSchedule, len(tradeDates))
			for _, date := range tradeDates {
				at, ok := orderScheduleTradeDateAt(date, market)
				if !ok {
					continue
				}
				dated := input
				dated.CalculatedAt = at
				onDate := contract.OrderSchedule(dated)
				item.SchedulesByDate[date] = &onDate
			}
		}
		result.Items = append(result.Items, item)
	}
	return c.JSON(successEnvelope("PRICING-ORDER-SCHEDULE", result))
}

// orderScheduleTradeDateAt returns noon on the trade date in the market's own
// zone (KST for kr, ET for us), so a per-date schedule is computed for that
// civil date regardless of the container's TZ. KR and US share this one helper.
func orderScheduleTradeDateAt(date string, market string) (time.Time, bool) {
	zone := svcket.Location()
	if market == "kr" {
		zone = svckst.Location()
	}
	day, err := time.ParseInLocation("20060102", date, zone)
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, zone), true
}

type orderScheduleChoice struct {
	basis   string
	ref     string
	account *portfoliomodel.Account
}

func orderScheduleAccount(refresh *portfoliomodel.RefreshCoordinator, settings *pricingmodel.Store, broker string) (orderScheduleChoice, int) {
	caches := []portfoliomodel.OverviewCache{}
	for _, mode := range []portfoliomodel.RefreshMode{portfoliomodel.RefreshFastBalance, portfoliomodel.RefreshDailyFull} {
		if cache, ok := refresh.Cached(mode); ok {
			caches = append(caches, cache)
		}
	}
	sort.Slice(caches, func(i, j int) bool { return caches[i].CompletedAt.After(caches[j].CompletedAt) })
	for index, cache := range caches {
		matches := []portfoliomodel.Account{}
		for _, account := range cache.Overview.Accounts {
			if strings.EqualFold(account.Broker, broker) {
				matches = append(matches, account)
			}
		}
		if len(matches) > 1 {
			return orderScheduleChoice{}, fiber.StatusConflict
		}
		if len(matches) == 1 {
			basis := "latest"
			if index > 0 {
				basis = "previous"
			}
			return orderScheduleChoice{basis: basis, ref: matches[0].AccountRef, account: &matches[0]}, 0
		}
	}
	refs, unreadable, err := settings.OverlayRefsForBroker(broker)
	for _, ref := range unreadable {
		// r3 N3: another broker's damaged file is skipped; one that may be
		// this broker's leaves its user input unknown.
		if owner := overviewBrokerOf(caches, ref); owner == "" || strings.EqualFold(owner, broker) {
			err = fmt.Errorf("saved pricing settings are unreadable")
		}
	}
	switch {
	case err != nil:
		return orderScheduleChoice{}, fiber.StatusServiceUnavailable
	case len(refs) > 1:
		return orderScheduleChoice{}, fiber.StatusConflict
	case len(refs) == 1:
		return orderScheduleChoice{basis: "saved_settings", ref: refs[0]}, 0
	}
	return orderScheduleChoice{basis: "official_default"}, 0
}

// orderScheduleGeneralAccount: the executing account is an ordinary brokerage
// (종합위탁) account. Only KIS names it (ACNT_PRDT_CD 01; pension accounts are
// 22/29 with their own TRs); the other brokers' account tax type is unknown.
func orderScheduleGeneralAccount(deps *Deps, broker string) bool {
	if broker != "kis" || deps == nil || deps.Auth == nil || deps.Auth.Config() == nil {
		return false
	}
	_, product := acctNumbers(deps.Auth.Config(), "prod")
	return product == "01"
}

func overviewBrokerOf(caches []portfoliomodel.OverviewCache, ref string) string {
	for _, cache := range caches {
		for _, account := range cache.Overview.Accounts {
			if account.AccountRef == ref {
				return account.Broker
			}
		}
	}
	return ""
}

// pricingOverlaysOnDisk: some saved account pricing directory exists (or the
// directory cannot be listed), or a rotation pointer/generation directory is
// present, so user input or a generation-bound runtime may exist. A damaged
// pointer or unreadable generations directory is treated as present so the
// caller fails closed instead of answering with the official default.
func pricingOverlaysOnDisk(dataRoot string) bool {
	entries, err := os.ReadDir(filepath.Join(dataRoot, "settings", "accounts"))
	if err != nil && !os.IsNotExist(err) {
		return true
	}
	if len(entries) > 0 {
		return true
	}
	if _, err := os.Lstat(filepath.Join(dataRoot, "portfolio", "rotation", "active-generation.json")); err == nil || !os.IsNotExist(err) {
		return true
	}
	generations, err := os.ReadDir(filepath.Join(dataRoot, "portfolio", "generations"))
	if err != nil {
		return !os.IsNotExist(err)
	}
	return len(generations) > 0
}
