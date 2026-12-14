// The signed watch-bot stop path keeps native broker evidence separate from
// order display rows. A broker acknowledgement alone cannot close a stop.
package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
	"github.com/gofiber/fiber/v2"
)

// Market is "kr" or "us". A seven-element scope array is the historical KR
// form; an eight-element array appends the market.
type stopScope struct {
	User, Job, Provider, Profile, Account, Symbol, TradingDate, Market string
}

func parseStopScope(value string) (stopScope, error) {
	var parts []string
	if json.Unmarshal([]byte(value), &parts) != nil || (len(parts) != 7 && len(parts) != 8) {
		return stopScope{}, errors.New("stop scope unavailable")
	}
	for _, part := range parts {
		if part == "" || len(part) > 128 || strings.ContainsAny(part, "\r\n\x00") {
			return stopScope{}, errors.New("stop scope unavailable")
		}
	}
	scope := stopScope{parts[0], parts[1], parts[2], parts[3], parts[4], parts[5], parts[6], "kr"}
	if len(parts) == 8 {
		scope.Market = parts[7]
	}
	_, invalidDate := time.Parse("20060102", scope.TradingDate)
	symbolOK := false
	switch scope.Market {
	case "kr":
		symbolOK = validDomesticOrderCode(scope.Provider, scope.Symbol)
	case "us":
		symbolOK = normalizeUSStopSymbol(scope.Symbol) == scope.Symbol
	}
	if scope.Profile != "prod" || (scope.Market != "kr" && scope.Market != "us") || !scope.spec().Supported ||
		invalidDate != nil || !symbolOK {
		return stopScope{}, errors.New("stop scope unsupported")
	}
	return scope, nil
}

type stopOrder struct {
	OrderNo          string `json:"order_no"`
	OrganizationNo   string `json:"organization_no"`
	Venue            string `json:"venue"`
	ExchangeDivision string `json:"exchange_division"`
	Ordered          uint64 `json:"ordered"`
	TriggerPrice     uint64 `json:"trigger_price"`
	LimitPrice       uint64 `json:"limit_price"`
}

type stopExchangeProof struct {
	Division string `json:"excg_dvsn_cd"`
	ID       string `json:"excg_id_dvsn_cd"`
	Name     string `json:"excg_id_dvsn_name,omitempty"`
}

type stopEvidence struct {
	Scope      string           `json:"scope"`
	Selector   string           `json:"selector"`
	QueryVenue string           `json:"query_venue,omitempty"`
	ReceivedAt time.Time        `json:"received_at"`
	Complete   bool             `json:"complete"`
	Failure    string           `json:"failure,omitempty"`
	PageHashes []string         `json:"page_sha256"`
	Pages      []reconcile.Page `json:"pages"`
}

type stopFacts map[string]json.RawMessage

func (r stopFacts) text(key string) string {
	var text string
	if json.Unmarshal(r[key], &text) == nil {
		return strings.TrimSpace(text)
	}
	return ""
}

func (r stopFacts) number(key string) *uint64 {
	value := strings.TrimPrefix(r.text(key), "+")
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return nil
	}
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

func sameStopOrder(a, b string) bool {
	if strings.Trim(a, "0123456789") != "" || strings.Trim(b, "0123456789") != "" {
		// Alphanumeric identifiers (Toss) are opaque: exact comparison only.
		return a != "" && a == b
	}
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	return a != "" && a == b
}

func realStopOrder(order string) bool {
	return order != "" && strings.Trim(order, "0123456789") == "" && strings.TrimLeft(order, "0") != ""
}

// realStopOrderFor/sameStopOrderFor keep the numeric KIS/Kiwoom order numbers
// (leading zeros ignored) apart from Toss conditionalOrderId / orderId values,
// which are opaque [A-Za-z0-9_-]{1,64} strings compared exactly.
func realStopOrderFor(provider, order string) bool {
	if provider != "toss" {
		return realStopOrder(order)
	}
	if order == "" || len(order) > 64 {
		return false
	}
	for _, r := range order {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func sameStopOrderFor(provider, a, b string) bool {
	if provider == "toss" {
		return a != "" && a == b
	}
	return sameStopOrder(a, b)
}

func (r stopFacts) kisExchange(requireName bool) *stopExchangeProof {
	proof := stopExchangeProof{r.text("exchange_division"), r.text("exchange_id"), r.text("exchange_name")}
	alias := r.text("exchange_id_alias")
	if proof.ID == "" {
		proof.ID = alias
	}
	// The native division is the product market and the ID/name are the order
	// venue. The domestic equity divisions are Korean securities, exchange and
	// KOSDAQ. Keep the native division for comparison with the later order row.
	switch proof.Division {
	case "01", "02", "03":
	default:
		return nil
	}
	if (alias != "" && proof.ID != alias) || (requireName && proof.Name == "") {
		return nil
	}
	switch proof.ID {
	case "KRX":
		if proof.Name != "" && proof.Name != "KRX" && proof.Name != "한국거래소" {
			return nil
		}
	case "NXT":
		if proof.Name != "" && proof.Name != "NXT" && proof.Name != "넥스트레이드" && proof.Name != "대체거래소" {
			return nil
		}
	default:
		return nil
	}
	return &proof
}

func (r stopFacts) seller(scope stopScope) bool {
	switch scope.Provider {
	case "kis":
		return r.text("side") == "01"
	case "toss":
		return r.text("side") == "SELL"
	case "kiwoom":
		side := strings.TrimLeft(r.text("side"), "+-")
		if scope.Market == "us" {
			// ust21050 slby_tp "1" = sell; ust21150 slby_tp_nm is the sell name.
			return side == "1" || side == "매도" || side == "현금매도"
		}
		return side == "매도" || side == "현금매도"
	default:
		return false
	}
}

func (r stopFacts) stopType(scope stopScope) bool {
	if scope.Provider == "toss" {
		// Conditional rows: the leg type (first.type) is the stop proof; the group
		// orderType is the LIMIT order the trigger will place.
		return r.text("stop_type") == scope.spec().OrderTypeCode && scope.spec().matchesOpenOrderType(r.text("stop_type")) &&
			r.text("order_type") == "LIMIT"
	}
	return scope.spec().matchesOpenOrderType(r.text("order_type"))
}

func readStopContract() (reconcile.Contract, error) {
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), "order-reconcile-v1.json"))
	if err != nil {
		return reconcile.Contract{}, err
	}
	return reconcile.DecodeContract(raw)
}

func readStopEvidence(c *fiber.Ctx, d *Deps, contract reconcile.Contract, scope stopScope, key string, history bool, venue string) (stopEvidence, error) {
	var native [][]byte
	var err error
	var perPage []tossStopPage
	profile := "kiwoom_kr_pending"
	if scope.Provider == "toss" {
		perPage, err = tossStopPages(c.UserContext(), d, scope, history)
		for _, page := range perPage {
			native = append(native, page.Raw)
		}
	} else if scope.Provider == "kis" {
		profile = "kis_kr_possible"
		if history {
			profile = "kis_kr_history"
		}
		native, err = kisStopPages(executionKISContext(c), d, scope, history, venue)
	} else if scope.Market == "us" {
		profile = "kiwoom_us_pending"
		if history {
			profile = "kiwoom_us_history"
		}
		native, err = kiwoomUSStopPages(c.UserContext(), d, scope, history)
	} else {
		if history {
			profile = "kiwoom_kr_history"
		}
		native, err = kiwoomStopPages(c.UserContext(), d, scope, history, venue)
	}
	if scope.Provider == "toss" {
		profile = "toss_conditional"
	}
	evidence := stopEvidence{Scope: key, Selector: contract.Profiles[profile].Selector, QueryVenue: venue, ReceivedAt: n18Now(d)}
	if len(native) == 0 && err == nil {
		err = errors.New("stop query has no pages")
	}
	seen := make(map[string]bool, len(native))
	for index, raw := range native {
		digest := orderguard.Digest(raw)
		pageProfile := profile
		if perPage != nil {
			// OPEN and CLOSED queries may legitimately return identical empty pages.
			pageProfile = perPage[index].Profile
			digest += "|" + perPage[index].Tag
		}
		if seen[digest] {
			evidence.Failure = "repeated_page"
			return evidence, errors.New("stop query repeated a page")
		}
		seen[digest] = true
		evidence.PageHashes = append(evidence.PageHashes, digest)
		page, pageErr := reconcile.PreservePage(contract, pageProfile, raw)
		if pageErr != nil {
			evidence.Failure = "invalid_native_page"
			return evidence, pageErr
		}
		evidence.Pages = append(evidence.Pages, page)
	}
	evidence.Complete = err == nil
	if err != nil {
		evidence.Failure = "incomplete_query"
	}
	return evidence, err
}

type stopPreflight struct {
	Scope       string             `json:"scope"`
	TradingDate string             `json:"trading_date"`
	Symbol      string             `json:"symbol"`
	Side        string             `json:"side"`
	OrderType   string             `json:"order_type"`
	EvidenceRef string             `json:"evidence_ref"`
	Complete    bool               `json:"complete"`
	PossibleQty uint64             `json:"possible_qty"`
	Stop        stopOrder          `json:"stop"`
	KISExchange *stopExchangeProof `json:"kis_exchange,omitempty"`
}

func proveStopPreflight(scope stopScope, e stopEvidence, orderNo, organization, venue string) (stopPreflight, error) {
	var unique *stopPreflight
	if !e.Complete || !realStopOrderFor(scope.Provider, orderNo) {
		return stopPreflight{}, errors.New("stop preflight incomplete")
	}
	for _, page := range e.Pages {
		for _, native := range page.Rows {
			row := stopFacts(native)
			if page.Profile == "toss_orders" {
				continue
			}
			if !sameStopOrderFor(scope.Provider, row.text("order_no"), orderNo) ||
				scope.symbolOf(row.text("symbol")) != scope.Symbol {
				continue
			}
			if unique != nil || !row.seller(scope) || !row.stopType(scope) {
				return stopPreflight{}, errors.New("stop ownership or type is ambiguous")
			}
			stop := stopOrder{OrderNo: orderNo, OrganizationNo: row.text("organization_no")}
			var exchange *stopExchangeProof
			possible := row.number("possible_qty")
			spec := scope.spec()
			if scope.Provider == "kis" {
				exchange = row.kisExchange(true)
				if exchange == nil || (spec.RequiresOrgNo && stop.OrganizationNo == "") || (organization != "" && organization != stop.OrganizationNo) {
					return stopPreflight{}, errors.New("KIS stop exchange or organization mismatch")
				}
				stop.Venue, stop.ExchangeDivision = exchange.ID, exchange.Division
			} else if scope.Provider == "toss" {
				// An un-triggered, watching, single-leg SELL STOP of this market is the
				// only preflight-provable shape; a triggered or two-leg row is not ours.
				// The venue is the caller's confirmed exchange (NAS/NYS/AMS for us);
				// a Toss row carries only the market, so the venue is bound, not read.
				if row.text("market") != strings.ToUpper(scope.Market) || row.text("second_stop_type") != "" || row.text("triggered_order_no") != "" ||
					row.text("state") != "WATCHING" || row.text("stop_state") != "WATCHING" || !spec.allowsVenue(venue) {
					return stopPreflight{}, errors.New("Toss stop is not a watching single stop of this market")
				}
				stop.Venue = venue
				possible = scope.qty(row, "ordered_qty")
			} else if scope.Market == "us" {
				// ust21050 rows carry only the exchange group name ("미국"), so the
				// exact exchange is the caller's asserted venue; a row that does
				// name NASDAQ/NYSE/AMEX must agree with it.
				named := kiwoomExchangeNameCode(row.text("venue"))
				if !spec.allowsVenue(venue) || (named != "" && named != venue) {
					return stopPreflight{}, errors.New("Kiwoom US stop exchange mismatch")
				}
				stop.Venue = venue
				possible = scope.qty(row, "remaining_qty")
			} else {
				if row.text("account_no") != scope.Account || row.text("smart_routing") == "Y" {
					return stopPreflight{}, errors.New("Kiwoom stop account or exchange mismatch")
				}
				switch row.text("venue") {
				case "1":
					stop.Venue = "KRX"
				case "2":
					stop.Venue = "NXT"
				}
				if stop.Venue == "" || (row.text("venue_name") != "" && row.text("venue_name") != stop.Venue) {
					return stopPreflight{}, errors.New("Kiwoom stop exchange mismatch")
				}
				possible = row.number("remaining_qty")
			}
			ordered, trigger, limit := scope.qty(row, "ordered_qty"), scope.price(row, "stop_price"), scope.price(row, "limit_price")
			if !spec.allowsVenue(stop.Venue) || possible == nil || ordered == nil || trigger == nil || limit == nil ||
				*possible == 0 || *possible > *ordered ||
				(spec.RequiresTrigger && *trigger == 0) || (spec.RequiresLimit && *limit == 0) {
				return stopPreflight{}, errors.New("stop quantity or prices unavailable")
			}
			stop.Ordered, stop.TriggerPrice, stop.LimitPrice = *ordered, *trigger, *limit
			unique = &stopPreflight{Scope: e.Scope, TradingDate: scope.TradingDate, Symbol: scope.Symbol, Side: "SELL",
				OrderType: row.text("order_type"), Complete: true, PossibleQty: *possible, Stop: stop, KISExchange: exchange}
		}
	}
	if unique == nil {
		return stopPreflight{}, errors.New("stop not found in possible orders")
	}
	return *unique, nil
}

type stopOwnerAck struct {
	OrderNo                 string  `json:"order_no"`
	CumulativeCursor        uint64  `json:"cumulative_cursor"`
	CumulativeAmount        uint64  `json:"cumulative_amount"`
	CancelledQuantity       *uint64 `json:"cancelled_quantity"`
	OwnerAccountingRevision uint64  `json:"owner_accounting_revision"`
}

type stopPermit struct {
	CancelOperationID           string  `json:"cancel_operation_id"`
	PreviousTerminalAttempt     *string `json:"prev_terminal_attempt_id"`
	ResolvedObservationRevision uint64  `json:"resolved_observation_revision"`
}

type stopCommand struct {
	Endpoint          string          `json:"endpoint,omitempty"`
	Scope             string          `json:"scope"`
	OperationID       string          `json:"operation_id,omitempty"`
	Purpose           string          `json:"purpose,omitempty"`
	Symbol            string          `json:"symbol,omitempty"`
	TradingDate       string          `json:"trading_date,omitempty"`
	OrderNo           string          `json:"order_no,omitempty"`
	OrganizationNo    string          `json:"organization_no,omitempty"`
	Stop              *stopOrder      `json:"stop,omitempty"`
	EvidenceRef       string          `json:"evidence_ref,omitempty"`
	CancelOperationID string          `json:"cancel_operation_id,omitempty"`
	InputEnd          *int64          `json:"input_valid_until_utc,omitempty"`
	OwnerAck          *stopOwnerAck   `json:"owner_ack,omitempty"`
	OwnerRevision     uint64          `json:"owner_accounting_revision,omitempty"`
	Permit            *stopPermit     `json:"permit,omitempty"`
	NoSend            json.RawMessage `json:"no_send,omitempty"`
	Receipt           json.RawMessage `json:"receipt,omitempty"`
	Venue             string          `json:"venue,omitempty"`
	Side              string          `json:"side,omitempty"`
	OrderType         string          `json:"order_type,omitempty"`
	OrderDivision     string          `json:"order_division,omitempty"`
	ReattachOf        string          `json:"reattach_of,omitempty"`
	Quantity          uint64          `json:"quantity,omitempty"`
	TriggerPrice      uint64          `json:"trigger_price,omitempty"`
	LimitPrice        uint64          `json:"limit_price,omitempty"`
	// W3 ratchet: a dependent cancellation may pre-declare one strictly higher
	// replacement target. It is fixed at registration, before the cancel is sent.
	RatchetTrigger uint64 `json:"ratchet_trigger_price,omitempty"`
	RatchetLimit   uint64 `json:"ratchet_limit_price,omitempty"`
}

// restoreTarget is the only price pair a restore may place: the cancelled stop's
// own prices, or the ratchet target declared on that same cancellation.
func (c stopCommand) restoreTarget() (uint64, uint64) {
	if c.RatchetTrigger != 0 {
		return c.RatchetTrigger, c.RatchetLimit
	}
	return c.Stop.TriggerPrice, c.Stop.LimitPrice
}

func restoreMatches(cancel, restore stopCommand) bool {
	trigger, limit := cancel.restoreTarget()
	return trigger == restore.TriggerPrice && limit == restore.LimitPrice
}

func (c stopCommand) validRatchet() bool {
	if c.RatchetTrigger == 0 && c.RatchetLimit == 0 {
		return true
	}
	return c.Purpose == orderguard.DependentStopCancel && c.Stop != nil &&
		c.RatchetTrigger > c.Stop.TriggerPrice && c.RatchetLimit > 0 && c.RatchetLimit <= c.RatchetTrigger
}

type stopObservation struct {
	Input              reconcile.Input    `json:"input"`
	Decision           reconcile.Decision `json:"decision"`
	EvidenceRef        string             `json:"evidence_ref"`
	Revision           uint64             `json:"revision"`
	TradingDate        string             `json:"trading_date"`
	Symbol             string             `json:"symbol"`
	OrderNo            string             `json:"order_no"`
	OriginalOrderNo    string             `json:"original_order_no"`
	OrganizationNo     string             `json:"organization_no"`
	Venue              string             `json:"venue"`
	KISExchange        *stopExchangeProof `json:"kis_exchange"`
	ChildrenComplete   bool               `json:"children_complete"`
	ChildOrderNo       *string            `json:"child_order_no"`
	ChildRemaining     *uint64            `json:"child_remaining"`
	FilledQty          *uint64            `json:"filled_qty"`
	CancelledQty       *uint64            `json:"cancelled_qty"`
	CumulativeAmount   *uint64            `json:"cumulative_amount"`
	SessionOpen        bool               `json:"session_open"`
	SessionChanged     bool               `json:"session_changed"`
	ResolvedAttemptID  string             `json:"resolved_attempt_id,omitempty"`
	ResolvedReason     string             `json:"resolved_reason,omitempty"`
	ReceiptOperationID string             `json:"receipt_operation_id,omitempty"`
	Attempted          bool               `json:"attempted"`
	Receipt            json.RawMessage    `json:"receipt,omitempty"`
}

type stopRecord struct {
	Command       stopCommand      `json:"command"`
	Attempted     bool             `json:"attempted"`
	Receipt       json.RawMessage  `json:"receipt,omitempty"`
	KiwoomAck     json.RawMessage  `json:"kiwoom_cancel_ack,omitempty"`
	Observation   *stopObservation `json:"observation,omitempty"`
	ExitOperation string           `json:"exit_operation,omitempty"`
	RestoreID     string           `json:"restore_operation,omitempty"`
	WireVenue     string           `json:"wire_venue,omitempty"`
}

type stopLedger struct{ root string }

func stopLedgerAt(root string) stopLedger {
	if root == "" {
		return stopLedger{}
	}
	root = filepath.Join(root, "order-reconcile")
	if os.MkdirAll(root, 0700) != nil {
		return stopLedger{}
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return stopLedger{}
	}
	return stopLedger{root: root}
}

func (s stopLedger) operationPath(id string) string {
	return filepath.Join(s.root, orderguard.Digest([]byte(id))+".json")
}

func (s stopLedger) read(id string) (stopRecord, error) {
	if s.root == "" || id == "" || len(id) > 256 {
		return stopRecord{}, errors.New("stop registration unavailable")
	}
	path := s.operationPath(id)
	info, err := os.Lstat(path)
	if err != nil {
		return stopRecord{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > orderguard.MaxResponseBytes {
		return stopRecord{}, errors.New("stop registration corrupt")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return stopRecord{}, err
	}
	var record stopRecord
	if err := orderguard.StrictDecode(raw, &record); err != nil || record.Command.OperationID != id {
		return stopRecord{}, errors.New("stop registration invalid")
	}
	return record, nil
}

// Every writer holds the same directory lock. Sync the new contents before
// rename and the directory before reporting registration/egress success.
func (s stopLedger) write(record stopRecord) error {
	raw, err := json.Marshal(record)
	if err != nil || len(raw) > orderguard.MaxResponseBytes {
		return errors.New("stop record could not be encoded")
	}
	file, err := os.CreateTemp(s.root, ".stop-operation-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(raw)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(file.Name(), s.operationPath(record.Command.OperationID)); err != nil {
		return err
	}
	return syncInputDir(s.root)
}

func (s stopLedger) evidence(value any) (string, error) {
	if s.root == "" {
		return "", errors.New("stop evidence unavailable")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return orderguard.PreserveResponse(s.root, orderguard.Digest(raw), raw)
}

func (s stopLedger) readEvidence(ref string, value any) error {
	if s.root == "" || len(ref) != 64 || strings.Trim(ref, "0123456789abcdef") != "" {
		return errors.New("stop evidence identity unavailable")
	}
	raw, err := os.ReadFile(filepath.Join(s.root, orderguard.Digest([]byte(ref))+".bin"))
	if err != nil {
		return err
	}
	if orderguard.Digest(raw) != ref {
		return errors.New("stop evidence digest mismatch")
	}
	return json.Unmarshal(raw, value)
}

func stopNoSend(body json.RawMessage) (string, bool) {
	var proof struct {
		Phase   string `json:"phase"`
		Sent    *bool  `json:"sent"`
		Blocked bool   `json:"blocked"`
		Code    string `json:"code"`
	}
	if json.Unmarshal(body, &proof) != nil || proof.Sent == nil || *proof.Sent || !proof.Blocked ||
		(proof.Phase != "" && proof.Phase != "admission_rejected") {
		return "", false
	}
	return proof.Code, true
}

func stopReceiptDecision(body json.RawMessage) orderguard.ResponseDecision {
	var dto struct {
		OrderResponse orderguard.ResponseDecision `json:"order_response"`
		RawDecision   orderguard.ResponseDecision `json:"_order_response"`
		Kiwoom        json.RawMessage             `json:"kiwoom"`
		KIS           json.RawMessage             `json:"kis"`
		Toss          json.RawMessage             `json:"toss"`
	}
	if json.Unmarshal(body, &dto) != nil {
		return orderguard.ResponseDecision{}
	}
	for _, decision := range []orderguard.ResponseDecision{dto.OrderResponse, dto.RawDecision} {
		if decision.Supported() {
			return decision
		}
	}
	for _, nested := range []json.RawMessage{dto.Kiwoom, dto.KIS, dto.Toss} {
		if len(nested) != 0 {
			if decision := stopReceiptDecision(nested); decision.Supported() {
				return decision
			}
		}
	}
	return orderguard.ResponseDecision{}
}

func stopQuantityString(n *uint64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatUint(*n, 10)
}

func assembleStopObservation(contract reconcile.Contract, scope stopScope, record stopRecord, evidence stopEvidence) stopObservation {
	if scope.Provider == "toss" {
		return assembleTossStopObservation(contract, scope, record, evidence)
	}
	cmd := record.Command
	in := reconcile.Input{OperationID: cmd.OperationID, Version: 1, ExpectedScope: cmd.Scope,
		ObservedScope: evidence.Scope, ReadOK: evidence.Complete, Complete: evidence.Complete,
		Identity: "order_number", Operation: "stop_new"}
	result := stopObservation{TradingDate: scope.TradingDate, Symbol: scope.Symbol,
		Venue: evidence.QueryVenue, ReceiptOperationID: cmd.OperationID, Attempted: record.Attempted,
		Receipt: record.Receipt, ChildrenComplete: evidence.Complete}
	receipt := stopReceiptDecision(record.Receipt)
	target := receipt.OrderID
	if target == "" && record.Attempted && receipt.Outcome == orderguard.ResponseUnknown && receipt.IdentifierValid {
		target = receipt.ReceivedOrderID
	}
	if cmd.Purpose == orderguard.DecisionInput && cmd.TriggerPrice == 0 {
		in.Operation = "new"
	}
	if cmd.Stop != nil {
		in.Operation, target = "stop_cancel", cmd.Stop.OrderNo
		if cmd.Purpose == "orphan_cancel" {
			in.Operation = "orphan_cancel"
		}
	}
	if !realStopOrder(target) {
		result.Input, result.Decision = in, reconcile.Decide(contract, in)
		return result
	}
	var original, child stopFacts
	var cancelEvents []stopFacts
	for _, page := range evidence.Pages {
		for _, row := range page.Rows {
			fact := stopFacts(row)
			if scope.symbolOf(fact.text("symbol")) != scope.Symbol ||
				(scope.Provider == "kis" && fact.text("order_date") != scope.TradingDate) {
				continue
			}
			if sameStopOrder(fact.text("order_no"), target) {
				in.Candidates++
				original = fact
			} else if sameStopOrder(fact.text("original_order_no"), target) {
				// The cancellation acknowledgement order number represents the
				// mutation. It is never the stop's executed child.
				if (scope.Provider == "kis" && fact.text("cancel_flag") == "Y") ||
					(scope.Provider == "kiwoom" && fact.text("state") == "취소확인") {
					cancelEvents = append(cancelEvents, fact)
					continue
				}
				if child != nil {
					in.Conflicting = true
				}
				child = fact
			}
		}
	}
	if original == nil {
		result.Input, result.Decision = in, reconcile.Decide(contract, in)
		return result
	}
	result.OriginalOrderNo, result.OrderNo = target, target
	result.OrganizationNo = original.text("organization_no")
	result.KISExchange = original.kisExchange(false)
	result.FilledQty = scope.qty(original, "filled_qty")
	result.CumulativeAmount = original.number("cumulative_filled_amount")
	in.ExpectedOrderNo, in.OrderNo, in.OriginalOrderNo = target, target, target
	in.StopVerified = original.stopType(scope)
	in.Ordered = stopQuantityString(scope.qty(original, "ordered_qty"))
	in.Filled = stopQuantityString(result.FilledQty)
	remaining := scope.qty(original, "remaining_qty")
	in.Remaining = stopQuantityString(remaining)

	venueOK := original.text("venue") == evidence.QueryVenue
	if scope.Provider == "kis" {
		venueOK = result.KISExchange != nil && (result.KISExchange.ID == evidence.QueryVenue ||
			(evidence.QueryVenue == "SOR" && in.Operation == "new"))
		if venueOK {
			result.Venue = result.KISExchange.ID
		}
	}
	if scope.Market == "us" {
		// History/pending rows name only the exchange group; a row that does name
		// NASDAQ/NYSE/AMEX must agree with the registered exchange.
		named := kiwoomExchangeNameCode(original.text("venue"))
		venueOK = scope.spec().allowsVenue(evidence.QueryVenue) && (named == "" || named == evidence.QueryVenue)
	}
	in.Conflicting = in.Conflicting || !original.seller(scope) || !venueOK
	if cmd.Stop == nil {
		in.Conflicting = in.Conflicting || cmd.Quantity == 0 ||
			in.Ordered != strconv.FormatUint(cmd.Quantity, 10)
		if in.Operation == "stop_new" {
			trigger, price := scope.price(original, "stop_price"), scope.price(original, "limit_price")
			in.Conflicting = in.Conflicting || trigger == nil || price == nil ||
				*trigger != cmd.TriggerPrice || *price != cmd.LimitPrice
		}
	}
	if in.Operation == "stop_cancel" || in.Operation == "orphan_cancel" {
		in.Conflicting = in.Conflicting || !in.StopVerified ||
			(cmd.Stop.Ordered != 0 && in.Ordered != strconv.FormatUint(cmd.Stop.Ordered, 10))
		if scope.Provider == "kis" {
			in.Conflicting = in.Conflicting || result.OrganizationNo != cmd.Stop.OrganizationNo ||
				result.KISExchange == nil || result.KISExchange.Division != cmd.Stop.ExchangeDivision
			result.CancelledQty = original.number("cancelled_qty")
			in.CancelConfirmed = original.text("cancel_flag") == "Y" ||
				(result.CancelledQty != nil && *result.CancelledQty > 0)
		} else if scope.Market == "us" {
			// ust21150 has no linked original-number column, so the cancelled
			// quantity and cancel state come from the original order row itself.
			result.CancelledQty = scope.qty(original, "cancelled_qty")
			state := original.text("state")
			in.CancelConfirmed = (result.CancelledQty != nil && *result.CancelledQty > 0) || state == "취소" || state == "취소확인"
		} else {
			in.CancelConfirmed = original.text("state") == "취소확인"
			// An explicit cancellation history row may be the original or the
			// linked event. Only the exact accepted ACK can supply cancelled qty.
			ack, err := reconcile.PreservePage(contract, "kiwoom_kr_cancel_ack", record.KiwoomAck)
			accepted := stopReceiptDecision(record.Receipt)
			if err == nil && len(ack.Rows) == 1 && accepted.Outcome == orderguard.ResponseAccepted {
				facts := stopFacts(ack.Rows[0])
				event := facts.text("order_no")
				if sameStopOrder(event, accepted.OrderID) && !sameStopOrder(event, target) &&
					sameStopOrder(facts.text("original_order_no"), target) {
					matches := 0
					for _, candidate := range cancelEvents {
						if sameStopOrder(candidate.text("order_no"), event) &&
							candidate.text("venue") == evidence.QueryVenue && candidate.seller(scope) {
							matches++
						}
					}
					in.Conflicting = in.Conflicting || matches > 1
					in.CancelConfirmed = in.CancelConfirmed || matches == 1
					if in.CancelConfirmed {
						result.CancelledQty = facts.number("cancelled_qty")
					}
				}
			}
		}
	}
	if child != nil {
		childNo := child.text("order_no")
		result.ChildOrderNo = &childNo
		result.ChildRemaining = scope.qty(child, "remaining_qty")
		filled := scope.qty(child, "filled_qty")
		childVenueOK := child.text("venue") == evidence.QueryVenue
		if scope.Provider == "kis" {
			proof := child.kisExchange(false)
			childVenueOK = proof != nil && result.KISExchange != nil &&
				proof.ID == evidence.QueryVenue && proof.Division == result.KISExchange.Division &&
				child.text("organization_no") == result.OrganizationNo
		}
		result.ChildrenComplete = result.ChildrenComplete && realStopOrder(childNo) &&
			child.seller(scope) && childVenueOK && result.ChildRemaining != nil && filled != nil
		cancel := cmd.Stop != nil
		if !result.ChildrenComplete || (cancel && (*result.ChildRemaining != 0 || remaining == nil || *remaining != 0)) ||
			(result.FilledQty != nil && *result.FilledQty > 0 && *result.FilledQty != *filled) {
			in.Conflicting = true
		} else {
			// Use the explicitly linked child's actual cumulative accounting once.
			result.OrderNo, in.ExpectedOrderNo, in.OrderNo = childNo, childNo, childNo
			result.FilledQty, result.CumulativeAmount = filled, child.number("cumulative_filled_amount")
			in.Filled = stopQuantityString(filled)
			remaining, in.Remaining = result.ChildRemaining, stopQuantityString(result.ChildRemaining)
		}
	}
	in.Cancelled = stopQuantityString(result.CancelledQty)
	switch {
	case remaining != nil && *remaining > 0:
		in.State = "live"
	case remaining != nil && *remaining == 0 && result.FilledQty != nil && *result.FilledQty > 0 && in.Ordered == in.Filled:
		in.State = "filled"
		if cmd.Stop != nil && result.CancelledQty == nil {
			zero := uint64(0)
			result.CancelledQty = &zero
		}
	case in.CancelConfirmed:
		in.State = "cancelled"
	}
	result.Input, result.Decision = in, reconcile.Decide(contract, in)
	return result
}

type stopPreflightEvidence struct {
	Proof stopPreflight `json:"proof"`
	Query stopEvidence  `json:"query"`
}

func (s stopLedger) change(id string, fn func(*stopRecord) error) error {
	if s.root == "" {
		return errors.New("stop ledger unavailable")
	}
	unlock, err := lockInputDir(s.root)
	if err != nil {
		return err
	}
	defer unlock()
	record, err := s.read(id)
	if err != nil {
		return err
	}
	if err := fn(&record); err != nil {
		return err
	}
	return s.write(record)
}

func stopObservationMatches(obs *stopObservation, ack *stopOwnerAck) bool {
	if obs == nil || ack == nil || obs.Decision.Status != "confirmed" || !obs.ChildrenComplete ||
		obs.FilledQty == nil || obs.CancelledQty == nil || ack.CancelledQuantity == nil ||
		*obs.CancelledQty == 0 || obs.Revision != ack.OwnerAccountingRevision ||
		*obs.FilledQty != ack.CumulativeCursor || *obs.CancelledQty != *ack.CancelledQuantity ||
		!sameStopOrder(obs.OrderNo, ack.OrderNo) {
		return false
	}
	if *obs.FilledQty == 0 {
		return ack.CumulativeAmount == 0
	}
	return obs.CumulativeAmount != nil && *obs.CumulativeAmount == ack.CumulativeAmount
}

func (s stopLedger) verifiedCancellation(cmd stopCommand) bool {
	var pre stopPreflightEvidence
	return s.readEvidence(cmd.EvidenceRef, &pre) == nil && pre.Proof.Scope == cmd.Scope &&
		pre.Query.Scope == cmd.Scope && pre.Query.Complete && pre.Proof.Complete && pre.Proof.PossibleQty > 0 &&
		cmd.Stop != nil && pre.Proof.Stop == *cmd.Stop && cmd.validRatchet()
}

// A linked operation is registered only when the parent cancellation also
// names it. A crash between fsyncs leaves an inert child, which the same
// registration may finish. Such a child cannot reach the physical send.
func (s stopLedger) registeredLink(cmd stopCommand) bool {
	if cmd.ReattachOf != "" {
		return s.matchesReattachment(cmd)
	}
	if cmd.Permit != nil {
		parent, err := s.read(cmd.Permit.CancelOperationID)
		return err == nil && parent.Command.Scope == cmd.Scope && parent.RestoreID == cmd.OperationID
	}
	if cmd.CancelOperationID != "" {
		parent, err := s.read(cmd.CancelOperationID)
		return err == nil && parent.Command.Scope == cmd.Scope && parent.ExitOperation == cmd.OperationID
	}
	return true
}

// A replacement uses the same signed DecisionInput and one-shot egress as
// initial placement. The linked exit authorizes the original prices and venue.
// The core separately proves settlement and job ownership before registering.
func (s stopLedger) matchesReattachment(cmd stopCommand) bool {
	if cmd.OperationID != cmd.ReattachOf+":reattach" || cmd.Purpose != orderguard.DecisionInput ||
		cmd.CancelOperationID != "" || cmd.Permit != nil {
		return false
	}
	exit, err := s.read(cmd.ReattachOf)
	if err != nil || !exit.Attempted || exit.Command.CancelOperationID == "" ||
		exit.Command.Purpose != orderguard.DecisionInput || exit.Command.TriggerPrice != 0 {
		return false
	}
	if _, noSend := stopNoSend(exit.Receipt); noSend || stopReceiptDecision(exit.Receipt).Outcome == orderguard.ResponseRejected {
		return false
	}
	cancel, err := s.read(exit.Command.CancelOperationID)
	if err != nil || cancel.Command.Stop == nil || cancel.ExitOperation != cmd.ReattachOf ||
		cancel.Command.Purpose != orderguard.DependentStopCancel || cancel.Command.Scope != exit.Command.Scope {
		return false
	}
	before, errBefore := parseStopScope(cancel.Command.Scope)
	after, errAfter := parseStopScope(cmd.Scope)
	if errBefore != nil || errAfter != nil || before.TradingDate > after.TradingDate {
		return false
	}
	before.TradingDate = after.TradingDate
	stop := cancel.Command.Stop
	return before == after && stop.Venue == cmd.Venue &&
		stop.TriggerPrice == cmd.TriggerPrice && stop.LimitPrice == cmd.LimitPrice
}

func sameStopJSON(a, b any) (bool, error) {
	left, err := json.Marshal(a)
	if err != nil {
		return false, err
	}
	right, err := json.Marshal(b)
	return bytes.Equal(left, right), err
}

func (s stopLedger) register(cmd stopCommand, now time.Time) error {
	if s.root == "" || cmd.OperationID == "" || len(cmd.OperationID) > 256 ||
		cmd.Symbol == "" || cmd.TradingDate == "" {
		return errors.New("stop registration unavailable")
	}
	cmd.Endpoint = ""
	unlock, err := lockInputDir(s.root)
	if err != nil {
		return err
	}
	defer unlock()
	if existing, err := s.read(cmd.OperationID); err == nil {
		same, err := sameStopJSON(existing.Command, cmd)
		if err != nil {
			return err
		}
		if !same {
			return errors.New("stop registration conflict")
		}
		if s.registeredLink(cmd) {
			return nil
		}
		if existing.Attempted {
			return errors.New("prior stop registration already attempted")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	record := stopRecord{Command: cmd}
	if cmd.ReattachOf != "" && !s.matchesReattachment(cmd) {
		return errors.New("unverified stop reattachment")
	}
	if !cmd.validRatchet() {
		return errors.New("invalid stop ratchet target")
	}
	switch cmd.Purpose {
	case orderguard.DependentStopCancel, "orphan_cancel":
		if !s.verifiedCancellation(cmd) ||
			(cmd.Purpose == orderguard.DependentStopCancel && (cmd.InputEnd == nil || *cmd.InputEnd <= 0)) ||
			(cmd.Purpose == "orphan_cancel" && cmd.InputEnd != nil) {
			return errors.New("unverified stop cancellation registration")
		}
	case orderguard.DecisionInput:
		if cmd.InputEnd == nil || *cmd.InputEnd <= 0 {
			return orderguard.InputUnavailable()
		}
		if cmd.CancelOperationID == "" {
			scope, scopeErr := parseStopScope(cmd.Scope)
			spec := scope.spec()
			venueOK := spec.allowsVenue(cmd.Venue)
			if cmd.ReattachOf == "" {
				if scope.Provider == "kis" {
					venueOK = venueOK && cmd.Venue == spec.InitialDefaultVenue
				} else if scope.Market != "us" {
					// A US stop needs the confirmed listing exchange; never defaulted.
					venueOK = venueOK || cmd.Venue == ""
				}
			}
			if scopeErr != nil || !spec.Supported || !venueOK || cmd.Quantity == 0 || cmd.Side != "SELL" ||
				(spec.RequiresTrigger && cmd.TriggerPrice == 0) || (spec.RequiresLimit && cmd.LimitPrice == 0) {
				return errors.New("initial stop registration is incomplete")
			}
			break
		}
		cancel, err := s.read(cmd.CancelOperationID)
		if err != nil || cancel.Command.RatchetTrigger != 0 || cancel.Command.Scope != cmd.Scope || cancel.Command.Purpose != orderguard.DependentStopCancel ||
			!stopObservationMatches(cancel.Observation, cmd.OwnerAck) || cancel.Command.InputEnd == nil ||
			*cmd.InputEnd > *cancel.Command.InputEnd ||
			(cancel.ExitOperation != "" && cancel.ExitOperation != cmd.OperationID) {
			return errors.New("unverified stop owner accounting or prior exit")
		}
		if len(cmd.NoSend) != 0 {
			code, valid := stopNoSend(cmd.NoSend)
			if !valid || code != "order_input_expired" || now.Unix() < *cmd.InputEnd {
				return errors.New("unverified stop exit non-submission")
			}
			record.Receipt = cmd.NoSend
		} else if cmd.Quantity == 0 || cmd.Quantity > *cmd.OwnerAck.CancelledQuantity || cmd.Side != "SELL" ||
			(cmd.OrderType != "market" && cmd.OrderType != "limit") || (cmd.OrderType == "limit" && cmd.LimitPrice == 0 && cmd.OrderDivision != "05" && cmd.OrderDivision != "06") {
			return errors.New("stop exit registration is incomplete")
		}
		cancel.ExitOperation = cmd.OperationID
		if err := s.write(record); err != nil {
			return err
		}
		return s.write(cancel)
	case orderguard.StopRestore:
		if cmd.Permit == nil || cmd.InputEnd != nil || cmd.Quantity == 0 || cmd.OwnerRevision == 0 {
			return errors.New("stop restore permit unavailable")
		}
		cancel, err := s.read(cmd.Permit.CancelOperationID)
		var ownerEvidence stopHistoryEvidence
		if err != nil || s.readEvidence(cmd.EvidenceRef, &ownerEvidence) != nil ||
			ownerEvidence.Query.Scope != cmd.Scope ||
			ownerEvidence.Observation.Input.OperationID != cmd.Permit.CancelOperationID ||
			ownerEvidence.Observation.Revision != cmd.OwnerRevision ||
			cancel.Command.Scope != cmd.Scope || cancel.Command.Stop == nil ||
			cancel.Command.Purpose != orderguard.DependentStopCancel || cancel.Observation == nil ||
			cancel.Observation.Decision.Status != "confirmed" || !cancel.Observation.ChildrenComplete ||
			cancel.Observation.CancelledQty == nil || *cancel.Observation.CancelledQty != cmd.Quantity ||
			!restoreMatches(cancel.Command, cmd) ||
			cancel.Command.Stop.Venue != cmd.Venue {
			return errors.New("stop restore does not match the cancellation")
		}
		if cancel.Command.RatchetTrigger != 0 {
			// A pre-declared ratchet has no exit decision: the cancel must have
			// confirmed a zero fill of the whole stop and no exit is linked to it.
			if cancel.ExitOperation != "" || cancel.Observation.FilledQty == nil || *cancel.Observation.FilledQty != 0 ||
				ownerEvidence.Observation.FilledQty == nil || *ownerEvidence.Observation.FilledQty != 0 ||
				ownerEvidence.Observation.CancelledQty == nil || *ownerEvidence.Observation.CancelledQty != cmd.Quantity {
				return errors.New("stop ratchet restore requires a fully cancelled, unfilled stop")
			}
		} else {
			exit, err := s.read(cancel.ExitOperation)
			if err != nil || !stopObservationMatches(&ownerEvidence.Observation, exit.Command.OwnerAck) ||
				cancel.Observation.FilledQty == nil ||
				*cancel.Observation.FilledQty != exit.Command.OwnerAck.CumulativeCursor {
				return errors.New("stop restore owner accounting unavailable")
			}
			code, valid := stopNoSend(exit.Receipt)
			if !valid || (code != "stale_candles" && code != "order_input_expired") {
				return errors.New("stop restore requires proven stale exit non-submission")
			}
		}
		if cmd.Permit.PreviousTerminalAttempt == nil {
			if cancel.RestoreID != "" || cmd.Permit.ResolvedObservationRevision != cmd.OwnerRevision {
				return errors.New("initial stop restore permit already claimed or invalid")
			}
		} else if cancel.RestoreID != *cmd.Permit.PreviousTerminalAttempt ||
			cancel.Observation.ResolvedAttemptID != cancel.RestoreID ||
			cancel.Observation.Revision != cmd.Permit.ResolvedObservationRevision ||
			cancel.Observation.ResolvedReason == "" {
			return errors.New("renewed stop restore permit unavailable")
		}
		cancel.RestoreID = cmd.OperationID
		if err := s.write(record); err != nil {
			return err
		}
		return s.write(cancel)
	default:
		return errors.New("unsupported stop operation")
	}
	return s.write(record)
}

type stopHistoryEvidence struct {
	Query       stopEvidence    `json:"query"`
	Observation stopObservation `json:"observation"`
}

func (s stopLedger) observe(c *fiber.Ctx, d *Deps, contract reconcile.Contract, scope stopScope, request stopCommand) (stopObservation, error) {
	record, err := s.read(request.OperationID)
	if err != nil || record.Command.Scope != request.Scope {
		return stopObservation{}, errors.New("stop operation registration unavailable")
	}
	venue := record.Command.Venue
	if record.WireVenue != "" {
		venue = record.WireVenue
	}
	if record.Command.Stop != nil {
		venue = record.Command.Stop.Venue
	}
	evidence, queryErr := readStopEvidence(c, d, contract, scope, record.Command.Scope, true, venue)
	if queryErr != nil {
		// Keep the exact query failure separately from any persisted receipt.
		// A final NoSend or rejection is still reportable without a history page.
		if _, err := s.evidence(evidence); err != nil {
			return stopObservation{}, err
		}
	}
	observation := assembleStopObservation(contract, scope, record, evidence)
	now := n18Now(d)
	if d.OrderAuthority != nil && stopTradingDate(scope, now) == scope.TradingDate {
		kind := scope.spec().OrderTypeCode
		_, err := d.OrderAuthority.executionWindow(scope.Provider, scope.Market, venue, kind, orderguard.New, now)
		observation.SessionOpen = err == nil
	}
	if observation.SessionOpen && record.RestoreID != "" {
		previous, err := s.read(record.RestoreID)
		if err != nil {
			return stopObservation{}, err
		}
		code, notSent := stopNoSend(previous.Receipt)
		if notSent && (code == "order_session_unavailable" || code == "order_session_ended") {
			observation.ResolvedAttemptID, observation.ResolvedReason = record.RestoreID, code
			observation.SessionChanged = true
		}
	}
	// ust21050/ust21150 carry no cumulative fill amount, so a US stop with fills
	// stays unconfirmed (fail-closed) instead of inventing an amount.
	if scope.Provider == "kiwoom" && scope.Market == "kr" && observation.FilledQty != nil && *observation.FilledQty > 0 &&
		observation.CumulativeAmount == nil && observation.OrderNo != "" {
		pending, err := readStopEvidence(c, d, contract, scope, request.Scope, false, "")
		if err != nil {
			logBrokerReadFailure("kiwoom", "ka10075", err)
			if _, saveErr := s.evidence(pending); saveErr != nil {
				return stopObservation{}, saveErr
			}
		} else {
			var amounts []*uint64
			for _, page := range pending.Pages {
				for _, native := range page.Rows {
					row := stopFacts(native)
					filled := row.number("filled_qty")
					if sameStopOrder(row.text("order_no"), observation.OrderNo) &&
						row.text("account_no") == scope.Account && row.seller(scope) &&
						normalizeDomesticStockCode(row.text("symbol")) == scope.Symbol &&
						filled != nil && *filled == *observation.FilledQty {
						amounts = append(amounts, row.number("cumulative_filled_amount"))
					}
				}
			}
			if len(amounts) == 1 && amounts[0] != nil {
				if _, err := s.evidence(pending); err != nil {
					return stopObservation{}, err
				}
				observation.CumulativeAmount = amounts[0]
			}
		}
	}
	err = s.change(request.OperationID, func(current *stopRecord) error {
		// Reject any observation built before a concurrent send claim or receipt.
		if current.Attempted != record.Attempted ||
			string(current.Receipt) != string(record.Receipt) || current.RestoreID != record.RestoreID ||
			(current.Observation == nil) != (record.Observation == nil) ||
			(current.Observation != nil && current.Observation.EvidenceRef != record.Observation.EvidenceRef) {
			return errors.New("stop reconciliation input changed during query")
		}
		observation.Revision = 1
		if record.Command.OwnerAck != nil {
			observation.Revision = record.Command.OwnerAck.OwnerAccountingRevision
		}
		if old := current.Observation; old != nil {
			observation.Revision = old.Revision
			comparison := observation
			comparison.EvidenceRef = old.EvidenceRef
			same, err := sameStopJSON(old, comparison)
			if err != nil {
				return err
			}
			if same {
				if _, err := s.evidence(evidence); err != nil {
					return err
				}
				observation = *old
				return nil
			}
			observation.Revision++
		}
		ref, err := s.evidence(stopHistoryEvidence{evidence, observation})
		if err != nil {
			return err
		}
		observation.EvidenceRef = ref
		current.Observation = &observation
		return nil
	})
	return observation, err
}

func (s stopLedger) claimAttempt(id, scope string, now time.Time) error {
	return s.change(id, func(record *stopRecord) error {
		cmd := record.Command
		if cmd.Purpose != "orphan_cancel" {
			owner, scopeErr := parseStopScope(cmd.Scope)
			if scopeErr != nil || stopTradingDate(owner, now) != cmd.TradingDate {
				return orderguard.SessionUnavailable()
			}
		}
		if cmd.Scope != scope || record.Attempted || len(record.Receipt) != 0 || !s.registeredLink(cmd) {
			return errors.New("registered stop operation has no available send")
		}
		if cmd.CancelOperationID != "" || cmd.Permit != nil {
			cancelID := cmd.CancelOperationID
			ack := cmd.OwnerAck
			if cmd.Permit != nil {
				cancelID = cmd.Permit.CancelOperationID
			}
			parent, err := s.read(cancelID)
			if err != nil || parent.Observation == nil {
				return errors.New("latest stop accounting is unavailable")
			}
			if cmd.Permit != nil && parent.Command.RatchetTrigger != 0 {
				// A pre-declared ratchet has no exit: only a confirmed, fully cancelled,
				// unfilled stop may claim its one send.
				obs := parent.Observation
				if parent.ExitOperation != "" || obs.Decision.Status != "confirmed" || !obs.ChildrenComplete ||
					obs.FilledQty == nil || *obs.FilledQty != 0 ||
					obs.CancelledQty == nil || *obs.CancelledQty != cmd.Quantity ||
					obs.Revision < cmd.OwnerRevision {
					return errors.New("latest stop accounting is unavailable")
				}
				record.Attempted = true
				return nil
			}
			if cmd.Permit != nil {
				exit, err := s.read(parent.ExitOperation)
				if err != nil {
					return err
				}
				ack = exit.Command.OwnerAck
			}
			latest := *parent.Observation
			if ack == nil || latest.Revision < ack.OwnerAccountingRevision {
				return errors.New("latest stop accounting is unavailable")
			}
			latest.Revision = ack.OwnerAccountingRevision
			if !stopObservationMatches(&latest, ack) {
				return errors.New("latest stop accounting changed")
			}
		}
		record.Attempted = true
		return nil
	})
}

func (s stopLedger) finish(id, scope string, raw json.RawMessage, coreKiwoomNoSend bool) error {
	return s.change(id, func(record *stopRecord) error {
		if record.Command.Scope != scope || len(raw) == 0 || !s.registeredLink(record.Command) {
			return errors.New("stop receipt scope unavailable")
		}
		if bytes.Equal(record.Receipt, raw) {
			return nil
		}
		if coreKiwoomNoSend && record.Attempted {
			return errors.New("only the Kiwoom sender can report no send after egress was claimed")
		}
		if len(record.Receipt) != 0 {
			recordedCode, recordedNoSend := stopNoSend(record.Receipt)
			code, suppliedNoSend := stopNoSend(raw)
			if recordedNoSend && suppliedNoSend && code == recordedCode {
				return nil
			}
			return errors.New("stop receipt conflict")
		}
		_, notSent := stopNoSend(raw)
		if !record.Attempted && !notSent {
			return errors.New("stop receipt has no egress evidence")
		}
		if record.Command.Purpose == orderguard.DependentStopCancel || record.Command.Purpose == "orphan_cancel" {
			var payload struct {
				Kiwoom json.RawMessage `json:"kiwoom"`
				Toss   json.RawMessage `json:"toss"`
			}
			if json.Unmarshal(raw, &payload) != nil {
				return errors.New("invalid stop receipt")
			}
			if len(payload.Kiwoom) != 0 && stopReceiptDecision(raw).Outcome == orderguard.ResponseAccepted &&
				len(record.KiwoomAck) == 0 {
				return errors.New("Kiwoom stop cancellation ACK was not recorded")
			}
			if len(payload.Kiwoom) != 0 || len(payload.Toss) != 0 {
				decision := stopReceiptDecision(raw)
				projected, err := json.Marshal(map[string]any{"order_response": decision.PublicProjection()})
				if err != nil {
					return err
				}
				raw = projected
			}
		}
		record.Receipt = raw
		return nil
	})
}

func registerStopReconciliation(app *fiber.App, d *Deps, s stopLedger) {
	app.Post("/internal/watch-bot/stop/:action", func(c *fiber.Ctx) error {
		raw := c.Body()
		if len(raw) > orderguard.MaxCommandBytes || d.FillStream == nil || len(d.FillStream.key) < 32 ||
			!orderguard.Verify(d.FillStream.key, orderInputPurpose, raw, c.Get(orderInputSignature)) {
			return inputUnknown(c, 403, "stop_input_auth_failed")
		}
		var cmd stopCommand
		if orderguard.StrictDecode(raw, &cmd) != nil || c.Params("action") != cmd.Endpoint {
			return inputUnknown(c, 400, "stop_input_invalid")
		}
		scope, err := parseStopScope(cmd.Scope)
		if err != nil || scope.User != user(c) || c.Get("X-Trade-Mode") != "prod" ||
			scope.Provider != c.Get("X-Execution-Broker") || scope.Profile != c.Get("X-Execution-Profile") ||
			(cmd.Symbol != "" && cmd.Symbol != scope.Symbol) ||
			(cmd.TradingDate != "" && cmd.TradingDate != scope.TradingDate) {
			return inputUnknown(c, 403, "stop_input_scope_mismatch")
		}
		now := n18Now(d)
		switch cmd.Endpoint {
		case "preflight":
			if stopTradingDate(scope, now) != scope.TradingDate {
				return inputUnknown(c, 422, "stop_input_trading_date_mismatch")
			}
			contract, err := readStopContract()
			if err != nil {
				return inputUnknown(c, 503, "stop_contract_unavailable")
			}
			query, err := readStopEvidence(c, d, contract, scope, cmd.Scope, false, "")
			if err != nil {
				if _, err := s.evidence(query); err != nil {
					return inputUnknown(c, 503, "stop_evidence_unavailable")
				}
				return inputUnknown(c, 502, "stop_preflight_read_unverified")
			}
			proof, err := proveStopPreflight(scope, query, cmd.OrderNo, cmd.OrganizationNo, cmd.Venue)
			if err != nil {
				return inputUnknown(c, 422, "stop_preflight_unverified")
			}
			proof.EvidenceRef, err = s.evidence(stopPreflightEvidence{proof, query})
			if err != nil {
				return inputUnknown(c, 503, "stop_evidence_unavailable")
			}
			return c.JSON(proof)
		case "stop_session":
			spec := scope.spec()
			if !spec.allowsVenue(cmd.Venue) {
				return inputUnknown(c, 422, "stop_venue_unverified")
			}
			if d.OrderAuthority == nil || stopTradingDate(scope, now) != scope.TradingDate {
				return c.JSON(fiber.Map{"session_end_utc": nil})
			}
			// KR: the venue session. US: only the calendar-owned regular window
			// (kind "34" admits no other US phase); everything else is null.
			window, err := d.OrderAuthority.executionWindow(scope.Provider, scope.Market, cmd.Venue, spec.OrderTypeCode, orderguard.New, now)
			if err != nil {
				return c.JSON(fiber.Map{"session_end_utc": nil})
			}
			return c.JSON(fiber.Map{"session_end_utc": window.EndUTC})
		case "register":
			if err := s.register(cmd, now); err != nil {
				return inputUnknown(c, 422, "stop_registration_unverified")
			}
		case "registration":
			result, err := s.read(cmd.OperationID)
			if err != nil || result.Command.Scope != cmd.Scope || !s.registeredLink(result.Command) {
				return inputUnknown(c, 409, "stop_registration_unverified")
			}
		case "egress":
			record, readErr := s.read(cmd.OperationID)
			cmd.Endpoint = ""
			orphanWithoutRegistration := scope.Provider == "kis" && cmd.Purpose == "orphan_cancel" &&
				cmd.InputEnd == nil && errors.Is(readErr, os.ErrNotExist) && s.verifiedCancellation(cmd)
			if !orphanWithoutRegistration {
				same, err := sameStopJSON(record.Command, cmd)
				if scope.Provider != "kis" || readErr != nil || err != nil || !same ||
					s.claimAttempt(cmd.OperationID, cmd.Scope, now) != nil {
					return inputUnknown(c, 409, "stop_egress_evidence_unavailable")
				}
			}
		case "receipt":
			if scope.Provider == "kiwoom" {
				code, notSent := stopNoSend(cmd.Receipt)
				if !notSent || (code != "stale_candles" && code != "order_input_expired") {
					return inputUnknown(c, 422, "stop_receipt_unverified")
				}
			}
			if s.finish(cmd.OperationID, cmd.Scope, cmd.Receipt, scope.Provider == "kiwoom") != nil {
				return inputUnknown(c, 409, "stop_receipt_unverified")
			}
		case "reconcile":
			contract, err := readStopContract()
			if err != nil {
				return inputUnknown(c, 503, "stop_contract_unavailable")
			}
			observation, err := s.observe(c, d, contract, scope, cmd)
			if err != nil {
				return inputUnknown(c, 502, "stop_observation_unverified")
			}
			return c.JSON(observation)
		case orderguard.DependentStopCancel, "orphan_cancel", orderguard.DecisionInput, orderguard.StopRestore:
			if cmd.Endpoint != cmd.Purpose {
				return inputUnknown(c, 422, "stop_input_invalid")
			}
			return s.forwardRegisteredStop(c, d, scope, cmd)
		default:
			return inputUnknown(c, 400, "stop_input_invalid")
		}
		return c.JSON(fiber.Map{"registered": true, "operation_id": cmd.OperationID, "scope": cmd.Scope})
	})
}

type stopEvidenceKey struct{}
type stopEgress struct {
	Ledger      stopLedger
	OperationID string
	Scope       string
}

// stopAccountMatches verifies the registered stop scope against the execution
// account configured for the provider. Kiwoom and KIS share the same signed
// stop ledger; only the configuration source differs.
func stopAccountMatches(d *Deps, scope stopScope) bool {
	switch scope.Provider {
	case "kiwoom":
		return kiwoomStopAccountMatches(d, scope)
	case "toss":
		return tossStopAccountMatches(d, scope)
	case "kis":
		if d.Auth == nil || d.Auth.Config() == nil {
			return false
		}
		account, product := acctNumbers(d.Auth.Config(), "prod")
		return validateConfiguredAccount("prod", account, product) == nil && account == scope.Account
	default:
		return false
	}
}

func (cmd stopCommand) orderJSON() (json.RawMessage, error) {
	return cmd.orderJSONFor("kiwoom", "kr")
}

// usOrderJSON is the overseas-order body (prepareOverseasCall input) for a US
// stop command. Prices are USD fixed point at 10_000 and rendered exactly.
func (cmd stopCommand) usOrderJSON(provider string) (json.RawMessage, error) {
	if cmd.Stop != nil {
		return json.Marshal(map[string]any{"PDNO": cmd.Symbol, "OVRS_EXCG_CD": cmd.Stop.Venue,
			"RVSE_CNCL_DVSN_CD": "02", "ORGN_ODNO": cmd.Stop.OrderNo})
	}
	if cmd.Quantity == 0 || cmd.Venue == "" {
		return nil, errors.New("US stop order incomplete")
	}
	order := map[string]any{"PDNO": cmd.Symbol, "OVRS_EXCG_CD": cmd.Venue, "ORD_QTY": strconv.FormatUint(cmd.Quantity, 10),
		"ord_dv": "sell", "ORD_DVSN": "00"}
	switch {
	case cmd.TriggerPrice > 0:
		if cmd.LimitPrice == 0 {
			return nil, errors.New("US stop order incomplete")
		}
		order["stop_price"] = formatScaledUSD4(cmd.TriggerPrice)
		order["OVRS_ORD_UNPR"] = formatScaledUSD4(cmd.LimitPrice)
		if provider != "toss" {
			// Kiwoom STOP LIMIT is verified only in the regular session. A Toss
			// conditional order fires in any open session, so it names none.
			order["session"] = "regular"
		}
	case cmd.OrderType == "market":
		order["ORD_DVSN"], order["OVRS_ORD_UNPR"] = "03", "0"
	case cmd.OrderType == "limit" && cmd.LimitPrice > 0:
		order["OVRS_ORD_UNPR"] = formatScaledUSD4(cmd.LimitPrice)
	default:
		return nil, errors.New("US stop order incomplete")
	}
	return json.Marshal(order)
}

func (cmd stopCommand) orderJSONFor(provider, market string) (json.RawMessage, error) {
	if market == "us" {
		return cmd.usOrderJSON(provider)
	}
	if cmd.Stop != nil {
		if provider == "kis" {
			return json.Marshal(map[string]any{
				"order_no": cmd.Stop.OrderNo, "orgn_odno": cmd.Stop.OrderNo,
				"org_no": cmd.Stop.OrganizationNo, "krx_fwdg_ord_orgno": cmd.Stop.OrganizationNo,
				"stock_code": cmd.Symbol, "venue": cmd.Stop.Venue,
				"ord_dvsn": brokerStopSpecFor("kis", "kr").OrderTypeCode,
				"qty":      0, "price": 0, "qty_all_ord_yn": "Y", "rvse_cncl_dvsn_cd": "02",
			})
		}
		return json.Marshal(map[string]any{"order_no": cmd.Stop.OrderNo, "stock_code": cmd.Symbol,
			"qty": 0, "rvse_cncl_dvsn_cd": "02"})
	}
	orderType, action := cmd.OrderType, cmd.Side
	if cmd.TriggerPrice > 0 {
		orderType, action = "limit", "SELL"
	}
	order := map[string]any{"stock_code": cmd.Symbol, "action": action, "order_type": orderType,
		"quantity": cmd.Quantity, "price": cmd.LimitPrice, "venue": cmd.Venue, "stop_price": cmd.TriggerPrice}
	if provider == "kis" && cmd.OrderDivision != "" && cmd.TriggerPrice == 0 {
		order["ord_dvsn"] = cmd.OrderDivision
	}
	return json.Marshal(order)
}

func (s stopLedger) verifyEnvelope(envelope orderInputEnvelope, now time.Time) (string, error) {
	if !brokerStopSpecFor(envelope.Provider, envelope.Market).Supported ||
		(envelope.Market != "kr" && envelope.Market != "us") || envelope.RequestID != envelope.OperationID {
		return "", errors.New("registered stop envelope has wrong scope")
	}
	record, err := s.read(envelope.OperationID)
	if err != nil {
		return "", err
	}
	cmd := record.Command
	scope, err := parseStopScope(cmd.Scope)
	if err != nil || scope.User != envelope.UserID || scope.Provider != envelope.Provider ||
		scope.Market != envelope.Market ||
		scope.TradingDate != stopTradingDate(scope, now) || cmd.Purpose != envelope.Reason {
		return "", errors.New("registered stop envelope scope mismatch")
	}
	var inputEnd int64
	if cmd.InputEnd != nil {
		inputEnd = *cmd.InputEnd
	}
	expected, err := cmd.orderJSONFor(envelope.Provider, envelope.Market)
	if err != nil || inputEnd != envelope.InputEnd {
		return "", errors.New("registered stop envelope validity mismatch")
	}
	var order map[string]json.RawMessage
	if json.Unmarshal(envelope.Order, &order) != nil {
		return "", errors.New("registered stop envelope order unavailable")
	}
	canonical, err := json.Marshal(order)
	if err != nil || string(expected) != string(canonical) {
		return "", errors.New("registered stop envelope command mismatch")
	}
	return cmd.Scope, nil
}

func (s stopLedger) forwardRegisteredStop(c *fiber.Ctx, d *Deps, scope stopScope, request stopCommand) error {
	if !stopAccountMatches(d, scope) {
		return inputUnknown(c, 409, "stop_account_unverified")
	}
	record, err := s.read(request.OperationID)
	request.Endpoint = ""
	if request.Purpose == "orphan_cancel" && request.InputEnd == nil &&
		errors.Is(err, os.ErrNotExist) && s.verifiedCancellation(request) {
		raw, encodeErr := request.orderJSONFor(scope.Provider, scope.Market)
		if encodeErr != nil {
			return inputUnknown(c, 422, "stop_input_invalid")
		}
		c.Request().Header.Del(orderInputSignature)
		c.Request().Header.Del("Cookie")
		c.Request().Header.Del("Origin")
		c.Request().Header.Set("X-Confirm-Live", "yes")
		c.Request().URI().SetQueryString("execution_provider=" + scope.Provider + "&execution_profile=prod")
		c.Request().SetBody(raw)
		c.Path(stopCancelRoute(scope.Market))
		return c.RestartRouting()
	}
	same, compareErr := sameStopJSON(record.Command, request)
	if err != nil || compareErr != nil || !same {
		return inputUnknown(c, 409, "stop_registration_unverified")
	}
	now := n18Now(d)
	envelope := orderInputEnvelope{Version: 1, RequestID: request.OperationID, OperationID: request.OperationID,
		IssuedAt: now.Unix(), Market: scope.Market, Provider: scope.Provider, Profile: scope.Profile,
		UserID: scope.User, Reason: request.Purpose}
	if request.InputEnd != nil {
		envelope.InputEnd = *request.InputEnd
	}
	if request.Stop == nil {
		var window *orderguard.ExecutionWindow
		if d.OrderAuthority != nil {
			venue, kind := request.Venue, ""
			blocked := false
			if scope.Market == "us" {
				// US stops use kind "34", which the window layer opens only inside
				// the calendar-owned regular session. Exits use the non-daytime
				// windows; a market exit additionally needs the regular session.
				kind = "non_daytime"
				if request.TriggerPrice > 0 {
					kind = scope.spec().OrderTypeCode
				}
			} else if scope.Provider == "toss" {
				kind = "LIMIT"
				if request.TriggerPrice > 0 {
					kind = scope.spec().OrderTypeCode
				} else if request.OrderType == "market" {
					kind = "MARKET"
				}
				if venue == "" {
					venue = tossDomesticVenue(d.OrderAuthority.Capability("toss", scope.Profile, "kr", request.Symbol, "SELL", "").AllowedVenues)
				}
			} else if scope.Provider == "kis" {
				switch {
				case request.TriggerPrice > 0:
					kind = brokerStopSpecFor("kis", "kr").OrderTypeCode
				case request.OrderDivision != "":
					kind = request.OrderDivision
				case request.OrderType == "market":
					kind = "01"
				default:
					kind = "00"
				}
				if venue == "" {
					if request.TriggerPrice > 0 {
						venue = brokerStopSpecFor("kis", "kr").InitialDefaultVenue
					} else {
						venue = d.OrderAuthority.Capability(scope.Provider, scope.Profile, "kr", request.Symbol, "SELL", "").DefaultVenue
					}
				}
			} else {
				projection := d.OrderAuthority.Session("kr", now)
				if request.TriggerPrice == 0 {
					// M4/D1: TriggerPrice==0 always resolves venue and trde_tp via calendar + shared
					// routing contract even when request.Venue is explicitly specified (e.g. 15:45 KRX -> 81).
					route := resolveKiwoomRoutingFromProjection(projection, request.OrderType, "", request.Venue)
					if route.Block {
						blocked = true
					} else {
						venue = route.DmstStex
						kind = route.TrdeTp
					}
				} else {
					kind = brokerStopSpecFor(scope.Provider, "kr").OrderTypeCode
					if venue == "" {
						route := resolveKiwoomRoutingFromProjection(projection, request.OrderType, "", "")
						if route.Block {
							blocked = true
						} else {
							venue = route.DmstStex
						}
					}
				}
			}
			if !blocked {
				if scope.Market == "us" && request.TriggerPrice == 0 && request.OrderType == "market" && usOrderSession(now) != "regular" {
					err = orderguard.SessionUnavailable()
				} else {
					window, err = d.OrderAuthority.executionWindow(scope.Provider, scope.Market, venue, kind, orderguard.New, now)
				}
			}
		}
		if window == nil || err != nil {
			denial := fiber.Map{"status": "error", "sent": false, "blocked": true, "phase": "admission_rejected",
				"code": "order_session_unavailable", "message": "주문 세션을 확인할 수 없어 전송하지 않았습니다"}
			if (scope.Market == "us" || scope.Provider == "toss") && request.TriggerPrice > 0 {
				// Kiwoom US STOP LIMIT and Toss conditional stops are verified only
				// in the regular session.
				denial["message"] = kiwoomUSStopRegularOnly
			}
			if raw, err := json.Marshal(denial); err != nil || s.finish(request.OperationID, request.Scope, raw, false) != nil {
				return inputUnknown(c, 503, "stop_receipt_unavailable")
			}
			return c.Status(422).JSON(denial)
		}
		envelope.SessionEnd = window.EndUTC
	}
	envelope.Order, err = request.orderJSONFor(scope.Provider, scope.Market)
	if err != nil {
		return inputUnknown(c, 422, "stop_input_invalid")
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return inputUnknown(c, 422, "stop_input_invalid")
	}
	c.Request().SetBody(raw)
	c.Request().Header.Set(orderInputSignature, orderguard.Sign(d.FillStream.key, orderInputPurpose, raw))
	c.Path("/internal/watch-bot/order")
	return c.RestartRouting()
}

// stopCancelRoute is the internal order-cancel route for a stop scope's market.
func stopCancelRoute(market string) string {
	if market == "us" {
		return "/api/overseas-stock/order/order-rvsecncl"
	}
	return "/api/domestic-stock/order/cancel"
}
