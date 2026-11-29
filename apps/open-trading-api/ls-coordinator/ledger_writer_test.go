package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLedgerWriterSlowDiskKeepsHeartbeatAndDurableGrantOrder(t *testing.T) {
	for _, mode := range []string{"fsync", "ledger_lock"} {
		t.Run(mode, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			syncFile := func(file *os.File) error {
				if mode == "fsync" && calls.Add(1) == 2 {
					close(entered)
					<-release
				}
				return file.Sync()
			}
			c := newCoordinatorWithSync(filepath.Join(t.TempDir(), "ledger.jsonl"), map[string]time.Duration{"order": time.Millisecond}, nil, syncFile)
			defer c.Close()
			ctx, cancel := context.WithTimeout(context.Background(), testWaitLimit(t))
			defer cancel()
			if err := c.stateOp(func(_ map[string]*trState) {}); err != nil {
				t.Fatal(err)
			}
			unlocked := false
			if mode == "ledger_lock" {
				c.ledgerMu.Lock()
			}
			defer func() {
				if !unlocked {
					if mode == "ledger_lock" {
						c.ledgerMu.Unlock()
					} else {
						close(release)
					}
				}
			}()
			type answer struct {
				p   Permit
				err error
			}
			first := make(chan answer, 1)
			second := make(chan answer, 1)
			go func() {
				p, err := c.Acquire(ctx, AcquireRequest{Caller: "fixture", TR: "order", Lane: "execution", WorkUnit: "first"})
				first <- answer{p, err}
			}()
			if mode == "fsync" {
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal("sync not entered")
				}
			} else {
				waitQueued(t, c, 1, "first grant did not enter the scheduler")
			}
			firstGrant := c.ledgerTail()
			// Measure the stall from the ledger job's enqueue event. The
			// test goroutine can start earlier than the scheduler or writer.
			stall := time.NewTimer(time.Until(firstGrant.at.Add(ledgerStallLimit)))
			defer stall.Stop()
			heartbeat := time.NewTicker(50 * time.Millisecond)
			defer heartbeat.Stop()
		waitForStall:
			for {
				select {
				case got := <-first:
					t.Fatalf("permit before durable fsync: %+v", got)
				case <-heartbeat.C:
					if err := c.watchdogReady(); err != nil {
						t.Fatalf("disk wait stopped heartbeat: %v", err)
					}
				case <-stall.C:
					break waitForStall
				case <-ctx.Done():
					t.Fatal("ledger stall boundary not reached")
				}
			}
			if err := c.watchdogReady(); err != nil {
				t.Fatalf("disk wait stopped heartbeat: %v", err)
			}
			status := c.LedgerStatus()
			if status.Pending != 1 || !status.Stalled || !status.Durable || status.OldestMS < 5000 {
				t.Fatalf("ledger status=%+v", status)
			}
			if err := c.Ready(); err == nil || !strings.Contains(err.Error(), "ledger delayed") {
				t.Fatalf("ready=%v", err)
			}
			go func() {
				p, err := c.Acquire(ctx, AcquireRequest{Caller: "fixture", TR: "order", Lane: "execution", WorkUnit: "second"})
				second <- answer{p, err}
			}()
			waitQueued(t, c, 2, "second request did not queue while disk was blocked")
			// A scheduler operation still completes while disk is blocked.
			checked := make(chan error, 1)
			go func() { checked <- c.stateOp(func(_ map[string]*trState) {}) }()
			select {
			case err := <-checked:
				if err != nil {
					t.Fatalf("scheduler operation failed: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("scheduler blocked on disk")
			}
			if c.LedgerStatus().Pending != 1 {
				t.Fatal("stalled ledger admitted another grant")
			}
			select {
			case got := <-first:
				t.Fatalf("first permit before disk release: %+v", got)
			case got := <-second:
				t.Fatalf("second permit before disk release: %+v", got)
			default:
			}
			if mode == "ledger_lock" {
				c.ledgerMu.Unlock()
			} else {
				close(release)
			}
			unlocked = true
			var a, b answer
			select {
			case a = <-first:
			case <-ctx.Done():
				t.Fatal("first grant not delivered")
			}
			select {
			case <-firstGrant.done:
			default:
				t.Fatal("first permit arrived before durable ledger completion")
			}
			select {
			case b = <-second:
			case <-ctx.Done():
				t.Fatal("second grant not delivered")
			}
			if a.err != nil || b.err != nil || a.p.ID == b.p.ID {
				t.Fatalf("grants: %+v %+v", a, b)
			}
			data, err := os.ReadFile(c.ledger)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, line := range strings.Split(string(data), "\n") {
				var event map[string]any
				if json.Unmarshal([]byte(line), &event) == nil && event["kind"] == "grant" {
					ids = append(ids, event["id"].(string))
				}
			}
			if len(ids) != 2 || ids[0] != a.p.ID || ids[1] != b.p.ID {
				t.Fatalf("durable grant order=%v", ids)
			}
			if err := c.Ready(); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: blocked %dms; heartbeat alive; durable grants=%v", mode, status.OldestMS, ids)
		})
	}
}

func TestLedgerWriterSyncFailureReturnsNoPermit(t *testing.T) {
	var calls atomic.Int32
	c := newCoordinatorWithSync(filepath.Join(t.TempDir(), "ledger.jsonl"), map[string]time.Duration{"order": time.Millisecond}, nil, func(file *os.File) error {
		if calls.Add(1) == 2 {
			return errors.New("fixture fsync failure")
		}
		return file.Sync()
	})
	defer c.Close()
	for i := 0; i < 2; i++ {
		p, err := c.Acquire(context.Background(), AcquireRequest{Caller: "fixture", TR: "order", Lane: "execution"})
		if err == nil || p.ID != "" {
			t.Fatalf("failed sync delivered permit: %+v err=%v", p, err)
		}
	}
	if c.healthy.Load() || c.Ready() == nil {
		t.Fatal("durability failure remained ready")
	}
	if got := c.LedgerStatus(); got.Durable || !strings.Contains(got.Failure, "fixture fsync failure") {
		t.Fatalf("failure status=%+v", got)
	}
	watch := startWatchdog(c.stop, time.Millisecond, c.watchdogReady)
	select {
	case err := <-watch:
		if err == nil || !strings.Contains(err.Error(), "fixture fsync failure") {
			t.Fatalf("watchdog failure=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog missed permanent ledger failure")
	}
	c.mu.RLock()
	for _, count := range c.granted {
		if count != 0 {
			t.Error("failed grant counted")
		}
	}
	c.mu.RUnlock()
	c.Close()
	// A fresh process on the repaired disk regains durable admission.
	recovered := NewCoordinator(c.ledger, c.rates)
	defer recovered.Close()
	permit, err := recovered.Acquire(context.Background(), AcquireRequest{Caller: "fixture", TR: "order", Lane: "execution"})
	if err != nil || permit.ID == "" || recovered.Ready() != nil {
		t.Fatalf("repaired restart: %+v err=%v", permit, err)
	}
}

func TestLedgerWriterRealSchedulerDeadlockIsDetected(t *testing.T) {
	c := NewCoordinator(filepath.Join(t.TempDir(), "ledger.jsonl"), map[string]time.Duration{"read": time.Millisecond})
	entered, release := make(chan struct{}), make(chan struct{})
	defer c.Close()
	defer close(release)
	c.stateOps <- func(_ map[string]*trState) { close(entered); <-release }
	<-entered
	watch := startWatchdog(c.stop, 20*time.Millisecond, c.watchdogReady)
	select {
	case err := <-watch:
		if err == nil || !strings.Contains(err.Error(), "heartbeat stale") {
			t.Fatalf("watchdog=%v", err)
		}
	case <-time.After(schedulerHeartbeatLimit + time.Second):
		t.Fatal("watchdog missed a real scheduler deadlock")
	}
}

func TestLedgerWriterShutdownRestartKeepsOrdersOnce(t *testing.T) {
	blocked, release := make(chan struct{}), make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	var armed atomic.Bool
	var business atomic.Int32
	e, _ := testEgressWithLedgerFailure(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
			return
		}
		business.Add(1)
		_, _ = w.Write([]byte(`{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":"12345"}}`))
	}, func(entry map[string]any) error {
		if entry["kind"] == "grant" && entry["tr"] == "CSPAT00601" && armed.CompareAndSwap(true, false) {
			close(blocked)
			<-release
		}
		return nil
	})
	if _, err := e.token(context.Background(), "prod"); err != nil {
		t.Fatal(err)
	}
	request := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"OrdQty": 1}})
	armed.Store(true)
	ended := make(chan error, 1)
	go func() { _, err := e.Execute(context.Background(), request); ended <- err }()
	select {
	case <-blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("order grant not blocked")
	}
	e.coordinator.stopScheduling()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("shutdown delivered pending grant")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not resolve order caller")
	}
	close(release)
	released = true
	e.coordinator.Close()
	if business.Load() != 0 {
		t.Fatal("order sent before durable grant")
	}
	file, err := os.Open(e.coordinator.ledger)
	if err != nil {
		t.Fatal(err)
	}
	scan := bufio.NewScanner(file)
	grants, rejected := 0, 0
	for scan.Scan() {
		var row map[string]any
		_ = json.Unmarshal(scan.Bytes(), &row)
		if row["tr"] == "CSPAT00601" {
			if row["kind"] == "grant" {
				grants++
			}
			if row["kind"] == "shutdown_reject" {
				rejected++
			}
		}
	}
	_ = file.Close()
	if grants != 1 || rejected != 1 {
		t.Fatalf("pending order audit grants=%d rejected=%d", grants, rejected)
	}
	root := filepath.Dir(filepath.Dir(e.orderJournal.path))
	restart := func() *Egress {
		c := NewCoordinator(e.coordinator.ledger, e.coordinator.rates)
		t.Cleanup(c.Close)
		next, err := NewEgress(c, root)
		if err != nil {
			t.Fatal(err)
		}
		next.orderGuard.Clock = e.orderGuard.Clock
		return next
	}
	second := restart()
	sent, err := second.Execute(context.Background(), request)
	if err != nil || sent.Result != "success" || business.Load() != 1 {
		t.Fatalf("known unsent request lost: %+v err=%v calls=%d", sent, err, business.Load())
	}
	second.coordinator.Close()
	third := restart()
	duplicate, err := third.Execute(context.Background(), request)
	if err != nil || duplicate.Result != sent.Result || business.Load() != 1 {
		t.Fatalf("restart duplicated terminal order: %+v err=%v calls=%d", duplicate, err, business.Load())
	}
}

func TestLedgerWriterPreservesRecordNumbers(t *testing.T) {
	c := NewCoordinator(filepath.Join(t.TempDir(), "ledger.jsonl"), nil)
	defer c.Close()
	if err := c.appendEntry(map[string]any{"kind": "number_fixture", "value": int64(9223372036854775807)}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(c.ledger)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"value":9223372036854775807`) {
		t.Fatal("writer changed the original numeric record")
	}
}

func TestLedgerWriterBrokenStartupNeverBecomesReady(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(parent, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	c := NewCoordinator(filepath.Join(parent, "ledger.jsonl"), map[string]time.Duration{"order": time.Millisecond})
	defer c.Close()
	if c.Ready() == nil || c.LedgerStatus().Failure == "" {
		t.Fatal("broken startup became ready or lost failure cause")
	}
	p, err := c.Acquire(context.Background(), AcquireRequest{Caller: "fixture", TR: "order", Lane: "execution"})
	if err == nil || p.ID != "" || c.watchdogReady() == nil {
		t.Fatalf("broken startup admitted permit or suppressed restart: %+v err=%v", p, err)
	}
}
