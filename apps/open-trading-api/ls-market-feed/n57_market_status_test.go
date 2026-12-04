package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// n57Redis requires an isolated loopback Redis (REDIS_TEST_URL, DB 15, not 6379/6416).
func n57Redis(t *testing.T) *redis.Client {
	t.Helper()
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL must point to an isolated Redis container")
	}
	opt, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(opt.Addr)
	if err != nil || opt.DB != 15 || !net.ParseIP(host).IsLoopback() || port == "6379" || port == "6416" {
		t.Fatal("test requires an isolated non-default loopback Redis port and DB 15")
	}
	rdb := redis.NewClient(opt)
	t.Cleanup(func() {
		rdb.Del(context.Background(), marketStatusKey, marketStatusRaw)
		_ = rdb.Close()
	})
	rdb.Del(context.Background(), marketStatusKey, marketStatusRaw)
	return rdb
}

// n57Restart builds a fresh shard (empty snapshots) on the given Redis, like a receiver restart.
func n57Restart(t *testing.T, rdb *redis.Client) *Shard {
	t.Helper()
	bus := &RedisBus{rdb: rdb}
	s := NewKISShard(1, Config{FeedMode: "unified", KISHTSID: "fixture-private-id"}, kisKey{ID: kisOrderKeyID, Active: true, SharedWithOrder: true}, nil, nil, nil, bus, nil)
	s.domesticSession = func() SessionState {
		return SessionState{CalendarState: "KnownOpen", IsTradingDay: true, MarketTradingDate: "20261005"}
	}
	s.kis.entry = newKISEntryState(map[string][]string{"kospi": {"005930", "000660"}, "kosdaq": {"035900"}})
	s.resetKISEntry(s.kisBusinessDate())
	return s
}

func n57Deliver(t *testing.T, s *Shard, code string) error {
	t.Helper()
	frames, _, err := s.decodeKIS([]byte("0|" + kisMarketTR + "|001|005930^N^^" + code + "^^^^^N^N^"))
	if err != nil || len(frames) != 1 {
		t.Fatalf("decode: %v", err)
	}
	return s.handleFrame(context.Background(), 0, nil, kisMarketTR, frames[0].header, frames[0].body, time.Now())
}

func n57Row(t *testing.T, rdb *redis.Client) map[string]string {
	t.Helper()
	raw, err := rdb.HGet(context.Background(), marketStatusKey, "kospi").Result()
	if err != nil {
		t.Fatal(err)
	}
	row := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		t.Fatal(err)
	}
	return row
}

func n57Seed(t *testing.T, rdb *redis.Client, fields map[string]string) {
	t.Helper()
	fields["source"], fields["business_date"], fields["market"], fields["axis"] = providerKIS, "20261005", "kospi", "krx"
	raw, _ := json.Marshal(fields)
	if err := rdb.HSet(context.Background(), marketStatusKey, "kospi", raw).Err(); err != nil {
		t.Fatal(err)
	}
}

func TestN57RestartKeepsLatchedHaltsAndUnconfirms(t *testing.T) {
	for _, code := range []string{"112", "F06", "121"} {
		rdb := n57Redis(t)
		n57Seed(t, rdb, map[string]string{"temporary_halt": "on", "circuit": "on", "sidecar_sell": "on", "sidecar_buy": "off", "sidecar": "on"})
		s := n57Restart(t, rdb)
		if err := n57Deliver(t, s, code); err != nil {
			t.Fatal(err)
		}
		row := n57Row(t, rdb)
		if row["temporary_halt"] != "on" || row["circuit"] != "on" || row["sidecar_sell"] != "on" || row["sidecar"] != "on" {
			t.Fatalf("%s: latched on was overwritten: %v", code, row)
		}
		if row["sidecar_buy"] != "unknown" {
			t.Fatalf("%s: unobserved latch not unknown: %v", code, row)
		}
		if c := s.kis.entry.markets["krx:kospi"]; c.State != "unconfirmed" || c.Measured {
			t.Fatalf("%s: confirmed after restart: %+v", code, c)
		}
	}
}

func TestN57RestartOverCleanRowIsUnverified(t *testing.T) {
	for _, code := range []string{"112", "F06"} {
		rdb := n57Redis(t)
		n57Seed(t, rdb, map[string]string{"temporary_halt": "off", "circuit": "off", "sidecar_sell": "off", "sidecar_buy": "off", "sidecar": "off"})
		s := n57Restart(t, rdb)
		if err := n57Deliver(t, s, code); err != nil {
			t.Fatal(err)
		}
		row := n57Row(t, rdb)
		if row["circuit"] != "unknown" || row["temporary_halt"] != "unknown" || row["sidecar"] != "unknown" {
			t.Fatalf("%s: restart over a clean row must be unknown: %v", code, row)
		}
		if c := s.kis.entry.markets["krx:kospi"]; c.State != "unconfirmed" || c.Reason != "market_status_restart_unverified" {
			t.Fatalf("%s: %+v", code, c)
		}
	}
}

func TestN57RestoreFailureWritesNothing(t *testing.T) {
	rdb := n57Redis(t)
	if err := rdb.HSet(context.Background(), marketStatusKey, "kospi", "{not json").Err(); err != nil {
		t.Fatal(err)
	}
	s := n57Restart(t, rdb)
	if err := n57Deliver(t, s, "112"); err == nil {
		t.Fatal("damaged row must surface an error")
	}
	if raw, _ := rdb.HGet(context.Background(), marketStatusKey, "kospi").Result(); raw != "{not json" {
		t.Fatalf("row was overwritten: %s", raw)
	}
	if s.kis.entry.snapshots["krx:kospi"] != nil || s.kis.entry.markets["krx:kospi"].Reason != "market_status_restore_failed" {
		t.Fatal("state not fail-closed")
	}
}

func TestN57MidSessionEmptyStartIsUnknown(t *testing.T) {
	rdb := n57Redis(t)
	s := n57Restart(t, rdb)
	if err := n57Deliver(t, s, "121"); err != nil {
		t.Fatal(err)
	}
	row := n57Row(t, rdb)
	if row["circuit"] != "unknown" || row["temporary_halt"] != "unknown" || row["sidecar"] != "unknown" {
		t.Fatalf("mid-session start must be unknown: %v", row)
	}
	if c := s.kis.entry.markets["krx:kospi"]; c.State != "unconfirmed" || c.Reason != "market_status_history_incomplete" {
		t.Fatalf("%+v", c)
	}
}

func TestN57CleanOpenStartConfirmsOff(t *testing.T) {
	for _, seed := range []bool{false, true} {
		for _, code := range []string{"110", "112"} {
			rdb := n57Redis(t)
			if seed { // previous day's latched row must not carry over
				n57Seed(t, rdb, map[string]string{"temporary_halt": "on", "circuit": "on", "sidecar": "on"})
				raw, _ := json.Marshal(map[string]string{"source": providerKIS, "business_date": "20261002", "market": "kospi", "axis": "krx", "circuit": "on", "temporary_halt": "on", "sidecar": "on"})
				rdb.HSet(context.Background(), marketStatusKey, "kospi", raw)
			}
			s := n57Restart(t, rdb)
			if err := n57Deliver(t, s, code); err != nil {
				t.Fatal(err)
			}
			row := n57Row(t, rdb)
			for _, f := range []string{"temporary_halt", "circuit", "sidecar_sell", "sidecar_buy", "sidecar"} {
				if row[f] != "off" {
					t.Fatalf("%s %s: %v", code, f, row)
				}
			}
			if c := s.kis.entry.markets["krx:kospi"]; c.State != "confirmed" {
				t.Fatalf("%+v", c)
			}
		}
	}
}

func TestN57AtomicMergeNeverOverwritesOn(t *testing.T) {
	rdb := n57Redis(t)
	n57Seed(t, rdb, map[string]string{"temporary_halt": "on", "circuit": "on", "sidecar_sell": "on", "sidecar_buy": "off", "sidecar": "on"})
	bus := &RedisBus{rdb: rdb}
	empty := map[string]string{"market": "kospi", "axis": "krx", "source": providerKIS, "business_date": "20261005",
		"temporary_halt": "", "circuit": "", "sidecar_sell": "", "sidecar_buy": "", "sidecar": ""}
	merged, err := bus.PublishMarketStatus(context.Background(), empty, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if merged["temporary_halt"] != "on" || merged["circuit"] != "on" || merged["sidecar_sell"] != "on" || merged["sidecar"] != "on" || merged["sidecar_buy"] != "off" {
		t.Fatalf("empty latch map overwrote Redis: %v", merged)
	}
	if n57Row(t, rdb)["circuit"] != "on" {
		t.Fatal("stored row lost circuit")
	}
}
