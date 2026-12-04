package brokerauth

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type diskToken struct {
	Token                 string    `json:"access_token"`
	ExpiresAt             time.Time `json:"expires_at"`
	CredentialFingerprint string    `json:"credential_fingerprint"`
}

// TokenCache holds the production token for one broker. The caller's token
// mutex covers loading, invalidation, and issuance.
type TokenCache struct {
	path         string
	cached       *diskToken
	pendingWrite bool
}

func NewTokenCache(dir, filename string) TokenCache {
	if dir == "" {
		return TokenCache{}
	}
	return TokenCache{path: filepath.Join(dir, filename)}
}

func fingerprint(key, secret string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strconv.Itoa(len(key))+":"+key+secret)))
}

func (c *TokenCache) Load(key, secret string) (string, error) {
	if c.cached == nil && c.path != "" {
		info, err := os.Lstat(c.path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return "", nil
		case err != nil:
			return "", fmt.Errorf("inspect token cache: %w", err)
		case !info.Mode().IsRegular() || info.Mode().Perm() != 0o600:
			return "", c.Reset()
		}
		raw, err := os.ReadFile(c.path)
		if err != nil {
			return "", fmt.Errorf("read token cache: %w", err)
		}
		var stored diskToken
		if json.Unmarshal(raw, &stored) != nil {
			return "", c.Reset()
		}
		c.cached = &stored
	}
	if c.cached == nil {
		return "", nil
	}
	if c.cached.Token == "" || c.cached.CredentialFingerprint != fingerprint(key, secret) ||
		!time.Now().Add(5*time.Minute).Before(c.cached.ExpiresAt) {
		return "", c.Reset()
	}
	if c.pendingWrite {
		if err := c.persist(); err != nil {
			return "", err
		}
	}
	return c.cached.Token, nil
}

func (c *TokenCache) Store(key, secret, token string, expiresAt time.Time) error {
	c.cached = &diskToken{Token: token, ExpiresAt: expiresAt, CredentialFingerprint: fingerprint(key, secret)}
	c.pendingWrite = c.path != ""
	if c.pendingWrite {
		return c.persist()
	}
	return nil
}

func (c *TokenCache) InvalidateIf(token string) error {
	if c.cached != nil && token != "" && c.cached.Token == token {
		return c.Reset()
	}
	return nil
}

func (c *TokenCache) Reset() error {
	c.pendingWrite = false
	// If deletion fails, never reload the invalid copy from disk. Load
	// retries deletion before a new issuance can revoke another token.
	c.cached = &diskToken{}
	if c.path != "" {
		if err := os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove token cache: %w", err)
		}
	}
	c.cached = nil
	return nil
}

func (c *TokenCache) persist() error {
	payload, err := json.Marshal(c.cached)
	if err != nil {
		return err
	}
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create token cache directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".token-*.tmp") // Created with mode 0600.
	if err != nil {
		return fmt.Errorf("create token cache file: %w", err)
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(payload)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("write token cache: %w", err)
	}
	if err := os.Rename(tmp.Name(), c.path); err != nil {
		return fmt.Errorf("publish token cache: %w", err)
	}
	c.pendingWrite = false
	return nil
}
