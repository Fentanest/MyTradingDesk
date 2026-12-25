package handlers

// CALIMP-P1 그림자 비교(읽기 전용): 외부 달력 변환 결과를 현재 운영 달력
// (shared/wts-calendar.json 을 운영 reader 가 읽은 엔트리)과 날짜×시장×거래소별로
// 비교한다. 운영 파일·import 묶음은 읽기만 하고, 보고는 지정한 폴더에만 쓴다.
import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/atomicfile"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

// 소비자 관점의 효과: open(계약 기본 세션 = Windows nil, 또는 명시 세션)/closed/unverified.
// UnknownSessions 는 날짜가 open 이어도 세션 투영이 Unknown 을 돌려주는 세션 코드다.
type mcalView struct {
	Class           string           `json:"class"`
	Windows         []boundaryWindow `json:"windows,omitempty"`
	Suppressed      []string         `json:"suppressed_windows,omitempty"`
	UnknownSessions []string         `json:"unknown_sessions,omitempty"`
	Reason          string           `json:"reason,omitempty"`
	State           string           `json:"state,omitempty"`
	Source          string           `json:"source,omitempty"`
	Special         string           `json:"external_special,omitempty"`
	USVenues        []string         `json:"us_venues,omitempty"`
}

type mcalShadowDiff struct {
	Date        string   `json:"date"`
	Market      string   `json:"market"`
	Venue       string   `json:"venue"`
	Kinds       []string `json:"kinds"`
	Group       string   `json:"group"`
	Past        bool     `json:"past"`
	Consumers   []string `json:"consumers"`
	OHLCVValues bool     `json:"stored_ohlcv_values_changed"`
	Operational mcalView `json:"operational"`
	Imported    mcalView `json:"imported"`
}

type mcalShadowGroup struct {
	Group  string   `json:"group"`
	Count  int      `json:"count"`
	Years  []string `json:"years"`
	Sample []string `json:"sample_dates"`
}

type mcalShadowReport struct {
	GeneratedAt      string                    `json:"generated_at"`
	ConverterVersion string                    `json:"converter_version"`
	Cutover          string                    `json:"cutover"`
	Operational      map[string]any            `json:"operational"`
	Bundle           mcalPointer               `json:"bundle"`
	Freshness        mcalFreshness             `json:"freshness"`
	Counts           map[string]map[string]int `json:"counts"`
	Groups           []mcalShadowGroup         `json:"groups"`
	// 변환 행을 현재 reader 의 행 단위 투영에 넣었을 때 P2 의미와 달라지는 묶음.
	CurrentReaderGaps []mcalShadowGroup `json:"current_reader_gaps"`
	Diffs             []mcalShadowDiff  `json:"diffs"`
}

// 미장 명시 세션 행에서 창·억제 목록에 없는 세션 코드(투영의 daytime 분할 포함).
func mcalUSUnknown(b *boundaryOverrides) []string {
	known := map[string]bool{}
	for _, w := range b.Windows {
		known[w.WindowCode] = true
	}
	for _, c := range b.SuppressedWindows {
		known[c] = true
	}
	out := []string{}
	for _, c := range []string{"daytime_current", "premarket", "regular", "after", "daytime_previous"} {
		if !known[c] {
			out = append(out, c)
		}
	}
	return out
}

// 현재 reader 의 판정 순서(ProjectMarketSession)를 시각 무관하게 따라간다. 미장 명시
// 세션의 미확인 분기는 source 가 wts:official-calendar 일 때만 걸린다
// (calendar_projection.go 의 boundary_history_unverified 분기).
func mcalOperationalView(e marketCalendarLedgerEntry, ok bool) mcalView {
	v := mcalView{Class: "unverified", State: e.State, Source: e.Source}
	open := e.State == calendarConfirmedOpen || e.State == calendarRuleOpen
	closed := e.State == calendarConfirmedClosed || e.State == calendarRuleClosed
	switch {
	case !ok:
		v.Reason = "absent"
	case !open && !closed:
		v.Reason = "calendar_unverified"
	case officialTagged(e) && !officialAdmitted(e):
		v.Reason = "official_schedule_unverified"
	case officialTagged(e) && open && !wtsOfficialOrdinary(e) && e.BoundaryOverrides == nil:
		v.Reason = "official_schedule_unverified"
	case open && e.Basis == "confirmed" && e.BoundaryOverrides == nil && !(e.Market == "kr" && e.Venue == "nxt") && !wtsOrdinaryKR(e):
		v.Reason = "boundary_history_unverified"
	case closed:
		v.Class = "closed"
	default:
		v.Class = "open"
		if b := e.BoundaryOverrides; b != nil {
			v.Windows, v.Suppressed = b.Windows, b.SuppressedWindows
			if e.Market == "us" && e.Source == "wts:official-calendar" {
				v.UnknownSessions = mcalUSUnknown(b)
			}
		}
	}
	return v
}

// P2 에서 구현할 의미: 미장 조기폐장은 명시 세션 밖(daytime 등)을 미확인으로 둔다.
func mcalImportedView(o mcalOut) mcalView {
	e := o.Row.Entry
	v := mcalView{Class: "unverified", State: e.State, Source: e.Source, Reason: o.Reason, Special: o.Special, USVenues: o.USVenues}
	switch o.Row.Status {
	case "closed":
		v.Class = "closed"
	case "open", "special_open", "early_close":
		v.Class = "open"
		if e.BoundaryOverrides != nil {
			v.Windows = e.BoundaryOverrides.Windows
			if e.Market == "us" {
				v.UnknownSessions = mcalUSUnknown(e.BoundaryOverrides)
			}
		}
	}
	return v
}

func mcalWindowText(v mcalView) string {
	if v.Class != "open" {
		return v.Class
	}
	if v.Windows == nil {
		return "open(계약 기본)"
	}
	parts := []string{}
	for _, w := range v.Windows {
		parts = append(parts, fmt.Sprintf("%s %s-%s", w.WindowCode, w.Start[:5], w.End[:5]))
	}
	if len(v.Suppressed) > 0 {
		parts = append(parts, "suppressed "+strings.Join(v.Suppressed, ","))
	}
	if len(v.UnknownSessions) > 0 {
		parts = append(parts, "unknown "+strings.Join(v.UnknownSessions, ","))
	}
	return "open[" + strings.Join(parts, ", ") + "]"
}

func mcalCompare(op, im mcalView) []string {
	kinds := []string{}
	if op.Class != im.Class {
		kinds = append(kinds, "status")
	}
	special := func(v mcalView) bool { return v.Class == "open" && v.Windows != nil }
	if op.Class == "open" && im.Class == "open" && (!sameWindows(op.Windows, im.Windows) || strings.Join(op.Suppressed, ",") != strings.Join(im.Suppressed, ",")) {
		kinds = append(kinds, "boundary")
	}
	if special(op) != special(im) {
		kinds = append(kinds, "special")
	}
	if op.Class == "open" && im.Class == "open" && strings.Join(op.UnknownSessions, ",") != strings.Join(im.UnknownSessions, ",") {
		kinds = append(kinds, "session_unknown")
	}
	return kinds
}

// 영향 소비자(가능한 범위). WTS 봉 캐시는 브로커 원본의 일회용 사본이므로 달력
// 차이는 저장 OHLCV 값이 아니라 수용·완전성·주문 판정을 바꾼다.
func mcalConsumers(market string, past bool) []string {
	if past {
		return []string{"candle_expectations(분봉 슬롯·D/W/M/Y 완전성)", "history_cache(캐시 수용·연속성)", "watch_bot(준비 이력)"}
	}
	out := []string{"order_authority(주문 권한)", "session_projection(세션 투영·/api/market-calendar·feed)", "candle_expectations(분봉 기대치)", "watch_bot(평가 세션)"}
	if market == "us" {
		out = append(out, "us_session_authority(미장 세션 권위)")
	}
	return out
}

func mcalShadowCompare(op wtsCalendarSnapshot, conv map[[3]string]mcalOut, now time.Time) ([]mcalShadowDiff, map[string]map[string]int, []mcalShadowDiff) {
	todayKR := now.In(kstZone).Format("20060102")
	todayUS := strings.ReplaceAll(ussession.TradingDateAt(now), "-", "")
	counts := map[string]map[string]int{}
	diffs, gaps := []mcalShadowDiff{}, []mcalShadowDiff{}
	keys := [][3]string{}
	for k := range conv {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i][2]+keys[i][0]+keys[i][1] < keys[j][2]+keys[j][0]+keys[j][1] })
	for _, k := range keys {
		year := k[2][:4]
		if counts[year] == nil {
			counts[year] = map[string]int{}
		}
		e, ok := op[k]
		opView, imView := mcalOperationalView(e, ok), mcalImportedView(conv[k])
		counts[year]["compared"]++
		if cur := mcalOperationalView(conv[k].Row.Entry, true); len(mcalCompare(cur, imView)) > 0 {
			counts[year]["current_reader_gap"]++
			gaps = append(gaps, mcalShadowDiff{Date: k[2], Market: k[0], Venue: k[1], Group: fmt.Sprintf("%s/%s: 현재 reader %s(%s) / P2 의미 %s", k[0], k[1], mcalWindowText(cur), cur.Reason, mcalWindowText(imView))})
		}
		kinds := mcalCompare(opView, imView)
		if len(kinds) == 0 {
			counts[year]["equal"]++
			if ok && e.State != conv[k].Row.Entry.State {
				counts[year]["state_label_only"]++ // 예: rule_projected_open ↔ confirmed_open
			}
			continue
		}
		counts[year]["diff"]++
		today := todayKR
		if k[0] == "us" {
			today = todayUS
		}
		past := k[2] < today
		group := fmt.Sprintf("%s/%s %s: 운영 %s(%s) → 외부 %s(%s)", k[0], k[1], strings.Join(kinds, "+"), mcalWindowText(opView), opView.Reason, mcalWindowText(imView), imView.Reason)
		diffs = append(diffs, mcalShadowDiff{Date: k[2], Market: k[0], Venue: k[1], Kinds: kinds, Group: group, Past: past, Consumers: mcalConsumers(k[0], past), Operational: opView, Imported: imView})
	}
	return diffs, counts, gaps
}

func mcalGroups(diffs []mcalShadowDiff) []mcalShadowGroup {
	index := map[string]*mcalShadowGroup{}
	order := []string{}
	for _, d := range diffs {
		g := index[d.Group]
		if g == nil {
			g = &mcalShadowGroup{Group: d.Group}
			index[d.Group] = g
			order = append(order, d.Group)
		}
		g.Count++
		year := d.Date[:4]
		if len(g.Years) == 0 || g.Years[len(g.Years)-1] != year {
			g.Years = append(g.Years, year)
		}
		if len(g.Sample) < 5 {
			g.Sample = append(g.Sample, d.Date)
		}
	}
	out := []mcalShadowGroup{}
	for _, k := range order {
		out = append(out, *index[k])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out
}

// MarketCalendarShadow: 그림자 비교 1회. fetch 가 true 면 지정한 그림자 폴더
// importDir 로 먼저 받는다(기본값 없음 — 운영 데이터 폴더에 쓰지 않도록). 결과는
// outDir 의 calendar-shadow-report.json·calendar-shadow-summary.txt 로 쓴다.
func MarketCalendarShadow(dataRoot, importDir, outDir string, fetch bool, now time.Time) error {
	if importDir == "" {
		return fmt.Errorf("import dir required")
	}
	if fetch {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := newMcalImporter(importDir).run(ctx, now); err != nil {
			return err
		}
	}
	report, err := mcalShadowBuild(dataRoot, importDir, now)
	if err != nil {
		return err
	}
	return mcalWriteReport(outDir, report)
}

func mcalShadowBuild(dataRoot, importDir string, now time.Time) (mcalShadowReport, error) {
	r := mcalShadowReport{GeneratedAt: now.UTC().Format(time.RFC3339), ConverterVersion: mcalConverterVersion, Cutover: mcalCutover}
	c, err := loadSlotContract()
	if err != nil {
		return r, err
	}
	decl, err := loadMcalDeclaration(c)
	if err != nil {
		return r, err
	}
	reader := NewWTSCalendar(dataRoot)
	snapshot, err := reader.sessionSnapshot()
	if err != nil {
		return r, fmt.Errorf("operational calendar: %w", err)
	}
	op := snapshot.(wtsCalendarSnapshot)
	var meta wtsCalendarDocument
	if raw, err := os.ReadFile(reader.path()); err == nil {
		_ = json.Unmarshal(raw, &meta)
		r.Operational = map[string]any{"path": reader.path(), "sha256": calendarHash(raw), "generated_at": meta.GeneratedAt, "official_generation": meta.OfficialGeneration, "entries": len(op)}
	}
	b, err := loadMcalBundle(importDir)
	if err != nil {
		return r, fmt.Errorf("import bundle: %w", err)
	}
	r.Bundle = b.Pointer
	r.Freshness = newMcalImporter(importDir).readFreshness()
	conv, err := mcalConvert(c, decl, b, r.Freshness, now)
	if err != nil {
		return r, err
	}
	var gaps []mcalShadowDiff
	r.Diffs, r.Counts, gaps = mcalShadowCompare(op, conv, now)
	r.Groups = mcalGroups(r.Diffs)
	r.CurrentReaderGaps = mcalGroups(gaps)
	return r, nil
}

func mcalWriteReport(outDir string, r mcalShadowReport) error {
	if err := os.MkdirAll(outDir, 0o750); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicfile.WriteFile(filepath.Join(outDir, "calendar-shadow-report.json"), append(raw, '\n'), atomicfile.Options{Mode: 0o640}); err != nil {
		return err
	}
	var s strings.Builder
	fmt.Fprintf(&s, "외부 달력 그림자 비교 (%s, 변환기 %s, 기준일 %s 이후)\n", r.GeneratedAt, r.ConverterVersion, r.Cutover)
	fmt.Fprintf(&s, "운영 달력: %v sha256=%v generated_at=%v\n", r.Operational["path"], r.Operational["sha256"], r.Operational["generated_at"])
	fmt.Fprintf(&s, "외부 묶음: %s manifest=%s 받은 시각=%s\n", r.Bundle.GenerationID, r.Bundle.ManifestSHA256, r.Bundle.ReceivedAt)
	fmt.Fprintf(&s, "우리 쪽 마지막 성공 다운로드: %s\n범위별 마지막 valid 확인:\n", r.Freshness.LastSuccessDownloadAt)
	scopes := []string{}
	for k := range r.Freshness.Scopes {
		scopes = append(scopes, k)
	}
	sort.Strings(scopes)
	for _, k := range scopes {
		v := r.Freshness.Scopes[k]
		fmt.Fprintf(&s, "  %-12s validity=%-6s included=%-5v unpublished=%-5v last_valid=%s\n", k, v.Validity, v.Included, v.Unpublished, v.LastValidCheckedAt)
	}
	years := []string{}
	for y := range r.Counts {
		years = append(years, y)
	}
	sort.Strings(years)
	for _, y := range years {
		c := r.Counts[y]
		fmt.Fprintf(&s, "%s: 비교 %d · 일치 %d(상태 표기만 다름 %d) · 차이 %d · 현재 reader 와 P2 의미 차이 %d\n", y, c["compared"], c["equal"], c["state_label_only"], c["diff"], c["current_reader_gap"])
	}
	s.WriteString("\n비교 기준: 운영 = 현재 reader 판정(세션별 미확인 포함), 외부 = P2 에서 구현할 의미.\n")
	s.WriteString("\n차이 묶음(같은 원인 기준):\n")
	for _, g := range r.Groups {
		fmt.Fprintf(&s, "- [%d건, %s] %s\n    예: %s\n", g.Count, strings.Join(g.Years, ","), g.Group, strings.Join(g.Sample, ", "))
	}
	s.WriteString("\n현재 reader 와 P2 의미 차이(변환 행을 지금 reader 에 그대로 넣었을 때, 행 단위 투영 기준):\n")
	s.WriteString("  ※ 현재 sessionSnapshot 은 schema 2 에서 공식·역사 근거가 없는 국장 행이 있으면 파일 전체를 거부한다(official KR evidence required). 아래는 그 거부를 뺀 행 단위 차이다.\n")
	for _, g := range r.CurrentReaderGaps {
		fmt.Fprintf(&s, "- [%d건, %s] %s\n    예: %s\n", g.Count, strings.Join(g.Years, ","), g.Group, strings.Join(g.Sample, ", "))
	}
	return atomicfile.WriteFile(filepath.Join(outDir, "calendar-shadow-summary.txt"), []byte(s.String()), atomicfile.Options{Mode: 0o640})
}
