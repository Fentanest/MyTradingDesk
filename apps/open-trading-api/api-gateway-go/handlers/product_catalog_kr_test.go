package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestKRBondStoreReadOnlyMtimeReloadAndMissing(t *testing.T) {
	root := t.TempDir()
	store := newKRBondStore(root)

	if rows, collected := store.load(); collected || len(rows) != 0 {
		t.Fatalf("missing bonds.json must report uncollected: collected=%v rows=%#v", collected, rows)
	}
	if _, found := store.find("KR2033022D33"); found {
		t.Fatal("missing bonds.json must not match")
	}

	path := filepath.Join(root, "shared", "catalog", "kr", "bonds.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	first, _ := json.Marshal([]DomesticBondMaster{
		{Code: "kr2033022d33", Name: "국고01125-3909(19-6)", ListedDate: "20190910", IssueDate: "20190910", MaturityDate: "20390910"},
	})
	if err := os.WriteFile(path, first, 0o640); err != nil {
		t.Fatal(err)
	}

	rows, collected := store.load()
	if !collected || len(rows) != 1 || rows[0].Code != "KR2033022D33" {
		t.Fatalf("first load=%v %#v", collected, rows)
	}
	foundRow, found := store.find("kr2033022d33")
	if !found || foundRow.Name != "국고01125-3909(19-6)" {
		t.Fatalf("find=%v %#v", found, foundRow)
	}

	second, _ := json.Marshal([]DomesticBondMaster{
		{Code: "KR2033022D33", Name: "국고01125-3909(19-6)"},
		{Code: "KR6005931D31", Name: "삼성전자회사채100"},
	})
	if err := os.WriteFile(path, second, 0o640); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}

	rows, collected = store.load()
	if !collected || len(rows) != 2 {
		t.Fatalf("reloaded=%v %#v", collected, rows)
	}
}

func TestKRFOStoreReadOnlyMtimeReloadAndStandardCodeLookup(t *testing.T) {
	root := t.TempDir()
	store := newKRFOStore(root)

	if rows, collected := store.load(); collected || len(rows) != 0 {
		t.Fatalf("missing domestic-fo.json must report uncollected: collected=%v rows=%#v", collected, rows)
	}

	path := filepath.Join(root, "shared", "catalog", "kr", "domestic-fo.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]DomesticFOMaster{
		{Code: "101w09", StandardCode: "KR4101W90001", Name: "코스피200 F 202609", FOSubtype: "domestic_index_future", ContractMonthCode: "1", UnderlyingName: "코스피200"},
		{Code: "201W09440", StandardCode: "KR4201W94401", Name: "코스피200 C 202609 440.0", FOSubtype: "domestic_index_option", OptionType: "call", StrikePrice: "440.00"},
	})
	if err := os.WriteFile(path, raw, 0o640); err != nil {
		t.Fatal(err)
	}

	rows, collected := store.load()
	if !collected || len(rows) != 2 {
		t.Fatalf("load=%v %#v", collected, rows)
	}
	if row, ok := store.find("101W09"); !ok || row.FOSubtype != "domestic_index_future" || krFOProductLabel(row) != "선물" {
		t.Fatalf("short code lookup=%v %#v", ok, row)
	}
	if row, ok := store.find("KR4201W94401"); !ok || row.Code != "201W09440" || krFOProductLabel(row) != "옵션" {
		t.Fatalf("standard code lookup=%v %#v", ok, row)
	}
}

func TestKRELWStoreReadOnlyMtimeReloadAndStandardCodeLookup(t *testing.T) {
	root := t.TempDir()
	store := newKRELWStore(root)

	if rows, collected := store.load(); collected || len(rows) != 0 {
		t.Fatalf("missing elw.json must report uncollected: collected=%v rows=%#v", collected, rows)
	}
	if _, ok := store.find("57JBHH"); ok {
		t.Fatal("find on uncollected catalog must miss")
	}

	path := filepath.Join(root, "shared", "catalog", "kr", "elw.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	write := func(rows []DomesticELWMaster) {
		raw, _ := json.Marshal(rows)
		if err := os.WriteFile(path, raw, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	write([]DomesticELWMaster{
		{Code: "57jbhh", StandardCode: "kra57jbhh000", Name: " 한국투자 삼성전자 콜 ", OptionClassCode: "2", KOBarrier: "70000.00", UnderlyingCodes: []string{"005930"}, IssuerName: "한국투자증권", RightType: "c"},
		{Code: "58J297", StandardCode: "KRA58J297000", Name: "바스켓 풋", IsBasket: true, UnderlyingCodes: []string{"005930", "000660"}, RightType: "P"},
		{Code: "", Name: "코드 없음"},
	})
	rows, collected := store.load()
	if !collected || len(rows) != 2 {
		t.Fatalf("load=%v %#v", collected, rows)
	}
	if row, ok := store.find("57JBHH"); !ok || row.Code != "57JBHH" || row.Name != "한국투자 삼성전자 콜" || row.RightType != "C" || row.OptionClassCode != "2" {
		t.Fatalf("short code lookup=%v %#v", ok, row)
	}
	if row, ok := store.find("KRA57JBHH000"); !ok || row.Code != "57JBHH" {
		t.Fatalf("standard code lookup=%v %#v", ok, row)
	}

	// mtime change reloads the catalog.
	write([]DomesticELWMaster{{Code: "58J297", Name: "바스켓 풋"}})
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	if rows, collected := store.load(); !collected || len(rows) != 1 {
		t.Fatalf("reloaded=%v %#v", collected, rows)
	}
	if _, ok := store.find("57JBHH"); ok {
		t.Fatal("removed row must disappear after reload")
	}
}
