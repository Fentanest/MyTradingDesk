package handlers

// CALIMP-P1 변환기(계획 §3): 외부 행 → 내부 WTS 달력 엔트리. 그림자 비교 전용이며
// P2 reader도 같은 변환기를 재사용한다. publish 전환은 P3다.
//
// 외부가 보증하는 범위: 개장/휴장/미확인, 필수 세션(KRX opening_auction·regular·
// closing_auction, NXT pre·main·after, US regular), 특수일.
// 내부 계약이 보충하는 범위: 정규화한 외부 필수 세션이 그날 유효한 국내 세션 계약의
// 필수 세션과 정확히 같은 날(일반일)만 boundary_overrides=nil 로 두어 나머지 세션
// (KRX 장후 종가·애프터, NXT 애프터 단일가 등)을 계약에서 채운다. 특수일은 외부가
// 준 필수 세션만 연다. 미장 조기폐장 애프터는 달력 투영 계약을 따른다.
import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	svcket "github.com/fentanest/mytradingdesk/pkg/svckit/et"
	svckst "github.com/fentanest/mytradingdesk/pkg/svckit/kst"
)

const (
	mcalConverterVersion = "mcal-convert-v1"
	mcalCutover          = "19850101" // Public history begins in 1985 (shadow report metadata).
	mcalProofKind        = "market-calendar-import-v1"
	mcalSource           = "market-calendar:import"
	mcalScopeExpiry      = 7 * 24 * time.Hour
)

// 변환 결과 한 칸. Reason 은 미확인 사유, USVenues 는 미장에 실제 사용한 거래소.
type mcalOut struct {
	Row          wtsDay
	Reason       string
	USVenues     []string
	Special      string
	RegularBreak string
}

type mcalProjectionContract struct {
	IgnoredSourceSessions map[string][]string         `json:"ignored_source_sessions"`
	After                 struct{ Start, End string } `json:"us_early_close_after"`
	BreakPrefix           string                      `json:"krx_regular_break_note_prefix"`
}

type mcalDeclaration struct {
	Projection        mcalProjectionContract
	Boundaries        map[string]int `json:"boundaries"`
	EffectiveSelector struct {
		Rules []struct {
			EffectiveFrom string `json:"effective_from"`
		} `json:"rules"`
		LegacyOverrides struct {
			Boundaries map[string]int `json:"boundaries"`
		} `json:"legacy_overrides"`
	} `json:"effective_selector"`
	OfficialWindows map[string][]struct {
		Code  string `json:"code"`
		Start string `json:"start_boundary"`
		End   string `json:"end_boundary"`
	} `json:"official_windows"`
}

var mcalRequiredCodes = map[string][]string{
	"krx": {"opening_auction", "regular", "closing_auction"},
	"nxt": {"pre", "main", "after_execution"},
}

func loadMcalDeclaration(c slotContract) (mcalDeclaration, error) {
	var d mcalDeclaration
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), c.Sources["kr"].File))
	if err != nil {
		return d, err
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return d, err
	}
	if len(d.EffectiveSelector.Rules) != 1 {
		return d, fmt.Errorf("mcal_declaration_selector")
	}
	raw, err = os.ReadFile(filepath.Join(slotContractDir(), "calendar-projection-contract.json"))
	if err != nil {
		return d, err
	}
	if err := json.Unmarshal(raw, &d.Projection); err != nil {
		return d, err
	}
	a, e1 := boundaryClock(d.Projection.After.Start)
	z, e2 := boundaryClock(d.Projection.After.End)
	if e1 != nil || e2 != nil || a >= z || d.Projection.BreakPrefix == "" {
		return d, fmt.Errorf("invalid calendar projection contract")
	}
	return d, nil
}

func mcalClock(second int) string {
	return fmt.Sprintf("%02d:%02d:%02d", second/3600, second/60%60, second%60)
}

// 그 날짜에 유효한 계약(9/14 이전 legacy 경계 포함)의 필수 세션, 시간순.
func (d mcalDeclaration) required(venue, date string) []boundaryWindow {
	legacy := date < strings.ReplaceAll(d.EffectiveSelector.Rules[0].EffectiveFrom, "-", "")
	second := func(name string) int {
		if v, ok := d.EffectiveSelector.LegacyOverrides.Boundaries[name]; legacy && ok {
			return v
		}
		return d.Boundaries[name]
	}
	out := []boundaryWindow{}
	for _, w := range d.OfficialWindows[venue] {
		for _, code := range mcalRequiredCodes[venue] {
			if w.Code == code {
				out = append(out, boundaryWindow{WindowCode: code, Start: mcalClock(second(w.Start)), End: mcalClock(second(w.End))})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// Supplemental windows stay in the hashed source row. Only overnight may cross midnight.
func mcalValidSupplementalWindow(s mcalSession) bool {
	start, e1 := boundaryClock(s.Start)
	end, e2 := boundaryClock(s.End)
	return e1 == nil && e2 == nil && start < 86400 && start != end &&
		(s.Code == "overnight" || start < end)
}

// 정규화: NXT after→after_execution, KRX regular 끝을 closing_auction 시작으로 절단,
// 시간순 정렬. 모르는 코드·시간대·겹침은 오류(→ 미확인).
func mcalNormalizeKR(contract mcalProjectionContract, venue string, sessions []mcalSession) ([]boundaryWindow, error) {
	allowed := map[string]bool{}
	for _, code := range mcalRequiredCodes[venue] {
		allowed[code] = true
	}
	out := []boundaryWindow{}
	closingStart := ""
	for _, s := range sessions {
		if s.TZ == "Asia/Seoul" && slices.Contains(contract.IgnoredSourceSessions[venue], s.Code) {
			if !mcalValidSupplementalWindow(s) {
				return nil, fmt.Errorf("invalid_session_window %s", s.Code)
			}
			continue
		}
		code := s.Code
		if venue == "nxt" && code == "after" {
			code = "after_execution"
		}
		if !allowed[code] || s.TZ != "Asia/Seoul" {
			return nil, fmt.Errorf("unknown_session %s/%s", s.Code, s.TZ)
		}
		if code == "closing_auction" {
			closingStart = s.Start
		}
		out = append(out, boundaryWindow{WindowCode: code, Start: s.Start, End: s.End})
	}
	for i := range out {
		if out[i].WindowCode == "regular" && closingStart != "" && out[i].End > closingStart {
			out[i].End = closingStart
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	previous := -1
	for _, w := range out {
		start, e1 := boundaryClock(w.Start)
		end, e2 := boundaryClock(w.End)
		if e1 != nil || e2 != nil || start >= end || start < previous {
			return nil, fmt.Errorf("invalid_session_window %s", w.WindowCode)
		}
		previous = end
	}
	return out, nil
}

func sameWindows(a, b []boundaryWindow) bool {
	return slices.Equal(a, b)
}

type mcalVenueYear struct {
	usable      bool
	unpublished bool
	reason      string
}

// Date boundaries use the market's zone. Today still expires.
func mcalMarketZone(market string) *time.Location {
	if market == "us" {
		return svcket.Location()
	}
	return svckst.Location()
}

func mcalPast(market, date string, now time.Time) bool {
	return date < now.In(mcalMarketZone(market)).Format("20060102")
}

// Only dates covered by the last valid check's seven calendar days settle.
func mcalPastVerified(market, date string, checked, now time.Time) bool {
	return mcalPast(market, date, now) && date <= checked.In(mcalMarketZone(market)).AddDate(0, 0, 7).Format("20060102")
}

// Archived inclusion and valid evidence remain mandatory; explicit revocations
// apply even to the past. Only age and omission of the latest scope are exempt.
func mcalScopeState(b mcalBundle, f mcalFreshness, venue string, year int, date string, now time.Time) mcalVenueYear {
	key := fmt.Sprintf("%s/%d", venue, year)
	clock := f.Scopes[key]
	included := false
	for _, s := range b.Manifest.Scopes {
		if s.Venue == venue && s.Year == year {
			included = s.Included
		}
	}
	market := "kr"
	if venue == "nyse" || venue == "nasdaq" {
		market = "us"
	}
	past := mcalPast(market, date, now)
	state := mcalVenueYear{unpublished: clock.Unpublished && (past || clock.Validity != "missing")}
	at, err := time.Parse(time.RFC3339Nano, clock.LastValidCheckedAt)
	switch {
	case !included:
		state.reason = "scope_not_included"
	case clock.Validity != "valid" && !(past && clock.Validity == "missing"):
		state.reason = "scope_" + clock.Validity
	case err != nil:
		state.reason = "scope_never_valid"
	case !mcalPastVerified(market, date, at, now) && now.Sub(at) > mcalScopeExpiry:
		state.reason = "scope_expired"
	default:
		state.usable = true
	}
	return state
}

// KRX 점심 휴장일은 생산자가 같은 regular 코드의 창 2개(휴장 전·후)로 낸다.
// L7-D 표현과 같은 의미로 「정규장 외곽 + 장중 휴장 구간」으로 접는다. 원천에 있는
// 창만 쓰고 그 밖의 병합·삭제·시각 보정은 하지 않는다.
func mcalRegularWindows(windows []boundaryWindow) []boundaryWindow {
	out := []boundaryWindow{}
	for _, w := range windows {
		if w.WindowCode == "regular" {
			out = append(out, w)
		}
	}
	return out
}

func mcalCollapseSplitRegular(windows []boundaryWindow) ([]boundaryWindow, string, error) {
	regular := mcalRegularWindows(windows)
	if len(regular) != 2 {
		return nil, "", fmt.Errorf("regular_windows_%d", len(regular))
	}
	first, second := regular[0], regular[1]
	if first.End >= second.Start {
		return nil, "", fmt.Errorf("regular_windows_overlap")
	}
	collapsed := []boundaryWindow{}
	for _, w := range windows {
		if w.WindowCode != "regular" {
			collapsed = append(collapsed, w)
		}
	}
	collapsed = append(collapsed, boundaryWindow{WindowCode: "regular", Start: first.Start, End: second.End})
	sort.SliceStable(collapsed, func(i, j int) bool { return collapsed[i].Start < collapsed[j].Start })
	previous := -1
	for _, w := range collapsed {
		start, e1 := boundaryClock(w.Start)
		end, e2 := boundaryClock(w.End)
		if e1 != nil || e2 != nil || start >= end || start < previous {
			return nil, "", fmt.Errorf("regular_windows_envelope")
		}
		previous = end
	}
	return collapsed, first.End + "/" + second.Start, nil
}

// 행 하나의 변환·검증 실패는 그 (시장, 거래소, 날짜)만 미확인으로 격리한다.
func mcalFinishIsolated(c slotContract, o mcalOut, market, venue, date string, b mcalBundle, rows []mcalRow) (mcalOut, bool, error) {
	if err := mcalFinish(c, &o, market, venue, date, b, rows); err == nil {
		return o, false, nil
	} else {
		o = mcalOut{Reason: "convert_error: " + err.Error()}
	}
	if err := mcalFinish(c, &o, market, venue, date, b, rows); err != nil {
		return o, true, err
	}
	return o, true, nil
}

// 재생·그림자 호출은 조용히, 발행 경로만 격리 경고를 남긴다.
func mcalConvert(c slotContract, d mcalDeclaration, b mcalBundle, f mcalFreshness, now time.Time) (map[[3]string]mcalOut, error) {
	return mcalConvertRows(c, d, b, f, now, false)
}

func mcalConvertPublish(c slotContract, d mcalDeclaration, b mcalBundle, f mcalFreshness, now time.Time) (map[[3]string]mcalOut, error) {
	return mcalConvertRows(c, d, b, f, now, true)
}

func mcalConvertRows(c slotContract, d mcalDeclaration, b mcalBundle, f mcalFreshness, now time.Time, logIsolation bool) (map[[3]string]mcalOut, error) {
	out := map[[3]string]mcalOut{}
	type isolatedYear struct {
		count int
		first string
	}
	isolated := map[string]*isolatedYear{}
	for year, rows := range b.Years {
		index := map[[2]string]mcalRow{}
		for _, r := range rows {
			index[[2]string{r.Venue, r.Date}] = r
		}
		for day := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC); day.Year() == year; day = day.AddDate(0, 0, 1) {
			date := day.Format("20060102")
			scope := map[string]mcalVenueYear{}
			for _, venue := range []string{"krx", "nxt", "nyse", "nasdaq"} {
				scope[venue] = mcalScopeState(b, f, venue, year, date, now)
			}
			for _, venue := range []string{"krx", "nxt"} {
				r, ok := index[[2]string{venue, date}]
				o := mcalOut{}
				switch {
				case !scope[venue].usable:
					o.Reason = scope[venue].reason
				case !ok:
					o.Reason = "row_absent"
				default:
					o = mcalConvertKR(d, venue, r)
				}
				rowsUsed := []mcalRow{}
				if ok {
					rowsUsed = append(rowsUsed, r)
				}
				converted, failed, err := mcalFinishIsolated(c, o, "kr", venue, date, b, rowsUsed)
				if err != nil {
					if logIsolation {
						log.Printf("WTS calendar import dropped kr/%s/%s: %v", venue, date, err)
					}
					continue
				}
				if failed {
					key := venue + "/" + date[:4]
					if isolated[key] == nil {
						isolated[key] = &isolatedYear{first: converted.Reason}
					}
					isolated[key].count++
				}
				out[[3]string{"kr", venue, date}] = converted
			}
			o, used := mcalConvertUS(d.Projection, index, scope, date)
			converted, failed, err := mcalFinishIsolated(c, o, "us", "regular", date, b, used)
			if err != nil {
				if logIsolation {
					log.Printf("WTS calendar import dropped us/regular/%s: %v", date, err)
				}
				continue
			}
			if failed {
				key := "regular/" + date[:4]
				if isolated[key] == nil {
					isolated[key] = &isolatedYear{first: converted.Reason}
				}
				isolated[key].count++
			}
			out[[3]string{"us", "regular", date}] = converted
		}
	}
	if logIsolation {
		keys := make([]string, 0, len(isolated))
		for key := range isolated {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			entry := isolated[key]
			log.Printf("WTS calendar import isolated %d row(s) for %s (first: %s)", entry.count, key, entry.first)
		}
	}
	return out, nil
}

func mcalSpecial(r mcalRow) string {
	if r.Special == nil {
		return ""
	}
	return *r.Special
}

func mcalHasRegularBreak(notes []string, prefix string) bool {
	return slices.ContainsFunc(notes, func(note string) bool { return strings.HasPrefix(note, prefix) })
}

func mcalConvertKR(d mcalDeclaration, venue string, r mcalRow) mcalOut {
	o := mcalOut{Special: mcalSpecial(r)}
	if venue == "nxt" && r.Date < "20250304" {
		o.Reason = "nxt_not_launched"
		return o
	}
	switch r.Status {
	case "closed":
		if len(r.Sessions) != 0 {
			o.Reason = "closed_with_sessions"
			return o
		}
		if mcalHasRegularBreak(r.Notes, d.Projection.BreakPrefix) {
			o.Reason = "closed_with_regular_break"
			return o
		}
		o.Row.Status = "closed"
	case "open":
		windows, err := mcalNormalizeKR(d.Projection, venue, r.Sessions)
		if err != nil || len(windows) == 0 {
			o.Reason = "session_unusable"
			return o
		}
		if venue == "krx" {
			// 새 세대 번들은 정규장 2창으로 점심 휴장을 표현한다. 메모와 2창이
			// 동시에 오면 어느 쪽이 정본인지 알 수 없으므로 그 날만 미확인.
			if mcalHasRegularBreak(r.Notes, d.Projection.BreakPrefix) {
				if len(mcalRegularWindows(windows)) > 1 {
					o.Reason = "regular_break_with_split_sessions"
					return o
				}
			} else if len(mcalRegularWindows(windows)) > 1 {
				collapsed, value, err := mcalCollapseSplitRegular(windows)
				if err != nil {
					o.Reason = "session_split_unusable: " + err.Error()
					return o
				}
				windows, o.RegularBreak = collapsed, value
			}
			// 옛 세대 번들의 regular_break 메모(단일 정규장 창) 호환.
			for _, note := range r.Notes {
				value, ok := strings.CutPrefix(note, d.Projection.BreakPrefix)
				if !ok {
					continue
				}
				start, end, paired := strings.Cut(value, "/")
				_, e1 := boundaryClock(start)
				_, e2 := boundaryClock(end)
				valid := false
				for _, w := range windows {
					if w.WindowCode == "regular" && w.Start < start && start < end && end < w.End {
						valid = true
					}
				}
				if !paired || e1 != nil || e2 != nil || !valid || o.RegularBreak != "" {
					o.Reason = "invalid_regular_break"
					return o
				}
				o.RegularBreak = value
			}
		}
		o.Row.Status = "open"
		if o.RegularBreak != "" || !sameWindows(windows, d.required(venue, r.Date)) {
			o.Row.Status = "special_open"
			o.Row.Entry.BoundaryOverrides = &boundaryOverrides{Timezone: "Asia/Seoul", Windows: windows}
		}
	default:
		o.Reason = "external_unknown"
		if r.Reason != nil {
			o.Reason = "external_unknown: " + *r.Reason
		}
	}
	return o
}

type mcalUSView struct {
	status, start, end string
}

func mcalUSRow(contract mcalProjectionContract, r mcalRow) (mcalUSView, bool) {
	v := mcalUSView{status: r.Status}
	switch r.Status {
	case "closed":
		return v, len(r.Sessions) == 0 && !mcalHasRegularBreak(r.Notes, contract.BreakPrefix)
	case "open":
		var regular *mcalSession
		for _, s := range r.Sessions {
			if s.TZ != "America/New_York" {
				return v, false
			}
			if slices.Contains(contract.IgnoredSourceSessions[r.Venue], s.Code) {
				if !mcalValidSupplementalWindow(s) {
					return v, false
				}
				continue
			}
			if s.Code != "regular" || regular != nil {
				return v, false
			}
			regular = &s
		}
		if regular == nil {
			return v, false
		}
		v.start, v.end = regular.Start, regular.End
		start, e1 := boundaryClock(v.start)
		end, e2 := boundaryClock(v.end)
		return v, e1 == nil && e2 == nil && start < end
	}
	return v, false
}

// 미장(계획 §3·§7 결정 2): 두 거래소의 휴장 여부와 정규장 시각이 일치할 때만 확정.
// 한쪽이 미공표 held 이면 발행된 쪽을 사용(사용 거래소 기록).
// 불일치·그 밖의 held/stale/누락은 미확인.
func mcalConvertUS(contract mcalProjectionContract, index map[[2]string]mcalRow, scope map[string]mcalVenueYear, date string) (mcalOut, []mcalRow) {
	o := mcalOut{}
	venues := []string{}
	for _, venue := range []string{"nyse", "nasdaq"} {
		if scope[venue].usable {
			venues = append(venues, venue)
		} else if !scope[venue].unpublished {
			o.Reason = "us_scope_unavailable " + venue + ":" + scope[venue].reason
			return o, nil
		}
	}
	if len(venues) == 0 {
		o.Reason = "us_scope_unavailable"
		return o, nil
	}
	used := []mcalRow{}
	var view mcalUSView
	for i, venue := range venues {
		r, ok := index[[2]string{venue, date}]
		if !ok {
			o.Reason = "row_absent " + venue
			return o, used
		}
		used = append(used, r)
		v, valid := mcalUSRow(contract, r)
		if r.Status == "unknown" {
			o.Reason = "external_unknown " + venue
			return o, used
		}
		if !valid {
			o.Reason = "session_unusable " + venue
			return o, used
		}
		if i > 0 && v != view {
			o.Reason = "us_venue_mismatch"
			return o, used
		}
		view = v
		if o.Special == "" {
			o.Special = mcalSpecial(r)
		}
	}
	o.USVenues = venues
	switch {
	case view.status == "closed":
		o.Row.Status = "closed"
	case view.start == "09:30:00" && view.end == "16:00:00":
		o.Row.Status = "open"
	default:
		o.Row.Status = "early_close"
		windows := []boundaryWindow{}
		if view.start == "09:30:00" && view.end == contract.After.Start {
			windows = append(windows, boundaryWindow{WindowCode: "premarket", Start: "04:00:00", End: "09:30:00"})
		}
		windows = append(windows, boundaryWindow{WindowCode: "regular", Start: view.start, End: view.end})
		if view.end == contract.After.Start {
			windows = append(windows, boundaryWindow{WindowCode: "after", Start: contract.After.Start, End: contract.After.End})
		}
		o.Row.Entry.BoundaryOverrides = &boundaryOverrides{Timezone: "America/New_York", Windows: windows}
	}
	return o, used
}

// 좌표·상태·proof 를 채우고 내부 검증(validateWTSDay)을 통과하는지 확인한다.
func mcalFinish(c slotContract, o *mcalOut, market, venue, date string, b mcalBundle, rows []mcalRow) error {
	if o.Reason != "" {
		o.Row = wtsDay{Status: "unknown"}
	}
	e := &o.Row.Entry
	e.Market, e.Venue, e.Date, e.Source = market, venue, date, mcalSource
	refs, hashes := []string{}, []string{}
	grades := map[string]string{}
	year, _ := strconv.Atoi(date[:4])
	for _, r := range rows {
		refs = append(refs, "mcal:"+r.file+"#"+r.Venue+"/"+r.Date)
		hashes = append(hashes, r.hash)
		for _, scope := range b.Manifest.Scopes {
			if scope.Venue == r.Venue && scope.Year == year && scope.Basis != "" {
				grades[r.Venue] = scope.Basis
				break
			}
		}
	}
	material, _ := json.Marshal([]any{mcalConverterVersion, b.Pointer.GenerationID, b.Pointer.ManifestSHA256, b.Pointer.ReceivedAt, refs, hashes, o.Row.Status})
	proofID := calendarHash(material)
	if len(refs) == 0 {
		refs, hashes = []string{"mcal:manifest"}, []string{b.Pointer.ManifestSHA256}
	}
	fileHash := ""
	if len(rows) > 0 {
		fileHash = rows[0].fileHash
	}
	e.Proof = canonicalCalendarProof(marketCalendarProof{Import: &mcalEvidence{GenerationID: b.Pointer.GenerationID, ManifestSHA256: b.Pointer.ManifestSHA256, FileSHA256: fileHash, ConverterVersion: mcalConverterVersion, ReceivedAt: b.Pointer.ReceivedAt, SourceGrades: grades, RegularBreak: o.RegularBreak}, ProofID: proofID, Kind: mcalProofKind, SourceRefs: refs, SourceRowHashes: hashes})
	switch o.Row.Status {
	case "unknown":
		e.State, e.Basis, e.BoundaryOverrides = calendarUnverified, "unverified", nil
	case "closed":
		e.State, e.Basis = calendarConfirmedClosed, "confirmed"
	default:
		e.State, e.Basis = calendarConfirmedOpen, "confirmed"
	}
	if bo := e.BoundaryOverrides; bo != nil {
		bo.ContractSHA256 = c.hash
		bo.ProofID = boundaryProofID(market, venue, date, bo, e.Proof.SourceRefs, e.Proof.SourceRowHashes)
	}
	if err := validateWTSDay(c, o.Row); err != nil {
		return fmt.Errorf("mcal_convert %s/%s/%s: %w", market, venue, date, err)
	}
	return nil
}
