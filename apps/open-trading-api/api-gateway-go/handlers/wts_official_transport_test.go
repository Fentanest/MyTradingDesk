package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

type wtsOfficialTransportRoundTrip func(*http.Request) (*http.Response, error)

func (f wtsOfficialTransportRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func wtsOfficialTransportMock(t *testing.T, f wtsOfficialTransportRoundTrip) *wtsOfficialTransport {
	t.Helper()
	transport, err := wtsOfficialTransportNew()
	if err != nil {
		t.Fatal(err)
	}
	if transport.client.Timeout != 20*time.Second || transport.client.Jar == nil {
		t.Fatal("missing timeout or cookie jar")
	}
	transport.client.Transport = f
	return transport
}

func wtsOfficialTransportResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func wtsOfficialTransportCheckError(t *testing.T, err error, kind string, status int) {
	t.Helper()
	var safe *wtsOfficialTransportError
	if !errors.As(err, &safe) || safe.Kind != kind || safe.StatusCode != status {
		t.Fatalf("unexpected error classification: %v", err)
	}
	if strings.Contains(err.Error(), "FAKE_PRIVATE") {
		t.Fatal("private input exposed in error")
	}
}

func TestWTSOfficialTransportKRX(t *testing.T) {
	calls := 0
	form := map[string]string{"bookid": "public-book", "noformyn": "N", "_csrf": "FAKE_PRIVATE_ORIGINAL"}
	original := map[string]string{"bookid": "public-book", "noformyn": "N", "_csrf": "FAKE_PRIVATE_ORIGINAL"}
	transport := wtsOfficialTransportMock(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("User-Agent") != "Mozilla/5.0" || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected public headers")
		}
		switch calls {
		case 1:
			if r.URL.String() != wtsOfficialTransportIndexURL || r.Method != http.MethodGet || r.Body != nil {
				t.Fatal("expected public index GET")
			}
			response := wtsOfficialTransportResponse(r, 200, `<meta name="_csrf" content="FAKE_PRIVATE_NONCE">`)
			response.Header.Set("Set-Cookie", "session=FAKE_PRIVATE_COOKIE; Path=/; Secure")
			return response, nil
		case 2:
			if r.URL.String() != wtsOfficialTransportRuleURL || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Fatal("expected rule form POST")
			}
			cookie, err := r.Cookie("session")
			if err != nil || cookie.Value != "FAKE_PRIVATE_COOKIE" {
				t.Fatal("index cookie missing from POST")
			}
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal("cannot read mock request")
			}
			values, err := url.ParseQuery(string(raw))
			if err != nil || values.Get("_csrf") != "FAKE_PRIVATE_NONCE" || values.Get("bookid") != form["bookid"] || values.Get("noformyn") != "N" || len(values) != 3 {
				t.Fatal("unexpected copied form")
			}
			return wtsOfficialTransportResponse(r, 200, "public rule bytes"), nil
		default:
			t.Fatal("unexpected retry")
			return nil, errors.New("unexpected retry")
		}
	})
	raw, err := transport.Fetch(context.Background(), wtsOfficialTransportRuleURL, form)
	if err != nil || string(raw) != "public rule bytes" || calls != 2 || !reflect.DeepEqual(form, original) {
		t.Fatal("KRX fetch or form immutability failed")
	}
	other, err := wtsOfficialTransportNew()
	if err != nil || other.client == transport.client || len(other.client.Jar.Cookies(wtsOfficialTransportParseURL(t, wtsOfficialTransportRuleURL))) != 0 {
		t.Fatal("cookie jar is not private")
	}
}

func wtsOfficialTransportParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal("invalid test URL")
	}
	return u
}

func TestWTSOfficialTransportDataHeaders(t *testing.T) {
	transport := wtsOfficialTransportMock(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.Header.Get("User-Agent") != "Mozilla/5.0" || r.Header.Get("Referer") != wtsOfficialTransportReferer || r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
			t.Fatal("C1 data KRX headers differ")
		}
		return wtsOfficialTransportResponse(r, 200, "public board bytes"), nil
	})
	raw, err := transport.Fetch(context.Background(), "https://data.krx.co.kr/contents/MDC/COMS/board/MDCCOMS010_S1D1.cmd", map[string]string{"boardId": "MDCINFO004"})
	if err != nil || string(raw) != "public board bytes" {
		t.Fatal("board POST failed")
	}
}

func TestWTSOfficialTransportBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, body, kind    string
		status, wantStatus, wantCalls int
	}{
		{"host", "https://www.nextrade.co.kr.invalid/?FAKE_PRIVATE", "", "endpoint", 200, 0, 0},
		{"redirect", "https://www.nextrade.co.kr/?FAKE_PRIVATE", "FAKE_PRIVATE_BODY", "redirect", 302, 302, 1},
		{"status", "https://www.nextrade.co.kr/?FAKE_PRIVATE", "FAKE_PRIVATE_BODY", "http_status", 503, 503, 1},
		{"exact_limit", "https://www.nextrade.co.kr", strings.Repeat("x", wtsOfficialTransportMaxBytes), "", 200, 0, 1},
		{"oversize", "https://www.nextrade.co.kr", strings.Repeat("x", wtsOfficialTransportMaxBytes+1), "size_limit", 200, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			transport := wtsOfficialTransportMock(t, func(r *http.Request) (*http.Response, error) {
				calls++
				response := wtsOfficialTransportResponse(r, tc.status, tc.body)
				response.Header.Set("Location", "https://www.law.go.kr/?FAKE_PRIVATE_REDIRECT")
				return response, nil
			})
			raw, err := transport.Fetch(context.Background(), tc.endpoint, nil)
			if tc.kind != "" {
				wtsOfficialTransportCheckError(t, err, tc.kind, tc.wantStatus)
				if raw != nil {
					t.Fatal("failed response body returned")
				}
			} else if err != nil || string(raw) != tc.body {
				t.Fatal("exact limit raw response rejected")
			}
			if calls != tc.wantCalls {
				t.Fatal("unexpected dispatch count or redirect followed")
			}
		})
	}
}

type wtsOfficialTransportFakeTimeout struct{}

func (wtsOfficialTransportFakeTimeout) Error() string   { return "FAKE_PRIVATE_URL_COOKIE_BODY" }
func (wtsOfficialTransportFakeTimeout) Timeout() bool   { return true }
func (wtsOfficialTransportFakeTimeout) Temporary() bool { return false }

func TestWTSOfficialTransportContextAndErrors(t *testing.T) {
	key := struct{}{}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key, "caller"))
	defer cancel()
	calls := 0
	transport := wtsOfficialTransportMock(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Context().Value(key) != "caller" {
			t.Fatal("caller context value not propagated")
		}
		cancel()
		select {
		case <-r.Context().Done():
		default:
			t.Fatal("caller cancellation not propagated")
		}
		return nil, r.Context().Err()
	})
	_, err := transport.Fetch(ctx, "https://www.nextrade.co.kr/?FAKE_PRIVATE", nil)
	wtsOfficialTransportCheckError(t, err, "canceled", 0)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("cancellation cause lost or retry issued")
	}
	_, err = transport.Fetch(ctx, wtsOfficialTransportRuleURL, map[string]string{})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("canceled call dispatched")
	}
	for _, tc := range []struct {
		name, kind string
		upstream   error
	}{
		{"timeout", "timeout", wtsOfficialTransportFakeTimeout{}},
		{"transport", "transport", errors.New("FAKE_PRIVATE_URL_COOKIE_BODY")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := wtsOfficialTransportMock(t, func(r *http.Request) (*http.Response, error) { return nil, tc.upstream })
			_, err := transport.Fetch(context.Background(), "https://www.nextrade.co.kr/?FAKE_PRIVATE", nil)
			wtsOfficialTransportCheckError(t, err, tc.kind, 0)
			var safe *wtsOfficialTransportError
			if !errors.As(err, &safe) || safe.Timeout() != (tc.kind == "timeout") || (safe.Unwrap() != nil && safe.Unwrap() != context.DeadlineExceeded) {
				t.Fatal("unsafe cause or timeout classification")
			}
		})
	}
}

func TestWTSOfficialTransportMissingCSRF(t *testing.T) {
	calls := 0
	transport := wtsOfficialTransportMock(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return wtsOfficialTransportResponse(r, 200, "FAKE_PRIVATE_BODY_WITHOUT_META"), nil
	})
	form := map[string]string{"bookid": "public-book"}
	_, err := transport.Fetch(context.Background(), wtsOfficialTransportRuleURL, form)
	wtsOfficialTransportCheckError(t, err, "csrf", 0)
	if calls != 1 || len(form) != 1 || form["bookid"] != "public-book" {
		t.Fatal("missing CSRF dispatched POST or mutated form")
	}
}
