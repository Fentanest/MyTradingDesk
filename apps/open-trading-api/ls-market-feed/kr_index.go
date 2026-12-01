package main

import (
	"context"
	"strconv"
	"strings"
	"time"
)

var krIndexIdentity = map[string]struct{ id, code string }{
	"001": {"kospi", "0001"},
	"101": {"kospi200", "2001"},
	"301": {"kosdaq", "1001"},
}

func normalizeKRIndex(header, body map[string]any, received time.Time) (map[string]string, bool) {
	upcode := strings.TrimSpace(toStr(body["upcode"]))
	identity, ok := krIndexIdentity[upcode]
	if !ok {
		return nil, false
	}
	if key := strings.TrimSpace(toStr(header["tr_key"])); key != "" && key != upcode {
		return nil, false
	}
	priceText := strings.TrimSpace(toStr(body["jisu"]))
	price, err := strconv.ParseFloat(priceText, 64)
	if err != nil || !(price > 0) || price > 1e12 {
		return nil, false
	}
	clock := strings.TrimSpace(toStr(body["time"]))
	if _, err := time.Parse("150405", clock); len(clock) != 6 || err != nil {
		return nil, false
	}
	sign := strings.TrimSpace(toStr(body["sign"]))
	// IJ_ carries a provider clock and no date. Keep the receipt time separate.
	snap := map[string]string{
		"kind": "index", "market": "kr", "upcode": upcode,
		"index_id": identity.id, "code": identity.code,
		"source": providerLS, "tr_cd": indexObservationTR, "tz": "Asia/Seoul",
		"price": priceText, "sign": sign, "provider_time": clock,
		"recv_ts":     strconv.FormatInt(received.UnixMilli(), 10),
		"received_at": received.UTC().Format(time.RFC3339Nano),
	}
	for _, field := range []struct{ key, raw string }{
		{"change", "change"}, {"change_pct", "drate"}, {"open", "openjisu"},
		{"high", "highjisu"}, {"low", "lowjisu"}, {"cvolume", "cvolume"},
		{"volume", "volume"}, {"value", "value"},
	} {
		value := strings.TrimSpace(toStr(body[field.raw]))
		if (field.key == "change" || field.key == "change_pct") && (sign == "4" || sign == "5") {
			if number, err := strconv.ParseFloat(value, 64); err == nil && number > 0 {
				value = "-" + strings.TrimPrefix(value, "+")
			}
		}
		// Write empty optional fields as well so HSET cannot carry over a
		// previous frame's values when the current frame omits a field.
		snap[field.key] = value
	}
	return snap, true
}

func (b *RedisBus) publishKRIndex(ctx context.Context, snap map[string]string) error {
	upcode := snap["upcode"]
	key := "md:index:kr:" + upcode
	pipe := b.rdb.Pipeline()
	pipe.HSet(ctx, key, snap)
	pipe.Expire(ctx, key, snapshotKeyTTL)
	pipe.Publish(ctx, "md:indextick:kr:"+upcode, snapshotJSON(snap))
	_, err := pipe.Exec(ctx)
	return err
}
