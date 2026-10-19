package main

// WTS owns one PROD credential, its health and checked send boundary.
import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// loadProdCredential reads the PROD pair from owner files ls-prod-app/ls-prod-sec
// in dir (Compose mounts data/secrets/ls-coordinator/credentials there). A
// missing file falls back to the env value, so an absent key stays
// "not configured" exactly as an empty env did. Symlinks, non-regular files,
// modes other than 0600/0640 and empty files fail closed like the gateway's
// owner-file loader.
func loadProdCredential(dir, envApp, envSec string) (app, sec string, err error) {
	app, sec = strings.TrimSpace(envApp), strings.TrimSpace(envSec)
	if dir == "" {
		return app, sec, nil
	}
	for _, item := range []struct {
		name string
		dst  *string
	}{{"ls-prod-app", &app}, {"ls-prod-sec", &sec}} {
		value, found, readErr := readOwnerCredentialFile(filepath.Join(dir, item.name))
		if readErr != nil {
			return "", "", readErr
		}
		if found {
			*item.dst = value
		}
	}
	return app, sec, nil
}

func readOwnerCredentialFile(path string) (string, bool, error) {
	name := filepath.Base(path)
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, syscall.ENOENT) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("open credential file safely %s: %w", name, err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", false, fmt.Errorf("stat credential file %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("credential file is not regular: %s", name)
	}
	if perm := info.Mode().Perm(); perm != 0o600 && perm != 0o640 {
		return "", false, fmt.Errorf("credential file mode must be 0600 or 0640: %s", name)
	}
	payload, err := io.ReadAll(io.LimitReader(file, 65_537))
	if err != nil {
		return "", false, fmt.Errorf("read credential file %s: %w", name, err)
	}
	if len(payload) > 65_536 {
		return "", false, fmt.Errorf("credential file is too large: %s", name)
	}
	value := strings.TrimSpace(string(payload))
	if value == "" {
		return "", false, fmt.Errorf("credential file is empty: %s", name)
	}
	return value, true, nil
}

func keyFingerprint(app string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(app)))
	return hex.EncodeToString(sum[:])[:32]
}

type prodCredential struct {
	ID, App, Sec string
	Prod         bool
}
type keyHealth struct {
	Until   time.Time
	Probing bool
}
type prodCredentialState struct {
	mu       sync.Mutex
	key      *prodCredential
	health   map[string]keyHealth
	cooldown time.Duration
}

var errCredentialUnavailable = errors.New("credential_unavailable")

func newProdCredentialState(app, sec string) *prodCredentialState {
	p := &prodCredentialState{health: map[string]keyHealth{}, cooldown: 30 * time.Second}
	app, sec = strings.TrimSpace(app), strings.TrimSpace(sec)
	if app != "" && sec != "" {
		p.key = &prodCredential{ID: keyFingerprint(app), App: app, Sec: sec, Prod: true}
	}
	return p
}
func (p *prodCredentialState) credential(id string) (prodCredential, bool) {
	if p.key != nil && p.key.ID == id {
		return *p.key, true
	}
	return prodCredential{}, false
}
func (p *prodCredentialState) healthy(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.health[id]
	return h.Until.IsZero() && !h.Probing
}
func (p *prodCredentialState) quarantine(id string) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	until := time.Now().Add(p.cooldown)
	p.health[id] = keyHealth{Until: until}
	return until
}
func (p *prodCredentialState) beginProbe(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.health[id]
	if h.Until.IsZero() || h.Probing || time.Now().Before(h.Until) {
		return false
	}
	h.Probing = true
	p.health[id] = h
	return true
}
func (p *prodCredentialState) recovered(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.health, id)
}
func (p *prodCredentialState) allUnavailable(tr, lane string) bool {
	return p.key == nil || !p.healthy(p.key.ID)
}
func (e *Egress) Capabilities() map[string]any {
	p := e.pool
	keys := []map[string]any{}
	healthy := 0
	if k := p.key; k != nil {
		p.mu.Lock()
		h := p.health[k.ID]
		state := "healthy"
		if !h.Until.IsZero() {
			state = "quarantined"
		}
		if h.Probing {
			state = "probing"
		}
		if state == "healthy" {
			healthy = 1
		}
		keys = append(keys, map[string]any{"key_id": k.ID, "prod": true, "state": state})
		p.mu.Unlock()
	}
	trs := map[string]any{}
	e.coordinator.stateOp(func(states map[string]*trState) {
		for tr := range e.contracts {
			available := 0
			if p.key != nil && p.healthy(p.key.ID) && !poolState(states, p.key.ID, tr).circuitOpen.After(time.Now()) {
				available = 1
			}
			trs[tr] = map[string]int{"unique_keys": len(keys), "healthy_keys": available}
		}
	})
	return map[string]any{"signed_execution_window": "v1", "key_pool": "v1", "unique_keys": len(keys), "healthy_keys": healthy, "keys": keys, "trs": trs}
}
func (e *Egress) credentialUnavailable(req ExecuteRequest, attempts int) ExecuteResponse {
	return ExecuteResponse{RequestID: req.RequestID, TR: req.TR, Headers: map[string]string{}, Payload: []byte(`{}`), Result: "credential_unavailable", Attempts: attempts, AllEligibleUnavailable: e.pool.allUnavailable(req.TR, req.Lane)}
}

// Also guards N18's separate physical-send path after its consume RPC.
type credentialTransport struct {
	base  http.RoundTripper
	check func(*http.Request) error
}

func (t credentialTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := t.check(r); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(r)
}
