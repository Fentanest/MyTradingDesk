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
	viSnapshotActive     = "vi_initial_snapshot_active"
)

type viSnapshotTarget struct {
	axis, code, division, exchange string
}

func (t viSnapshotTarget) confirmationKey() string {
	return t.axis + ":" + t.code
}

// legacySymbolVI recognizes a pre-D564 feed response for non-KRX axes: the
// axis-wide confirmation is vi_symbol_key_required and the old per-symbol
// confirmation key was already confirmed on the live socket.
func legacySymbolVI(safety marketdata.EntrySafety, target viSnapshotTarget) bool {
	return target.axis != "krx" && safety.VI[target.axis].Reason == "vi_symbol_key_required"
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

type viSnapshotEpoch struct {
	incarnation string
	date        string
}

type viSnapshotKey struct {
	epoch      viSnapshotEpoch
	generation uint64
	revision   uint64
	ackAt      int64
	target     viSnapshotTarget
}

func initialVIKey(status map[string]string, safety marketdata.EntrySafety, target viSnapshotTarget) (viSnapshotKey, bool) {
	legacy := legacySymbolVI(safety, target)
	var conf marketdata.EntryConfirmation
	if legacy {
		conf = safety.VI[target.confirmationKey()]
	} else {
		// All three axes register one business-date key and carry the axis-wide
		// waiting_for_vi_snapshot ACK evidence; candidate snapshots verify each
		// requested symbol/venue.
		conf = safety.VI[target.axis]
	}
	now := time.Now()
	today := marketdata.TodayKST(now)
	incarnation := status["bus_contract_v2_incarnation"]
	if safety.Provider != "kis" || incarnation == "" || conf.RegistrationRevision == 0 ||
		!conf.Socket.Current(today, now) || safety.ObservedAt <= 0 || safety.ObservedAt > now.UnixMilli() ||
		now.UnixMilli()-safety.ObservedAt > (20*time.Second).Milliseconds() {
		return viSnapshotKey{}, false
	}
	key := viSnapshotKey{
		epoch:      viSnapshotEpoch{incarnation, today},
		generation: conf.Socket.Generation,
		revision:   conf.RegistrationRevision,
		target:     target,
	}
	if legacy {
		return key, conf.State == "confirmed" && conf.Measured &&
			conf.LastConfirmedAt > 0 && conf.LastConfirmedAt <= safety.ObservedAt
	}
	key.ackAt = conf.RegistrationAckAt
	return key, conf.State == "unconfirmed" && conf.Reason == marketdata.KRXVIWaitingForSnapshot &&
		key.ackAt > 0 && key.ackAt <= safety.ObservedAt
}

type viSnapshotResult struct {
	state, reason string
	startedAt     int64
	verifiedAt    int64
	expires       time.Time
}

type viSnapshotCheck struct {
	key    viSnapshotKey
	result viSnapshotResult
}

type viSnapshotCacheEntry struct {
	viSnapshotCheck
	observedAt int64
}

type viSnapshotFlight struct {
	done   chan struct{}
	result viSnapshotResult
}

type VISnapshotVerifier struct {
	init sync.Once
	mu   sync.Mutex
	// Each target retains one socket/revision within the current feed epoch.
	epoch       viSnapshotEpoch
	observedAt  int64
	cache       map[viSnapshotTarget]viSnapshotCacheEntry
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
		v.cache = make(map[viSnapshotTarget]viSnapshotCacheEntry)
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
	if key.epoch != v.epoch {
		if observedAt < v.observedAt {
			v.mu.Unlock()
			return viSnapshotResult{reason: viSnapshotUnverified}
		}
		v.epoch = key.epoch
		clear(v.cache)
	}
	v.observedAt = max(v.observedAt, observedAt)
	cached := v.cache[key.target]
	if cached.observedAt > observedAt {
		v.mu.Unlock()
		return viSnapshotResult{reason: viSnapshotUnverified}
	}
	if cached.key != key {
		cached = viSnapshotCacheEntry{viSnapshotCheck: viSnapshotCheck{key: key}}
	}
	cached.observedAt = observedAt
	v.cache[key.target] = cached
	if (cached.result.state != "" || cached.result.reason != "") &&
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
	if latest := v.cache[key.target]; latest.key == key {
		latest.result = result
		v.cache[key.target] = latest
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
	current := v.cache[key.target].key == key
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
		return viSnapshotResult{state: "N", startedAt: startedAt, verifiedAt: time.Now().UnixMilli()}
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
		// Even a REST N must not turn a damaged active row into absence.
		fields = append(fields, target.eventField())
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
	}
	return results, fields
}

func viRowMatchesTarget(row marketdata.VI, target viSnapshotTarget) bool {
	if row.Axis != target.axis || row.Code != target.code {
		return false
	}
	if target.exchange == "" {
		return true
	}
	// An older unified row without an exchange tag cannot prove either venue
	// inactive; fail closed by treating it as covering this venue.
	return row.KisExchClsCode == "" || row.KisExchClsCode == target.exchange
}

func viSnapshotFailureRank(reason string) int {
	switch reason {
	case viSnapshotActive:
		return 3
	case viSnapshotBudget:
		return 2
	default:
		return 1
	}
}

func applyInitialVI(status map[string]string, safety *marketdata.EntrySafety, targets []viSnapshotTarget, results map[viSnapshotTarget]viSnapshotCheck, active []marketdata.VI, events map[string]int64) []marketdata.VI {
	type verifiedVI struct {
		result   viSnapshotResult
		axis     string
		revision uint64
	}
	failures := map[string]string{}
	verified := map[string]verifiedVI{}
	fail := func(key, reason string) {
		if reason == "" {
			reason = viSnapshotUnverified
		}
		if current, exists := failures[key]; !exists || viSnapshotFailureRank(reason) > viSnapshotFailureRank(current) {
			failures[key] = reason
		}
	}
	legacyTargets := map[viSnapshotTarget]bool{}
	for _, target := range targets {
		if legacySymbolVI(*safety, target) {
			legacyTargets[target] = true
		}
	}
	// Legacy per-symbol feed responses keep their original rolling-deploy path.
	for _, target := range targets {
		if !legacyTargets[target] {
			continue
		}
		key, ready := initialVIKey(status, *safety, target)
		check, ok := results[target]
		if !ready {
			if _, exists := safety.VI[target.confirmationKey()]; exists {
				fail(target.confirmationKey(), viSnapshotUnverified)
			}
			continue
		}
		switch {
		case !ok || key != check.key:
			fail(target.confirmationKey(), viSnapshotUnverified)
		case check.result.reason != "":
			fail(target.confirmationKey(), check.result.reason)
		case check.result.state == "Y" && events[target.eventField()] <= check.result.startedAt:
			active = appendSnapshotVI(active, target, key.epoch.date)
		}
	}
	for _, target := range targets {
		if legacyTargets[target] {
			continue
		}
		key, ready := initialVIKey(status, *safety, target)
		check, ok := results[target]
		resultKey := target.confirmationKey()
		if !ready {
			fail(resultKey, viSnapshotUnverified)
			continue
		}
		if !ok || key != check.key {
			fail(resultKey, viSnapshotUnverified)
			continue
		}
		if check.result.reason != "" {
			fail(resultKey, check.result.reason)
			continue
		}
		switch check.result.state {
		case "Y":
			if target.axis == "krx" || events[target.eventField()] <= check.result.startedAt {
				active = appendSnapshotVI(active, target, key.epoch.date)
			}
			fail(resultKey, viSnapshotActive)
		case "N":
			if check.result.startedAt < key.ackAt {
				fail(resultKey, viSnapshotUnverified)
				continue
			}
			// A missed release can leave a pre-ACK activation behind. Scope the
			// newer REST result to this candidate/venue registration; live
			// post-ACK activations still block.
			active = slices.DeleteFunc(active, func(row marketdata.VI) bool {
				if !viRowMatchesTarget(row, target) || row.BusinessDate != key.epoch.date ||
					row.RecvTs <= 0 || row.RecvTs >= key.ackAt || row.Time == "000000" {
					return false
				}
				eventAt, err := time.ParseInLocation("20060102150405", row.BusinessDate+row.Time, kstZone)
				return err == nil && eventAt.UnixMilli() < key.ackAt
			})
			if slices.ContainsFunc(active, func(row marketdata.VI) bool {
				return row.Active && viRowMatchesTarget(row, target)
			}) {
				fail(resultKey, viSnapshotActive)
				continue
			}
			current, ok := verified[resultKey]
			if !ok {
				current = verifiedVI{axis: target.axis, revision: key.revision}
			}
			// All targets sharing this confirmation key came from the same axis
			// registration; LastConfirmedAt reflects all venues being verified.
			current.axis = target.axis
			current.revision = key.revision
			if !ok || check.result.verifiedAt > current.result.verifiedAt {
				current.result = check.result
			}
			verified[resultKey] = current
		default:
			fail(resultKey, viSnapshotUnverified)
		}
	}
	if safety.VI != nil {
		for key, reason := range failures {
			previous, had := safety.VI[key]
			c := marketdata.EntryConfirmation{State: "unconfirmed", Reason: reason,
				RegistrationRevision: previous.RegistrationRevision, Socket: previous.Socket}
			axis, _, _ := strings.Cut(key, ":")
			if axisConf, ok := safety.VI[axis]; ok {
				if c.Socket == nil {
					c.Socket = axisConf.Socket
				}
				if c.RegistrationRevision == 0 {
					c.RegistrationRevision = axisConf.RegistrationRevision
				}
			}
			if had {
				c.RegistrationRevision = previous.RegistrationRevision
				c.Socket = previous.Socket
			}
			safety.VI[key] = c
		}
		for key, check := range verified {
			if _, failed := failures[key]; failed {
				continue
			}
			axisConf := safety.VI[check.axis]
			safety.VI[key] = marketdata.EntryConfirmation{
				State:                "confirmed",
				Measured:             true,
				LastConfirmedAt:      check.result.verifiedAt,
				RegistrationRevision: check.revision,
				Reason:               "vi_initial_snapshot_verified",
				Socket:               axisConf.Socket,
			}
		}
	}
	return active
}

func appendSnapshotVI(active []marketdata.VI, target viSnapshotTarget, date string) []marketdata.VI {
	if slices.ContainsFunc(active, func(row marketdata.VI) bool {
		return row.Active && row.Code == target.code && row.Axis == target.axis &&
			(target.exchange == "" || row.KisExchClsCode == target.exchange)
	}) {
		return active
	}
	return append(active, marketdata.VI{Code: target.code, Axis: target.axis, Active: true,
		BusinessDate: date, KisExchClsCode: target.exchange})
}
