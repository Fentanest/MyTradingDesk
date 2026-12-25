package handlers

// N1 D-1 double-prime: the N2 declaration owns window codes, not order-entry
// activity. Dual readers ship before writers. A hash mismatch or absent NXT
// cutover is unavailable; falling back to ordinary hours/KRX was rejected.
import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/calcontract"
	"github.com/fentanest/mytradingdesk/pkg/svckit/hashutil"
)

var MARKET_LEDGER_READ_VERSIONS = []int{1, 2}
var PROVIDER_CACHE_READ_VERSIONS = []int{1, 2}

const MARKET_LEDGER_WRITE_VERSION = 2 // Rust owns the writer.
const PROVIDER_CACHE_WRITE_VERSION = 2
const maxMarketLedgerBytes = 53149560
const maxMarketLedgerEntries = 61660

func calendarVersion(versions []int, v int) bool {
	for _, allowed := range versions {
		if v == allowed {
			return true
		}
	}
	return false
}
func calendarHash(raw []byte) string { return hashutil.SHA256Hex(raw) }

type boundaryWindow = calcontract.BoundaryWindow
type boundaryOverrides = calcontract.BoundaryOverrides
type slotWindow = calcontract.SlotWindow
type slotSource = calcontract.SlotSource

type slotContract struct {
	calcontract.SlotContract
	hash string
}

func slotContractDir() string {
	if dir := os.Getenv("CANDLE_SLOT_CONTRACT_DIR"); dir != "" {
		return dir
	}
	for _, dir := range []string{"/app/contracts", "../contracts", "../../contracts"} {
		if _, e := os.Stat(filepath.Join(dir, "candle-slot-contract.json")); e == nil {
			return dir
		}
	}
	return "/app/contracts"
}
func loadSlotContract() (slotContract, error) { return readSlotContract(slotContractDir()) }
func readSlotContract(dir string) (slotContract, error) {
	sc, e := calcontract.ReadSlotContract(dir)
	return slotContract{SlotContract: sc, hash: sc.Hash}, e
}
func boundaryClock(s string) (int, error) { return calcontract.BoundaryClock(s) }
func boundaryProofID(market, venue, date string, b *boundaryOverrides, refs, hashes []string) string {
	return calcontract.BoundaryProofID(market, venue, date, b, refs, hashes)
}
func (c slotContract) validate(e marketCalendarLedgerEntry) error {
	return c.SlotContract.ValidateBoundary(calcontract.BoundaryEntry{
		Market:            e.Market,
		Venue:             e.Venue,
		Date:              e.Date,
		State:             e.State,
		BoundaryOverrides: e.BoundaryOverrides,
		SourceRefs:        e.Proof.SourceRefs,
		SourceRowHashes:   e.Proof.SourceRowHashes,
	})
}

type nxtCutover struct {
	Watermark       string   `json:"watermark"`
	VerifiedAt      string   `json:"verified_at"`
	WalkIDs         []string `json:"walk_ids"`
	SchemaVersion   int      `json:"schema_version"`
	ContractSHA256  string   `json:"candle_slot_contract_sha256"`
	ReaderRevisions struct {
		Rust string `json:"rust"`
		Go   string `json:"go"`
	} `json:"reader_revisions"`
}

func readNxtCutover(root string) (*nxtCutover, error) {
	raw, e := os.ReadFile(filepath.Join(root, "nxt-cutover.json"))
	if e != nil {
		return nil, e
	}
	var c nxtCutover
	if e = json.Unmarshal(raw, &c); e != nil {
		return nil, e
	}
	rev := os.Getenv("IMAGE_REVISION")
	contract, contractErr := loadSlotContract()
	if _, e = time.Parse("20060102", c.Watermark); e != nil || c.Watermark < "20250304" || rev == "" || rev == "unversioned" || c.SchemaVersion != 3 || contractErr != nil || len(c.ContractSHA256) != 64 || c.ContractSHA256 != contract.hash || c.ReaderRevisions.Rust != rev || c.ReaderRevisions.Go != rev || len(c.WalkIDs) == 0 || c.VerifiedAt == "" {
		return nil, fmt.Errorf("nxt_calendar_unready")
	}
	return &c, nil
}
func calendarReaderReadiness(d *Deps) map[string]any {
	c, e := loadSlotContract()
	if e != nil {
		return map[string]any{"status": "unavailable", "reason": e.Error()}
	}
	reader := wtsCalendarForDeps(d)
	root := reader.root
	return map[string]any{"status": "healthy", "reader_revision": os.Getenv("IMAGE_REVISION"), "market_ledger_read_versions": MARKET_LEDGER_READ_VERSIONS, "market_ledger_write_version": MARKET_LEDGER_WRITE_VERSION, "provider_cache_read_versions": PROVIDER_CACHE_READ_VERSIONS, "provider_cache_write_version": PROVIDER_CACHE_WRITE_VERSION, "candle_slot_contract_sha256": c.hash, "boundary_proof_write_sha256": c.BoundaryProofCompatibility.WriteSHA256, "boundary_proof_read_sha256": c.BoundaryProofCompatibility.ReadSHA256, "wts_history": wtsHistoryReadiness(root), "official_calendar": wtsOfficialReadiness(reader)}
}

// Exact venue consumer seam for N2. Reason strings survive instead of silently
// falling back when the calendar is unavailable.
func (s *MarketCalendarService) MarketDateEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	var empty marketCalendarLedgerEntry
	if parsed, err := time.ParseInLocation("20060102", date, time.UTC); err != nil || parsed.Format("20060102") != date {
		return empty, fmt.Errorf("invalid calendar date")
	}
	if market == "kr" && venue == "nxt" {
		c, e := readNxtCutover(s.root)
		if e != nil || date > c.Watermark {
			return empty, fmt.Errorf("nxt_calendar_unready")
		}
	}
	ledger, e := s.readMarketLedger()
	if e != nil {
		return empty, e
	}
	contract, e := loadSlotContract()
	if e != nil {
		return empty, e
	}
	var found *marketCalendarLedgerEntry
	for _, entry := range ledger.Entries {
		if entry.Market == market && entry.Venue == venue && entry.Date == date {
			if found != nil {
				return empty, fmt.Errorf("duplicate calendar date")
			}
			copy := entry
			found = &copy
		}
	}
	if found == nil || (found.State != calendarConfirmedOpen && found.State != calendarConfirmedClosed) || found.Proof.ProofID == "" {
		return empty, fmt.Errorf("calendar_unverified")
	}
	if e = contract.validate(*found); e != nil {
		return empty, e
	}
	return *found, nil
}

// MarketBoundaryEntry is N2's boundary consumer seam. A legacy open-date seed
// has no exchange boundary history, so ordinary hours cannot be assumed on an
// unverified early-close date. MarketDateEntry preserves date-only consumers.
func (s *MarketCalendarService) MarketBoundaryEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	entry, err := s.MarketDateEntry(market, venue, date)
	if err != nil {
		return entry, err
	}
	if entry.State == calendarConfirmedOpen && entry.BoundaryOverrides == nil && !(market == "kr" && venue == "nxt") {
		return entry, fmt.Errorf("boundary_history_unverified")
	}
	return entry, nil
}
