package brokerauth

import (
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/fentanest/mytradingdesk/pkg/svckit/httperr"
)

var safeCodePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

type HTTPError struct {
	httperr.UpstreamStatusError
	code string
}

func NewHTTPError(operation string, status int, payload []byte) *HTTPError {
	return &HTTPError{
		UpstreamStatusError: httperr.UpstreamStatusError{Op: operation, StatusCode: status},
		code:                ResponseCode(payload),
	}
}

func (e *HTTPError) StatusCode() int { return e.UpstreamStatusError.StatusCode }

func (e *HTTPError) Error() string {
	if e.code != "" {
		return fmt.Sprintf("%s: status=%d code=%s", e.UpstreamStatusError.Op, e.UpstreamStatusError.StatusCode, e.code)
	}
	return fmt.Sprintf("%s: status=%d", e.UpstreamStatusError.Op, e.UpstreamStatusError.StatusCode)
}

func ResponseCode(payload []byte) string {
	var object map[string]json.RawMessage
	if json.Unmarshal(payload, &object) != nil {
		return ""
	}
	if code := objectCode(object); code != "" {
		return code
	}
	// Toss can put the provider code inside its error envelope.
	var nested map[string]json.RawMessage
	if json.Unmarshal(object["error"], &nested) == nil {
		return objectCode(nested)
	}
	return ""
}

func objectCode(object map[string]json.RawMessage) string {
	for _, key := range []string{"return_code", "code", "error_code", "msg_cd", "rsp_cd"} {
		raw := object[key]
		if len(raw) == 0 {
			continue
		}
		var code string
		switch {
		case raw[0] == '"':
			if json.Unmarshal(raw, &code) != nil {
				continue
			}
		case raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9'):
			code = string(raw)
		}
		if checked := SafeCode(code); checked != "" {
			return checked
		}
	}
	return ""
}

func SafeCode(code string) string {
	if safeCodePattern.MatchString(code) {
		return code
	}
	return ""
}

// TransportError preserves the cause for errors.Is/As without publishing a
// provider URL or arbitrary transport text.
type TransportError struct {
	operation string
	cause     error
}

func NewTransportError(operation string, cause error) *TransportError {
	return &TransportError{operation: operation, cause: cause}
}

func (e *TransportError) Error() string { return e.operation + ": connection failed" }
func (e *TransportError) Unwrap() error { return e.cause }
