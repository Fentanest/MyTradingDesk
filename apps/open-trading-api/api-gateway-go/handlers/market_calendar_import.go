package handlers

// CALIMP: public bundle importer shared by the shadow tool and WTS producer.
// A failed receive retains the verified bundle and immediately records revocations.
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/netdial"
)

const (
	mcalBaseURL      = "https://raw.githubusercontent.com/Fentanest/WorklazyTools/market-calendar-data/public/v2/"
	mcalMaxFileBytes = 64 << 20
)

var mcalYearFile = regexp.MustCompile(`^calendar-(\d{4})\.json$`)

type mcalManifest struct {
	SchemaVersion int    `json:"schema_version"`
	GenerationID  string `json:"generation_id"`
	CreatedAt     string `json:"created_at"`
	Files         []struct {
		Path   string `json:"path"`
		Year   int    `json:"year"`
		SHA256 string `json:"sha256"`
	} `json:"files"`
	Scopes []mcalScope `json:"scopes"`
}
type mcalScope struct {
	Basis              string  `json:"basis,omitempty"`
	Venue              string  `json:"venue"`
	Year               int     `json:"year"`
	Included           bool    `json:"included"`
	EvidenceGeneration *string `json:"evidence_generation"`
	LastCheckedAt      string  `json:"last_checked_at"`
	Validity           string  `json:"validity"`
	Reason             *string `json:"reason"`
	// 외부 발행기의 명시 미공표 판정(MCAL-C r8): 연간 출처 페이지를 정상으로 받았고
	// 대상 연도가 없음을 확인했을 때만 true, 근거 목록 동반. 필드 부재 = false.
	Unpublished         *bool             `json:"unpublished"`
	UnpublishedEvidence []json.RawMessage `json:"unpublished_evidence"`
}

func (s mcalScope) key() string { return fmt.Sprintf("%s/%d", s.Venue, s.Year) }

type mcalSession struct {
	Code  string `json:"code"`
	Start string `json:"start"`
	End   string `json:"end"`
	TZ    string `json:"tz"`
}
type mcalRow struct {
	Date     string        `json:"date"`
	Venue    string        `json:"venue"`
	Status   string        `json:"status"`
	Sessions []mcalSession `json:"sessions"`
	Notes    []string      `json:"notes,omitempty"`
	Special  *string       `json:"special"`
	Reason   *string       `json:"reason"`
	hash     string        // 원본 행 바이트의 sha256
	file     string
	fileHash string
}

// mcalScopeClock: 신선도 시계. LastValidCheckedAt 은 그 scope 가 valid 일 때의
// last_checked_at 만 채택한다. held/stale 시도·다른 연도 발행·재다운로드로는
// 연장하지 않는다(manifest created_at 은 쓰지 않음).
type mcalScopeClock struct {
	LastValidCheckedAt string `json:"last_valid_checked_at,omitempty"`
	Validity           string `json:"validity"`
	Included           bool   `json:"included"`
	// 미공표 held: 검증된 manifest 의 scope.unpublished == true 이고 unpublished_evidence
	// 가 비어 있지 않을 때만. reason 문자열로 추론하지 않는다(연간 근거 부재 ≠ 미공표).
	Unpublished bool `json:"unpublished"`
}
type mcalFreshness struct {
	Scopes                map[string]mcalScopeClock `json:"scopes"`
	LastSuccessDownloadAt string                    `json:"last_success_download_at,omitempty"`
	LastAttemptAt         string                    `json:"last_attempt_at,omitempty"`
	LastError             string                    `json:"last_error,omitempty"`
}

// verified=false 이면 묶음 검증에 실패한 manifest 다. 그 경우 valid 로의 상향·포함
// 여부·미공표 판정은 받아들이지 않고(이전 미공표 표시도 해제), held/stale 로 바뀐
// 유효성 변화(하향)만 즉시 반영한다. 사용 허가는 변환기가 최신 Validity 로 판정한다.
func mcalAdvanceFreshness(prev mcalFreshness, m mcalManifest, verified bool, now time.Time) mcalFreshness {
	next := mcalFreshness{Scopes: map[string]mcalScopeClock{}, LastSuccessDownloadAt: prev.LastSuccessDownloadAt}
	for k, v := range prev.Scopes {
		next.Scopes[k] = v
	}
	for _, s := range m.Scopes {
		clock := next.Scopes[s.key()]
		if !verified {
			clock.Unpublished = false
			if s.Validity != "valid" {
				clock.Validity = s.Validity
			}
			next.Scopes[s.key()] = clock
			continue
		}
		clock.Validity, clock.Included = s.Validity, s.Included
		clock.Unpublished = s.Validity == "held" && s.Unpublished != nil && *s.Unpublished && len(s.UnpublishedEvidence) > 0
		if s.Validity == "valid" && s.Included {
			at, err := time.Parse(time.RFC3339Nano, s.LastCheckedAt)
			prevAt, prevErr := time.Parse(time.RFC3339Nano, clock.LastValidCheckedAt)
			if err == nil && !at.After(now) && (prevErr != nil || at.After(prevAt)) {
				clock.LastValidCheckedAt = at.UTC().Format(time.RFC3339Nano)
			}
		}
		next.Scopes[s.key()] = clock
	}
	return next
}

type mcalPointer struct {
	ManifestSHA256 string `json:"manifest_sha256"`
	GenerationID   string `json:"generation_id"`
	ReceivedAt     string `json:"received_at"`
}
type mcalBundle struct {
	Pointer  mcalPointer
	Manifest mcalManifest
	Years    map[int][]mcalRow
}

type mcalImporter struct {
	dir    string
	base   string
	client *http.Client
}

func newMcalImporter(dir string) *mcalImporter {
	return &mcalImporter{dir: dir, base: mcalBaseURL, client: &http.Client{Timeout: 90 * time.Second, Transport: netdial.IPv4Transport()}}
}

func (m *mcalImporter) get(ctx context.Context, name string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.base+name, nil)
	if err != nil {
		return nil, err
	}
	res, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mcal_fetch_status %s %d", name, res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, mcalMaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > mcalMaxFileBytes {
		return nil, fmt.Errorf("mcal_fetch_byte_cap %s", name)
	}
	return raw, nil
}

func mcalParseManifest(raw []byte) (mcalManifest, error) {
	var m mcalManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, err
	}
	// 1 = archived v1 bundle replay, 2 = library/rules/cross-check v2 bundle.
	// Any other value (0, 3, ...) is a different manifest contract.
	if (m.SchemaVersion != 1 && m.SchemaVersion != 2) || m.GenerationID == "" || len(m.Files) == 0 {
		return m, fmt.Errorf("mcal_manifest_schema")
	}
	for _, f := range m.Files {
		match := mcalYearFile.FindStringSubmatch(f.Path)
		if match == nil || match[1] != fmt.Sprint(f.Year) || !validCalendarHash(f.SHA256) {
			return m, fmt.Errorf("mcal_manifest_file %q", f.Path)
		}
	}
	return m, nil
}

func (m *mcalImporter) readFreshness() mcalFreshness {
	var f mcalFreshness
	raw, err := os.ReadFile(filepath.Join(m.dir, "freshness.json"))
	if err == nil {
		_ = json.Unmarshal(raw, &f)
	}
	if f.Scopes == nil {
		f.Scopes = map[string]mcalScopeClock{}
	}
	return f
}

// run: 기동 시·06:30/07:30/12:00/18:00 KST 및 수동 받기에서 호출된다. manifest 가 현재 묶음과 같으면 연도 파일은
// 다시 받지 않는다(성공 다운로드 시각만 갱신, scope 시계는 연장되지 않음).
func (m *mcalImporter) run(ctx context.Context, now time.Time) (err error) {
	fresh := m.readFreshness()
	var manifest mcalManifest
	parsed, verified := false, false
	defer func() {
		if parsed {
			fresh = mcalAdvanceFreshness(fresh, manifest, verified, now)
		}
		fresh.LastAttemptAt = now.UTC().Format(time.RFC3339Nano)
		fresh.LastError = ""
		if err != nil {
			fresh.LastError = err.Error()
		} else {
			fresh.LastSuccessDownloadAt = fresh.LastAttemptAt
		}
		if werr := writeMcalPublicJSON(filepath.Join(m.dir, "freshness.json"), fresh); werr != nil && err == nil {
			err = werr
		}
	}()
	rawManifest, err := m.get(ctx, "manifest.json")
	if err != nil {
		return err
	}
	if manifest, err = mcalParseManifest(rawManifest); err != nil {
		return err
	}
	parsed = true
	manifestSHA := calendarHash(rawManifest)
	if current, cerr := loadMcalBundle(m.dir); cerr == nil && current.Pointer.ManifestSHA256 == manifestSHA {
		if err := m.makeBundleReadable(current); err != nil {
			return err
		}
		verified = true
		return nil
	}
	// Revoke as soon as the manifest arrives, before potentially slow year files.
	// No unverified clock advance or unpublished exception is granted here.
	if err := writeMcalPublicJSON(filepath.Join(m.dir, "freshness.json"), mcalAdvanceFreshness(fresh, manifest, false, now)); err != nil {
		return err
	}
	files := map[string][]byte{"manifest.json": rawManifest}
	for _, f := range manifest.Files {
		raw, err := m.get(ctx, f.Path)
		if err != nil {
			return err
		}
		if calendarHash(raw) != f.SHA256 {
			return fmt.Errorf("mcal_file_sha256_mismatch %s", f.Path)
		}
		if _, err := mcalParseRows(raw, f.Path, f.SHA256); err != nil {
			return err
		}
		files[f.Path] = raw
	}
	pointer := mcalPointer{ManifestSHA256: manifestSHA, GenerationID: manifest.GenerationID, ReceivedAt: now.UTC().Format(time.RFC3339Nano)}
	if err := m.storeBundle(pointer, files); err != nil {
		return err
	}
	verified = true
	return nil
}

// 묶음 폴더를 임시 이름으로 완성한 뒤 rename 하고, 마지막에 current.json 을
// 원자적으로 바꾼다. 정리는 검증된 받기/발행 시도 후 현재/직전 참조를 보호한다.
func (m *mcalImporter) storeBundle(pointer mcalPointer, files map[string][]byte) error {
	bundles := filepath.Join(m.dir, "bundles")
	if err := os.MkdirAll(bundles, 0o755); err != nil {
		return err
	}
	final := filepath.Join(bundles, pointer.ManifestSHA256)
	tmp, err := os.MkdirTemp(bundles, ".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	// Public evidence only; feed UID 65532 has no publisher group membership.
	for _, dir := range []string{m.dir, bundles, tmp} {
		if err := os.Chmod(dir, 0o755); err != nil {
			return err
		}
	}
	received, _ := json.MarshalIndent(pointer, "", "  ")
	files["received.json"] = append(received, '\n')
	for name, raw := range files {
		if err := os.WriteFile(filepath.Join(tmp, name), raw, 0o644); err != nil {
			return err
		}
	}
	// A previously archived hash may still be referenced by a publication.
	// Reuse its original received clock; never delete or overwrite its bytes.
	if _, err := os.Lstat(final); err == nil {
		for name, raw := range files {
			if name == "received.json" {
				continue
			}
			existing, err := os.ReadFile(filepath.Join(final, name))
			if err != nil || !bytes.Equal(existing, raw) {
				return fmt.Errorf("mcal_existing_bundle_mismatch")
			}
		}
		raw, err := os.ReadFile(filepath.Join(final, "received.json"))
		if err != nil {
			return err
		}
		var previous mcalPointer
		if json.Unmarshal(raw, &previous) != nil || previous.ManifestSHA256 != pointer.ManifestSHA256 || previous.GenerationID != pointer.GenerationID {
			return fmt.Errorf("mcal_existing_bundle_pointer")
		}
		if _, err := time.Parse(time.RFC3339Nano, previous.ReceivedAt); err != nil {
			return err
		}
		return writeMcalPublicJSON(filepath.Join(m.dir, "current.json"), previous)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmp, final); err != nil {
		return err
	}
	if err := writeMcalPublicJSON(filepath.Join(m.dir, "current.json"), pointer); err != nil {
		return err
	}
	return nil
}

func mcalReadPointer(dir string) (mcalPointer, error) {
	var p mcalPointer
	raw, err := os.ReadFile(filepath.Join(dir, "current.json"))
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	if !validCalendarHash(p.ManifestSHA256) {
		return p, fmt.Errorf("mcal_pointer")
	}
	return p, nil
}

// Check decoded key spellings before unmarshalling into Go structs, which also
// match case variants. Read keys in order so duplicates cannot be overwritten.
func mcalObject(raw []byte, required, optional []string) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, fmt.Errorf("mcal expected object")
	}
	fields := make(map[string]json.RawMessage, len(required)+len(optional))
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return nil, err
		}
		key := token.(string) // JSON object names are strings.
		if _, exists := fields[key]; exists || !slices.Contains(required, key) && !slices.Contains(optional, key) {
			return nil, fmt.Errorf("mcal unexpected or duplicate key %q", key)
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, err
		}
		fields[key] = value
	}
	for _, key := range required {
		if fields[key] == nil || bytes.Equal(fields[key], []byte("null")) {
			return nil, fmt.Errorf("mcal missing required key %q", key)
		}
	}
	return fields, nil
}

func mcalDecodeRow(raw []byte, row *mcalRow) error {
	fields, err := mcalObject(raw, []string{"date", "venue", "status", "sessions"}, []string{"special", "reason", "sources", "notes"})
	if err != nil {
		return err
	}
	var sessions []json.RawMessage
	if err := json.Unmarshal(fields["sessions"], &sessions); err != nil {
		return err
	}
	for _, session := range sessions {
		if _, err := mcalObject(session, []string{"code", "start", "end", "tz"}, nil); err != nil {
			return err
		}
	}
	if sources := fields["sources"]; sources != nil && sources[0] != '[' {
		return fmt.Errorf("mcal sources must be an array")
	}
	if rawNotes := fields["notes"]; rawNotes != nil {
		var notes []*string
		if err := json.Unmarshal(rawNotes, &notes); err != nil {
			return err
		}
		if notes == nil {
			return fmt.Errorf("mcal notes must be an array")
		}
		if slices.Contains(notes, nil) {
			return fmt.Errorf("mcal note must be a string")
		}
	}
	return json.Unmarshal(raw, row)
}

// A uniquely spelled case variant helps locate a damaged row for quarantine.
// Only an exact key can participate in successful decoding.
func mcalCoordinate(fields map[string]json.RawMessage, name string) string {
	value, exact := fields[name]
	if !exact {
		for key, field := range fields {
			if strings.EqualFold(key, name) {
				if value != nil {
					return ""
				}
				value = field
			}
		}
	}
	var result string
	_ = json.Unmarshal(value, &result)
	return result
}

func mcalParseRows(raw []byte, file, fileHash string) ([]mcalRow, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	if items == nil {
		return nil, fmt.Errorf("mcal expected row array")
	}
	rows := make([]mcalRow, 0, len(items))
	for _, item := range items {
		var r mcalRow
		if err := mcalDecodeRow(item, &r); err != nil {
			// Keep the damaged row's coordinate and raw proof so only that day fails.
			var fields map[string]json.RawMessage
			if json.Unmarshal(item, &fields) != nil {
				return nil, err
			}
			date, venue := mcalCoordinate(fields, "date"), mcalCoordinate(fields, "venue")
			if date == "" || venue == "" {
				return nil, err
			}
			reason := "malformed_row"
			r = mcalRow{Date: date, Venue: venue, Status: "unknown", Reason: &reason}
		}
		r.hash, r.file, r.fileHash = calendarHash(item), file, fileHash
		rows = append(rows, r)
	}
	return rows, nil
}

// 저장된 현재 묶음을 sha256 으로 다시 대조해 읽는다.
func loadMcalBundle(dir string) (mcalBundle, error) {
	b := mcalBundle{Years: map[int][]mcalRow{}}
	p, err := mcalReadPointer(dir)
	if err != nil {
		return b, err
	}
	b.Pointer = p
	root := filepath.Join(dir, "bundles", p.ManifestSHA256)
	rawManifest, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if err != nil {
		return b, err
	}
	if calendarHash(rawManifest) != p.ManifestSHA256 {
		return b, fmt.Errorf("mcal_manifest_sha256_mismatch")
	}
	if b.Manifest, err = mcalParseManifest(rawManifest); err != nil {
		return b, err
	}
	for _, f := range b.Manifest.Files {
		raw, err := os.ReadFile(filepath.Join(root, f.Path))
		if err != nil {
			return b, err
		}
		if calendarHash(raw) != f.SHA256 {
			return b, fmt.Errorf("mcal_file_sha256_mismatch %s", f.Path)
		}
		if b.Years[f.Year], err = mcalParseRows(raw, f.Path, f.SHA256); err != nil {
			return b, err
		}
	}
	return b, nil
}

func writeMcalPublicJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeCalendarBytesAtomicMode(path, append(raw, '\n'), 0o644)
}

// Upgrade an already verified P1 archive in place; touch public import paths only.
func (m *mcalImporter) makeBundleReadable(b mcalBundle) error {
	bundles := filepath.Join(m.dir, "bundles")
	root := filepath.Join(bundles, b.Pointer.ManifestSHA256)
	for _, dir := range []string{m.dir, bundles, root} {
		if err := os.Chmod(dir, 0o755); err != nil {
			return err
		}
	}
	names := []string{"manifest.json", "received.json"}
	for _, file := range b.Manifest.Files {
		names = append(names, file.Path)
	}
	for _, name := range names {
		if err := os.Chmod(filepath.Join(root, name), 0o644); err != nil {
			return err
		}
	}
	return nil
}
