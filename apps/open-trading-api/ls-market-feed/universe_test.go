package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// **회귀 고정: 우선주는 실시간 유니버스에 들어간다.**
//
// 종전에는 보통주 판정(`IsCommon`)을 그대로 구독 조건으로 써서 우선주 113종이
// 통째로 빠져 있었다. 제외는 ETF/ETN 과 스팩뿐이다. 되돌리면 이 테스트가 깨진다.
func TestSubscribableIncludesPreferredButNotEtfOrSpac(t *testing.T) {
	cases := []struct {
		sym  Symbol
		want bool
	}{
		{Symbol{Shcode: "005930", Name: "삼성전자", ETFGubun: "0"}, true},
		{Symbol{Shcode: "005935", Name: "삼성전자우", ETFGubun: "0"}, true},      // 우선주 — 구독한다
		{Symbol{Shcode: "055555", Name: "신한지주우B", ETFGubun: "0"}, true},     // 신형우선주도
		{Symbol{Shcode: "069500", Name: "KODEX 200", ETFGubun: "1"}, false}, // ETF
		{Symbol{Shcode: "123450", Name: "미래에셋스팩5호", ETFGubun: "0"}, false},
	}
	for _, c := range cases {
		if got := isSubscribable(c.sym); got != c.want {
			t.Errorf("isSubscribable(%q)=%v want %v", c.sym.Name, got, c.want)
		}
	}
}

// 우선주가 SelectUniverse 를 실제로 통과하는지 — 위 단위 판정이 배선까지 닿는지.
func TestSelectUniverseKeepsPreferred(t *testing.T) {
	symbols := []Symbol{
		{Shcode: "005930", Name: "삼성전자", Market: "kospi", ETFGubun: "0"},
		{Shcode: "005935", Name: "삼성전자우", Market: "kospi", ETFGubun: "0"},
		{Shcode: "069500", Name: "KODEX 200", Market: "kospi", ETFGubun: "1"},
	}
	got := map[string]bool{}
	for _, s := range SelectUniverse(symbols, []string{"kospi"}, false) {
		got[s.Shcode] = true
	}
	if !got["005930"] || !got["005935"] {
		t.Fatalf("보통주와 우선주가 모두 남아야 한다: %v", got)
	}
	if got["069500"] {
		t.Fatalf("ETF 는 빠져야 한다: %v", got)
	}
}

func TestParseAndMarketAssignment(t *testing.T) {
	rows := []t8436Row{{Shcode: "005930", Hname: "삼성전자", ETFGubun: "0", Gubun: "1", SecurityGroup: "01"}}
	got := ParseT8436(rows)
	if len(got) != 1 || got[0].Market != "kospi" {
		t.Fatalf("unexpected: %+v", got)
	}
	gotK := ParseT8436([]t8436Row{{Shcode: "000250", Hname: "삼천당제약", ETFGubun: "0", Gubun: "2"}})
	if gotK[0].Market != "kosdaq" {
		t.Fatalf("expected kosdaq, got %+v", gotK[0])
	}
}

func TestSelectUniverseFilters(t *testing.T) {
	// 종전 이 테스트는 `IsCommon:false` 하나로 "제외 대상"을 뭉뚱그렸다. 이제
	// 제외 사유가 갈리므로(ETF/스팩은 제외, 우선주는 구독) 사유를 명시한다.
	syms := []Symbol{
		{Shcode: "005930", Name: "삼성전자", Market: "kospi", ETFGubun: "0"},
		{Shcode: "069500", Name: "KODEX 200", Market: "kospi", ETFGubun: "1"},
		{Shcode: "005935", Name: "삼성전자우", Market: "kospi", ETFGubun: "0"},
		{Shcode: "000250", Name: "삼천당제약", Market: "kosdaq", ETFGubun: "0"},
	}
	got := SelectUniverse(syms, []string{"kospi"}, false)
	codes := map[string]bool{}
	for _, s := range got {
		codes[s.Shcode] = true
	}
	if !codes["005930"] || !codes["005935"] {
		t.Fatalf("보통주와 우선주가 남아야 한다: %+v", codes)
	}
	if codes["069500"] || codes["000250"] {
		t.Fatalf("ETF 와 타시장은 빠져야 한다: %+v", codes)
	}
	// include-noncommon 은 ETF/스팩까지 넣는다.
	if got2 := SelectUniverse(syms, []string{"kospi"}, true); len(got2) != 3 {
		t.Fatalf("include-noncommon 이면 kospi 3종 전부: %+v", got2)
	}
}

func TestSubscriptionsForKRX(t *testing.T) {
	kospi := ParseT8436([]t8436Row{{Shcode: "005930", Hname: "삼성전자", ETFGubun: "0", Gubun: "1"}})[0]
	kosdaq := ParseT8436([]t8436Row{{Shcode: "000250", Hname: "삼천당제약", ETFGubun: "0", Gubun: "2"}})[0]
	if got := SubscriptionsFor(kospi, []string{"trade", "quote"}, "krx"); !reflect.DeepEqual(got, []Sub{{"S3_", "005930"}, {"H1_", "005930"}}) {
		t.Fatalf("krx kospi: %+v", got)
	}
	if got := SubscriptionsFor(kosdaq, []string{"trade"}, "krx"); !reflect.DeepEqual(got, []Sub{{"K3_", "000250"}}) {
		t.Fatalf("krx kosdaq: %+v", got)
	}
}

func TestSubscriptionsForNXTAndUnified(t *testing.T) {
	kospi := ParseT8436([]t8436Row{{Shcode: "005930", Hname: "삼성전자", ETFGubun: "0", Gubun: "1"}})[0]
	// NXT: single code, prefixed+padded tr_key "N005930   "
	if got := SubscriptionsFor(kospi, []string{"trade", "quote"}, "nxt"); !reflect.DeepEqual(got, []Sub{{"NS3", "N005930   "}, {"NH1", "N005930   "}}) {
		t.Fatalf("nxt: %+v", got)
	}
	// 통합 unified: "US3"/"UH1" with "U005930   "
	if got := SubscriptionsFor(kospi, []string{"trade", "quote"}, "unified"); !reflect.DeepEqual(got, []Sub{{"US3", "U005930   "}, {"UH1", "U005930   "}}) {
		t.Fatalf("unified: %+v", got)
	}
}

func TestParseOverseasSymbols(t *testing.T) {
	got := ParseOverseasSymbols([]string{"NAS:TSLA", "NYS:KO", "82NVDA", "nas:tsla", "SNDK", "XYZ:FOO"})
	if len(got) != 3 {
		t.Fatalf("dedupe/parse failed: %+v", got)
	}
	if got[0].Shcode != "TSLA" || got[0].Market != "us-nasdaq" || got[0].RealtimeKey != "82TSLA            " {
		t.Fatalf("nasdaq symbol: %+v", got[0])
	}
	if got[1].Shcode != "KO" || got[1].Market != "us-nyse" || got[1].RealtimeKey != "81KO              " {
		t.Fatalf("nyse symbol: %+v", got[1])
	}
	if got[2].Shcode != "NVDA" || got[2].RealtimeKey != "82NVDA            " {
		t.Fatalf("numeric exchange symbol: %+v", got[2])
	}
}

func TestLoadOverseasWatchlistSymbols(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "default", "prod.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{
		"overseas": [
			{"symbol": "MU", "exchange": "NAS"},
			{"symbol": "spcx", "exchange": "nas"},
			{"symbol": "MU", "exchange": "NAS"},
			{"symbol": "IBM", "exchange": "NYS"}
		]
	}`)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	got := LoadOverseasWatchlistSymbols(root)
	want := []string{"NAS:MU", "NAS:SPCX", "NYS:IBM"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("watchlist symbols=%+v want %+v", got, want)
	}
}

func TestSubscriptionsForOverseas(t *testing.T) {
	tsla := ParseOverseasSymbols([]string{"NAS:TSLA"})[0]
	got := SubscriptionsFor(tsla, []string{"trade", "quote"}, "unified")
	want := []Sub{{"GSC", "82TSLA            "}, {"GSH", "82TSLA            "}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("overseas subscriptions: %+v", got)
	}
}

func TestRealtimeKey(t *testing.T) {
	if k := realtimeKey("krx", "005930"); k != "005930" {
		t.Errorf("krx key=%q", k)
	}
	if k := realtimeKey("nxt", "000250"); k != "N000250   " {
		t.Errorf("nxt key=%q len=%d", k, len(k))
	}
	if k := realtimeKey("unified", "005930"); k != "U005930   " || len(k) != 10 {
		t.Errorf("unified key=%q len=%d", k, len(k))
	}
}

func TestNormalizeTrade(t *testing.T) {
	body := map[string]any{
		"price": "302500", "drate": "1.5", "cvolume": "5", "volume": "1200000", "sign": "2",
		"open": "300000", "opentime": "080000", "exchname": "NXT",
	}
	snap := normalizeTrade("005930", "kospi", body, krSessionStamp("본장"), "unified")
	if snap["price"] != "302500" || snap["change_pct"] != "1.5" || snap["acc_volume"] != "1200000" || snap["market"] != "kospi" || snap["feed_mode"] != "unified" {
		t.Fatalf("normalize: %+v", snap)
	}
	if snap["open"] != "300000" || snap["open_time"] != "080000" || snap["last_trade_venue"] != "NXT" {
		t.Fatalf("LS open/venue aliases missing: %+v", snap)
	}
}

func TestNormalizeOverseasTrade(t *testing.T) {
	// 실프레임 형태(GSC): 현지 쌍 ovsdate/trdtm + 한국 쌍 kordate/kortm 이 함께 온다.
	body := map[string]any{
		"price": "404.1300", "diff": "0.5300", "rate": "-0.13", "trdq": "10", "totq": "33594",
		"ovsdate": "20260807", "trdtm": "093017", "kordate": "20260807", "kortm": "223017",
	}
	snap := normalizeTrade("TSLA", "us-nasdaq", body, usSessionFromFrame(body), "unified")
	if snap["price"] != "404.1300" || snap["change"] != "-0.53" || snap["change_pct"] != "-0.13" || snap["trade_volume"] != "10" || snap["acc_volume"] != "33594" || snap["trade_time"] != "093017" {
		t.Fatalf("normalize overseas trade: %+v", snap)
	}
}

func TestNormalizeQuotePreservesDecimalPrices(t *testing.T) {
	body := map[string]any{
		"offerho1":    "404.1500",
		"bidho1":      "403.9000",
		"offerrem1":   "300",
		"bidrem1":     "250",
		"totofferrem": "300",
		"totbidrem":   "250",
		// GSH(해외 호가)의 시각 필드는 loctime/kortime 이다 — 국장 필드명 hotime 은
		// 이 프레임에 **없다**. 종전 픽스처가 hotime 을 넣어 두는 바람에 "해외 호가
		// 시각 전량 유실" 버그가 테스트에 걸리지 않았다.
		"loctime":        "093018",
		"kortime":        "223018",
		"unt_offerrem10": "0",
		"unt_bidrem10":   "0",
	}
	snap := normalizeQuote("TSLA", "us-nasdaq", body, "unified")
	if snap["hotime"] != "093018" {
		t.Fatalf("해외 호가 시각(loctime) 유실: %q", snap["hotime"])
	}
	if snap["kor_time"] != "223018" || snap["tz"] != tzNewYork {
		t.Fatalf("해외 호가 한국 시각/존이 없다: %+v", snap)
	}
	// GSH 에는 날짜가 없어 파생해야 한다. tz 가 미장이면 date 는 **ET 달력일**이고
	// (KST 날짜를 실으면 게이트웨이가 그걸 ET 로 읽어 하루 어긋난다), 그 근거는
	// **hotime 과 같아야** 한다 — 둘을 붙인 순간이 수신 시각에서 12시간 넘게
	// 떨어지면 기준이 섞였다는 뜻이다(수신 시각 date + 프레임 시각 hotime).
	if d := snap["date"]; d != "" {
		if d != usLocalDateForFrameTime(time.Now(), snap["hotime"]) {
			t.Fatalf("해외 호가 date=%q — hotime 과 같은 근거에서 나와야 한다", d)
		}
		inst, ok := frameInstantET(d, snap["hotime"])
		if !ok {
			t.Fatalf("date=%q hotime=%q 를 하나의 순간으로 못 읽는다", d, snap["hotime"])
		}
		if delta := inst.Sub(time.Now()); delta > 12*time.Hour || delta < -12*time.Hour {
			t.Fatalf("date+hotime 이 수신 시각에서 %s 떨어졌다 — 기준이 섞였다", delta)
		}
	}
	var askPrices []float64
	var bidPrices []float64
	if err := json.Unmarshal([]byte(snap["ask_prices"]), &askPrices); err != nil {
		t.Fatalf("ask prices json: %v", err)
	}
	if err := json.Unmarshal([]byte(snap["bid_prices"]), &bidPrices); err != nil {
		t.Fatalf("bid prices json: %v", err)
	}
	if len(askPrices) != 10 || askPrices[0] != 404.15 || len(bidPrices) != 10 || bidPrices[0] != 403.9 {
		t.Fatalf("decimal prices not preserved: %+v", snap)
	}
	var askVolumes []int64
	var bidVolumes []int64
	if err := json.Unmarshal([]byte(snap["ask_volumes"]), &askVolumes); err != nil {
		t.Fatalf("ask volumes json: %v", err)
	}
	if err := json.Unmarshal([]byte(snap["bid_volumes"]), &bidVolumes); err != nil {
		t.Fatalf("bid volumes json: %v", err)
	}
	if len(askVolumes) != 10 || askVolumes[0] != 300 || len(bidVolumes) != 10 || bidVolumes[0] != 250 {
		t.Fatalf("volumes wrong: %+v", snap)
	}
}

// UH1(통합 호가)는 가격 사다리 하나 위에 잔량 3계열을 함께 싣는다. 세 축을 전부
// 보존해야 게이트웨이가 J/NX/UN 탭에 각자 축 잔량을 줄 수 있다(CLAUDE.md 12).
// 실측 형태: KRX 마감 후 22시 000660 — krx_ 전 단계 0, nxt_ 만 잔량, unt_ = krx_+nxt_.
func TestNormalizeQuoteSplitsUnifiedBookIntoKrxNxtUnifiedAxes(t *testing.T) {
	body := map[string]any{
		"offerho1": "1521000", "bidho1": "1520000",
		"krx_offerrem1": "0", "krx_bidrem1": "0",
		"nxt_offerrem1": "1014", "nxt_bidrem1": "4189",
		"unt_offerrem1": "1014", "unt_bidrem1": "4189",
		"krx_totofferrem": "0", "krx_totbidrem": "0",
		"nxt_totofferrem": "8326", "nxt_totbidrem": "22058",
		"unt_totofferrem": "8326", "unt_totbidrem": "22058",
		"hotime": "200000", "krx_donsigubun": "0", "nxt_donsigubun": "0",
	}
	snap := normalizeQuote("000660", "kospi", body, "unified")

	if snap["axes"] != "krx,nxt,unified" {
		t.Fatalf("axes = %q, want krx,nxt,unified", snap["axes"])
	}
	// 기본(레거시) 필드는 통합이어야 한다.
	if snap["axis"] != "unified" || snap["total_ask_volume"] != "8326" {
		t.Fatalf("base axis wrong: %+v", snap)
	}
	first := func(field string) int64 {
		var xs []int64
		if err := json.Unmarshal([]byte(snap[field]), &xs); err != nil || len(xs) != 10 {
			t.Fatalf("%s json: %v (%q)", field, err, snap[field])
		}
		return xs[0]
	}
	// KRX 축은 **존재하는 0**이다 — 통합/NXT 값으로 채워지면 안 된다.
	if got := first("krx_ask_volumes"); got != 0 {
		t.Fatalf("krx ask L1 = %d, want 0 (다른 축 값이 새어 들어옴)", got)
	}
	if snap["krx_total_ask_volume"] != "0" || snap["krx_total_bid_volume"] != "0" {
		t.Fatalf("krx totals leaked: %+v", snap)
	}
	if got := first("nxt_ask_volumes"); got != 1014 {
		t.Fatalf("nxt ask L1 = %d, want 1014", got)
	}
	if got := first("unified_bid_volumes"); got != 4189 {
		t.Fatalf("unified bid L1 = %d, want 4189", got)
	}
	if snap["nxt_donsigubun"] != "0" {
		t.Fatalf("축별 동시호가 구분 유실: %+v", snap)
	}
}

// 단일거래소 피드(H1_/NH1)는 접두사 없는 잔량만 온다 — 그 프레임의 축은 feed_mode 가
// 결정하고, 없는 축을 지어내면 안 된다.
func TestNormalizeQuoteSingleVenueFrameClaimsOnlyItsOwnAxis(t *testing.T) {
	body := map[string]any{
		"offerho1": "1568000", "bidho1": "1567000",
		"offerrem1": "2395", "bidrem1": "6220",
		"totofferrem": "13718", "totbidrem": "157113", "hotime": "153146",
	}
	snap := normalizeQuote("000660", "kospi", body, "krx")

	if snap["axes"] != "krx" || snap["axis"] != "krx" {
		t.Fatalf("single-venue axes = %q/%q, want krx", snap["axes"], snap["axis"])
	}
	if _, ok := snap["nxt_ask_volumes"]; ok {
		t.Fatal("NXT 축을 지어냈다 — 없는 축은 없는 채로 둬야 한다")
	}
	if _, ok := snap["unified_ask_volumes"]; ok {
		t.Fatal("통합 축을 지어냈다")
	}
	if snap["krx_total_ask_volume"] != "13718" {
		t.Fatalf("krx totals wrong: %+v", snap)
	}
}

func TestP3EKISCatalogHasNoLSRESTCalls(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LS_FEED_DATA_ROOT", filepath.Join(root, "us"))
	kr := filepath.Join(root, "kr")
	if err := os.MkdirAll(kr, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kr, "kis-master-date.txt"), []byte("20261004"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kr, "symbols.json"), []byte(`[{"code":"005930","name":"삼성전자","market":"KOSPI","etf_gubun":"0","security_group":"ST","is_spac":false}]`), 0600); err != nil {
		t.Fatal(err)
	}
	// No coordinator URL/secret is configured. The domestic universe is a local KIS catalog read.
	rows, err := FetchUniverse(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Shcode != "005930" || rows[0].Market != "kospi" {
		t.Fatalf("rows=%#v", rows)
	}
}

func TestFallbackMarketNeverGuessesKospiForAmbiguousTR(t *testing.T) {
	for tr, want := range map[string]string{"S3_": "kospi", "H1_": "kospi", "K3_": "kosdaq", "HA_": "kosdaq", nxtTradeTR: "", unifiedQuoteTR: ""} {
		if got := fallbackMarket(tr); got != want {
			t.Fatalf("fallbackMarket(%q)=%q want %q", tr, got, want)
		}
	}
}
