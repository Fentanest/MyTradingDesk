package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

func VIEventKey(date string) string { return "md:vi:events:" + date }

func VIEventField(axis, code, exchange string) string {
	field := axis + ":" + code
	if axis == "unified" {
		field += ":" + exchange
	}
	return field
}

// ActiveVIsWithEvents reads membership and transition times atomically. A
// release is still observable after the writer removes it from md:vi:active.
func (c *Client) ActiveVIsWithEvents(ctx context.Context, fields []string) ([]VI, map[string]int64, error) {
	today := TodayKST(time.Now())
	pipe := c.rdb.TxPipeline()
	active := pipe.HGetAll(ctx, "md:vi:active")
	events := pipe.HMGet(ctx, VIEventKey(today), fields...)
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return nil, nil, err
	}
	rows := active.Val()
	timestamps := make(map[string]int64, len(fields))
	for i, field := range fields {
		activeField := strings.TrimPrefix(field, "krx:")
		if err := checkVIActivation(rows, activeField); err != nil {
			return nil, nil, err
		}
		if code, _, ok := strings.Cut(strings.TrimPrefix(field, "unified:"), ":"); strings.HasPrefix(field, "unified:") && ok {
			// Older unified rows can cover either venue until an ordered
			// exchange-specific transition replaces their membership.
			if err := checkVIActivation(rows, "unified:"+code); err != nil {
				return nil, nil, err
			}
		}
		value := events.Val()[i]
		if value == nil {
			continue
		}
		raw, ok := value.(string)
		event, valid := decodeStoredVI(raw)
		if !ok || !valid || !currentEntryRow(event, today) {
			return nil, nil, fmt.Errorf("malformed stored VI event for %s", field)
		}
		timestamps[field] = atoiSafe(event["recv_ts"])
	}
	return activeVIs(rows, today), timestamps, nil
}

// Only requested fields can make a scoped order-safety read fail. Display-only
// reads still filter the unscoped list through activeVIs.
func checkVIActivation(rows map[string]string, field string) error {
	if payload, exists := rows[field]; exists {
		if _, valid := decodeStoredVI(payload); !valid {
			return fmt.Errorf("malformed stored VI activation for %s", field)
		}
	}
	return nil
}

func decodeStoredVI(payload string) (map[string]string, bool) {
	var decoded map[string]*string
	if json.Unmarshal([]byte(payload), &decoded) != nil || decoded == nil {
		return nil, false
	}
	fields := make(map[string]string, len(decoded))
	for key, value := range decoded {
		if value == nil {
			return nil, false
		}
		fields[key] = *value
	}
	date, hasDate := fields["business_date"]
	if hasDate || fields["source"] == entrySafetySource {
		parsed, err := time.Parse("20060102", date)
		if err != nil || parsed.Year() <= 0 {
			return nil, false
		}
	}
	return fields, true
}
