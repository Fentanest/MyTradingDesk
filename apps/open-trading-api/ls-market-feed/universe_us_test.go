package main

import (
	"os"
	"path/filepath"
	"testing"
)

// writeManifest lays down a us-symbols.json shaped like the core-engine collector's.
func writeManifest(t *testing.T, body string) string {
	t.Helper()
	root := t.TempDir()
	path := USManifestPath(root)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return path
}

const manifestSample = `[
 {"symbol":"AAPL","exchcd":"82","exchange":"NAS","security_type":"2","name_en":"APPLE INC","active":false,"source":["master"]},
 {"symbol":"SPY","exchcd":"81","exchange":"AMS","security_type":"3","name_en":"SPDR S&P 500 ETF","active":true,"source":["master","feed"]},
 {"symbol":"A","exchcd":"81","exchange":"NYS","security_type":"2","name_en":"AGILENT TECHNOLOGIES INC"}
]`

func TestLoadUSManifestSymbols(t *testing.T) {
	path := writeManifest(t, manifestSample)
	got, err := LoadUSManifestSymbols(path, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("want 3 symbols, got %d", len(got))
	}
	// tr_key 는 exchcd(2자) + 티커를 18자로 패딩한다(GSC/GSH 요청 명세).
	if got[0].RealtimeKey != padRight("82AAPL", 18) {
		t.Fatalf("AAPL tr_key = %q", got[0].RealtimeKey)
	}
	if got[0].TradeTR != overseasTradeTR || got[0].QuoteTR != overseasQuoteTR {
		t.Fatalf("AAPL TRs = %q/%q", got[0].TradeTR, got[0].QuoteTR)
	}
	if got[0].Market != "us-nasdaq" || got[1].Market != "us-amex" || got[2].Market != "us-nyse" {
		t.Fatalf("markets = %q/%q/%q", got[0].Market, got[1].Market, got[2].Market)
	}
	// 미장 종목에는 VI 가 없다 — kinds 에 vi 가 있어도 등록에서 빠져야 한다.
	subs := SubscriptionsFor(got[0], []string{"trade", "quote"}, "unified")
	if len(subs) != 2 {
		t.Fatalf("want trade+quote only, got %+v", subs)
	}
}

// ETF 를 빼고 싶을 때만 좁힌다. 기본은 전부다(모듈 주석: 데스크가 이미 QQQ/SPY 를
// 구독 중이라 ETF 제외는 지금 되던 것을 깨뜨린다).
func TestLoadUSManifestSecurityTypeFilter(t *testing.T) {
	path := writeManifest(t, manifestSample)
	got, err := LoadUSManifestSymbols(path, usSecurityTypeSet([]string{"2"}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 (ETP dropped), got %d", len(got))
	}
	for _, s := range got {
		if s.Shcode == "SPY" {
			t.Fatalf("security_type 3 should have been filtered")
		}
	}
}

// 빈 설정이 "아무것도 통과 못 함"이 되면 오타 한 번에 유니버스가 조용히 사라진다.
func TestUSSecurityTypeSetEmptyMeansAll(t *testing.T) {
	if got := usSecurityTypeSet(nil); got != nil {
		t.Fatalf("empty config must mean all, got %v", got)
	}
	if got := usSecurityTypeSet([]string{"", "  "}); got != nil {
		t.Fatalf("blank-only config must mean all, got %v", got)
	}
}

// tr_key 는 18자에 exchcd 2자 + 티커가 들어간다. 넘치는 티커는 등록 ack 를 받고도
// (§12: ack 는 tr_key 를 검증하지 않는다) 틱이 영영 오지 않으므로 여기서 자른다.
func TestLoadUSManifestSkipsUnusableRows(t *testing.T) {
	path := writeManifest(t, `[
	 {"symbol":"OK","exchcd":"82","exchange":"NAS","security_type":"2"},
	 {"symbol":"","exchcd":"82","exchange":"NAS","security_type":"2"},
	 {"symbol":"WAYTOOLONGTICKERHERE","exchcd":"82","exchange":"NAS","security_type":"2"},
	 {"symbol":"NOAXIS","exchcd":"","exchange":"NAS","security_type":"2"},
	 {"symbol":"BADCD","exchcd":"99","exchange":"NAS","security_type":"2"}
	]`)
	got, err := LoadUSManifestSymbols(path, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got) != 1 || got[0].Shcode != "OK" {
		t.Fatalf("want only OK, got %+v", got)
	}
}

// 파일이 없으면 에러다 — 호출자가 명시 목록으로 계속 가게 하려면 조용히 빈 슬라이스를
// 주면 안 된다(빈 명단과 읽기 실패를 구분할 수 없게 된다).
func TestLoadUSManifestMissingFileErrors(t *testing.T) {
	if _, err := LoadUSManifestSymbols(filepath.Join(t.TempDir(), "nope.json"), nil); err == nil {
		t.Fatalf("missing manifest must error")
	}
}

func TestLoadUSManifestBrokenJSONErrors(t *testing.T) {
	path := writeManifest(t, `{"not":"an array"}`)
	if _, err := LoadUSManifestSymbols(path, nil); err == nil {
		t.Fatalf("broken manifest must error")
	}
}
