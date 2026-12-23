// LS egress contracts are an exact TR-to-path allowlist. Track G2 adds t2541
// only because the official contract proves commodity-futures investor flow;
// wildcard future/option paths and inferred investor TRs remain rejected.
// Phase-3 also records token and business outcomes here, the sole LS REST send
// owner; gateway-side inference and raw URL/error recording remain rejected.
// Feed WS tokens require direct-peer admission before mint/cache access and
// after token waits; other authenticated callers retain their Ready contract.
// Data queries use the shared broker call limits on every day. Legacy window
// metadata remains signed and journaled, without granting send permission.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/pkg/svckit/envx"
)

const brokerHTTPTimeout = 25 * time.Second

type trContract struct {
	Path  string
	Order bool
}

func officialTRContracts() map[string]trContract {
	paths := map[string]string{
		"t2111": "/futureoption/market-data", "t2112": "/futureoption/market-data", "t2424": "/futureoption/market-data", "t8434": "/futureoption/market-data", "t9943": "/futureoption/market-data",
		"t1405": "/stock/market-data", "t1752": "/stock/exchange", "t1101": "/stock/market-data", "t1102": "/stock/market-data", "t3320": "/stock/investinfo", "t3518": "/stock/investinfo", "t3521": "/stock/investinfo",
		"t1665": "/stock/chart", "t8412": "/stock/chart", "t8451": "/stock/chart", "t8452": "/stock/chart", "g3101": "/overseas-stock/market-data", "g3104": "/overseas-stock/market-data", "g3106": "/overseas-stock/market-data", "g3190": "/overseas-stock/market-data",
		"g3102": "/overseas-stock/market-data", "t8454": "/stock/market-data",
		"t9945": "/stock/market-data", "t1926": "/stock/etc", "t1927": "/stock/etc", "t1941": "/stock/etc", "t8430": "/stock/etc", "t8436": "/stock/etc",
		"t1901": "/stock/etf", "t1904": "/stock/etf", "t1950": "/stock/elw", "t1971": "/stock/elw",
		"CSPAQ12200": "/stock/accno", "CSPAQ13700": "/stock/accno", "t0424": "/stock/accno", "t0425": "/stock/accno", "CSPAT00601": "/stock/order", "CSPAT00701": "/stock/order", "CSPAT00801": "/stock/order",
		"t1702": "/stock/frgr-itt", "t1514": "/indtp/market-data", "t8424": "/indtp/market-data", "t1511": "/indtp/market-data",
		"t2541":      "/futureoption/investor",
		"COSAT00301": "/overseas-stock/order", "COSAT00311": "/overseas-stock/order", "t8429": "/indtp/chart",
		"o3101": "/overseas-futureoption/market-data", "o3105": "/overseas-futureoption/market-data", "o3106": "/overseas-futureoption/market-data",
		"COSAQ00102": "/overseas-stock/accno", "COSOQ00201": "/overseas-stock/accno", "COSOQ02701": "/overseas-stock/accno", "g3203": "/overseas-stock/chart", "g3204": "/overseas-stock/chart",
		"t2216": "/futureoption/chart", "t8461": "/futureoption/chart", "t8464": "/futureoption/chart", "t8465": "/futureoption/chart", "t8466": "/futureoption/chart",
		"o3103": "/overseas-futureoption/chart", "o3108": "/overseas-futureoption/chart", "o3117": "/overseas-futureoption/chart", "o3139": "/overseas-futureoption/chart",
	}
	orders := map[string]bool{"CSPAT00601": true, "CSPAT00701": true, "CSPAT00801": true, "COSAT00301": true, "COSAT00311": true}
	out := make(map[string]trContract, len(paths))
	for tr, path := range paths {
		out[tr] = trContract{Path: path, Order: orders[tr]}
	}
	return out
}

type ExecuteRequest struct {
	ConfirmedUSEquityPeriod bool             `json:"confirmed_us_equity_period,omitempty"`
	RequestID               string           `json:"request_id"`
	Caller                  string           `json:"caller"`
	TR                      string           `json:"tr"`
	Lane                    string           `json:"lane"`
	LogicalWorkID           string           `json:"logical_work_id,omitempty"`
	Cursor                  string           `json:"cursor,omitempty"`
	Profile                 string           `json:"profile,omitempty"`
	Continuation            string           `json:"continuation_key,omitempty"`
	Continue                bool             `json:"continuation,omitempty"`
	ExecutionWindow         *ExecutionWindow `json:"execution_window,omitempty"`
	MaxPhysicalAttempts     int              `json:"max_physical_attempts,omitempty"`
	Body                    json.RawMessage  `json:"body"`
}

type ExecutionWindow = orderguard.ExecutionWindow

type ExecuteResponse struct {
	privateResponseSHA     string
	Decision               *orderguard.ResponseDecision `json:"order_response,omitempty"`
	Session                *orderguard.ResponseTiming   `json:"session,omitempty"`
	Sent                   *bool                        `json:"sent,omitempty"`
	Code                   string                       `json:"code,omitempty"`
	KeyID                  string                       `json:"key_id,omitempty"`
	AllEligibleUnavailable bool                         `json:"all_eligible_unavailable"`
	RequestID              string                       `json:"request_id"`
	TR                     string                       `json:"tr"`
	Status                 int                          `json:"status"`
	Headers                map[string]string            `json:"headers"`
	Payload                json.RawMessage              `json:"payload,omitempty"`
	SentAt                 string                       `json:"sent_at,omitempty"`
	Result                 string                       `json:"result"`
	Retryable              bool                         `json:"retryable"`
	OutcomeUnknown         bool                         `json:"outcome_unknown"`
	QueueWaitMS            int64                        `json:"queue_wait_ms"`
	BrokerWaitMS           int64                        `json:"broker_wait_ms"`
	Attempts               int                          `json:"attempts"`
	Error                  string                       `json:"error,omitempty"`
}

// The private journal serializes its own DTO; network/transport views are
// bounded projections and never contain malformed identifier originals.
func (response ExecuteResponse) MarshalJSON() ([]byte, error) {
	type plain ExecuteResponse
	if len(response.Code) > maxOrderProjectionScalarBytes {
		response.Code = ""
	}
	if response.Decision != nil {
		d := response.Decision.PublicProjection()
		response.Decision = &d
	}
	return json.Marshal(plain(response))
}

type tokenEntry struct {
	generation uint64
	keyID      string
	value      string
	expires    time.Time
}

type Egress struct {
	pool         *prodCredentialState
	n18Book      *orderguard.PreparedBook
	orderGuard   *orderguard.Gate
	coordinator  *Coordinator
	wsSessions   *wsSessions
	baseURL      string
	appKey       string
	appSecret    string
	http         *http.Client
	contracts    map[string]trContract
	authSecrets  map[string][]byte
	authRequired bool
	mu           sync.Mutex
	tokens       map[string]tokenEntry
	tokenPending map[string]chan struct{}
	completed    map[string]dedupeEntry
	inflight     map[string]chan struct{}
	orderJournal *orderJournal
	credentials  *credentialRecorder
	now          func() time.Time
}

type nonSecretAppIdentity struct {
	Present      bool   `json:"present"`
	Length       int    `json:"length"`
	SHA256Prefix string `json:"sha256_prefix,omitempty"`
}

// CredentialIdentity is safe to expose to the scheduled diagnostic: it proves
// which configured app key the sole credential owner has without returning any
// credential bytes. Account identity stays with the Gateway account owner.
func (e *Egress) CredentialIdentity() map[string]any {
	appKey := strings.TrimSpace(e.appKey)
	identity := nonSecretAppIdentity{Present: appKey != "", Length: len(appKey)}
	if appKey != "" {
		digest := sha256.Sum256([]byte(appKey))
		identity.SHA256Prefix = hex.EncodeToString(digest[:])[:16]
	}
	return map[string]any{"app_key": identity}
}

type dedupeEntry struct {
	fingerprint      [32]byte
	fingerprintKnown bool
	terminalDurable  bool
	response         ExecuteResponse
}

func loadCallerAuthSecrets(spec string) (map[string][]byte, error) {
	secrets := map[string][]byte{}
	for _, item := range strings.Split(spec, ",") {
		parts := strings.SplitN(strings.TrimSpace(item), "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("invalid LS caller auth entry %q", item)
		}
		principal := strings.TrimSpace(parts[0])
		if _, exists := secrets[principal]; exists {
			return nil, fmt.Errorf("duplicate LS caller auth principal %q", principal)
		}
		value, err := os.ReadFile(strings.TrimSpace(parts[1]))
		if err != nil {
			return nil, fmt.Errorf("read LS caller auth principal %s: %w", principal, err)
		}
		value = bytes.TrimSpace(value)
		if len(value) < 32 {
			return nil, fmt.Errorf("LS caller auth principal %s has a short secret", principal)
		}
		secrets[principal] = value
	}
	if len(secrets) == 0 {
		return nil, errors.New("LS caller auth map is empty")
	}
	for _, required := range []string{"api-gateway", "core-engine", "ingestion", "ls-market-feed", "repair-operator"} {
		if _, ok := secrets[required]; !ok {
			return nil, fmt.Errorf("LS caller auth map is missing %s", required)
		}
	}
	return secrets, nil
}

func authPrincipalForCaller(caller string) (string, bool) {
	switch strings.TrimSpace(caller) {
	case "api-gateway", "core-engine", "ingestion", "ls-market-feed":
		return strings.TrimSpace(caller), true
	case "repair-f4", "repair-w2", "ls-socket-probe":
		return "repair-operator", true
	default:
		return "", false
	}
}

func NewEgress(coordinator *Coordinator, dataRoot string) (*Egress, error) {
	authRequired := strings.ToLower(strings.TrimSpace(os.Getenv("LS_COORDINATOR_AUTH_REQUIRED"))) != "false"
	secrets := map[string][]byte{}
	if authRequired {
		var err error
		secrets, err = loadCallerAuthSecrets(strings.TrimSpace(os.Getenv("LS_COORDINATOR_AUTH_KEYS")))
		if err != nil {
			return nil, fmt.Errorf("LS coordinator caller auth: %w", err)
		}
	}
	appKey, appSecret, err := loadProdCredential(strings.TrimSpace(os.Getenv("LS_COORDINATOR_CREDENTIALS_DIR")),
		os.Getenv("LS_PROD_APP"), os.Getenv("LS_PROD_SEC"))
	if err != nil {
		return nil, fmt.Errorf("LS PROD credential: %w", err)
	}
	egress := &Egress{
		orderGuard:  orderguard.NewGate(),
		coordinator: coordinator,
		baseURL:     strings.TrimRight(envDefault("LS_PROD_URL", "https://openapi.ls-sec.co.kr:8080"), "/"),
		appKey:      appKey, appSecret: appSecret,
		http: &http.Client{Timeout: brokerHTTPTimeout, Transport: ipv4Transport()}, contracts: officialTRContracts(),
		authSecrets: secrets, authRequired: authRequired, tokens: map[string]tokenEntry{}, tokenPending: map[string]chan struct{}{},
		completed: map[string]dedupeEntry{}, inflight: map[string]chan struct{}{},
		orderJournal: newOrderJournal(dataRoot),
		credentials:  newCredentialRecorder(dataRoot),
		now:          time.Now,
	}
	egress.pool = newProdCredentialState(egress.appKey, egress.appSecret)
	coordinator.setPool(egress.pool)
	// LS limits sessions per app key. All WTS sockets use this PROD key:
	// wsTokenForKey explicitly rejects every other key.
	egress.wsSessions, err = newWSSessions(coordinator, keyFingerprint(egress.appKey))
	if err != nil {
		return nil, err
	}
	egress.initN18(dataRoot)
	egress.restoreUnresolvedOrders()
	journalEntries, err := egress.orderJournal.restore(egress.contracts)
	if err != nil {
		return nil, fmt.Errorf("restore LS order dedupe journal: %w", err)
	}
	for key, entry := range egress.completed {
		journalEntry, exists := journalEntries[key]
		if exists && journalEntry.terminalDurable {
			continue
		}
		if exists && journalEntry.fingerprintKnown {
			entry.fingerprint = journalEntry.fingerprint
			entry.fingerprintKnown = true
		}
		if contract, ok := egress.contracts[entry.response.TR]; ok && contract.Order {
			normalized, normalizeErr := normalizeOrderTerminalResponse(entry.response)
			if normalizeErr != nil {
				normalized = orderProjectionFailure(entry.response)
			}
			entry.response = normalized
		}
		if err := egress.orderJournal.appendLegacy(key, entry); err != nil {
			return nil, fmt.Errorf("migrate legacy LS order dedupe entry: %w", err)
		}
		entry.terminalDurable = true
		journalEntries[key] = entry
	}
	for key, entry := range journalEntries {
		egress.completed[key] = entry
	}
	return egress, nil
}

func (e *Egress) observeCredential(operationClass, resultClass string) {
	if e == nil || e.credentials == nil {
		return
	}
	if err := e.credentials.Record(operationClass, resultClass); err != nil {
		log.Printf("LS credential observation recorder failed: %v", err)
	}
}

func (e *Egress) CredentialStatus() map[string]any {
	status := credentialObservationStatus{}
	if e != nil && e.credentials != nil {
		status = e.credentials.Snapshot()
	}
	return map[string]any{
		"credentials": []map[string]any{{
			"id": "ls:prod", "owner": "ls-coordinator", "credential_kind": "api_key",
			"configured": e != nil && e.appKey != "" && e.appSecret != "", "masked": "configured",
			"last_operation_class": status.LastOperationClass, "last_result_class": status.LastResultClass,
			"last_observed_at": status.LastObservedAt, "last_success_at": status.LastSuccessAt,
			"last_failure_at": status.LastFailureAt,
		}},
	}
}

func (e *Egress) restoreUnresolvedOrders() {
	type transportEvent struct {
		Kind      string           `json:"kind"`
		RequestID string           `json:"request_id"`
		Caller    string           `json:"caller"`
		TR        string           `json:"tr"`
		Response  *ExecuteResponse `json:"response,omitempty"`
	}
	pending := map[string]transportEvent{}
	paths := make([]string, 0, e.coordinator.ledgerKeep+1)
	for index := e.coordinator.ledgerKeep; index >= 1; index-- {
		paths = append(paths, fmt.Sprintf("%s.%d", e.coordinator.ledger, index))
	}
	paths = append(paths, e.coordinator.ledger)
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 64<<10), 1<<20)
		for scanner.Scan() {
			var event transportEvent
			if json.Unmarshal(scanner.Bytes(), &event) != nil || event.RequestID == "" || event.Caller == "" {
				continue
			}
			key := event.Caller + "|" + event.RequestID
			switch event.Kind {
			case "send_started":
				pending[key] = event
			case "send_terminal":
				contract, isOrder := e.contracts[event.TR]
				if !isOrder || !contract.Order {
					delete(pending, key)
					continue
				}
				response := ExecuteResponse{RequestID: event.RequestID, TR: event.TR, Result: "outcome_unknown", OutcomeUnknown: true, Retryable: false, Error: "terminal order response from an older ledger cannot be replayed safely"}
				if event.Response != nil {
					response = *event.Response
					response.RequestID = event.RequestID
					response.TR = event.TR
				}
				e.completed[key] = dedupeEntry{response: response}
				delete(pending, key)
			}
		}
		_ = file.Close()
	}
	for key, event := range pending {
		contract, ok := e.contracts[event.TR]
		if !ok || !contract.Order {
			continue
		}
		e.completed[key] = dedupeEntry{response: ExecuteResponse{
			RequestID: event.RequestID, TR: event.TR, Result: "outcome_unknown",
			OutcomeUnknown: true, Retryable: false,
			Error: "send_started was durable but no terminal result survived coordinator restart",
		}}
	}
}

func envDefault(key, fallback string) string {
	return envx.TrimmedDefault(key, fallback)
}

// executeInvalid marks a request that violates the execute contract.
type executeInvalid struct{ error }

func (e executeInvalid) Unwrap() error { return e.error }

// executeUnavailable marks a readiness, credential issuance, or durability failure.
type executeUnavailable struct{ error }

func (e executeUnavailable) Unwrap() error { return e.error }

func (e *Egress) Ready() error {
	if err := e.coordinator.Ready(); err != nil {
		return err
	}
	return e.dependenciesReady()
}

func (e *Egress) admissionReady() error {
	if err := e.coordinator.admissionReady(); err != nil {
		return err
	}
	return e.dependenciesReady()
}

func (e *Egress) executeReady(order bool) error {
	if order {
		return e.Ready()
	}
	return e.admissionReady()
}

func (e *Egress) dependenciesReady() error {
	if err := e.orderJournal.Ready(); err != nil {
		return err
	}
	if e.authRequired && len(e.authSecrets) < 5 {
		return errors.New("auth secret unavailable")
	}
	if e.pool.key == nil {
		return errCredentialUnavailable
	}
	return nil
}

func (e *Egress) Authenticate(body []byte, signature, caller string) bool {
	if !e.authRequired {
		return true
	}
	principal, ok := authPrincipalForCaller(caller)
	if !ok {
		return false
	}
	secret, ok := e.authSecrets[principal]
	if !ok {
		return false
	}
	provided, err := hex.DecodeString(strings.TrimSpace(signature))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	return hmac.Equal(mac.Sum(nil), provided)
}

func validateExecuteRequest(req ExecuteRequest, contract trContract) error {
	if req.Profile != "" && req.Profile != "prod" {
		return errors.New("LS coordinator supports only the configured prod profile")
	}
	if strings.TrimSpace(req.RequestID) == "" || strings.TrimSpace(req.Caller) == "" || strings.TrimSpace(req.LogicalWorkID) == "" {
		return errors.New("request_id, caller and logical_work_id are required")
	}
	if len(req.RequestID) > 256 || len(req.Caller) > 64 || len(req.TR) > 64 || len(req.Lane) > 64 || len(req.Profile) > 64 {
		return errors.New("request identity fields exceed their bounded transport contract")
	}
	if len(req.LogicalWorkID) > 512 || len(req.Cursor) > 512 || len(req.Continuation) > 4096 {
		return errors.New("request work or continuation fields exceed their bounded transport contract")
	}
	if len(req.Body) == 0 || len(req.Body) > 1<<20 {
		return errors.New("body must be a JSON object no larger than 1MiB")
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(req.Body, &object); err != nil || len(object) != 1 {
		return errors.New("body must contain exactly one TR input block")
	}
	for key := range object {
		if !strings.HasPrefix(key, req.TR+"InBlock") {
			return fmt.Errorf("body block %q does not belong to TR %s", key, req.TR)
		}
	}
	if req.TR == "t8451" {
		// docs/broker-apis LS t8451: exchgubun is a required 1-character field
		// (K:KRX / N:NXT / U:통합). The broker silently treats any other value as
		// KRX, which would return the wrong venue's series without an error, so an
		// empty or unknown code is rejected before any send.
		var blocks map[string]map[string]any
		if json.Unmarshal(req.Body, &blocks) != nil {
			return errors.New("t8451 input block must be an object")
		}
		venue, _ := blocks["t8451InBlock"]["exchgubun"].(string)
		if venue != "K" && venue != "N" && venue != "U" {
			return errors.New("t8451 exchgubun must be K, N or U")
		}
	}
	if req.TR == "t8412" || req.TR == "t8452" {
		// docs/broker-apis LS t8412/t8452 (ls_t8412_detail_20261111.json:102,
		// ls_t8452_detail_20261111.json:110, in force since 2026-10-22): krx_mmk_gubun
		// is a required 1-character field (Y regular session only; a blank
		// returns the whole series). Only those two values pass; the caller chooses which, but
		// the coordinator never sends a minute-chart request that omits it.
		var blocks map[string]map[string]any
		if json.Unmarshal(req.Body, &blocks) != nil {
			return fmt.Errorf("%s input block must be an object", req.TR)
		}
		gubun, ok := blocks[req.TR+"InBlock"]["krx_mmk_gubun"].(string)
		if !ok || (gubun != "Y" && gubun != " ") {
			return fmt.Errorf("%s krx_mmk_gubun is required: \"Y\" for the regular session or one blank for all", req.TR)
		}
	}
	lane, err := parseLane(req.Lane)
	if err != nil {
		return err
	}
	if contract.Order && lane != LaneExecution {
		return errors.New("order TR requires execution/account-critical lane")
	}
	upperTR := strings.ToUpper(req.TR)
	if !contract.Order && lane == LaneExecution && !strings.Contains(upperTR, "AQ") && !strings.Contains(upperTR, "OQ") && req.TR != "t0424" && req.TR != "t0425" {
		return errors.New("market-data TR cannot claim execution lane")
	}
	return authorizeCaller(req.Caller, req.TR, lane, contract.Order)
}

func (e *Egress) nowUTC() time.Time {
	if e.now == nil {
		return time.Now().UTC()
	}
	return e.now().UTC()
}

func sameExecutionWindow(left, right *ExecutionWindow) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

var repairTRAllowlist = map[string]map[string]struct{}{
	"repair-f4": {"t8452": {}},
	"repair-w2": {"t8412": {}, "t8452": {}},
}

// ingestionTRAllowlist is the complete broker transport surface available to
// the Track E single writer.  It is intentionally independent from the broad
// core-engine read principal: a queue worker may use only background,
// non-order historical sources and cannot turn a manifest typo into another TR.
var ingestionTRAllowlist = map[string]struct{}{
	"t8451": {}, "t8452": {}, "g3203": {}, "g3204": {},
	"t8429": {}, "t3518": {}, "t9943": {},
	"t2216": {}, "t8461": {}, "t8464": {}, "t8465": {}, "t8466": {},
	"o3103": {}, "o3108": {}, "o3117": {}, "o3139": {},
}

func authorizeCaller(caller, tr string, lane Lane, order bool) error {
	caller = strings.TrimSpace(caller)
	if tr == "t8412" && (caller != "repair-w2" || lane != LaneBackground || order) {
		return errors.New("t8412 is authorized only for repair-w2 in the background lane")
	}
	switch caller {
	case "api-gateway":
		return nil
	case "core-engine":
		if order {
			return errors.New("core-engine is not authorized for direct LS order TRs")
		}
		return nil
	case "ingestion":
		if lane != LaneBackground {
			return errors.New("ingestion caller requires background lane")
		}
		if order {
			return errors.New("ingestion caller cannot submit orders")
		}
		if _, allowed := ingestionTRAllowlist[tr]; !allowed {
			return fmt.Errorf("ingestion caller is not authorized for TR %s", tr)
		}
		return nil
	case "ls-market-feed":
		if tr != "t8436" || lane != LaneLiveRefresh || order {
			return errors.New("feed may execute only live-refresh t8436 or request /v2/ws-token")
		}
		return nil
	case "repair-f4", "repair-w2":
		if lane != LaneBackground {
			return errors.New("repair caller requires background lane")
		}
		if order {
			return errors.New("repair caller cannot submit orders")
		}
		if _, allowed := repairTRAllowlist[caller][tr]; !allowed {
			return fmt.Errorf("repair caller %s is not authorized for TR %s", caller, tr)
		}
		return nil
	case "ls-socket-probe":
		return errors.New("LS probe caller may request only /v2/ws-token")
	default:
		return fmt.Errorf("unknown LS coordinator caller %q", caller)
	}
}

func classifyLSRead(status int, payload []byte, transportErr error) string {
	if transportErr != nil {
		return "transport_error"
	}
	code := orderguard.LSResponseCode(payload)
	if status == http.StatusTooManyRequests || code == "IGW00201" {
		return "throttle"
	}
	if status >= 500 {
		return "http_5xx"
	}
	if status >= 400 {
		return "http_4xx"
	}
	if len(bytes.TrimSpace(payload)) == 0 || code == "IGW40011" {
		return "empty"
	}
	var envelope struct {
		Code string `json:"rsp_cd"`
	}
	if json.Unmarshal(payload, &envelope) == nil && envelope.Code != "" && !lsSuccessResponseCode(envelope.Code) {
		return "broker_rejected"
	}
	return "success"
}

func lsInvalidToken(payload []byte) bool { return orderguard.LSResponseCode(payload) == "IGW00121" }

// LS uses endpoint-specific completion codes. In particular, domestic order
// acceptance and cancellation are not represented by the read-only 00136 code.
func lsSuccessResponseCode(code string) bool { return orderguard.LSSuccessResponseCode(code) }

const (
	orderTerminalProjectionVersion = 1
	maxOrderProjectedPayloadBytes  = 16 << 10
	maxOrderProjectionScalarBytes  = 2 << 10
)

type orderProjectionContract struct {
	block  string
	fields []string
}

func orderProjectionForTR(tr string) (orderProjectionContract, bool) {
	domestic := []string{"RecCnt", "OrdNo", "OrdTime", "OrdMktCode", "OrdPtnCode", "ShtnIsuNo", "SpareOrdNo"}
	switch strings.TrimSpace(tr) {
	case "CSPAT00601":
		return orderProjectionContract{block: "CSPAT00601OutBlock2", fields: domestic}, true
	case "CSPAT00701":
		return orderProjectionContract{block: "CSPAT00701OutBlock2", fields: append(append([]string{}, domestic...), "PrntOrdNo")}, true
	case "CSPAT00801":
		return orderProjectionContract{block: "CSPAT00801OutBlock2", fields: append(append([]string{}, domestic...), "PrntOrdNo")}, true
	case "COSAT00301":
		return orderProjectionContract{block: "COSAT00301OutBlock2", fields: []string{"RecCnt", "OrdNo"}}, true
	case "COSAT00311":
		return orderProjectionContract{block: "COSAT00311OutBlock2", fields: []string{"RecCnt", "OrdNo"}}, true
	default:
		return orderProjectionContract{}, false
	}
}

func boundedOrderScalar(raw json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || len(trimmed) > maxOrderProjectionScalarBytes {
		return nil, false
	}
	var value any
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return nil, false
	}
	switch value.(type) {
	case nil, string, float64, bool:
		return append(json.RawMessage(nil), trimmed...), true
	default:
		return nil, false
	}
}

func projectOrderTerminalPayload(tr string, payload json.RawMessage, result string) (json.RawMessage, error) {
	contract, ok := orderProjectionForTR(tr)
	if !ok {
		return nil, fmt.Errorf("order response projection is undefined for TR %s", tr)
	}
	if len(bytes.TrimSpace(payload)) == 0 {
		if result == "success" || result == "broker_rejected" {
			return nil, errors.New("terminal broker response has no projectable payload")
		}
		return nil, nil
	}
	var source map[string]json.RawMessage
	if err := json.Unmarshal(payload, &source); err != nil {
		return nil, fmt.Errorf("decode order terminal payload: %w", err)
	}
	projected := map[string]json.RawMessage{}
	for _, name := range []string{"rsp_cd", "rsp_msg", "message"} {
		if value, keep := boundedOrderScalar(source[name]); keep {
			projected[name] = value
		}
	}
	var blockSource map[string]json.RawMessage
	if rawBlock, exists := source[contract.block]; exists {
		if err := json.Unmarshal(rawBlock, &blockSource); err != nil {
			return nil, fmt.Errorf("decode %s: %w", contract.block, err)
		}
	}
	blockProjected := map[string]json.RawMessage{}
	for _, name := range contract.fields {
		if value, keep := boundedOrderScalar(blockSource[name]); keep {
			blockProjected[name] = value
		}
	}
	if len(blockProjected) > 0 {
		encodedBlock, err := json.Marshal(blockProjected)
		if err != nil {
			return nil, err
		}
		projected[contract.block] = encodedBlock
	}
	encoded, err := json.Marshal(projected)
	if err != nil {
		return nil, err
	}
	if len(encoded) > maxOrderProjectedPayloadBytes {
		return nil, errors.New("projected order response exceeds its size contract")
	}
	return encoded, nil
}

func boundedOrderText(value string) string {
	if len(value) <= maxOrderProjectionScalarBytes {
		return value
	}
	return value[:maxOrderProjectionScalarBytes]
}

func boundedOrderHeaders(headers map[string]string) map[string]string {
	bounded := map[string]string{}
	for _, key := range []string{"tr_cont", "tr_cont_key", "content-type"} {
		if value := boundedOrderText(headers[key]); value != "" {
			bounded[key] = value
		}
	}
	return bounded
}

func normalizeOrderTerminalResponse(response ExecuteResponse) (ExecuteResponse, error) {
	if response.Result == "blocked" && response.Sent != nil && !*response.Sent && !response.OutcomeUnknown && response.Status == 0 && response.Code != "" {
		response.Headers = boundedOrderHeaders(response.Headers)
		response.Error = boundedOrderText(response.Error)
		response.Retryable = false
		return response, nil
	}

	if response.Decision != nil && !response.Decision.Supported() {
		d := orderguard.DecideOrderResponse(orderguard.ResponseInput{})
		response.Decision = &d
		response.OutcomeUnknown = true
	}
	if response.OutcomeUnknown {
		if response.Decision != nil {
			d := response.Decision.Unproven()
			response.Decision = &d
		}
		response.Result = "outcome_unknown"
		response.Payload = nil
		response.Headers = boundedOrderHeaders(response.Headers)
		response.Retryable = false
		return response, nil
	}

	if response.Decision == nil && !response.OutcomeUnknown {
		// Legacy journals had no semantic result. Classify their bound reply
		// once with the shared module; never upgrade an explicit unknown.
		d := orderguard.ClassifyOrderResponse("ls", "", response.TR, response.Status, response.Payload, true)
		response.Decision = &d
		switch d.Outcome {
		case orderguard.ResponseAccepted:
			response.Result = "success"
		case orderguard.ResponseRejected:
			response.Result = "broker_rejected"
		default:
			response.Result = "outcome_unknown"
			response.OutcomeUnknown = true
		}
	}
	if response.Decision != nil && response.Decision.Outcome == orderguard.ResponseRejected {
		payload, err := projectOrderTerminalPayload(response.TR, response.Payload, "http_4xx")
		if err != nil {
			payload = nil
		}
		response.Payload = payload
		response.Headers = boundedOrderHeaders(response.Headers)
		response.Retryable = false
		return response, nil
	}

	payload, err := projectOrderTerminalPayload(response.TR, response.Payload, response.Result)
	if err != nil {
		return ExecuteResponse{}, err
	}
	response.Headers = boundedOrderHeaders(response.Headers)
	response.Payload = payload
	if response.OutcomeUnknown && response.Result == "success" {
		response.Result = "outcome_unknown"
	}
	response.Error = boundedOrderText(response.Error)
	response.Retryable = false
	return response, nil
}

func orderProjectionFailure(response ExecuteResponse) ExecuteResponse {
	var decision *orderguard.ResponseDecision
	if response.Decision != nil {
		d := response.Decision.Unproven()
		decision = &d
	}
	return ExecuteResponse{Decision: decision,
		RequestID: response.RequestID, TR: response.TR, Status: response.Status,
		Headers: boundedOrderHeaders(response.Headers), SentAt: response.SentAt,
		Result: "outcome_unknown", Retryable: false, OutcomeUnknown: true,
		QueueWaitMS: response.QueueWaitMS, BrokerWaitMS: response.BrokerWaitMS,
		Attempts: response.Attempts,
		Error:    "order terminal response did not satisfy the safe projection contract; reconcile before a new request ID",
	}
}

func (e *Egress) token(ctx context.Context, profile string) (string, error) {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		profile = "prod"
	}
	if profile != "prod" {
		return "", errors.New("LS coordinator supports only the configured prod profile")
	}
	e.recoverCredentials(ctx, false)
	return e.tokenFor(ctx, profile, e.appKey, e.appSecret, "ls:prod")
}

// REST and WS share this exact key identity and generation. Only an OAuth
// credential rejection quarantines the key before waking singleflight waiters.
func (e *Egress) tokenFor(ctx context.Context, cacheID, appKey, appSecret, logical string) (string, error) {
	entry, err := e.tokenLease(ctx, appKey, appSecret, logical, false, false)
	return entry.value, err
}

// LS expires tokens at the first 07:00 KST after issuance, regardless of an
// overlong expires_in. Explicit market time keeps host TZ out of this contract.
func lsDailyTokenExpiry(now time.Time) (time.Time, error) {
	location, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		return time.Time{}, err
	}
	local := now.In(location)
	cutoff := time.Date(local.Year(), local.Month(), local.Day(), 7, 0, 0, 0, location)
	if !now.Before(cutoff) {
		cutoff = cutoff.AddDate(0, 0, 1)
	}
	return cutoff, nil
}

func (e *Egress) tokenLease(ctx context.Context, appKey, appSecret, logical string, probe, waitForLedger bool) (tokenEntry, error) {
	id := keyFingerprint(appKey)
	credential, ok := e.pool.credential(id)
	if !ok {
		return tokenEntry{}, errCredentialUnavailable
	}
	appKey, appSecret = credential.App, credential.Sec
	for {
		now := e.nowUTC()
		cutoff, err := lsDailyTokenExpiry(now)
		if err != nil {
			return tokenEntry{}, err
		}
		e.mu.Lock()
		if !probe && !e.pool.healthy(id) {
			e.mu.Unlock()
			return tokenEntry{}, errCredentialUnavailable
		}
		cached := e.tokens[id]
		// A daily-capped token stays usable until 07:00, including tokens
		// issued at 06:55-07:00. Applying the five-minute margin there would
		// mint again on every request. Other expiries keep the usual margin.
		usable := now.Add(5*time.Minute).Before(cached.expires) ||
			(cached.expires.Equal(cutoff) && now.Before(cached.expires))
		if !probe && cached.value != "" && usable {
			e.mu.Unlock()
			return cached, nil
		}
		if pending, ok := e.tokenPending[id]; ok {
			e.mu.Unlock()
			select {
			case <-ctx.Done():
				return tokenEntry{}, ctx.Err()
			case <-pending:
				continue
			}
		}
		pending := make(chan struct{})
		e.tokenPending[id] = pending
		e.mu.Unlock()
		value, expires, err := e.issueToken(ctx, id, appKey, appSecret, logical, waitForLedger)
		e.mu.Lock()
		entry := tokenEntry{value: value, expires: expires, keyID: id, generation: cached.generation + 1}
		if err == nil {
			e.tokens[id] = entry
			if probe {
				e.coordinator.recoverKey(id)
			}
		} else if errors.Is(err, errCredentialUnavailable) {
			e.coordinator.quarantine(id)
		} else if probe {
			// Issuance ended without an authentication verdict. Keep the prior
			// quarantine unchanged and release only this probe's in-flight flag.
			e.pool.mu.Lock()
			h := e.pool.health[id]
			h.Probing = false
			e.pool.health[id] = h
			e.pool.mu.Unlock()
		}
		delete(e.tokenPending, id)
		close(pending)
		e.mu.Unlock()
		if err != nil {
			return tokenEntry{}, err
		}
		return entry, nil
	}
}
func (e *Egress) invalidateGeneration(rejected tokenEntry) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	cached, ok := e.tokens[rejected.keyID]
	if ok && cached.generation == rejected.generation && cached.value == rejected.value {
		cached.expires = time.Time{}
		e.tokens[rejected.keyID] = cached
		return true
	}
	return false
}
func (e *Egress) recoverCredentials(ctx context.Context, waitForLedger bool) {
	if k := e.pool.key; k != nil && e.pool.beginProbe(k.ID) {
		_, _ = e.tokenLease(ctx, k.App, k.Sec, "ls:prod", true, waitForLedger)
	}
}
func (e *Egress) checkCredentialBoundary(permit Permit, entry tokenEntry, request *http.Request) error {
	if entry.keyID != permit.KeyID || request.Header.Get("authorization") != "Bearer "+entry.value {
		return errors.New("credential/permit mismatch")
	}
	if _, ok := e.pool.credential(permit.KeyID); !ok {
		return errors.New("credential policy mismatch")
	}
	deadline, _ := request.Context().Deadline()
	return e.coordinator.BeginSend(permit, entry.keyID, deadline)
}

func (e *Egress) issueToken(ctx context.Context, profile, appKey, appSecret, logical string, waitForLedger bool) (string, time.Time, error) {
	ready := e.Ready
	if waitForLedger {
		ready = e.admissionReady
	}
	if err := ready(); err != nil {
		return "", time.Time{}, err
	}
	permit, err := e.coordinator.Acquire(ctx, AcquireRequest{Caller: "ls-coordinator-egress", TR: "oauth2-token", Lane: "execution/account-critical", WorkUnit: "oauth:" + profile, targetKey: keyFingerprint(appKey), hold: true})
	if err != nil {
		return "", time.Time{}, err
	}
	defer e.coordinator.Release(permit)
	if permit.KeyID != keyFingerprint(appKey) {
		return "", time.Time{}, errors.New("OAuth credential/permit mismatch")
	}
	form := url.Values{"grant_type": {"client_credentials"}, "appkey": {appKey}, "appsecretkey": {appSecret}, "scope": {"oob"}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	started := time.Now().UTC()
	if err := e.coordinator.AppendTransportEvent(permit, "send_started", started, "", "ls-coordinator-egress"); err != nil {
		return "", time.Time{}, err
	}
	if err := e.coordinator.BeginSend(permit, keyFingerprint(appKey), time.Time{}); err != nil {
		return "", time.Time{}, err
	}
	client := *e.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	issuedAt := e.nowUTC()
	response, transportErr := client.Do(request)
	status := 0
	payload := []byte(nil)
	if response != nil {
		status = response.StatusCode
		payload, _ = io.ReadAll(io.LimitReader(response.Body, 2<<20))
		_ = response.Body.Close()
	}
	// Caller cancellation is neither a credential failure nor a provider failure.
	// Preserve the reserved send interval, but do not record a failed attempt.
	if ctx.Err() != nil {
		return "", time.Time{}, ctx.Err()
	}
	result := classifyLSRead(status, payload, transportErr)
	credentialResult := result
	if credentialResult != "success" {
		credentialResult += "_failure"
	}
	if logical == "ls:prod" {
		e.observeCredential("token", credentialResult)
	} else if e.credentials != nil {
		if err := e.credentials.RecordFor(logical, "token", credentialResult); err != nil {
			log.Printf("LS credential observation recorder failed: %v", err)
		}
	}
	e.coordinator.ReportTransport(ctx, transportErr, Report{KeyID: permit.KeyID, ID: permit.ID, Caller: "ls-coordinator-egress", TR: "oauth2-token", Lane: permit.Lane, Sent: true, Result: result, Done: true, Detail: fmt.Sprintf("HTTP %d", status)})
	if transportErr != nil {
		return "", time.Time{}, transportErr
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "", time.Time{}, fmt.Errorf("%w: LS OAuth status=%d", errCredentialUnavailable, status)
	}
	if status < 200 || status >= 300 {
		return "", time.Time{}, fmt.Errorf("LS OAuth status=%d", status)
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(payload, &parsed); err != nil || strings.TrimSpace(parsed.AccessToken) == "" {
		return "", time.Time{}, errors.New("LS OAuth response missing access_token")
	}
	if parsed.ExpiresIn <= 0 {
		parsed.ExpiresIn = 12 * 60 * 60
	}
	cutoff, err := lsDailyTokenExpiry(issuedAt)
	if err != nil {
		return "", time.Time{}, err
	}
	expires := issuedAt.Add(time.Duration(parsed.ExpiresIn) * time.Second)
	if cutoff.Before(expires) {
		expires = cutoff
	}
	return parsed.AccessToken, expires, nil
}

func (e *Egress) Execute(ctx context.Context, req ExecuteRequest) (ExecuteResponse, error) {
	// Own the exact bytes through queue waits and final classification.
	req.Body = append(json.RawMessage(nil), req.Body...)
	if req.ExecutionWindow != nil {
		w := *req.ExecutionWindow
		req.ExecutionWindow = &w
	}
	contract, ok := e.contracts[req.TR]
	if !ok {
		return ExecuteResponse{}, executeInvalid{fmt.Errorf("LS TR %s has no transport allowlist entry", req.TR)}
	}
	if err := validateExecuteRequest(req, contract); err != nil {
		return ExecuteResponse{}, executeInvalid{err}
	}
	if err := e.executeReady(contract.Order); err != nil {
		if errors.Is(err, errCredentialUnavailable) {
			return e.credentialUnavailable(req, 0), nil
		}
		return ExecuteResponse{}, executeUnavailable{err}
	}
	fingerprintBody, _ := json.Marshal(req)
	fingerprint := sha256.Sum256(fingerprintBody)
	key := strings.TrimSpace(req.Caller) + "|" + strings.TrimSpace(req.RequestID)
	for {
		e.mu.Lock()
		if prior, exists := e.completed[key]; exists {
			e.mu.Unlock()
			if prior.fingerprintKnown && prior.fingerprint != fingerprint {
				return ExecuteResponse{}, executeInvalid{errors.New("request_id was reused with a different LS payload")}
			}
			return prior.response, nil
		}
		if pending, exists := e.inflight[key]; exists {
			e.mu.Unlock()
			select {
			case <-ctx.Done():
				return ExecuteResponse{}, ctx.Err()
			case <-pending:
				continue
			}
		}
		pending := make(chan struct{})
		e.inflight[key] = pending
		e.mu.Unlock()
		response, err := e.executeOwned(ctx, req, contract, fingerprint)
		e.mu.Lock()
		delete(e.inflight, key)
		if err == nil {
			e.completed[key] = dedupeEntry{fingerprint: fingerprint, fingerprintKnown: true, response: response}
			if len(e.completed) > 10_000 {
				for oldKey, oldEntry := range e.completed {
					if oldContract, exists := e.contracts[oldEntry.response.TR]; exists && oldContract.Order {
						continue
					}
					delete(e.completed, oldKey)
					if len(e.completed) <= 8_000 {
						break
					}
				}
			}
		}
		close(pending)
		e.mu.Unlock()
		return response, err
	}
}

func (e *Egress) executeOwned(ctx context.Context, req ExecuteRequest, contract trContract, fingerprint [sha256.Size]byte) (ExecuteResponse, error) {
	if supervised, ok := ctx.Value(n18ExecutionKey{}).(*n18Execution); ok {
		return e.n18ExecuteOwned(ctx, req, fingerprint, supervised)
	}
	if err := e.n18Gate(req, contract); err != nil {
		return ExecuteResponse{}, err
	}
	e.recoverCredentials(ctx, !contract.Order)
	if err := ctx.Err(); err != nil {
		return ExecuteResponse{}, err
	}
	// A recovery probe may have waited while the scheduler or ledger failed.
	// Recheck readiness before interpreting the still-quarantined key.
	if err := e.executeReady(contract.Order); err != nil {
		if errors.Is(err, errCredentialUnavailable) {
			return e.credentialUnavailable(req, 0), nil
		}
		return ExecuteResponse{}, executeUnavailable{err}
	}
	maxAttempts := 3
	if contract.Order {
		maxAttempts = 1
	} else if req.MaxPhysicalAttempts > 0 && req.MaxPhysicalAttempts < maxAttempts {
		maxAttempts = req.MaxPhysicalAttempts
	}
	var out ExecuteResponse
	refreshedKeys := map[string]bool{}
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		permit, err := e.coordinator.Acquire(ctx, AcquireRequest{Caller: req.Caller, TR: req.TR, Lane: req.Lane, Cursor: req.Cursor, WorkUnit: req.LogicalWorkID, ExecutionWindow: req.ExecutionWindow, MaxPhysicalAttempts: req.MaxPhysicalAttempts, hold: true})
		if errors.Is(err, errCredentialUnavailable) {
			return e.credentialUnavailable(req, attempt-1), nil
		}
		if err != nil {
			return ExecuteResponse{}, executeUnavailable{err}
		}
		release := sync.OnceFunc(func() { e.coordinator.Release(permit) })
		defer release()
		credential, ok := e.pool.credential(permit.KeyID)
		if !ok {
			return ExecuteResponse{}, executeUnavailable{errors.New("unknown permit credential")}
		}
		logical := "ls:key:" + credential.ID
		if credential.Prod {
			logical = "ls:prod"
		}
		entry, tokenErr := e.tokenLease(ctx, credential.App, credential.Sec, logical, false, !contract.Order)
		if tokenErr != nil {
			release()
			if ctx.Err() != nil {
				return ExecuteResponse{}, ctx.Err()
			}
			if !errors.Is(tokenErr, errCredentialUnavailable) {
				return ExecuteResponse{}, executeUnavailable{tokenErr}
			}
			if e.pool.allUnavailable(req.TR, req.Lane) {
				return e.credentialUnavailable(req, attempt-1), nil
			}
			attempt--
			continue // no business send; finite keys are quarantined
		}
		token := entry.value
		if !sameExecutionWindow(req.ExecutionWindow, permit.ExecutionWindow) {
			return ExecuteResponse{}, executeUnavailable{errors.New("coordinator permit lost execution_window")}
		}

		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+contract.Path, bytes.NewReader(req.Body))
		if err != nil {
			return ExecuteResponse{}, executeUnavailable{err}
		}
		httpReq.Header.Set("Content-Type", "application/json; charset=utf-8")
		httpReq.Header.Set("authorization", "Bearer "+token)
		httpReq.Header.Set("tr_cd", req.TR)
		if req.Continue || req.Continuation != "" {
			httpReq.Header.Set("tr_cont", "Y")
			httpReq.Header.Set("tr_cont_key", req.Continuation)
		} else {
			httpReq.Header.Set("tr_cont", "N")
			httpReq.Header.Set("tr_cont_key", "")
		}
		sentAt := e.nowUTC()
		if contract.Order {
			if err := e.orderJournal.appendStarted(req, fingerprint); err != nil {
				return ExecuteResponse{}, executeUnavailable{fmt.Errorf("persist order dedupe before send: %w", err)}
			}
		}
		if err := e.coordinator.AppendTransportEvent(permit, "send_started", sentAt, req.RequestID, req.Caller); err != nil {
			if contract.Order {
				// The broker was not reached, but the durable started marker must remain
				// conservative across a crash. Return a terminal in-memory result so this
				// process also cannot resend the same request ID.
				out := ExecuteResponse{
					RequestID: req.RequestID, TR: req.TR, Result: "outcome_unknown",
					Headers:        map[string]string{},
					OutcomeUnknown: true, Retryable: false,
					Error: "order transport ledger failed before broker send; reconcile before a new request ID",
				}
				// The standalone order journal is still healthy here. Persist the exact
				// response so a restart cannot turn the same request ID into a resend or
				// a differently worded terminal result.
				if journalErr := e.orderJournal.appendTerminal(req, fingerprint, out); journalErr != nil {
					out.Error = "order transport ledger and terminal dedupe journal failed before broker send; reconcile before a new request ID"
				}
				return out, nil
			}
			return ExecuteResponse{}, executeUnavailable{err}
		}

		if contract.Order && (httpReq.URL.RequestURI() != contract.Path || httpReq.Header.Get("tr_cd") != req.TR) {
			return ExecuteResponse{}, orderguard.Invalid()
		}
		copied := *e.http
		copied.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client := &copied
		if guardsResponse(permit.Lane) {
			// Share the existing HTTP upper bound with the scheduler's flight lease.
			// Orders/account-critical requests keep their original context and timing.
			timeout := client.Timeout
			if timeout <= 0 {
				timeout = brokerHTTPTimeout
			}
			sendContext, cancelSend := context.WithTimeout(httpReq.Context(), timeout)
			defer cancelSend()
			httpReq = httpReq.WithContext(sendContext)
		}
		if err := e.checkCredentialBoundary(permit, entry, httpReq); err != nil {
			if errors.Is(err, errCredentialUnavailable) {
				release()
				if !contract.Order && !e.pool.allUnavailable(req.TR, req.Lane) {
					attempt-- // quarantine raced token preparation; no physical send consumed
					continue
				}
				return e.credentialUnavailable(req, attempt-1), nil
			}
			return ExecuteResponse{}, executeUnavailable{err}
		}

		if err := e.n18Gate(req, contract); err != nil {
			out := sessionBlocked(req, err)
			// Complete the existing started marker with a known no-send terminal.
			var journalErr error
			if contract.Order {
				journalErr = e.orderJournal.appendTerminal(req, fingerprint, out)
			}
			ledgerErr := e.coordinator.AppendTransportTerminal(permit, time.Now().UTC(), req.RequestID, req.Caller, out)
			if journalErr != nil || ledgerErr != nil {
				// A storage failure cannot turn a proven pre-send rejection into
				// a claim that a broker may have received the order. The failed
				// journal retains its existing unhealthy/readiness fence.
				out.Error = fmt.Sprintf("%s; 미전송 결과 원장 기록 실패: %v", err, errors.Join(journalErr, ledgerErr))
			}
			e.coordinator.Report(Report{KeyID: permit.KeyID, ID: permit.ID, Caller: req.Caller, TR: req.TR, Lane: permit.Lane, WorkUnit: req.LogicalWorkID, Sent: false, Result: out.Result, Done: true})
			return out, nil
		}
		brokerStarted := time.Now()
		response, transportErr := client.Do(httpReq)
		brokerWait := time.Since(brokerStarted)
		status := 0
		payload := []byte(nil)
		headers := map[string]string{}
		if response != nil {
			status = response.StatusCode
			var readErr error
			payload, readErr = io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
			if contract.Order && readErr != nil {
				transportErr = readErr
			}
			if contract.Order && len(payload) > 8<<20 {
				transportErr = errors.New("order response exceeds evidence limit")
			}
			_ = response.Body.Close()
			for _, key := range []string{"tr_cont", "tr_cont_key", "content-type"} {
				if value := response.Header.Get(key); value != "" {
					headers[key] = value
				}
			}
		}
		var decision *orderguard.ResponseDecision
		result := ""
		if contract.Order {
			d := orderguard.ClassifyOrderResponse("ls", contract.Path, req.TR, status, payload, transportErr == nil)
			decision = &d
			switch d.Outcome {
			case orderguard.ResponseAccepted:
				result = "success"
			case orderguard.ResponseRejected:
				result = "broker_rejected"
			default:
				result = "outcome_unknown"
			}
		} else {
			result = classifyLSRead(status, payload, transportErr)
		}
		invalid := lsInvalidToken(payload)
		credentialFailure := !contract.Order && (status == 401 || status == 403 || invalid)
		if contract.Order {
			if decision.Outcome == orderguard.ResponseRejected && decision.Category == "token_invalid" {
				e.invalidateGeneration(entry)
			}
		} else if credentialFailure {
			e.mu.Lock()
			current := e.tokens[entry.keyID]
			e.mu.Unlock()
			stale := invalid && current.generation > entry.generation
			if stale {
				// A delayed old-generation rejection cannot evict or quarantine its successor.
			} else if invalid && status != 401 && status != 403 && !refreshedKeys[entry.keyID] {
				e.invalidateGeneration(entry)
				refreshedKeys[entry.keyID] = true
			} else {
				e.coordinator.quarantine(entry.keyID)
			}
		}
		credentialResult := result
		if credentialResult != "success" {
			credentialResult += "_failure"
		}
		if credential.Prod {
			e.observeCredential("business", credentialResult)
		} else if e.credentials != nil {
			_ = e.credentials.RecordFor("ls:key:"+credential.ID, "business", credentialResult)
		}
		encodedPayload := json.RawMessage(payload)
		if len(payload) > 0 && !json.Valid(payload) {
			quoted, _ := json.Marshal(string(payload))
			encodedPayload = quoted
		}
		out = ExecuteResponse{KeyID: permit.KeyID, RequestID: req.RequestID, TR: req.TR, Status: status, Headers: headers, Payload: encodedPayload, SentAt: sentAt.Format(time.RFC3339Nano), Result: result, Retryable: !contract.Order && (result == "transport_error" || result == "throttle" || result == "http_5xx"), OutcomeUnknown: contract.Order && (result == "transport_error" || result == "throttle" || result == "http_5xx"), QueueWaitMS: permit.WaitMS, BrokerWaitMS: brokerWait.Milliseconds(), Attempts: attempt}
		if contract.Order {
			yes := true
			out.Sent = &yes
			out.Decision = decision
			out.Code = decision.Code
			out.OutcomeUnknown = decision.Outcome == orderguard.ResponseUnknown
			out.Session = orderguard.ObserveOrderResponse("ls", req.ExecutionWindow, e.orderGuard.Now(), status, decision.Outcome)
		}
		if credentialFailure {
			unavailable := e.credentialUnavailable(req, attempt)
			unavailable.KeyID = permit.KeyID
			unavailable.SentAt = out.SentAt
			unavailable.QueueWaitMS = out.QueueWaitMS
			unavailable.BrokerWaitMS = out.BrokerWaitMS
			out = unavailable
		}
		e.coordinator.ObserveBrokerWait(req.TR, permit.Lane, out.BrokerWaitMS, permit.KeyID)
		if transportErr != nil {
			out.Error = transportErr.Error()
		}
		if contract.Order {
			normalized, normalizeErr := normalizeOrderTerminalResponse(out)
			if normalizeErr != nil {
				out = orderProjectionFailure(out)
			} else {
				out = normalized
			}
		}
		if contract.Order && out.OutcomeUnknown {
			identity := req.Caller + "\x00" + req.RequestID + "\x00" + hex.EncodeToString(fingerprint[:])
			saved, saveErr := orderguard.PreserveResponse(filepath.Join(filepath.Dir(e.orderJournal.path), "ls-private-order-responses"), identity, payload)
			if saveErr != nil {
				out.Error = "original response evidence could not be preserved; reconcile before further orders"
				if out.Decision != nil {
					copy := *out.Decision
					copy.EvidenceUnavailable = true
					out.Decision = &copy
				}
			} else {
				out.privateResponseSHA = saved
				if out.Decision != nil {
					copy := *out.Decision
					copy.EvidenceRef = "ls:" + orderguard.Digest([]byte(identity)) + ".bin"
					out.Decision = &copy
				}
			}
		}
		policyResult := out.Result
		if contract.Order && out.Decision != nil && out.Decision.Outcome == orderguard.ResponseRejected && out.Decision.Category == "quota" {
			policyResult = "throttle"
		}
		e.coordinator.ReportTransport(ctx, transportErr, Report{KeyID: permit.KeyID, ID: permit.ID, Caller: req.Caller, TR: req.TR, Lane: permit.Lane, Cursor: req.Cursor, WorkUnit: req.LogicalWorkID, Sent: true, Result: policyResult, Progress: out.Result == "success", Done: true, Detail: fmt.Sprintf("request_id=%s HTTP=%d broker_wait_ms=%d", req.RequestID, status, out.BrokerWaitMS)})
		var orderJournalErr error
		if contract.Order {
			orderJournalErr = e.orderJournal.appendTerminal(req, fingerprint, out)
		}
		transportLedgerErr := e.coordinator.AppendTransportTerminal(permit, time.Now().UTC(), req.RequestID, req.Caller, out)
		if contract.Order && orderJournalErr != nil && transportLedgerErr != nil {
			out.OutcomeUnknown = true
			out.Result = "outcome_unknown"
			if out.Decision != nil {
				d := out.Decision.Unproven()
				out.Decision = &d
			}
			out.Error = "broker response received but both durable terminal journals failed"
			return out, nil
		}
		if !contract.Order && transportLedgerErr != nil {
			return out, executeUnavailable{transportLedgerErr}
		}
		release()
		if credentialFailure && attempt < maxAttempts && !out.AllEligibleUnavailable {
			continue
		}
		if !out.Retryable || attempt == maxAttempts {
			return out, nil
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(time.Duration(attempt*attempt) * 250 * time.Millisecond):
		}
	}
	return out, nil
}

func (e *Egress) WSToken(ctx context.Context, caller, profile string) (map[string]any, error) {
	return e.WSTokenForKey(ctx, caller, profile, 0)
}

// WSTokenForKey issues a websocket token for the single PROD key (0).
func (e *Egress) WSTokenForKey(ctx context.Context, caller, profile string, key int) (map[string]any, error) {
	return e.wsTokenForKey(ctx, caller, profile, key, "")
}

func (e *Egress) wsTokenForKey(ctx context.Context, caller, profile string, key int, rejectedToken string) (map[string]any, error) {
	if caller != "ls-market-feed" && caller != "core-engine" && caller != "ls-socket-probe" {
		return nil, errors.New("caller is not authorized for an LS WS token")
	}
	if key != 0 && caller != "ls-market-feed" {
		return nil, errors.New("only ls-market-feed may use a realtime subscription key")
	}
	if key != 0 {
		return nil, fmt.Errorf("LS realtime subscription key %d is not configured", key)
	}
	if err := e.Ready(); err != nil {
		return nil, err
	}
	profile = strings.TrimSpace(profile)
	if profile != "" && profile != "prod" {
		return nil, errors.New("LS coordinator supports only the configured prod profile")
	}
	if rejectedToken != "" {
		// The signed body is secret input: never log, journal or label it.
		// Snapshot the matching lease, then use REST's generation+value CAS
		// so a concurrent refresh cannot invalidate the replacement token.
		e.mu.Lock()
		rejected := e.tokens[keyFingerprint(e.appKey)]
		e.mu.Unlock()
		if rejected.value == rejectedToken {
			e.invalidateGeneration(rejected)
		}
	}
	token, err := e.token(ctx, profile)
	if err != nil {
		return nil, err
	}
	// Token mint/singleflight may outlive ledger or credential readiness.
	if caller == "ls-market-feed" {
		if err := e.Ready(); err != nil {
			return nil, err
		}
	}
	response := map[string]any{"access_token": token, "expires_in": 300, "key": key, "shared_with_order": true}
	if key == 0 && caller == "ls-market-feed" {
		response["ws_keys"] = e.wsKeyInventory()
	}
	return response, nil
}

// N18 gates domestic new/revise, preserving the existing cancel/foreign journal.
func (e *Egress) n18Gate(req ExecuteRequest, c trContract) error {
	if !c.Order {
		return nil
	}
	if c.Path != "/stock/order" {
		var b map[string]map[string]any
		if json.Unmarshal(req.Body, &b) != nil {
			return orderguard.Invalid()
		}
		// COSAT00301 uses 08 for cancellation; unlike revisions it reduces risk.
		if req.TR == "COSAT00301" && b[req.TR+"InBlock1"]["OrdPtnCode"] == "08" {
			return nil
		}
		return req.ExecutionWindow.Check(e.orderGuard.Now())
	}
	if err := e.orderGuard.Wire("ls", http.MethodPost, c.Path, req.TR, req.Body, req.ExecutionWindow); err != nil {
		return err
	}
	var body map[string]map[string]any
	if req.TR != "CSPAT00801" && json.Unmarshal(req.Body, &body) == nil && body[req.TR+"InBlock1"]["OrdprcPtnCode"] == "82" && e.orderGuard.Now().In(time.FixedZone("KST", 9*3600)).Format("2006-01-02") >= "2026-09-14" {
		return orderguard.Invalid()
	}
	return nil
}

func sessionBlocked(req ExecuteRequest, err error) ExecuteResponse {
	sent := false
	code := "n18_invalid_order_command"
	var denial *orderguard.Denial
	if errors.As(err, &denial) {
		code = denial.Code
	}
	return ExecuteResponse{RequestID: req.RequestID, TR: req.TR, Result: "blocked", Sent: &sent, Code: code, Headers: map[string]string{}, Error: err.Error()}
}
