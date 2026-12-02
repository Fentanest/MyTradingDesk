package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestReadinessWithIdleLSStandbys(t *testing.T) {
	bus, _ := observationTestBus(t, nil)
	feed := &Feed{bus: bus}
	feed.setInitState("streaming", nil)
	cfg := Config{Subscribe: []string{"trade"}}
	system := NewShard(0, cfg, "fixture", nil, bus, nil, true)
	worker := NewShard(1, cfg, "fixture", nil, bus, nil, false)
	spare := NewShard(2, cfg, "fixture", nil, bus, nil, false)
	kis := NewKISShard(3, cfg, kisKey{ID: kisOrderKeyID, SharedWithOrder: true}, nil, nil, nil, bus, nil)
	shards := []*Shard{system, worker, spare, kis}
	for _, shard := range shards[:3] {
		shard.wsSessionSlot = strconv.Itoa(shard.id)
	}
	for _, shard := range []*Shard{system, kis} {
		shard.connected.Store(true)
		shard.subscribed.Store(int64(len(shard.registrations())))
	}
	feed.shards.Store(&shards)

	assertHealth := func(t *testing.T, wantShards, wantConnected int, wantErrorID int) {
		t.Helper()
		wantReady := wantErrorID < 0
		wantCode, wantStatus := http.StatusOK, "ok"
		if !wantReady {
			wantCode, wantStatus = http.StatusServiceUnavailable, "degraded"
		}
		c := countShards(shards)
		if c.shards != wantShards || c.connected != wantConnected || feedHealthStatus(true, c) != wantStatus {
			t.Errorf("shards=%d connected=%d status=%s, want %d/%d %s", c.shards, c.connected, feedHealthStatus(true, c), wantShards, wantConnected, wantStatus)
		}
		response := httptest.NewRecorder()
		feed.readyHealthHandler(response, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
		var health struct {
			Ready     bool               `json:"ready"`
			Status    string             `json:"status"`
			Shards    int                `json:"shards"`
			Connected int                `json:"connected_shards"`
			Sockets   []feedSocketStatus `json:"sockets"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &health); err != nil {
			t.Fatal(err)
		}
		if response.Code != wantCode || health.Ready != wantReady || health.Status != wantStatus ||
			health.Shards != wantShards || health.Connected != wantConnected || len(health.Sockets) != wantShards {
			t.Errorf("/health/ready HTTP %d: %+v", response.Code, health)
		}
		foundError := false
		for _, socket := range health.Sockets {
			want := "ok"
			if socket.ID == wantErrorID {
				want, foundError = "error", true
			}
			if socket.ID == spare.id || socket.Status != want {
				t.Errorf("unexpected socket: %+v", socket)
			}
		}
		if foundError == wantReady {
			t.Errorf("socket error present=%v, want %v for shard %d", foundError, !wantReady, wantErrorID)
		}
	}

	t.Run("empty_standbys", func(t *testing.T) {
		assertHealth(t, 2, 2, -1)
	})
	t.Run("required_socket_disconnected", func(t *testing.T) {
		for _, shard := range []*Shard{system, kis} {
			shard.connected.Store(false)
			assertHealth(t, 2, 1, shard.id)
			shard.connected.Store(true)
		}
	})
	t.Run("demand_wakes_standby", func(t *testing.T) {
		symbol := usSymbol("NAS", "AAPL")
		for _, tc := range []struct {
			name   string
			assign func(*Shard)
		}{
			{"planned_registration", func(shard *Shard) {
				shard.setPlannedRegistrations(sessionPlan{Rows: []plannedRegistration{{Sub: Sub{"GSC", "NASAAPL"}, Symbol: symbol}}})
			}},
			{"symbol", func(shard *Shard) { shard.AddSymbols([]Symbol{symbol}) }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				worker := NewShard(1, cfg, "fixture", nil, bus, nil, false)
				shards[1] = worker
				assertHealth(t, 2, 2, -1)
				tc.assign(worker)
				select {
				case <-worker.registerWake:
				default:
					t.Fatal("standby was not notified of new demand")
				}
				assertHealth(t, 3, 2, worker.id)
				worker.connected.Store(true)
				worker.subscribed.Store(int64(len(worker.registrations())))
				assertHealth(t, 3, 3, -1)
			})
		}
	})
}

func TestFeedHealthStatusReflectsCoreShardConnectivity(t *testing.T) {
	cases := []struct {
		name    string
		redisOK bool
		counts  feedCounters
		want    string
	}{
		{"all core shards connected", true, feedCounters{shards: 3, connected: 3}, "ok"},
		{"redis unavailable", false, feedCounters{shards: 3, connected: 3}, "degraded"},
		{"no core shards", true, feedCounters{}, "degraded"},
		{"partial core connection", true, feedCounters{shards: 3, connected: 2}, "degraded"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := feedHealthStatus(tc.redisOK, tc.counts); got != tc.want {
				t.Fatalf("feedHealthStatus=%q want %q", got, tc.want)
			}
		})
	}
}

func TestEphemeralHealthKeysOutliveSeveralPublishIntervals(t *testing.T) {
	if sessionStateTTL < 3*sessionPublishInterval {
		t.Fatalf("session TTL %s is shorter than three publish intervals", sessionStateTTL)
	}
	if feedStatusTTL < 3*statusPublishInterval {
		t.Fatalf("feed status TTL %s is shorter than three publish intervals", feedStatusTTL)
	}
}

func TestSocketStatusesKeepPerShardSubscriptionAndTickFacts(t *testing.T) {
	cfg := Config{Subscribe: []string{"trade", "quote"}}
	shard := NewShard(7, cfg, "token", []Symbol{usSymbol("NAS", "AAPL")}, nil, func() string { return "정규장" }, false)
	shard.quotes.setLive("us:AAPL", true) // trade + orderbook
	shard.connected.Store(true)
	shard.subscribed.Store(2)
	observed := time.Date(2026, 9, 5, 13, 14, 15, 0, time.UTC)
	shard.lastTickAt.Store(observed.UnixMilli())
	shard.reconnects.Store(3)

	got := socketStatuses([]*Shard{shard})
	if len(got) != 1 {
		t.Fatalf("socket statuses=%d, want 1", len(got))
	}
	status := got[0]
	if status.ID != 7 || status.Market != "us" || status.Status != "ok" {
		t.Fatalf("socket identity/status mismatch: %+v", status)
	}
	if status.Subscribed != 2 || status.Total != 2 || status.LastTickAt != observed.Format(time.RFC3339Nano) || status.Reconnects != 3 {
		t.Fatalf("socket counters mismatch: %+v", status)
	}

	shard.subscribed.Store(1)
	if partial := socketStatuses([]*Shard{shard})[0]; partial.Status != "error" {
		t.Fatalf("partial subscription must be red/error: %+v", partial)
	}
}

func TestOneDisconnectedSocketTurnsOnlyItsOwnCellRed(t *testing.T) {
	cfg := Config{Subscribe: []string{"trade"}}
	green := NewShard(1, cfg, "token", []Symbol{usSymbol("NAS", "AAPL")}, nil, func() string { return "정규장" }, false)
	red := NewShard(2, cfg, "token", []Symbol{usSymbol("NAS", "MSFT")}, nil, func() string { return "정규장" }, false)
	green.connected.Store(true)
	green.subscribed.Store(1)
	red.connected.Store(false)
	red.subscribed.Store(0)

	got := socketStatuses([]*Shard{green, red})
	if got[0].Status != "ok" || got[1].Status != "error" {
		t.Fatalf("one disconnect leaked into another socket cell: %+v", got)
	}
}
