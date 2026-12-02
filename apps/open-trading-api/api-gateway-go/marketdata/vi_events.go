package marketdata

import (
	"context"
	"encoding/json"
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
	timestamps := make(map[string]int64, len(fields))
	for i, value := range events.Val() {
		var event map[string]string
		if raw, ok := value.(string); ok && json.Unmarshal([]byte(raw), &event) == nil && currentEntryRow(event, today) {
			timestamps[fields[i]] = atoiSafe(event["recv_ts"])
		}
	}
	return activeVIs(active.Val(), today), timestamps, nil
}
