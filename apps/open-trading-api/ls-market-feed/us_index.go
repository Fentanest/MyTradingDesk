package main

// MK2 measurement 2026-10-21: NAS@IXIC supplied same-day values with an
// approximately 15 minute delay. SPI@SPX and DJI@DJI ACKed but supplied no data,
// including isolated subscriptions. Do not advertise those as supported.
// Keep index data separate from equity ticks, candles and last-known equities.
import (
	"context"
	"strconv"
	"strings"
	"time"
)

const usIndexTR = "MK2"

func usIndexSubscriptions() []Sub {
	// The documented 16-character padding is required: unpadded keys closed
	// the measured socket before registration completed.
	return []Sub{{usIndexTR, "NAS@IXIC        "}}
}

func normalizeUSIndex(header, body map[string]any, received time.Time) (map[string]string, bool) {
	symbol := strings.TrimSpace(toStr(body["xsymbol"]))
	if symbol != "NAS@IXIC" || strings.TrimSpace(toStr(header["tr_key"])) != symbol {
		return nil, false
	}
	date, clock := toStr(body["date"]), toStr(body["time"])
	koDate, koClock := toStr(body["kodate"]), toStr(body["kotime"])
	quoted, ok := frameInstantKST(koDate, koClock)
	if !ok || nyLoc == nil || quoted.In(nyLoc).Format("20060102150405") != date+clock {
		return nil, false
	}
	price, err := strconv.ParseFloat(toStr(body["price"]), 64)
	if err != nil || !(price > 0) || price > 1e12 {
		return nil, false
	}
	snap := map[string]string{
		"kind": "index", "market": "us", "symbol": "IXIC", "xsymbol": symbol,
		"source": providerLS, "tr_cd": usIndexTR, "tz": tzNewYork,
		"date": date, "trade_time": clock, "kor_date": koDate, "kor_time": koClock,
		"quoted_at": quoted.UTC().Format(time.RFC3339Nano),
		"recv_ts":   strconv.FormatInt(received.UnixMilli(), 10),
	}
	for _, field := range []string{"price", "open", "high", "low", "change", "sign", "volume"} {
		if value := strings.TrimSpace(toStr(body[field])); value != "" {
			snap[field] = value
		}
	}
	snap["change_pct"] = strings.TrimSpace(toStr(body["uprate"]))
	return snap, true
}

func (b *RedisBus) publishUSIndex(ctx context.Context, snap map[string]string) error {
	key := "md:index:" + snap["xsymbol"]
	pipe := b.rdb.Pipeline()
	pipe.HSet(ctx, key, snap)
	pipe.Expire(ctx, key, snapshotKeyTTL)
	pipe.Publish(ctx, key, snapshotJSON(snap))
	_, err := pipe.Exec(ctx)
	return err
}
