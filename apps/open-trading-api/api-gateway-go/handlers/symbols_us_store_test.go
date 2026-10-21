package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// writeUSMaster lays down a us-symbols.json like the core-engine collector does.
func writeUSMaster(t *testing.T, rows []map[string]any) string {
	t.Helper()
	root := t.TempDir()
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	path := newUSSymbolStore(root).path()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return root
}
