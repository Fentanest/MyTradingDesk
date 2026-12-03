package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

const (
	viSnapshotUnverified = "vi_initial_snapshot_unverified"
	viSnapshotBudget     = "vi_initial_snapshot_budget_exceeded"
)

type viSnapshotTarget struct {
	axis, code, division, exchange string
}

func (t viSnapshotTarget) confirmationKey() string {
	if t.axis == "krx" {
		return t.axis
	}
	return t.axis + ":" + t.code
}

func (t viSnapshotTarget) eventField() string {
	return marketdata.VIEventField(t.axis, t.code, t.exchange)
}

func watchBotVITargets(c *fiber.Ctx) []viSnapshotTarget {
	if c.Get("X-MTD-Internal-Caller") != "watch-bot" {
		return nil
	}
	axis, venues := strings.Clone(c.Query("axis")), c.Query("venues")
	var divisions []string
	switch axis {
	case "krx":
		if venues == "" || venues == "krx" {
			divisions = []string{"J"}
		}
	case "nxt":
		if venues == "" || venues == "nxt" {
			divisions = []string{"NX"}
		}
	case "unified":
		switch venues {
		case "krx":
			divisions = []string{"J"}
		case "nxt":
			divisions = []string{"NX"}
		case "", "krx,nxt":
			divisions = []string{"J", "NX"}
		}
	}
	rawCodes := c.Query("codes")
	if len(divisions) == 0 || len(rawCodes) > 32*7-1 {
		return nil
	}
	var targets []viSnapshotTarget
	seen := make(map[string]bool)
	for _, raw := range strings.Split(rawCodes, ",") {
		if !domesticShortCode.MatchString(raw) {
			return nil
		}
		if seen[raw] {
			continue
		}
		seen[raw] = true
		code := strings.Clone(raw)
		for _, division := range divisions {
			target := viSnapshotTarget{axis: axis, code: code, division: division}
			if axis == "unified" {
				target.exchange = "1"
				if division == "NX" {
					target.exchange = "2"
				}
			}
			targets = append(targets, target)
		}
	}
	return targets
}

type viSnapshotScope struct {
	generation  uint64
	incarnation string
	date        string
}

type viSnapshotKey struct {
	scope    viSnapshotScope
	revision uint64
	target   viSnapshotTarget
}

func initialVIKey(status map[string]string, safety marketdata.EntrySafety, target viSnapshotTarget) (viSnapshotKey, bool) {
	conf := safety.VI[target.confirmationKey()]
	key := viSnapshotKey{
		scope:    viSnapshotScope{safety.SocketGeneration, status["bus_contract_v2_incarnation"], safety.BusinessDate},
		revision: conf.RegistrationRevision,
		target:   target,
	}
	ready := safety.Connected && safety.Provider == "kis" && safety.SocketGeneration > 0 &&
		conf.State == "confirmed" && conf.Measured && (target.axis == "krx" || conf.RegistrationRevision > 0)
	return key, ready
}

type viSnapshotResult struct {
	state, reason string
	startedAt     int64
	expires       time.Time
}

type viSnapshotCheck struct {
	key    viSnapshotKey
	result viSnapshotResult
}

type viSnapshotFlight struct {
	done   chan struct{}
	result viSnapshotResult
}

type VISnapshotVerifier struct {
	init sync.Once
	mu   sync.Mutex
	// Only the latest feed generation and one revision per target are cached.
	scope       viSnapshotScope
	observedAt  int64
	cache       map[viSnapshotTarget]viSnapshotCheck
	flights     map[viSnapshotKey]*viSnapshotFlight
	callSlot    chan struct{}
	budgetUntil time.Time
	timeout     time.Duration
	activeTTL   time.Duration
	cooldown    time.Duration
}

func NewVISnapshotVerifier() *VISnapshotVerifier {
	return &VISnapshotVerifier{}
}

func (v *VISnapshotVerifier) verify(ctx context.Context, client *kis.Client, key viSnapshotKey, observedAt int64) viSnapshotResult {
	v.init.Do(func() {
		v.cache = make(map[viSnapshotTarget]viSnapshotCheck)
		v.flights = make(map[viSnapshotKey]*viSnapshotFlight)
		v.callSlot = make(chan struct{}, 1)
		if v.timeout == 0 {
			v.timeout = 2 * time.Second
		}
		if v.activeTTL == 0 {
			v.activeTTL = 5 * time.Second
		}
		if v.cooldown == 0 {
			v.cooldown = 5 * time.Second
		}
	})

	v.mu.Lock()
	if key.scope != v.scope {
		if observedAt < v.observedAt {
			v.mu.Unlock()
			return viSnapshotResult{reason: viSnapshotUnverified}
		}
		v.scope = key.scope
		clear(v.cache)
	}
	v.observedAt = max(v.observedAt, observedAt)
	if cached, ok := v.cache[key.target]; ok && cached.key == key &&
		(cached.result.expires.IsZero() || time.Now().Before(cached.result.expires)) {
		v.mu.Unlock()
		return cached.result
	}
	if flight, ok := v.flights[key]; ok {
		v.mu.Unlock()
		select {
		case <-flight.done:
			return flight.result
		case <-ctx.Done():
			return viSnapshotResult{reason: viSnapshotBudget}
		}
	}
	if time.Now().Before(v.budgetUntil) {
		v.mu.Unlock()
		return viSnapshotResult{reason: viSnapshotBudget}
	}
	flight := &viSnapshotFlight{done: make(chan struct{})}
	v.flights[key] = flight
	v.mu.Unlock()

	callCtx, cancel := context.WithTimeout(ctx, v.timeout)
	defer cancel()
	result := v.check(callCtx, client, key)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.scope == key.scope && v.cache[key.target].key.revision <= key.revision {
		v.cache[key.target] = viSnapshotCheck{key: key, result: result}
	}
	flight.result = result
	delete(v.flights, key)
	close(flight.done)
	return result
}

func (v *VISnapshotVerifier) check(ctx context.Context, client *kis.Client, key viSnapshotKey) viSnapshotResult {
	select {
	case <-ctx.Done():
		return v.budgetFailure()
	case v.callSlot <- struct{}{}:
		defer func() { <-v.callSlot }()
	}
	// Check again after waiting. A different key can exhaust PROD while this
	// caller is queued; it must see the cooldown before starting another read.
	v.mu.Lock()
	budgetUntil := v.budgetUntil
	current := v.scope == key.scope
	v.mu.Unlock()
	if time.Now().Before(budgetUntil) {
		return viSnapshotResult{reason: viSnapshotBudget, expires: budgetUntil}
	}
	unverified := func() viSnapshotResult {
		return viSnapshotResult{reason: viSnapshotUnverified, expires: time.Now().Add(v.cooldown)}
	}
	if client == nil || !current {
		return unverified()
	}
	startedAt := time.Now().UnixMilli()
	raw, err := client.VIStatusSnapshot(ctx, key.target.division, key.target.code)
	if errors.Is(err, kis.ErrVIStatusBudget) || errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return v.budgetFailure()
	}
	var reply struct {
		Code   string `json:"rt_cd"`
		Output struct {
			VI string `json:"vi_cls_code"`
		} `json:"output"`
	}
	if err != nil || json.Unmarshal(raw, &reply) != nil || reply.Code != "0" {
		return unverified()
	}
	switch reply.Output.VI {
	case "N":
		return viSnapshotResult{state: "N"}
	case "Y":
		return viSnapshotResult{state: "Y", startedAt: startedAt, expires: time.Now().Add(v.activeTTL)}
	default:
		return unverified()
	}
}

func (v *VISnapshotVerifier) budgetFailure() viSnapshotResult {
	v.mu.Lock()
	defer v.mu.Unlock()
	// Waiters timing out during an existing cooldown cannot prolong it.
	if !time.Now().Before(v.budgetUntil) {
		v.budgetUntil = time.Now().Add(v.cooldown)
	}
	return viSnapshotResult{reason: viSnapshotBudget, expires: v.budgetUntil}
}

func (d *Deps) verifyInitialVI(ctx context.Context, status map[string]string, safety marketdata.EntrySafety, targets []viSnapshotTarget) (map[viSnapshotTarget]viSnapshotCheck, []string) {
	results := make(map[viSnapshotTarget]viSnapshotCheck)
	var fields []string
	for _, target := range targets {
		key, ready := initialVIKey(status, safety, target)
		if !ready {
			continue
		}
		if d == nil || d.VISnapshots == nil {
			results[target] = viSnapshotCheck{key, viSnapshotResult{reason: viSnapshotUnverified}}
			continue
		}
		result := d.VISnapshots.verify(ctx, d.KIS, key, safety.ObservedAt)
		results[target] = viSnapshotCheck{key, result}
		if result.state == "Y" {
			fields = append(fields, target.eventField())
		}
	}
	return results, fields
}

func applyInitialVI(status map[string]string, safety *marketdata.EntrySafety, targets []viSnapshotTarget, results map[viSnapshotTarget]viSnapshotCheck, active []marketdata.VI, events map[string]int64) []marketdata.VI {
	blocked := make(map[string]string)
	for _, target := range targets {
		key, ready := initialVIKey(status, *safety, target)
		if !ready {
			continue
		}
		check, ok := results[target]
		switch {
		case !ok || key != check.key:
			blocked[target.confirmationKey()] = viSnapshotUnverified
		case check.result.reason != "":
			blocked[target.confirmationKey()] = check.result.reason
		case check.result.state == "Y" && events[target.eventField()] <= check.result.startedAt:
			if !slices.ContainsFunc(active, func(row marketdata.VI) bool {
				return row.Active && row.Code == target.code && row.Axis == target.axis &&
					(target.exchange == "" || row.KisExchClsCode == target.exchange)
			}) {
				active = append(active, marketdata.VI{Code: target.code, Axis: target.axis, Active: true,
					BusinessDate: safety.BusinessDate, KisExchClsCode: target.exchange})
			}
		}
	}
	for key, reason := range blocked {
		safety.VI[key] = marketdata.EntryConfirmation{State: "unconfirmed", Reason: reason, RegistrationRevision: safety.VI[key].RegistrationRevision}
	}
	return active
}
