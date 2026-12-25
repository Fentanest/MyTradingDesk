package handlers

// TOSSWEB display-only boundary: no portfolio.Account/Holding, persisted NAV or
// trading client consumes these DTOs. Credentials are immutable per process;
// re-import uses the existing owner-file fingerprint/recreate deployment path.
// Requests are single-attempt with a 12s batch budget, at most once per minute,
// off the official balance request path. Errors contain only fixed state codes.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/netdial"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

var errWebRedirect = errors.New("redirect_blocked")

const webCert = "https://wts-cert-api.tossinvest.com"
const webAPI = "https://wts-api.tossinvest.com"
const webOverview = "/api/v3/my-assets/summaries/markets/all/overview"
const webSnapshot = "/api/v1/asset-snapshot/all-accounts/detail-by-date"
const webProfit = "/api/v1/profit/type/overview"
const webDaily = "/api/v1/profit/wts/daily/market"
const webExpiry = "/api/v1/session/expired-at"

type webMoney struct {
	KRW *float64 `json:"krw"`
	USD *float64 `json:"usd"`
}
type webBond struct {
	Code      string   `json:"productCode"`
	Name      string   `json:"productName"`
	Maturity  string   `json:"maturityDate"`
	Quantity  *float64 `json:"quantity"`
	Evaluated webMoney `json:"evaluatedAmount"`
	Profit    webMoney `json:"profitLossAmount"`
	Type      string   `json:"type"`
}
type webSale struct {
	Key        string   `json:"-"`
	Date       string   `json:"baseDate"`
	Code       string   `json:"productCode"`
	Symbol     string   `json:"symbol"`
	Name       string   `json:"productName"`
	Quantity   *float64 `json:"quantity"`
	Profit     webMoney `json:"profitLossAmount"`
	Commission webMoney `json:"commission"`
	Tax        webMoney `json:"tax"`
}
type webBondData struct {
	Items     []webBond `json:"items"`
	Evaluated webMoney  `json:"evaluatedAmount"`
}
type webProfitData struct {
	Month string    `json:"month"`
	Total webMoney  `json:"total"`
	Items []webSale `json:"items"`
}
type webPart[T any] struct {
	Status string `json:"status"`
	AsOf   string `json:"as_of"`
	Data   *T     `json:"data"`
}
type tossWebDisplay struct {
	Source    string                 `json:"source"`
	Status    string                 `json:"status"`
	ExpiresAt string                 `json:"expires_at"`
	Expiring  bool                   `json:"expiring"`
	Bonds     webPart[webBondData]   `json:"bonds"`
	Realized  webPart[webProfitData] `json:"realized"`
}

// Public projection deliberately has no item lists or session expiry timestamp.
type webBondSummary struct {
	Evaluated webMoney `json:"evaluatedAmount"`
}
type webProfitSummary struct {
	Month string   `json:"month"`
	Total webMoney `json:"total"`
}
type tossWebSummary struct {
	Source   string                    `json:"source"`
	Status   string                    `json:"status"`
	Expiring bool                      `json:"expiring"`
	Bonds    webPart[webBondSummary]   `json:"bonds"`
	Realized webPart[webProfitSummary] `json:"realized"`
}

func publicTossWeb(d tossWebDisplay) tossWebSummary {
	out := tossWebSummary{Source: d.Source, Status: d.Status, Expiring: d.Expiring,
		Bonds:    webPart[webBondSummary]{Status: d.Bonds.Status, AsOf: d.Bonds.AsOf},
		Realized: webPart[webProfitSummary]{Status: d.Realized.Status, AsOf: d.Realized.AsOf}}
	if d.Bonds.Data != nil {
		out.Bonds.Data = &webBondSummary{Evaluated: d.Bonds.Data.Evaluated}
	}
	if d.Realized.Data != nil {
		out.Realized.Data = &webProfitSummary{Month: d.Realized.Data.Month, Total: d.Realized.Data.Total}
	}
	return out
}

type webCookie struct {
	Name    string  `json:"name"`
	Value   string  `json:"value"`
	Domain  string  `json:"domain"`
	Path    string  `json:"path"`
	Secure  bool    `json:"secure"`
	Expires float64 `json:"expires"`
}
type webSession struct {
	BrowserTabID string      `json:"browser_tab_id"`
	Version      int         `json:"version"`
	Persistent   bool        `json:"persistent"`
	UA           string      `json:"user_agent"`
	Device       string      `json:"device_id"`
	Cookies      []webCookie `json:"cookies"`
}
type TossWeb struct {
	mu         sync.Mutex
	session    webSession
	http       *http.Client
	identity   string
	generation uint64
	running    bool
	next       time.Time
	display    tossWebDisplay
}

func emptyTossWeb(status string) tossWebDisplay {
	return tossWebDisplay{Source: "토스 웹", Status: status, Bonds: webPart[webBondData]{Status: status}, Realized: webPart[webProfitData]{Status: status}}
}
func NewTossWeb(raw string, fileError bool) *TossWeb {
	w := &TossWeb{http: &http.Client{Timeout: 4 * time.Second, Transport: netdial.IPv4Transport(), CheckRedirect: func(*http.Request, []*http.Request) error { return errWebRedirect }}, display: emptyTossWeb("web_session_missing")}
	if fileError {
		w.display = emptyTossWeb("session_file_error")
		return w
	}
	if raw == "" {
		return w
	}
	w.display = emptyTossWeb("invalid_session")
	if json.Unmarshal([]byte(raw), &w.session) != nil || !w.session.Persistent || w.session.Version != 1 || w.session.UA == "" || w.session.Device == "" || strings.ContainsAny(w.session.UA+w.session.BrowserTabID, "\r\n") {
		w.session = webSession{}
		return w
	}
	session := false
	for _, c := range w.session.Cookies {
		if !webCookieAllowed(c) || (&http.Cookie{Name: c.Name, Value: c.Value}).Valid() != nil {
			w.session = webSession{}
			return w
		}
		session = session || c.Name == "SESSION" && c.Expires > float64(time.Now().Unix())
	}
	if !session {
		w.session = webSession{}
		return w
	}
	w.display = emptyTossWeb("not_queried")
	return w
}
func webCookieAllowed(c webCookie) bool {
	switch c.Name {
	case "SESSION", "XSRF-TOKEN", "UTK", "LTK", "FTK", "browserSessionId", "DEVICE_INFO":
	default:
		return false
	}
	switch strings.TrimPrefix(c.Domain, ".") {
	case "tossinvest.com", "www.tossinvest.com", "wts-api.tossinvest.com", "wts-cert-api.tossinvest.com":
	default:
		return false
	}
	return c.Secure && c.Value != "" && strings.HasPrefix(c.Path, "/")
}
func webMonth(now time.Time) (string, string) {
	t := now.In(kstZone)
	return t.Format("200601") + "01", t.Format("20060102")
}

// The gate validates the whole tuple, including fixed query/body. It cannot be
// used as a generic authenticated proxy. No redirect is followed, even same host.
func allowedWebRequest(method, endpoint string, body []byte, now time.Time) bool {
	u, e := url.Parse(endpoint)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.RawPath != "" {
		return false
	}
	if method == http.MethodGet {
		if len(body) != 0 {
			return false
		}
		if u.Host == "wts-api.tossinvest.com" && u.Path == webExpiry {
			return u.RawQuery == ""
		}
		if u.Host != "wts-cert-api.tossinvest.com" {
			return false
		}
		if u.Path == webOverview {
			return u.RawQuery == ""
		}
		if u.Path == webSnapshot {
			return u.RawQuery == "baseDate="+now.In(kstZone).Format("2006-01-02")
		}
		return false
	}
	if method != http.MethodPost || u.Host != "wts-cert-api.tossinvest.com" || u.RawQuery != "" {
		return false
	}
	var got map[string]any
	if json.Unmarshal(body, &got) != nil {
		return false
	}
	from, to := webMonth(now)
	if got["rangeType"] != "month" || got["startDate"] != from || got["endDate"] != to {
		return false
	}
	if u.Path == webProfit {
		return len(got) == 4 && got["profitType"] == "sales"
	}
	page, ok := got["page"].(float64)
	return u.Path == webDaily && len(got) == 6 && got["currency"] == "KRW" && got["size"] == float64(100) && ok && page >= 0 && page < 50 && math.Trunc(page) == page
}
func (w *TossWeb) read(ctx context.Context, method, endpoint string, body []byte, now time.Time, target any) string {
	if !allowedWebRequest(method, endpoint, body, now) {
		return "request_blocked"
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return "request_blocked"
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", w.session.UA)
	req.Header.Set("Referer", "https://www.tossinvest.com/account")
	if w.session.BrowserTabID != "" {
		req.Header.Set("Browser-Tab-Id", w.session.BrowserTabID)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range w.session.Cookies {
		domain := strings.TrimPrefix(c.Domain, ".")
		match := req.URL.Hostname() == domain || strings.HasPrefix(c.Domain, ".") && strings.HasSuffix(req.URL.Hostname(), "."+domain)
		pathMatch := req.URL.Path == c.Path || strings.HasPrefix(req.URL.Path, c.Path) && (strings.HasSuffix(c.Path, "/") || len(req.URL.Path) > len(c.Path) && req.URL.Path[len(c.Path)] == '/')
		if match && pathMatch && (c.Expires < 0 || c.Expires > float64(now.Unix())) {
			req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
			if c.Name == "XSRF-TOKEN" {
				v, _ := url.QueryUnescape(c.Value)
				req.Header.Set("X-XSRF-TOKEN", v)
			}
		}
	}
	resp, err := w.http.Do(req)
	if err != nil {
		if errors.Is(err, errWebRedirect) {
			return "redirect_blocked"
		}
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
			return "timeout"
		}
		return "network_error"
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 401:
		return "web_session_expired"
	case resp.StatusCode == 403:
		return "blocked"
	case resp.StatusCode == 429:
		return "rate_limited"
	case resp.StatusCode >= 500:
		return "server_error"
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return "redirect_blocked"
	case resp.StatusCode != 200:
		return "http_error"
	}
	// No cookie jar: a deletion Set-Cookie on a successful read does not destroy
	// the imported session. An actual auth failure still returns expired/blocked.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024+1))
	if err != nil || len(raw) > 4*1024*1024 {
		return "format_error"
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return "format_error"
	}
	for _, key := range []string{"error", "errorCode"} {
		if v, ok := envelope[key]; ok && string(v) != "null" && string(v) != "\"\"" {
			return "format_error"
		}
	}
	if v, ok := envelope["success"]; ok && string(v) != "true" {
		return "format_error"
	}
	result := envelope["result"]
	if len(result) == 0 || string(result) == "null" || json.Unmarshal(result, target) != nil {
		return "format_error"
	}
	return "ok"
}
func validNumber(n *float64) bool                   { return n != nil && !math.IsNaN(*n) && !math.IsInf(*n, 0) }
func validMoney(m webMoney) bool                    { return validNumber(m.KRW) && (m.USD == nil || validNumber(m.USD)) }
func closeMoney(a, b float64, epsilon float64) bool { return math.Abs(a-b) <= epsilon+1e-8 }
func (w *TossWeb) bonds(ctx context.Context, now time.Time, expected float64) (*webBondData, string) {
	var snapshot struct {
		Date     string       `json:"baseDate"`
		Complete *bool        `json:"evaluationComplete"`
		Bond     *webBondData `json:"bond"`
	}
	status := w.read(ctx, "GET", webCert+webSnapshot+"?baseDate="+now.In(kstZone).Format("2006-01-02"), nil, now, &snapshot)
	if status != "ok" {
		return nil, status
	}
	b := snapshot.Bond
	if snapshot.Date != now.In(kstZone).Format("2006-01-02") || snapshot.Complete == nil || !*snapshot.Complete || b == nil || b.Items == nil || !validMoney(b.Evaluated) {
		return nil, "format_error"
	}
	seen := map[string]bool{}
	krw, usd := 0.0, 0.0
	allUSD := true
	for _, row := range b.Items {
		_, err := time.Parse("2006-01-02", row.Maturity)
		if row.Code == "" || row.Name == "" || row.Type != "BOND" || err != nil || seen[row.Code] || !validNumber(row.Quantity) || *row.Quantity <= 0 || !validMoney(row.Evaluated) || !validMoney(row.Profit) || *row.Evaluated.KRW < 0 || (row.Evaluated.USD != nil && *row.Evaluated.USD < 0) {
			return nil, "format_error"
		}
		seen[row.Code] = true
		krw += *row.Evaluated.KRW
		if row.Evaluated.USD == nil {
			allUSD = false
		} else {
			usd += *row.Evaluated.USD
		}
	}
	// overview is identity/cross-check evidence only; never add its bond again.
	if !closeMoney(krw, *b.Evaluated.KRW, 1) || (allUSD && b.Evaluated.USD != nil && !closeMoney(usd, *b.Evaluated.USD, 0.01)) || !closeMoney(expected, krw, 1) {
		return nil, "inconsistent_data"
	}
	if !allUSD {
		b.Evaluated.USD = nil
	}
	return b, "ok"
}
func webDate(value string) string {
	for _, layout := range []string{"06.1.2", "20060102", "2006-01-02"} {
		if t, e := time.ParseInLocation(layout, value, kstZone); e == nil {
			return t.Format("20060102")
		}
	}
	return ""
}
func (w *TossWeb) profits(ctx context.Context, now time.Time) (*webProfitData, string) {
	from, to := webMonth(now)
	body := func(extra map[string]any) []byte {
		extra["rangeType"] = "month"
		extra["startDate"] = from
		extra["endDate"] = to
		b, _ := json.Marshal(extra)
		return b
	}
	var total struct {
		Amount webMoney `json:"earningAmount"`
	}
	if state := w.read(ctx, "POST", webCert+webProfit, body(map[string]any{"profitType": "sales"}), now, &total); state != "ok" {
		return nil, state
	}
	if !validMoney(total.Amount) {
		return nil, "format_error"
	}
	out := &webProfitData{Month: now.In(kstZone).Format("2006-01"), Total: total.Amount, Items: []webSale{}}
	seen := map[string]string{}
	krw, usd := 0.0, 0.0
	allUSD := true
	for page := 0; page < 50; page++ {
		var data struct {
			Content []json.RawMessage `json:"content"`
			Page    *int              `json:"currentPage"`
			HasNext *bool             `json:"hasNext"`
		}
		if state := w.read(ctx, "POST", webCert+webDaily, body(map[string]any{"currency": "KRW", "page": page, "size": 100}), now, &data); state != "ok" {
			return nil, state
		}
		if data.Content == nil || data.Page == nil || *data.Page != page || data.HasNext == nil {
			return nil, "format_error"
		}
		added := 0
		for _, raw := range data.Content {
			var row webSale
			var key struct {
				Key string `json:"key"`
			}
			if json.Unmarshal(raw, &row) != nil || json.Unmarshal(raw, &key) != nil {
				return nil, "format_error"
			}
			date := webDate(row.Date)
			if key.Key == "" || row.Code == "" || row.Name == "" || date < from || date > to || !validNumber(row.Quantity) || *row.Quantity <= 0 || !validMoney(row.Profit) || !validMoney(row.Commission) || !validMoney(row.Tax) {
				return nil, "format_error"
			}
			canonical, _ := json.Marshal(row)
			if prior, ok := seen[key.Key]; ok {
				if prior != string(canonical) {
					return nil, "inconsistent_data"
				}
				continue
			}
			seen[key.Key] = string(canonical)
			added++
			row.Date = date[:4] + "-" + date[4:6] + "-" + date[6:]
			out.Items = append(out.Items, row)
			krw += *row.Profit.KRW
			if row.Profit.USD == nil {
				allUSD = false
			} else {
				usd += *row.Profit.USD
			}
		}
		if !*data.HasNext {
			if !closeMoney(krw, *total.Amount.KRW, 1) || (allUSD && total.Amount.USD != nil && !closeMoney(usd, *total.Amount.USD, 0.01)) {
				return nil, "inconsistent_data"
			}
			if !allUSD {
				out.Total.USD = nil
			}
			return out, "ok"
		}
		if added == 0 {
			return nil, "pagination_error"
		}
	}
	return nil, "pagination_error"
}

// Observe is called only after official identity was obtained. Sequence belongs
// in the internal binding even though the web overview exposes only accountNo.
func (w *TossWeb) observe(account toss.Account) {
	identity := account.AccountNo + ":" + strconv.FormatInt(account.AccountSeq, 10)
	w.mu.Lock()
	defer w.mu.Unlock()
	if identity != w.identity {
		w.identity = identity
		w.generation++
		w.next = time.Time{}
		w.running = false
		w.display = emptyTossWeb("not_queried")
	}
}
func (w *TossWeb) refresh(account toss.Account, generation uint64, now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	next := emptyTossWeb("ok")
	var expiry string
	state := w.read(ctx, "GET", webAPI+webExpiry, nil, now, &expiry)
	if state == "ok" {
		if t, e := time.Parse(time.RFC3339Nano, expiry); e != nil {
			state = "format_error"
		} else {
			next.ExpiresAt = expiry
			next.Expiring = t.Sub(now) < 24*time.Hour
			if !t.After(now) {
				state = "web_session_expired"
			}
		}
	}
	if state == "ok" {
		var overview struct {
			AccountNo string `json:"accountNo"`
			Markets   map[string]struct {
				AccountNo string   `json:"accountNo"`
				Evaluated *float64 `json:"evaluatedAmount"`
			} `json:"overviewByMarket"`
		}
		state = w.read(ctx, "GET", webCert+webOverview, nil, now, &overview)
		if state == "ok" {
			if account.AccountNo == "" || account.AccountSeq <= 0 {
				state = "account_mismatch"
			}
			bond, exists := overview.Markets["us-bnd"]
			if state == "ok" && (!exists || !validNumber(bond.Evaluated)) {
				state = "account_unverified"
			}
			for _, market := range []string{"us", "us-bnd", "kr"} {
				m, exists := overview.Markets[market]
				if market == "kr" && !exists {
					continue
				}
				if state == "ok" {
					if !exists || m.AccountNo == "" {
						state = "account_unverified"
					} else if m.AccountNo != account.AccountNo {
						state = "account_mismatch"
					}
				}
			}
			if state == "ok" {
				next.Bonds.Data, next.Bonds.Status = w.bonds(ctx, now, *bond.Evaluated)
				next.Realized.Data, next.Realized.Status = w.profits(ctx, now)
			}
		}
	}
	if state != "ok" {
		next.Status = state
		next.Bonds.Status = state
		next.Realized.Status = state
	} else if next.Bonds.Status != "ok" || next.Realized.Status != "ok" {
		next.Status = "partial"
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	if next.Bonds.Status == "ok" {
		next.Bonds.AsOf = at
	}
	if next.Realized.Status == "ok" {
		next.Realized.AsOf = at
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if generation != w.generation {
		return
	} // obsolete identity/session owner
	w.running = false
	if state == "account_mismatch" || state == "account_unverified" {
		w.display = next
		return
	}
	if next.ExpiresAt == "" {
		next.ExpiresAt = w.display.ExpiresAt
		next.Expiring = w.display.Expiring
	}
	if next.Bonds.Data == nil {
		next.Bonds.Data = w.display.Bonds.Data
		next.Bonds.AsOf = w.display.Bonds.AsOf
	}
	if next.Realized.Data == nil {
		next.Realized.Data = w.display.Realized.Data
		next.Realized.AsOf = w.display.Realized.AsOf
	}
	w.display = next
}
func (w *TossWeb) snapshot(account toss.Account, now time.Time) tossWebDisplay {
	if w == nil {
		return emptyTossWeb("web_session_missing")
	}
	if w.session.Version == 0 {
		return w.display
	}
	w.observe(account)
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.running && !now.Before(w.next) {
		w.running = true
		w.next = now.Add(time.Minute)
		go w.refresh(account, w.generation, now)
	}
	out := w.display
	if out.Realized.Data != nil && out.Realized.Data.Month != now.In(kstZone).Format("2006-01") {
		out.Realized.Status = "previous_month"
	}
	if expires, e := time.Parse(time.RFC3339Nano, out.ExpiresAt); e == nil {
		out.Expiring = expires.Sub(now) < 24*time.Hour
		if !expires.After(now) {
			out.Status = "web_session_expired"
			out.Bonds.Status = out.Status
			out.Realized.Status = out.Status
		}
	}
	return out
}
func registerTossWeb(group fiber.Router, deps *Deps, details bool) {
	path := "/toss-web"
	if details {
		path += "/details"
	}
	group.Get(path, func(c *fiber.Ctx) error {
		respond := func(d tossWebDisplay) error {
			if details {
				return c.JSON(d)
			}
			return c.JSON(publicTossWeb(d))
		}
		c.Set("Cache-Control", "no-store")
		if deps == nil || deps.TossWeb == nil {
			return respond(emptyTossWeb("web_session_missing"))
		}
		w := deps.TossWeb
		if w.session.Version == 0 {
			return respond(w.snapshot(toss.Account{}, time.Now()))
		}
		if deps.Toss == nil {
			return respond(emptyTossWeb("account_unverified"))
		}
		// This separate display request never holds up the official portfolio route.
		ctx, cancel := context.WithTimeout(c.UserContext(), 2*time.Second)
		defer cancel()
		account, err := deps.Toss.Account(ctx, "prod")
		if err != nil {
			return respond(emptyTossWeb("account_unverified"))
		}
		if ref := c.Query("account_ref"); ref != "" {
			bundle, release, err := acquirePortfolioGeneration(ctx, deps)
			if err != nil {
				return respond(emptyTossWeb("account_unverified"))
			}
			defer release()
			if !bundle.Service.MatchesAccountReference(ref, "toss", account.AccountNo+":"+strconv.FormatInt(account.AccountSeq, 10)) {
				return respond(emptyTossWeb("account_mismatch"))
			}
		}
		return respond(w.snapshot(account, time.Now()))
	})
}
