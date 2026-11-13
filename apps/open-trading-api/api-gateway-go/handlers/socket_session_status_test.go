package handlers

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestSocketReservationStatusKeepsObservationAndOmitsPrivateFields(t *testing.T) {
	raw := `{"schema_version":1,"state":"release_pending","process_boot_id":"PRIVATE_BOOT","access_token":"PRIVATE_TOKEN","last_observed":{"schema_version":1,"observed_at":"2026-11-13T03:00:00Z","complete":true,"occupied":3,"limit":3,"owners":{"core-engine":"PRIVATE_OWNER"}}}`
	first, second := sanitizedSocketSessionStatus(raw), sanitizedSocketSessionStatus(raw)
	if !reflect.DeepEqual(first, second) {
		t.Fatal("same facts changed between background probes", first, second)
	}
	observed := first["last_observed"].(map[string]any)
	if observed["observed_at"] != "2026-11-13T03:00:00Z" || observed["occupied"] != 3 || first["state"] != "release_pending" {
		t.Fatal(first)
	}
	encoded, _ := json.Marshal(first)
	if strings.Contains(string(encoded), "PRIVATE_") {
		t.Fatal("private facts leaked", string(encoded))
	}
	for _, bad := range []string{"", `{"schema_version":2,"state":"reserved"}`} {
		if v := sanitizedSocketSessionStatus(bad); v["state"] != "unconfirmed" {
			t.Fatal("missing/unsupported facts became normal", v)
		}
	}
}
