package marketdata

// N14-E bounded realtime-candle Redis reader. The HTTP layer owns request and
// response byte caps; this layer guarantees each Redis list read is maxBars+1,
// keeps per-code failures typed, and never drops malformed rows silently.

import (
	"context"
	"encoding/json"
	"math"
	"strings"

	"github.com/redis/go-redis/v9"
)

type CandleBatchStatus string

const (
	CandleBatchOK           CandleBatchStatus = "ok"
	CandleBatchEmpty        CandleBatchStatus = "empty"
	CandleBatchInvalidCode  CandleBatchStatus = "invalid_code"
	CandleBatchAxisMismatch CandleBatchStatus = "axis_mismatch"
	// CandleBatchListingAmbiguous: no listing was given and more than one
	// listing's physical series holds rows for the code. Never merged or picked.
	CandleBatchListingAmbiguous CandleBatchStatus = "listing_ambiguous"
	// CandleBatchSessionAxisUnavailable: the feed reports it does not carry the
	// requested axis for a required tuple of this code, so an empty read is that
	// known cause, not "no trades".
	CandleBatchSessionAxisUnavailable CandleBatchStatus = "session_axis_unavailable"
	// CandleBatchDemandStateUnavailable: an empty read could not be checked
	// against the feed's demand state (status unreadable, field absent or not
	// valid JSON), so it is not claimed to be "no trades".
	CandleBatchDemandStateUnavailable CandleBatchStatus = "demand_state_unavailable"
	CandleBatchRedisError             CandleBatchStatus = "redis_error"
	CandleBatchDecodeError            CandleBatchStatus = "decode_error"
	CandleBatchLimitExceeded          CandleBatchStatus = "limit_exceeded"
)

type CandleBatchReadResult struct {
	Code string
	// Coordinate is the physical series this result was read from. Results are
	// one-to-one, in order, with the coordinates passed to the reader.
	Coordinate RealtimeCoordinate
	Status     CandleBatchStatus
	Bars       []MinuteBar
}

// BatchCandlesBounded returns exactly one result for every input coordinate and
// never performs an unbounded LRANGE. Each coordinate names one physical
// series (`md:candle:{market}:{listing}:{symbol}:{feed_axis}:1m`, the key the
// feed writes), so the same symbol on another axis is never read in its place.
// `maxBars+1` is deliberate: the extra row proves whether returning the list
// would violate the declared cap.
func (c *Client) BatchCandlesBounded(ctx context.Context, coords []RealtimeCoordinate, maxBars int) []CandleBatchReadResult {
	results := make([]CandleBatchReadResult, len(coords))
	keys := make([]string, len(coords))
	for i, coord := range coords {
		code := strings.ToUpper(strings.TrimSpace(coord.Symbol))
		results[i] = CandleBatchReadResult{Code: code, Coordinate: coord}
		key, err := coord.CandleKey()
		if err != nil {
			results[i].Status = CandleBatchInvalidCode
			continue
		}
		keys[i] = key
	}
	if c == nil || c.rdb == nil || maxBars <= 0 {
		for i := range coords {
			if keys[i] != "" {
				results[i].Status = CandleBatchRedisError
			}
		}
		return results
	}
	pipe := c.rdb.Pipeline()
	cmds := make([]*redis.StringSliceCmd, len(coords))
	for i := range coords {
		if keys[i] == "" {
			continue
		}
		// newest-last list: read only the newest maxBars+1 rows.
		cmds[i] = pipe.LRange(ctx, keys[i], int64(-maxBars-1), -1)
	}
	_, _ = pipe.Exec(ctx) // command errors are classified per coordinate below.
	for i := range coords {
		if keys[i] == "" {
			continue
		}
		result := results[i]
		rows, err := cmds[i].Result()
		if err != nil && err != redis.Nil {
			result.Status = CandleBatchRedisError
			results[i] = result
			continue
		}
		if len(rows) > maxBars {
			result.Status = CandleBatchLimitExceeded
			results[i] = result
			continue
		}
		if len(rows) == 0 {
			result.Status = CandleBatchEmpty
			result.Bars = []MinuteBar{}
			results[i] = result
			continue
		}
		bars := make([]MinuteBar, 0, len(rows))
		valid := true
		for _, row := range rows {
			var bar MinuteBar
			if err := json.Unmarshal([]byte(row), &bar); err != nil || bar.Ts <= 0 ||
				!finitePositive(bar.Open) || !finitePositive(bar.High) || !finitePositive(bar.Low) ||
				!finitePositive(bar.Cls) || math.IsNaN(bar.Vol) || math.IsInf(bar.Vol, 0) || bar.Vol < 0 {
				valid = false
				break
			}
			bars = append(bars, bar)
		}
		if !valid {
			result.Status = CandleBatchDecodeError
			results[i] = result
			continue
		}
		result.Status = CandleBatchOK
		result.Bars = bars
		results[i] = result
	}
	return results
}

func finitePositive(value float64) bool {
	return value > 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}
