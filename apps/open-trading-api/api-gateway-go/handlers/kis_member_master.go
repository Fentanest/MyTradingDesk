package handlers

import (
	"time"

	"github.com/gofiber/fiber/v2"
)

// marketMemberMaster serves the KIS member list (code + name) for the member picker.
// The list changes rarely, so the shared market cache keeps it for a day.
func marketMemberMaster(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		return serveCachedMarket(c, marketCacheKey("kis-member-master"), 24*time.Hour, 7*24*time.Hour, func() (fiber.Map, string, error) {
			payload, err := fetchCoreLSPayload(d, c, "/api/ls/member-master")
			if err != nil {
				return nil, "", err
			}
			return fiber.Map{"members": payload["members"]}, "MEMCODE", nil
		})
	}
}
