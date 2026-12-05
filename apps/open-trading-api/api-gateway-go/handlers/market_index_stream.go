package handlers

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func marketRedisIndexStream(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		upcodes := marketdata.DefaultKRIndexUpcodes()
		if raw := c.Query("upcodes"); raw != "" {
			upcodes = nil
			seen := make(map[string]bool)
			for _, code := range strings.Split(raw, ",") {
				code = strings.TrimSpace(code)
				if !marketdata.SupportedKRIndexUpcode(code) {
					return errJSON(c, fiber.StatusBadRequest, "unsupported index upcode")
				}
				if !seen[code] {
					upcodes = append(upcodes, strings.Clone(code))
					seen[code] = true
				}
			}
		}
		md := d.MarketData
		if md == nil {
			return redisUnavailable(c)
		}
		return d.serveSSE(c, func(ctx context.Context, s *sseStream) {
			ticks, err := md.SubscribeKRIndices(ctx, upcodes)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("KR index stream subscribe: %v", err)
				}
				return
			}
			snapshots, err := md.KRIndexSnapshots(ctx, upcodes)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("KR index stream snapshots: %v", err)
				}
				return
			}
			// The queue can hold ticks already reflected in the snapshot, or
			// older than it. Preserve the last observed value across startup.
			snapshotTimes := make(map[string]time.Time, len(snapshots))
			for _, snap := range snapshots {
				if !s.Emit("index", snap) {
					return
				}
				snapshotTimes[snap.Upcode], _ = time.Parse(time.RFC3339Nano, snap.ReceivedAt)
			}
			for {
				select {
				case <-ctx.Done():
					return
				case tick, ok := <-ticks:
					if !ok {
						return
					}
					at, err := time.Parse(time.RFC3339Nano, tick.ReceivedAt)
					if snapshotAt := snapshotTimes[tick.Upcode]; err == nil && !snapshotAt.IsZero() && !at.After(snapshotAt) {
						continue
					}
					if !s.Emit("index", tick) {
						return
					}
				case <-s.Heartbeat:
					if !s.Ping() {
						return
					}
				}
			}
		})
	}
}
