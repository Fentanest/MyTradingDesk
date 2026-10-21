package handlers

import (
	"fmt"

	"github.com/gofiber/fiber/v2"
)

// The official order_resv_list example selects by country, not environment.
// Keep this request-specific value out of the shared generated TRSpec.
func overseasResvListTRID(c *fiber.Ctx, _ *Deps) (string, error) {
	if mode(c) != "prod" {
		return "", fmt.Errorf("overseas reservation inquiry is unavailable in paper mode")
	}
	natDV, _ := firstQueryValue(c, "nat_dv", "NAT_DV")
	if natDV == "" {
		exchange, _ := firstQueryValue(c, "OVRS_EXCG_CD", "ovrs_excg_cd")
		// Only exchange values documented by the official order_resv_list example.
		switch exchange {
		case "SEHK", "SHAA", "SZAA", "TKSE", "HASE", "VNSE":
			natDV = "asia"
		default:
			// NASD/NYSE/AMEX and unrecognized exchanges retain the legacy US TR.
			natDV = "us"
		}
	}
	switch natDV {
	case "us":
		return "TTTT3039R", nil
	case "asia":
		return "TTTS3014R", nil
	default:
		return "", fmt.Errorf("nat_dv must be us or asia")
	}
}
