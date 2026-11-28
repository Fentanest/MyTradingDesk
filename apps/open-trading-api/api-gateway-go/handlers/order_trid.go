package handlers

import (
	"encoding/json"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"strings"
)

func prepareOrderProxyPayload(
	body []byte,
	apiURL string,
	tradeMode string,
	defaultTRID TRID,
) (map[string]any, string, string, error) {
	if len(body) > 0 {
		if err := orderguard.StrictJSON(body); err != nil {
			return nil, "", "", orderguard.Invalid()
		}
	}
	payload := map[string]any{}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, "", "", fmt.Errorf("invalid json body")
		}
	}
	for key := range payload {
		if strings.EqualFold(key, orderInputRPCField) {
			return nil, "", "", orderguard.Invalid()
		}
	}
	// Flatten once before dynamic TR selection; reject every outer/inner alias
	// collision so downstream Rust cannot send a different selector or quantity.
	if nested, exists := payload["request"]; exists {
		inner, ok := nested.(map[string]any)
		if !ok {
			return nil, "", "", orderguard.Invalid()
		}
		for key := range inner {
			if strings.EqualFold(key, orderInputRPCField) {
				return nil, "", "", orderguard.Invalid()
			}
		}
		for key, value := range inner {
			for outer := range payload {
				if strings.EqualFold(outer, key) {
					return nil, "", "", orderguard.Invalid()
				}
			}
			payload[key] = value
		}
		delete(payload, "request")
	}

	realTRID := defaultTRID.Real
	paperTRID := defaultTRID.Paper

	if resolvedReal, resolvedPaper, err := resolveDynamicOrderTRIDs(apiURL, tradeMode, payload); err != nil {
		return nil, "", "", err
	} else if resolvedReal != "" || resolvedPaper != "" {
		if resolvedReal != "" {
			realTRID = resolvedReal
		}
		if resolvedPaper != "" {
			paperTRID = resolvedPaper
		}
	}

	for _, key := range []string{"env_dv", "ord_dv", "order_dv", "ord_type", "nat_dv", "day_dv"} {
		delete(payload, key)
	}

	return payload, realTRID, paperTRID, nil
}

func resolveDynamicOrderTRIDs(
	apiURL string,
	tradeMode string,
	payload map[string]any,
) (string, string, error) {
	switch apiURL {
	case "/uapi/domestic-stock/v1/trading/order-cash":
		switch strings.ToLower(stringValue(payload, "ord_dv", "order_dv")) {
		case "sell":
			return "TTTC0011U", "VTTC0011U", nil
		case "buy":
			return "TTTC0012U", "VTTC0012U", nil
		default:
			return "", "", fmt.Errorf("ord_dv must be buy or sell")
		}

	case "/uapi/domestic-stock/v1/trading/order-credit":
		switch strings.ToLower(stringValue(payload, "ord_dv", "order_dv")) {
		case "buy":
			return "TTTC0052U", "VTTC0052U", nil
		case "sell":
			return "TTTC0051U", "VTTC0051U", nil
		default:
			return "", "", fmt.Errorf("ord_dv must be buy or sell")
		}

	case "/uapi/domestic-stock/v1/trading/order-resv-rvsecncl":
		switch strings.ToLower(stringValue(payload, "ord_type")) {
		case "cancel":
			return "CTSC0009U", "VTSC0009U", nil
		case "modify":
			return "CTSC0013U", "VTSC0013U", nil
		default:
			return "", "", fmt.Errorf("ord_type must be cancel or modify")
		}

	case "/uapi/overseas-stock/v1/trading/daytime-order":
		real, paper := kisUSOrderTRIDs(apiURL, strings.ToLower(stringValue(payload, "order_dv", "ord_dv")))
		if real == "" {
			return "", "", fmt.Errorf("order_dv must be buy or sell")
		}
		return real, paper, nil

	case "/uapi/overseas-stock/v1/trading/order":
		orderSide := strings.ToLower(stringValue(payload, "ord_dv", "order_dv"))
		exchange := strings.ToUpper(stringValue(payload, "OVRS_EXCG_CD", "ovrs_excg_cd"))
		real, paper := overseasStockOrderTRIDs(orderSide, exchange)
		if real == "" {
			return "", "", fmt.Errorf("unsupported ord_dv/exchange combination")
		}
		return real, paper, nil

	case "/uapi/overseas-stock/v1/trading/order-resv":
		switch strings.ToLower(stringValue(payload, "ord_dv", "order_dv")) {
		case "usbuy":
			return "TTTT3014U", "VTTT3014U", nil
		case "ussell":
			return "TTTT3016U", "VTTT3016U", nil
		case "asia":
			return "TTTS3013U", "VTTS3013U", nil
		default:
			return "", "", fmt.Errorf("ord_dv must be usBuy, usSell or asia")
		}

	case "/uapi/overseas-stock/v1/trading/order-resv-ccnl":
		switch strings.ToLower(stringValue(payload, "nat_dv")) {
		case "us":
			return "TTTT3017U", "VTTT3017U", nil
		default:
			return "", "", fmt.Errorf("nat_dv must be us")
		}

	case "/uapi/overseas-futureoption/v1/trading/order-rvsecncl":
		switch stringValue(payload, "ord_dv") {
		case "0":
			return "OTFM3002U", "OTFM3002U", nil
		case "1":
			return "OTFM3003U", "OTFM3003U", nil
		default:
			return "", "", fmt.Errorf("ord_dv must be 0 or 1")
		}

	case "/uapi/domestic-futureoption/v1/trading/order":
		switch strings.ToLower(stringValue(payload, "ord_dv", "day_dv")) {
		case "day":
			return "TTTO1101U", "VTTO1101U", nil
		case "night":
			if tradeMode != "prod" {
				return "", "", fmt.Errorf("night domestic futureoption orders are not supported in vps mode")
			}
			return "STTN1101U", "", nil
		default:
			return "", "", fmt.Errorf("ord_dv must be day or night")
		}

	case "/uapi/domestic-futureoption/v1/trading/order-rvsecncl":
		switch strings.ToLower(stringValue(payload, "day_dv", "ord_dv")) {
		case "day":
			return "TTTO1103U", "VTTO1103U", nil
		case "night":
			if tradeMode != "prod" {
				return "", "", fmt.Errorf("night domestic futureoption cancel/modify is not supported in vps mode")
			}
			return "TTTN1103U", "", nil
		default:
			return "", "", fmt.Errorf("day_dv must be day or night")
		}
	}

	return "", "", nil
}

func overseasStockOrderTRIDs(orderSide string, exchange string) (string, string) {
	switch orderSide {
	case "buy":
		switch exchange {
		case "NASD", "NYSE", "AMEX":
			return kisUSOrderTRIDs("/uapi/overseas-stock/v1/trading/order", orderSide)
		case "SEHK":
			return "TTTS1002U", "VTTS1002U"
		case "SHAA":
			return "TTTS0202U", "VTTS0202U"
		case "SZAA":
			return "TTTS0305U", "VTTS0305U"
		case "TKSE":
			return "TTTS0308U", "VTTS0308U"
		case "HASE", "VNSE":
			return "TTTS0311U", "VTTS0311U"
		}
	case "sell":
		switch exchange {
		case "NASD", "NYSE", "AMEX":
			return kisUSOrderTRIDs("/uapi/overseas-stock/v1/trading/order", orderSide)
		case "SEHK":
			return "TTTS1001U", "VTTS1001U"
		case "SHAA":
			return "TTTS1005U", "VTTS1005U"
		case "SZAA":
			return "TTTS0304U", "VTTS0304U"
		case "TKSE":
			return "TTTS0307U", "VTTS0307U"
		case "HASE", "VNSE":
			return "TTTS0310U", "VTTS0310U"
		}
	}
	return "", ""
}

func stringValue(payload map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := payload[key]
		if !ok {
			continue
		}
		if asString, ok := value.(string); ok {
			return strings.TrimSpace(asString)
		}
	}
	return ""
}
