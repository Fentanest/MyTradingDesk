package brokerauth

import (
	"context"
	"fmt"
	"sync"

	profilex "github.com/fentanest/mytradingdesk/pkg/svckit/profile"
)

// ClientBase owns the shared token lifecycle for the Kiwoom and Toss broker
// clients: one token mutex, the production token cache, credential observation,
// and profile-gated token/reconnect/invalidation entrypoints.
type ClientBase struct {
	TokenMu sync.Mutex // Serializes cache miss -> issue -> publish; a new issue revokes its predecessor.
	Cache   TokenCache
	CredentialObserver
	Prefix string
}

// NewClientBase initializes the shared token lifecycle. filename is the cache
// file under cacheDir (for example "kiwoom-prod.json").
func NewClientBase(prefix, cacheDir, filename string) ClientBase {
	return ClientBase{
		Cache:  NewTokenCache(cacheDir, filename),
		Prefix: prefix,
	}
}

// ObserveCredentialForProfile normalizes profile and prefixes the logical
// credential with the broker name before emitting the outcome.
func (b *ClientBase) ObserveCredentialForProfile(profile, operationClass, resultClass string) {
	b.CredentialObserver.ObserveCredential(b.Prefix+":"+profilex.Normalize(profile), operationClass, resultClass)
}

// InvalidateTokenIf discards the cached token only for the production profile
// and only when it still matches token.
func (b *ClientBase) InvalidateTokenIf(profile, token string) error {
	if profilex.Normalize(profile) != "prod" {
		return nil
	}
	b.TokenMu.Lock()
	defer b.TokenMu.Unlock()
	return b.Cache.InvalidateIf(token)
}

// Reconnect forces a brand-new OAuth token for the profile, discarding any
// cached one. ready reports whether the client config is loaded.
func (b *ClientBase) Reconnect(ctx context.Context, profile, broker string, ready bool, issueLocked func(context.Context, string) (string, error)) error {
	if !ready {
		return fmt.Errorf("config not loaded")
	}
	p := profilex.Normalize(profile)
	if p == "" {
		return fmt.Errorf("%s profile %q is disabled; only prod is accepted", broker, profile)
	}
	b.TokenMu.Lock()
	defer b.TokenMu.Unlock()
	if err := b.Cache.Reset(); err != nil {
		return err
	}
	_, err := issueLocked(ctx, p)
	return err
}

// TokenFor returns a cached or freshly issued token, serialized under the
// shared token mutex. ready reports whether the client config is loaded.
func (b *ClientBase) TokenFor(ctx context.Context, profile, broker string, ready bool, issueLocked func(context.Context, string) (string, error)) (string, error) {
	profile = profilex.Normalize(profile)
	if profile == "" {
		return "", fmt.Errorf("%s paper profile is disabled; only prod is accepted", broker)
	}
	if !ready {
		return "", fmt.Errorf("config not loaded")
	}
	b.TokenMu.Lock()
	defer b.TokenMu.Unlock()
	return issueLocked(ctx, profile)
}

// ReconnectClient is the nil-safe entry point for broker clients that embed ClientBase.
func ReconnectClient[C any](c *C, ctx context.Context, profile, broker string, parts func(*C) (*ClientBase, bool, func(context.Context, string) (string, error))) error {
	if c == nil {
		return fmt.Errorf("config not loaded")
	}
	b, ready, issue := parts(c)
	return b.Reconnect(ctx, profile, broker, ready, issue)
}

// TokenForClient is the nil-safe entry point for broker clients that embed
// ClientBase, preserving the paper-profile error even on a nil client.
func TokenForClient[C any](c *C, ctx context.Context, profile, broker string, parts func(*C) (*ClientBase, bool, func(context.Context, string) (string, error))) (string, error) {
	if c == nil {
		if profilex.Normalize(profile) == "" {
			return "", fmt.Errorf("%s paper profile is disabled; only prod is accepted", broker)
		}
		return "", fmt.Errorf("config not loaded")
	}
	b, ready, issue := parts(c)
	return b.TokenFor(ctx, profile, broker, ready, issue)
}
