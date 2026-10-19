package handlers

// The public query reads the same WTS artifact as order/session consumers.
// It cannot select an upstream path or trigger collection.

import (
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

func RegisterMarketCalendarQuery(g fiber.Router, d *Deps) {
	g.Get("/market-calendar", marketCalendarQuery(d))
}

func marketCalendarQuery(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		rawQuery := string(c.Request().URI().QueryString())
		values, err := url.ParseQuery(rawQuery)
		if err != nil || len(rawQuery) > 1024 || !validMarketCalendarQuery(values) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": fiber.Map{"code": "invalid_query"}})
		}
		if d == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": fiber.Map{"code": "calendar_reader_unavailable"}})
		}
		reader, err := NewWTSCalendar(d.DataRoot).sessionSnapshot()
		if err != nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": fiber.Map{"code": "calendar_reader_unavailable"}})
		}
		market, venue := strings.ToLower(values.Get("market")), strings.ToLower(values.Get("venue"))
		if market == "us" {
			venue = "regular"
		}
		entry, exists := reader.(wtsCalendarSnapshot)[[3]string{market, venue, strings.ReplaceAll(values.Get("date"), "-", "")}]
		// Unknown/absent dates retain a typed HTTP 200 result; unreadable
		// artifacts remain HTTP 503. Never infer an open weekday.
		payload := fiber.Map{"state": calendarUnverified, "basis": "unverified", "reason": "evidence_absent", "proof": nil, "observed_at": nil, "coverage": nil, "refresh_status": "validated"}
		if exists {
			payload["state"], payload["basis"], payload["proof"] = entry.State, entry.Basis, entry.Proof
			payload["reason"] = "calendar_evidence"
			if mcalTagged(entry) {
				payload["official_schedule"] = mcalHealth(entry, time.Now())
			}
			if officialTagged(entry) {
				payload["official_schedule"] = wtsOfficialHealth(entry, time.Now())
			}
			if entry.State == calendarRuleOpen || entry.State == calendarRuleClosed {
				payload["reason"] = "annual_rule_projection"
			} else if entry.State == calendarUnverified {
				payload["reason"] = "evidence_incomplete"
			}
		}
		return c.JSON(payload)
	}
}

func validMarketCalendarQuery(values url.Values) bool {
	if len(values) < 2 || len(values) > 3 {
		return false
	}
	for key, entries := range values {
		if (key != "market" && key != "venue" && key != "date") || len(entries) != 1 || strings.TrimSpace(entries[0]) != entries[0] {
			return false
		}
	}
	market := strings.ToLower(values.Get("market"))
	venue := strings.ToLower(values.Get("venue"))
	if (market == "kr" && venue != "krx" && venue != "nxt") || (market == "us" && venue != "" && venue != "regular") {
		return false
	}
	if market != "kr" && market != "us" {
		return false
	}
	date := values.Get("date")
	format := "20060102"
	if len(date) == 10 {
		format = "2006-01-02"
	}
	_, err := time.Parse(format, date)
	return err == nil
}
