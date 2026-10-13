package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testFirewallGate(t *testing.T, state firewallState) *firewallStateGate {
	t.Helper()
	directory := t.TempDir()
	bootIDPath := filepath.Join(directory, "boot_id")
	statePath := filepath.Join(directory, "state.json")
	if err := os.WriteFile(bootIDPath, []byte("boot-current\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, payload, 0o640); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(2_000_000, 0)
	return &firewallStateGate{
		required: true, path: statePath, bootIDPath: bootIDPath,
		maxAge: 3 * time.Minute, now: func() time.Time { return now },
	}
}

func validFirewallState() firewallState {
	return firewallState{
		SchemaVersion: 1, Status: "ready", UpdatedAtUnix: 1_999_940, VerifiedAtUnix: 1_999_940,
		BootID: "boot-current", AddressCount: 2, RestSource: "172.30.0.8", Reason: "policy_applied_and_verified",
		PolicyFingerprint:            expectedFirewallPolicyFingerprint,
		EndpointInventoryFingerprint: expectedEndpointInventoryFingerprint,
		CurrentLSDNSAddresses:        []string{"61.106.5.137"},
		DNSObservedAtUnix:            1_999_940,
		LSAddresses:                  []string{"61.106.5.137", "61.106.5.138"}, KISAddresses: []string{"210.107.75.32"},
		RestSources: []string{"172.30.0.8"}, WSSources: []string{"172.30.0.10", "172.30.0.11"},
	}
}

func TestFirewallStateAllowsOnlyFreshCurrentBootReadyState(t *testing.T) {
	gate := testFirewallGate(t, validFirewallState())
	gate.localIPv4 = func() ([]string, error) { return []string{"172.30.0.8"}, nil }
	if err := gate.Ready(); err != nil {
		t.Fatalf("fresh current-boot state rejected: %v", err)
	}
}

func TestLegacySchemaV1ReaderIgnoresAdditiveStateFields(t *testing.T) {
	type legacyFirewallStateV1 struct {
		SchemaVersion int    `json:"schema_version"`
		Status        string `json:"status"`
		AddressCount  int    `json:"address_count"`
		RestSource    string `json:"rest_source"`
	}
	payload, err := json.Marshal(validFirewallState())
	if err != nil {
		t.Fatal(err)
	}
	var legacy legacyFirewallStateV1
	if err := json.Unmarshal(payload, &legacy); err != nil {
		t.Fatalf("additive schema v1 state must remain readable by a legacy reader: %v", err)
	}
	if legacy.SchemaVersion != 1 || legacy.Status != "ready" || legacy.AddressCount != 2 || legacy.RestSource != "172.30.0.8" {
		t.Fatalf("legacy projection changed: %+v", legacy)
	}
}

func TestFirewallStateFailClosedMatrix(t *testing.T) {
	tests := []struct {
		name string
		edit func(*firewallState)
		want string
	}{
		{name: "blocked", edit: func(state *firewallState) { state.Status = "blocked" }, want: "not ready"},
		{name: "empty DNS", edit: func(state *firewallState) { state.AddressCount = 0 }, want: "not ready"},
		{name: "old additive state", edit: func(state *firewallState) { state.PolicyFingerprint = "" }, want: "fingerprint"},
		{name: "old endpoint inventory", edit: func(state *firewallState) { state.EndpointInventoryFingerprint = "" }, want: "inventory fingerprint"},
		{name: "empty current DNS", edit: func(state *firewallState) { state.CurrentLSDNSAddresses = nil }, want: "address sets"},
		{name: "unapproved current DNS", edit: func(state *firewallState) { state.CurrentLSDNSAddresses = []string{"61.106.5.139"} }, want: "unapproved"},
		{name: "DNS not from verified refresh", edit: func(state *firewallState) { state.DNSObservedAtUnix-- }, want: "unapproved"},
		{name: "missing source role", edit: func(state *firewallState) { state.MissingSourceRoles = []string{"ls-market-feed:ws"} }, want: "missing source roles"},
		{name: "not post-verified", edit: func(state *firewallState) { state.VerifiedAtUnix = 0 }, want: "verified policy"},
		{name: "wrong exact LS set", edit: func(state *firewallState) { state.LSAddresses = []string{"61.106.5.137"} }, want: "address sets"},
		{name: "unsorted WS set", edit: func(state *firewallState) { state.WSSources = []string{"172.30.0.11", "172.30.0.10"} }, want: "address sets"},
		{name: "broker overlap", edit: func(state *firewallState) { state.KISAddresses = []string{"61.106.5.137"} }, want: "overlap"},
		{name: "prior boot", edit: func(state *firewallState) { state.BootID = "boot-old" }, want: "different host boot"},
		{name: "prior container", edit: func(state *firewallState) {
			state.RestSource = "172.30.0.9"
			state.RestSources = []string{"172.30.0.9"}
		}, want: "different coordinator container"},
		{name: "stale", edit: func(state *firewallState) {
			state.UpdatedAtUnix = 1_999_000
			state.VerifiedAtUnix = 1_999_000
			state.DNSObservedAtUnix = 1_999_000
		}, want: "stale"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state := validFirewallState()
			test.edit(&state)
			gate := testFirewallGate(t, state)
			gate.localIPv4 = func() ([]string, error) { return []string{"172.30.0.8"}, nil }
			err := gate.Ready()
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Ready() error = %v, want substring %q", err, test.want)
			}
		})
	}
}

func TestFirewallStateRejectsMissingAndSymlink(t *testing.T) {
	directory := t.TempDir()
	gate := &firewallStateGate{
		required: true, path: filepath.Join(directory, "missing"),
		bootIDPath: filepath.Join(directory, "boot"), maxAge: time.Minute, now: time.Now,
	}
	if err := gate.Ready(); err == nil {
		t.Fatal("missing state must fail closed")
	}
	target := filepath.Join(directory, "target")
	if err := os.WriteFile(target, []byte("{}"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, gate.path); err != nil {
		t.Fatal(err)
	}
	if err := gate.Ready(); err == nil || !strings.Contains(err.Error(), "non-symlink") {
		t.Fatalf("symlink state error = %v", err)
	}
}
