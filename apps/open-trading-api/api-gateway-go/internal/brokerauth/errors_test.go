package brokerauth

import (
	"strings"
	"testing"
)

func TestResponseCodeRequiresShortSafeJSONField(t *testing.T) {
	for _, tc := range []struct{ payload, want string }{
		{`{"return_code":8005}`, "8005"},
		{`{"error":{"code":"token-revoked"}}`, "token-revoked"},
		{`{"error_code":"E-2_01.4"}`, "E-2_01.4"},
		{`{"msg_cd":"KIS","message":"secret"}`, "KIS"},
		{`{"rsp_cd":"00040"}`, "00040"},
		{`{"code":"safe\nprivate-fixture"}`, ""},
		{`{"code":"` + strings.Repeat("X", 65) + `"}`, ""},
		{`{"return_code":{ "message":"private-fixture"},"code":true}`, ""},
		{`code="fake" body="private-fixture"`, ""},
	} {
		if got := ResponseCode([]byte(tc.payload)); got != tc.want {
			t.Fatalf("response code = %q, want %q", got, tc.want)
		}
	}
}
