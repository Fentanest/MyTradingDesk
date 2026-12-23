package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/atomicfile"
)

// prepareAuditGeneration copies audit/idempotency evidence byte-for-byte. It
// deliberately never decodes or recomputes scope/idempotency digests.
func prepareAuditGeneration(sourceRoot, candidateRoot string) error {
	sourceRoot, candidateRoot = filepath.Clean(sourceRoot), filepath.Clean(candidateRoot)
	if sourceRoot == "." || candidateRoot == "." || sourceRoot == candidateRoot {
		return fmt.Errorf("invalid audit generation roots")
	}
	for _, relativeRoot := range []string{"audit", "diagnostics/api-gateway/write-audit"} {
		source := filepath.Join(sourceRoot, filepath.FromSlash(relativeRoot))
		if _, err := os.Stat(source); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("audit generation contains non-regular file")
			}
			relative, err := filepath.Rel(sourceRoot, path)
			if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
				return fmt.Errorf("audit generation path escaped root")
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			destination := filepath.Join(candidateRoot, relative)
			if err := atomicfile.WriteFile(destination, raw, atomicfile.Options{
				MkdirAll:    true,
				DirMode:     0o750,
				Mode:        info.Mode().Perm(),
				TempPattern: ".audit-generation-*.tmp",
				SyncDir:     true,
			}); err != nil {
				return err
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

type writeAuditEvent struct {
	Timestamp  string         `json:"timestamp"`
	TraceID    string         `json:"trace_id,omitempty"`
	Category   string         `json:"category"`
	Operation  string         `json:"operation"`
	UserID     string         `json:"user_id"`
	Mode       string         `json:"mode,omitempty"`
	Route      string         `json:"route"`
	Outcome    string         `json:"outcome"`
	StatusCode int            `json:"status_code,omitempty"`
	Message    string         `json:"message,omitempty"`
	Details    map[string]any `json:"details,omitempty"`
	Request    map[string]any `json:"request,omitempty"`
	Response   map[string]any `json:"response,omitempty"`
}

var writeAuditMu sync.Mutex

func recordWriteAudit(d *Deps, event writeAuditEvent) {
	if d == nil {
		return
	}
	root := defaultDataRootValue(d.DataRoot)
	release := func() {}
	if bundle, acquiredRelease, err := acquirePortfolioGeneration(context.Background(), d); err == nil {
		root = defaultDataRootValue(bundle.AuditRoot)
		release = acquiredRelease
	}
	defer release()
	if root == "" {
		return
	}
	event.Timestamp = time.Now().UTC().Format(time.RFC3339)
	path := filepath.Join(root, "diagnostics", "api-gateway", "write-audit", "write-events.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	line, err := json.Marshal(event)
	if err != nil {
		return
	}

	writeAuditMu.Lock()
	defer writeAuditMu.Unlock()

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}
