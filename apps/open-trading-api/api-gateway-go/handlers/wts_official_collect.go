package handlers

// W1: C1's collector algorithm, hosted by the existing WTS publisher. Transport
// sessions never enter the archive; immutable public bytes precede publication.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type wtsOfficialFetch func(context.Context, string, map[string]string) ([]byte, error)

func wtsOfficialRevision() string {
	if s := os.Getenv("IMAGE_REVISION"); s != "" {
		return s
	}
	return "source-checkout"
}
func wtsPublicBytes(raw []byte) ([]byte, error) {
	prefix := strings.TrimLeft(string(raw), " \t\n\r\v\f")
	if !strings.HasPrefix(prefix, "<") && !strings.HasPrefix(prefix, "\ufeff<") {
		return raw, nil
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("public UTF8")
	}
	s := strings.TrimPrefix(string(raw), "\ufeff")
	for _, p := range []string{`(?is)<script\b[^>]*>.*?</script>`, `(?i)<(?:input|meta)\b[^>]*(?:csrf|token)[^>]*>`, `;jsessionid=[A-Za-z0-9.]+`} {
		s = regexp.MustCompile(p).ReplaceAllString(s, "")
	}
	return []byte(s), nil
}
func wtsOfficialSave(root string, raw []byte) (string, error) {
	h := calendarHash(raw)
	p := filepath.Join(root, "shared/wts-official/calendar-raw", h+".json")
	if old, e := os.ReadFile(p); e == nil {
		if calendarHash(old) != h {
			return "", fmt.Errorf("raw integrity")
		}
		return h, nil
	}
	return h, writeCalendarBytesAtomicMode(p, raw, 0644)
}
func wtsSourceRecord(root string, s officialObject, raw []byte, at string) (officialObject, error) {
	raw, e := wtsPublicBytes(raw)
	if e != nil {
		return nil, e
	}
	h, e := wtsOfficialSave(root, raw)
	if e != nil {
		return nil, e
	}
	sem, e := officialSemantic(raw, osText(s["parser"]))
	if e != nil {
		return nil, e
	}
	r := officialObject{}
	for _, k := range []string{"id", "url", "request", "scope", "parser"} {
		r[k] = s[k]
	}
	r["raw_sha256"], r["request_sha256"], r["semantic_sha256"], r["collected_at"], r["verified_at"] = h, oh(s["request"]), calendarHash(sem), at, at
	return r, nil
}
func wtsOfficialBuild(catalog, sources, failures officialObject, at string) (officialObject, error) {
	holidays := map[string][]string{} // Annual raw is re-extracted by the caller and native validator.
	_ = holidays
	d := officialObject{"schema_version": 1, "timezone": "Asia/Seoul", "producer_revision": wtsOfficialRevision(), "catalog_sha256": oh(catalog), "catalog": catalog, "generated_at": at, "sources": sources, "failures": failures, "review_pending": catalog["review_pending"]}
	for k, f := range map[string]string{"contract_sha256": "candle-slot-contract.json", "schedule_contract_sha256": "domestic-session-contract.json", "schema_sha256": "official-calendar-v1.schema.json"} {
		b, e := os.ReadFile(filepath.Join(slotContractDir(), f))
		if e != nil {
			return nil, e
		}
		d[k] = calendarHash(b)
	}
	return d, nil
}
func wtsOfficialAssemble(root string, catalog, sources, failures officialObject, at string) (officialObject, error) {
	catalog, sources, failures = oc(catalog), oc(sources), oc(failures)
	d, e := wtsOfficialBuild(catalog, sources, failures, at)
	if e != nil {
		return nil, e
	}
	holidays := map[string][]string{}
	for id, s := range sources {
		if strings.HasPrefix(id, "krx-annual-") && oo(failures[id])["reason"] != "raw_integrity" {
			b, e := os.ReadFile(filepath.Join(root, "shared/wts-official/calendar-raw", osText(oo(s)["raw_sha256"])+".json"))
			if e != nil {
				return nil, e
			}
			y := strings.TrimPrefix(id, "krx-annual-")
			holidays[y], e = officialKRX(b, y)
			if e != nil {
				return nil, e
			}
		}
	}
	entries := []any{}
	for _, v := range []string{"krx", "nxt"} {
		ys := []string{}
		for y := range oo(oo(oo(catalog["venues"])[v])["annual"]) {
			ys = append(ys, y)
		}
		sort.Strings(ys)
		for _, y := range ys {
			for _, day := range officialDays(y+"0101", y+"1231") {
				entries = append(entries, officialEntry(day, v, catalog, sources, failures, holidays))
			}
		}
	}
	d["entries"], d["coverage"] = entries, officialCoverage(entries)
	d["generation_sha256"] = oh(d)
	return d, nil
}
func wtsOfficialWrite(root string, d officialObject) error {
	raw := oj(d)
	read := func(p string) ([]byte, error) {
		if p == filepath.Join(root, "shared/wts-official/official-calendar.json") {
			return raw, nil
		}
		return os.ReadFile(p)
	}
	if _, e := readOfficialCalendar(root, slotContractDir(), read); e != nil {
		return e
	}
	h := osText(d["generation_sha256"])
	if e := writeCalendarBytesAtomicMode(filepath.Join(root, "shared/wts-official/generations", h+".json"), raw, 0644); e != nil {
		return e
	}
	return writeCalendarBytesAtomicMode(filepath.Join(root, "shared/wts-official/official-calendar.json"), raw, 0644)
}
func wtsOfficialBootstrap(root string) (officialObject, error) {
	// Only the public official archive is traversable by the read-only feed UID.
	// Repair directories created by the private atomic writer on older runs too.
	for _, dir := range []string{"wts-official", "wts-official/calendar-raw", "wts-official/generations"} {
		p := filepath.Join(root, "shared", dir)
		if e := os.MkdirAll(p, 0755); e != nil {
			return nil, e
		}
		if e := os.Chmod(p, 0755); e != nil {
			return nil, e
		}
	}
	p := filepath.Join(root, "shared/wts-official/official-calendar.json")
	if _, e := os.Stat(p); e == nil {
		key := officialReplayKey("bootstrap", root, slotContractDir(), "")
		c := officialReplayCached(key)
		if c == nil {
			c, e = readOfficialCalendar(root, slotContractDir(), os.ReadFile)
			if e != nil {
				return nil, e
			}
			officialReplayStore(key, c)
		}
		// A newly installed producer replays the same approved raw/catalog before
		// issuing its own generation. Collection timestamps are not advanced.
		if len(c.localFailures) > 0 || c.doc["producer_revision"] != wtsOfficialRevision() {
			f := oc(c.doc["failures"])
			for k, v := range c.localFailures {
				f[k] = v
			}
			d, e := wtsOfficialAssemble(root, oo(c.doc["catalog"]), oo(c.doc["sources"]), f, time.Now().UTC().Format(time.RFC3339Nano))
			if e != nil {
				return nil, e
			}
			return d, wtsOfficialWrite(root, d)
		}
		return c.doc, nil
	}
	pack := filepath.Join(slotContractDir(), "fixtures/official-calendar")
	read := func(name string) (officialObject, error) {
		b, e := os.ReadFile(filepath.Join(pack, name))
		if e != nil {
			return nil, e
		}
		var d officialObject
		e = json.Unmarshal(b, &d)
		return d, e
	}
	cat, e := read("catalog.json")
	if e != nil {
		return nil, e
	}
	m, e := read("source-manifest.json")
	if e != nil {
		return nil, e
	}
	sources := officialObject{}
	at := osText(cat["reviewed_at"])
	for _, v := range oa(m["assets"]) {
		s := oo(v)
		b, e := os.ReadFile(filepath.Join(pack, osText(s["path"])))
		if e != nil {
			return nil, e
		}
		if calendarHash(b) != s["sha256"] {
			return nil, fmt.Errorf("packaged raw hash")
		}
		r, e := wtsSourceRecord(root, s, b, osText(s["collected_at"]))
		if e != nil {
			return nil, e
		}
		r["verified_at"] = s["verified_at"]
		sources[osText(s["id"])] = r
		if osText(s["verified_at"]) > at {
			at = osText(s["verified_at"])
		}
	}
	d, e := wtsOfficialAssemble(root, cat, sources, officialObject{}, at)
	if e != nil {
		return nil, e
	}
	return d, wtsOfficialWrite(root, d)
}
func wtsNoticeScopes(text, start, end string) []any {
	text = regexp.MustCompile(`\(20\d{2}\.\d{2}\.\d{2}\)\(\d{2}:\d{2}\)$`).ReplaceAllString(text, "")
	if len(om(text, `휴장|매매거래시간|거래\s*시간|시장\s*운영|업무규정|업무규정시행세칙`)) == 0 {
		return []any{}
	}
	axis := "schedule"
	if len(om(text, `휴장|시장\s*운영|업무규정`)) > 0 {
		axis = "date"
	}
	days := []string{}
	for _, m := range om(text, `(20\d{2})[.년/-]\s*(\d{1,2})[.월/-]\s*(\d{1,2})(?:일|\b)`) {
		month, _ := strconv.Atoi(m[2])
		day, _ := strconv.Atoi(m[3])
		d := fmt.Sprintf("%s%02d%02d", m[1], month, day)
		if _, e := officialDate(d); e != nil {
			days = nil
			break
		}
		days = append(days, d)
	}
	sort.Strings(days)
	if len(days) > 0 && len(om(text, `부터|까지|시행|개정|[~∼]`)) == 0 {
		out := []any{}
		for _, d := range days {
			out = append(out, officialObject{"start": d, "end": d, "axis": axis, "reason": "related_notice_date_pending"})
		}
		return out
	}
	if len(days) > 0 {
		start = days[0]
	} else {
		ys := om(text, `(20\d{2})년`)
		if len(ys) > 0 {
			years := []string{}
			for _, y := range ys {
				years = append(years, y[1])
			}
			sort.Strings(years)
			start, end = years[0]+"0101", years[len(years)-1]+"1231"
		}
	}
	return []any{officialObject{"start": start, "end": end, "axis": axis, "reason": "related_change_effective_range_unresolved"}}
}
func wtsCollectNotices(ctx context.Context, fetch wtsOfficialFetch, root string, result map[string][]byte) error {
	get := func(url string) ([]byte, error) {
		b, e := fetch(ctx, url, nil)
		if e != nil {
			return nil, e
		}
		b, e = wtsPublicBytes(b)
		if e != nil {
			return nil, e
		}
		_, e = wtsOfficialSave(root, b)
		return b, e
	}
	seen := map[string]bool{}
	ids := []string{}
	total := -1
	complete := false
	for p := 1; p <= 100; p++ {
		b, e := get("https://www.nextrade.co.kr/menu/notice/menuList.do?pageIndex=" + strconv.Itoa(p))
		if e != nil {
			return e
		}
		sem, e := officialSemantic(b, "nxt_list")
		if e != nil {
			return e
		}
		var page officialObject
		_ = json.Unmarshal(sem, &page)
		n := int(page["total"].(float64))
		if total >= 0 && total != n {
			return fmt.Errorf("notice pagination changed")
		}
		total = n
		for _, id := range oa(page["ids"]) {
			s := osText(id)
			if seen[s] {
				return fmt.Errorf("notice duplicate")
			}
			seen[s] = true
			ids = append(ids, s)
		}
		result["nxt-list-"+strconv.Itoa(p)] = b
		if len(ids) == total {
			complete = true
			break
		}
		if len(ids) > total {
			return fmt.Errorf("notice total")
		}
	}
	if !complete {
		return fmt.Errorf("notice cap")
	}
	b, e := get("https://www.nextrade.co.kr/menu/notice/menuList.do?pageIndex=1")
	if e != nil {
		return e
	}
	a, e := officialSemantic(b, "nxt_list")
	if e != nil {
		return e
	}
	old, _ := officialSemantic(result["nxt-list-1"], "nxt_list")
	var x, y officialObject
	_ = json.Unmarshal(a, &x)
	_ = json.Unmarshal(old, &y)
	if !oe(x["ids"], y["ids"]) || !oe(x["total"], y["total"]) {
		return fmt.Errorf("notice first page changed")
	}
	for _, id := range ids {
		b, e := get("https://www.nextrade.co.kr/menu/notice/view.do?scBbsKndCode=notice&scNttCl=general&scNttNo=" + id)
		if e != nil {
			return e
		}
		result["nxt-notice-"+id] = b
		sem, e := officialSemantic(b, "nxt_notice")
		if e != nil {
			return e
		}
		var body officialObject
		_ = json.Unmarshal(sem, &body)
		for _, v := range oa(body["attachments"]) {
			a := oa(v)
			b, e := get("https://www.nextrade.co.kr/comm/file/download.do?fileNo=" + osText(a[0]) + "&fileSn=" + osText(a[1]))
			if e != nil {
				return e
			}
			result["nxt-file-"+osText(a[0])+"-"+osText(a[1])] = b
		}
	}
	return nil
}
func wtsOfficialRefresh(ctx context.Context, root string, fetch wtsOfficialFetch, now time.Time) (officialObject, error) {
	prior, e := wtsOfficialBootstrap(root)
	if e != nil {
		return nil, e
	}
	catalog, sources, failures := oc(prior["catalog"]), oc(prior["sources"]), oc(prior["failures"])
	attempts := officialObject{}
	at := now.UTC().Format(time.RFC3339Nano)
	b, e := os.ReadFile(filepath.Join(slotContractDir(), "fixtures/official-calendar/source-manifest.json"))
	if e != nil {
		return nil, e
	}
	var manifest officialObject
	if e = json.Unmarshal(b, &manifest); e != nil {
		return nil, e
	}
	specs := officialObject{}
	for _, v := range oa(manifest["assets"]) {
		s := oo(v)
		specs[osText(s["id"])] = s
	}
	accept := func(id string, raw []byte) error {
		s := oo(specs[id])
		r, e := wtsSourceRecord(root, s, raw, at)
		if e != nil {
			return e
		}
		if !strings.HasPrefix(id, "krx-annual-") && !strings.HasPrefix(id, "kasi-annual-") && !strings.HasPrefix(id, "kasi-publication-") && r["semantic_sha256"] != s["semantic_sha256"] {
			return fmt.Errorf("reviewed source semantics changed")
		}
		sources[id] = r
		delete(failures, id)
		attempts[id] = officialObject{"last_attempt": at, "last_success": at, "state": "verified", "venue": oo(s["scope"])["venue"]}
		return nil
	}
	fail := func(id string, err error, venue, start, end string, scopes []any, raw []byte) {
		kind := "semantic"
		var te *wtsOfficialTransportError
		if errors.As(err, &te) && (te.Kind == "timeout" || te.Kind == "transport" || te.Kind == "body_read" || te.Kind == "canceled" || te.StatusCode >= 500 || te.StatusCode == 429) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			kind = "transient"
		}
		attempts[id] = officialObject{"last_attempt": at, "last_success": oo(sources[id])["verified_at"], "state": kind, "error": fmt.Sprintf("%T", err), "venue": venue}
		if kind == "transient" {
			return
		}
		if scopes == nil {
			scopes = officialScopes(catalog, id)
			if strings.HasPrefix(id, "krx-annual-") || strings.HasPrefix(id, "nxt-annual-") {
				scopes = []any{officialObject{"start": start, "end": end, "axis": "date"}}
			}
		}
		if len(scopes) == 0 && oo(failures[id])["kind"] == "semantic" {
			scopes = oa(oo(failures[id])["scopes"])
		}
		if oo(failures[id])["reason"] == "raw_integrity" {
			return
		}
		if len(scopes) == 0 {
			kind = "monitor"
		}
		f := officialObject{"kind": kind, "venue": venue, "start": start, "end": end, "scopes": scopes, "reason": "source_review_pending", "axis": "date"}
		if raw != nil {
			if clean, e := wtsPublicBytes(raw); e == nil {
				if h, e := wtsOfficialSave(root, clean); e == nil {
					f["candidate_raw_sha256"] = h
				}
			}
		}
		failures[id] = f
	}
	years := func(venue string) []string {
		set := map[string]bool{strconv.Itoa(now.In(kstZone).Year()): true, strconv.Itoa(now.In(kstZone).Year() + 1): true}
		for y := range oo(oo(oo(catalog["venues"])[venue])["annual"]) {
			set[y] = true
		}
		out := []string{}
		for y := range set {
			out = append(out, y)
		}
		sort.Strings(out)
		return out
	}
	for _, y := range years("krx") {
		id := "krx-annual-" + y
		url := "https://open.krx.co.kr/contents/OPN/99/OPN99000001.jspx"
		form := map[string]string{"search_bas_yy": y, "gridTp": "KRX", "pagePath": "/contents/MKD/01/0110/01100305/MKD01100305.jsp"}
		specs[id] = officialObject{"id": id, "url": url, "request": officialObject{"method": "POST", "url": url, "body": form}, "scope": officialObject{"venue": "krx", "start": y + "0101", "end": y + "1231"}, "parser": "bytes"}
		err := func() error {
			token, e := fetch(ctx, "https://open.krx.co.kr/contents/COM/GenerateOTP.jspx", map[string]string{"name": "form", "bld": "MKD/01/0110/01100305/mkd01100305_01"})
			if e != nil {
				return e
			}
			t := strings.TrimSpace(string(token))
			if len(om(t, `^[A-Za-z0-9+/=]{128,512}$`)) != 1 {
				return fmt.Errorf("public OTP")
			}
			wire := map[string]string{}
			for k, v := range form {
				wire[k] = v
			}
			wire["code"] = t
			raw, e := fetch(ctx, url, wire)
			if e != nil {
				return e
			}
			if _, e = officialKRX(raw, y); e != nil {
				return e
			}
			if e = accept(id, raw); e != nil {
				return e
			}
			oo(oo(oo(catalog["venues"])["krx"])["annual"])[y] = officialObject{"sources": []string{id}}
			return nil
		}()
		if err != nil {
			fail(id, err, "krx", y+"0101", y+"1231", nil, nil)
		}
	}
	for _, y := range years("nxt") {
		err := func() error {
			ids := []string{}
			raws := [][]byte{}
			var annual officialObject
			for _, pub := range []bool{false, true} {
				prefix, page, parser := "kasi-annual-", "calendarData", "kasi_annual:"
				if pub {
					prefix, page, parser = "kasi-publication-", "almanac", "kasi_publication:"
				}
				id := prefix + y
				url := "https://astro.kasi.re.kr/kor/life/post/" + page + "?search_year=" + y
				specs[id] = officialObject{"id": id, "url": url, "request": officialObject{"method": "GET", "url": url, "body": officialObject{}}, "scope": officialObject{"venue": "nxt", "start": y + "0101", "end": y + "1231"}, "parser": parser + y}
				raw, e := fetch(ctx, url, nil)
				if e != nil {
					return e
				}
				raw, e = wtsPublicBytes(raw)
				if e != nil {
					return e
				}
				parsed, e := officialKASI(raw, y, pub)
				if e != nil {
					return e
				}
				if !pub {
					annual = parsed
				}
				ids = append(ids, id)
				raws = append(raws, raw)
			}
			for i, id := range ids {
				if e := accept(id, raws[i]); e != nil {
					return e
				}
			}
			if y < "2026" {
				ids = append(ids, "law2023-body.html")
			} else if y == "2026" {
				ids = append(ids, "law2023-body.html", "law-body.html")
			} else {
				ids = append(ids, "law-body.html")
			}
			oo(oo(oo(catalog["venues"])["nxt"])["annual"])[y] = officialObject{"sources": ids, "holidays": annual["holidays"]}
			delete(failures, "nxt-annual-"+y)
			return nil
		}()
		if err != nil {
			fail("nxt-annual-"+y, err, "nxt", y+"0101", y+"1231", nil, nil)
		}
	}
	catalog = oc(catalog)
	start := now.In(kstZone).Format("20060102")
	ys := years("nxt")
	end := ys[len(ys)-1] + "1231"
	notices := map[string][]byte{}
	if e := wtsCollectNotices(ctx, fetch, root, notices); e != nil {
		fail("nxt-notices", e, "nxt", start, end, []any{}, nil)
	} else {
		for id := range specs {
			if strings.HasPrefix(id, "nxt-list-") || strings.HasPrefix(id, "nxt-notice-") || strings.HasPrefix(id, "nxt-file-") {
				if _, ok := notices[id]; !ok {
					fail(id, fmt.Errorf("listed source missing"), "nxt", start, end, nil, nil)
				}
			}
		}
		delete(failures, "nxt-notices")
	}
	for id, raw := range notices {
		scopes := officialScopes(catalog, id)
		var err error
		if len(scopes) == 0 && strings.HasPrefix(id, "nxt-notice-") {
			if sem, e := officialSemantic(raw, "nxt_notice"); e == nil {
				var body officialObject
				_ = json.Unmarshal(sem, &body)
				scopes = wtsNoticeScopes(osText(body["title"])+" "+osText(body["text"]), start, end)
			}
		}
		if specs[id] == nil {
			err = fmt.Errorf("new notice")
		} else {
			err = accept(id, raw)
		}
		if err != nil {
			fail(id, err, "nxt", start, end, scopes, raw)
		}
	}
	for _, v := range oa(catalog["refresh_sources"]) {
		id := osText(v)
		s := oo(specs[id])
		var form map[string]string
		if oo(s["request"])["method"] == "POST" {
			form = map[string]string{}
			for k, v := range oo(oo(s["request"])["body"]) {
				form[k] = osText(v)
			}
		}
		raw, err := fetch(ctx, osText(s["url"]), form)
		if err == nil {
			err = accept(id, raw)
		}
		if err == nil {
			continue
		}
		scopes := officialScopes(catalog, id)
		old, _ := os.ReadFile(filepath.Join(root, "shared/wts-official/calendar-raw", osText(oo(sources[id])["raw_sha256"])+".json"))
		if raw != nil && strings.HasPrefix(id, "krx-monitor-") {
			var a, b officialObject
			if json.Unmarshal(old, &a) == nil && json.Unmarshal(raw, &b) == nil {
				known := map[string]bool{}
				for _, v := range oa(oo(a["output"])["OutBlock_1"]) {
					r := oo(v)
					known[osText(r["BBS_SEQ"])+"/"+osText(r["TITLE"])] = true
				}
				for _, v := range oa(oo(b["output"])["OutBlock_1"]) {
					r := oo(v)
					title := osText(r["TITLE"])
					if !known[osText(r["BBS_SEQ"])+"/"+title] && len(om(title, `유가증권|코스닥|증권시장|연초 개장|주식시장`)) > 0 {
						scopes = append(scopes, wtsNoticeScopes(title, start, end)...)
					}
				}
			}
		}
		if raw != nil && strings.HasPrefix(id, "nxt-reg-list-") {
			a, ea := officialSemantic(old, "nxt_list")
			b, eb := officialSemantic(raw, "nxt_list")
			if ea == nil && eb == nil {
				var x, y officialObject
				_ = json.Unmarshal(a, &x)
				_ = json.Unmarshal(b, &y)
				for no, title := range oo(y["titles"]) {
					if !oe(oo(x["titles"])[no], title) {
						scopes = append(scopes, wtsNoticeScopes(osText(title), start, end)...)
					}
				}
			}
		}
		fail(id, err, osText(oo(s["scope"])["venue"]), start, end, scopes, raw)
	}
	result := prior
	if !oe(sources, prior["sources"]) || !oe(failures, prior["failures"]) || !oe(catalog, prior["catalog"]) {
		result, e = wtsOfficialAssemble(root, catalog, sources, failures, at)
		if e != nil {
			return nil, e
		}
		if e = wtsOfficialWrite(root, result); e != nil {
			return nil, e
		}
	}
	status := officialObject{}
	if b, e := os.ReadFile(filepath.Join(root, "shared/wts-official/official-calendar-status.json")); e == nil {
		_ = json.Unmarshal(b, &status)
	}
	all := len(attempts) > 0
	for _, a := range attempts {
		all = all && oo(a)["state"] == "verified"
	}
	if all {
		status["last_success"] = at
	}
	status["last_attempt"], status["generation_sha256"], status["sources"] = at, result["generation_sha256"], attempts
	return result, writeCalendarBytesAtomicMode(filepath.Join(root, "shared/wts-official/official-calendar-status.json"), oj(status), 0644)
}
