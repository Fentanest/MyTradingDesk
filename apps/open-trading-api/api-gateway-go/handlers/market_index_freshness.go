package handlers

// N1 domestic-index freshness authority. Product reads consume only the durable
// confirmed KRX dates in the WTS calendar artifact. Calling Toss
// from a read path, weekday arithmetic, and candle bucket labels were rejected:
// none is the canonical KRX proof and a read must never trigger provider I/O. If
// the cache is absent or malformed, callers fail closed instead of presenting an
// old store row as live. `display to` remains the UI range ceiling.

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

// KRX index D settles on its own clock: regular close + 40 min (16:10 on an
// ordinary day). Same rule as core candle_time::KR_INDEX_SETTLE_HHMM, so the
// expected trading day advances exactly when core closes that day's index bar.
const indexCalendarFinalityWait = 40 * time.Minute

type indexCalendarBoundary struct {
	Date      string
	CloseAt   time.Time
	Source    string
	CheckedAt time.Time
}

func latestConfirmedKRXTradingDay(ctx context.Context, d *Deps, now time.Time) (indexCalendarBoundary, error) {
	_ = ctx
	if d == nil {
		return indexCalendarBoundary{}, fmt.Errorf("WTS market calendar is unavailable")
	}
	reader, err := wtsCalendarForDeps(d).sessionSnapshot()
	if err != nil {
		return indexCalendarBoundary{}, fmt.Errorf("WTS market calendar: %w", err)
	}
	days := reader.(wtsCalendarSnapshot)
	officialMode := false
	for _, day := range days {
		officialMode = officialMode || (day.Market == "kr" && day.Venue == "krx" && (officialTagged(day) || mcalTagged(day)))
	}
	if officialMode {
		today, ok := days[[3]string{"kr", "krx", now.In(kstZone).Format("20060102")}]
		if !ok || !(officialAdmitted(today) || mcalAdmitted(today)) {
			return indexCalendarBoundary{}, fmt.Errorf("official current date unverified")
		}
	}
	candidates := make([]indexCalendarBoundary, 0, len(days))
	ordered := []marketCalendarLedgerEntry{}
	for _, day := range days {
		if day.Market == "kr" && day.Venue == "krx" && day.Date <= now.In(kstZone).Format("20060102") {
			ordered = append(ordered, day)
		}
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Date > ordered[j].Date })
	for _, day := range ordered {
		if (officialTagged(day) && !officialAdmitted(day)) || (mcalTagged(day) && !mcalAdmitted(day)) {
			return indexCalendarBoundary{}, fmt.Errorf("official date unverified: %s", day.Date)
		}
		// Preserve the old reader's confirmed-only index finality condition.
		// Rule-projected, closed, and unknown dates never advance this boundary.
		if day.Market != "kr" || day.Venue != "krx" || (day.State != calendarConfirmedOpen && !(day.State == calendarRuleOpen && officialAdmitted(day))) {
			continue
		}
		date, err := time.ParseInLocation("20060102", day.Date, kstZone)
		if err != nil {
			continue
		}
		closeAt := date.Add(15*time.Hour + 30*time.Minute)
		if officialTagged(day) {
			if !officialAdmitted(day) {
				continue
			}
			found := false
			for _, v := range oa(day.Proof.Official.Entry["windows"]) {
				w := oo(v)
				if w["window_code"] == "regular" {
					seconds, e := boundaryClock(osText(w["end"]))
					if e != nil {
						return indexCalendarBoundary{}, e
					}
					closeAt = date.Add(time.Duration(seconds) * time.Second)
					found = true
					break
				}
			}
			if !found {
				if !date.After(now.In(kstZone)) {
					return indexCalendarBoundary{}, fmt.Errorf("official_schedule_unverified: %s", day.Date)
				}
				continue
			}
		} else if mcalAdmitted(day) && day.BoundaryOverrides != nil {
			// Imported special sessions require their normalized closing auction.
			found := false
			for _, window := range day.BoundaryOverrides.Windows {
				if window.WindowCode == "closing_auction" {
					seconds, err := boundaryClock(window.End)
					if err != nil {
						return indexCalendarBoundary{}, err
					}
					closeAt = date.Add(time.Duration(seconds) * time.Second)
					found = true
					break
				}
			}
			if !found {
				return indexCalendarBoundary{}, fmt.Errorf("import schedule unverified: %s", day.Date)
			}
		} else if day.BoundaryOverrides != nil {
			// The snapshot validated these as sorted, non-overlapping KRX
			// windows with emissions. The last window has the latest close.
			windows := day.BoundaryOverrides.Windows
			if len(windows) == 0 {
				return indexCalendarBoundary{}, fmt.Errorf("boundary override schedule unverified: %s", day.Date)
			}
			window := windows[len(windows)-1]
			end, err := boundaryClock(window.End)
			if err != nil {
				return indexCalendarBoundary{}, err
			}
			if window.WindowCode == "closing_auction" || window.WindowCode == "opening_auction" {
				start, err := boundaryClock(window.Start)
				if err != nil {
					return indexCalendarBoundary{}, err
				}
				if end-start == 1 { // Core interprets this interval as a single print at Start.
					end = start
				}
			}
			closeAt = date.Add(time.Duration(end) * time.Second)
		}
		if now.Before(closeAt.Add(indexCalendarFinalityWait)) {
			continue
		}
		candidates = append(candidates, indexCalendarBoundary{
			Date: day.Date, CloseAt: closeAt, Source: day.Source, CheckedAt: now,
		})
		break
	}
	if len(candidates) == 0 {
		return indexCalendarBoundary{}, fmt.Errorf("WTS market calendar has no finalized open day")
	}
	sort.Slice(candidates, func(left, right int) bool { return candidates[left].Date < candidates[right].Date })
	return candidates[len(candidates)-1], nil
}

func completionDate(displayTo string, boundary indexCalendarBoundary) string {
	to := strings.TrimSpace(displayTo)
	if len(to) == 8 && to < boundary.Date {
		return to
	}
	return boundary.Date
}

func addIndexFreshness(payload fiber.Map, rows []any, boundary indexCalendarBoundary) fiber.Map {
	dataAsOf := ""
	for _, item := range rows {
		date := mapString(asMap(item), "stck_bsop_date")
		if len(date) == 8 && date > dataAsOf {
			dataAsOf = date
		}
	}
	payload["data_as_of"] = dataAsOf
	if boundary.Date == "" {
		payload["freshness"] = "unknown"
		return payload
	}
	payload["calendar_source"] = boundary.Source
	payload["expected_data_as_of"] = boundary.Date
	if dataAsOf >= boundary.Date {
		payload["freshness"] = "fresh"
		delete(payload, "stale_reason")
		return payload
	}
	payload["freshness"] = "stale"
	payload["stale"] = true
	payload["stale_reason"] = fmt.Sprintf("data_as_of=%s is behind confirmed KRX trading day %s", dataAsOf, boundary.Date)
	return payload
}

func indexUnavailable(c *fiber.Ctx, outputKey, reason string, boundary *indexCalendarBoundary) error {
	payload := fiber.Map{
		"rt_cd": "1", "msg_cd": "STORE_UNAVAILABLE", "msg1": reason,
		"source": "history-cache:KIS", outputKey: []any{}, "unavailable": true,
		"unavailable_reason": reason, "data_as_of": "", "freshness": "unavailable",
		"stale_reason": reason,
	}
	if boundary != nil {
		payload["calendar_source"] = boundary.Source
		payload["expected_data_as_of"] = boundary.Date
	}
	return c.Status(fiber.StatusServiceUnavailable).JSON(payload)
}
