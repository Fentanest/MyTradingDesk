package handlers

// N1 exchange-calendar evidence collector and canonical-ledger reader.
//
// KRX collection is deliberately one CTCA0903R request per KST date. The
// attempt marker is fsynced before the HTTP boundary, so a process crash cannot
// turn restart recovery into a second call to KIS's account-ledger service.
// Pagination is not followed: a response advertising another page is preserved
// but remains unverified. Replaying ten years through this endpoint was rejected.
//
// US closure needs independent exact-date evidence. KIS `.DJI` and LS g3204
// `81/SPY` use date-bounded daily requests; one valid positive target-date row
// proves open, while closed requires both providers to complete normally with
// zero target rows. Weekday arithmetic and a single provider's zero rows were
// rejected. Raw responses are content-addressed and have no automatic deletion.
// CAL-0e adds a bounded, append-only re-query of still-unverified US dates
// (market_calendar_us_requery.go); the first ET 20:10 request is unchanged.
// The core-engine is the sole writer of market-ledger.json; product reads here
// consume that projection and never reinterpret provider caches independently.
//
// N14-A adds Finnhub's explicit US holiday snapshot to this existing owner.
// The raw response is capped, content-addressed, and replayable; each normalized
// observation has a separate proof domain and explicit-date-only coverage.
// Treating an absent Finnhub row as an open day, parsing its undocumented
// postMarket value, or applying early-close metadata to session windows was
// rejected. The KIS pagination engine remains production-gated until a terminal
// response fixture is reviewed; its exact transport already forbids redirects
// and implicit retries so legacy one-page evidence cannot overspend its claim.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/atomicfile"
	svcket "github.com/fentanest/mytradingdesk/pkg/svckit/et"
	"github.com/fentanest/mytradingdesk/pkg/svckit/fsutil"
	"github.com/fentanest/mytradingdesk/pkg/svckit/lsproto"
	"github.com/fentanest/mytradingdesk/pkg/svckit/netdial"
	"github.com/fentanest/mytradingdesk/pkg/svckit/officialcal"
	"github.com/fentanest/mytradingdesk/pkg/svckit/sanitize"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

const (
	calendarConfirmedOpen   = "confirmed_open"
	calendarConfirmedClosed = "confirmed_closed"
	calendarUnverified      = "unverified"
	calendarRuleOpen        = "rule_projected_open"
	calendarRuleClosed      = "rule_projected_closed"

	krCalendarPath = "/uapi/domestic-stock/v1/quotations/chk-holiday"
	krCalendarTR   = "CTCA0903R"
	usCalendarPath = "/uapi/overseas-price/v1/quotations/inquire-daily-chartprice"
	usCalendarTR   = "FHKST03030100"
	usLSCalendarTR = "g3204"

	finnhubHolidayPath           = "/api/v1/stock/market-holiday"
	finnhubHolidayProvider       = "finnhub-us-holiday"
	finnhubHolidayProofDomain    = "n14-holiday-observation-v1"
	finnhubHolidayWriterRevision = "n14-holiday-observation-writer-v1"
	finnhubHolidayMaxBytes       = 1 << 20
	finnhubRefreshFreshness      = 48 * time.Hour
)

type holidayCoverage = officialcal.HolidayCoverage
type holidayObservationProof = officialcal.HolidayObservationProof
type holidayObservation = officialcal.HolidayObservation
type holidayObservationProofMaterial = officialcal.HolidayObservationProofMaterial
type calendarDayEvidence = officialcal.CalendarDayEvidence

type marketCalendarLedger struct {
	SchemaVersion  int                         `json:"schema_version"`
	WriterRevision string                      `json:"writer_revision,omitempty"`
	GeneratedAt    string                      `json:"generated_at"`
	Entries        []marketCalendarLedgerEntry `json:"entries"`
}

type marketCalendarProof = officialcal.CalendarProof[mcalEvidence, officialEvidence]
type marketCalendarLedgerEntry = officialcal.CalendarLedgerEntry[mcalEvidence, officialEvidence]
type calendarProviderRecord = officialcal.CalendarProviderRecord

type MarketCalendarService struct {
	ruleMu          sync.Mutex
	ruleCache       *krxRuleGeneration
	ledgerMu        sync.Mutex
	ledgerCache     *marketLedgerGeneration
	ledgerLoading   *marketLedgerGeneration
	deps            *Deps
	root            string
	mu              sync.Mutex
	cutover         *nxtCutover
	finnhubBaseURL  string
	finnhubHTTP     *http.Client
	credentialsDir  string
	kisCampaignNow  func() time.Time
	kisCampaignWait func(context.Context, time.Duration) error
}

// N1 live-date seam: rule-projected rows are an explicit lower evidence grade.
// MarketDateEntry/MarketBoundaryEntry keep their confirmed-only historical gate.
func (s *MarketCalendarService) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	var empty marketCalendarLedgerEntry
	parsed, err := time.ParseInLocation("20060102", date, time.UTC)
	if err != nil || parsed.Format("20060102") != date {
		return empty, fmt.Errorf("invalid calendar date")
	}
	found, err := s.marketLedgerEntry(market, venue, date)
	if err != nil {
		return empty, err
	}
	if found == nil || found.State == calendarUnverified || found.Proof.ProofID == "" {
		return empty, fmt.Errorf("calendar_unverified")
	}
	basis := "confirmed"
	switch found.State {
	case calendarConfirmedOpen, calendarConfirmedClosed:
	case calendarRuleOpen, calendarRuleClosed:
		basis = "rule_projected"
	default:
		return empty, fmt.Errorf("unknown calendar state")
	}
	if found.Basis != "" && found.Basis != basis || basis == "rule_projected" && found.Basis != basis {
		return empty, fmt.Errorf("calendar_basis_mismatch")
	}
	// A confirmed index date does not certify exchange hours. Match Rust's
	// live schedule seam while leaving both historical readers unchanged.
	if market == "kr" && venue == "krx" && found.State == calendarConfirmedOpen && found.BoundaryOverrides == nil {
		rule, err := s.krxLiveRule(date)
		if err != nil {
			return empty, err
		}
		if rule != nil {
			found = rule
			basis = "rule_projected"
		}
	}
	c, err := loadSlotContract()
	if err != nil {
		return empty, err
	}
	if err = c.validate(*found); err != nil {
		return empty, err
	}
	found.Basis = basis
	return *found, nil
}

func NewMarketCalendarService(deps *Deps) *MarketCalendarService {
	root := defaultDataRootValue("")
	if deps != nil {
		root = defaultDataRootValue(deps.DataRoot)
	}
	cutover, _ := readNxtCutover(filepath.Join(root, "shared", "market-calendar"))
	return &MarketCalendarService{
		cutover:        cutover,
		deps:           deps,
		root:           filepath.Join(root, "shared", "market-calendar"),
		finnhubBaseURL: "https://finnhub.io",
		finnhubHTTP:    newFinnhubCalendarHTTPClient(),
		credentialsDir: strings.TrimSpace(os.Getenv("API_GATEWAY_CREDENTIALS_DIR")),
	}
}

func newFinnhubCalendarHTTPClient() *http.Client {
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: netdial.IPv4Transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Start performs a non-blocking initial collection and then checks for newly
// due dates. Durable attempt markers, rather than the ticker, enforce cardinality.
func (s *MarketCalendarService) Start() {
	if s == nil {
		return
	}
	go func() {
		collect := func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			_ = s.CollectDue(ctx, time.Now())
		}
		collect()
		ticker := time.NewTicker(30 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			collect()
		}
	}()
}

func (s *MarketCalendarService) CollectDue(ctx context.Context, now time.Time) error {
	if s == nil {
		return fmt.Errorf("market calendar service is unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var collected []error
	krContext, cancelKR := context.WithTimeout(ctx, 180*time.Second)
	if err := s.collectKR(krContext, now); err != nil {
		collected = append(collected, err)
	}
	cancelKR()
	usContext, cancelUS := context.WithTimeout(ctx, 90*time.Second)
	if err := s.collectUS(usContext, usCalendarSettledDate(now), now); err != nil {
		collected = append(collected, err)
	}
	cancelUS()
	// CAL-0e: bounded re-query of unverified US dates runs after the first
	// ET 20:10 attempt so that attempt's spacing already applies.
	requeryContext, cancelRequery := context.WithTimeout(ctx, 90*time.Second)
	if err := s.requeryUS(requeryContext, now); err != nil {
		collected = append(collected, err)
	}
	cancelRequery()
	finnhubContext, cancelFinnhub := context.WithTimeout(ctx, 10*time.Second)
	if err := s.collectFinnhubHoliday(finnhubContext, now); err != nil {
		collected = append(collected, err)
	}
	cancelFinnhub()
	return errors.Join(collected...)
}

func finnhubCalendarCollectionDate(now time.Time) string {
	return svcket.DateYYYYMMDD(now)
}

var usCalendarSettledDate = officialcal.USCalendarSettledDate

func (s *MarketCalendarService) collectKR(ctx context.Context, now time.Time) error {
	// The reviewed source confirms continuation wiring but not the finite set of
	// terminal header values. Keep the bounded campaign dormant until that raw
	// fixture is added to the compiled policy; the legacy one-page collector
	// remains useful insurance and now uses the same single-send transport.
	if terminal := reviewedKISCalendarTerminalPolicy(); terminal != nil {
		return s.collectKRCampaign(ctx, now, terminal)
	}
	return s.collectKRSinglePage(ctx, now)
}

func (s *MarketCalendarService) collectKRSinglePage(ctx context.Context, now time.Time) error {
	if s.deps == nil || s.deps.KIS == nil || s.deps.Auth == nil || s.deps.Auth.Config() == nil {
		return nil
	}
	key := now.In(kstZone).Format("20060102")
	provider := "kis-kr"
	claimed, err := s.claim(provider, key, now)
	if err != nil || !claimed {
		return err
	}
	query := map[string]string{"BASS_DT": key, "CTX_AREA_FK": "", "CTX_AREA_NK": ""}
	record := newCalendarProviderRecord("kis", "kr", "krx", key, krCalendarPath, krCalendarTR, query, now)
	raw, headers, callErr := s.deps.KIS.CallCalendarOnce(
		auth.WithKISOrigin(ctx, "calendar"), "market-calendar", "prod", http.MethodGet,
		krCalendarPath, krCalendarTR, query, nil,
	)
	fillKISRecord(&record, raw, headers, callErr)
	if callErr == nil {
		parseKRCalendarResponse(&record, raw)
	}
	if err := s.persistRecord(provider, record, raw); err != nil {
		return err
	}
	return callErr
}

type finnhubHolidayEnvelope struct {
	Exchange string              `json:"exchange"`
	Timezone string              `json:"timezone"`
	Data     []finnhubHolidayRow `json:"data"`
}

type finnhubHolidayRow struct {
	EventName   string `json:"eventName"`
	AtDate      string `json:"atDate"`
	TradingHour string `json:"tradingHour"`
	PostMarket  string `json:"postMarket"`
}

type calendarProviderStatus struct {
	SchemaVersion int    `json:"schema_version"`
	Provider      string `json:"provider"`
	AttemptedAt   string `json:"attempted_at"`
	Status        string `json:"status"`
	Reason        string `json:"reason,omitempty"`
	SnapshotDate  string `json:"snapshot_date,omitempty"`
}

func (s *MarketCalendarService) collectFinnhubHoliday(ctx context.Context, now time.Time) error {
	claimDate := finnhubCalendarCollectionDate(now)
	status := calendarProviderStatus{
		SchemaVersion: 1,
		Provider:      finnhubHolidayProvider,
		AttemptedAt:   now.UTC().Format(time.RFC3339Nano),
		Status:        "unavailable",
	}
	key, err := config.ReadDeferredCredential(s.credentialsDir, "finnhub-api-key")
	if err != nil {
		status.Reason = "credential_unavailable"
		_ = s.persistProviderStatus(status)
		return fmt.Errorf("Finnhub holiday unavailable: credential")
	}
	claimed, err := s.claim(finnhubHolidayProvider, claimDate, now)
	if err != nil || !claimed {
		return err
	}
	record := newCalendarProviderRecord(
		"finnhub", "us", "regular", claimDate, finnhubHolidayPath,
		"finnhub-market-holiday", map[string]string{"exchange": "US"}, now,
	)
	record.RequestHash = finnhubHolidaySemanticRequestHash()
	endpoint, err := url.Parse(strings.TrimRight(s.finnhubBaseURL, "/") + finnhubHolidayPath)
	if err != nil {
		return fmt.Errorf("Finnhub holiday endpoint configuration is invalid")
	}
	query := endpoint.Query()
	query.Set("exchange", "US")
	query.Set("token", key)
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return fmt.Errorf("Finnhub holiday request construction failed")
	}
	req.Header.Set("Accept", "application/json")
	client := s.finnhubHTTP
	if client == nil {
		client = newFinnhubCalendarHTTPClient()
	}
	resp, callErr := client.Do(req)
	if callErr != nil {
		record.ErrorClass = "transport"
		record.Error = "Finnhub market holiday transport failed"
		status.Reason = "transport"
		_ = s.persistRecord(finnhubHolidayProvider, record, nil)
		_ = s.persistProviderStatus(status)
		return fmt.Errorf("Finnhub holiday unavailable: transport")
	}
	record.HTTPStatus = resp.StatusCode
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, finnhubHolidayMaxBytes+1))
	resp.Body.Close()
	if readErr != nil {
		record.ErrorClass = "read"
		record.Error = "Finnhub market holiday response read failed"
		status.Reason = "read"
		_ = s.persistRecord(finnhubHolidayProvider, record, nil)
		_ = s.persistProviderStatus(status)
		return fmt.Errorf("Finnhub holiday unavailable: read")
	}
	if len(raw) > finnhubHolidayMaxBytes {
		record.ErrorClass = "raw_size_cap"
		record.Error = "Finnhub market holiday response exceeded 1 MiB"
		status.Reason = "raw_size_cap"
		_ = s.persistRecord(finnhubHolidayProvider, record, nil)
		_ = s.persistProviderStatus(status)
		return fmt.Errorf("Finnhub holiday unavailable: raw size cap")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		record.ErrorClass = "http_status"
		record.Error = fmt.Sprintf("Finnhub market holiday HTTP status %d", resp.StatusCode)
		status.Reason = "http_status"
		_ = s.persistRecord(finnhubHolidayProvider, record, raw)
		_ = s.persistProviderStatus(status)
		return fmt.Errorf("Finnhub holiday unavailable: HTTP status %d", resp.StatusCode)
	}
	hash := sha256.Sum256(raw)
	responseHash := hex.EncodeToString(hash[:])
	rawRef := filepath.ToSlash(filepath.Join("shared", "market-calendar", "provider-raw", responseHash+".json"))
	observations, coverage, parseErr := parseFinnhubHolidayResponse(raw, now, rawRef, responseHash, record.RequestHash)
	if parseErr != nil {
		record.ErrorClass = "schema"
		record.Error = parseErr.Error()
		status.Reason = "schema"
		_ = s.persistRecord(finnhubHolidayProvider, record, raw)
		_ = s.persistProviderStatus(status)
		return fmt.Errorf("Finnhub holiday unavailable: schema")
	}
	record.SchemaOK = true
	record.Completed = true
	record.EndProof = "complete_explicit_date_snapshot"
	record.RowsTotal = len(observations)
	record.HolidayObservations = observations
	record.Coverage = &coverage
	if err := s.persistRecord(finnhubHolidayProvider, record, raw); err != nil {
		status.Reason = "persistence"
		_ = s.persistProviderStatus(status)
		return err
	}
	status.Status = "fresh"
	status.SnapshotDate = claimDate
	if err := s.persistProviderStatus(status); err != nil {
		return err
	}
	return nil
}

var (
	parseFinnhubHolidayResponse = officialcal.ParseFinnhubHolidayResponse
	holidayObservationProofID   = officialcal.HolidayObservationProofID
	validHolidayClock           = officialcal.ValidHolidayClock
)

func finnhubHolidaySemanticRequestHash() string {
	return calendarHash([]byte("GET\x00/api/v1/stock/market-holiday\x00exchange=US"))
}

func (s *MarketCalendarService) persistProviderStatus(status calendarProviderStatus) error {
	return writeCalendarAtomic(filepath.Join(s.root, "provider-status", status.Provider+".json"), status)
}

func (s *MarketCalendarService) collectUS(ctx context.Context, date string, now time.Time) error {
	if len(date) != 8 {
		return fmt.Errorf("invalid US calendar date %q", date)
	}
	var collected []error
	for _, provider := range usCalendarProviders {
		if !s.usProviderAvailable(provider) {
			continue
		}
		claimed, err := s.claim(provider, date, now)
		if err != nil {
			collected = append(collected, err)
			continue
		}
		if !claimed {
			continue
		}
		record, raw, callErr := s.requestUSProvider(ctx, provider, date, now, usFirstAttemptKISSends)
		if persistErr := s.persistRecord(provider, record, raw); persistErr != nil {
			collected = append(collected, persistErr)
		}
		if callErr != nil {
			collected = append(collected, callErr)
		}
	}
	return errors.Join(collected...)
}

// usCalendarProviders is the fixed dual-provider order of US exact-date evidence.
var usCalendarProviders = []string{"kis-us", "ls-us"}

// The first ET 20:10 request keeps the client's established KIS retry budget.
const usFirstAttemptKISSends = 4

func (s *MarketCalendarService) usProviderAvailable(provider string) bool {
	switch provider {
	case "kis-us":
		return s.deps != nil && s.deps.KIS != nil && s.deps.Auth != nil && s.deps.Auth.Config() != nil
	case "ls-us":
		return s.deps != nil && s.deps.LS != nil && s.deps.LS.Available("prod")
	default:
		return false
	}
}

// requestUSProvider performs one exact-date US calendar request and returns
// the unpersisted record. kisSends bounds KIS physical sends for this request.
func (s *MarketCalendarService) requestUSProvider(
	ctx context.Context, provider, date string, now time.Time, kisSends int,
) (calendarProviderRecord, []byte, error) {
	switch provider {
	case "kis-us":
		query := map[string]string{
			"FID_COND_MRKT_DIV_CODE": "N",
			"FID_INPUT_ISCD":         ".DJI",
			"FID_INPUT_DATE_1":       date,
			"FID_INPUT_DATE_2":       date,
			"FID_PERIOD_DIV_CODE":    "D",
		}
		record := newCalendarProviderRecord("kis", "us", "regular", date, usCalendarPath, usCalendarTR, query, now)
		raw, headers, callErr := s.deps.KIS.CallWithHeadersLimit(
			auth.WithKISOrigin(ctx, "calendar"), "market-calendar", "prod", http.MethodGet,
			usCalendarPath, usCalendarTR, query, nil, nil, kisSends,
		)
		fillKISRecord(&record, raw, headers, callErr)
		if callErr == nil {
			parseUSKISResponse(&record, raw)
		}
		return record, raw, callErr
	case "ls-us":
		query := map[string]string{
			"sujung": "Y", "delaygb": "R", "keysymbol": "81SPY", "exchcd": "81",
			"symbol": "SPY", "gubun": "2", "qrycnt": "500", "comp_yn": "N",
			"sdate": date, "edate": date, "cts_date": "", "cts_info": "",
		}
		body := map[string]any{"g3204InBlock": stringMapAny(query)}
		record := newCalendarProviderRecord("ls", "us", "regular", date, "/overseas-stock/chart", usLSCalendarTR, query, now)
		raw, parsed, callErr := s.deps.LS.Call(ctx, "prod", "", usLSCalendarTR, body)
		fillLSRecord(&record, raw, parsed, callErr)
		if callErr == nil {
			parseUSLSResponse(&record, parsed)
		}
		return record, raw, callErr
	default:
		return calendarProviderRecord{}, nil, fmt.Errorf("unknown US calendar provider %q", provider)
	}
}

var (
	stringMapAny              = officialcal.StringMapAny
	newCalendarProviderRecord = officialcal.NewCalendarProviderRecord
	fillKISRecord             = officialcal.FillKISRecord
	fillLSRecord              = officialcal.FillLSRecord
	parseUSKISResponse        = officialcal.ParseUSKISResponse
)

// CAL-0f: completion is scoped to BASS_DT, not the provider's forward calendar.
// A first-page exact-date observation needs no continuation or extra daily call.
func parseKRCalendarResponse(record *calendarProviderRecord, raw []byte) {
	officialcal.ParseKRCalendarResponse(record, raw, parseKRCalendarPage)
}

func parseUSLSResponse(record *calendarProviderRecord, payload map[string]any) {
	record.ExpectedOutBlocks = []string{"g3204OutBlock", "g3204OutBlock1"}
	if record.ProviderCode == "IGW40011" {
		record.SchemaOK = true
		record.Completed = true
		record.EndProof = "provider_no_data"
		return
	}
	if !lsproto.SuccessResponseCode(record.ProviderCode) {
		record.ErrorClass = "provider_code"
		record.Error = "LS US calendar returned a non-success rsp_cd"
		return
	}
	for _, block := range record.ExpectedOutBlocks {
		if _, ok := payload[block]; ok {
			record.ObservedOutBlocks = append(record.ObservedOutBlocks, block)
		}
	}
	if len(record.ObservedOutBlocks) != len(record.ExpectedOutBlocks) {
		record.ErrorClass = "schema"
		record.Error = "LS US calendar expected g3204 OutBlock/OutBlock1"
		return
	}
	rows := asArray(payload["g3204OutBlock1"])
	if rows == nil {
		record.ErrorClass = "schema"
		record.Error = "LS US calendar g3204OutBlock1 is not an array"
		return
	}
	record.RowsTotal = len(rows)
	for _, rawRow := range rows {
		row := asMap(rawRow)
		if mapString(row, "date") != record.Date {
			record.ErrorClass = "schema"
			record.Error = "LS US calendar returned a row outside the exact date"
			return
		}
		if calendarPositivePrice(row, "close", "price") {
			record.ExactPositiveRows++
		}
	}
	record.SchemaOK = true
	if strings.EqualFold(strings.TrimSpace(record.TRCont), "N") {
		record.Completed = true
		record.EndProof = "tr_cont_n"
		return
	}
	block := asMap(payload["g3204OutBlock"])
	cursor := mapString(block, "cts_date")
	if cursorAllNines(cursor) {
		record.Completed = true
		record.EndProof = "cursor_sentinel"
		return
	}
	record.ErrorClass = "incomplete_continuation"
	record.Error = "LS US exact-date response lacks a valid end proof"
}

func kisHasMore(value string) bool {
	return strings.EqualFold(strings.TrimSpace(value), "M") || strings.EqualFold(strings.TrimSpace(value), "F")
}

var (
	cursorAllNines        = officialcal.CursorAllNines
	calendarPositivePrice = officialcal.CalendarPositivePrice
)

func classifyUSCalendar(ls, kis *calendarProviderRecord) string {
	for _, proof := range []*calendarProviderRecord{ls, kis} {
		if proof != nil && proof.SchemaOK && proof.ExactPositiveRows > 0 {
			return calendarConfirmedOpen
		}
	}
	if ls != nil && kis != nil && ls.Completed && kis.Completed &&
		ls.SchemaOK && kis.SchemaOK && ls.ExactPositiveRows == 0 && kis.ExactPositiveRows == 0 &&
		ls.RequeryRound == kis.RequeryRound {
		return calendarConfirmedClosed
	}
	return calendarUnverified
}

func (s *MarketCalendarService) claim(provider, date string, now time.Time) (bool, error) {
	if _, err := os.Stat(s.recordPath(provider, date)); err == nil {
		return false, nil
	}
	directory := filepath.Dir(s.attemptPath(provider, date))
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return false, err
	}
	file, err := os.OpenFile(s.attemptPath(provider, date), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	encoded, _ := json.Marshal(map[string]any{
		"schema_version": 1, "provider": provider, "date": date,
		"claimed_at": now.UTC().Format(time.RFC3339Nano),
	})
	if _, err := file.Write(append(encoded, '\n')); err != nil {
		_ = file.Close()
		return false, err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return false, err
	}
	if err := file.Close(); err != nil {
		return false, err
	}
	if err := fsutil.SyncDir(directory); err != nil {
		return false, err
	}
	return true, nil
}

func (s *MarketCalendarService) persistRecord(provider string, record calendarProviderRecord, raw []byte) error {
	prepared, err := s.prepareRecord(record, raw)
	if err != nil {
		return err
	}
	return writeCalendarAtomic(s.recordPath(provider, record.Date), prepared)
}

// prepareRecord stores the content-addressed raw response and binds its hash
// and reference to the record without writing the record itself.
func (s *MarketCalendarService) prepareRecord(record calendarProviderRecord, raw []byte) (calendarProviderRecord, error) {
	record.SchemaVersion = PROVIDER_CACHE_WRITE_VERSION
	if record.SchemaVersion == 1 {
		record.BoundaryOverrides = nil
	}
	if len(raw) > 0 {
		hash := sha256.Sum256(raw)
		record.ResponseHash = hex.EncodeToString(hash[:])
		record.RawResponseRef = filepath.ToSlash(filepath.Join("shared", "market-calendar", "provider-raw", record.ResponseHash+".json"))
		if err := s.persistRaw(record.ResponseHash, raw); err != nil {
			return record, err
		}
	}
	return record, nil
}

func (s *MarketCalendarService) persistRaw(hash string, raw []byte) error {
	path := filepath.Join(s.root, "provider-raw", hash+".json")
	if existing, err := os.ReadFile(path); err == nil {
		if string(existing) != string(raw) {
			return fmt.Errorf("calendar raw hash/ref mismatch at %s", path)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeCalendarBytesAtomic(path, raw)
}

func (s *MarketCalendarService) recordPath(provider, date string) string {
	return filepath.Join(s.root, "provider-cache", provider, date+".json")
}

func (s *MarketCalendarService) attemptPath(provider, date string) string {
	return filepath.Join(s.root, "provider-cache", provider, date+".attempt.json")
}

func (s *MarketCalendarService) readRecord(provider, date string) (*calendarProviderRecord, error) {
	raw, err := os.ReadFile(s.recordPath(provider, date))
	if err != nil {
		return nil, err
	}
	var record calendarProviderRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	if !calendarVersion(PROVIDER_CACHE_READ_VERSIONS, record.SchemaVersion) || record.Date != date {
		return nil, fmt.Errorf("calendar provider cache identity mismatch")
	}
	if record.SchemaVersion == 1 {
		record.BoundaryOverrides = nil
	}
	return &record, nil
}

func (s *MarketCalendarService) USState(date string) string {
	ledger, err := s.readMarketLedger()
	if err != nil {
		return calendarUnverified
	}
	for _, entry := range ledger.Entries {
		if entry.Market == "us" && entry.Venue == "regular" && entry.Date == date {
			return entry.State
		}
	}
	return calendarUnverified
}

func (s *MarketCalendarService) krDays() ([]calendarDayEvidence, error) {
	ledger, err := s.readMarketLedger()
	if err != nil {
		return nil, err
	}
	days := make(map[string]calendarDayEvidence)
	for _, entry := range ledger.Entries {
		if entry.Market != "kr" || entry.Venue != "krx" || len(entry.Date) != 8 {
			continue
		}
		if entry.Proof.ProofID == "" || entry.Source == "" {
			return nil, fmt.Errorf("canonical market calendar entry lacks proof/source")
		}
		openYN := ""
		switch entry.State {
		case calendarConfirmedOpen:
			openYN = "Y"
		case calendarConfirmedClosed:
			openYN = "N"
		case calendarUnverified, calendarRuleOpen, calendarRuleClosed:
			continue
		default:
			return nil, fmt.Errorf("canonical market calendar entry has unknown state %q", entry.State)
		}
		if _, exists := days[entry.Date]; exists {
			return nil, fmt.Errorf("canonical market calendar has duplicate KR date %s", entry.Date)
		}
		days[entry.Date] = calendarDayEvidence{
			Date: entry.Date, OpenYN: openYN, Source: entry.Source, ProofID: entry.Proof.ProofID,
		}
	}
	out := make([]calendarDayEvidence, 0, len(days))
	for _, day := range days {
		out = append(out, day)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out, nil
}

func (s *MarketCalendarService) readMarketLedger() (marketCalendarLedger, error) {
	s.ledgerMu.Lock()
	defer s.ledgerMu.Unlock()
	g, err := s.marketLedgerGeneration()
	if err != nil {
		return marketCalendarLedger{}, err
	}
	return cloneMarketLedger(g.ledger), nil
}

func (s *MarketCalendarService) marketLedgerEntry(market, venue, date string) (*marketCalendarLedgerEntry, error) {
	s.ledgerMu.Lock()
	defer s.ledgerMu.Unlock()
	g, err := s.marketLedgerGeneration()
	if err != nil {
		return nil, err
	}
	match, ok := g.index[[3]string{market, venue, date}]
	if !ok {
		return nil, nil
	}
	if match.duplicate {
		return nil, fmt.Errorf("duplicate calendar date")
	}
	entry := cloneMarketLedgerEntry(match.entry)
	return &entry, nil
}

// ledgerMu must be held by the caller.
func (s *MarketCalendarService) marketLedgerGeneration() (*marketLedgerGeneration, error) {
	if s.ledgerCache != nil && s.ledgerCache.unchanged() {
		return s.ledgerCache, nil
	}
	s.ledgerCache = nil
	g := &marketLedgerGeneration{files: make(map[string]marketLedgerFile)}
	s.ledgerLoading = g
	defer func() { s.ledgerLoading = nil }()
	var ledger marketCalendarLedger
	raw, err := s.readLedgerReplayFile(filepath.Join(s.root, "market-ledger.json"))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &ledger); err != nil {
		return nil, err
	}
	if !calendarVersion(MARKET_LEDGER_READ_VERSIONS, ledger.SchemaVersion) {
		return nil, fmt.Errorf("unsupported canonical market calendar schema %d", ledger.SchemaVersion)
	}
	if ledger.SchemaVersion == 1 {
		for i := range ledger.Entries {
			ledger.Entries[i].BoundaryOverrides = nil
			ledger.Entries[i].HolidayObservation = nil
		}
	}
	if ledger.SchemaVersion == 1 {
		ledger.WriterRevision = ""
	} else if err := s.validateLedgerHolidayObservations(&ledger); err != nil {
		return nil, err
	}
	// Never publish a generation assembled across a file replacement.
	if !g.unchanged() {
		return nil, fmt.Errorf("calendar evidence changed during validation")
	}
	g.ledger = ledger
	g.index = make(map[[3]string]marketLedgerLookup, len(ledger.Entries))
	for _, entry := range ledger.Entries {
		key := [3]string{entry.Market, entry.Venue, entry.Date}
		previous, exists := g.index[key]
		g.index[key] = marketLedgerLookup{entry: entry, duplicate: exists || previous.duplicate}
	}
	s.ledgerCache = g
	return g, nil
}

func (s *MarketCalendarService) validateLedgerHolidayObservations(ledger *marketCalendarLedger) error {
	for i, entry := range ledger.Entries {
		replay := weekendRuleTagged(entry) || krProviderTagged(entry) || entry.HolidayObservation != nil
		for _, ref := range entry.Proof.ProviderRecordRefs {
			replay = replay || strings.Contains(ref, finnhubHolidayProvider)
		}
		if !replay {
			continue
		}
		resolved, err := s.replayHolidayEntry(entry, ledger.WriterRevision)
		if err != nil {
			return err
		}
		ledger.Entries[i] = resolved
	}
	return nil
}

func (s *MarketCalendarService) validateHolidayObservation(market, venue, date string, observation holidayObservation) error {
	if market != "us" || venue != "regular" || len(date) != 8 || observation.Source != "finnhub:market-holiday" ||
		observation.Timezone != "America/New_York" || observation.AfterCloseLocal != nil ||
		observation.Coverage.CoverageKind != "explicit_dates_only" || len(observation.Coverage.CoverageYears) != 0 ||
		observation.Proof.SemanticRequestHash != finnhubHolidaySemanticRequestHash() {
		return fmt.Errorf("holiday observation identity mismatch")
	}
	if observation.Kind == "full_close" {
		if observation.RegularCloseLocal != nil {
			return fmt.Errorf("full close must not carry a close clock")
		}
	} else if observation.Kind == "early_close" {
		if observation.RegularCloseLocal == nil || !validHolidayClock(*observation.RegularCloseLocal) {
			return fmt.Errorf("early close lacks a valid close clock")
		}
	} else {
		return fmt.Errorf("unknown holiday observation kind")
	}
	if !strictSortedYears(observation.Coverage.ObservedYears) {
		return fmt.Errorf("holiday observed years are not canonical")
	}
	observedAt, err := time.Parse(time.RFC3339Nano, observation.Coverage.ObservedAt)
	if err != nil || observedAt.Location() == nil {
		return fmt.Errorf("holiday observation time is invalid")
	}
	hash := observation.Proof.RawResponseHash
	wantRef := filepath.ToSlash(filepath.Join("shared", "market-calendar", "provider-raw", hash+".json"))
	if len(hash) != 64 || observation.Proof.RawResponseRef != wantRef {
		return fmt.Errorf("holiday raw reference mismatch")
	}
	raw, err := s.readLedgerReplayFile(filepath.Join(s.root, "provider-raw", hash+".json"))
	if err != nil {
		return fmt.Errorf("read holiday raw: %w", err)
	}
	if calendarHash(raw) != hash {
		return fmt.Errorf("holiday raw hash changed")
	}
	expected, coverage, err := parseFinnhubHolidayResponse(
		raw, observedAt, observation.Proof.RawResponseRef, hash, observation.Proof.SemanticRequestHash,
	)
	if err != nil || coverage.ObservedAt != observation.Coverage.ObservedAt {
		return fmt.Errorf("holiday raw replay failed")
	}
	want, ok := expected[date]
	wantJSON, _ := json.Marshal(want)
	observationJSON, _ := json.Marshal(observation)
	if !ok || string(wantJSON) != string(observationJSON) || holidayObservationProofID(market, venue, date, observation) != observation.Proof.ProofID {
		return fmt.Errorf("holiday observation proof mismatch")
	}
	return nil
}

var strictSortedYears = officialcal.StrictSortedYears

func sanitizeCalendarError(err error) string {
	return sanitize.CalendarError(err)
}

func writeCalendarAtomic(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeCalendarBytesAtomic(path, append(raw, '\n'))
}

func writeCalendarBytesAtomic(path string, raw []byte) error {
	return writeCalendarBytesAtomicMode(path, raw, 0o640)
}

func writeCalendarBytesAtomicMode(path string, raw []byte, mode os.FileMode) error {
	return atomicfile.WriteFile(path, raw, atomicfile.ExactFileOptions(mode, ".calendar-*.tmp"))
}
