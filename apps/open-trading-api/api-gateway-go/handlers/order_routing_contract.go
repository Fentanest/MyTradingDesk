package handlers

// Shared domestic order session/venue routing evaluator (WTS #2 CM-02 Phase 1).
// Implements D515~D518 and N2/N3/N6 identically to Rust `order_routing_contract.rs`
// from `contracts/order-session-routing-contract.json`.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

type orderSessionRoutingContract struct {
	Version                    int                         `json:"version"`
	DomesticRouting            domesticRoutingSpec         `json:"domestic_routing"`
	ExecutionWindowAllowlist   executionWindowAllowlist    `json:"execution_window_allowlist"`
	ParityCases                []domesticParityCase        `json:"parity_cases"`
	ExecutionWindowParityCases []executionWindowParityCase `json:"execution_window_parity_cases"`
}

type executionWindowAllowlist struct {
	KR map[string]executionWindowBrokerSpec `json:"kr"`
	US struct {
		SessionWindows     map[string][]string            `json:"session_windows"`
		BrokerSpecialCodes map[string]map[string][]string `json:"broker_special_codes"`
	} `json:"us"`
}

type executionWindowBrokerSpec struct {
	ContinuousCodes   []string                           `json:"continuous_codes"`
	ContinuousWindows map[string][]string                `json:"continuous_windows"`
	SpecialCodes      map[string]executionWindowSpecCode `json:"special_codes"`
}

type executionWindowSpecCode struct {
	Axis         string   `json:"axis"`
	Windows      []string `json:"windows"`
	RequireVenue string   `json:"require_venue"`
}

type executionWindowParityCase struct {
	ID    string `json:"id"`
	Input struct {
		Broker        string `json:"broker"`
		Market        string `json:"market"`
		Axis          string `json:"axis"`
		Venue         string `json:"venue"`
		CodeOrSession string `json:"code_or_session"`
		WindowCode    string `json:"window_code"`
	} `json:"input"`
	Expected bool `json:"expected"`
}

type domesticRoutingSpec struct {
	Brokers             []string                  `json:"brokers"`
	AxisStates          []string                  `json:"axis_states"`
	RequestedVenues     []string                  `json:"requested_venues"`
	Intents             []string                  `json:"intents"`
	KrxContinuousPhases []string                  `json:"krx_continuous_phases"`
	KrxOffhoursPhases   []string                  `json:"krx_offhours_phases"`
	NxtOpenPhases       []string                  `json:"nxt_open_phases"`
	SorRequiredPhases   sorRequiredPhasesSpec     `json:"sor_required_phases"`
	BrokerCodes         map[string]brokerCodeSpec `json:"broker_codes"`
}

type sorRequiredPhasesSpec struct {
	Krx string `json:"krx"`
	Nxt string `json:"nxt"`
}

type brokerCodeSpec struct {
	AccountLevel                bool              `json:"account_level"`
	Continuous                  map[string]string `json:"continuous"`
	PreOffhoursClose            string            `json:"pre_offhours_close"`
	PostOffhoursClose           string            `json:"post_offhours_close"`
	LegacyPostSingle            string            `json:"legacy_post_single"`
	Aftermarket                 map[string]string `json:"aftermarket"`
	AftermarketBlockReason      string            `json:"aftermarket_block_reason"`
	NxtGTP                      map[string]string `json:"nxt_gtp"`
	SupportsSOR                 bool              `json:"supports_sor"`
	LegacyPostSingleBlockReason string            `json:"legacy_post_single_block_reason"`
}

type DomesticRoutingInput struct {
	Broker               string `json:"broker"`
	KrxState             string `json:"krx_state"`
	KrxPhase             string `json:"krx_phase"`
	NxtState             string `json:"nxt_state"`
	NxtPhase             string `json:"nxt_phase"`
	KrxPreOffhoursActive bool   `json:"krx_pre_offhours_active"`
	RequestedVenue       string `json:"requested_venue"`
	Intent               string `json:"intent"`
}

type DomesticRoutingOutput struct {
	Allowed         bool   `json:"allowed"`
	Decision        string `json:"decision"`
	ResolvedVenue   string `json:"resolved_venue"`
	OrderTypeCode   string `json:"order_type_code"`
	ZeroPrice       bool   `json:"zero_price"`
	GtpAllowed      bool   `json:"gtp_allowed"`
	BlockReasonCode string `json:"block_reason_code"`
}

type domesticParityCase struct {
	ID       string                `json:"id"`
	Input    DomesticRoutingInput  `json:"input"`
	Expected DomesticRoutingOutput `json:"expected"`
}

var loadOrderSessionRoutingContract = sync.OnceValues(func() (*orderSessionRoutingContract, error) {
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), "order-session-routing-contract.json"))
	if err != nil {
		return nil, err
	}
	var doc orderSessionRoutingContract
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
})

// executionWindowPhaseAllowedByContract evaluates the shared execution-window
// allowlist (WTS #2 CM-02 Phase 2B-1). Identical to Rust
// `execution_window_phase_allowed`. Fail-closed on any unknown input.
func executionWindowPhaseAllowedByContract(broker, market, axis, venue, codeOrSession, windowCode string) bool {
	contract, err := loadOrderSessionRoutingContract()
	if err != nil || contract == nil {
		return false
	}
	if !slices.Contains(contract.DomesticRouting.Brokers, broker) {
		return false
	}
	allow := &contract.ExecutionWindowAllowlist
	switch market {
	case "kr":
		b, ok := allow.KR[broker]
		if !ok {
			return false
		}
		if special, ok := b.SpecialCodes[codeOrSession]; ok {
			return axis == special.Axis &&
				(special.RequireVenue == "" || venue == special.RequireVenue) &&
				slices.Contains(special.Windows, windowCode)
		}
		if slices.Contains(b.ContinuousCodes, codeOrSession) {
			wins, ok := b.ContinuousWindows[axis]
			return ok && slices.Contains(wins, windowCode)
		}
		return false
	case "us":
		if byBroker, ok := allow.US.BrokerSpecialCodes[broker]; ok {
			if wins, ok := byBroker[codeOrSession]; ok {
				return slices.Contains(wins, windowCode)
			}
		}
		wins, ok := allow.US.SessionWindows[codeOrSession]
		return ok && slices.Contains(wins, windowCode)
	default:
		return false
	}
}

func domesticRoutingBlocked(reason string) DomesticRoutingOutput {
	return DomesticRoutingOutput{
		Allowed:         false,
		BlockReasonCode: reason,
	}
}

func domesticRoutingAllowed(decision, venue, code string, zeroPrice, gtpAllowed bool) DomesticRoutingOutput {
	return DomesticRoutingOutput{
		Allowed:       true,
		Decision:      decision,
		ResolvedVenue: venue,
		OrderTypeCode: code,
		ZeroPrice:     zeroPrice,
		GtpAllowed:    gtpAllowed,
	}
}

func evaluateExplicitDomesticVenue(spec *domesticRoutingSpec, bc brokerCodeSpec, in DomesticRoutingInput, targetVenue string) DomesticRoutingOutput {
	switch targetVenue {
	case "SOR":
		if !bc.SupportsSOR {
			return domesticRoutingBlocked("venue_not_supported")
		}
		if in.KrxState == "Unknown" || in.NxtState == "Unknown" {
			return domesticRoutingBlocked("calendar_unverified")
		}
		// D517 P3-SOR-A: wire SOR only during KRX regular ∩ NXT main.
		if !(in.KrxState == "KnownOpen" &&
			in.NxtState == "KnownOpen" &&
			in.KrxPhase == spec.SorRequiredPhases.Krx &&
			in.NxtPhase == spec.SorRequiredPhases.Nxt) {
			return domesticRoutingBlocked("venue_closed")
		}
		if code, ok := bc.Continuous[in.Intent]; ok {
			return domesticRoutingAllowed("sor_continuous", "SOR", code, false, false)
		}
		return domesticRoutingBlocked("unsupported_order_intent")

	case "KRX":
		// N6: explicit KRX checks KRX axis independently of NXT axis.
		if in.KrxState == "Unknown" {
			return domesticRoutingBlocked("calendar_unverified")
		}
		if in.KrxState == "KnownClosed" {
			return domesticRoutingBlocked("market_closed")
		}
		// D515 P1-K1: pre-offhours close (05/61, zero price) requires explicit intent
		// and active pre-offhours window; regular limit/market stays on auction code.
		if in.Intent == "pre_offhours_close" {
			if in.KrxPreOffhoursActive && bc.PreOffhoursClose != "" {
				return domesticRoutingAllowed("krx_pre_offhours", "KRX", bc.PreOffhoursClose, true, false)
			}
			return domesticRoutingBlocked("unsupported_order_intent")
		}
		if slices.Contains(spec.KrxContinuousPhases, in.KrxPhase) {
			if code, ok := bc.Continuous[in.Intent]; ok {
				return domesticRoutingAllowed("krx_continuous", "KRX", code, false, false)
			}
			return domesticRoutingBlocked("unsupported_order_intent")
		}
		if in.KrxPhase == "post_offhours_close" {
			// D517 P3-PostClose-A: limit only -> 06/81 zero_price=true; market rejected.
			if in.Intent == "limit" && bc.PostOffhoursClose != "" {
				return domesticRoutingAllowed("krx_post_close", "KRX", bc.PostOffhoursClose, true, false)
			}
			return domesticRoutingBlocked("unsupported_order_intent")
		}
		if in.KrxPhase == "post_offhours_single" {
			// D518 P4: LS legacy 82 limit only; Kiwoom abolished; KIS closed.
			if bc.LegacyPostSingle != "" {
				if in.Intent == "limit" {
					return domesticRoutingAllowed("krx_legacy_post_single", "KRX", bc.LegacyPostSingle, false, false)
				}
				return domesticRoutingBlocked("unsupported_order_intent")
			}
			if bc.LegacyPostSingleBlockReason != "" {
				return domesticRoutingBlocked(bc.LegacyPostSingleBlockReason)
			}
			return domesticRoutingBlocked("session_closed")
		}
		if in.KrxPhase == "krx_aftermarket" {
			// D516 P2-A: KIS 41~47; Kiwoom/LS fail-closed unconfirmed.
			if len(bc.Aftermarket) > 0 {
				if code, ok := bc.Aftermarket[in.Intent]; ok {
					return domesticRoutingAllowed("krx_aftermarket", "KRX", code, false, false)
				}
				return domesticRoutingBlocked("unsupported_order_intent")
			}
			if bc.AftermarketBlockReason != "" {
				return domesticRoutingBlocked(bc.AftermarketBlockReason)
			}
			return domesticRoutingBlocked("session_closed")
		}
		return domesticRoutingBlocked("venue_closed")

	case "NXT":
		// N6: explicit NXT checks NXT axis independently of KRX axis.
		if in.NxtState == "Unknown" {
			return domesticRoutingBlocked("calendar_unverified")
		}
		if in.NxtState == "KnownClosed" {
			return domesticRoutingBlocked("market_closed")
		}
		// D517 P3-FailClosed: restricted_order_entry / closed / unknown -> venue_closed.
		if !slices.Contains(spec.NxtOpenPhases, in.NxtPhase) {
			return domesticRoutingBlocked("venue_closed")
		}
		if strings.HasSuffix(in.Intent, "_gtp") {
			if in.NxtPhase == "pre" {
				if code, ok := bc.NxtGTP[in.Intent]; ok {
					return domesticRoutingAllowed("nxt_gtp", "NXT", code, false, true)
				}
			}
			return domesticRoutingBlocked("unsupported_order_intent")
		}
		// D516 & N3: NXT pre/main/after continuous trading allows both limit and market.
		if code, ok := bc.Continuous[in.Intent]; ok {
			gtpAllowed := in.NxtPhase == "pre" && len(bc.NxtGTP) > 0
			return domesticRoutingAllowed("nxt_continuous", "NXT", code, false, gtpAllowed)
		}
		return domesticRoutingBlocked("unsupported_order_intent")
	default:
		return domesticRoutingBlocked("invalid_requested_venue")
	}
}

func evaluateDomesticRouting(in DomesticRoutingInput) DomesticRoutingOutput {
	contract, err := loadOrderSessionRoutingContract()
	if err != nil || contract == nil {
		return domesticRoutingBlocked("routing_contract_unavailable")
	}
	spec := &contract.DomesticRouting

	// 1. Strict input validation against contract enums.
	if !slices.Contains(spec.Brokers, in.Broker) {
		return domesticRoutingBlocked("unsupported_broker")
	}
	if !slices.Contains(spec.RequestedVenues, in.RequestedVenue) {
		return domesticRoutingBlocked("invalid_requested_venue")
	}
	if !slices.Contains(spec.Intents, in.Intent) {
		return domesticRoutingBlocked("invalid_order_intent")
	}
	if !slices.Contains(spec.AxisStates, in.KrxState) || !slices.Contains(spec.AxisStates, in.NxtState) {
		return domesticRoutingBlocked("calendar_unverified")
	}
	bc, ok := spec.BrokerCodes[in.Broker]
	if !ok {
		return domesticRoutingBlocked("unsupported_broker")
	}

	// 2. Account-level routing (Toss).
	if bc.AccountLevel {
		code, ok := bc.Continuous[in.Intent]
		if !ok {
			return domesticRoutingBlocked("unsupported_order_intent")
		}
		krxOpen := in.KrxState == "KnownOpen" && slices.Contains(spec.KrxContinuousPhases, in.KrxPhase)
		nxtOpen := in.NxtState == "KnownOpen" && slices.Contains(spec.NxtOpenPhases, in.NxtPhase)

		switch in.RequestedVenue {
		case "KRX":
			if in.KrxState == "Unknown" {
				return domesticRoutingBlocked("calendar_unverified")
			}
			if in.KrxState == "KnownClosed" {
				return domesticRoutingBlocked("market_closed")
			}
			if krxOpen {
				return domesticRoutingAllowed("account_level", "", code, false, false)
			}
			return domesticRoutingBlocked("venue_closed")
		case "NXT":
			if in.NxtState == "Unknown" {
				return domesticRoutingBlocked("calendar_unverified")
			}
			if in.NxtState == "KnownClosed" {
				return domesticRoutingBlocked("market_closed")
			}
			if nxtOpen {
				return domesticRoutingAllowed("account_level", "", code, false, false)
			}
			return domesticRoutingBlocked("venue_closed")
		case "", "SOR":
			// N2: unspecified venue fails closed when KRX axis is Unknown.
			if in.KrxState == "Unknown" {
				return domesticRoutingBlocked("calendar_unverified")
			}
			if krxOpen || nxtOpen {
				return domesticRoutingAllowed("account_level", "", code, false, false)
			}
			if in.KrxState == "KnownClosed" && in.NxtState == "KnownClosed" {
				return domesticRoutingBlocked("market_closed")
			}
			if in.NxtState == "Unknown" {
				return domesticRoutingBlocked("calendar_unverified")
			}
			return domesticRoutingBlocked("session_closed")
		default:
			return domesticRoutingBlocked("invalid_requested_venue")
		}
	}

	// 3. Explicit requested_venue for KIS / Kiwoom / LS.
	if in.RequestedVenue != "" {
		return evaluateExplicitDomesticVenue(spec, bc, in, in.RequestedVenue)
	}

	// 4. Unspecified requested_venue ("") for KIS / Kiwoom / LS.
	// N2: KRX Unknown blocks unspecified routing regardless of NXT state.
	if in.KrxState == "Unknown" {
		return domesticRoutingBlocked("calendar_unverified")
	}
	if in.KrxState == "KnownClosed" && in.NxtState == "KnownClosed" {
		return domesticRoutingBlocked("market_closed")
	}
	// D515 P1-Auto-KRX + N6: KRX continuous (including 08:30~08:40) takes precedence.
	if in.KrxState == "KnownOpen" && slices.Contains(spec.KrxContinuousPhases, in.KrxPhase) {
		return evaluateExplicitDomesticVenue(spec, bc, in, "KRX")
	}
	// D516 P2-A: krx_aftermarket delegates to KRX (KIS 41~47; Kiwoom/LS fail-closed).
	if in.KrxState == "KnownOpen" && in.KrxPhase == "krx_aftermarket" {
		return evaluateExplicitDomesticVenue(spec, bc, in, "KRX")
	}
	if in.NxtState == "Unknown" {
		return domesticRoutingBlocked("calendar_unverified")
	}
	if in.NxtState == "KnownOpen" && slices.Contains(spec.NxtOpenPhases, in.NxtPhase) {
		return evaluateExplicitDomesticVenue(spec, bc, in, "NXT")
	}
	if in.KrxState == "KnownOpen" &&
		(in.KrxPhase == "post_offhours_close" || in.KrxPhase == "post_offhours_single" || in.KrxPhase == "pre_offhours_close") {
		return evaluateExplicitDomesticVenue(spec, bc, in, "KRX")
	}
	return domesticRoutingBlocked("session_closed")
}

func domesticPriceIntent(orderType, intent string) string {
	rawIntent := strings.ToLower(strings.TrimSpace(intent))
	isExplicitPriceIntent := strings.HasSuffix(rawIntent, "_gtp")
	switch rawIntent {
	case "pre_offhours_close",
		"limit_ioc", "limit_fok", "best_limit", "best_limit_ioc", "best_limit_fok", "priority_limit",
		"limit_gtp", "best_limit_gtp", "priority_limit_gtp":
		isExplicitPriceIntent = true
	}
	if isExplicitPriceIntent {
		if strings.EqualFold(strings.TrimSpace(orderType), "market") {
			return "invalid_market_price_intent"
		}
		return rawIntent
	}
	return strings.ToLower(strings.TrimSpace(orderType))
}

func normalizeDomesticRequestedVenue(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	switch strings.ToUpper(trimmed) {
	case "KRX", "J":
		return "KRX"
	case "NXT", "NX":
		return "NXT"
	case "SOR", "UN", "UNIFIED":
		return "SOR"
	default:
		return trimmed
	}
}

func domesticRoutingInputFromProjection(broker string, p MarketSessionProjection, orderType, intent, requestedVenue string) DomesticRoutingInput {
	krx := p.Venues["krx"]
	nxt := p.Venues["nxt"]
	krxState := krx.State
	if krxState == "" {
		krxState = "Unknown"
	}
	krxPhase := krx.Phase
	if krxPhase == "" {
		krxPhase = "unknown"
	}
	nxtState := nxt.State
	if nxtState == "" {
		nxtState = "Unknown"
	}
	nxtPhase := nxt.Phase
	if nxtPhase == "" {
		nxtPhase = "unknown"
	}
	return DomesticRoutingInput{
		Broker:               broker,
		KrxState:             krxState,
		KrxPhase:             krxPhase,
		NxtState:             nxtState,
		NxtPhase:             nxtPhase,
		KrxPreOffhoursActive: p.KrxPreOffhoursActive,
		RequestedVenue:       normalizeDomesticRequestedVenue(requestedVenue),
		Intent:               domesticPriceIntent(orderType, intent),
	}
}

func domesticRoutingSessionLabel(out DomesticRoutingOutput, in DomesticRoutingInput) string {
	switch out.Decision {
	case "krx_pre_offhours":
		return "장전시간외"
	case "krx_post_close":
		return "장후시간외"
	case "krx_legacy_post_single":
		return "시간외단일가"
	case "krx_aftermarket":
		return "KRX 애프터마켓"
	case "nxt_gtp":
		return "NXT 프리마켓 GTP"
	case "sor_continuous":
		return "본장"
	case "krx_continuous":
		if in.KrxPhase == "opening_auction" || in.KrxPhase == "closing_auction" {
			return "동시호가"
		}
		return "본장"
	case "nxt_continuous":
		switch in.NxtPhase {
		case "pre":
			return "프리장"
		case "after":
			if in.KrxPhase == "krx_aftermarket" {
				return "NXT 애프터마켓"
			}
			return "애프터장"
		default:
			return "본장"
		}
	default:
		return "장마감"
	}
}

func domesticRoutingBlockLabel(reasonCode string) string {
	switch reasonCode {
	case "calendar_unverified", "routing_contract_unavailable":
		return "세션 확인 불가"
	case "market_closed":
		return "휴장"
	case "kiwoom_aftermarket_order_code_unconfirmed", "ls_aftermarket_ordptncode_unconfirmed":
		return "KRX 애프터마켓"
	case "abolished_kiwoom_trde_tp_62":
		return "시행 전 시간외단일가"
	default:
		return "장마감"
	}
}

func domesticRoutingBlockMessage(broker, reasonCode string, in DomesticRoutingInput) string {
	switch reasonCode {
	case "kiwoom_aftermarket_order_code_unconfirmed",
		"ls_aftermarket_ordptncode_unconfirmed",
		"abolished_kiwoom_trde_tp_62",
		"calendar_unverified",
		"routing_contract_unavailable",
		"invalid_requested_venue",
		"invalid_order_intent",
		"unsupported_broker",
		"venue_not_supported":
		return reasonCode
	case "market_closed":
		if broker == "kiwoom" {
			return "휴장일 — 키움 주문 불가"
		}
		return "휴장일 — 주문 불가"
	case "venue_closed", "session_closed":
		if broker == "kiwoom" {
			return "장 마감 — 키움 주문 불가"
		}
		return "장 마감 — 주문 불가"
	case "unsupported_order_intent":
		if in.KrxPhase == "krx_aftermarket" && (in.RequestedVenue == "" || in.RequestedVenue == "KRX") {
			return "KRX 애프터마켓에서 지원하지 않는 가격조건"
		}
		if strings.HasSuffix(in.Intent, "_gtp") {
			if broker == "kiwoom" {
				return "kiwoom_gtp_requires_nxt_premarket"
			}
			return "NXT GTP는 프리마켓에서만 허용"
		}
		if in.KrxPhase == "post_offhours_single" {
			return "시간외단일가는 지정가가 필요합니다"
		}
		return "현재 세션에서 지원하지 않는 가격조건"
	default:
		return reasonCode
	}
}
