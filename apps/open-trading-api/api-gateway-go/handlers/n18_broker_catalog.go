package handlers

// N18-A1/F records broker wire values with their product, venue, and operation.
// These facts are deliberately not connected to the order resolver: eligibility
// and the temporary 16:00-20:00 KST guard remain authoritative.

import (
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v2"
)

type n18BrokerOrderCode struct {
	Broker    string
	Product   string
	Venue     string
	Operation string
	Code      string
	Meaning   string
}

var n18KISOrderCodes = []n18BrokerOrderCode{
	{Broker: "kis", Product: "domestic_equity", Venue: "krx", Operation: "new_or_revise", Code: "41", Meaning: "limit"},
	{Broker: "kis", Product: "domestic_equity", Venue: "krx", Operation: "new_or_revise", Code: "42", Meaning: "limit_ioc"},
	{Broker: "kis", Product: "domestic_equity", Venue: "krx", Operation: "new_or_revise", Code: "43", Meaning: "limit_fok"},
	{Broker: "kis", Product: "domestic_equity", Venue: "krx", Operation: "new_or_revise", Code: "44", Meaning: "best_limit"},
	{Broker: "kis", Product: "domestic_equity", Venue: "krx", Operation: "new_or_revise", Code: "45", Meaning: "best_limit_ioc"},
	{Broker: "kis", Product: "domestic_equity", Venue: "krx", Operation: "new_or_revise", Code: "46", Meaning: "best_limit_fok"},
	{Broker: "kis", Product: "domestic_equity", Venue: "krx", Operation: "new_or_revise", Code: "47", Meaning: "priority_limit"},
	{Broker: "kis", Product: "domestic_equity", Venue: "nxt", Operation: "new_or_revise", Code: "27", Meaning: "limit_gtp"},
	{Broker: "kis", Product: "domestic_equity", Venue: "nxt", Operation: "new_or_revise", Code: "28", Meaning: "best_limit_gtp"},
	{Broker: "kis", Product: "domestic_equity", Venue: "nxt", Operation: "new_or_revise", Code: "29", Meaning: "priority_limit_gtp"},
}

func domesticStockCompInterestPreflight(c *fiber.Ctx, _ *Deps) error {
	for _, candidate := range []string{
		c.Query("mode"),
		c.Get("X-Trade-Mode"),
		c.Query("execution_profile"),
		c.Get("X-Execution-Profile"),
	} {
		candidate = strings.TrimSpace(candidate)
		if candidate != "" && !strings.EqualFold(candidate, "prod") {
			return fmt.Errorf("comp-interest is unavailable in paper mode")
		}
	}
	if mode(c) != "prod" {
		return fmt.Errorf("comp-interest is unavailable in paper mode")
	}
	value, present := firstQueryValue(c, "DATA_GB", "data_gb")
	if !present || strings.TrimSpace(value) == "" {
		return fmt.Errorf("DATA_GB is required and must be one of 1, 2, or 3")
	}
	if value != "1" && value != "2" && value != "3" {
		return fmt.Errorf("DATA_GB must be one of 1, 2, or 3")
	}
	return nil
}
