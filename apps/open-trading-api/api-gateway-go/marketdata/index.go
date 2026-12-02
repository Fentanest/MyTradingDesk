package marketdata

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/redis/go-redis/v9"
)

const (
	krIndexKeyPrefix     = "md:index:kr:"
	krIndexChannelPrefix = "md:indextick:kr:"
)

type KRIndexTick struct {
	Kind         string  `json:"kind"`
	Market       string  `json:"market"`
	Upcode       string  `json:"upcode"`
	IndexID      string  `json:"index_id"`
	Code         string  `json:"code"`
	Source       string  `json:"source"`
	TrCd         string  `json:"tr_cd"`
	TZ           string  `json:"tz"`
	Price        float64 `json:"price"`
	Change       string  `json:"change,omitempty"`
	ChangePct    string  `json:"change_pct,omitempty"`
	Sign         string  `json:"sign,omitempty"`
	Open         string  `json:"open,omitempty"`
	High         string  `json:"high,omitempty"`
	Low          string  `json:"low,omitempty"`
	Volume       string  `json:"volume,omitempty"`
	Value        string  `json:"value,omitempty"`
	ProviderTime string  `json:"provider_time"`
	RecvTS       int64   `json:"recv_ts"`
	ReceivedAt   string  `json:"received_at"`
	EventKind    string  `json:"event_kind"`
}

var krIndexUpcodes = [...]string{"001", "101", "301"}

func DefaultKRIndexUpcodes() []string {
	return append([]string(nil), krIndexUpcodes[:]...)
}

func SupportedKRIndexUpcode(upcode string) bool {
	for _, supported := range krIndexUpcodes {
		if supported == upcode {
			return true
		}
	}
	return false
}

func parseKRIndexTick(upcode string, fields map[string]string, eventKind string) (KRIndexTick, bool) {
	price, err := strconv.ParseFloat(fields["price"], 64)
	if err != nil || !(price > 0) || price > 1e12 || fields["upcode"] != upcode {
		return KRIndexTick{}, false
	}
	recvTS, _ := strconv.ParseInt(fields["recv_ts"], 10, 64)
	return KRIndexTick{
		Kind: fields["kind"], Market: fields["market"], Upcode: upcode,
		IndexID: fields["index_id"], Code: fields["code"], Source: fields["source"],
		TrCd: fields["tr_cd"], TZ: fields["tz"], Price: price, Sign: fields["sign"],
		Change: fields["change"], ChangePct: fields["change_pct"],
		Open: fields["open"], High: fields["high"], Low: fields["low"],
		Volume: fields["volume"], Value: fields["value"], ProviderTime: fields["provider_time"],
		RecvTS: recvTS, ReceivedAt: fields["received_at"], EventKind: eventKind,
	}, true
}

func (c *Client) KRIndexSnapshots(ctx context.Context, upcodes []string) ([]KRIndexTick, error) {
	pipe := c.rdb.Pipeline()
	reads := make([]*redis.MapStringStringCmd, len(upcodes))
	for i, upcode := range upcodes {
		reads[i] = pipe.HGetAll(ctx, krIndexKeyPrefix+upcode)
	}
	if _, err := pipe.Exec(ctx); err != nil && !redis.HasErrorPrefix(err, "WRONGTYPE") {
		return nil, err
	}
	var snapshots []KRIndexTick
	for i, read := range reads {
		fields, err := read.Result()
		if redis.HasErrorPrefix(err, "WRONGTYPE") {
			continue
		}
		if err != nil {
			return nil, err
		}
		if tick, ok := parseKRIndexTick(upcodes[i], fields, "snapshot"); ok {
			snapshots = append(snapshots, tick)
		}
	}
	return snapshots, nil
}

// SubscribeKRIndices waits for Redis to acknowledge SUBSCRIBE before callers
// read the snapshot hashes, so a tick during that read is queued for delivery.
func (c *Client) SubscribeKRIndices(ctx context.Context, upcodes []string) (<-chan KRIndexTick, error) {
	channels := make([]string, len(upcodes))
	for i, upcode := range upcodes {
		channels[i] = krIndexChannelPrefix + upcode
	}
	sub := c.rdb.Subscribe(ctx, channels...)
	if _, err := sub.Receive(ctx); err != nil {
		_ = sub.Close()
		return nil, err
	}
	messages := sub.Channel()
	out := make(chan KRIndexTick, 256)
	go func() {
		defer close(out)
		defer sub.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-messages:
				if !ok {
					return
				}
				var fields map[string]string
				if err := json.Unmarshal([]byte(msg.Payload), &fields); err != nil {
					continue
				}
				upcode := strings.TrimPrefix(msg.Channel, krIndexChannelPrefix)
				if tick, ok := parseKRIndexTick(upcode, fields, "tick"); ok {
					select {
					case out <- tick:
					case <-ctx.Done():
						return
					}
				}
			}
		}
	}()
	return out, nil
}
