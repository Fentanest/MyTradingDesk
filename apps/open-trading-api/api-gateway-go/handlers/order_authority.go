package handlers

// N6 order authority consumes the N1 live-date reader through N2 projection.
// Confirmed/rule_projected basis survives into capability, revision and UI.
// Neither browser clocks nor the historical NXT candle roster prove order entry.
// Unknown keeps reductions possible only on independently proven open venues;
// guessing ordinary hours, and promoting a member-number echo, were rejected.
import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/pkg/svckit/hashutil"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type orderVenueState = SessionVenueProjection
type OrderSessionProjection = MarketSessionProjection

type OrderAuthority struct {
	Calendar   LiveCalendarReader
	Membership *NxtOrderMembership
	Now        func() time.Time
}

func (a *OrderAuthority) now() time.Time {
	if a != nil && a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}
func (a *OrderAuthority) Session(market string, now time.Time) OrderSessionProjection {
	if a == nil {
		return ProjectMarketSession(nil, market, now)
	}
	return ProjectMarketSession(a.Calendar, market, now)
}

type OrderCapability struct {
	SupportedOrderTypes       []string            `json:"supported_order_types"`
	BrokerCapabilities        BrokerCapabilities  `json:"broker_capabilities"`
	VenueOrderTypes           map[string][]string `json:"venue_order_types"`
	Broker                    string              `json:"broker"`
	Profile                   string              `json:"profile"`
	StockCode                 string              `json:"stock_code"`
	Action                    string              `json:"action"`
	Intent                    string              `json:"intent"`
	RoutingMode               BrokerRoutingMode   `json:"routing_mode"`
	AllowedVenues             []string            `json:"allowed_venues"`
	DefaultVenue              string              `json:"default_venue"`
	NxtMembership             string              `json:"nxt_membership"`
	MembershipAsOfTradingDate string              `json:"membership_as_of_trading_date"`
	MembershipRevision        string              `json:"membership_revision"`
	SessionPhase              string              `json:"session_phase"`
	OrderSessionProjection
	AftermarketSupport *DomesticAftermarketSupport `json:"aftermarket_support,omitempty"`
	CapabilityRevision string                      `json:"capability_revision"`
	BlockReason        string                      `json:"block_reason,omitempty"`
}

func venueOpen(v orderVenueState) bool {
	if v.State != "KnownOpen" {
		return false
	}
	switch v.Phase {
	case "opening_auction", "regular", "closing_auction", "pre_offhours_close", "post_offhours_close", "post_offhours_single", "krx_aftermarket", "pre", "main", "after", "after_order_entry":
		return true
	}
	return false
}
func containsVenue(venues []string, venue string) bool {
	return slices.Contains(venues, venue)
}

func (a *OrderAuthority) Capability(provider, profile, market, code, action, intent string) OrderCapability {
	return a.capabilityAt(a.now(), provider, profile, market, code, action, intent)
}

func (a *OrderAuthority) capabilityAt(now time.Time, provider, profile, market, code, action, intent string) OrderCapability {
	p := a.Session(market, now)
	r := OrderCapability{BrokerCapabilities: brokerFor(provider).Capabilities(), Broker: provider, Profile: profile, StockCode: code, Action: action, Intent: intent,
		RoutingMode: brokerFor(provider).Capabilities().RoutingMode, AllowedVenues: []string{}, NxtMembership: "Unknown", OrderSessionProjection: p}
	// Broker-resident stop support is strictly per (provider, market) from
	// contracts/broker-stop-contract.json (e.g. kis/kr=true, kis/us=false).
	r.BrokerCapabilities.BrokerResidentStop = brokerStopSpecFor(provider, market).Supported
	if market == "kr" {
		r.AftermarketSupport = domesticAftermarketSupport(
			p.MarketTradingDate,
			p.CalendarState != "Unknown" && (p.Basis == "confirmed" || p.Basis == "rule_projected"),
		)
		r.SessionPhase = p.Venues["krx"].Phase + ":" + p.Venues["nxt"].Phase
		if a != nil && a.Membership != nil {
			r.NxtMembership, r.MembershipAsOfTradingDate, r.MembershipRevision = a.Membership.Verdict(code, p.MarketTradingDate)
		}
		if venueOpen(p.Venues["krx"]) {
			r.AllowedVenues = append(r.AllowedVenues, "KRX")
		}
		if venueOpen(p.Venues["nxt"]) && r.NxtMembership == "Listed" {
			r.AllowedVenues = append(r.AllowedVenues, "NXT")
		}
		if p.CalendarState == "KnownClosed" || p.CalendarState == "Unknown" && (action != "SELL" || intent == "scale-in") {
			r.AllowedVenues = []string{}
		}
		if len(r.AllowedVenues) > 0 && r.NxtMembership != "Unknown" && p.CalendarState == "KnownOpen" {
			// D516 P2-A: during krx_aftermarket, KIS defaults to KRX while Kiwoom/LS
			// require an explicit NXT selection (DefaultVenue="").
			if p.Venues["krx"].Phase == "krx_aftermarket" {
				switch provider {
				case "kis":
					if containsVenue(r.AllowedVenues, "KRX") {
						r.DefaultVenue = "KRX"
					}
				case "kiwoom", "ls":
					r.DefaultVenue = ""
				default:
					r.DefaultVenue = r.AllowedVenues[0]
				}
			} else {
				r.DefaultVenue = r.AllowedVenues[0]
				if containsVenue(r.AllowedVenues, "NXT") && p.Venues["krx"].Phase != "regular" && p.Venues["krx"].Phase != "opening_auction" && p.Venues["krx"].Phase != "closing_auction" {
					r.DefaultVenue = "NXT"
				}
			}
		}
	} else {
		r.SessionPhase = p.Venues["regular"].Phase
	}
	if provider == "ls" && market == "kr" && len(r.AllowedVenues) == 0 {
		r.BlockReason = "venue_unavailable_for_symbol"
	}
	r.SupportedOrderTypes = []string{"limit", "market"}
	if market == "us" {
		regular := p.Venues["regular"]
		// A closed/unknown clock window (holiday, early-close tail, undecided
		// boundary) cannot authorize any overseas order type.
		if regular.State != "KnownOpen" || regular.Phase == "closed" || regular.Phase == "unknown" {
			r.SupportedOrderTypes = []string{}
			r.BlockReason = "session_unavailable"
		} else {
			r.SupportedOrderTypes = overseasOrderTypes(provider, r.SessionPhase, action)
			// 시장 세션은 열렸지만 브로커 주문창이 닫힌 구간(키움 ET 20:00~20:30
			// 정산 공백 등)은 화면·서버가 같은 사유로 막는다.
			if !ussession.BrokerOrderWindowAt(provider, now).Open {
				r.BlockReason = "broker_order_window_closed"
			}
		}
	}
	r.VenueOrderTypes = map[string][]string{}
	if provider == "ls" && market == "kr" {
		// Derive UI eligibility through the same pure resolver. The positive
		// probe price establishes type support only; it is never an order.
		for _, venue := range r.AllowedVenues {
			for _, kind := range []string{"limit", "market"} {
				if _, _, err := resolveLsVenueType(r, venue, kind, 1); err == nil {
					r.VenueOrderTypes[venue] = append(r.VenueOrderTypes[venue], kind)
				}
			}
		}
	}
	if err := orderguard.DefaultPolicy().Check(now, orderguard.Market(market), orderguard.New); err != nil && market == "kr" {
		r.AllowedVenues = []string{}
		r.DefaultVenue = ""
		r.VenueOrderTypes = map[string][]string{}
		r.BlockReason = err.Error()
	}
	r.CapabilityRevision = orderContentHash(r)
	return r
}

type OrderResolutionRequest struct {
	Operation          string  `json:"operation"`
	Market             string  `json:"market"`
	StockCode          string  `json:"stock_code"`
	Action             string  `json:"action"`
	Intent             string  `json:"intent"`
	Quantity           int     `json:"quantity"`
	Price              float64 `json:"price"`
	OrderType          string  `json:"order_type"`
	RequestedVenue     string  `json:"requested_venue,omitempty"`
	OrderNo            string  `json:"order_no"`
	OrgNo              string  `json:"org_no"`
	CapabilityRevision string  `json:"capability_revision,omitempty"`
}
type OrderResolution struct {
	Capability             OrderCapability `json:"capability"`
	ResolvedVenue          string          `json:"resolved_venue"`
	ResolvedOrderTypeCode  string          `json:"resolved_order_type_code"`
	ResolvedOrderTypeLabel string          `json:"resolved_order_type_label"`
	NormalizedPrice        float64         `json:"normalized_price"`
	CapabilityRevision     string          `json:"capability_revision"`
	Blocked                bool            `json:"blocked"`
	BlockReason            string          `json:"block_reason,omitempty"`
}

func resolveLsVenueType(cap OrderCapability, venue, orderType string, price float64) (string, float64, error) {
	if venue != "KRX" && venue != "NXT" {
		return "", 0, fiber.NewError(400, "LS 주문 거래소는 KRX 또는 NXT여야 합니다")
	}
	if !containsVenue(cap.AllowedVenues, venue) {
		return "", 0, fiber.NewError(400, "venue_unavailable_for_symbol")
	}
	if orderType != "market" && (orderType != "limit" || price <= 0) {
		return "", 0, fiber.NewError(400, "invalid_order_type_or_price")
	}
	in := domesticRoutingInputFromProjection("ls", cap.OrderSessionProjection, orderType, cap.Intent, venue)
	// Preserve compatibility with synthetic unit fixtures that populate AllowedVenues
	// and Phase without setting State on the embedded projection.
	if cap.Venues["krx"].State == "" && containsVenue(cap.AllowedVenues, "KRX") && cap.Venues["krx"].Phase != "" {
		in.KrxState = "KnownOpen"
	}
	if cap.Venues["nxt"].State == "" && containsVenue(cap.AllowedVenues, "NXT") && cap.Venues["nxt"].Phase != "" {
		in.NxtState = "KnownOpen"
	}
	out := evaluateDomesticRouting(in)
	if !out.Allowed {
		if out.BlockReasonCode == "ls_aftermarket_ordptncode_unconfirmed" {
			return "", 0, fiber.NewError(422, "ls_aftermarket_ordptncode_unconfirmed")
		}
		return "", 0, fiber.NewError(400, domesticRoutingBlockMessage("ls", out.BlockReasonCode, in))
	}
	normalizedPrice := price
	if out.ZeroPrice || out.OrderTypeCode == "03" {
		normalizedPrice = 0
	}
	return out.OrderTypeCode, normalizedPrice, nil
}
func lsOrderTypeLabel(code string) string {
	return map[string]string{"00": "지정가", "03": "시장가", "61": "장개시전시간외종가", "81": "시간외종가", "82": "시간외단일가"}[code]
}

func rejectDomesticAftermarketETP(cap OrderCapability, dataRoot, stockCode string) error {
	if cap.Venues["krx"].Phase != "krx_aftermarket" {
		return nil
	}
	list, err := sharedCatalogStores(dataRoot).kr.loadCurrent()
	if err != nil {
		return fiber.NewError(422, "domestic_instrument_classification_unavailable")
	}
	code := normalizeDomesticOrderCode(stockCode)
	// The serving KIS catalog normally stores numeric ETNs without Q.
	for _, symbol := range list {
		catalogCode := normalizeDomesticOrderCode(symbol.Code)
		_, instrumentType := normalizePortfolioCatalogSymbol(symbol)
		if code == "" || (catalogCode != code &&
			!(instrumentType == "ETN" && strings.TrimPrefix(catalogCode, "Q") == strings.TrimPrefix(code, "Q"))) {
			continue
		}
		if instrumentType == "ETF" || instrumentType == "ETN" {
			return fiber.NewError(422, "krx_aftermarket_etp_ineligible")
		}
		if instrumentType == "stock" && !strings.HasPrefix(code, "Q") {
			return nil
		}
		break
	}
	return fiber.NewError(422, "domestic_instrument_classification_unavailable")
}

func (a *OrderAuthority) Resolve(c *fiber.Ctx, d *Deps, req OrderResolutionRequest) (OrderResolution, error) {
	// B2: capture one clock instant for orderguard, Capability, and routing evaluation.
	now := a.now()
	if req.Market == "kr" {
		operation := orderguard.New
		if req.Operation == "modify" {
			operation = orderguard.Revise
		}
		if req.Operation == "cancel" {
			operation = orderguard.Cancel
		}
		if err := orderguard.DefaultPolicy().Check(now, orderguard.Domestic, operation); err != nil {
			return OrderResolution{Blocked: true, BlockReason: err.Error()}, err
		}
	}
	provider, profile := executionProvider(c, d), executionProfile(c, d)
	r := OrderResolution{ResolvedVenue: req.RequestedVenue, NormalizedPrice: req.Price}
	if req.Market != "kr" && req.Market != "us" {
		return r, fiber.NewError(400, "invalid_market")
	}
	if math.IsNaN(req.Price) || math.IsInf(req.Price, 0) || req.Price < 0 || req.OrderType == "limit" && req.Price <= 0 || req.Market == "kr" && math.Trunc(req.Price) != req.Price {
		return r, fiber.NewError(400, "invalid_order_price")
	}
	if req.Operation != "new" && req.Operation != "modify" {
		return r, fiber.NewError(400, "invalid_operation")
	}
	if req.StockCode == "" || (req.Market == "kr" && !validDomesticOrderCode(provider, req.StockCode)) || req.Quantity <= 0 || (req.Action != "BUY" && req.Action != "SELL") {
		return r, fiber.NewError(400, "invalid_order_snapshot")
	}
	if req.OrderType != "limit" && req.OrderType != "market" {
		return r, fiber.NewError(400, "invalid_order_type")
	}
	if req.Operation == "modify" && req.RequestedVenue != "" {
		return r, fiber.NewError(400, "modify_requested_venue_forbidden")
	}
	var provenance any
	if provider == "ls" && req.Market == "kr" {
		// Invalid explicit values and absent revision are rejected before any LS read.
		if req.Operation == "new" && req.RequestedVenue != "KRX" && req.RequestedVenue != "NXT" {
			return r, fiber.NewError(400, "LS 주문 거래소는 KRX 또는 NXT여야 합니다")
		}
		if req.Operation == "modify" {
			original, err := lsFreshOriginalOrder(c, d, profile, req)
			if err != nil {
				return r, err
			}
			r.ResolvedVenue = asString(original["exchname"])
			provenance = original
		}
	}
	r.Capability = a.capabilityAt(now, provider, profile, req.Market, req.StockCode, req.Action, req.Intent)
	if req.Market == "kr" {
		if err := rejectDomesticAftermarketETP(r.Capability, d.DataRoot, req.StockCode); err != nil {
			return r, err
		}
	}
	// Preview is an authority boundary, not a provider-specific convenience.
	// Overseas limit previews must not pass on a holiday, early-close tail, or
	// broker window gap just because the order type is not market.
	if req.Market == "us" {
		regular := r.Capability.Venues["regular"]
		if r.Capability.CalendarState != "KnownOpen" || regular.State != "KnownOpen" || regular.Phase == "closed" || regular.Phase == "unknown" {
			return r, fiber.NewError(400, "session_unavailable")
		}
		if r.Capability.BlockReason != "" {
			return r, fiber.NewError(400, r.Capability.BlockReason)
		}
	}
	if req.Market == "kr" && provider == "toss" {
		if r.Capability.CalendarState != "KnownOpen" || len(r.Capability.AllowedVenues) == 0 {
			return r, fiber.NewError(400, "venue_unavailable_for_symbol")
		}
		if req.Operation == "new" {
			in := domesticRoutingInputFromProjection("toss", r.Capability.OrderSessionProjection, req.OrderType, req.Intent, req.RequestedVenue)
			if !containsVenue(r.Capability.AllowedVenues, "NXT") {
				in.NxtState = "KnownClosed"
				in.NxtPhase = "closed"
			}
			out := evaluateDomesticRouting(in)
			if !out.Allowed {
				return r, fiber.NewError(400, domesticRoutingBlockMessage("toss", out.BlockReasonCode, in))
			}
		}
	}
	// Non-LS domestic revisions bypassed every session/calendar check while
	// LS revisions were resolved through the originating order.
	if req.Market == "kr" && req.Operation == "modify" && provider != "ls" {
		if r.Capability.CalendarState != "KnownOpen" || len(r.Capability.AllowedVenues) == 0 {
			return r, fiber.NewError(400, "venue_unavailable_for_symbol")
		}
	}
	if provider == "ls" && req.Market == "kr" {
		code, price, err := resolveLsVenueType(r.Capability, r.ResolvedVenue, req.OrderType, req.Price)
		if err != nil {
			return r, err
		}
		r.ResolvedOrderTypeCode, r.NormalizedPrice = code, price
		r.ResolvedOrderTypeLabel = lsOrderTypeLabel(code)
	} else {
		r.ResolvedOrderTypeCode = req.OrderType
		r.ResolvedOrderTypeLabel = map[string]string{"limit": "지정가", "market": "시장가"}[req.OrderType]
		if req.OrderType == "market" {
			r.NormalizedPrice = 0
		}
		if req.Market == "kr" && provider == "kis" && req.Operation == "new" {
			in := domesticRoutingInputFromProjection("kis", r.Capability.OrderSessionProjection, req.OrderType, req.Intent, req.RequestedVenue)
			out := evaluateDomesticRouting(in)
			if !out.Allowed {
				return r, fiber.NewError(400, domesticRoutingBlockMessage("kis", out.BlockReasonCode, in))
			}
			r.ResolvedVenue = out.ResolvedVenue
			r.ResolvedOrderTypeCode = out.OrderTypeCode
			r.ResolvedOrderTypeLabel = domesticRoutingSessionLabel(out, in) + " · " + r.ResolvedOrderTypeLabel
			if out.ZeroPrice || out.OrderTypeCode == "01" {
				r.NormalizedPrice = 0
			}
		} else if req.Market == "kr" && provider == "kiwoom" && req.Operation == "new" {
			route := resolveKiwoomRoutingFromProjection(r.Capability.OrderSessionProjection, req.OrderType, req.Intent, req.RequestedVenue)
			if route.Block {
				return r, fiber.NewError(400, route.Reason)
			}
			r.ResolvedVenue, r.ResolvedOrderTypeCode = route.DmstStex, route.TrdeTp
			r.ResolvedOrderTypeLabel = route.Label + " · " + r.ResolvedOrderTypeLabel
			if route.ZeroPrice || route.TrdeTp == "3" {
				r.NormalizedPrice = 0
			}
		} else if req.Market == "us" {
			if req.OrderType == "market" && (req.Operation != "new" || !containsVenue(r.Capability.SupportedOrderTypes, "market")) {
				return r, fiber.NewError(400, "현재 주문유형을 사용할 수 없습니다")
			}
			r.ResolvedOrderTypeCode = "00"
			if req.OrderType == "market" {
				r.ResolvedOrderTypeCode = "03"
			}
		}
		if r.Capability.RoutingMode == "account_level" && req.Market == "kr" {
			r.ResolvedVenue = "계좌 최선집행 설정"
		}
	}
	req.CapabilityRevision = ""
	account := ""
	if provider == "ls" {
		account, _, _ = lsAccount(d, profile)
	}
	r.CapabilityRevision = orderContentHash([]any{req, r, profile, user(c), account, provenance})
	return r, nil
}

func RegisterOrderAuthority(g fiber.Router, d *Deps) {
	g.Get("/nxt-membership", func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		if d.OrderAuthority == nil {
			return c.JSON(fiber.Map{"state": "Unknown"})
		}
		return c.JSON(d.OrderAuthority.Membership.Projection())
	})
	g.Get("/capability", func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		return c.JSON(d.OrderAuthority.Capability(executionProvider(c, d), executionProfile(c, d), c.Query("market", "kr"), c.Query("stock_code"), c.Query("action", "BUY"), c.Query("intent")))
	})
	g.Post("/preview", func(c *fiber.Ctx) error {
		var req OrderResolutionRequest
		if c.BodyParser(&req) != nil {
			return errJSON(c, 400, "invalid json body")
		}
		if req.Operation == "modify" {
			var raw map[string]any
			_ = json.Unmarshal(c.Body(), &raw)
			if hasOrderVenue(raw) {
				return errJSON(c, 400, "modify_requested_venue_forbidden")
			}
		}
		result, err := d.OrderAuthority.Resolve(c, d, req)
		if err != nil {
			return formatBrokerErr(c, err)
		}
		c.Set("Cache-Control", "no-store")
		return c.JSON(result)
	})
}

func checkResolutionRevision(expected string, r OrderResolution) error {
	if expected == "" || expected != r.CapabilityRevision {
		return fiber.NewError(400, "주문 정보가 바뀌었습니다. 다시 확인해 주세요")
	}
	return nil
}

func domesticReservationGuard(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if header := strings.ToLower(strings.TrimSpace(c.Get("X-Execution-Broker"))); (header != "" && header != "kis") || executionProvider(c, d) != "kis" {
			return errJSON(c, 400, "국내 예약주문은 KIS만 지원합니다")
		}
		return c.Next()
	}
}

func orderContentHash(value any) string {
	return sha256JSONOrEmpty(value)
}

func sha256JSONOrEmpty(value any) string {
	digest, err := hashutil.SHA256JSON(value)
	if err != nil {
		return ""
	}
	return digest
}

func hasOrderVenue(raw map[string]any) bool {
	for key := range raw {
		if strings.EqualFold(key, "requested_venue") || strings.EqualFold(key, "venue") {
			return true
		}
	}
	return false
}

// Prepare is the shared mutation preprocessor. Adapter validation retains the
// explicit venue/stop/revision requirements; Resolve remains the one authority.
func (a *OrderAuthority) Prepare(c *fiber.Ctx, d *Deps, req OrderResolutionRequest, revision string, brokerStop, hasVenue, automated bool) (*OrderResolution, error) {
	validator, required := brokerFor(executionProvider(c, d)).(interface {
		ValidateResolution(OrderResolutionRequest, string, bool, bool) error
	})
	if required {
		checkRevision := revision
		if automated && checkRevision == "" {
			checkRevision = "pending-preview"
		}
		if err := validator.ValidateResolution(req, checkRevision, brokerStop, hasVenue); err != nil {
			return nil, brokerPreflightError(err)
		}
	} else if req.Operation != "new" || revision == "" {
		return nil, nil
	}
	if automated && required && revision == "" {
		preview, err := a.Resolve(c, d, req)
		if err != nil {
			return nil, brokerPreflightError(err)
		}
		revision = preview.CapabilityRevision
	}
	resolution, err := a.Resolve(c, d, req)
	if err == nil {
		err = checkResolutionRevision(revision, resolution)
	}
	if err != nil {
		return nil, brokerPreflightError(err)
	}
	// Optional revisions validate non-LS orders without changing their
	// optimistic pending fields. Only the validating adapter consumes resolution.
	if !required {
		return nil, nil
	}
	return &resolution, nil
}
