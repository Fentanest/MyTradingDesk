package main

import (
	"strconv"
	"strings"
	"time"
)

// N13-R6 subscription keys and storage fields. Lifecycle and switch ownership
// live in auction_lifecycle.go; this map is never a public DTO.
const (
	auctionKOSPITr    = "YS3"
	auctionKOSDAQTr   = "YK3"
	auctionNXTTr      = "NYS"
	auctionUnifiedTr  = "UYS"
	auctionSchema     = "1"
	auctionBlockedWhy = "provider_activation_policy_unverified"
)

var auctionIndicationTRs = map[string]bool{
	auctionKOSPITr: true, auctionKOSDAQTr: true, auctionNXTTr: true, auctionUnifiedTr: true,
}

func auctionIndicationSubscriptionFor(symbol Symbol, mode string) (Sub, bool) {
	code := strings.TrimSpace(symbol.Shcode)
	if len(code) != 6 || strings.IndexFunc(code, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return Sub{}, false
	}
	switch mode {
	case "nxt":
		// The local NYS specification has no example proving the N prefix.
		return Sub{}, false
	case "unified":
		return Sub{TrCd: auctionUnifiedTr, TrKey: padRight("U"+code, 10)}, true
	default:
		if symbol.Market == "kospi" {
			return Sub{TrCd: auctionKOSPITr, TrKey: code}, true
		}
		if symbol.Market == "kosdaq" {
			return Sub{TrCd: auctionKOSDAQTr, TrKey: code}, true
		}
	}
	return Sub{}, false
}

func auctionIndicationRedisKey(venue, code string) string {
	return "md:auction-indication:" + venue + ":" + code
}

func auctionIndicationTopic(venue, code string) string {
	return "md:auctiontick:" + venue + ":" + code
}

func auctionVenue(tr string) string {
	switch tr {
	case auctionKOSPITr, auctionKOSDAQTr, kisKRXQuoteTR:
		return "krx"
	case auctionNXTTr, kisNXTQuoteTR:
		return "nxt"
	case auctionUnifiedTr, kisDomesticQuoteTR:
		return "unified"
	default:
		return "unknown"
	}
}

// isKISDomesticQuoteTR names the three KIS domestic quote streams whose frames
// also carry the expected-execution (HOUR_CLS_CODE) fields.
func isKISDomesticQuoteTR(tr string) bool {
	switch tr {
	case kisKRXQuoteTR, kisNXTQuoteTR, kisDomesticQuoteTR:
		return true
	}
	return false
}

// normalizeAuctionIndication owns only fields in the four official realtime
// payloads.  It never borrows cumulative volume from H1_/HA_/NH1/UH1.
func normalizeAuctionIndication(tr, code, sourceKey string, body map[string]any, generation string, order uint64, receivedAt time.Time) map[string]string {
	return map[string]string{
		"schema_version":        auctionSchema,
		"state":                 "available",
		"symbol":                code,
		"venue":                 auctionVenue(tr),
		"trading_date":          kstTradeDate(receivedAt),
		"source_tr":             tr,
		"source_key":            sourceKey,
		"hotime":                toStr(body["hotime"]),
		"hour_cls_code":         toStr(body["hour_cls_code"]),
		"expected_price":        toStr(body["yeprice"]),
		"expected_volume":       toStr(body["yevolume"]),
		"change_sign":           toStr(body["jnilysign"]),
		"change":                toStr(body["jnilchange"]),
		"change_rate":           toStr(body["jnilydrate"]),
		"expected_ask":          toStr(body["yofferho0"]),
		"expected_bid":          toStr(body["ybidho0"]),
		"expected_ask_qty":      toStr(body["yofferrem0"]),
		"expected_bid_qty":      toStr(body["ybidrem0"]),
		"exchange_name":         toStr(body["exchname"]),
		"connection_generation": generation,
		"receive_order":         strconv.FormatUint(order, 10),
		"recv_ts":               strconv.FormatInt(receivedAt.UnixMilli(), 10),
	}
}

func auctionIndicationBlocked(code, venue string) map[string]string {
	return map[string]string{
		"schema_version": auctionSchema,
		"state":          "unavailable",
		"reason":         auctionBlockedWhy,
		"symbol":         code,
		"venue":          venue,
	}
}
