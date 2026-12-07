package handlers

// N15 B1 / L7-E1 pass one core authority without refreshing its clock or
// caching it, and bind the response to the gateway clock before sending.
// Reusing chart TTLs, asking a broker after calendar failure, or forwarding
// the raw remaining lifetime (which would let a nearly expired answer regain
// its full 30 seconds) were rejected.
import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

func RegisterSessionAuthority(r fiber.Router, deps *Deps) {
	registerSessionAuthority(r, deps.RustEngine, &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}, time.Now)
}

// registerSessionAuthority installs the single market endpoint and the legacy
// overseas path. Both call the same core evaluator; only query validation and
// the default market differ.
func registerSessionAuthority(r fiber.Router, core string, client *http.Client, now func() time.Time) {
	r.Get("/session-authority", sessionAuthorityHandler(core, client, now, false))
	r.Get("/overseas/session-authority", sessionAuthorityHandler(core, client, now, true))
}

func sessionAuthorityHandler(core string, client *http.Client, now func() time.Time, legacy bool) fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		market := c.Query("market", "us")
		if legacy {
			market = "us"
		}
		exchange := c.Query("exchange")
		if market != "kr" && market != "us" {
			return c.Status(400).JSON(fiber.Map{"state": "unavailable", "reason": "unsupported_market"})
		}
		if !supportedSessionExchange(market, exchange) {
			return c.Status(400).JSON(fiber.Map{"state": "unavailable", "reason": "unsupported_exchange"})
		}
		unavailable := func(reason string) error {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"state": "unavailable", "reason": reason})
		}
		target := strings.TrimRight(core, "/") + "/api/session-authority?market=" + url.QueryEscape(market) + "&exchange=" + url.QueryEscape(exchange)
		req, err := http.NewRequestWithContext(c.UserContext(), http.MethodGet, target, nil)
		if err != nil {
			return unavailable("authority_request_failed")
		}
		start := now()
		resp, err := client.Do(req)
		if err != nil {
			return unavailable("authority_request_failed")
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return unavailable("authority_upstream_unavailable")
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
		if err != nil || len(raw) > 65536 {
			return unavailable("authority_response_invalid")
		}
		at, until, valid := validSessionAuthority(raw, market, exchange)
		if !valid {
			return unavailable("authority_response_invalid")
		}
		end := now()
		if end.Before(start) || at > end.Unix() || end.Unix() >= until || end.Sub(start) >= time.Duration(until-at)*time.Second {
			return unavailable("authority_expired_or_clock_anomaly")
		}
		// The sender's clock, not the core's lifetime, limits the confirmation.
		remaining := until*1000 - end.UnixMilli()
		if remaining <= 0 {
			return unavailable("authority_expired_or_clock_anomaly")
		}
		// Preserve the validated core bytes and append the bound lifetime at the
		// end of the object, so no existing field or order changes.
		trimmed := strings.TrimRight(string(raw), " \t\r\n")
		if !strings.HasSuffix(trimmed, "}") {
			return unavailable("authority_response_invalid")
		}
		body := trimmed[:len(trimmed)-1] + `,"server_remaining_ms":` + strconv.FormatInt(remaining, 10) + "}"
		c.Set("Content-Type", "application/json")
		return c.Send([]byte(body))
	}
}

func supportedSessionExchange(market, exchange string) bool {
	switch market {
	case "kr":
		return exchange == "KRX" || exchange == "NXT" || exchange == "UN"
	case "us":
		return exchange == "NAS" || exchange == "NYS" || exchange == "AMS"
	}
	return false
}

func validSessionAuthority(raw []byte, market, exchange string) (int64, int64, bool) {
	var v map[string]json.RawMessage
	if json.Unmarshal(raw, &v) != nil || v == nil {
		return 0, 0, false
	}
	return validSessionAuthorityWithHandoff(v, market, exchange)
}

// validSessionAuthorityWithHandoff validates the display handoff (`next_authority`)
// one level deep. Orders never consume it; any malformed handoff fails the whole
// response closed, and `unknown`/`unavailable` next sections are never attached.
func validSessionAuthorityWithHandoff(v map[string]json.RawMessage, market, exchange string) (int64, int64, bool) {
	at, until, ok := validateSessionAuthorityObject(v, market, exchange)
	if !ok {
		return 0, 0, false
	}
	raw, present := v["next_authority"]
	if !present || string(raw) == "null" {
		return at, until, true
	}
	// A display handoff is meaningful only on a decided parent section.
	var parentState string
	if json.Unmarshal(v["state"], &parentState) != nil || (parentState != "open" && parentState != "closed") {
		return 0, 0, false
	}
	var next map[string]json.RawMessage
	if json.Unmarshal(raw, &next) != nil || next == nil {
		return 0, 0, false
	}
	if _, nested := next["next_authority"]; nested {
		return 0, 0, false
	}
	nextAt, nextUntil, ok := validateSessionAuthorityObject(next, market, exchange)
	if !ok || nextAt != until || nextUntil <= nextAt || nextUntil > at+30 {
		return 0, 0, false
	}
	var state string
	if json.Unmarshal(next["state"], &state) != nil || (state != "open" && state != "closed") {
		return 0, 0, false
	}
	return at, until, true
}

// validateSessionAuthorityObject applies the shared wire rules to one object,
// including `unknown`/`unavailable` nulling rules and hashes.
func validateSessionAuthorityObject(v map[string]json.RawMessage, market, exchange string) (int64, int64, bool) {
	text := func(k string) (string, bool) {
		var s string
		r, ok := v[k]
		if !ok || string(r) == "null" || json.Unmarshal(r, &s) != nil {
			return "", false
		}
		return s, true
	}
	null := func(k string) bool { r, ok := v[k]; return ok && string(r) == "null" }
	integer := func(k string) (int64, bool) {
		var n int64
		r, ok := v[k]
		if !ok || string(r) == "null" || json.Unmarshal(r, &n) != nil || n < 0 || n > 9007199254740991 {
			return 0, false
		}
		return n, true
	}
	hash := func(k string) bool {
		s, ok := text(k)
		return ok && len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
	}
	version, ok := integer("schema_version")
	if !ok || version != 1 {
		return 0, 0, false
	}
	gotMarket, mok := text("market")
	ex, eok := text("exchange")
	reason, rok := text("reason")
	state, sok := text("state")
	at, aok := integer("as_of")
	until, uok := integer("valid_until")
	if !mok || gotMarket != market || !eok || ex != exchange || !rok || reason == "" || !sok || !aok || !uok || until <= at || until-at > 30 {
		return 0, 0, false
	}
	calendar, _ := text("calendar_state")
	basis, _ := text("basis")
	if state == "unknown" || state == "unavailable" {
		for _, k := range []string{"active_session", "trading_date", "session_start_ts", "calendar_generation", "authority_generation"} {
			if !null(k) {
				return 0, 0, false
			}
		}
		if !(null("calendar_state") && null("basis") || state == "unknown" && calendar == "unverified" && basis == "unverified") {
			return 0, 0, false
		}
		if !null("slot_generation") && (state != "unknown" || !hash("slot_generation")) {
			return 0, 0, false
		}
		return at, until, true
	}
	if state != "open" && state != "closed" {
		return 0, 0, false
	}
	if !(calendar == "confirmed_open" || calendar == "confirmed_closed" || calendar == "rule_projected_open" || calendar == "rule_projected_closed") {
		return 0, 0, false
	}
	expectedBasis := "confirmed"
	if strings.HasPrefix(calendar, "rule_projected_") {
		expectedBasis = "rule_projected"
	}
	if basis != expectedBasis {
		return 0, 0, false
	}
	day, dok := text("trading_date")
	parsed, err := time.Parse("2006-01-02", day)
	if !dok || err != nil || parsed.Format("2006-01-02") != day {
		return 0, 0, false
	}
	for _, k := range []string{"slot_generation", "calendar_generation", "authority_generation"} {
		if !hash(k) {
			return 0, 0, false
		}
	}
	if state == "closed" {
		return at, until, null("active_session") && null("session_start_ts")
	}
	active, ok := text("active_session")
	start, tok := integer("session_start_ts")
	return at, until, ok && sessionAuthorityActive(market, exchange, active) && tok && start <= at && strings.HasSuffix(calendar, "_open")
}

func sessionAuthorityActive(market, exchange, active string) bool {
	switch market {
	case "kr":
		switch exchange {
		case "KRX":
			switch active {
			case "opening_auction", "regular", "closing_auction",
				"post_offhours_close", "post_offhours_single", "krx_aftermarket":
				return true
			}
		case "NXT":
			switch active {
			case "pre", "main", "restricted_order_entry", "after":
				return true
			}
		case "UN":
			switch active {
			case "nxt_pre", "opening_auction", "krx_lead", "krx_nxt_regular",
				"closing_restriction", "closing_price_after_order",
				"closing_price_after_execution", "nxt_after":
				return true
			}
		}
	case "us":
		switch active {
		case "daytime", "premarket", "regular", "after":
			return true
		}
	}
	return false
}
