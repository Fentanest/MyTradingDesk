package handlers

// Public calendar fetch adapter only. The caller owns approved read-only URL
// and form specs, parsing, semantic identities and any persistence. Raw bytes
// can contain session material and must not be logged or persisted as-is.
import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/netdial"
)

const (
	wtsOfficialTransportRuleURL  = "https://rule.krx.co.kr/out/regulation/regulationViewPop.do"
	wtsOfficialTransportIndexURL = "https://rule.krx.co.kr/out/index.do"
	wtsOfficialTransportReferer  = "https://data.krx.co.kr/contents/MDC/COMS/board/MDCCOMS010_S1.cmd?boardId=MDCINFO004"
	wtsOfficialTransportMaxBytes = 8_000_000
)

var wtsOfficialTransportCSRF = regexp.MustCompile(`<meta[^>]*name="_csrf"[^>]*content="([^"]+)`)

type wtsOfficialTransport struct {
	client *http.Client
}

// Only context sentinels are retained as causes; upstream errors may contain
// entire URLs, response bodies or session values.
type wtsOfficialTransportError struct {
	Kind       string
	StatusCode int
	cause      error
}

func (e *wtsOfficialTransportError) Error() string {
	if e.StatusCode != 0 {
		return fmt.Sprintf("official transport: %s (%d)", e.Kind, e.StatusCode)
	}
	return "official transport: " + e.Kind
}

func (e *wtsOfficialTransportError) Unwrap() error { return e.cause }
func (e *wtsOfficialTransportError) Timeout() bool { return e.Kind == "timeout" }

func wtsOfficialTransportNew() (*wtsOfficialTransport, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, &wtsOfficialTransportError{Kind: "cookiejar"}
	}
	return &wtsOfficialTransport{client: &http.Client{
		Jar:     jar,
		Timeout: 20 * time.Second,
		// A private transport with no environment proxy or broker client.
		Transport: &http.Transport{
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 10 * time.Second,
			DialContext:         netdial.WrapDialContext(nil),
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}, nil
}

// Fetch returns the unmodified public response. nil form means GET; a nonnil
// form means read-only POST. No caller map is mutated, including on failure.
func (t *wtsOfficialTransport) Fetch(ctx context.Context, rawURL string, form map[string]string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, wtsOfficialTransportFailure(ctx, err, "transport")
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return nil, &wtsOfficialTransportError{Kind: "endpoint"}
	}
	switch u.Hostname() {
	case "www.nextrade.co.kr", "open.krx.co.kr", "rule.krx.co.kr", "data.krx.co.kr", "astro.kasi.re.kr", "www.kasi.re.kr", "www.law.go.kr":
	default:
		return nil, &wtsOfficialTransportError{Kind: "endpoint"}
	}
	values := make(url.Values, len(form)+1)
	for key, value := range form {
		values.Set(key, value)
	}
	if rawURL == wtsOfficialTransportRuleURL {
		if form == nil {
			return nil, &wtsOfficialTransportError{Kind: "csrf"}
		}
		page, err := t.Fetch(ctx, wtsOfficialTransportIndexURL, nil)
		if err != nil {
			return nil, err
		}
		token := wtsOfficialTransportCSRF.FindSubmatch(page)
		if token == nil {
			return nil, &wtsOfficialTransportError{Kind: "csrf"}
		}
		values.Set("_csrf", string(token[1]))
	}
	method := http.MethodGet
	var body io.Reader
	if form != nil {
		method = http.MethodPost
		body = strings.NewReader(values.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, &wtsOfficialTransportError{Kind: "endpoint"}
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if u.Hostname() == "data.krx.co.kr" {
		req.Header.Set("Referer", wtsOfficialTransportReferer)
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
	}
	response, err := t.client.Do(req)
	if err != nil {
		return nil, wtsOfficialTransportFailure(ctx, err, "transport")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		kind := "http_status"
		if response.StatusCode >= 300 && response.StatusCode < 400 {
			kind = "redirect"
		}
		return nil, &wtsOfficialTransportError{Kind: kind, StatusCode: response.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, wtsOfficialTransportMaxBytes+1))
	if err != nil {
		return nil, wtsOfficialTransportFailure(ctx, err, "body_read")
	}
	if err := ctx.Err(); err != nil {
		return nil, wtsOfficialTransportFailure(ctx, err, "body_read")
	}
	if len(raw) > wtsOfficialTransportMaxBytes {
		return nil, &wtsOfficialTransportError{Kind: "size_limit"}
	}
	return raw, nil
}

func wtsOfficialTransportFailure(ctx context.Context, err error, kind string) error {
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return &wtsOfficialTransportError{Kind: "canceled", cause: context.Canceled}
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return &wtsOfficialTransportError{Kind: "timeout", cause: context.DeadlineExceeded}
	}
	return &wtsOfficialTransportError{Kind: kind}
}
