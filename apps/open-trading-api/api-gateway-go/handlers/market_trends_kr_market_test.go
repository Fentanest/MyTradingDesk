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
