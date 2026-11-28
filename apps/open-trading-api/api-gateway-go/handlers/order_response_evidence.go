package handlers

import (
	"errors"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"path/filepath"
)

// Capture the SDK's original reply before converting its error into a public
// DTO. The random identity is server-owned; a caller trace header is not a key.
func preserveCommonOrderResponse(d *Deps, raw []byte, err error) error {
	if err == nil {
		return nil
	}
	var response *orderguard.ResponseError
	if !errors.As(err, &response) || response.Decision.Outcome != orderguard.ResponseUnknown || response.Provider == "ls" {
		return err
	}
	if d == nil || d.DataRoot == "" {
		response.Decision.EvidenceUnavailable = true
		return err
	}
	identity, idErr := orderguard.ID()
	if idErr != nil {
		response.Decision.EvidenceUnavailable = true
		return err
	}
	_, saveErr := orderguard.PreserveResponse(filepath.Join(d.DataRoot, "order-response-private"), identity, raw)
	if saveErr == nil {
		response.Decision.EvidenceRef = "gateway:" + orderguard.Digest([]byte(identity)) + ".bin"
	} else {
		response.Decision.EvidenceUnavailable = true
	}
	return err
}
