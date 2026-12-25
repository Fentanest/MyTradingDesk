package marketdata

import "time"

// AuctionWindow is the shared auction-phase window DTO serialized by the
// gateway and ls-market-feed.
type AuctionWindow struct {
	Phase string    `json:"phase"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}
