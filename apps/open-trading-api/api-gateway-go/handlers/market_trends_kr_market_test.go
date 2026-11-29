package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDomesticTrendExchangeFromMasterNeverGuessesKospi(t *testing.T) {
	root := t.TempDir()
	store := &symbolStore{root: root}
	raw, _ := json.Marshal([]Symbol{
		{Code: "005930", Name: "삼성전자", Market: "KOSPI"},
		{Code: "247540", Name: "에코프로비엠", Market: "KOSDAQ"},
	})
	if err := os.MkdirAll(filepath.Dir(store.path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.path(), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	r := &MarketTrendRecorder{deps: &Deps{DataRoot: root}}
	got := r.normalizeDomestic([]DomesticTrendWatchlistEntry{
		{Code: "247540", Name: "에코프로비엠"},
		{Code: "005930", Name: "삼성전자", Exchange: "garbage"},
		{Code: "000660", Name: "마스터 밖 저장값", Exchange: "kosdaq"},
		{Code: "999999", Name: "마스터 밖"},
	})
	want := map[string][2]string{
		"A005930": {"kospi", "KOSPI"},
		"A247540": {"kosdaq", "KOSDAQ"},
		"A999999": {"", ""},
		"A000660": {"kosdaq", "KOSDAQ"},
	}
	if len(got) != 4 {
		t.Fatalf("entries=%d", len(got))
	}
	for _, e := range got {
		w := want[e.Code]
		if e.Exchange != w[0] || e.ExchangeName != w[1] {
			t.Fatalf("%s exchange=%q name=%q want %v", e.Code, e.Exchange, e.ExchangeName, w)
		}
	}
	if normalizeSymbol(Symbol{Code: "1", Market: ""})["exchange"] != "" {
		t.Fatal("unknown symbol market must stay empty")
	}
}

func TestTrendEntriesShareDedupOrderAndPreserveWire(t *testing.T) {
	kr := normalizeDomesticTrendEntries([]DomesticTrendWatchlistEntry{
		{Code: " 247540 ", Name: " first ", Exchange: "kospi"},
		{Code: "A247540", Name: "duplicate"}, {Code: "005930"}, {Code: ""},
	}, func(code string) string {
		if code == "A247540" {
			return "kosdaq"
		}
		return ""
	})
	us := normalizeOverseasTrendEntries([]OverseasTrendWatchlistEntry{
		{Symbol: " ibm ", Name: " first ", Exchange: " nys ", Sector: " tech "},
		{Symbol: "IBM", Exchange: "NYS", Name: "duplicate"},
		{Symbol: "IBM", Exchange: "NAS"}, {Symbol: "", Exchange: "NAS"}, {Symbol: "AAPL"},
	})
	if len(kr) != 2 || kr[0].Code != "A005930" || kr[1].Name != "first" || kr[1].Exchange != "kosdaq" {
		t.Fatalf("KR: %+v", kr)
	}
	if len(us) != 2 || us[0].Exchange != "NAS" || us[1].Name != "first" || us[1].Sector != "tech" {
		t.Fatalf("US: %+v", us)
	}
	krWire, _ := json.Marshal(kr[1])
	usWire, _ := json.Marshal(us[1])
	if string(krWire) != `{"code":"A247540","name":"first","exchange":"kosdaq","exchange_name":"KOSDAQ"}` {
		t.Fatal(string(krWire))
	}
	if string(usWire) != `{"symbol":"IBM","name":"first","exchange":"NYS","sector":"tech"}` {
		t.Fatal(string(usWire))
	}
}

func TestDomesticTrendWatchlistVerificationUsesCurrentCatalog(t *testing.T) {
	root := t.TempDir()
	store := &symbolStore{root: root}
	raw, err := json.Marshal([]Symbol{
		{Code: "000050", Name: "경방"},
		{Code: "A0005D0", Name: "SOL 전고체배터리&실리콘음극재"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(store.path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.path(), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	entries := []DomesticTrendWatchlistEntry{
		{Code: "A000050", Name: "SOL 전고체배터리&실리콘음극재"},
		{Code: "A0005D0", Name: " sol  전고체배터리&실리콘음극재 "},
		{Code: "A999999", Name: "마스터 밖"},
		{Code: "A000050", Name: "경방"},
	}
	for i, row := range domesticTrendWatchlistRows(root, entries) {
		want := i == 1 || i == 3
		if row.SymbolVerified != want || row.DomesticTrendWatchlistEntry != entries[i] {
			t.Fatalf("row %d = %#v, want saved values and verified=%v", i, row, want)
		}
	}
	if err := os.Remove(store.path()); err != nil {
		t.Fatal(err)
	}
	for _, row := range domesticTrendWatchlistRows(root, entries) {
		if row.SymbolVerified {
			t.Fatalf("unavailable catalog verified %#v", row)
		}
	}
}
