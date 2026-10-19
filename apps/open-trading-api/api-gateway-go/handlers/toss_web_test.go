package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

type webTransport func(*http.Request) (*http.Response, error)

func (f webTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func webResponse(value string, code int) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(value))}
}

var webTestNow = time.Date(2026, 10, 19, 14, 0, 0, 0, time.UTC)

func webFixture(r *http.Request) (*http.Response, error) {
	v := ""
	switch r.URL.Path {
	case webExpiry:
		v = `"2026-10-26T23:00:00+09:00"`
	case webOverview:
		v = `{"accountNo":"fixture-account","overviewByMarket":{"us-bnd":{"accountNo":"fixture-account","evaluatedAmount":1400}}}`
	case webSnapshot:
		v = `{"baseDate":"2026-10-19","evaluationComplete":true,"bond":{"evaluatedAmount":{"krw":1400,"usd":1},"items":[{"productCode":"bond-fixture","productName":"합성 국채","type":"BOND","maturityDate":"2030-01-01","quantity":2,"evaluatedAmount":{"krw":1400,"usd":1},"profitLossAmount":{"krw":140,"usd":0.1}}]}}`
	case webProfit:
		v = `{"earningAmount":{"krw":140,"usd":0.1}}`
	case webDaily:
		v = `{"currentPage":0,"hasNext":false,"content":[{"key":"fixture-key","baseDate":"26.10.3","productCode":"stock-fixture","productName":"합성 주식","symbol":"FIX","quantity":1,"profitLossAmount":{"krw":140,"usd":0.1},"commission":{"krw":2,"usd":0.001},"tax":{"krw":0,"usd":0}}]}`
	default:
		return nil, errors.New("unexpected path")
	}
	return webResponse(`{"result":`+v+`}`, 200), nil
}
func testWeb(t *testing.T) *TossWeb {
	t.Helper()
	s := webSession{Version: 1, Persistent: true, UA: "fixture-browser", Device: "fixture-device", Cookies: []webCookie{{Name: "SESSION", Value: "fixture-only", Domain: ".tossinvest.com", Path: "/", Secure: true, Expires: float64(time.Now().Add(365 * 24 * time.Hour).Unix())}}}
	b, _ := json.Marshal(s)
	w := NewTossWeb(string(b))
	w.http.Transport = webTransport(webFixture)
	return w
}
func runWeb(w *TossWeb) {
	a := toss.Account{AccountNo: "fixture-account", AccountSeq: 1}
	w.observe(a)
	w.refresh(a, w.generation, webTestNow)
}
func TestTossWebAllowlistAndCookieBoundary(t *testing.T) {
	w := testWeb(t)
	calls := 0
	w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Cookie") == "" {
			t.Error("missing scoped cookie")
		}
		return webFixture(r)
	})
	for _, endpoint := range []string{webCert + "/api/v1/order", webCert + webOverview + "?x=1", webAPI + webOverview, "http://wts-cert-api.tossinvest.com" + webOverview, "https://evil.example" + webOverview, webCert + ":443" + webOverview, webCert + webOverview + "#x"} {
		if state := w.read(context.Background(), "GET", endpoint, nil, webTestNow, &map[string]any{}); state != "request_blocked" {
			t.Fatalf("outside allowlist: %s", state)
		}
	}
	if calls != 0 {
		t.Fatal("outside request sent")
	}
	from, to := webMonth(webTestNow)
	for _, extra := range []map[string]any{{"profitType": "dividend"}, {"profitType": "sales", "order": "buy"}, {"currency": "USD", "size": 100, "page": 0}} {
		extra["rangeType"] = "month"
		extra["startDate"] = from
		extra["endDate"] = to
		b, _ := json.Marshal(extra)
		if allowedWebRequest("POST", webCert+webProfit, b, webTestNow) {
			t.Fatal("arbitrary POST allowed")
		}
	}
	w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		res := webResponse("", 302)
		res.Header.Set("Location", "https://evil.example/stolen")
		return res, nil
	})
	if w.read(context.Background(), "GET", webCert+webOverview, nil, webTestNow, &map[string]any{}) == "ok" || calls != 1 {
		t.Fatal("redirect followed")
	}
	w.session.Cookies[0].Domain = "www.tossinvest.com"
	w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Cookie") != "" {
			t.Error("cross-host cookie")
		}
		return webFixture(r)
	})
	w.read(context.Background(), "GET", webCert+webOverview, nil, webTestNow, &map[string]any{})
}
func TestTossWebLastValuePartialIdentityAndLateResponse(t *testing.T) {
	w := testWeb(t)
	runWeb(w)
	if w.display.Status != "ok" || w.display.Bonds.Data == nil || w.display.Realized.Data == nil {
		t.Fatalf("fixture state %s %s %s", w.display.Status, w.display.Bonds.Status, w.display.Realized.Status)
	}
	at := w.display.Bonds.AsOf
	w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == webSnapshot {
			return webResponse(`null`, 503), nil
		}
		return webFixture(r)
	})
	runWeb(w)
	if w.display.Status != "partial" || w.display.Bonds.Status != "server_error" || w.display.Bonds.AsOf != at || w.display.Bonds.Data == nil || w.display.Realized.Status != "ok" {
		t.Fatal("partial/last-value lost")
	}
	old := w.generation
	w.observe(toss.Account{AccountNo: "other-account", AccountSeq: 2})
	w.refresh(toss.Account{AccountNo: "fixture-account", AccountSeq: 1}, old, webTestNow)
	if w.display.Bonds.Data != nil {
		t.Fatal("late old binding populated new cache")
	}
	w.http.Transport = webTransport(webFixture)
	w.refresh(toss.Account{AccountNo: "other-account", AccountSeq: 2}, w.generation, webTestNow)
	if w.display.Status != "account_mismatch" || w.display.Realized.Data != nil {
		t.Fatal("mismatch accepted")
	}
	// A replacement process owns a fresh immutable session and never inherits this cache.
	replacement := testWeb(t)
	if replacement.display.Bonds.Data != nil {
		t.Fatal("session cache reused")
	}
}
func TestTossWebMalformedFailureStates(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
		code            int
	}{
		{"html", "<html>login</html>", "format_error", 200}, {"null", `{"result":null}`, "format_error", 200}, {"envelope", `{"error":{"message":"private"},"result":{}}`, "format_error", 200},
		{"expired", "", "web_session_expired", 401}, {"blocked", "", "blocked", 403}, {"limited", "", "rate_limited", 429}, {"server", "", "server_error", 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := testWeb(t)
			w.http.Transport = webTransport(func(*http.Request) (*http.Response, error) { return webResponse(tc.raw, tc.code), nil })
			if got := w.read(context.Background(), "GET", webCert+webOverview, nil, webTestNow, &map[string]any{}); got != tc.want {
				t.Fatalf("%s", got)
			}
		})
	}
	w := testWeb(t)
	w.http.Transport = webTransport(func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })
	if w.read(context.Background(), "GET", webCert+webOverview, nil, webTestNow, &map[string]any{}) != "timeout" {
		t.Fatal("timeout")
	}
	for _, replacement := range []string{`"quantity":null`, `"quantity":"bad"`} {
		w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
			res, e := webFixture(r)
			if r.URL.Path == webSnapshot {
				b, _ := io.ReadAll(res.Body)
				res.Body = io.NopCloser(strings.NewReader(strings.ReplaceAll(string(b), `"quantity":2`, replacement)))
			}
			return res, e
		})
		if data, state := w.bonds(context.Background(), webTestNow, 1400); data != nil || state != "format_error" {
			t.Fatal("invalid numeric became zero")
		}
	}
}
func TestTossWebPaginationMonthCurrencyAndDuplicates(t *testing.T) {
	if from, to := webMonth(time.Date(2026, 10, 31, 15, 0, 0, 0, time.UTC)); from != "20261101" || to != "20261101" {
		t.Fatal("KST month boundary")
	}
	for _, mode := range []string{"duplicate", "repeat", "middle_failure", "outside_month", "correction", "wrong_sum"} {
		t.Run(mode, func(t *testing.T) {
			w := testWeb(t)
			calls := 0
			w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
				res, e := webFixture(r)
				if r.URL.Path != webDaily {
					return res, e
				}
				calls++
				b, _ := io.ReadAll(res.Body)
				v := string(b)
				switch mode {
				case "outside_month":
					v = strings.ReplaceAll(v, "26.10.3", "26.9.30")
				case "wrong_sum":
					v = strings.ReplaceAll(v, `"krw":140,`, `"krw":1410,`)
				default:
					if calls == 1 {
						v = strings.ReplaceAll(v, `"hasNext":false`, `"hasNext":true`)
					} else {
						v = strings.ReplaceAll(v, `"currentPage":0`, `"currentPage":1`)
					}
					if mode == "repeat" && calls > 1 {
						v = strings.ReplaceAll(v, `"hasNext":false`, `"hasNext":true`)
					}
					if mode == "middle_failure" && calls > 1 {
						return webResponse("", 500), nil
					}
					if mode == "correction" && calls > 1 {
						v = strings.ReplaceAll(v, `"quantity":1`, `"quantity":2`)
					}
				}
				res.Body = io.NopCloser(strings.NewReader(v))
				return res, e
			})
			data, state := w.profits(context.Background(), webTestNow)
			if mode == "duplicate" {
				if state != "ok" || len(data.Items) != 1 || *data.Total.USD != 0.1 {
					t.Fatal("dedupe/currency")
				}
			} else if data != nil || state == "ok" {
				t.Fatalf("invalid month/page accepted: %s", mode)
			}
			if calls > 2 {
				t.Fatal("unbounded retry")
			}
		})
	}
}
func TestTossWebBondCrossCheckAndCookieDeletion(t *testing.T) {
	w := testWeb(t)
	if _, status := w.bonds(context.Background(), webTestNow, 2800); status != "inconsistent_data" {
		t.Fatal("bond counted twice accepted")
	}
	w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
		res, e := webFixture(r)
		res.Header.Set("Set-Cookie", "SESSION=; Max-Age=0")
		return res, e
	})
	runWeb(w)
	runWeb(w)
	if w.display.Status != "ok" || w.session.Cookies[0].Value == "" {
		t.Fatal("successful read destroyed imported session")
	}
	// snapshot returns immediately while a stalled web batch is running.
	wait := make(chan struct{})
	w.next = time.Time{}
	w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) { <-wait; return webFixture(r) })
	start := time.Now()
	w.snapshot(toss.Account{AccountNo: "fixture-account", AccountSeq: 1}, webTestNow)
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("web delayed display read")
	}
	close(wait)
}
