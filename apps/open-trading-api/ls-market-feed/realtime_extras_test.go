package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// U20·U21: LS 장운영(JIF)·VI(VI_/NVI/UVI/DVI)·투자자(BMT/UBT/NBT)는 어떤 피드
// 모드에서도, 운영 .env 에 옛 "vi" kind 가 남아 있어도 등록하지 않는다.
func TestLSMarketWideJIFVIAndInvestorTRsAreNeverRegistered(t *testing.T) {
	removed := map[string]bool{"JIF": true, "VI_": true, "NVI": true, "UVI": true, "DVI": true, "BMT": true, "UBT": true, "NBT": true}
	symbols := []Symbol{{Shcode: "005930", Market: "kospi"}, {Shcode: "035720", Market: "kosdaq"}}
	for _, mode := range []string{"krx", "nxt", "unified"} {
		cfg := Config{Subscribe: []string{"trade", "quote", "vi"}, FeedMode: mode}
		system := NewShard(0, cfg, "token", symbols, nil, func() string { return "정규장" }, true)
		symbol := NewShard(1, cfg, "token", symbols, nil, func() string { return "정규장" }, false)
		for _, shard := range []*Shard{system, symbol} {
			for _, sub := range shard.registrations() {
				if removed[sub.TrCd] {
					t.Fatalf("mode %s shard %d registers removed LS TR %+v", mode, shard.id, sub)
				}
			}
		}
	}
}

// 반례(검증 보고 D1): 한투 397(매수 사이드카 발동) 뒤 같은 사건의 LS JIF 프레임이
// 도착해도 md:market-status 의 kospi 칸은 한투 「on」을 유지한다. 옛 LS 기록자가 남긴
// 출처 없는 행은 게이트웨이 판독기가 사실로 쓰지 않는다.
//
//	REDIS_TEST_URL=redis://127.0.0.1:6416/1 go test -run TestKISSidecarSurvivesLSJIFFrameAndLegacyRows ./...
func TestKISSidecarSurvivesLSJIFFrameAndLegacyRows(t *testing.T) {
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
	today := marketdata.TodayKST(time.Now())
	owned := []string{marketStatusKey, marketStatusRaw, viActiveKey, "md:vi:raw", marketdata.VIEventKey(today)}
	// This database is the isolated test Redis. Remove only the keys this test owns.
	bus.rdb.Del(ctx, owned...)
	defer bus.rdb.Del(ctx, owned...)
	// Rows the removed LS writers left behind (no source field).
	legacy, _ := json.Marshal(map[string]string{"market": "kosdaq", "jangubun": "2", "jstatus": "21", "sidecar": "on"})
	legacyVI, _ := json.Marshal(map[string]string{"shcode": "035720", "active": "true", "vi_gubun": "1"})
	bus.rdb.HSet(ctx, marketStatusKey, "kosdaq", legacy)
	bus.rdb.HSet(ctx, viActiveKey, "035720", legacyVI)
	// AU-W-GATE: a KIS halt and VI of the previous business date (no TTL) must
	// not survive into today.
	yesterday, _ := json.Marshal(map[string]string{"source": "kis", "market": "kosdaq", "axis": "krx", "business_date": "20000101", "temporary_halt": "on"})
	yesterdayVI, _ := json.Marshal(map[string]string{"source": "kis", "shcode": "035720", "axis": "krx", "business_date": "20000101", "active": "true"})
	bus.rdb.HSet(ctx, marketStatusKey, "nxt:kosdaq", yesterday)
	bus.rdb.HSet(ctx, viActiveKey, "nxt:035720", yesterdayVI)

	kis := NewKISShard(1, Config{FeedMode: "unified"}, kisKey{ID: kisOrderKeyID, Active: true}, nil, nil, nil, bus, nil)
	kis.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: today}
	}
	kis.kis.entry = newKISEntryState(map[string][]string{"kospi": {"005930"}, "kosdaq": {"035900"}})
	seedKISNXT(kis.kis.entry, today, "005930", "035900")
	kis.resetKISEntry(kis.kisBusinessDate())
	frames, _, err := kis.decodeKIS([]byte("0|" + kisMarketTR + "|001|005930^N^^397^^^^^N^N^"))
	if err != nil || len(frames) != 1 {
		t.Fatalf("decode: %v", err)
	}
	now := time.Now()
	if err := kis.handleFrame(ctx, 0, nil, kisMarketTR, frames[0].header, frames[0].body, now); err != nil {
		t.Fatal(err)
	}
	ls := NewShard(0, Config{Subscribe: []string{"trade", "quote", "vi"}, FeedMode: "unified"}, "token", nil, bus, func() string { return "정규장" }, true)
	// Same event as an LS JIF frame (sidecar code unmapped → it used to write sidecar "").
	if err := ls.handleFrame(ctx, 0, nil, "JIF", map[string]any{"tr_cd": "JIF"}, map[string]any{"jangubun": "1", "jstatus": "61"}, now); err != nil {
		t.Fatal(err)
	}

	client, err := marketdata.New(url)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	statuses, err := client.MarketStatuses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 1 || statuses[0].Market != "kospi" || statuses[0].Source != "kis" || statuses[0].Sidecar != "on" {
		t.Fatalf("market status rows = %+v, want only KIS kospi sidecar on", statuses)
	}
	active, err := client.ActiveVIs(ctx)
	if err != nil || len(active) != 0 {
		t.Fatalf("legacy LS or previous-day VI row surfaced as active: %+v err=%v", active, err)
	}
	// NXT-only VI on 005930, then a KRX release of 005930: the NXT row stays.
	for _, frame := range []string{"0|H0NXVIC0|001|" + today + "^005930^fixture^1^Y^000000^170500^1^1^1^1^1^1^1^N",
		"0|H0STVIC0|001|" + today + "^005930^fixture^1^N^090800^090600^1^1^1^1^1^1^1^N"} {
		frames, _, err := kis.decodeKIS([]byte(frame))
		if err != nil || len(frames) != 1 {
			t.Fatalf("decode: %v", err)
		}
		if err := kis.handleFrame(ctx, 0, nil, frames[0].trCd, frames[0].header, frames[0].body, now); err != nil {
			t.Fatal(err)
		}
	}
	active, err = client.ActiveVIs(ctx)
	if err != nil || len(active) != 1 || active[0].Code != "005930" || active[0].Axis != "nxt" {
		t.Fatalf("NXT VI must survive a KRX release of the same code: %+v err=%v", active, err)
	}
}
