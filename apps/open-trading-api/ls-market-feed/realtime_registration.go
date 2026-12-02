package main

// registrationAxis uses the provider's native TR. The overseas LS TRs
// cover several listings, so those streams also need the resolved listing.
func registrationAxis(tr, listing string) string {
	switch tr {
	case "S3_", "K3_", "H1_", "HA_", kisKRXTradeTR, kisKRXQuoteTR:
		return "krx"
	case nxtTradeTR, nxtQuoteTR, kisNXTTradeTR, kisNXTQuoteTR:
		return "nxt"
	case unifiedTradeTR, unifiedQuoteTR, kisDomesticTradeTR, kisDomesticQuoteTR:
		return "unified"
	case overseasTradeTR, overseasQuoteTR, kisOverseasTradeTR, kisOverseasQuoteTR:
		if isOverseasMarket(listing) {
			return listing
		}
	}
	return ""
}

func writerTR(tr string) bool {
	return tradeTRs[tr] || quoteTRs[tr]
}
