package handlers

import "strings"

// 세션 라우팅 책임: KIS·키움·LS·토스 모두 공식 달력(wts-calendar.json) 스냅샷과
// 공용 계약 `order-session-routing-contract.json` (`evaluateDomesticRouting`, D515~D518)을
// 단일 진실 원천으로 사용한다. Redis `md:session`은 주문 라우팅에서 전면 제거되었다(D1).

// kiwoomRouting is the session-resolved order routing for 키움 — dmst_stex_tp
// (거래소: KRX/NXT/SOR) + trde_tp (매매구분) + 시간외 종가 여부. Codes from the
// official `kiwoom rest api.xlsx` kt10000 sheet (2026-06-30) and the shared
// `order-session-routing-contract.json` (D515~D518).
type kiwoomRouting struct {
	Block      bool
	Reason     string
	DmstStex   string // KRX | NXT | SOR
	TrdeTp     string // 0 보통 · 3 시장가 · 61 장전시간외 · 81 장후시간외 · GTP 40/46/47
	ZeroPrice  bool   // 시간외 종가(61/81) → ord_uv "0"
	GTPAllowed bool   // NXT 프리마켓에서만 true
	Label      string
}

// resolveKiwoomRouting consumes the authoritative calendar snapshot via
// d.OrderAuthority and evaluates the shared routing contract (D1, D515~D518).
// A missing OrderAuthority or unverified calendar fails closed.
func resolveKiwoomRouting(d *Deps, orderType, intent, requestedVenue string) kiwoomRouting {
	if d == nil || d.OrderAuthority == nil {
		return unavailableKiwoomRouting()
	}
	projection := d.OrderAuthority.Session("kr", d.OrderAuthority.now())
	return resolveKiwoomRoutingFromProjection(projection, orderType, intent, requestedVenue)
}

func resolveKiwoomRoutingFromProjection(p MarketSessionProjection, orderType, intent, requestedVenue string) kiwoomRouting {
	in := domesticRoutingInputFromProjection("kiwoom", p, orderType, intent, requestedVenue)
	out := evaluateDomesticRouting(in)
	if !out.Allowed {
		if out.BlockReasonCode == "calendar_unverified" || out.BlockReasonCode == "routing_contract_unavailable" {
			return unavailableKiwoomRouting()
		}
		return kiwoomRouting{
			Block:  true,
			Reason: domesticRoutingBlockMessage("kiwoom", out.BlockReasonCode, in),
			Label:  domesticRoutingBlockLabel(out.BlockReasonCode),
		}
	}
	return kiwoomRouting{
		DmstStex:   out.ResolvedVenue,
		TrdeTp:     out.OrderTypeCode,
		ZeroPrice:  out.ZeroPrice,
		GTPAllowed: out.GtpAllowed,
		Label:      domesticRoutingSessionLabel(out, in),
	}
}

func unavailableKiwoomRouting() kiwoomRouting {
	return kiwoomRouting{
		Block:  true,
		Reason: "실시간 세션 상태를 확인할 수 없어 키움 주문을 차단했습니다",
		Label:  "세션 확인 불가",
	}
}

func kiwoomGTPTradeType(intent string) (string, bool) {
	code, ok := map[string]string{
		"limit_gtp": "40", "best_limit_gtp": "46", "priority_limit_gtp": "47",
	}[strings.ToLower(strings.TrimSpace(intent))]
	return code, ok
}

// 0s 장시작시간 장운영구분. 런타임 0s 수신기는 아직 없으므로 이 표는 공식
// 코드를 보존하고, 추후 수신기가 붙을 때 같은 phase 이름으로 투영하는 경계다.
func kiwoomMarketOperationPhase(code string) (string, bool) {
	phase, ok := map[string]string{
		"g": "krx_aftermarket_open",
		"h": "krx_aftermarket_close",
	}[strings.ToLower(strings.TrimSpace(code))]
	return phase, ok
}
