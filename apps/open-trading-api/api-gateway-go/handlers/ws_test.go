package handlers

import "testing"

func TestRealtimeUpstreamPathForMultiplexRoot(t *testing.T) {
	t.Parallel()

	path, err := realtimeUpstreamPath("", "", "prod", "bob")
	if err != nil {
		t.Fatalf("realtimeUpstreamPath returned error: %v", err)
	}
	if path != "/api/ws?mode=prod&user=bob" {
		t.Fatalf("unexpected path: %s", path)
	}
}

func TestRealtimeUpstreamPathForRawRealtime(t *testing.T) {
	t.Parallel()

	path, err := realtimeUpstreamPath("H0STASP0", "005930", "prod", "carol")
	if err != nil {
		t.Fatalf("realtimeUpstreamPath returned error: %v", err)
	}
	if path != "/api/ws?mode=prod&tr_id=H0STASP0&tr_key=005930&user=carol" {
		t.Fatalf("unexpected path: %s", path)
	}
}

func TestRealtimeUpstreamPathRejectsPartialSubscription(t *testing.T) {
	t.Parallel()

	if _, err := realtimeUpstreamPath("H0STASP0", "", "prod", "alice"); err == nil {
		t.Fatal("expected error for partial subscription path")
	}
}
