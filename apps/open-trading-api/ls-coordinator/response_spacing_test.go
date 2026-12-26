package main

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"
)

func TestResponseGuardActualEgressAcrossReadTRs(t *testing.T) {
	for _, tr := range []string{"g3203", "g3204", "t8451"} {
		t.Run(tr, func(t *testing.T) {
			var mu sync.Mutex
			var starts, ends []time.Time
			entered := make(chan struct{})
			release := make(chan struct{})
			egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
					return
				}
				mu.Lock()
				n := len(starts)
				now := time.Now()
				early := n > 0 && (len(ends) == 0 || now.Sub(ends[len(ends)-1]) < 500*time.Millisecond)
				starts = append(starts, now)
				mu.Unlock()
				if n == 0 {
					close(entered)
					<-release
				}
				mu.Lock()
				ends = append(ends, time.Now())
				mu.Unlock()
				if early {
					w.WriteHeader(500)
					_, _ = w.Write([]byte(`{"rsp_cd":"IGW00201"}`))
					return
				}
				_, _ = w.Write([]byte(`{"rsp_cd":"00000"}`))
			})
			egress.now = time.Now // actual wire timing; no fixed business-clock fixture
			req := executeFixture(tr, "background", map[string]any{tr + "InBlock": map[string]any{"symbol": "AAPL", "shcode": "005930", "exchcd": "82", "exchgubun": "K"}})
			req.MaxPhysicalAttempts = 1
			first := make(chan ExecuteResponse, 1)
			go func() {
				r, e := egress.Execute(context.Background(), req)
				if e != nil {
					r.Result = e.Error()
				}
				first <- r
			}()
			<-entered
			req.RequestID = "req-second"
			req.LogicalWorkID = "work-second"
			second := make(chan ExecuteResponse, 1)
			go func() {
				r, e := egress.Execute(context.Background(), req)
				if e != nil {
					r.Result = e.Error()
				}
				second <- r
			}()
			time.Sleep(30 * time.Millisecond)
			mu.Lock()
			during := len(starts)
			mu.Unlock()
			close(release)
			a, b := <-first, <-second
			if during != 1 || a.Status != 200 || b.Status != 200 {
				t.Fatalf("during=%d first=%+v second=%+v", during, a, b)
			}
			mu.Lock()
			gap := starts[1].Sub(ends[0])
			mu.Unlock()
			if gap < 500*time.Millisecond {
				t.Fatalf("wire response gap=%s", gap)
			}
			t.Logf("%s response-complete to next actual send=%s", tr, gap)
		})
	}
}

func TestResponseGuardDueValuesAndExecutionUnchanged(t *testing.T) {
	at := time.Date(2026, 11, 12, 5, 0, 0, 0, time.UTC)
	ctx := context.Background()
	reads := []*pending{{id: "read", lane: LaneInteractive, request: AcquireRequest{TR: "test-read"}, ctx: ctx}}
	for _, tc := range []struct {
		name string
		now  time.Time
		want int
	}{
		{"just_completed", at, -1}, {"before_guard", at.Add(499 * time.Millisecond), -1}, {"guard_elapsed", at.Add(500 * time.Millisecond), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &trState{nextAllowed: at.Add(-time.Second), responseReady: at.Add(responseProtectionInterval)}
			i, wake := choose(reads, map[string]*trState{"test-read": state}, tc.now)
			if i != tc.want {
				t.Fatalf("index=%d want=%d wake=%s", i, tc.want, wake)
			}
			if i < 0 && !wake.Equal(at.Add(500*time.Millisecond)) {
				t.Fatalf("wake=%s", wake)
			}
		})
	}
	for tr, contract := range officialTRContracts() {
		if !contract.Order {
			continue
		}
		// Same baseline due, even if stale read-side guard data were present.
		state := &trState{nextAllowed: at, responseReady: at.Add(time.Hour), inFlightID: "read", inFlightUntil: at.Add(time.Minute)}
		p := []*pending{{id: "order", lane: LaneExecution, request: AcquireRequest{TR: tr}, ctx: ctx}}
		old, _ := choose(p, map[string]*trState{tr: {nextAllowed: at}}, at)
		got, _ := choose(p, map[string]*trState{tr: state}, at)
		if old != 0 || got != old {
			t.Fatalf("order %s baseline=%d changed=%d", tr, old, got)
		}
	}
	// Account-critical and an interactive read can share one key/TR. Pool
	// selection must also bypass only the extra gate for the execution lane.
	egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {})
	egress.coordinator.stateOp(func(states map[string]*trState) {
		key := egress.pool.key.ID
		s := poolState(states, key, "t0424")
		s.nextAllowed = at
		s.responseReady = at.Add(time.Hour)
		s.inFlightID = "read"
		s.inFlightUntil = at.Add(time.Minute)
		p := []*pending{{id: "critical", lane: LaneExecution, request: AcquireRequest{TR: "t0424"}, ctx: ctx}}
		i, _, _ := egress.coordinator.choosePool(p, states, at)
		if i != 0 {
			t.Errorf("execution lane delayed by response gate: %d", i)
		}
	})
}

func TestResponseGuardMissingCompletionUsesTransportDeadline(t *testing.T) {
	c := NewCoordinator(t.TempDir()+"/ledger.jsonl", map[string]time.Duration{"read": time.Millisecond})
	defer c.Close()
	req := AcquireRequest{Caller: "fixture", TR: "read", Lane: "interactive", hold: true}
	first, err := c.Acquire(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(50 * time.Millisecond)
	if err = c.BeginSend(first, "", deadline); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	next, err := c.Acquire(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := time.Parse(time.RFC3339Nano, next.GrantedAt)
	if at.Before(deadline.Add(500 * time.Millisecond)) {
		t.Fatalf("missing callback released early: %s", at)
	}
	c.Release(next)
}

func TestCallerCanceledOnlyExcludesHealthAndRetainsReport(t *testing.T) {
	for _, kind := range []string{"canceled", "deadline"} {
		t.Run(kind, func(t *testing.T) {
			stopHandler := make(chan struct{})
			defer close(stopHandler)
			started := make(chan struct{})
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			var ctx context.Context = parent
			endCall := func() { cancel() }
			if kind == "deadline" {
				deadline := testkit.NewManualDeadline(parent)
				ctx, endCall = deadline, deadline.Expire
			}
			egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
					return
				}
				// End the caller's budget only after preparation and dispatch have
				// completed. This tests the in-flight transport outcome.
				close(started)
				endCall()
				select {
				case <-r.Context().Done():
				case <-stopHandler:
				}
			})
			tr := "t8451"
			req := executeFixture(tr, "interactive", map[string]any{tr + "InBlock": map[string]any{"shcode": "005930", "exchgubun": "K"}})
			req.MaxPhysicalAttempts = 1
			key := egress.pool.key.ID
			egress.coordinator.stateOp(func(states map[string]*trState) { poolState(states, key, tr).failures = 11 })
			result, _ := egress.Execute(ctx, req)
			select {
			case <-started:
			default:
				t.Fatal("request expired before reaching the TR handler")
			}
			egress.coordinator.stateOp(func(states map[string]*trState) {
				s := poolState(states, key, tr)
				want := 11
				if kind == "deadline" {
					want = 12
				}
				if s.failures != want || s.circuitOpen.IsZero() != (kind == "canceled") {
					t.Errorf("%s failures=%d circuit=%s", kind, s.failures, s.circuitOpen)
				}
				if _, ok := egress.coordinator.progress[progressKey(Report{Caller: req.Caller, TR: tr, WorkUnit: req.LogicalWorkID})]; ok {
					t.Error("Done progress was not removed")
				}
			})
			egress.coordinator.mu.RLock()
			count := egress.coordinator.results[rateKey(key, tr)+"|"+result.Result]
			egress.coordinator.mu.RUnlock()
			if result.Result != "transport_error" || count != 1 {
				t.Fatalf("result=%s count=%d", result.Result, count)
			}
			f, err := os.Open(egress.coordinator.ledger)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			reports, terminals := 0, 0
			scan := bufio.NewScanner(f)
			for scan.Scan() {
				var event struct {
					Kind   string `json:"kind"`
					Report Report `json:"report"`
				}
				if json.Unmarshal(scan.Bytes(), &event) != nil {
					continue
				}
				if event.Kind == "report" && event.Report.TR == tr && event.Report.Done {
					reports++
				}
				if event.Kind == "send_terminal" {
					terminals++
				}
			}
			if reports != 1 || terminals < 1 {
				t.Fatalf("reports=%d terminals=%d", reports, terminals)
			}
		})
	}
}
