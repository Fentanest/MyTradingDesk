package handlers

// C2: native replay of the frozen C1 published-schedule contract. Admission is
// local to these consumers; a wire kind/state is never an authority token.
import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/officialcal"
)

type officialObject = officialcal.Object

func oo(v any) officialObject           { return officialcal.AsObject(v) }
func oa(v any) []any                    { return officialcal.AsArray(v) }
func osText(v any) string               { return officialcal.AsString(v) }
func oj(v any) []byte                   { return officialcal.CanonicalJSON(v) }
func oh(v any) string                   { return officialcal.CanonicalHash(v) }
func oc(v any) officialObject           { return officialcal.CloneObject(v) }
func oe(a, b any) bool                  { return officialcal.WireEqual(a, b) }
func om(s, p string) [][]string         { return officialcal.MatchAll(s, p) }
func officialStripTags(s string) string { return officialcal.StripTags(s) }
func plainOfficial(s string) string     { return officialcal.PlainText(s) }
func officialDate(s string) (time.Time, error) {
	return officialcal.ParseDate(s)
}
func officialDays(start, end string) []string { return officialcal.DateRange(start, end) }
func officialKRX(raw []byte, year string) ([]string, error) {
	return officialcal.ParseKRXAnnual(raw, year)
}
func officialKASI(raw []byte, year string, publication bool) (officialObject, error) {
	return officialcal.ParseKASI(raw, year, publication)
}
func officialSemantic(raw []byte, parser string) ([]byte, error) {
	return officialcal.Semantic(raw, parser)
}
func officialScopes(c officialObject, id string) []any { return officialcal.Scopes(c, id) }
func officialContains(a any, s string) bool            { return officialcal.Contains(a, s) }
func officialAffects(f officialObject, venue, day, axis string) bool {
	return officialcal.Affects(f, venue, day, axis)
}
func officialEntry(day, venue string, c, sources, failures officialObject, holidays map[string][]string) officialObject {
	return officialcal.DeriveEntry(day, venue, c, sources, failures, holidays)
}
func officialCoverage(entries []any) officialObject { return officialcal.Coverage(entries) }

type officialCalendar struct {
	*officialcal.Calendar
	files map[string]os.FileInfo
}

func readOfficialCalendar(root, dir string, read func(string) ([]byte, error)) (*officialCalendar, error) {
	files := map[string]os.FileInfo{}
	originalRead := read
	read = func(p string) ([]byte, error) {
		before, _ := os.Stat(p)
		raw, err := originalRead(p)
		after, _ := os.Stat(p)
		if before != nil && !sameWTSFile(before, after) {
			return nil, fmt.Errorf("official input changed")
		}
		files[p] = after
		return raw, err
	}
	c, e := officialcal.Replay(officialcal.ReplayOptions{
		MaxDocumentBytes: maxMarketLedgerBytes,
		OfficialDocPath:  filepath.Join(root, "shared/wts-official/official-calendar.json"),
		RawDirPath:       filepath.Join(root, "shared/wts-official/calendar-raw"),
		StatusPath:       filepath.Join(root, "shared/wts-official/official-calendar-status.json"),
		ContractDir:      dir,
		Read:             read,
	})
	if e != nil {
		return nil, e
	}
	return &officialCalendar{Calendar: c, files: files}, nil
}

func (c *officialCalendar) decision(venue, day string, now time.Time) officialObject {
	return c.Calendar.Decision(venue, day, now)
}

func (c *officialCalendar) coverage() officialObject { return c.Calendar.Coverage() }

// Used only after a generation replay. Private marker cannot be deserialized.
type officialEvidence struct {
	Generation string                     `json:"generation_sha256"`
	Entry      officialObject             `json:"entry"`
	Observed   *marketCalendarLedgerEntry `json:"observed,omitempty"`
	verified   bool
	health     officialObject
}

func officialAdmitted(e marketCalendarLedgerEntry) bool {
	p := e.Proof.Official
	if p == nil || !p.verified || e.State == calendarUnverified {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, osText(oo(p.Entry["proof"])["last_verified_at"]))
	return err == nil && !time.Now().Before(at)
}
func officialTagged(e marketCalendarLedgerEntry) bool {
	return e.Proof.Official != nil || strings.HasPrefix(e.Source, "official:") || strings.HasPrefix(e.Proof.Kind, "official_")
}
func (c *officialCalendar) ledgerEntry(venue, day string, now time.Time) marketCalendarLedgerEntry {
	r := c.Entries[[2]string{venue, day}]
	h := c.decision(venue, day, now)
	e := marketCalendarLedgerEntry{Market: "kr", Venue: venue, Date: day, State: calendarUnverified, Source: "official:published_schedule"}
	p := oo(r["proof"])
	e.Proof = canonicalCalendarProof(marketCalendarProof{Kind: "official_schedule_v1"})
	e.Proof.Official = &officialEvidence{Generation: osText(c.Doc["generation_sha256"]), Entry: r, health: h}
	if h["date_admissible"] == true {
		e.State = osText(r["state"])
		e.Proof.Kind = osText(p["kind"])
		e.Proof.ProofID = osText(p["proof_sha256"])
		e.Proof.Official.verified = true
	}
	e.Basis = calendarBasis(e.State)
	return e
}
