package handlers

// AUTH-01: process-local web sessions with idle and absolute lifetimes. The external TLS
// proxy is not an identity authority: only the configured HTTPS origin and
// this store are trusted. Restart (including secret rotation) drops the store.
import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	WebSessionCookie        = "__Host-wts-session" // domain (HTTPS) mode
	WebSessionLANCookie     = "wts-lan-session"    // lan (plain HTTP) mode
	webSessionTTL           = 24 * time.Hour
	webSessionAbsoluteTTL   = 30 * 24 * time.Hour
	webSessionLimit         = 16
	webSessionRenewInterval = 5 * time.Minute
)

// WebSession state is protected by the store lock. Stream consumers retain a
// store-backed handle, never a Fiber Ctx. Open streams count as continuous use.
type WebSession struct {
	minuteOwner     string
	ExpiresAt       time.Time
	lastUsed        time.Time
	createdAt       time.Time
	cookieRenewedAt time.Time
	streams         int
	Done            <-chan struct{}
	done            chan struct{}
}

type WebSessions struct {
	operator     *OperatorControl
	origin       string
	mode         string // "lan" | "domain"; empty while unconfigured
	now          func() time.Time
	random       io.Reader
	mu           sync.Mutex
	sessions     map[[32]byte]*WebSession
	onSessionEnd func(string)
	attempts     []time.Time // rolling hour, bounded by the 30-attempt limit
	// WTS_AUTH_DISABLED=true (development only): every web request is treated as
	// the single administrator. Login, cookie, Origin and CSRF checks are skipped.
	disabled bool
	dev      *WebSession
}

// Call while holding the store lock. Activity never moves the issuance limit.
func (s *WebSession) expiry() time.Time {
	expires := s.lastUsed.Add(webSessionTTL)
	if absolute := s.createdAt.Add(webSessionAbsoluteTTL); absolute.Before(expires) {
		return absolute
	}
	return expires
}

// NewWebSessions keeps the original two-argument form: domain (HTTPS) mode only.
func NewWebSessions(operator *OperatorControl, origin string) *WebSessions {
	return NewWebSessionsForMode(operator, "domain", origin)
}

// WebAccessModeFromEnv maps WTS_ACCESS_MODE/WTS_PUBLIC_ORIGIN to a mode. Until
// the Compose layer fixes both keys, an unset mode with an https origin keeps
// existing domain installs working; http never opens without mode=lan.
func WebAccessModeFromEnv(mode, origin string) string {
	if mode == "" && strings.HasPrefix(origin, "https://") {
		return "domain"
	}
	return mode
}

var (
	lanPrefixes = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("100.64.0.0/10")}
	lanULA = netip.MustParsePrefix("fc00::/7")
	lanGUA = netip.MustParsePrefix("2000::/3")
	docV6  = netip.MustParsePrefix("2001:db8::/32")
	cgnat  = netip.MustParsePrefix("100.64.0.0/10")
)

// validWebOrigin accepts only an already serialized browser origin for the mode.
// Corrections belong in configuration, not in a looser comparison per request.
func validWebOrigin(mode, origin string) bool {
	scheme, defaultPort := "https", 443
	if mode == "lan" {
		scheme, defaultPort = "http", 80
	} else if mode != "domain" {
		return false
	}
	authority, ok := strings.CutPrefix(origin, scheme+"://")
	if !ok || authority == "" || authority != strings.ToLower(authority) ||
		strings.ContainsAny(authority, "/?#@%\\*, \t\r\n") {
		return false
	}
	host, port, bracket := authority, "", false
	if strings.HasPrefix(authority, "[") {
		end := strings.Index(authority, "]")
		if end < 0 {
			return false
		}
		host, bracket = authority[1:end], true
		if rest := authority[end+1:]; rest != "" {
			if rest[0] != ':' || len(rest) == 1 {
				return false
			}
			port = rest[1:]
		}
	} else if i := strings.LastIndex(authority, ":"); i >= 0 {
		host, port = authority[:i], authority[i+1:]
		if port == "" || strings.Contains(host, ":") {
			return false
		}
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || n == defaultPort || strconv.Itoa(n) != port {
			return false
		}
	}
	if bracket {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" || ip.Is4In6() || ip.String() != host {
			return false
		}
		if mode == "lan" {
			return (lanULA.Contains(ip) || lanGUA.Contains(ip)) && !docV6.Contains(ip)
		}
		return true
	}
	if mode == "lan" {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is4() || ip.String() != host {
			return false
		}
		for _, prefix := range lanPrefixes {
			if prefix.Contains(ip) {
				return true
			}
		}
		return false
	}
	hostOK := host != "" && strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789.-") == ""
	lastLabel := host[strings.LastIndex(host, ".")+1:]
	if strings.Trim(lastLabel, "0123456789") == "" || strings.HasPrefix(lastLabel, "0x") {
		ip, err := netip.ParseAddr(host)
		hostOK = err == nil && ip.String() == host
	}
	return hostOK
}

// authDisabledForbidden reports where WTS_AUTH_DISABLED=true must never take
// effect: every domain (or unknown) mode and any lan address that is reachable
// beyond a private LAN (IPv6 GUA, 100.64.0.0/10).
func authDisabledForbidden(mode, origin string) bool {
	switch mode {
	case "":
		return origin != ""
	case "lan":
		if !validWebOrigin("lan", origin) {
			return true
		}
		authority := strings.TrimPrefix(origin, "http://")
		if i := strings.LastIndex(authority, "]"); i >= 0 {
			authority = authority[:i+1]
		} else if i := strings.LastIndex(authority, ":"); i >= 0 {
			authority = authority[:i]
		}
		ip, err := netip.ParseAddr(strings.Trim(authority, "[]"))
		return err == nil && (lanGUA.Contains(ip) || cgnat.Contains(ip))
	default:
		return true
	}
}

func NewWebSessionsForMode(operator *OperatorControl, mode, origin string) *WebSessions {
	s := &WebSessions{operator: operator, now: time.Now, random: rand.Reader, sessions: make(map[[32]byte]*WebSession)}
	if validWebOrigin(mode, origin) {
		s.origin, s.mode = origin, mode
	}
	if os.Getenv("WTS_AUTH_DISABLED") == "true" {
		if authDisabledForbidden(mode, origin) {
			// Fail closed: no web access is configured at all.
			s.origin, s.mode = "", ""
			log.Printf("ERROR: WTS_AUTH_DISABLED=true is refused for access mode %q; web access stays unconfigured", mode)
		} else {
			s.disabled = true
			log.Printf("WARNING: WTS_AUTH_DISABLED=true — web login, Origin and CSRF checks are OFF")
		}
	}
	if operator != nil {
		operator.webSessions = s
	}
	return s
}

func (s *WebSessions) cookieName() string {
	if s.mode == "lan" {
		return WebSessionLANCookie
	}
	return WebSessionCookie
}

func (s *WebSessions) otherCookieName() string {
	if s.mode == "lan" {
		return WebSessionCookie
	}
	return WebSessionLANCookie
}

// expectedHost is the authority the browser must have used (the origin's).
func (s *WebSessions) expectedHost() string {
	_, host, _ := strings.Cut(s.origin, "://")
	return host
}

// hostOK compares the raw Host header, or nginx's X-WTS-Host for verify.
func (s *WebSessions) hostOK(value string) bool {
	return s.disabled || value == s.expectedHost()
}

// devSessionLocked is the one shared administrator session used while web auth
// is disabled. Call while holding the store lock.
func (s *WebSessions) devSessionLocked() *WebSession {
	if s.dev == nil {
		now := s.now()
		s.dev = &WebSession{createdAt: now, lastUsed: now, ExpiresAt: now.Add(webSessionAbsoluteTTL), minuteOwner: minuteID()}
	}
	return s.dev
}

func (s *WebSessions) Configured() bool {
	return s != nil && s.origin != "" && s.operator.Available()
}

func (s *WebSessions) SetOnSessionEnd(callback func(string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onSessionEnd = callback
}

// Parse the raw cookie list: Fiber's single-value Cookies accessor cannot
// establish uniqueness. Never accept quoted, truncated or duplicate IDs.
func webSessionID(c *fiber.Ctx, cookieName string) (id string, present, valid bool) {
	valid = true
	for _, part := range strings.Split(c.Get(fiber.HeaderCookie), ";") {
		name, value, hasValue := strings.Cut(strings.TrimSpace(part), "=")
		if strings.TrimSpace(name) != cookieName {
			continue
		}
		if present {
			valid = false
		}
		present = true
		id = value
		if !hasValue || len(value) != 64 || strings.Trim(value, "0123456789abcdef") != "" {
			valid = false
		}
	}
	return
}

// anyWebSessionCookiePresent is true for either mode's cookie, so an old-mode
// cookie never makes a request look cookie-less (no Bearer bypass).
func anyWebSessionCookiePresent(c *fiber.Ctx) bool {
	_, a, _ := webSessionID(c, WebSessionCookie)
	_, b, _ := webSessionID(c, WebSessionLANCookie)
	return a || b
}

func isWebSessionCookieName(name string) bool {
	name = strings.TrimSpace(name)
	return name == WebSessionCookie || name == WebSessionLANCookie
}

func webSessionError(c *fiber.Ctx, status int, code string) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	message := publicErrorLabels[status]
	if message == "" {
		message = "요청 확인 필요"
	}
	return c.Status(status).JSON(httpErrorEnvelope{Code: code, Message: message, Details: nil})
}

func (s *WebSessions) sessionID(c *fiber.Ctx) (string, bool, bool) {
	return webSessionID(c, s.cookieName())
}

func (s *WebSessions) csrf(c *fiber.Ctx, method, upgrade string) bool {
	switch method {
	case "GET", "HEAD":
		return !strings.EqualFold(upgrade, "websocket") || c.Get(fiber.HeaderOrigin) == s.origin
	case "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
		return c.Get(fiber.HeaderOrigin) == s.origin && c.Get("X-WTS-Request") == "1"
	default:
		return false
	}
}

func (s *WebSessions) prune(now time.Time) {
	for key, session := range s.sessions {
		if session.streams > 0 {
			s.touch(session, now)
		}
		if !session.expiry().After(now) {
			s.remove(key)
		}
	}
}

func (s *WebSessions) remove(key [32]byte) {
	if session, ok := s.sessions[key]; ok {
		close(session.done)
		delete(s.sessions, key)
		if callback, owner := s.onSessionEnd, session.minuteOwner; callback != nil && owner != "" {
			go func() {
				// Wait for the removal's lock holder, including stream expiry.
				s.mu.Lock()
				s.mu.Unlock()
				callback(owner)
			}()
		}
	}
}

// Exact last use is needed for LRU and the idle boundary; only the published
// expiry and cookie are renewed in batches. Call while holding s.mu.
func (s *WebSessions) touch(session *WebSession, now time.Time) {
	session.lastUsed = now
}

type webSessionRenewal struct {
	id      string
	expires time.Time
	now     time.Time
}

// Status synchronizes the browser cookie after stream activity without itself
// counting as use. Otherwise status polling would keep an idle session alive.
func (s *WebSessions) renewCookie(c *fiber.Ctx, id string, session *WebSession) {
	expires := session.expiry()
	if !expires.After(session.ExpiresAt) || s.now().Sub(session.cookieRenewedAt) < webSessionRenewInterval {
		return
	}
	session.ExpiresAt = expires
	session.cookieRenewedAt = s.now()
	renewal := webSessionRenewal{strings.Clone(id), expires, s.now()}
	c.Locals("wts.cookie-renewal", renewal)
	s.setCookie(c, renewal.id, renewal.expires)
}

// Validate is also used at the operator mutation boundary, not merely during
// initial admission. No request header can supply the authenticated principal.
// A nil session means the rejection response was already written; callers
// must return the error even when it is nil (successful response serialization).
func (s *WebSessions) Validate(c *fiber.Ctx, method, upgrade string) (*WebSession, error) {
	if s != nil && s.disabled {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.devSessionLocked(), nil
	}
	if !s.Configured() {
		return nil, webSessionError(c, 503, "web_auth_unavailable")
	}
	id, present, valid := s.sessionID(c)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prune(now)
	session := s.sessions[sha256.Sum256([]byte(id))]
	if !present || !valid || session == nil {
		return nil, webSessionError(c, 401, "session_required")
	}
	if !s.csrf(c, method, upgrade) {
		return nil, webSessionError(c, 403, "csrf_rejected")
	}
	s.touch(session, now)
	s.renewCookie(c, id, session)
	return session, nil
}

// Register before loggers, CORS and every business route. Auth requests never
// enter generic URL/body audit logging. Cookie-less internal calls retain their
// own Bearer/HMAC boundaries; AUTH-03 installs the mandatory nginx web gate.
func RegisterWebSessions(app *fiber.App, d *Deps) {
	s := d.WebSessions
	app.Use(func(c *fiber.Ctx) error {
		if strings.HasPrefix(strings.ToLower(c.Path()), "/auth") {
			allowed := c.Path() == "/auth/status" && c.Method() == "GET" ||
				c.Method() == "POST" && (c.Path() == "/auth/login" || c.Path() == "/auth/logout" || c.Path() == "/auth/logout-all")
			if !allowed {
				return webSessionError(c, 404, "not_found")
			}
		}
		return c.Next()
	})
	app.Get("/auth/status", s.status)
	app.Post("/auth/login", s.login)
	app.Post("/auth/logout", s.logout(false))
	app.Post("/auth/logout-all", s.logout(true))
	// nginx must overwrite X-WTS-Method and X-WTS-Upgrade from the original
	// request, forwarding Cookie, Origin and X-WTS-Request without identity data.
	// This service-private route returns only 204/401/403/503; never a principal.
	app.Get("/internal/web-session/verify", func(c *fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		// X-WTS-Host is overwritten by nginx from the browser's Host header and is
		// trusted only here (never in the generic middleware or Validate).
		if s.Configured() && !s.hostOK(c.Get("X-WTS-Host")) {
			return webSessionError(c, 403, "csrf_rejected")
		}
		if session, err := s.Validate(c, c.Get("X-WTS-Method"), c.Get("X-WTS-Upgrade")); session == nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	app.Use(func(c *fiber.Ctx) error {
		if !anyWebSessionCookiePresent(c) || s.disabled {
			return c.Next()
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		session, err := s.Validate(c, c.Method(), c.Get(fiber.HeaderUpgrade))
		if session == nil {
			return err
		}
		c.Locals(webStreamSessionKey, &webStreamSession{session: session, store: s})
		err = c.Next()
		// Forwarders replace response headers and strip downstream session cookies.
		// Restore only this store's renewal after they finish.
		if renewal, ok := c.Locals("wts.cookie-renewal").(webSessionRenewal); ok {
			s.setCookie(c, renewal.id, renewal.expires)
		}
		if c.GetRespHeader(fiber.HeaderCacheControl) != "no-store, no-transform" {
			c.Set(fiber.HeaderCacheControl, "no-store")
		}
		return err
	})
}

func (s *WebSessions) setCookie(c *fiber.Ctx, id string, expires time.Time) {
	maxAge := int(webSessionTTL.Seconds())
	if renewal, ok := c.Locals("wts.cookie-renewal").(webSessionRenewal); ok && id != "" {
		maxAge = int(renewal.expires.Sub(renewal.now).Seconds())
	}
	if id == "" {
		maxAge = -1
		expires = time.Unix(1, 0)
	}
	writeSessionCookie(c, s.cookieName(), s.mode != "lan", id, expires, maxAge)
}

// Fiber/fasthttp serializes only Max-Age when it is positive. Preserve both
// expiry attributes in the raw header, with exactly one cookie of this name.
func writeSessionCookie(c *fiber.Ctx, name string, secure bool, id string, expires time.Time, maxAge int) {
	cookie := &http.Cookie{Name: name, Value: id, Path: "/", Secure: secure,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: maxAge}
	c.Response().Header.DelCookie(name)
	c.Response().Header.Add(fiber.HeaderSetCookie, cookie.String())
}

// clearOtherModeCookie deletes the other mode's cookie. Only /auth/* direct
// responses call it; the verify subrequest returns at most one Set-Cookie.
func (s *WebSessions) clearOtherModeCookie(c *fiber.Ctx) {
	if _, present, _ := webSessionID(c, s.otherCookieName()); present {
		writeSessionCookie(c, s.otherCookieName(), s.otherCookieName() == WebSessionCookie, "", time.Unix(1, 0), -1)
	}
}

func (s *WebSessions) status(c *fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	result := fiber.Map{"configured": s.Configured(), "authenticated": false, "access_mode": s.mode, "public_origin": s.origin}
	if s.disabled {
		s.mu.Lock()
		defer s.mu.Unlock()
		now := s.now()
		s.devSessionLocked()
		result["configured"], result["authenticated"] = true, true
		result["expires_at"] = now.Add(webSessionTTL).UTC().Format(time.RFC3339)
		return c.JSON(result)
	}
	// A wrong Host still gets the public metadata so the login page can lock its
	// input, but never authenticates or touches cookies.
	if s.Configured() && !s.hostOK(string(c.Context().Host())) {
		return c.JSON(result)
	}
	s.clearOtherModeCookie(c)
	id, present, valid := s.sessionID(c)
	if !valid {
		s.setCookie(c, "", time.Time{})
		return webSessionError(c, 401, "session_required")
	}
	if s.Configured() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.prune(s.now())
		if session := s.sessions[sha256.Sum256([]byte(id))]; present && session != nil {
			s.renewCookie(c, id, session)
			if session.minuteOwner == "" {
				session.minuteOwner = minuteID()
			}
			if session.minuteOwner == "" {
				return webSessionError(c, 503, "web_auth_unavailable")
			}
			result["authenticated"] = true
			result["expires_at"] = session.expiry().UTC().Format(time.RFC3339)
			return c.JSON(result)
		}
	}
	if present {
		s.setCookie(c, "", time.Time{})
	}
	return c.JSON(result)
}

func (s *WebSessions) login(c *fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	if !s.Configured() {
		return webSessionError(c, 503, "web_auth_unavailable")
	}
	// Host and CSRF are checked before the attempt budget, which a foreign page
	// or a wrong-address request must not be able to consume.
	if !s.hostOK(string(c.Context().Host())) {
		return webSessionError(c, 403, "csrf_rejected")
	}
	// Include parsing, verification and issuance in the same critical section
	// as logout-all: an earlier verified login cannot resurrect a revoked store.
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prune(now)
	oldID, present, valid := s.sessionID(c)
	oldKey := sha256.Sum256([]byte(oldID))
	// Clear stale cookies on failure; successful login replaces this cookie.
	if present && (!valid || s.sessions[oldKey] == nil) {
		s.setCookie(c, "", time.Time{})
	}
	// Cross-site requests are rejected before they reach the attempt budget: a
	// foreign page must not be able to exhaust the global limit and lock the
	// operator out. Same-origin guesses are still counted below.
	if !s.csrf(c, c.Method(), "") {
		return webSessionError(c, 403, "csrf_rejected")
	}
	s.clearOtherModeCookie(c)
	kept := s.attempts[:0]
	minuteCount := 0
	for _, at := range s.attempts {
		if at.Add(time.Hour).After(now) {
			kept = append(kept, at)
			if at.Add(time.Minute).After(now) {
				minuteCount++
			}
		}
	}
	s.attempts = kept
	if minuteCount >= 5 || len(kept) >= 30 {
		retry := time.Duration(0)
		if minuteCount >= 5 {
			retry = kept[len(kept)-5].Add(time.Minute).Sub(now)
		}
		if len(kept) >= 30 && kept[0].Add(time.Hour).Sub(now) > retry {
			retry = kept[0].Add(time.Hour).Sub(now)
		}
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(int((retry+time.Second-1)/time.Second)))
		return webSessionError(c, 429, "login_rate_limited")
	}
	s.attempts = append(s.attempts, now)
	if !valid {
		return webSessionError(c, 401, "session_required")
	}
	if len(c.Body()) > 1024 {
		return webSessionError(c, 413, "invalid_login_request")
	}
	media, _, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType))
	if err != nil || media != "application/json" || len(c.Request().URI().QueryString()) != 0 {
		return webSessionError(c, 400, "invalid_login_request")
	}
	// Exactly one password field, including rejection of duplicate JSON keys.
	decoder := json.NewDecoder(bytes.NewReader(c.Body()))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return webSessionError(c, 400, "invalid_login_request")
	}
	key, err := decoder.Token()
	var password string
	if err != nil || key != "password" || decoder.Decode(&password) != nil || decoder.More() {
		return webSessionError(c, 400, "invalid_login_request")
	}
	end, err := decoder.Token()
	if err != nil || end != json.Delim('}') || decoder.Decode(new(any)) != io.EOF {
		return webSessionError(c, 400, "invalid_login_request")
	}
	provided := sha256.Sum256([]byte(password))
	expected := sha256.Sum256(s.operator.token)
	if subtle.ConstantTimeCompare(provided[:], expected[:]) != 1 {
		return webSessionError(c, 401, "login_rejected")
	}
	var random [32]byte
	if _, err := io.ReadFull(s.random, random[:]); err != nil {
		return webSessionError(c, 503, "web_auth_unavailable")
	}
	id := hex.EncodeToString(random[:])
	keyHash := sha256.Sum256([]byte(id))
	if s.sessions[keyHash] != nil {
		return webSessionError(c, 503, "web_auth_unavailable")
	}
	s.remove(oldKey)
	if len(s.sessions) >= webSessionLimit {
		var oldestKey [32]byte
		var oldest *WebSession
		for key, session := range s.sessions {
			if oldest == nil || session.lastUsed.Before(oldest.lastUsed) ||
				(session.lastUsed.Equal(oldest.lastUsed) && (session.createdAt.Before(oldest.createdAt) ||
					(session.createdAt.Equal(oldest.createdAt) && bytes.Compare(key[:], oldestKey[:]) < 0))) {
				oldestKey, oldest = key, session
			}
		}
		s.remove(oldestKey)
	}
	done := make(chan struct{})
	session := &WebSession{ExpiresAt: now.Add(webSessionTTL), lastUsed: now, createdAt: now, cookieRenewedAt: now, Done: done, done: done}
	s.sessions[keyHash] = session
	s.setCookie(c, id, session.ExpiresAt)
	return c.JSON(fiber.Map{"authenticated": true, "expires_at": session.ExpiresAt.UTC().Format(time.RFC3339)})
}

func (s *WebSessions) logout(all bool) fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		if !s.Configured() {
			return webSessionError(c, 503, "web_auth_unavailable")
		}
		if !s.hostOK(string(c.Context().Host())) {
			return webSessionError(c, 403, "csrf_rejected")
		}
		id, present, valid := s.sessionID(c)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.prune(s.now())
		key := sha256.Sum256([]byte(id))
		if !present || !valid || s.sessions[key] == nil {
			return webSessionError(c, 401, "session_required")
		}
		if !s.csrf(c, c.Method(), "") {
			return webSessionError(c, 403, "csrf_rejected")
		}
		s.clearOtherModeCookie(c)
		if all {
			for key := range s.sessions {
				s.remove(key)
			}
		} else {
			s.remove(key)
		}
		s.setCookie(c, "", time.Time{})
		return c.SendStatus(fiber.StatusNoContent)
	}
}
