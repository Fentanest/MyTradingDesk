package handlers

// N14-A post-validation resolver mirrors Rust calendar_resolver.rs. Replay is
// restricted to sources bound by the published proof; caches cannot introduce a
// newer fact. Inferring a surviving direction from a conflict's source string,
// or deleting unowned raw/hash fields, was rejected. CalendarProof's existing
// ordered JSON hash contract is unchanged.
import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/officialcal"
)

func newOfficialCalendarProof(res officialcal.LedgerResolution, official *officialEvidence) marketCalendarProof {
	return officialcal.NewOfficialCalendarProof[mcalEvidence, officialEvidence](res, official, func(o *officialEvidence) { o.verified = true })
}

var (
	canonicalCalendarProof  = officialcal.CanonicalCalendarProof[mcalEvidence, officialEvidence]
	combineCalendarProofs   = officialcal.CombineCalendarProofs[mcalEvidence, officialEvidence]
	providerCalendarProof   = officialcal.ProviderCalendarProof[mcalEvidence, officialEvidence]
	calendarProofBound      = officialcal.CalendarProofBound[mcalEvidence, officialEvidence]
	calendarBasis           = officialcal.CalendarBasis
	resolveCalendarEvidence = officialcal.ResolveCalendarEvidence[mcalEvidence, officialEvidence]
	invalidHolidayEntry     = officialcal.InvalidHolidayEntry[mcalEvidence, officialEvidence]
)

func calendarConfirmed(state string) bool {
	return state == calendarConfirmedOpen || state == calendarConfirmedClosed
}
func calendarReadIO(err error) bool {
	var pathError *os.PathError
	return errors.As(err, &pathError) && !errors.Is(err, os.ErrNotExist)
}
func (s *MarketCalendarService) replayHolidayEntry(entry marketCalendarLedgerEntry, writer string) (marketCalendarLedgerEntry, error) {
	replayed, err := s.replayHolidayEvidence(entry, writer)
	if err != nil {
		return replayed, err
	}
	// A surviving rule/provider must not erase a retired opposing candle fact.
	boundToRetiredCandle := false
	for _, ref := range entry.Proof.SourceRefs {
		boundToRetiredCandle = boundToRetiredCandle || strings.HasPrefix(ref, "candle-store/")
	}
	if (weekendRuleTagged(entry) || krProviderTagged(entry) || boundToRetiredCandle) && replayed.Proof.ProofID != entry.Proof.ProofID {
		return invalidHolidayEntry(entry), nil
	}
	return replayed, nil
}

func (s *MarketCalendarService) replayHolidayEvidence(entry marketCalendarLedgerEntry, writer string) (marketCalendarLedgerEntry, error) {
	date, dateErr := time.Parse("20060102", entry.Date)
	weekend := weekendRuleTagged(entry)
	if (!weekend && !krProviderTagged(entry) && (entry.Market != "us" || entry.Venue != "regular")) || dateErr != nil || date.Format("20060102") != entry.Date {
		return invalidHolidayEntry(entry), nil
	}
	published := entry.Proof
	if canonicalCalendarProof(published).ProofID != published.ProofID {
		return invalidHolidayEntry(entry), nil
	}
	evidence := []marketCalendarLedgerEntry{}
	if weekend {
		rules, err := restoreWeekendRules(entry)
		if err != nil {
			return invalidHolidayEntry(entry), nil
		}
		evidence = append(evidence, rules...)
	}
	root := filepath.Dir(filepath.Dir(s.root))
	if entry.Market == "kr" {
		other, err := s.replayKRWeekendComponents(entry)
		if err != nil {
			return entry, err
		}
		evidence = append(evidence, other...)
		if len(evidence) == 0 {
			return invalidHolidayEntry(entry), nil
		}
		return resolveCalendarEvidence(evidence), nil
	}
	records := []calendarProviderRecord{}
	references := []string{}
	for _, provider := range []string{"kis-us", "ls-us"} {
		reference := "shared/market-calendar/provider-cache/" + provider + "/" + entry.Date + ".json"
		if !containsString(published.ProviderRecordRefs, reference) {
			continue
		}
		raw, err := s.readLedgerReplayFile(filepath.Join(root, reference))
		if calendarReadIO(err) {
			return entry, fmt.Errorf("read calendar evidence %s: %w", reference, err)
		}
		if err != nil {
			continue
		}
		var record calendarProviderRecord
		if json.Unmarshal(raw, &record) != nil || !calendarVersion(PROVIDER_CACHE_READ_VERSIONS, record.SchemaVersion) || record.Date != entry.Date || record.Market != "us" || record.Venue != "regular" || !record.SchemaOK {
			continue
		}
		proof := providerCalendarProof("us_exact_date_dual_provider", []string{reference}, []calendarProviderRecord{record})
		if !calendarProofBound(proof, published) {
			continue
		}
		if record.RawResponseRef != "shared/market-calendar/provider-raw/"+record.ResponseHash+".json" {
			continue
		}
		raw, err = s.readLedgerReplayFile(filepath.Join(root, record.RawResponseRef))
		if calendarReadIO(err) {
			return entry, fmt.Errorf("read calendar raw: %w", err)
		}
		if err != nil || calendarHash(raw) != record.ResponseHash {
			continue
		}
		if !replayUSCalendarRecord(provider, record, raw) {
			continue
		}
		records = append(records, record)
		references = append(references, reference)
	}
	positive, bothZero := false, len(records) == 2
	for _, r := range records {
		positive = positive || r.ExactPositiveRows > 0
		bothZero = bothZero && r.Completed && r.ErrorClass == "" && r.ExactPositiveRows == 0
	}
	// CAL-0e: zero rows from different re-query rounds never prove closure.
	bothZero = bothZero && records[0].RequeryRound == records[1].RequeryRound
	if len(records) > 0 {
		direct := providerCalendarProof("us_exact_date_dual_provider", references, records)
		e := entry
		e.HolidayObservation = nil
		e.BoundaryOverrides = nil
		e.Proof = direct
		if positive {
			e.State = calendarConfirmedOpen
			e.Source = "kis-or-ls:exact-date-positive"
		} else if bothZero {
			e.State = calendarConfirmedClosed
			e.Source = "kis+ls:exact-date-zero"
		} else {
			e.State = calendarUnverified
			e.Source = "kis+ls:unverified"
		}
		evidence = append(evidence, e)
	}
	if observation := entry.HolidayObservation; observation != nil {
		err := s.validateHolidayObservation(entry.Market, entry.Venue, entry.Date, *observation)
		if calendarReadIO(err) {
			return entry, err
		}
		if writer == finnhubHolidayWriterRevision && err == nil {
			for _, reference := range published.ProviderRecordRefs {
				prefix := "shared/market-calendar/provider-cache/finnhub-us-holiday/"
				if !strings.HasPrefix(reference, prefix) || !strings.HasSuffix(reference, ".json") {
					continue
				}
				manifestDate := strings.TrimSuffix(strings.TrimPrefix(reference, prefix), ".json")
				parsedDate, err := time.Parse("20060102", manifestDate)
				if err != nil || parsedDate.Format("20060102") != manifestDate {
					continue
				}
				raw, err := s.readLedgerReplayFile(filepath.Join(root, reference))
				if calendarReadIO(err) {
					return entry, fmt.Errorf("read Finnhub ledger-bound manifest: %w", err)
				}
				if err != nil {
					continue
				}
				var record calendarProviderRecord
				if json.Unmarshal(raw, &record) != nil || record.Date != manifestDate || record.SchemaVersion != 2 || record.Provider != "finnhub" || record.Market != "us" || record.Venue != "regular" || record.Endpoint != finnhubHolidayPath || record.TR != "finnhub-market-holiday" || record.RequestHash != finnhubHolidaySemanticRequestHash() || !record.SchemaOK || !record.Completed || record.ErrorClass != "" || record.EndProof != "complete_explicit_date_snapshot" {
					continue
				}
				if len(record.Request) != 1 || record.Request["exchange"] != "US" || record.Coverage == nil || record.RowsTotal != len(record.HolidayObservations) {
					continue
				}
				attempted, err := time.Parse(time.RFC3339Nano, record.AttemptedAt)
				if err != nil || finnhubCalendarCollectionDate(attempted) != record.Date {
					continue
				}
				observed, err := time.Parse(time.RFC3339Nano, record.Coverage.ObservedAt)
				if err != nil || !observed.Equal(attempted) {
					continue
				}
				if record.RawResponseRef != "shared/market-calendar/provider-raw/"+record.ResponseHash+".json" {
					continue
				}
				raw, err = s.readLedgerReplayFile(filepath.Join(root, record.RawResponseRef))
				if calendarReadIO(err) {
					return entry, err
				}
				if err != nil || calendarHash(raw) != record.ResponseHash {
					continue
				}
				expected, coverage, err := parseFinnhubHolidayResponse(raw, observed, record.RawResponseRef, record.ResponseHash, record.RequestHash)
				if err != nil {
					continue
				}
				want, _ := json.Marshal(expected)
				got, _ := json.Marshal(record.HolidayObservations)
				covWant, _ := json.Marshal(coverage)
				covGot, _ := json.Marshal(record.Coverage)
				obsWant, _ := json.Marshal(expected[entry.Date])
				obsGot, _ := json.Marshal(observation)
				if !bytes.Equal(want, got) || !bytes.Equal(covWant, covGot) || !bytes.Equal(obsWant, obsGot) {
					continue
				}
				kind, state := "finnhub_early_close_metadata", calendarUnverified
				if observation.Kind == "full_close" {
					kind = "finnhub_explicit_full_close"
					state = calendarConfirmedClosed
				}
				proof := providerCalendarProof(kind, []string{reference}, []calendarProviderRecord{record})
				if calendarProofBound(proof, published) {
					e := entry
					e.State = state
					e.Source = "finnhub:market-holiday"
					e.Proof = proof
					e.BoundaryOverrides = nil
					evidence = append(evidence, e)
				}
			}
		}
	}
	if len(evidence) == 0 {
		return invalidHolidayEntry(entry), nil
	}
	return resolveCalendarEvidence(evidence), nil
}

func replayUSCalendarRecord(provider string, r calendarProviderRecord, raw []byte) bool {
	request, _ := json.Marshal(r.Request)
	if calendarHash(request) != r.RequestHash {
		return false
	}
	parsed := r
	parsed.SchemaOK = false
	parsed.Completed = false
	parsed.EndProof = ""
	parsed.ExactPositiveRows = 0
	parsed.RowsTotal = 0
	parsed.ErrorClass = ""
	parsed.ExpectedOutBlocks = nil
	parsed.ObservedOutBlocks = nil
	if provider == "kis-us" {
		if r.Provider != "kis" || r.Endpoint != usCalendarPath || r.TR != usCalendarTR || r.Request["FID_INPUT_DATE_1"] != r.Date || r.Request["FID_INPUT_DATE_2"] != r.Date {
			return false
		}
		parseUSKISResponse(&parsed, raw)
	} else {
		if r.Provider != "ls" || r.Endpoint != "/overseas-stock/chart" || r.TR != "g3204" || r.Request["sdate"] != r.Date || r.Request["edate"] != r.Date {
			return false
		}
		var payload map[string]any
		if json.Unmarshal(raw, &payload) != nil {
			return false
		}
		parsed.ProviderCode = mapString(payload, "rsp_cd")
		parseUSLSResponse(&parsed, payload)
	}
	return parsed.SchemaOK && parsed.Completed == r.Completed && parsed.EndProof == r.EndProof && parsed.ExactPositiveRows == r.ExactPositiveRows && parsed.RowsTotal == r.RowsTotal
}
