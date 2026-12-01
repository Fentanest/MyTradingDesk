package marketdata

import (
	"errors"
	"strings"
)

// RealtimeCoordinate names one physical price/candle series. Selected US
// market sessions share that series; provider, TR and owner remain authority
// checks on each record, rather than parts of this display-series identity.
// Construct it from a resolved physical sink, never an unscoped demand row.
type RealtimeCoordinate struct {
	Market          string `json:"market"`
	ListingExchange string `json:"listing_exchange"`
	Symbol          string `json:"symbol"`
	FeedAxis        string `json:"feed_axis"`
}

var ErrInvalidRealtimeCoordinate = errors.New("incomplete or invalid realtime coordinate")

// Identity validates all four dimensions. Case/outer whitespace normalization
// does not supply a missing exchange or turn an absent axis into unified.
func (c RealtimeCoordinate) Identity() (string, error) {
	market := strings.ToLower(strings.TrimSpace(c.Market))
	listing := strings.ToLower(strings.TrimSpace(c.ListingExchange))
	symbol := strings.ToUpper(strings.TrimSpace(c.Symbol))
	axis := strings.ToLower(strings.TrimSpace(c.FeedAxis))
	if symbol == "" {
		return "", ErrInvalidRealtimeCoordinate
	}
	for _, r := range symbol {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return "", ErrInvalidRealtimeCoordinate
		}
	}
	switch market {
	case "kr":
		if (listing != "kospi" && listing != "kosdaq") || (axis != "krx" && axis != "nxt" && axis != "unified") {
			return "", ErrInvalidRealtimeCoordinate
		}
	case "us":
		if (listing != "us-nasdaq" && listing != "us-nyse" && listing != "us-amex") || axis != listing {
			return "", ErrInvalidRealtimeCoordinate
		}
	default:
		return "", ErrInvalidRealtimeCoordinate
	}
	return strings.Join([]string{market, listing, symbol, axis}, ":"), nil
}

func (c RealtimeCoordinate) dataKey(kind, suffix string) (string, error) {
	id, err := c.Identity()
	if err != nil {
		return "", err
	}
	return "md:" + kind + ":" + id + suffix, nil
}

func (c RealtimeCoordinate) LastKey() (string, error) {
	return c.dataKey("last", "")
}

func (c RealtimeCoordinate) OrderbookKey() (string, error) {
	return c.dataKey("orderbook", "")
}

func (c RealtimeCoordinate) CandleKey() (string, error) {
	return c.dataKey("candle", ":1m")
}

func (c RealtimeCoordinate) TickChannel() (string, error) {
	return c.dataKey("tick", "")
}

func (c RealtimeCoordinate) OrderbookTickChannel() (string, error) {
	return c.dataKey("obtick", "")
}
