package main

import "context"

// Token is a short-lived LS access token used only for WebSocket registration.
type Token struct {
	AccessToken string
	ExpiresIn   int
	// Key is the coordinator key index: 0 is the order key, n>0 a realtime
	// subscription key (F1). SharedWithOrder marks a subscription key whose
	// value equals the order key, so it adds no session budget.
	Key             int
	SharedWithOrder bool
	// WSKeys is the coordinator's non-secret inventory, returned with key 0.
	WSKeys []WSKeyInfo
}

// WSKeyInfo describes one realtime subscription key without key material.
type WSKeyInfo struct {
	Key             int    `json:"key"`
	Name            string `json:"name"`
	Active          bool   `json:"active"`
	SharedWithOrder bool   `json:"shared_with_order"`
}

// IssueToken delegates OAuth issuance to the central egress. The feed never
// receives the LS REST app key/secret and cannot mint a REST token itself.
func IssueToken(ctx context.Context) (Token, error) {
	return issueCoordinatorWSToken(ctx, 0)
}

// IssueTokenForKey returns the websocket token of one realtime subscription key.
func IssueTokenForKey(ctx context.Context, key int) (Token, error) {
	return issueCoordinatorWSToken(ctx, key)
}
