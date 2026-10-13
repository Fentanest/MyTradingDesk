package main

import "testing"

func TestViTRByMode(t *testing.T) {
	cases := map[string]string{"krx": krxViTR, "nxt": nxtViTR, "unified": unifiedViTR, "": krxViTR}
	for mode, want := range cases {
		if got := viTR(mode); got != want {
			t.Errorf("viTR(%q)=%q want %q", mode, got, want)
		}
	}
}

func TestSubscriptionsForKeepsOnlyKRXVIPerSymbol(t *testing.T) {
	dom := Symbol{Shcode: "005930", Market: "kospi"}
	for _, mode := range []string{"nxt", "unified"} {
		for _, sub := range SubscriptionsFor(dom, []string{"trade", "quote", "vi"}, mode) {
			if viTRs[sub.TrCd] {
				t.Fatalf("%s per-symbol registrations include market-wide VI: %+v", mode, sub)
			}
		}
	}

	krx := SubscriptionsFor(dom, []string{"trade", "quote", "vi"}, "krx")
	if got := krx[len(krx)-1]; got != (Sub{TrCd: krxViTR, TrKey: "005930"}) {
		t.Fatalf("KRX VI registration=%+v want per-symbol VI_", got)
	}

	// Overseas symbols have no VI.
	us := ParseOverseasSymbols([]string{"NAS:AAPL"})[0]
	for _, s := range SubscriptionsFor(us, []string{"trade", "quote", "vi"}, "unified") {
		if viTRs[s.TrCd] {
			t.Errorf("overseas symbol got VI subscription %+v", s)
		}
	}
}

func TestMarketWideVIRegistrationLivesOnSystemShardOnce(t *testing.T) {
	cfg := Config{Subscribe: []string{"trade", "quote", "vi"}, FeedMode: "unified"}
	symbols := []Symbol{{Shcode: "005930", Market: "kospi"}, {Shcode: "000660", Market: "kospi"}}
	system := NewShard(0, cfg, "token", symbols, nil, func() string { return "정규장" }, true)
	normal := NewShard(1, cfg, "token", symbols, nil, func() string { return "정규장" }, false)

	count := func(subs []Sub) int {
		n := 0
		for _, sub := range subs {
			if sub.TrCd == unifiedViTR {
				n++
				if sub.TrKey != marketWideVIKey {
					t.Fatalf("UVI tr_key=%q want %q", sub.TrKey, marketWideVIKey)
				}
			}
		}
		return n
	}
	if got := count(system.registrations()); got != 1 {
		t.Fatalf("system shard UVI registrations=%d want 1", got)
	}
	if got := count(normal.registrations()); got != 0 {
		t.Fatalf("normal shard UVI registrations=%d want 0", got)
	}
}

func TestVIRegistrationKeyContract(t *testing.T) {
	cases := []struct {
		sub  Sub
		want bool
	}{
		{Sub{TrCd: unifiedViTR, TrKey: marketWideVIKey}, true},
		{Sub{TrCd: nxtViTR, TrKey: marketWideVIKey}, true},
		{Sub{TrCd: unifiedViTR, TrKey: "U005930   "}, false},
		{Sub{TrCd: nxtViTR, TrKey: "N005930   "}, false},
		{Sub{TrCd: krxViTR, TrKey: "005930"}, true},
		{Sub{TrCd: krxViTR, TrKey: marketWideVIKey}, false},
		{Sub{TrCd: afterHourVi, TrKey: "000000"}, true},
		{Sub{TrCd: afterHourVi, TrKey: "U005930   "}, false},
	}
	for _, tc := range cases {
		if got := validVIRegistration(tc.sub); got != tc.want {
			t.Errorf("validVIRegistration(%+v)=%v want %v", tc.sub, got, tc.want)
		}
	}
}

func TestMarketWideVIFrameRoutesByReferenceCode(t *testing.T) {
	body := map[string]any{"shcode": "000000000", "ref_shcode": "258610"}
	header := map[string]any{"tr_key": marketWideVIKey}
	for _, trCd := range []string{nxtViTR, unifiedViTR} {
		if got := codeFromFrame(trCd, header, body); got != "258610" {
			t.Errorf("codeFromFrame(%s)=%q want ref_shcode", trCd, got)
		}
		if got := codeFromFrame(trCd, header, map[string]any{"shcode": "000000000"}); got != "" {
			t.Errorf("codeFromFrame(%s)=%q without ref_shcode; market key must not route", trCd, got)
		}
	}
}

func TestNormalizeVI(t *testing.T) {
	active := normalizeVI("005930", "kospi", map[string]any{
		"vi_gubun": "1", "vi_trgprice": "70000", "svi_recprice": "63636", "time": "091530",
	}, "unified")
	if active["active"] != "true" || active["vi_kind"] != "정적" {
		t.Errorf("static VI activation wrong: %+v", active)
	}
	if active["trg_price"] != "70000" || active["static_ref"] != "63636" {
		t.Errorf("VI prices not mapped: %+v", active)
	}
	release := normalizeVI("005930", "kospi", map[string]any{"vi_gubun": "0"}, "unified")
	if release["active"] != "false" {
		t.Errorf("VI release should be inactive: %+v", release)
	}

	// 통합(UVI) frame: per-exchange fields, KRX side active, NXT side empty/zero.
	unified := normalizeVI("262260", "kosdaq", map[string]any{
		"krx_vi_gubun": "1", "krx_vi_trgprice": "3480", "krx_svi_recprice": "3160",
		"krx_dvi_recprice": "0", "krx_time": "112842",
		"nxt_vi_gubun": "", "nxt_vi_trgprice": "0", "nxt_svi_recprice": "0",
		"nxt_dvi_recprice": "0", "nxt_time": "",
	}, "unified")
	if unified["active"] != "true" || unified["vi_kind"] != "정적" {
		t.Errorf("unified KRX VI activation wrong: %+v", unified)
	}
	if unified["trg_price"] != "3480" || unified["static_ref"] != "3160" {
		t.Errorf("unified VI should pick KRX venue prices: %+v", unified)
	}
}

func TestNormalizeMarketStatus(t *testing.T) {
	interp := MarketStatusInterp{
		sidecar:        map[string]bool{"S1": true},
		circuitRelease: map[string]bool{"C9": true},
	}
	sc := normalizeMarketStatus(map[string]any{"jangubun": "1", "jstatus": "S1"}, interp)
	if sc["market"] != "kospi" || sc["sidecar"] != "on" {
		t.Errorf("sidecar activation wrong: %+v", sc)
	}
	if _, ok := sc["circuit"]; ok {
		t.Errorf("circuit should be unset for sidecar frame: %+v", sc)
	}
	cb := normalizeMarketStatus(map[string]any{"jangubun": "2", "jstatus": "C9"}, interp)
	if cb["market"] != "kosdaq" || cb["circuit"] != "off" {
		t.Errorf("circuit release wrong: %+v", cb)
	}
	// Unknown jstatus → raw preserved, no false alarm.
	none := normalizeMarketStatus(map[string]any{"jangubun": "X", "jstatus": "21"}, interp)
	if none["jstatus"] != "21" {
		t.Errorf("raw jstatus not preserved: %+v", none)
	}
	if _, ok := none["sidecar"]; ok {
		t.Errorf("unknown code should not set sidecar: %+v", none)
	}
}
