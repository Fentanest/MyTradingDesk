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
	w := auctionWindow{Phase: KrxOpeningAuction, Start: start, End: end}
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
// The demand clock is pinned to 08:53 KST so the calendar date cannot flake at
// midnight.
func TestKISAuctionDemandPlansWindowBookAndReleases(t *testing.T) {
	now := time.Date(2026, 12, 8, 8, 53, 0, 0, kstZone)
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

	in := feed.readDemandInputsAt(true, now)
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
	if renewed := feed.readDemandInputsAt(true, now); renewed.signature() != in.signature() {
		t.Fatal("TTL renewal re-planned an unchanged auction demand")
	}
	// An expired entry disappears from the demand.
	writeAuctionDemand(t, demandPath, map[string]time.Time{
		"kr:000660|krx": now.Add(-time.Second), "kr:000660|unified": until,
	})
	if expired := feed.readDemandInputsAt(true, now); len(expired.auction) != 1 || expired.auction["kr:000660|unified"].IsZero() {
		t.Fatalf("expired entry retained: %v", expired.auction)
	}

	// 09:00: the window ends exactly at now, so the signature drops the demand
	// and the planner releases the KIS books.
	writeAuctionDemand(t, demandPath, map[string]time.Time{
		"kr:000660|krx": until, "kr:000660|unified": until,
	})
	feed.session.Store(auctionDemandSession(now, now.Add(-10*time.Minute), now))
	outside := feed.readDemandInputsAt(true, now)
	if len(outside.auction) != 0 || outside.signature() == in.signature() {
		t.Fatalf("window end kept the auction demand: %v", outside.auction)
	}
	feed.applyRealtimeDemand(shards, outside)
	if len(kis.planned) != 0 || len(ls.planned) != 0 {
		t.Fatalf("window end did not release: kis=%+v ls=%+v", kis.planned, ls.planned)
	}
}

// The signature follows the planned top-5 selection: renewing a selected entry
// keeps it unchanged, but a sixth entry overtaking a selected one re-plans.
func TestKISAuctionSignatureTracksTopFiveSelection(t *testing.T) {
	base := time.Date(2026, 12, 8, 8, 53, 0, 0, kstZone)
	demand := map[string]time.Time{}
	for i := 1; i <= auctionSlots+1; i++ {
		until := base.Add(10 * time.Minute)
		if i == auctionSlots+1 {
			until = base.Add(time.Minute)
		}
		demand[fmt.Sprintf("kr:%06d|krx", i)] = until
	}
	in := demandInputs{auction: demand}
	signature := in.signature()
	demand["kr:000001|krx"] = base.Add(11 * time.Minute) // still selected
	if in.signature() != signature {
		t.Fatal("renewing a selected entry re-planned the auction demand")
	}
	demand["kr:000006|krx"] = base.Add(10*time.Minute + 30*time.Second) // overtakes 000005
	if in.signature() == signature {
		t.Fatal("replacing a selected entry did not change the signature")
	}
	demand["kr:000006|krx"] = base.Add(time.Minute) // back below the selection
	if in.signature() != signature {
		t.Fatal("the signature is not stable across the same selection")
	}
}

// Planner rules: an existing desk book on the same KIS Sub costs no extra slot,
// an LS-only plan ignores the demand entirely, all four ordinary tiers keep
// their KIS slots when the budget is full (including the reserved desk book),
// and only tierDeskAuction is skipped silently. The 5-entry cap holds.
func TestKISAuctionDemandPlannerDedupBudgetAndCap(t *testing.T) {
	exp := time.Date(2026, 12, 8, 8, 53, 0, 0, kstZone).Add(time.Minute)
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

	// live(2) + dry(1) + desk trade(1) + desk reserved book(1) + watchlist(3)
	// exactly fills a 7-slot normal budget; the auction entries must stay out.
	full := newDemandLookup([]Symbol{
		krSymbol("000001"), krSymbol("000002"), krSymbol("000003"), krSymbol("000004"),
		krSymbol("000005"), krSymbol("000006"),
	}, nil)
	const budget = 7
	saturated := planRealtimeRegistrations(full,
		demandInputs{
			v2: []demandRow{
				{ID: "kr:000001", Entry: "000001", Tuple: demandTuple{Market: "kr", Symbol: "000001", Session: "j", Tier: tierLiveRequired}, OrderbookAxes: []string{"krx"}},
				{ID: "kr:000002", Entry: "000002", Tuple: demandTuple{Market: "kr", Symbol: "000002", Session: "j", Tier: tierDryRequired}},
			},
			watchDomestic: []string{"000003"},
			activeAxes:    []string{"krx"},
			leases: []deskDemandLease{
				{Market: "kr", Axis: "krx", Selected: "000004", Orderbook: true},
			},
			auction: map[string]time.Time{"kr:000005|krx": exp, "kr:000006|unified": exp},
		},
		[]string{"trade", "quote"}, "krx", 0,
		[]sessionSpec{lsSpec, {Key: "kis:0", Provider: providerKIS, Budget: budget}})
	tiers := map[string]int{}
	for _, row := range saturated.Sessions[1].Rows {
		tiers[row.Demand.Tier]++
		if row.Demand.Tier == tierDeskAuction {
			t.Fatalf("auction displaced a higher tier: %+v", row)
		}
	}
	if tiers[tierLiveRequired] != 2 || tiers[tierDryRequired] != 1 || tiers[tierDeskSelected] != 2 || tiers[tierWatchlist] != 3 {
		t.Fatalf("a higher tier was displaced: %v", tiers)
	}
	registrations := saturated.Sessions[1].Registrations
	if registrations != budget+kisDeskOrderbookSlots || registrations > saturated.Sessions[1].Spec.Budget+kisDeskOrderbookSlots ||
		registrations > kisSessionSubscriptionCap {
		t.Fatalf("KIS registrations=%d budget=%d reserved=%d cap=%d",
			registrations, budget, kisDeskOrderbookSlots, kisSessionSubscriptionCap)
	}
	if len(saturated.OverflowTuples) != 0 || len(saturated.Overflow) != 0 {
		t.Fatalf("skipped auction demand raised overflow: %+v", saturated)
	}
	if saturated.Wanted != 4 {
		t.Fatalf("skipped auction rows inflated wanted=%d, subscribed symbols=%d", saturated.Wanted, len(saturated.Symbols))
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
	if capped.Wanted != auctionSlots {
		t.Fatalf("wanted=%d, only placed auction rows may count", capped.Wanted)
	}
}
