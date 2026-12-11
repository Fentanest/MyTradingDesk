package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeUSFO(t *testing.T, store *usFOStore, raw []byte, mtimeOffset time.Duration) {
	t.Helper()
	path := store.path()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o640); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Add(mtimeOffset)
	if err := os.Chtimes(path, ts, ts); err != nil {
		t.Fatal(err)
	}
}

func TestProductCatalogUSFOMissingAndLoadAndFind(t *testing.T) {
	store := newUSFOStore(t.TempDir())
	if rows, ok := store.load(); ok || len(rows) != 0 {
		t.Fatalf("missing must be uncollected: %v %#v", ok, rows)
	}
	if _, found := store.find("NQZ26"); found {
		t.Fatal("missing catalog must not match")
	}
	raw, _ := json.Marshal([]OverseasFOMaster{{Symbol: "nqz26", Name: " E-mini NASDAQ "}, {Symbol: " "}})
	writeUSFO(t, store, raw, 0)
	rows, ok := store.load()
	if !ok || len(rows) != 1 || rows[0].Symbol != "NQZ26" || rows[0].Name != "E-mini NASDAQ" {
		t.Fatalf("load=%v %#v", ok, rows)
	}
	if row, found := store.find(" nqZ26 "); !found || row.Symbol != "NQZ26" {
		t.Fatalf("case-insensitive find failed: %v %#v", found, row)
	}
}

func TestProductCatalogUSFOMtimeCacheReloadAndDelete(t *testing.T) {
	store := newUSFOStore(t.TempDir())
	first, _ := json.Marshal([]OverseasFOMaster{{Symbol: "NQZ26"}})
	writeUSFO(t, store, first, 0)
	if rows, _ := store.load(); len(rows) != 1 {
		t.Fatalf("first=%#v", rows)
	}
	// Same mtime, different bytes: cache hit must keep the old rows.
	info, _ := os.Stat(store.path())
	second, _ := json.Marshal([]OverseasFOMaster{{Symbol: "NQZ26"}, {Symbol: "ESZ26"}})
	if err := os.WriteFile(store.path(), second, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(store.path(), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if rows, _ := store.load(); len(rows) != 1 {
		t.Fatalf("cache hit expected, got %#v", rows)
	}
	writeUSFO(t, store, second, 2*time.Second)
	if rows, _ := store.load(); len(rows) != 2 {
		t.Fatalf("reload expected, got %#v", rows)
	}
	if err := os.Remove(store.path()); err != nil {
		t.Fatal(err)
	}
	if rows, ok := store.load(); ok || rows != nil {
		t.Fatalf("delete must clear cache: %v %#v", ok, rows)
	}
	if _, found := store.find("NQZ26"); found {
		t.Fatal("deleted catalog must not match")
	}
}

func TestProductCatalogUSFOEmptyAndCorrupt(t *testing.T) {
	store := newUSFOStore(t.TempDir())
	writeUSFO(t, store, []byte("[]"), 0)
	if rows, ok := store.load(); ok || len(rows) != 0 {
		t.Fatalf("empty array must be uncollected: %v %#v", ok, rows)
	}
	good, _ := json.Marshal([]OverseasFOMaster{{Symbol: "ESZ26"}})
	writeUSFO(t, store, good, time.Second)
	store.load()
	writeUSFO(t, store, []byte("{not json"), 3*time.Second)
	rows, ok := store.load()
	if !ok || len(rows) != 1 || rows[0].Symbol != "ESZ26" {
		t.Fatalf("corrupt json must keep last good cache: %v %#v", ok, rows)
	}
}

// Rust us_fo_master.rs serializes exactly these 18 snake_case keys.
func TestProductCatalogUSFORustSchemaRoundTrip(t *testing.T) {
	const rustJSON = `[{"symbol":"NQZ26","name":"n","underlying_code":"NQ","underlying_name":"un","exchange":"CME","exchange_name":"en","currency":"USD","tick_size":"0.25","tick_value":"5","multiplier":"20","contract_year":"2026","contract_month":"12","settlement_price":"1","trade_start_kst":"080000","trade_end_kst":"065900","initial_margin":"1000","maintenance_margin":"900","seq_no":7}]`
	store := newUSFOStore(t.TempDir())
	writeUSFO(t, store, []byte(rustJSON), 0)
	row, found := store.find("nqz26")
	if !found {
		t.Fatal("row not found")
	}
	want := OverseasFOMaster{
		Symbol: "NQZ26", Name: "n", UnderlyingCode: "NQ", UnderlyingName: "un", Exchange: "CME",
		ExchangeName: "en", Currency: "USD", TickSize: "0.25", TickValue: "5", Multiplier: "20",
		ContractYear: "2026", ContractMonth: "12", SettlementPrice: "1", TradeStartKST: "080000",
		TradeEndKST: "065900", InitialMargin: "1000", MaintenanceMargin: "900", SeqNo: 7,
	}
	if row != want {
		t.Fatalf("round trip mismatch:\n got %#v\nwant %#v", row, want)
	}
	out, _ := json.Marshal(row)
	var keys map[string]any
	_ = json.Unmarshal(out, &keys)
	if len(keys) != 18 {
		t.Fatalf("expected 18 keys, got %d", len(keys))
	}
}
