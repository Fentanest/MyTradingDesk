package main

// L2 WTS #9: the gateway records desk expected-execution codes in
// desk-auction-demand.json, but only the LS YS3/YK3/UYS path consumed it. On a
// KIS 국장 shard the KIS quote stream (H0STASP0/H0UNASP0) also carries the
// auction fields, so the demand must reach the KIS plan and be released when the
// call-auction window closes. These are the end-to-end planning proofs.
import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeAuctionDemand(t *testing.T, path string, entries map[string]time.Time) {
	t.Helper()
	raw, err := json.Marshal(struct {
		SchemaVersion int                  `json:"schema_version"`
		Entries       map[string]time.Time `json:"entries"`
	}{1, entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func auctionDemandSession(now time.Time, start, end time.Time) SessionState {
	w := auctionWindow{KrxOpeningAuction, start, end}
	return SessionState{
		CalendarState:     "KnownOpen",
		MarketTradingDate: now.In(kstZone).Format("20060102"),
		KrxPhase:          KrxOpeningAuction,
		AuctionWindows:    map[string][]auctionWindow{"krx": {w}, "unified": {w}},
	}
}

func plannedTRKeys(rows []plannedRegistration) map[Sub]bool {
	out := map[Sub]bool{}
	for _, row := range rows {
		out[row.Sub] = true
	}
	return out
}

// The file → inputs → KIS plan → release path: only krx/unified entries inside
// the current window are planned as KIS orderbooks; nxt and non-domestic entries
// never are, the LS shard gets nothing, and a window end/expiry releases them.
func TestKISAuctionDemandPlansWindowBookAndReleases(t *testing.T) {
	now := time.Now()
	root := t.TempDir()
	cfg := Config{Subscribe: []string{"trade", "quote"}, FeedMode: "krx", AuctionIndication: true,
		DeskDemandPath: filepath.Join(root, "desk-orderbook-demand.json")}
	until := now.Add(time.Minute)
	demandPath := filepath.Join(root, "desk-auction-demand.json")
	writeAuctionDemand(t, demandPath, map[string]time.Time{
		"kr:000660|krx":     until,
		"kr:000660|unified": until,
		"kr:000660|nxt":     until,
		"us:AAPL|krx":       until,
	})
	master := []Symbol{krSymbol("000660"), krSymbol("005930")}
	ls := NewShard(0, cfg, "fixture-token", nil, nil, nil, true)
	ls.keyID = orderKeyID
	kis := NewKISShard(1, cfg, kisKey{ID: kisOrderKeyID, Active: true}, nil, nil, nil, nil, nil)
	feed := newFeed(cfg, nil, kstZone)
	shards := []*Shard{ls, kis}
	feed.shards.Store(&shards)
	feed.demand.lookup = newDemandLookup(master, nil)
	feed.session.Store(auctionDemandSession(now, now.Add(-10*time.Minute), now.Add(10*time.Minute)))

	in := feed.readDemandInputs(true)
	if len(in.auction) != 2 || in.auction["kr:000660|krx"].IsZero() || in.auction["kr:000660|unified"].IsZero() {
		t.Fatalf("auction inputs=%v", in.auction)
	}
	feed.applyRealtimeDemand(shards, in)
	got := plannedTRKeys(kis.planned)
	if len(got) != 2 || !got[Sub{kisKRXQuoteTR, "000660"}] || !got[Sub{kisDomesticQuoteTR, "000660"}] {
		t.Fatalf("KIS rows=%v", got)
	}
	if len(ls.planned) != 0 {
		t.Fatalf("LS carried the KIS auction demand: %+v", ls.planned)
	}
	if overflow := feed.demandStatus()["demand_overflow_tuples"]; overflow != "[]" {
		t.Fatalf("best-effort auction demand raised overflow: %s", overflow)
	}

	// A TTL renewal with the same identities must not change the signature
	// (no replan).
	writeAuctionDemand(t, demandPath, map[string]time.Time{
		"kr:000660|krx":     until.Add(time.Minute),
		"kr:000660|unified": until.Add(time.Minute),
	})
	if renewed := feed.readDemandInputs(true); renewed.signature() != in.signature() {
		t.Fatal("TTL renewal re-planned an unchanged auction demand")
	}
	// An expired entry disappears from the demand.
	writeAuctionDemand(t, demandPath, map[string]time.Time{
		"kr:000660|krx": now.Add(-time.Second), "kr:000660|unified": until,
	})
	if expired := feed.readDemandInputs(true); len(expired.auction) != 1 || expired.auction["kr:000660|unified"].IsZero() {
		t.Fatalf("expired entry retained: %v", expired.auction)
	}

	// 09:00: the window ends exactly at now, so the signature drops the demand
	// and the planner releases the KIS books.
	writeAuctionDemand(t, demandPath, map[string]time.Time{
		"kr:000660|krx": until, "kr:000660|unified": until,
	})
	feed.session.Store(auctionDemandSession(now, now.Add(-10*time.Minute), now))
	outside := feed.readDemandInputs(true)
	if len(outside.auction) != 0 || outside.signature() == in.signature() {
		t.Fatalf("window end kept the auction demand: %v", outside.auction)
	}
	feed.applyRealtimeDemand(shards, outside)
	if len(kis.planned) != 0 || len(ls.planned) != 0 {
		t.Fatalf("window end did not release: kis=%+v ls=%+v", kis.planned, ls.planned)
	}
}

// Planner rules: an existing desk book on the same KIS Sub costs no extra slot,
// an LS-only plan ignores the demand entirely, budget saturation skips only
// tierDeskAuction, and the 5-entry cap holds.
func TestKISAuctionDemandPlannerDedupBudgetAndCap(t *testing.T) {
	exp := time.Now().Add(time.Minute)
	lookup := newDemandLookup([]Symbol{krSymbol("000660")}, nil)
	lsSpec, kisSpec := sessionSpec{Key: "ls:0", Budget: 200}, sessionSpec{Key: "kis:0", Provider: providerKIS, Budget: 40}
	deskOnly := planRealtimeRegistrations(lookup,
		demandInputs{desk: map[string]time.Time{"kr:000660": exp}},
		[]string{"trade", "quote"}, "krx", 0, []sessionSpec{lsSpec, kisSpec})
	withAuction := planRealtimeRegistrations(lookup,
		demandInputs{desk: map[string]time.Time{"kr:000660": exp},
			auction: map[string]time.Time{"kr:000660|krx": exp}},
		[]string{"trade", "quote"}, "krx", 0, []sessionSpec{lsSpec, kisSpec})
	books := 0
	for _, row := range withAuction.Sessions[1].Rows {
		if row.Sub.TrCd == kisKRXQuoteTR {
			books++
		}
	}
	if len(deskOnly.Sessions[1].Rows) != len(withAuction.Sessions[1].Rows) ||
		deskOnly.Sessions[1].Registrations != withAuction.Sessions[1].Registrations || books != 1 {
		t.Fatalf("duplicate desk book consumed a slot: desk=%+v auction=%+v", deskOnly.Sessions[1], withAuction.Sessions[1])
	}
	lsOnly := planRealtimeRegistrations(lookup,
		demandInputs{auction: map[string]time.Time{"kr:000660|krx": exp}},
		[]string{"trade", "quote"}, "krx", 0, []sessionSpec{lsSpec})
	if len(lsOnly.Sessions[0].Rows) != 0 || len(lsOnly.OverflowTuples) != 0 || len(lsOnly.Overflow) != 0 {
		t.Fatalf("LS-only plan processed KIS auction demand: %+v", lsOnly)
	}

	// Two dry rows fill a budget of 2; the auction entries must not displace
	// them nor raise overflow.
	full := newDemandLookup([]Symbol{krSymbol("000001"), krSymbol("000002"), krSymbol("000003")}, nil)
	saturated := planRealtimeRegistrations(full,
		demandInputs{
			v2: []demandRow{
				{ID: "kr:000001", Entry: "000001", Tuple: demandTuple{Market: "kr", Symbol: "000001", Session: "j", Tier: tierDryRequired}},
				{ID: "kr:000002", Entry: "000002", Tuple: demandTuple{Market: "kr", Symbol: "000002", Session: "j", Tier: tierDryRequired}},
			},
			auction: map[string]time.Time{"kr:000003|krx": exp, "kr:000003|unified": exp},
		},
		[]string{"trade", "quote"}, "krx", 0,
		[]sessionSpec{lsSpec, {Key: "kis:0", Provider: providerKIS, Budget: 2}})
	if len(saturated.Sessions[1].Rows) != 2 || len(saturated.OverflowTuples) != 0 || len(saturated.Overflow) != 0 {
		t.Fatalf("saturated KIS did not keep live/dry and skip auction silently: %+v", saturated)
	}
	for _, row := range saturated.Sessions[1].Rows {
		if row.Demand.Tier == tierDeskAuction {
			t.Fatalf("auction displaced a higher tier: %+v", row)
		}
	}

	var codes []Symbol
	auction := map[string]time.Time{}
	for i := 1; i <= auctionSlots+1; i++ {
		code := fmt.Sprintf("%06d", 10+i)
		codes = append(codes, krSymbol(code))
		auction["kr:"+code+"|krx"] = exp
	}
	capped := planRealtimeRegistrations(newDemandLookup(codes, nil), demandInputs{auction: auction},
		[]string{"trade", "quote"}, "krx", 0, []sessionSpec{lsSpec, kisSpec})
	if len(capped.Sessions[1].Rows) != auctionSlots {
		t.Fatalf("auction cap=%d want %d", len(capped.Sessions[1].Rows), auctionSlots)
	}
	for _, row := range capped.Sessions[1].Rows {
		if row.Sub.TrCd != kisKRXQuoteTR {
			t.Fatalf("unexpected auction TR %s", row.Sub.TrCd)
		}
	}
}
