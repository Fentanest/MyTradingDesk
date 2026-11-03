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
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	WebSessionCookie        = "__Host-wts-session"
	webSessionTTL           = 24 * time.Hour
	webSessionAbsoluteTTL   = 30 * 24 * time.Hour
	webSessionLimit         = 16
	webSessionRenewInterval = 5 * time.Minute
)

// WebSession state is protected by the store lock. Stream consumers retain a
// store-backed handle, never a Fiber Ctx. Open streams count as continuous use.
type WebSession struct {
	minuteOwner     string
	minuteAnchors   map[string]time.Time
	ExpiresAt       time.Time
	lastUsed        time.Time
	createdAt       time.Time
	cookieRenewedAt time.Time
	streams         int
	Done            <-chan struct{}
	done            chan struct{}
}

type WebSessions struct {
	operator *OperatorControl
	origin   string
	now      func() time.Time
	random   io.Reader
	mu       sync.Mutex
	sessions map[[32]byte]*WebSession
	attempts []time.Time // rolling hour, bounded by the 30-attempt limit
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

func NewWebSessions(operator *OperatorControl, origin string) *WebSessions {
	s := &WebSessions{operator: operator, now: time.Now, random: rand.Reader, sessions: make(map[[32]byte]*WebSession)}
	u, err := url.Parse(origin)
	if err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		u.Path == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" &&
		origin == "https://"+u.Host && !strings.HasSuffix(u.Host, ":") {
		// Accept only an already serialized browser origin. In particular,
		// Unicode/escaped hosts and noncanonical IP spellings need correction
		// in configuration, not a different CSRF comparison at request time.
		host := u.Hostname()
		hostOK := strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789.-") == ""
		lastLabel := host[strings.LastIndex(host, ".")+1:]
		if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") || strings.Trim(lastLabel, "0123456789") == "" || strings.HasPrefix(lastLabel, "0x") {
			ip, err := netip.ParseAddr(host)
			hostOK = err == nil && ip.Zone() == "" && !ip.Is4In6() && ip.String() == host
		}
		portOK := true
		if u.Port() != "" {
			port, err := strconv.Atoi(u.Port())
			portOK = err == nil && port > 0 && port <= 65535 && port != 443 && u.Port() == strconv.Itoa(port)
		}
		if hostOK && portOK {
			s.origin = origin
		}
	}
	if os.Getenv("WTS_AUTH_DISABLED") == "true" {
		s.disabled = true
		log.Printf("WARNING: WTS_AUTH_DISABLED=true — web login, Origin and CSRF checks are OFF")
	}
	if operator != nil {
		operator.webSessions = s
	}
	return s
}

// devSessionLocked is the one shared administrator session used while web auth
// is disabled. Call while holding the store lock.
func (s *WebSessions) devSessionLocked() *WebSession {
	if s.dev == nil {
		now := s.now()
		s.dev = &WebSession{createdAt: now, lastUsed: now, ExpiresAt: now.Add(webSessionAbsoluteTTL), minuteOwner: minuteID(), minuteAnchors: map[string]time.Time{}}
	}
	return s.dev
}

func (s *WebSessions) Configured() bool {
	return s != nil && s.origin != "" && s.operator.Available()
}

// Parse the raw cookie list: Fiber's single-value Cookies accessor cannot
// establish uniqueness. Never accept quoted, truncated or duplicate IDs.
func webSessionID(c *fiber.Ctx) (id string, present, valid bool) {
	valid = true
	for _, part := range strings.Split(c.Get(fiber.HeaderCookie), ";") {
		name, value, hasValue := strings.Cut(strings.TrimSpace(part), "=")
		if strings.TrimSpace(name) != WebSessionCookie {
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

func webSessionError(c *fiber.Ctx, status int, code string) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	message := publicErrorLabels[status]
	if message == "" {
		message = "요청 확인 필요"
	}
	return c.Status(status).JSON(httpErrorEnvelope{Code: code, Message: message, Details: nil})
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
	setWebSessionCookie(c, renewal.id, renewal.expires)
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
	id, present, valid := webSessionID(c)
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
		if session, err := s.Validate(c, c.Get("X-WTS-Method"), c.Get("X-WTS-Upgrade")); session == nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	app.Use(func(c *fiber.Ctx) error {
		_, present, _ := webSessionID(c)
		if !present || s.disabled {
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
			setWebSessionCookie(c, renewal.id, renewal.expires)
		}
		if c.GetRespHeader(fiber.HeaderCacheControl) != "no-store, no-transform" {
			c.Set(fiber.HeaderCacheControl, "no-store")
		}
		return err
	})
}

func setWebSessionCookie(c *fiber.Ctx, id string, expires time.Time) {
	maxAge := int(webSessionTTL.Seconds())
	if renewal, ok := c.Locals("wts.cookie-renewal").(webSessionRenewal); ok && id != "" {
		maxAge = int(renewal.expires.Sub(renewal.now).Seconds())
	}
	if id == "" {
		maxAge = -1
		expires = time.Unix(1, 0)
	}
	// Fiber/fasthttp serializes only Max-Age when it is positive. Preserve both
	// expiry attributes in the raw header, with exactly one cookie of this name.
	cookie := &http.Cookie{Name: WebSessionCookie, Value: id, Path: "/", Secure: true,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: maxAge}
	c.Response().Header.DelCookie(WebSessionCookie)
	c.Response().Header.Add(fiber.HeaderSetCookie, cookie.String())
}

func (s *WebSessions) status(c *fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	result := fiber.Map{"configured": s.Configured(), "authenticated": false}
	if s.disabled {
		s.mu.Lock()
		defer s.mu.Unlock()
		session, now, anchor := s.devSessionLocked(), s.now(), minuteID()
		for id, stamp := range session.minuteAnchors {
			if now.Sub(stamp) > 20*time.Second {
				delete(session.minuteAnchors, id)
			}
		}
		session.minuteAnchors[anchor] = now
		result["configured"], result["authenticated"] = true, true
		result["time_anchor"] = fiber.Map{"anchor_id": anchor, "server_ms": now.UnixMilli()}
		result["expires_at"] = now.Add(webSessionTTL).UTC().Format(time.RFC3339)
		return c.JSON(result)
	}
	id, present, valid := webSessionID(c)
	if !valid {
		setWebSessionCookie(c, "", time.Time{})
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
			anchor := minuteID()
			now := s.now()
			if session.minuteOwner == "" || anchor == "" {
				return webSessionError(c, 503, "web_auth_unavailable")
			}
			if session.minuteAnchors == nil {
				session.minuteAnchors = map[string]time.Time{}
			}
			for id, stamp := range session.minuteAnchors {
				if now.Sub(stamp) > 20*time.Second {
					delete(session.minuteAnchors, id)
				}
			}
			session.minuteAnchors[anchor] = now
			result["time_anchor"] = fiber.Map{"anchor_id": anchor, "server_ms": now.UnixMilli()}
			result["authenticated"] = true
			result["expires_at"] = session.expiry().UTC().Format(time.RFC3339)
			return c.JSON(result)
		}
	}
	if present {
		setWebSessionCookie(c, "", time.Time{})
	}
	return c.JSON(result)
}

func (s *WebSessions) login(c *fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	if !s.Configured() {
		return webSessionError(c, 503, "web_auth_unavailable")
	}
	// Include parsing, verification and issuance in the same critical section
	// as logout-all: an earlier verified login cannot resurrect a revoked store.
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prune(now)
	oldID, present, valid := webSessionID(c)
	oldKey := sha256.Sum256([]byte(oldID))
	// Clear stale cookies on failure; successful login replaces this cookie.
	if present && (!valid || s.sessions[oldKey] == nil) {
		setWebSessionCookie(c, "", time.Time{})
	}
	// Cross-site requests are rejected before they reach the attempt budget: a
	// foreign page must not be able to exhaust the global limit and lock the
	// operator out. Same-origin guesses are still counted below.
	if !s.csrf(c, c.Method(), "") {
		return webSessionError(c, 403, "csrf_rejected")
	}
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
	setWebSessionCookie(c, id, session.ExpiresAt)
	return c.JSON(fiber.Map{"authenticated": true, "expires_at": session.ExpiresAt.UTC().Format(time.RFC3339)})
}

func (s *WebSessions) logout(all bool) fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		if !s.Configured() {
			return webSessionError(c, 503, "web_auth_unavailable")
		}
		id, present, valid := webSessionID(c)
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
		if all {
			for key := range s.sessions {
				s.remove(key)
			}
		} else {
			s.remove(key)
		}
		setWebSessionCookie(c, "", time.Time{})
		return c.SendStatus(fiber.StatusNoContent)
	}
}
