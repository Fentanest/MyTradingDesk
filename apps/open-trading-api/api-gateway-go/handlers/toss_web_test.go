package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gofiber/fiber/v2"
	"io"
	"net/http"
	"net/http/httptest"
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
		v = `{"accountNo":"fixture-account","overviewByMarket":{"us":{"accountNo":"fixture-account","evaluatedAmount":100},"us-bnd":{"accountNo":"fixture-account","evaluatedAmount":1400}}}`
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
	w := NewTossWeb(string(b), false)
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
	// The batch stays stalled until snapshot returns, so returning at all
	// proves the display read did not wait for it.
	returned := make(chan struct{})
	go func() {
		w.snapshot(toss.Account{AccountNo: "fixture-account", AccountSeq: 1}, webTestNow)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(testWaitLimit(t)):
		close(wait)
		t.Fatal("web delayed display read")
	}
	close(wait)
}

func TestTossWebPublicSummaryAndOperatorDetails(t *testing.T) {
	w := testWeb(t)
	runWeb(w)
	// Freeze synthetic data and bypass refresh; no official or web network calls.
	w.session = webSession{}
	control, _ := newTestOperatorControl(t)
	token := strings.Repeat("a", 64)
	deps := &Deps{TossWeb: w, Operator: control}
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	RegisterPortfolio(app.Group("/api/portfolio", control.RequireOperator), deps)
	for _, tc := range []struct {
		path, token string
		status      int
		details     bool
	}{
		{"/toss-web", "", 200, false}, {"/toss-web/details", "", 401, false}, {"/toss-web/details", token, 200, true},
	} {
		req := httptest.NewRequest("GET", "/api/portfolio"+tc.path, nil)
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		res, err := app.Test(req, testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.status {
			t.Fatalf("%s status %d", tc.path, res.StatusCode)
		}
		if tc.status != 200 {
			continue
		}
		if res.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("cache allowed")
		}
		var payload map[string]any
		json.Unmarshal(raw, &payload)
		for _, part := range []string{"bonds", "realized"} {
			data := payload[part].(map[string]any)["data"].(map[string]any)
			_, has := data["items"]
			if has != tc.details {
				t.Fatalf("%s items exposed/absent", part)
			}
		}
		if !tc.details && (strings.Contains(string(raw), "productCode") || strings.Contains(string(raw), "expires_at")) {
			t.Fatal("private fields in public DTO")
		}
	}
}

func TestTossWebNullableUSDAndUsedMarketsOnly(t *testing.T) {
	w := testWeb(t)
	w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == webOverview {
			return webResponse(`{"result":{"accountNo":"other-overall","overviewByMarket":{"us":{"accountNo":"fixture-account"},"us-bnd":{"accountNo":"fixture-account","evaluatedAmount":1400},"option":{"accountNo":"other-option","evaluatedAmount":900}}}}`, 200), nil
		}
		res, err := webFixture(r)
		if r.URL.Path == webDaily || r.URL.Path == webSnapshot {
			raw, _ := io.ReadAll(res.Body)
			res.Body.Close()
			// A domestic sale/bond row may have KRW only while the upstream total still has USD.
			if r.URL.Path == webDaily {
				raw = []byte(strings.ReplaceAll(string(raw), `"usd":0.1`, `"usd":null`))
			} else {
				raw = []byte(strings.Replace(string(raw), `"evaluatedAmount":{"krw":1400,"usd":1},"profitLossAmount"`, `"evaluatedAmount":{"krw":1400,"usd":null},"profitLossAmount"`, 1))
				raw = []byte(strings.ReplaceAll(string(raw), `"usd":0.1`, `"usd":null`))
			}
			res.Body = io.NopCloser(strings.NewReader(string(raw)))
		}
		return res, err
	})
	runWeb(w)
	d := w.display
	if d.Status != "ok" || d.Bonds.Data == nil || d.Realized.Data == nil {
		t.Fatalf("nullable/other market rejected: %s %s %s", d.Status, d.Bonds.Status, d.Realized.Status)
	}
	if d.Realized.Data.Total.USD != nil || d.Realized.Data.Items[0].Profit.USD != nil || d.Bonds.Data.Evaluated.USD != nil {
		t.Fatal("missing USD became a total")
	}
	if *d.Realized.Data.Total.KRW != 140 || *d.Bonds.Data.Evaluated.KRW != 1400 {
		t.Fatal("KRW lost")
	}
	// Summary USD null is valid too; missing KRW remains invalid.
	w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
		res, e := webFixture(r)
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if r.URL.Path == webProfit {
			raw = []byte(strings.Replace(string(raw), `"usd":0.1`, `"usd":null`, 1))
		}
		res.Body = io.NopCloser(strings.NewReader(string(raw)))
		return res, e
	})
	if p, state := w.profits(context.Background(), webTestNow); state != "ok" || p.Total.USD != nil {
		t.Fatal("nullable total rejected")
	}
	if validMoney(webMoney{}) {
		t.Fatal("missing KRW accepted")
	}
}

func TestTossWebSessionFileErrorStatus(t *testing.T) {
	w := NewTossWeb("", true)
	if d := w.snapshot(toss.Account{}, webTestNow); d.Status != "session_file_error" || d.Bonds.Status != d.Status || d.Realized.Status != d.Status {
		t.Fatal("file error not isolated")
	}
}

func TestTossWebKRAccountMustMatchWhenPresent(t *testing.T) {
	for _, accountNo := range []string{"fixture-account", "other-kr-account"} {
		t.Run(accountNo, func(t *testing.T) {
			w := testWeb(t)
			dataCalls := 0
			w.http.Transport = webTransport(func(r *http.Request) (*http.Response, error) {
				res, err := webFixture(r)
				if r.URL.Path == webOverview {
					raw, _ := io.ReadAll(res.Body)
					res.Body.Close()
					res.Body = io.NopCloser(strings.NewReader(strings.Replace(string(raw), `"overviewByMarket":{`, `"overviewByMarket":{"kr":{"accountNo":"`+accountNo+`"},`, 1)))
				} else if r.URL.Path == webSnapshot || r.URL.Path == webProfit || r.URL.Path == webDaily {
					dataCalls++
				}
				return res, err
			})
			runWeb(w)
			if accountNo == "fixture-account" {
				if w.display.Status != "ok" || w.display.Realized.Data == nil {
					t.Fatal("matching KR account rejected")
				}
			} else if w.display.Status != "account_mismatch" || w.display.Bonds.Data != nil || w.display.Realized.Data != nil || dataCalls != 0 {
				t.Fatal("mismatched KR account allowed enrichment")
			}
		})
	}
}
