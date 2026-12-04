package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
)

type recentFake struct {
	mu     sync.Mutex
	wires  []map[string]any // 조정기로 간 요청 전체(request_id 제외)
	status int
	code   string
	bodies []map[string]any
	keys   []string
	pages  []map[string]any // 응답 payload, 호출 순서대로
	heads  []map[string]string
}

func recentFakeApp(t *testing.T, f *recentFake) *fiber.App {
	t.Helper()
	return recentFakeAppWithClock(t, f, closedDisplayCalendar(), func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, kstZone) })
}

func recentFakeAppWithClock(t *testing.T, f *recentFake, calendar LiveCalendarReader, now func() time.Time) *fiber.App {
	t.Helper()
	recentTradesMu.Lock()
	recentTradesCached = map[string]recentTradesCacheEntry{}
	recentTradesMu.Unlock()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RequestID       string                    `json:"request_id"`
			TR              string                    `json:"tr"`
			ContinuationKey string                    `json:"continuation_key"`
			Body            map[string]map[string]any `json:"body"`
		}
		raw, _ := io.ReadAll(r.Body)
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&req); err != nil {
			t.Error(err)
		}
		f.mu.Lock()
		var wire map[string]any
		wd := json.NewDecoder(strings.NewReader(string(raw)))
		wd.UseNumber()
		_ = wd.Decode(&wire)
		delete(wire, "request_id")
		f.wires = append(f.wires, wire)
		i := len(f.bodies)
		f.bodies = append(f.bodies, req.Body[req.TR+"InBlock"])
		f.keys = append(f.keys, req.ContinuationKey)
		f.mu.Unlock()
		if f.status != 0 {
			w.WriteHeader(f.status)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": f.code})
			return
		}
		if i >= len(f.pages) {
			t.Errorf("unexpected extra call %d", i)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"request_id": req.RequestID, "tr": req.TR, "status": 200, "result": "success", "headers": f.heads[i], "payload": f.pages[i]})
	}))
	t.Cleanup(server.Close)
	secret := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(secret, []byte(strings.Repeat("s", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LS_COORDINATOR_URL", server.URL)
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", secret)
	app := fiber.New()
	app.Get("/recent-trades", marketRecentTrades(&Deps{LS: ls.NewClient(&config.Config{}),
		OrderAuthority: &OrderAuthority{Calendar: calendar, Now: now}}))
	return app
}

func recentGet(t *testing.T, app *fiber.App, query string) (int, recentTradesResult) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", "/recent-trades?"+query, nil), 10000)
	if err != nil {
		t.Fatal(err)
	}
	var out recentTradesResult
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestRecentTradesKRSinglePhysicalCallAxisAndReuse(t *testing.T) {
	f := &recentFake{
		pages: []map[string]any{
			{"rsp_cd": "00000", "t8454OutBlock": map[string]any{"cts_time": "1358200001"}, "t8454OutBlock1": []any{
				map[string]any{"chetime": "141715", "price": 60600, "cvolume": 1},
				map[string]any{"chetime": "141309", "price": 60500, "cvolume": 3}}},
		},
		// 연속 표시(Y)가 있어도 더 읽지 않는다 — 진입당 증권사 물리 호출은 1회다.
		heads: []map[string]string{{"tr_cont": "Y", "tr_cont_key": "k1"}},
	}
	app := recentFakeApp(t, f)
	status, out := recentGet(t, app, "code=010950&market=kr&venue=nxt")
	// 증권사가 더 있다고(Y) 알렸으므로 불완전이되, 얻은 최신 체결은 그대로 싣는다(2026-11-13 획득 범위 판정).
	if status != 200 || out.Status != "incomplete" || out.Reason != "more_available" || len(out.Trades) != 2 || out.Trades[0].Time != "14:17:15" || out.Trades[1].Qty != 3 || out.Trades[0].TradingDate != "" {
		t.Fatalf("status=%d out=%+v", status, out)
	}
	if f.bodies[0]["exchgubun"] != "N" || len(f.bodies) != 1 {
		t.Fatalf("bodies=%v", f.bodies)
	}
	recentGet(t, app, "code=010950&market=kr&venue=nxt") // 짧은 재진입은 직전 결과 재사용
	if len(f.bodies) != 1 {
		t.Fatalf("re-entry asked broker again: %d calls", len(f.bodies))
	}
}

func TestRecentTradesConcurrentEntriesJoinOneCallAndAllReceiveRows(t *testing.T) {
	f := &recentFake{
		pages: []map[string]any{{"rsp_cd": "00000", "t8454OutBlock": map[string]any{"cts_time": ""}, "t8454OutBlock1": []any{
			map[string]any{"chetime": "141715", "price": 60600, "cvolume": 1, "exchname": "KRX"}}}},
		heads: []map[string]string{{"tr_cont": "N"}},
	}
	app := recentFakeApp(t, f)
	var wg sync.WaitGroup
	results := make([]recentTradesResult, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = recentGet(t, app, "code=010950&market=kr&venue=krx")
		}(i)
	}
	wg.Wait()
	for i, r := range results {
		if len(r.Trades) != 1 {
			t.Fatalf("entry %d got no rows: %+v", i, r)
		}
	}
	if len(f.bodies) != 1 {
		t.Fatalf("8 concurrent entries made %d broker calls", len(f.bodies))
	}
}

func TestRecentTradesClosedRegularReplayKeepsOnlyRegularKRX(t *testing.T) {
	raw, err := os.ReadFile("testdata/closed-display/t8454-005930-k.json")
	if err != nil {
		t.Fatal(err)
	}
	var page map[string]any
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	rows := page["t8454OutBlock1"].([]any)
	f := &recentFake{pages: []map[string]any{page}, heads: []map[string]string{{"tr_cont": "Y"}}}
	query := "code=005930&market=kr&venue=krx"
	status, got := recentGet(t, recentFakeApp(t, f), query)
	if status != 200 || got.Status != "incomplete" || got.Reason != "more_available" || len(got.Trades) != 0 || len(f.wires) != 1 {
		t.Fatalf("after-market page became a regular tape or fetched a sequel: %+v status=%d calls=%d", got, status, len(f.wires))
	}
	// The captured page has only aftermarket rows. Keep those raw rows and
	// add the reported auction print, boundary and unverified exchange rows.
	page["t8454OutBlock1"] = append(rows,
		map[string]any{"chetime": "153000", "price": 178500, "cvolume": 4, "exchname": "KRX"},
		map[string]any{"chetime": "153004", "price": 179100, "cvolume": 1569764, "exchname": "KRX"},
		map[string]any{"chetime": "154000", "price": 179100, "cvolume": 4, "exchname": "KRX"},
		map[string]any{"chetime": "152900", "price": 100, "cvolume": 4, "exchname": "???"})
	f = &recentFake{pages: []map[string]any{page}, heads: []map[string]string{{"tr_cont": "N"}}}
	status, got = recentGet(t, recentFakeApp(t, f), query)
	if status != 200 || got.Status != "incomplete" || got.Reason != "trade_venue_unverified" ||
		!reflect.DeepEqual(got.Trades, []recentTrade{
			{Time: "15:30:04", Price: 179100, Qty: 1569764},
			{Time: "15:30:00", Price: 178500, Qty: 4},
		}) || len(f.wires) != 1 {
		t.Fatalf("regular boundary or venue proof lost: %+v status=%d calls=%d", got, status, len(f.wires))
	}
	if f.bodies[0]["starttime"] != "0859" || f.bodies[0]["endtime"] != "1540" {
		t.Fatalf("the single request does not cover the calendar's closing gap: %+v", f.bodies[0])
	}
}

func TestRecentTradesOpenKRXRequestLeavesTimeRangeEmpty(t *testing.T) {
	page := map[string]any{"rsp_cd": "00000", "t8454OutBlock1": []any{
		map[string]any{"chetime": "135959", "price": 178500, "cvolume": 4, "exchname": "KRX"},
	}}
	closedPage := map[string]any{"rsp_cd": "00000", "t8454OutBlock1": []any{
		map[string]any{"chetime": "163019", "price": 179100, "cvolume": 30, "exchname": "KRX"},
		map[string]any{"chetime": "164100", "price": 179100, "cvolume": 1, "exchname": "KRX"},
	}}
	f := &recentFake{
		pages: []map[string]any{page, closedPage},
		heads: []map[string]string{{"tr_cont": "N"}, {"tr_cont": "N"}},
	}
	calendar := closedDisplayCalendar()
	key := "kr:krx:20261127"
	entry := calendar[key]
	entry.BoundaryOverrides = &boundaryOverrides{Windows: []boundaryWindow{
		{WindowCode: "regular", Start: "10:00:00", End: "16:20:00"},
		{WindowCode: "closing_auction", Start: "16:20:00", End: "16:30:00"},
		{WindowCode: "post_offhours_close", Start: "16:41:00", End: "17:00:00"},
	}}
	calendar[key] = entry
	now := time.Date(2026, 11, 27, 14, 0, 0, 0, kstZone)
	app := recentFakeAppWithClock(t, f, calendar, func() time.Time { return now })
	query := "code=005930&market=kr&venue=krx"
	status, got := recentGet(t, app, query)
	if status != 200 || got.Status != "ok" || len(got.Trades) != 1 || got.Trades[0].Time != "13:59:59" ||
		len(f.wires) != 1 || f.bodies[0]["starttime"] != "" || f.bodies[0]["endtime"] != "" {
		t.Fatalf("open KRX lookup changed its request or latest trade: %+v status=%d inputs=%+v", got, status, f.bodies)
	}
	// Closing the same calendar window must not reuse the unbounded answer.
	now = now.Add(7 * time.Hour)
	status, got = recentGet(t, app, query)
	if status != 200 || got.Status != "ok" || len(f.wires) != 2 ||
		!reflect.DeepEqual(got.Trades, []recentTrade{{Time: "16:30:19", Price: 179100, Qty: 30}}) ||
		f.bodies[1]["starttime"] != "0959" || f.bodies[1]["endtime"] != "1641" {
		t.Fatalf("closed KRX lookup reused open data or lost its range: %+v status=%d inputs=%+v", got, status, f.bodies)
	}
}

func TestRecentTradesMarksUnknownNextExecutionWithLaterKRXRow(t *testing.T) {
	calendar := closedDisplayCalendar()
	key := "kr:krx:20261127"
	entry := calendar[key]
	entry.BoundaryOverrides = &boundaryOverrides{Windows: []boundaryWindow{
		{WindowCode: "regular", Start: "09:00:00", End: "15:20:00"},
		{WindowCode: "closing_auction", Start: "15:20:00", End: "15:30:00"},
	}}
	calendar[key] = entry
	page := map[string]any{"rsp_cd": "00000", "t8454OutBlock1": []any{
		map[string]any{"chetime": "153004", "price": 179100, "cvolume": 1569764, "exchname": "KRX"},
		map[string]any{"chetime": "152959", "price": 178500, "cvolume": 4, "exchname": "KRX"},
	}}
	f := &recentFake{pages: []map[string]any{page}, heads: []map[string]string{{"tr_cont": "N"}}}
	app := recentFakeAppWithClock(t, f, calendar, func() time.Time { return time.Date(2026, 11, 27, 21, 0, 0, 0, kstZone) })
	status, got := recentGet(t, app, "code=005930&market=kr&venue=krx")
	if status != 200 || got.Status != "incomplete" || got.Reason != "regular_session_unverified" ||
		!reflect.DeepEqual(got.Trades, []recentTrade{{Time: "15:29:59", Price: 178500, Qty: 4}}) {
		t.Fatalf("unknown post-close boundary lost its incomplete status or the proven trade: %+v", got)
	}
}

func TestRecentTradesUSSessionRunTradingDateAndDaytime(t *testing.T) {
	f := &recentFake{
		pages: []map[string]any{
			{"rsp_cd": "00000", "g3102OutBlock": map[string]any{"cts_seq": json.Number("20250428154500123")}, "g3102OutBlock1": []any{
				map[string]any{"locdate": "20250428", "loctime": "162000", "price": "283.1", "exevol": 5},
				map[string]any{"locdate": "20250428", "loctime": "154500", "price": "283.9500", "exevol": 20},
				map[string]any{"locdate": "20250428", "loctime": "101500", "price": "284.0000", "exevol": 1},
				map[string]any{"locdate": "20250428", "loctime": "093000", "price": "284.5", "exevol": 7},
				map[string]any{"locdate": "20250428", "loctime": "091500", "price": "280", "exevol": 9}}},
		},
		heads: []map[string]string{{"tr_cont": "Y", "tr_cont_key": "k1"}},
	}
	app := recentFakeApp(t, f)
	status, out := recentGet(t, app, "code=TSLA&market=us&session=regular&exchange=NAS")
	if status != 200 || out.Status != "incomplete" || out.Reason != "more_available" || len(out.Trades) != 3 || out.Trades[0].Time != "15:45:00" || out.Trades[2].Time != "09:30:00" || out.Trades[0].TradingDate != "2025-04-28" {
		t.Fatalf("status=%d out=%+v", status, out)
	}
	if f.bodies[0]["keysymbol"] != "82TSLA" || len(f.bodies) != 1 {
		t.Fatalf("bodies=%v", f.bodies)
	}
	before := len(f.bodies)
	status, out = recentGet(t, app, "code=TSLA&market=us&session=daytime&exchange=NAS")
	if status != 200 || out.Status != "unsupported" || len(out.Trades) != 0 || len(f.bodies) != before {
		t.Fatalf("daytime must not call broker: %d %+v calls=%d", status, out, len(f.bodies)-before)
	}
}

// 한 번의 조회에서 요청 구간을 만나지 못했고 뒤에 더 있으면 「없음」이 아니라 미완료다. 증권사 호출은 여전히 1회.
func TestRecentTradesUSAxisNotFoundOnOnePageIsIncompleteNotEmpty(t *testing.T) {
	after := func(clock string) map[string]any {
		return map[string]any{"locdate": "20250428", "loctime": clock, "price": "283.1", "exevol": 5}
	}
	rows := []any{after("193000"), after("192000"), after("191000")}
	f := &recentFake{
		pages: []map[string]any{{"rsp_cd": "00000", "g3102OutBlock": map[string]any{"cts_seq": json.Number("1")}, "g3102OutBlock1": rows}},
		heads: []map[string]string{{"tr_cont": "Y", "tr_cont_key": "k1"}},
	}
	app := recentFakeApp(t, f)
	status, out := recentGet(t, app, "code=TSLA&market=us&session=regular&exchange=NAS")
	if status != 200 || out.Status != "incomplete" || out.Reason != "more_available" || len(out.Trades) != 0 || len(f.bodies) != 1 {
		t.Fatalf("status=%d out=%+v calls=%d", status, out, len(f.bodies))
	}
	// 연속이 없는 완전한 응답에서 구간이 없으면 그때만 empty.
	f2 := &recentFake{
		pages: []map[string]any{{"rsp_cd": "00000", "g3102OutBlock": map[string]any{"cts_seq": json.Number("1")}, "g3102OutBlock1": rows}},
		heads: []map[string]string{{"tr_cont": "N"}},
	}
	app = recentFakeApp(t, f2)
	if _, out = recentGet(t, app, "code=TSLA&market=us&session=regular&exchange=NAS"); out.Status != "empty" {
		t.Fatalf("complete response without the axis must be empty: %+v", out)
	}
}

func TestRecentTradesMalformedRowFailsAndIsNotReused(t *testing.T) {
	bad := map[string]any{"rsp_cd": "00000", "t8454OutBlock": map[string]any{"cts_time": ""}, "t8454OutBlock1": []any{map[string]any{"chetime": "xx", "price": 1, "cvolume": 1}}}
	f := &recentFake{pages: []map[string]any{bad, bad}, heads: []map[string]string{{"tr_cont": "N"}, {"tr_cont": "N"}}}
	app := recentFakeApp(t, f)
	for i := 0; i < 2; i++ {
		if status, _ := recentGet(t, app, "code=010950&market=kr&venue=krx"); status != 502 {
			t.Fatalf("status=%d", status)
		}
	}
	if len(f.bodies) != 2 {
		t.Fatalf("failure was reused: %d calls", len(f.bodies))
	}
}

// 조정기·클라이언트 사이의 계약: 진입 체결 조회는 증권사 물리 시도 1회를 요청에 싣는다. 같은 고정 요청을
// ls-coordinator 시험이 실제 Egress + 가짜 증권사 503 에 넣어 물리 1회를 단언한다.
func TestRecentTradesWireCarriesSinglePhysicalAttemptContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../tests/fixtures/ls/recent-trades-execute-wire.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]map[string]any
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	_ = d.Decode(&want)
	empty := func(tr, block string) []map[string]any {
		return []map[string]any{{"rsp_cd": "00000", tr + "OutBlock": map[string]any{}, tr + "OutBlock1": []any{}}}
	}
	cases := []struct{ tr, query string }{
		{"t8454", "code=010950&market=kr&venue=nxt"},
		{"g3102", "code=TSLA&market=us&session=regular&exchange=NAS"},
	}
	for _, c := range cases {
		f := &recentFake{pages: empty(c.tr, ""), heads: []map[string]string{{"tr_cont": "N"}}}
		app := recentFakeApp(t, f)
		recentGet(t, app, c.query)
		if len(f.wires) != 1 {
			t.Fatalf("%s: %d coordinator requests", c.tr, len(f.wires))
		}
		got, _ := json.Marshal(f.wires[0])
		exp := want[c.tr]
		delete(exp, "")
		expBytes, _ := json.Marshal(exp)
		var a, b any
		_ = json.Unmarshal(got, &a)
		_ = json.Unmarshal(expBytes, &b)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("%s wire drifted from the fixture:\n got=%s\nwant=%s", c.tr, got, expBytes)
		}
	}
}

// 조정기가 HTTP 5xx 로 답해도 클라이언트가 같은 조회를 다시 보내지 않는다(실패는 실패 그대로).
func TestRecentTradesCoordinatorFailureIsNotResent(t *testing.T) {
	for status, code := range map[int]string{
		503: "service_unavailable", 504: "upstream_timeout", 422: "validation_error",
	} {
		t.Run(code, func(t *testing.T) {
			f := &recentFake{status: status, code: code}
			app := recentFakeApp(t, f)
			logFile, err := os.CreateTemp(t.TempDir(), "gateway-log-*")
			if err != nil {
				t.Fatal(err)
			}
			defer logFile.Close()
			original := log.Writer()
			log.SetOutput(logFile)
			defer log.SetOutput(original)
			response, err := app.Test(httptest.NewRequest(http.MethodGet, "/recent-trades?code=010950&market=kr&venue=krx", nil), 10000)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "조회 실패") {
				t.Fatalf("response=%d %s read error=%v", response.StatusCode, body, err)
			}
			logs, err := os.ReadFile(logFile.Name())
			if err != nil || !strings.Contains(string(logs), fmt.Sprintf("status=%d code=%s", status, code)) {
				t.Fatalf("status/code missing from gateway reason: %s (read error=%v)", logs, err)
			}
			if len(f.wires) != 1 || f.wires[0]["max_physical_attempts"] != json.Number("1") {
				t.Fatalf("expected a single coordinator call with max_physical_attempts=1, got %v", f.wires)
			}
		})
	}
}

// [검수 반례 C2] 연속 여부는 Y·N·알 수 없음 세 값이다. 명시적 N 만 「더 없음」이고, 헤더 누락·예상 밖 값은
// 행이 있든 없든 ok 도 empty 도 아닌 incomplete/continuation_unknown 이다. 국장·미장이 같은 판정을 쓴다.
func TestRecentTradesContinuationTriStateBothMarkets(t *testing.T) {
	type market struct {
		name, query, tr string
		none, some      []any // 요청 구간 행 없음 / 있음
	}
	usRow := func(clock string) map[string]any {
		return map[string]any{"locdate": "20250428", "loctime": clock, "price": "283.1", "exevol": 5}
	}
	markets := []market{
		{"kr", "code=010950&market=kr&venue=nxt", "t8454", []any{},
			[]any{map[string]any{"chetime": "141715", "price": 60600, "cvolume": 1}}},
		{"us", "code=TSLA&market=us&session=regular&exchange=NAS", "g3102", []any{usRow("193000")}, []any{usRow("154500")}},
	}
	conts := []struct {
		name string
		head map[string]string
	}{
		{"Y", map[string]string{"tr_cont": "Y", "tr_cont_key": "k1"}},
		{"N", map[string]string{"tr_cont": "N"}},
		{"missing", map[string]string{}},
		{"X", map[string]string{"tr_cont": "X"}},
	}
	want := map[string][2]string{ // [행 없음, 행 있음] 의 status/reason
		"Y":       {"incomplete/more_available", "incomplete/more_available"},
		"N":       {"empty/", "ok/"},
		"missing": {"incomplete/continuation_unknown", "incomplete/continuation_unknown"},
		"X":       {"incomplete/continuation_unknown", "incomplete/continuation_unknown"},
	}
	for _, m := range markets {
		for _, c := range conts {
			for i, rows := range [][]any{m.none, m.some} {
				page := map[string]any{"rsp_cd": "00000", m.tr + "OutBlock": map[string]any{}, m.tr + "OutBlock1": rows}
				f := &recentFake{pages: []map[string]any{page}, heads: []map[string]string{c.head}}
				app := recentFakeApp(t, f)
				status, out := recentGet(t, app, m.query)
				got := out.Status + "/" + out.Reason
				if status != 200 || got != want[c.name][i] || len(out.Trades) != i || len(f.bodies) != 1 {
					t.Errorf("%s tr_cont=%s rows=%d: http=%d got=%s trades=%d calls=%d, want %s",
						m.name, c.name, i, status, got, len(out.Trades), len(f.bodies), want[c.name][i])
				}
			}
		}
	}
}
