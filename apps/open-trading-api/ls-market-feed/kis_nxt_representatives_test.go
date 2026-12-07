package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// seedKISNXT gives a fixture an explicit NXT representative so the seven safety
// slots stay populated. Production fills this store from CTPF1002R lookups.
func seedKISNXT(e *kisEntryState, date, kospi, kosdaq string) *kisNXTRepresentatives {
	n := newKISNXTRepresentatives("")
	n.date = date
	n.codes = map[string]string{}
	if kospi != "" {
		n.codes["kospi"] = kospi
	}
	if kosdaq != "" {
		n.codes["kosdaq"] = kosdaq
	}
	e.nxt = n
	return n
}

func nxtBody(code, tradable, stop string) string {
	return fmt.Sprintf(`{"rt_cd":"0","output":{"pdno":%q,"cptt_trad_tr_psbl_yn":%q,"nxt_tr_stop_yn":%q}}`, code, tradable, stop)
}

// nxtLoopback serves the fixed CTPF1002R bridge path and counts calls.
func nxtLoopback(t *testing.T, respond func(code string) (int, string)) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/internal/wts-stock-info/CTPF1002R" || r.URL.Query().Get("PRDT_TYPE_CD") != "300" {
			http.Error(w, "unexpected path", http.StatusBadRequest)
			return
		}
		status, body := respond(r.URL.Query().Get("PDNO"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func nxtTestShard(t *testing.T, candidates map[string][]string, date string, store *kisNXTRepresentatives) *Shard {
	t.Helper()
	bus, _ := observationTestBus(t, nil)
	s := NewKISShard(1, Config{FeedMode: "unified"}, kisKey{ID: kisOrderKeyID, Active: true}, nil, nil, nil, bus, nil)
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: date}
	}
	s.kis.entry = newKISEntryState(candidates)
	s.kis.entry.nxt = store
	s.resetKISEntry(s.kisBusinessDate())
	return s
}

func nxtHasSub(subs []Sub, tr, key string) bool {
	for _, sub := range subs {
		if sub.TrCd == tr && sub.TrKey == key {
			return true
		}
	}
	return false
}

func TestD506NXTRepresentativeSkipsKRXPlaceholder(t *testing.T) {
	responses := map[string][2]string{
		"000020": {"N", "N"},
		"000030": {"Y", "Y"},
		"000040": {"Y", "N"},
		"0001A0": {"N", "N"},
		"0001A1": {"Y", "Y"},
		"0001A2": {"Y", "N"},
	}
	server, _ := nxtLoopback(t, func(code string) (int, string) {
		resp, ok := responses[code]
		if !ok {
			return http.StatusBadGateway, ""
		}
		return http.StatusOK, nxtBody(code, resp[0], resp[1])
	})
	candidates := map[string][]string{
		"kospi":  {"000020", "000030", "000040"},
		"kosdaq": {"0001A0", "0001A1", "0001A2"},
	}
	store := newKISNXTRepresentatives(server.URL)
	if !store.refresh(context.Background(), "20261207", candidates) {
		t.Fatal("refresh selected no NXT representative")
	}
	if got := store.code("20261207", "kospi"); got != "000040" {
		t.Fatalf("kospi NXT representative = %q, want 000040", got)
	}
	if got := store.code("20261207", "kosdaq"); got != "0001A2" {
		t.Fatalf("kosdaq NXT representative = %q, want 0001A2", got)
	}

	s := nxtTestShard(t, candidates, "20261207", store)
	subs := s.kisSafetySubscriptions()
	for _, want := range []Sub{
		{"H0STMKO0", "000020"}, {"H0STMKO0", "0001A0"},
		{"H0NXMKO0", "000040"}, {"H0NXMKO0", "0001A2"},
		{"H0UNMKO0", "000040"}, {"H0UNMKO0", "0001A2"},
	} {
		if !nxtHasSub(subs, want.TrCd, want.TrKey) {
			t.Fatalf("missing NXT registration %+v in %+v", want, subs)
		}
	}
	if nxtHasSub(subs, "H0NXMKO0", "000020") {
		t.Fatal("NXT subscription reused the KRX placeholder 000020")
	}
}

func TestD506NXTLookupBounds(t *testing.T) {
	var candidates []string
	for i := 1; i <= 100; i++ {
		candidates = append(candidates, fmt.Sprintf("%06d", i))
	}
	server, calls := nxtLoopback(t, func(code string) (int, string) {
		return http.StatusOK, nxtBody(code, "N", "N")
	})
	store := newKISNXTRepresentatives(server.URL)
	if store.refresh(context.Background(), "20261207", map[string][]string{"kospi": candidates}) {
		t.Fatal("all-ineligible candidates produced a representative")
	}
	if got := calls.Load(); got > kisNXTCandidateLimit || got > kisNXTDailyLookups {
		t.Fatalf("one refresh issued %d CTPF1002R lookups (limit %d/%d)", got, kisNXTCandidateLimit, kisNXTDailyLookups)
	}
	if got := store.code("20261207", "kospi"); got != "" {
		t.Fatalf("unexpected representative %q", got)
	}
}

func TestD506NXTFailClosedKeepsKRX(t *testing.T) {
	for _, mode := range []string{"http_502", "bad_json", "empty_flags"} {
		t.Run(mode, func(t *testing.T) {
			server, _ := nxtLoopback(t, func(code string) (int, string) {
				if code == "035900" {
					return http.StatusOK, nxtBody(code, "Y", "N")
				}
				switch mode {
				case "http_502":
					return http.StatusBadGateway, ""
				case "bad_json":
					return http.StatusOK, `{"rt_cd":"0","output":`
				default:
					return http.StatusOK, `{"rt_cd":"0","output":{"pdno":"` + code + `","cptt_trad_tr_psbl_yn":"","nxt_tr_stop_yn":""}}`
				}
			})
			candidates := map[string][]string{"kospi": {"000020", "000030"}, "kosdaq": {"035900"}}
			store := newKISNXTRepresentatives(server.URL)
			store.refresh(context.Background(), "20261207", candidates)
			if got := store.code("20261207", "kospi"); got != "" {
				t.Fatalf("%s: failed market kept representative %q", mode, got)
			}
			if got := store.code("20261207", "kosdaq"); got != "035900" {
				t.Fatalf("%s: healthy market lost its representative: %q", mode, got)
			}
			s := nxtTestShard(t, candidates, "20261207", store)
			if rep := s.kis.entry.representativeLocked("nxt", "kospi"); rep != "" {
				t.Fatalf("%s: NXT kospi representative = %q, want fail closed", mode, rep)
			}
			if state := s.kis.entry.markets["nxt:kospi"]; state.State != "unconfirmed" || state.Reason != "master_representative_unavailable" {
				t.Fatalf("%s: NXT kospi state = %+v", mode, state)
			}
			if state := s.kis.entry.markets["krx:kospi"]; state.Reason == "master_representative_unavailable" {
				t.Fatalf("%s: NXT failure failed KRX closed: %+v", mode, state)
			}
			if !nxtHasSub(s.kisSafetySubscriptions(), "H0STMKO0", "000020") {
				t.Fatalf("%s: KRX representative registration lost", mode)
			}
		})
	}
}

func TestD506NXTCTPF1002RPdnoFormats(t *testing.T) {
	for _, got := range []string{"000040", "A000040", "00000A000040", "000000000040"} {
		if !kisCTPF1002RMatchesCode(got, "000040") {
			t.Fatalf("KIS pdno form %q for 000040 was rejected", got)
		}
	}
	for _, got := range []string{"", "0000400", "00000A999999", "999999"} {
		if kisCTPF1002RMatchesCode(got, "000040") {
			t.Fatalf("foreign/empty pdno %q was accepted", got)
		}
	}

	server, _ := nxtLoopback(t, func(code string) (int, string) {
		return http.StatusOK, fmt.Sprintf(
			`{"rt_cd":"0","output":{"pdno":"00000A%s","cptt_trad_tr_psbl_yn":"Y","nxt_tr_stop_yn":"N"}}`, code)
	})
	store := newKISNXTRepresentatives(server.URL)
	candidates := map[string][]string{"kospi": {"000040"}}
	if !store.refresh(context.Background(), "20261207", candidates) {
		t.Fatal("12-digit KIS pdno did not select a representative")
	}
	if got := store.code("20261207", "kospi"); got != "000040" {
		t.Fatalf("representative = %q, want 000040", got)
	}

	foreign, _ := nxtLoopback(t, func(string) (int, string) {
		return http.StatusOK, `{"rt_cd":"0","output":{"pdno":"00000A999999","cptt_trad_tr_psbl_yn":"Y","nxt_tr_stop_yn":"N"}}`
	})
	mismatch := newKISNXTRepresentatives(foreign.URL)
	if mismatch.refresh(context.Background(), "20261207", candidates) {
		t.Fatal("a foreign pdno was accepted as the requested representative")
	}
	if got := mismatch.code("20261207", "kospi"); got != "" {
		t.Fatalf("foreign pdno representative = %q, want fail closed", got)
	}
}

func TestD506NXTRefreshDoesNotHoldLockDuringHTTP(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		code := r.URL.Query().Get("PDNO")
		_, _ = io.WriteString(w, nxtBody(code, "Y", "N"))
	}))
	t.Cleanup(server.Close)

	store := newKISNXTRepresentatives(server.URL)
	done := make(chan bool, 1)
	go func() {
		done <- store.refresh(context.Background(), "20261207", map[string][]string{"kospi": {"000040"}})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh never issued its HTTP lookup")
	}

	// The HTTP response is still pending. Readers (WS frame/ACK and status) must
	// not wait on the store lock.
	readersDone := make(chan struct{})
	go func() {
		_ = store.code("20261207", "kospi")
		store.reject("20261207", "kospi", "000040")
		close(readersDone)
	}()
	select {
	case <-readersDone:
	case <-time.After(2 * time.Second):
		t.Fatal("code()/reject() blocked while an HTTP lookup was in flight")
	}

	close(release)
	select {
	case selected := <-done:
		if !selected {
			t.Fatal("refresh did not select after the response")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("refresh did not finish")
	}
}

func TestD506PrepareRegistrationClearsUnavailableReason(t *testing.T) {
	store := newKISNXTRepresentatives("")
	store.date = "20261207"
	store.codes = map[string]string{}
	s := nxtTestShard(t, map[string][]string{"kospi": {"000040"}}, "20261207", store)
	if state := s.kis.entry.markets["nxt:kospi"]; state.Reason != "master_representative_unavailable" {
		t.Fatalf("initial NXT state = %+v", state)
	}
	store.mu.Lock()
	store.codes["kospi"] = "000040"
	store.mu.Unlock()
	s.prepareKISSafetyRegistration(Sub{"H0NXMKO0", "000040"})
	if state := s.kis.entry.markets["nxt:kospi"]; state.Reason != "waiting_for_market_operation_frame" || state.State != "unconfirmed" {
		t.Fatalf("reason was not refreshed for the sent registration: %+v", state)
	}
}

func TestD506NXTRotationStaysOnItsAxis(t *testing.T) {
	var mu sync.Mutex
	responses := map[string][2]string{
		"000020": {"N", "N"},
		"000040": {"Y", "N"},
		"000050": {"Y", "N"},
	}
	server, _ := nxtLoopback(t, func(code string) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		resp, ok := responses[code]
		if !ok {
			return http.StatusBadGateway, ""
		}
		return http.StatusOK, nxtBody(code, resp[0], resp[1])
	})
	candidates := map[string][]string{"kospi": {"000020", "000040", "000050"}}
	store := newKISNXTRepresentatives(server.URL)
	if !store.refresh(context.Background(), "20261207", candidates) {
		t.Fatal("initial refresh selected no NXT representative")
	}
	s := nxtTestShard(t, candidates, "20261207", store)
	now := time.Now()

	// A KRX halt rotates only the KRX cursor. NXT stays on its verified code.
	if err := s.handleKISEntryFrame(context.Background(), "H0STMKO0", map[string]any{"MKSC_SHRN_ISCD": "000020", "TRHT_YN": "Y"}, now); err != nil {
		t.Fatal(err)
	}
	subs := s.kisSafetySubscriptions()
	if !nxtHasSub(subs, "H0STMKO0", "000040") || nxtHasSub(subs, "H0STMKO0", "000020") {
		t.Fatalf("KRX did not rotate: %+v", subs)
	}
	if got := store.code("20261207", "kospi"); got != "000040" {
		t.Fatalf("KRX halt changed the NXT representative to %q", got)
	}
	if !nxtHasSub(subs, "H0NXMKO0", "000040") || !nxtHasSub(subs, "H0UNMKO0", "000040") {
		t.Fatalf("NXT/unified changed on a KRX halt: %+v", subs)
	}

	// An NXT halt rejects the NXT code and leaves KRX alone; the next refresh
	// picks the next verified code.
	if err := s.handleKISEntryFrame(context.Background(), "H0NXMKO0", map[string]any{"MKSC_SHRN_ISCD": "000040", "TRHT_YN": "Y"}, now); err != nil {
		t.Fatal(err)
	}
	if got := store.code("20261207", "kospi"); got != "" {
		t.Fatalf("NXT halt kept representative %q", got)
	}
	if state := s.kis.entry.markets["nxt:kospi"]; state.Reason != "representative_replaced_waiting_for_state" {
		t.Fatalf("NXT halt state = %+v", state)
	}
	subs = s.kisSafetySubscriptions()
	if !nxtHasSub(subs, "H0STMKO0", "000040") {
		t.Fatalf("NXT halt disturbed the KRX representative: %+v", subs)
	}
	if !store.refresh(context.Background(), "20261207", candidates) {
		t.Fatal("refresh selected no replacement NXT representative")
	}
	if got := store.code("20261207", "kospi"); got != "000050" {
		t.Fatalf("replacement NXT representative = %q, want 000050", got)
	}
	subs = s.kisSafetySubscriptions()
	if !nxtHasSub(subs, "H0NXMKO0", "000050") {
		t.Fatalf("replacement NXT registration missing: %+v", subs)
	}
}
