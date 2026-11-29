// The signed watch-bot stop path keeps native broker evidence separate from
// order display rows. A broker acknowledgement alone cannot close a stop.
package handlers

import (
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

type stopScope struct {
	User, Job, Provider, Profile, Account, Symbol, TradingDate string
}

func parseStopScope(value string) (stopScope, error) {
	var parts []string
	if json.Unmarshal([]byte(value), &parts) != nil || len(parts) != 7 {
		return stopScope{}, errors.New("stop scope unavailable")
	}
	for _, part := range parts {
		if part == "" || len(part) > 128 || strings.ContainsAny(part, "\r\n\x00") {
			return stopScope{}, errors.New("stop scope unavailable")
		}
	}
	scope := stopScope{parts[0], parts[1], parts[2], parts[3], parts[4], parts[5], parts[6]}
	_, invalidDate := time.Parse("20060102", scope.TradingDate)
	if scope.Profile != "prod" || (scope.Provider != "kis" && scope.Provider != "kiwoom") ||
		invalidDate != nil || !validDomesticOrderCode(scope.Provider, scope.Symbol) {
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
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	return a != "" && a == b
}

func realStopOrder(order string) bool {
	return order != "" && strings.Trim(order, "0123456789") == "" && strings.TrimLeft(order, "0") != ""
}

func (r stopFacts) kisExchange(requireName bool) *stopExchangeProof {
	proof := stopExchangeProof{r.text("exchange_division"), r.text("exchange_id"), r.text("exchange_name")}
	alias := r.text("exchange_id_alias")
	if proof.ID == "" {
		proof.ID = alias
	}
	if proof.Division == "" || (alias != "" && proof.ID != alias) || (requireName && proof.Name == "") {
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

func (r stopFacts) seller(provider string) bool {
	switch provider {
	case "kis":
		return r.text("side") == "01"
	case "kiwoom":
		side := strings.TrimLeft(r.text("side"), "+-")
		return side == "매도" || side == "현금매도"
	default:
		return false
	}
}

func (r stopFacts) stopType(provider string) bool {
	t := r.text("order_type")
	return (provider == "kis" && t == "22") ||
		(provider == "kiwoom" && (t == "스톱지정가" || t == "stop_limit"))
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
	profile := "kiwoom_kr_pending"
	if scope.Provider == "kis" {
		profile = "kis_kr_possible"
		if history {
			profile = "kis_kr_history"
		}
		native, err = kisStopPages(executionKISContext(c), d, scope, history, venue)
	} else {
		if history {
			profile = "kiwoom_kr_history"
		}
		native, err = kiwoomStopPages(c.UserContext(), d, scope, history, venue)
	}
	evidence := stopEvidence{Scope: key, Selector: contract.Profiles[profile].Selector, QueryVenue: venue, ReceivedAt: n18Now(d)}
	if err != nil {
		return evidence, err
	}
	if len(native) == 0 {
		return evidence, errors.New("stop query has no pages")
	}
	seen := make(map[string]bool, len(native))
	for _, raw := range native {
		digest := orderguard.Digest(raw)
		if seen[digest] {
			return evidence, errors.New("stop query repeated a page")
		}
		seen[digest] = true
		page, err := reconcile.PreservePage(contract, profile, raw)
		if err != nil {
			return evidence, err
		}
		evidence.PageHashes = append(evidence.PageHashes, digest)
		evidence.Pages = append(evidence.Pages, page)
	}
	evidence.Complete = true
	return evidence, nil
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

func proveStopPreflight(scope stopScope, e stopEvidence, orderNo, organization string) (stopPreflight, error) {
	var unique *stopPreflight
	if !e.Complete || !realStopOrder(orderNo) {
		return stopPreflight{}, errors.New("stop preflight incomplete")
	}
	for _, page := range e.Pages {
		for _, native := range page.Rows {
			row := stopFacts(native)
			if !sameStopOrder(row.text("order_no"), orderNo) ||
				normalizeDomesticStockCode(row.text("symbol")) != scope.Symbol {
				continue
			}
			if unique != nil || !row.seller(scope.Provider) || !row.stopType(scope.Provider) {
				return stopPreflight{}, errors.New("stop ownership or type is ambiguous")
			}
			stop := stopOrder{OrderNo: orderNo, OrganizationNo: row.text("organization_no")}
			var exchange *stopExchangeProof
			possible := row.number("possible_qty")
			if scope.Provider == "kis" {
				exchange = row.kisExchange(true)
				if exchange == nil || stop.OrganizationNo == "" || (organization != "" && organization != stop.OrganizationNo) {
					return stopPreflight{}, errors.New("KIS stop exchange or organization mismatch")
				}
				stop.Venue, stop.ExchangeDivision = exchange.ID, exchange.Division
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
			ordered, trigger, limit := row.number("ordered_qty"), row.number("stop_price"), row.number("limit_price")
			if possible == nil || ordered == nil || trigger == nil || limit == nil ||
				*possible == 0 || *possible > *ordered || *trigger == 0 || *limit == 0 {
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
	Quantity          uint64          `json:"quantity,omitempty"`
	TriggerPrice      uint64          `json:"trigger_price,omitempty"`
	LimitPrice        uint64          `json:"limit_price,omitempty"`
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
	}
	if json.Unmarshal(body, &dto) != nil {
		return orderguard.ResponseDecision{}
	}
	for _, decision := range []orderguard.ResponseDecision{dto.OrderResponse, dto.RawDecision} {
		if decision.Supported() {
			return decision
		}
	}
	for _, nested := range []json.RawMessage{dto.Kiwoom, dto.KIS} {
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
	cmd := record.Command
	in := reconcile.Input{OperationID: cmd.OperationID, Version: 1, ExpectedScope: cmd.Scope,
		ObservedScope: evidence.Scope, ReadOK: evidence.Complete, Complete: evidence.Complete,
		Identity: "order_number", Operation: "stop_new"}
	result := stopObservation{TradingDate: scope.TradingDate, Symbol: scope.Symbol,
		Venue: evidence.QueryVenue, ReceiptOperationID: cmd.OperationID, Receipt: record.Receipt, ChildrenComplete: evidence.Complete}
	target := stopReceiptDecision(record.Receipt).OrderID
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
			if normalizeDomesticStockCode(fact.text("symbol")) != scope.Symbol ||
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
	result.FilledQty = original.number("filled_qty")
	result.CumulativeAmount = original.number("cumulative_filled_amount")
	in.ExpectedOrderNo, in.OrderNo, in.OriginalOrderNo = target, target, target
	in.StopVerified = original.stopType(scope.Provider)
	in.Ordered = stopQuantityString(original.number("ordered_qty"))
	in.Filled = stopQuantityString(result.FilledQty)
	remaining := original.number("remaining_qty")
	in.Remaining = stopQuantityString(remaining)

	venueOK := original.text("venue") == evidence.QueryVenue
	if scope.Provider == "kis" {
		venueOK = result.KISExchange != nil && (result.KISExchange.ID == evidence.QueryVenue ||
			(evidence.QueryVenue == "SOR" && in.Operation == "new"))
		if venueOK {
			result.Venue = result.KISExchange.ID
		}
	}
	in.Conflicting = in.Conflicting || !original.seller(scope.Provider) || !venueOK
	if in.Operation == "stop_cancel" || in.Operation == "orphan_cancel" {
		in.Conflicting = in.Conflicting || !in.StopVerified ||
			(cmd.Stop.Ordered != 0 && in.Ordered != strconv.FormatUint(cmd.Stop.Ordered, 10))
		if scope.Provider == "kis" {
			in.Conflicting = in.Conflicting || result.OrganizationNo != cmd.Stop.OrganizationNo ||
				result.KISExchange == nil || result.KISExchange.Division != cmd.Stop.ExchangeDivision
			result.CancelledQty = original.number("cancelled_qty")
			in.CancelConfirmed = original.text("cancel_flag") == "Y" ||
				(result.CancelledQty != nil && *result.CancelledQty > 0)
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
							candidate.text("venue") == evidence.QueryVenue && candidate.seller(scope.Provider) {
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
		result.ChildRemaining = child.number("remaining_qty")
		filled := child.number("filled_qty")
		childVenueOK := child.text("venue") == evidence.QueryVenue
		if scope.Provider == "kis" {
			proof := child.kisExchange(false)
			childVenueOK = proof != nil && result.KISExchange != nil &&
				proof.ID == evidence.QueryVenue && proof.Division == result.KISExchange.Division &&
				child.text("organization_no") == result.OrganizationNo
		}
		result.ChildrenComplete = result.ChildrenComplete && realStopOrder(childNo) &&
			child.seller(scope.Provider) && childVenueOK && result.ChildRemaining != nil && filled != nil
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
