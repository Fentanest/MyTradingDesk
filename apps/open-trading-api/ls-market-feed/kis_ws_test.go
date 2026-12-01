package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func encryptKISNoticeFixture(t *testing.T, material kisCipherMaterial, plain string) string {
	t.Helper()
	block, err := aes.NewCipher([]byte(material.key))
	if err != nil {
		t.Fatal(err)
	}
	padding := aes.BlockSize - len(plain)%aes.BlockSize
	input := append([]byte(plain), bytes.Repeat([]byte{byte(padding)}, padding)...)
	cipher.NewCBCEncrypter(block, []byte(material.iv)).CryptBlocks(input, input)
	return base64.StdEncoding.EncodeToString(input)
}

func TestKISNoticeOnlyShardBudgetAndCipherVector(t *testing.T) {
	const htsID = "fixture-hts-id"
	key := kisKey{ID: kisOrderKeyID, Active: true, SharedWithOrder: true}
	shard := NewKISShard(2, Config{FeedMode: "unified", KISHTSID: htsID}, key,
		newKISApprovals("http://unused.invalid"), nil, nil, nil, nil)
	subs := shard.registrations()
	if len(subs) != 2 || subs[0] != (Sub{"H0STCNI0", htsID}) || subs[1] != (Sub{"H0GSCNI0", htsID}) {
		t.Fatalf("notice-only registrations: %v", subs)
	}
	if shard.subscriptionBudget() != kisSessionSubscriptionBudget || kisOrderSymbolBudget != 38 || tradeTRs[subs[0].TrCd] || quoteTRs[subs[0].TrCd] {
		t.Fatal("notice changed KIS budget or entered candle receipt")
	}
	plan := planSessions(demandLookup{}, demandInputs{}, nil, "unified", 0,
		[]sessionSpec{{Key: "ls:0", Budget: 195}, {Key: kisOrderKeyID, Provider: providerKIS,
			Budget: kisSessionSubscriptionBudget, Reserved: kisOrderNoticeSlots}}, nil)
	if plan.Sessions[1].Registrations != 2 {
		t.Fatalf("KIS notices were not counted: %d", plan.Sessions[1].Registrations)
	}
	material := kisCipherMaterial{key: "12345678901234567890123456789012", iv: "1234567890abcdef"}
	// Same key, IV and plaintext as core-engine-rust/src/ws.rs decrypts_notice_frames.
	plain := "cust1^12345678^1001^0999^02^00^00^00^005930^3^70100^093015^N^2^Y^001^3^acct^0^KRX^N^^00^^Samsung Elec^70100"
	ack := fmt.Sprintf(`{"header":{"tr_id":"H0STCNI0","tr_key":"%s"},"body":{"rt_cd":"0","msg1":"SUBSCRIBE SUCCESS","output":{"iv":"%s","key":"%s"}}}`, htsID, material.iv, material.key)
	frames, _, err := shard.decodeKIS([]byte(ack))
	if err != nil || len(frames) != 1 || frames[0].header["rsp_cd"] != registerOK {
		t.Fatalf("notice ACK: %v %v", frames, err)
	}
	encrypted := encryptKISNoticeFixture(t, material, plain)
	frames, _, err = shard.decodeKIS([]byte("1|H0STCNI0|001|" + encrypted))
	if err != nil || len(frames) != 1 || frames[0].body["raw_body"] != plain || frames[0].body["ACNT_NO"] != "12345678" {
		t.Fatalf("notice decrypt metadata: count=%d err=%v", len(frames), err)
	}
	if _, err := decryptKISNotice(material, "not-base64"); err == nil {
		t.Fatal("invalid base64 was accepted")
	}
	shard.kis.ciphers = nil // reconnect resets the cipher generation
	if _, _, err := shard.decodeKIS([]byte("1|H0STCNI0|001|" + encrypted)); err == nil {
		t.Fatal("prior generation cipher reused")
	}
}

func TestKISNoticeRefusalMasksHTSID(t *testing.T) {
	key := kisKey{ID: kisOrderKeyID, Active: true, SharedWithOrder: true}
	shard := NewKISShard(1, Config{KISHTSID: "fixture-secret-hts"}, key,
		newKISApprovals("http://unused.invalid"), nil, nil, nil, nil)
	var output bytes.Buffer
	old := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(old)
	_, _, err := shard.decodeKIS([]byte(`{"header":{"tr_id":"H0STCNI0","tr_key":"fixture-secret-hts"},"body":{"rt_cd":"1","msg_cd":"OPSP0011","msg1":"fixture-secret-hts rejected"}}`))
	if err != nil || strings.Contains(output.String(), "fixture-secret-hts") {
		t.Fatalf("HTS ID leaked in refusal log: %v", err)
	}
}

func TestKISNoticePublishesRedisEnvelope(t *testing.T) {
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL unset")
	}
	bus, err := NewRedisBus(url)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.rdb.Close()
	ctx := context.Background()
	bus.rdb.Del(ctx, "md:fill:kis:recent", "md:fill:status:kis")
	defer bus.rdb.Del(ctx, "md:fill:kis:recent", "md:fill:status:kis")
	key := kisKey{ID: kisOrderKeyID, Active: true, SharedWithOrder: true}
	shard := NewKISShard(2, Config{KISHTSID: "fixture-hts"}, key,
		newKISApprovals("http://unused.invalid"), nil, nil, bus, nil)
	now := time.UnixMilli(1_700_000_000_000)
	shard.beginNotices(ctx, now)
	for _, trID := range []string{"H0STCNI0", "H0GSCNI0"} {
		ack := fmt.Sprintf(`{"header":{"tr_id":"%s","tr_key":"fixture-hts"},"body":{"rt_cd":"0","msg1":"SUBSCRIBE SUCCESS","output":{"iv":"1234567890abcdef","key":"12345678901234567890123456789012"}}}`, trID)
		frames, _, err := shard.decodeKIS([]byte(ack))
		if err != nil || len(frames) != 1 {
			t.Fatalf("%s ACK: %v", trID, err)
		}
		if err := shard.handleFrame(ctx, 0, nil, frames[0].trCd, frames[0].header, frames[0].body, now); err != nil {
			t.Fatal(err)
		}
	}
	plain := "cust1^fixture-account^1001^0999^02^00^00^00^005930^3^70100^093015^N^2^Y^001^3"
	encrypted := encryptKISNoticeFixture(t, kisCipherMaterial{key: "12345678901234567890123456789012", iv: "1234567890abcdef"}, plain)
	frames, _, err := shard.decodeKIS([]byte("1|H0STCNI0|001|" + encrypted))
	if err != nil || len(frames) != 1 {
		t.Fatalf("notice frame: %v", err)
	}
	if err := shard.handleFrame(ctx, 0, nil, frames[0].trCd, frames[0].header, frames[0].body, now); err != nil {
		t.Fatal(err)
	}
	raw := bus.rdb.LIndex(ctx, "md:fill:kis:recent", -1).Val()
	var event fillNotice
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatal(err)
	}
	if event.Provider != providerKIS || event.TrCd != "H0STCNI0" || event.Seq != 1 || event.Body["ACNT_NO"] != "fixture-account" {
		t.Fatalf("KIS envelope metadata: provider=%s tr=%s seq=%d", event.Provider, event.TrCd, event.Seq)
	}
	if state := bus.rdb.HGet(ctx, "md:fill:status:kis", "session_state").Val(); state != "registered" {
		t.Fatalf("KIS notice session state: %q", state)
	}
}

// kisLine builds one "^"-joined KIS record in column order; unnamed columns are
// left empty as the broker does for absent values.
func kisLine(columns []string, values map[string]string) string {
	out := make([]string, len(columns))
	for i, name := range columns {
		out[i] = values[name]
	}
	return strings.Join(out, "^")
}

func kisDomesticTradeValues() map[string]string {
	return map[string]string{
		"MKSC_SHRN_ISCD": "005930", "STCK_CNTG_HOUR": "093001", "STCK_PRPR": "71200",
		"PRDY_VRSS_SIGN": "2", "PRDY_VRSS": "700", "PRDY_CTRT": "0.99", "STCK_OPRC": "70500",
		"STCK_HGPR": "71500", "STCK_LWPR": "70400", "CNTG_VOL": "12", "ACML_VOL": "1234567",
		"ACML_TR_PBMN": "87900000000", "CTTR": "105.3", "OPRC_HOUR": "090000",
	}
}

func kisOverseasTradeValues() map[string]string {
	return map[string]string{
		"SYMB": "AAPL", "XYMD": "20260923", "XHMS": "101500", "KYMD": "20260923", "KHMS": "231500",
		"OPEN": "249.10", "HIGH": "251.00", "LOW": "248.90", "LAST": "250.12", "SIGN": "2",
		"DIFF": "1.20", "RATE": "0.48", "EVOL": "10", "TVOL": "1000", "STRN": "98.1",
	}
}

func kisTestShard(symbols []Symbol, _ bool) *Shard {
	key := kisKey{ID: "kis:1", Name: "한투 #1", App: "fixture-app", Sec: "fixture-sec", Active: true}
	return NewKISShard(0, Config{FeedMode: "unified", KISWSURL: "ws://fixture.invalid"}, key,
		newKISApprovals("http://fixture.invalid"), symbols, nil, nil, func() string { return "본장" })
}

// WTS ignores obsolete numbered keys and keeps one notice-capable KIS session.
func TestKISKeysUseOnlyProdPair(t *testing.T) {
	for n := 1; n <= 3; n++ {
		for _, field := range []string{"APP", "SEC", "NAME"} {
			t.Setenv(fmt.Sprintf("KIS_WS_%s_%d", field, n), "obsolete-fixture")
		}
	}
	t.Setenv("KIS_ORDER_APP", " order-app ")
	t.Setenv("KIS_ORDER_SEC", " order-sec ")
	keys := LoadConfig().KISKeys
	if len(keys) != 1 {
		t.Fatalf("keys=%+v", keys)
	}
	key := keys[0]
	if key.ID != kisOrderKeyID || !key.Order || !key.SharedWithOrder || !key.Active ||
		key.Name != "한투 #1" || key.App != "order-app" || key.Sec != "order-sec" || key.sessionLimit() != 1 {
		t.Fatalf("single PROD key=%+v", key)
	}
	if got := lsKeyStatuses(nil); len(got) != 1 || got[0].SessionLimit != 3 {
		t.Fatalf("single LS key must retain three sessions: %+v", got)
	}
	if kisSessionSubscriptionCap != 41 || kisOrderNoticeSlots != 2 || kisDeskOrderbookSlots != 1 || kisOrderSymbolBudget != 38 {
		t.Fatal("single KIS key budget must be 41 minus 2 notices and 1 orderbook")
	}
	if got := loadKISWSKeys("order-app", ""); len(got) != 0 {
		t.Fatal("half pair must not create a key")
	}
	if got := loadKISWSKeys("", "order-sec"); len(got) != 0 {
		t.Fatal("secret alone must not create a key")
	}
}

func TestKISTrKeysAndSubscriptions(t *testing.T) {
	kr := Symbol{Shcode: "005930", Market: "kospi"}
	us := Symbol{Shcode: "AAPL", Market: "us-nasdaq"}
	amex := Symbol{Shcode: "SPY", Market: "us-amex"}
	if kisTrKey(kr, false) != "005930" || kisTrKey(us, false) != "DNASAAPL" || kisTrKey(amex, false) != "DAMSSPY" {
		t.Fatalf("keys: %q %q %q", kisTrKey(kr, false), kisTrKey(us, false), kisTrKey(amex, false))
	}
	// 주간거래(ET 20:00–04:00): R + BAQ/BAY/BAA (official API document).
	if kisTrKey(us, true) != "RBAQAAPL" || kisTrKey(amex, true) != "RBAASPY" ||
		kisTrKey(Symbol{Shcode: "KO", Market: "us-nyse"}, true) != "RBAYKO" || kisTrKey(kr, true) != "005930" {
		t.Fatalf("daytime keys: %q %q", kisTrKey(us, true), kisTrKey(amex, true))
	}
	if subs := kisSubscriptionsFor(kr, false, false); len(subs) != 1 || subs[0] != (Sub{kisDomesticTradeTR, "005930"}) {
		t.Fatalf("watch symbol subscribes trade only: %v", subs)
	}
	if subs := kisSubscriptionsFor(us, true, false); len(subs) != 2 || subs[1] != (Sub{kisOverseasQuoteTR, "DNASAAPL"}) {
		t.Fatalf("live symbol adds the orderbook: %v", subs)
	}
	if subs := kisSubscriptionsFor(us, true, true); len(subs) != 2 || subs[0] != (Sub{kisOverseasTradeTR, "RBAQAAPL"}) {
		t.Fatalf("daytime subscriptions: %v", subs)
	}
	if subs := kisSubscriptionsFor(Symbol{Shcode: "X", Market: "us-otc"}, false, false); subs != nil {
		t.Fatalf("unknown exchange must not be guessed: %v", subs)
	}
}

func TestKISDomesticTradeFrameNormalizesLikeLS(t *testing.T) {
	shard := kisTestShard([]Symbol{{Shcode: "005930", Market: "kospi"}}, false)
	second := kisDomesticTradeValues()
	second["STCK_CNTG_HOUR"], second["STCK_PRPR"], second["CNTG_VOL"] = "093002", "71300", "3"
	raw := "0|H0UNCNT0|002|" + kisLine(kisDomesticTradeColumns, kisDomesticTradeValues()) + "^" + kisLine(kisDomesticTradeColumns, second)
	frames, pong, err := shard.decodeKIS([]byte(raw))
	if err != nil || pong || len(frames) != 2 {
		t.Fatalf("frames=%d pong=%v err=%v", len(frames), pong, err)
	}
	frame := frames[0]
	if frame.trCd != kisDomesticTradeTR || toStr(frame.header["tr_key"]) != "005930" {
		t.Fatalf("header=%v", frame.header)
	}
	snap := normalizeTrade("005930", "kospi", frame.body, krSessionStamp("본장"), "unified")
	want := map[string]string{"price": "71200", "trade_volume": "12", "acc_volume": "1234567", "change_pct": "0.99",
		"change": "700", "trade_time": "093001", "open": "70500", "open_time": "090000", "strength": "105.3"}
	for field, value := range want {
		if snap[field] != value {
			t.Fatalf("%s=%q want %q (snap %v)", field, snap[field], value, snap)
		}
	}
	if _, ok := snap["turnover"]; ok {
		t.Fatal("KIS turnover unit is unmeasured and must not be published")
	}
	if !validObservationPayload(kisDomesticTradeTR, frame.body, snap) {
		t.Fatal("translated trade must pass the observation payload check")
	}
	if toStr(frames[1].body["chetime"]) != "093002" || toStr(frames[1].body["price"]) != "71300" {
		t.Fatalf("second record: %v", frames[1].body)
	}
}

func TestKISOverseasFramesAcceptTheRealtimeSymbolColumn(t *testing.T) {
	shard := kisTestShard([]Symbol{{Shcode: "AAPL", Market: "us-nasdaq"}}, true)
	plain := kisLine(kisOverseasTradeColumns, kisOverseasTradeValues())
	for name, record := range map[string]string{"sample-order": plain, "with-rsym": "DNASAAPL^" + plain} {
		t.Run(name, func(t *testing.T) {
			frames, _, err := shard.decodeKIS([]byte("0|HDFSCNT0|001|" + record))
			if err != nil || len(frames) != 1 {
				t.Fatalf("frames=%d err=%v", len(frames), err)
			}
			frame := frames[0]
			if toStr(frame.header["tr_key"]) != "DNASAAPL" || toStr(frame.body["symbol"]) != "AAPL" {
				t.Fatalf("header=%v body=%v", frame.header, frame.body)
			}
			snap := normalizeTrade("AAPL", "us-nasdaq", frame.body, usSessionFromFrame(frame.body), "unified")
			if snap["price"] != "250.12" || snap["date"] != "20260923" || snap["trade_time"] != "101500" ||
				snap["kor_time"] != "231500" || snap["trade_volume"] != "10" || snap["acc_volume"] != "1000" {
				t.Fatalf("snap=%v", snap)
			}
			if !validObservationPayload(kisOverseasTradeTR, frame.body, snap) {
				t.Fatal("translated overseas trade must pass the observation payload check")
			}
		})
	}
	other := kisOverseasTradeValues()
	other["SYMB"] = "MSFT"
	if _, _, err := shard.decodeKIS([]byte("0|HDFSCNT0|001|" + kisLine(kisOverseasTradeColumns, other))); err == nil {
		t.Fatal("a symbol this session did not subscribe must be refused")
	}
}

func TestKISQuoteFramesKeepTheirDepth(t *testing.T) {
	shard := kisTestShard([]Symbol{{Shcode: "005930", Market: "kospi"}, {Shcode: "AAPL", Market: "us-nasdaq"}}, true)
	values := map[string]string{"MKSC_SHRN_ISCD": "005930", "BSOP_HOUR": "093001", "TOTAL_ASKP_RSQN": "5000", "TOTAL_BIDP_RSQN": "6000"}
	for i := 1; i <= 10; i++ {
		n := strconv.Itoa(i)
		values["ASKP"+n] = strconv.Itoa(71200 + 100*i)
		values["BIDP"+n] = strconv.Itoa(71200 - 100*i)
		values["ASKP_RSQN"+n] = strconv.Itoa(10 * i)
		values["BIDP_RSQN"+n] = strconv.Itoa(20 * i)
	}
	frames, _, err := shard.decodeKIS([]byte("0|H0UNASP0|001|" + kisLine(kisDomesticQuoteColumns, values)))
	if err != nil {
		t.Fatal(err)
	}
	ob := normalizeQuote("005930", "kospi", frames[0].body, "unified")
	if ob["axes"] != "unified" || ob["axis"] != "unified" || ob["total_ask_volume"] != "5000" ||
		!strings.HasPrefix(ob["ask_prices"], "[71300,71400") || !strings.HasPrefix(ob["bid_volumes"], "[20,40") {
		t.Fatalf("domestic book=%v", ob)
	}
	if !validObservationPayload(kisDomesticQuoteTR, frames[0].body, ob) {
		t.Fatal("translated domestic book must pass the observation payload check")
	}
	us := map[string]string{"SYMB": "AAPL", "XYMD": "20260923", "XHMS": "101500", "KHMS": "231500",
		"BVOL": "900", "AVOL": "800", "PBID1": "250.10", "PASK1": "250.13", "VBID1": "5", "VASK1": "7"}
	frames, _, err = shard.decodeKIS([]byte("0|HDFSASP0|001|" + kisLine(kisOverseasQuoteColumns, us)))
	if err != nil {
		t.Fatal(err)
	}
	ob = normalizeQuote("AAPL", "us-nasdaq", frames[0].body, "unified")
	if !strings.HasPrefix(ob["ask_prices"], "[250.13,0") || !strings.HasPrefix(ob["bid_volumes"], "[5,0") || ob["hotime"] != "101500" {
		t.Fatalf("overseas book=%v", ob)
	}
}

func TestKISSystemMessages(t *testing.T) {
	shard := kisTestShard([]Symbol{{Shcode: "005930", Market: "kospi"}}, false)
	frames, pong, err := shard.decodeKIS([]byte(`{"header":{"tr_id":"PINGPONG","datetime":"20260924093000"}}`))
	if err != nil || !pong || frames != nil {
		t.Fatalf("pingpong: frames=%v pong=%v err=%v", frames, pong, err)
	}
	ok := `{"header":{"tr_id":"H0UNCNT0","tr_key":"005930","encrypt":"N"},"body":{"rt_cd":"0","msg_cd":"OPSP0000","msg1":"SUBSCRIBE SUCCESS"}}`
	frames, _, err = shard.decodeKIS([]byte(ok))
	if err != nil || len(frames) != 1 || frames[0].body != nil {
		t.Fatalf("ack: %v %v", frames, err)
	}
	if toStr(frames[0].header["rsp_cd"]) != registerOK || toStr(frames[0].header["tr_key"]) != "005930" {
		t.Fatalf("ack header=%v", frames[0].header)
	}
	if code := codeFromFrame(kisDomesticTradeTR, frames[0].header, nil); code != "005930" {
		t.Fatalf("ack code=%q", code)
	}
	if code := codeFromFrame(kisOverseasTradeTR, map[string]any{"tr_key": "DNASAAPL"}, nil); code != "AAPL" {
		t.Fatalf("overseas ack code=%q", code)
	}
	shard.kis.approvals.cache["kis:1"] = kisApprovalEntry{key: "cached", issuedAt: time.Now()}
	refused := `{"header":{"tr_id":"H0UNCNT0","tr_key":"005930"},"body":{"rt_cd":"1","msg_cd":"OPSP0011","msg1":"invalid approval : NOT FOUND"}}`
	frames, _, err = shard.decodeKIS([]byte(refused))
	if err != nil || toStr(frames[0].header["rsp_cd"]) != "OPSP0011" {
		t.Fatalf("refusal: %v %v", frames, err)
	}
	if _, cached := shard.kis.approvals.cache["kis:1"]; cached {
		t.Fatal("a refused approval_key must be reissued on the next connect")
	}
	stranger := kisDomesticTradeValues()
	stranger["MKSC_SHRN_ISCD"] = "000660"
	if _, _, err := shard.decodeKIS([]byte("0|H0UNCNT0|001|" + kisLine(kisDomesticTradeColumns, stranger))); err == nil {
		t.Fatal("a code this session did not subscribe must be dropped, not activated")
	}
	if _, _, err := shard.decodeKIS([]byte("1|H0STCNI0|001|cipher")); err == nil {
		t.Fatal("encrypted frames are execution notices, never market data")
	}
	if _, _, err := shard.decodeKIS([]byte("0|H0UNCNT0|002|" + kisLine(kisDomesticTradeColumns, kisDomesticTradeValues()))); err == nil {
		t.Fatal("a record count that does not split the fields must be refused")
	}
}

func TestKISApprovalIsCachedAndErrorsCarryNoBody(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/oauth2/Approval" || body["appkey"] != "fixture-app" || body["secretkey"] != "fixture-sec" {
			http.Error(w, "secret-bearing detail", http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"approval_key": "approval-1"})
	}))
	defer server.Close()
	approvals := newKISApprovals(server.URL)
	key := kisKey{ID: "kis:1", App: "fixture-app", Sec: "fixture-sec", Active: true}
	for i := 0; i < 2; i++ {
		got, err := approvals.get(context.Background(), key)
		if err != nil || got != "approval-1" {
			t.Fatalf("approval=%q err=%v", got, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("approval must be reused, calls=%d", calls.Load())
	}
	_, err := approvals.get(context.Background(), kisKey{ID: "kis:2", App: "wrong", Sec: "wrong"})
	if err == nil || strings.Contains(err.Error(), "secret-bearing") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("error must name the status only: %v", err)
	}
}

func TestPlanSessionsPutsDomesticOnKISFirstButUSOnlyOnLS(t *testing.T) {
	master, codes := krCodes(1, 120)
	us := []string{"NAS:AAPL", "NAS:MSFT"}
	live := map[string]bool{"kr:" + codes[110]: true}
	specs := []sessionSpec{
		{Key: "ls:0", Budget: 101},
		{Key: "kis:1", Budget: kisSessionSubscriptionBudget, Provider: providerKIS},
	}
	plan := planSessions(newDemandLookup(master, ParseOverseasSymbols(us)),
		demandInputs{watchDomestic: codes[:110], watchOverseas: us, botDomestic: codes[110:111], botLive: live},
		[]string{"trade", "quote"}, "unified", 0, specs, nil)
	kis := plan.Sessions[1]
	// KIS takes the live symbol (2 slots) and 38 watch symbols. LS takes the
	// remaining 72 domestic symbols and both US symbols.
	if len(plan.Sessions[0].Symbols) != 74 || len(kis.Symbols) != 39 || kis.Symbols[0].Shcode != codes[110] {
		t.Fatalf("ls=%d kis=%d/%d overflow=%v", len(plan.Sessions[0].Symbols), len(kis.Symbols), kis.Registrations, plan.Overflow)
	}
	if len(plan.Overflow) != 0 || kis.Registrations != 40 {
		t.Fatalf("overflow=%v kis registrations=%d", plan.Overflow, kis.Registrations)
	}
	pins := map[string]string{"kr:" + codes[110]: "kis:1"}
	plan = planSessions(newDemandLookup(master, nil),
		demandInputs{botDomestic: codes[110:111], botLive: live, pins: pins}, []string{"trade", "quote"}, "unified", 0, specs, pins)
	if len(plan.Sessions[1].Symbols) != 1 || plan.Sessions[1].Registrations != 2 {
		t.Fatalf("a live symbol pinned to KIS takes trade + orderbook: %+v", plan.Sessions[1])
	}
}

func TestKISShardRegistersWithApprovalAndReportsProvider(t *testing.T) {
	symbols := []Symbol{{Shcode: "005930", Market: "kospi"}, {Shcode: "AAPL", Market: "us-nasdaq"}}
	key := kisKey{ID: "kis:2", Name: "구독", App: "a", Sec: "s", Active: true}
	shard := NewKISShard(3, Config{FeedMode: "unified", KISWSURL: "ws://fixture.invalid"}, key, newKISApprovals("http://x"),
		symbols, map[string]bool{"us:AAPL": true}, nil, func() string { return "본장" })
	subs := shard.registrations()
	want := []Sub{{kisDomesticTradeTR, "005930"}, {kisOverseasTradeTR, "DNASAAPL"}, {kisOverseasQuoteTR, "DNASAAPL"}}
	if len(subs) != len(want) {
		t.Fatalf("subs=%v", subs)
	}
	for i := range want {
		if subs[i] != want[i] {
			t.Fatalf("subs=%v", subs)
		}
	}
	shard.kis.approval = "approval-1"
	msg, _ := json.Marshal(shard.registrationMessage(subs[0]))
	if !strings.Contains(string(msg), `"approval_key":"approval-1"`) || !strings.Contains(string(msg), `"tr_type":"1"`) ||
		!strings.Contains(string(msg), `"input":{"tr_id":"H0UNCNT0","tr_key":"005930"}`) {
		t.Fatalf("registration=%s", msg)
	}
	if strings.Contains(string(msg), `"s"`) || strings.Contains(string(msg), "secretkey") {
		t.Fatal("the registration must carry the approval_key, never the secret")
	}
	if sink := writerSinkFor(symbols[0], subs[0], "unified"); sink.Provider != providerKIS || sink.TR != kisDomesticTradeTR {
		t.Fatalf("sink=%+v", sink)
	}
	if shard.subscriptionBudget() != kisSessionSubscriptionBudget || shard.costFor(symbols[0], true) != 2 {
		t.Fatal("KIS budget/cost")
	}
}

// End to end through the shared frame handler: a KIS ACK names its tr_key, so
// the receipt activates at the ACK, and the first frame publishes a tick whose
// snapshot says it came from KIS.
func TestKISReceiveActivatesAtAckAndPublishesWithSource(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	symbol := Symbol{Shcode: "005930", Market: "kospi"}
	authority := openTestAuthority(t, rdb, lastKey(symbol.Shcode), candleKey(symbol.Shcode))
	store := newObservationStore()
	bus := &RedisBus{rdb: rdb, roller: newMinuteRollerWithObservations(rdb, store), observations: store}
	bus.AttachWriterAuthority(authority)
	bus.defaultRealtime.axis.Store("unified")
	configureTestLegacyCandleDefault(bus.roller)
	shard := kisTestShard([]Symbol{symbol}, false)
	shard.bus = bus
	writers, err := newWriterGeneration(ctx, authority, shard)
	if err != nil {
		t.Fatal(err)
	}
	receipt, ok := writers.find(kisDomesticTradeTR, "005930", "005930", false)
	if !ok || receipt.Sink.Provider != providerKIS {
		t.Fatalf("receipt=%+v ok=%v", receipt, ok)
	}
	client, peer := observationPair(t)
	done := make(chan error, 1)
	go func() { done <- shard.receiveKIS(ctx, client, 1, writers) }()
	ack := `{"header":{"tr_id":"H0UNCNT0","tr_key":"005930","encrypt":"N"},"body":{"rt_cd":"0","msg_cd":"OPSP0000","msg1":"SUBSCRIBE SUCCESS"}}`
	if err := peer.WriteMessage(websocket.TextMessage, []byte(ack)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(testWaitLimit(t))
	for time.Now().Before(deadline) {
		if _, ok := writers.find(kisDomesticTradeTR, "005930", "005930", true); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := writers.find(kisDomesticTradeTR, "005930", "005930", true); !ok {
		t.Fatal("KIS ACK carries tr_key and must activate the receipt")
	}
	// An LS tick left LS-only fields on the snapshot before the move to KIS.
	if err := rdb.HSet(ctx, lastKey("005930"), "turnover", "123000000", "last_trade_venue", "KRX").Err(); err != nil {
		t.Fatal(err)
	}
	frame := "0|H0UNCNT0|001|" + kisLine(kisDomesticTradeColumns, kisDomesticTradeValues())
	if err := peer.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
		t.Fatal(err)
	}
	for time.Now().Before(deadline) && shard.ticks.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	_ = peer.Close()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("receive did not stop")
	}
	if shard.ticks.Load() != 1 || shard.subscribed.Load() != 1 {
		t.Fatalf("ticks=%d subscribed=%d", shard.ticks.Load(), shard.subscribed.Load())
	}
	last, err := rdb.HGetAll(ctx, lastKey("005930")).Result()
	if err != nil || last["price"] != "71200" || last["source"] != providerKIS {
		t.Fatalf("md:last=%v err=%v", last, err)
	}
	if _, stale := last["turnover"]; stale {
		t.Fatalf("a KIS tick must drop LS-only fields: %v", last)
	}
	if _, stale := last["last_trade_venue"]; stale {
		t.Fatalf("a KIS tick must drop LS-only fields: %v", last)
	}
	// The bar names its provider so core can bind it to the KIS receipt sink.
	rows, err := rdb.LRange(ctx, candleKey("005930"), 0, -1).Result()
	if err != nil || len(rows) == 0 || !strings.Contains(rows[len(rows)-1], `"source":"kis_realtime_capture"`) {
		t.Fatalf("md:candle rows=%v err=%v", rows, err)
	}
	// The same coordinate must release its KIS token before LS can own it.
	if !authority.Retire(ctx, receipt) {
		t.Fatal("KIS retirement unconfirmed")
	}
	// Back on LS: the next LS tick drops source=kis.
	lsReceipts, err := authority.AllocateBatch([]WriterSink{{Provider: providerLS, Market: "kr", ListingExchange: "kospi", Symbol: "005930", FeedAxis: "unified", TR: "US3", Channel: "trade"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := authority.Activate(ctx, lsReceipts[0]); err != nil {
		t.Fatal(err)
	}
	lsSnap := map[string]string{"shcode": "005930", "market": "kospi", "price": "71300", "trade_volume": "1", "turnover": "124000000"}
	if outcome, err := bus.publishTickAuthorized(ctx, lsSnap, observationRef{}, lsReceipts[0]); outcome != WriterAccepted || err != nil {
		t.Fatalf("ls tick: %s %v", outcome, err)
	}
	last, _ = rdb.HGetAll(ctx, lastKey("005930")).Result()
	if _, stale := last["source"]; stale || last["price"] != "71300" || last["turnover"] != "124000000" {
		t.Fatalf("an LS tick must drop source=kis: %v", last)
	}
}

func TestDeskOrderbookUsesTheReservedKISSlotAndReleasesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desk-orderbook-demand.json")
	now := time.Now()
	raw := `{"schema_version":1,"symbols":{"kr:005930":"` + now.Add(time.Minute).UTC().Format(time.RFC3339) +
		`","kr:000660":"` + now.Add(2*time.Minute).UTC().Format(time.RFC3339) +
		`","kr:035420":"` + now.Add(-time.Minute).UTC().Format(time.RFC3339) + `"}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	demand := LoadDeskOrderbookDemand(path, now)
	if len(demand) != 2 {
		t.Fatalf("expired entries must be ignored: %v", demand)
	}
	symbols := []Symbol{{Shcode: "005930", Market: "kospi"}, {Shcode: "000660", Market: "kospi"}, {Shcode: "035420", Market: "kospi"}}
	shard := NewKISShard(0, Config{FeedMode: "unified", KISWSURL: "ws://fixture.invalid"}, kisKey{ID: "kis:1", Active: true},
		newKISApprovals("http://x"), symbols, map[string]bool{"kr:000660": true}, nil, func() string { return "본장" })
	feed := &Feed{}
	shards := []*Shard{shard}
	feed.shards.Store(&shards)
	feed.applyDeskOrderbookDemand(demand)
	// 000660 already has its orderbook as a live symbol, so the slot goes to 005930.
	if desk := shard.quotes.deskList(); len(desk) != 1 || desk[0] != "kr:005930" {
		t.Fatalf("desk quote=%v", desk)
	}
	quotes := 0
	for _, sub := range shard.registrations() {
		if sub.TrCd == kisDomesticQuoteTR {
			quotes++
		}
	}
	if quotes != 2 || len(shard.registrations()) != 5 {
		t.Fatalf("registrations=%v", shard.registrations())
	}

	shard.kis.approval = "approval-1"
	client, peer := observationPair(t)
	sent := map[Sub]struct{}{{kisDomesticQuoteTR, "005930"}: {}, {kisDomesticTradeTR, "005930"}: {}}
	feed.applyDeskOrderbookDemand(nil)
	if err := shard.releaseRegistrations(context.Background(), client, sent, nil); err != nil {
		t.Fatal(err)
	}
	_, message, err := peer.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(message), `"tr_type":"2"`) || !strings.Contains(string(message), `"tr_key":"005930"`) ||
		!strings.Contains(string(message), kisDomesticQuoteTR) {
		t.Fatalf("release=%s", message)
	}
	if _, still := sent[Sub{kisDomesticQuoteTR, "005930"}]; still {
		t.Fatal("a released orderbook must be sent again when the desk comes back")
	}
	if _, kept := sent[Sub{kisDomesticTradeTR, "005930"}]; !kept {
		t.Fatal("trades are never released here")
	}
	shard.subscribed.Store(3)
	frames, pong, err := shard.decodeKIS([]byte(`{"header":{"tr_id":"H0UNASP0","tr_key":"005930"},"body":{"rt_cd":"0","msg_cd":"OPSP0003","msg1":"UNSUBSCRIBE SUCCESS"}}`))
	if err != nil || pong || frames != nil || shard.subscribed.Load() != 2 {
		t.Fatalf("unsubscribe ack: frames=%v err=%v subscribed=%d", frames, err, shard.subscribed.Load())
	}
}

// The official response example of 해외주식 실시간호가 (API 전체문서 엑셀, 2026-09-24):
// RSYM first, 10 levels.
func TestKISOverseasQuoteMatchesTheOfficialExample(t *testing.T) {
	shard := kisTestShard([]Symbol{{Shcode: "AAPL", Market: "us-nasdaq"}}, true)
	raw := "0|HDFSASP0|001|RBAQAAPL^AAPL^4^20240506^202223^20240507^092223^1482^381^0^-10^182.8500^182.8700^350^57^0^-10^182.8400^182.9000^1^10^0^0^182.8300^182.9100^6^54^0^0^182.7900^182.9500^54^5^0^0^182.7500^182.9600^309^3^0^0^182.7300^182.9700^20^81^0^0^182.7000^182.9800^124^3^0^0^182.6600^182.9900^397^1^0^0^182.6500^183.0000^20^69^0^0^182.6300^183.0100^201^98^0^0"
	frames, _, err := shard.decodeKIS([]byte(raw))
	if err != nil || len(frames) != 1 {
		t.Fatalf("frames=%d err=%v", len(frames), err)
	}
	ob := normalizeQuote("AAPL", "us-nasdaq", frames[0].body, "unified")
	if !strings.HasPrefix(ob["ask_prices"], "[182.87,182.9,182.91") || !strings.HasSuffix(ob["bid_prices"], "182.63]") ||
		!strings.HasPrefix(ob["ask_volumes"], "[57,10,54") || ob["total_bid_volume"] != "1482" || ob["hotime"] != "202223" {
		t.Fatalf("book=%v", ob)
	}
	if !validObservationPayload(kisOverseasQuoteTR, frames[0].body, ob) {
		t.Fatal("official example must pass the observation payload check")
	}
}

func TestKISDaytimePhaseSwitchesThePrefixByReconnecting(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("tz data")
	}
	for _, tc := range []struct {
		at   time.Time
		want bool
	}{
		{time.Date(2026, 9, 23, 21, 0, 0, 0, ny), true},  // 주간거래 앞부분
		{time.Date(2026, 9, 24, 3, 59, 0, 0, ny), true},  // 주간거래 뒷부분
		{time.Date(2026, 9, 24, 4, 0, 0, 0, ny), false},  // 프리마켓 시작
		{time.Date(2026, 9, 24, 12, 0, 0, 0, ny), false}, // 정규장
		{time.Date(2026, 9, 24, 19, 59, 0, 0, ny), false},
	} {
		if got := kisDaytimeFor(tc.at); got != tc.want {
			t.Fatalf("%v daytime=%v want %v", tc.at, got, tc.want)
		}
	}
	us := kisTestShard([]Symbol{{Shcode: "AAPL", Market: "us-nasdaq"}}, true)
	kr := kisTestShard([]Symbol{{Shcode: "005930", Market: "kospi"}}, false)
	dropped := map[*Shard]int{}
	for _, shard := range []*Shard{us, kr} {
		shard := shard
		shard.connected.Store(true)
		shard.kis.daytime = false
		shard.kis.dropConn = func() { dropped[shard]++ }
	}
	feed := &Feed{}
	shards := []*Shard{us, kr}
	feed.shards.Store(&shards)
	daytime := time.Date(2026, 9, 23, 21, 0, 0, 0, ny)
	feed.applyKISDaytime(daytime)
	feed.applyKISDaytime(daytime) // one drop per phase change, not per tick
	if dropped[us] != 1 || dropped[kr] != 0 {
		t.Fatalf("drops us=%d kr=%d", dropped[us], dropped[kr])
	}
	// The reconnected session registers the daytime key and reads R records.
	us.kis.daytime = true
	if subs := us.registrations(); len(subs) != 1 || subs[0] != (Sub{kisOverseasTradeTR, "RBAQAAPL"}) {
		t.Fatalf("daytime registrations=%v", subs)
	}
	values := kisOverseasTradeValues()
	frames, _, err := us.decodeKIS([]byte("0|HDFSCNT0|001|RBAQAAPL^" + kisLine(kisOverseasTradeColumns, values)))
	if err != nil || len(frames) != 1 || toStr(frames[0].header["tr_key"]) != "RBAQAAPL" {
		t.Fatalf("daytime frame: %v err=%v", frames, err)
	}
}

// In f2 the old core demand flag no longer forces the feed off kis:0.
func TestKISOrderKeyDoesNotYieldToLegacyDemand(t *testing.T) {
	t.Setenv("FEED_FILL_BUDGET_MODE", "f2")
	if got := LoadConfig().FillBudgetMode; got != "f2" {
		t.Fatalf("mode=%s", got)
	}
	path := filepath.Join(t.TempDir(), "bot-demand.json")
	if err := os.WriteFile(path, []byte(`{"schema_version":1,"symbols":[],"kis_order_key_wanted":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if domestic, overseas, _ := LoadBotDemand(path); len(domestic) != 0 || len(overseas) != 0 {
		t.Fatalf("legacy flag changed demand: %v %v", domestic, overseas)
	}
	symbols, codes := krCodes(1, 40)
	pins := make(map[string]string, len(codes))
	for _, code := range codes {
		pins["kr:"+code] = kisOrderKeyID
	}
	plan := planSessions(newDemandLookup(symbols, nil), demandInputs{watchDomestic: codes, pins: pins},
		[]string{"trade"}, "unified", 0,
		[]sessionSpec{{Key: "ls:0", Budget: 0}, {Key: kisOrderKeyID, Budget: kisSessionSubscriptionBudget,
			Provider: providerKIS, Reserved: kisOrderNoticeSlots},
			{Key: "kis:1", Budget: kisSessionSubscriptionBudget, Provider: providerKIS}}, pins)
	if got := len(plan.Sessions[1].Symbols); got != kisOrderSymbolBudget {
		t.Fatalf("kis:0 symbol capacity=%d, want %d", got, kisOrderSymbolBudget)
	}
	if got := len(plan.Sessions[2].Symbols); got != 2 {
		t.Fatalf("remaining symbols on kis:1=%d, want 2", got)
	}
}

func TestFeedFillBudgetModesAndLegacyOrderKeyYield(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bot-demand.json")
	if err := os.WriteFile(path, []byte(`{"schema_version":1,"symbols":[],"kis_order_key_wanted":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !LoadKISOrderKeyWanted(path) {
		t.Fatal("legacy demand flag was not read")
	}
	previous := rebuildShards
	defer func() { rebuildShards = previous }()
	for _, item := range []struct {
		env, mode         string
		ls, kis, rebuilds int
	}{
		{"", "legacy", 2, 40, 1},
		{"legacy", "legacy", 2, 40, 1},
		{"f2", "f2", 3, 38, 0},
	} {
		t.Run(item.mode+"/"+item.env, func(t *testing.T) {
			t.Setenv("FEED_FILL_BUDGET_MODE", item.env)
			cfg := LoadConfig()
			cfg.BotDemandPath = path
			cfg.KISHTSID = "SYNTHETIC_HTS_SENTINEL"
			if cfg.FillBudgetMode != item.mode || fillSessionBudget(cfg.FillBudgetMode) != item.ls || kisOrderStatusBudget(cfg.FillBudgetMode) != item.kis {
				t.Fatalf("mode=%s ls=%d kis=%d", cfg.FillBudgetMode, fillSessionBudget(cfg.FillBudgetMode), kisOrderStatusBudget(cfg.FillBudgetMode))
			}
			if got := lsKeyStatusesForMode(nil, cfg.FillBudgetMode)[0].SessionLimit; got != item.ls {
				t.Fatalf("LS key limit=%d", got)
			}
			f := newFeed(cfg, nil, time.FixedZone("KST", 9*60*60))
			shard := NewKISShard(0, cfg, kisKey{ID: kisOrderKeyID, SharedWithOrder: true}, newKISApprovals("http://127.0.0.1:1"), nil, nil, nil, nil)
			shards := []*Shard{shard}
			f.shards.Store(&shards)
			called := 0
			rebuildShards = func(_ *Feed, _ context.Context) error { called++; return nil }
			f.applyKISOrderKeyYield(context.Background(), LoadKISOrderKeyWanted(path))
			if called != item.rebuilds {
				t.Fatalf("yield rebuilds=%d", called)
			}
			status := f.demandStatus()
			if status["fill_budget_mode"] != item.mode || status["session_budget"] != fmt.Sprint(item.ls) {
				t.Fatalf("status=%v", status)
			}
			if got := len(shard.registrations()); got != 2 {
				t.Fatalf("notice registrations=%d", got)
			}
		})
	}
}

// 9/24 user decision: LS numbers keys the same way — the order key is LS #1
// (order + subscription) and a subscription key equal to it is not listed.
func TestLSKeysNumberTheOrderKeyFirst(t *testing.T) {
	keys := lsKeyStatuses([]WSKeyInfo{
		{Key: 1, Name: "", Active: true, SharedWithOrder: true},
		{Key: 2, Name: "구독", Active: true},
		{Key: 3, Active: false},
	})
	if len(keys) != 3 || keys[0].ID != orderKeyID || keys[0].Name != "LS #1" || !keys[0].Order || !keys[0].SharedWithOrder {
		t.Fatalf("keys=%+v", keys)
	}
	if keys[1].ID != "ls:2" || keys[1].Name != "LS #2 · 구독" || keys[2].ID != "ls:3" || keys[2].Name != "LS #3" || keys[2].Active {
		t.Fatalf("extra keys=%+v", keys[1:])
	}
}
