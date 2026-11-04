package handlers

// 3단계 LS 배선: 투자자 수급(t1702)·회원사(t1752)·시장 매매추이(t1665)·지수/업종
// 일봉(t1514)을 KIS TR 대신 core-engine의 LS 엔드포인트(/api/ls/*)에서 읽어와
// 기존 프론트 계약 shape(KIS 매핑 필드)로 변환한다.
//
// LS 요청은 provider-wide coordinator의 TR별 공식 제한과 lane을 통과한다. 이 소스를
// 타는 핸들러는 불필요한 반복을 피하려고 market_cache TTL 뒤에서 호출한다.
// B단계: 0440 금액 랭킹과 투자자 흐름 깊은 과거는 core-engine
// investor-flow-store(/api/ls/investor-ranking, /api/ls/investor-flow 스토어 병합)
// 로 배선됐다(스토어 스캔은 로컬이라 LS REST 유량과 무관). 사용자 2026-09-01
// 결정으로 LS 등가가 없는 **투자자 수급 표면**의 아래 세 축만 exact KIS
// allowlist에서 복원했다(구현은 kis_investor_surface.go):
//   - HHPTJ04160200 장중 추정치(외인/기관 4슬롯, 0442식 선택 종목 구성)
//   - FHKST644400C0 외국계 시간흐름(HTS 0433)
//   - FHPTJ04400000 0440 전 축 + 같은 TR의 ETC=2 기관 순위(0441 재구성)
// 그 밖의 LS 등가 없는 축은 KIS로 되살리지 않고 unsupported로 비운다:
//   - FHPUP02140000 업종 목록+시세(전 업종 일괄 — LS는 t1511 단건×1.1s라 불가)
//   - FHPUP02110200 업종 분봉(대표 지수 001/301/101은 t8409 LS-only로 전환됨)
// P4d에서 대표 지수 가격 시계열은 core-engine candle-store reader로 옮겼다. 이 파일의
// 공용 HTTP decoder는 store와 live LS 양쪽에 쓰되, LS wrapper만 `/api/ls/*`를 허용한다.

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

const lsSourceTimeout = 30 * time.Second

func fetchCorePayload(d *Deps, c *fiber.Ctx, path, boundary string) (map[string]any, error) {
	if d.RustEngine == "" {
		return nil, fmt.Errorf("core-engine (RustEngine) not configured")
	}
	requestURL := strings.TrimRight(d.RustEngine, "/") + path
	req, err := http.NewRequestWithContext(c.Context(), http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, err
	}
	client := httpClientFactory(lsSourceTimeout)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("%s upstream decode (HTTP %d): %v", boundary, resp.StatusCode, err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		message := asString(payload["message"])
		if message == "" {
			message = asString(payload["error"])
		}
		if message != "" {
			return nil, fmt.Errorf("%s upstream HTTP %d: %s", boundary, resp.StatusCode, message)
		}
		return nil, fmt.Errorf("%s upstream HTTP %d", boundary, resp.StatusCode)
	}
	return payload, nil
}

// fetchCoreLSPayload GETs a live core-engine /api/ls/* endpoint.
func fetchCoreLSPayload(d *Deps, c *fiber.Ctx, path string) (map[string]any, error) {
	return fetchCorePayload(d, c, path, "ls")
}

// lsExchangeForKISMarket maps the desk market selector (KIS J/NX/UN) to the LS
// exchgubun (K/N/U). 세션규칙 12: NX/UN 요청을 J(K)로 강제 downgrade하지 않는다.
func lsExchangeForKISMarket(market string) string {
	switch strings.ToUpper(strings.TrimSpace(market)) {
	case "NX", "NXT", "N":
		return "N"
	case "UN", "UNIFIED", "U":
		return "U"
	default:
		return "K"
	}
}

// lsInt64 rounds an LS float JSON number to int64 (LS numeric fields arrive as
// f64; qty/price magnitudes stay well inside the f64 integer-exact range).
func lsInt64(value any) int64 {
	return int64(math.Round(parseFloat64Loose(value)))
}

// lsRoundedOptional rounds an LS float to an integer; unknown stays nil.
func lsRoundedOptional(value any) any {
	if parsed, ok := parseFloat64Optional(value).(float64); ok {
		return int64(math.Round(parsed))
	}
	return nil
}

// lsInvestorFlowLabelKeys maps the KIS 투자자 라벨(프론트 계약, 순서 고정) to the
// LS InvestorBreakdown field names (t1702 tjj00xx / t1665 sv_xx·sa_xx 통일 스키마).
var lsInvestorFlowLabelKeys = []struct {
	label string
	key   string
}{
	{"개인", "individual"},
	{"외국인", "foreign_total"},
	{"기관계", "institution_total"},
	{"증권", "securities"},
	{"투자신탁", "invest_trust"},
	{"사모펀드", "private_fund"},
	{"은행", "bank"},
	{"보험", "insurance"},
	{"종금", "merchant_bank"},
	{"기금", "pension_fund"},
	{"기타법인", "other_corp"},
	{"기타단체", "state_org"},
}

// buildInvestorHistoryFromLS merges the t1702 금액(net, 백만원) and 수량(net, 주)
// responses into the KIS-shaped investor history rows (newest first). The KIS
// contract fields kept: date/close/change/changePct/volume/turnover +
// flows[{label, netQty, netBuy}]. buy/sell 절대치(buyQty 등)는 t1702 순매수
// 조회에 없어 생략한다(프론트 타입에서 optional이고 카드가 사용하지 않음).
func buildInvestorHistoryFromLS(valueRows, volumeRows []any) []fiber.Map {
	volumeByDate := make(map[string]map[string]any, len(volumeRows))
	for _, item := range volumeRows {
		row := asMap(item)
		if row == nil {
			continue
		}
		if date := asString(row["date"]); date != "" {
			volumeByDate[date] = row
		}
	}

	history := make([]fiber.Map, 0, len(valueRows))
	// LS rows are date-ascending; walk backwards to emit newest-first (KIS 계약).
	for index := len(valueRows) - 1; index >= 0; index -= 1 {
		row := asMap(valueRows[index])
		if row == nil {
			continue
		}
		date := asString(row["date"])
		if date == "" {
			continue
		}
		valueInvestors := asMap(row["investors"])
		var volumeInvestors map[string]any
		if volumeRow := volumeByDate[date]; volumeRow != nil {
			volumeInvestors = asMap(volumeRow["investors"])
		}

		flows := make([]fiber.Map, 0, len(lsInvestorFlowLabelKeys))
		for _, spec := range lsInvestorFlowLabelKeys {
			flow := fiber.Map{
				"label": spec.label,
				// t1702 금액 단위는 백만원(KIS ntby_tr_pbmn과 동일 규약) → 원 환산.
				"netBuy":             nil,
				"netQty":             nil,
				"unavailable_reason": "blank or missing KIS fields remain empty",
			}
			if value, ok := parseFloat64Optional(valueInvestors[spec.key]).(float64); ok {
				flow["netBuy"] = int64(math.Round(value * 1_000_000))
			}
			if volumeInvestors != nil {
				if value, ok := parseFloat64Optional(volumeInvestors[spec.key]).(float64); ok {
					flow["netQty"] = int64(math.Round(value))
				}
			}
			flows = append(flows, flow)
		}

		sign := asString(row["sign"])
		historyRow := fiber.Map{
			"date":      date,
			"close":     row["close"],
			"change":    signedIntBySignOptional(sign, lsRoundedOptional(row["change"])),
			"changePct": signedFloatBySignOptional(sign, row["diff_pct"]),
			"volume":    row["volume"],
			"turnover":  row["value"],
			"flows":     flows,
		}
		historyRow["unavailable_reason"] = "blank or missing KIS fields remain empty"
		history = append(history, historyRow)
	}
	return history
}

// fetchMemberSnapshotViewLS replaces KIS FHKST01010600 (당일 회원사 스냅샷) with
// the LS t1752 top-members snapshot (core-engine /api/ls/members). 비중은 응답의
// weight·foreign_*_ratio 를 그대로 쓴다.
func fetchMemberSnapshotViewLS(
	d *Deps,
	c *fiber.Ctx,
	code string,
	market string,
) (fiber.Map, error) {
	// Current member snapshot is intraday; the investor-history cutoff is unrelated.
	date := time.Now().In(kstZone).Format("20060102")
	payload, err := fetchCoreMembers(d, c, code, market, date)
	if err != nil {
		return nil, err
	}
	basisDate := date
	// 장 마감 뒤에는 한투 당일 스냅샷이 비므로 마지막 거래일 합산으로 대신한다.
	if len(asArray(payload["members"])) == 0 && date == time.Now().In(kstZone).Format("20060102") {
		// 검증된 이전 개장일이 없으면 날짜를 추정하지 않고 「자료 없음」으로 둔다.
		if prev := previousKRXTradingDayKST(d, time.Now()); prev != "" {
			if fallback, ferr := fetchCoreMembersCached(d, c, code, market, prev); ferr == nil && len(asArray(fallback["members"])) > 0 {
				payload, basisDate = fallback, prev
			}
		}
	}
	members := make([]map[string]any, 0)
	for _, item := range asArray(payload["members"]) {
		if row := asMap(item); row != nil {
			members = append(members, row)
		}
	}
	if len(members) == 0 {
		return fiber.Map{"basis_date": basisDate, "source": "kis", "unsupported": parseBoolLoose(payload["unsupported"]), "unavailable": true, "unavailable_reason": payload["unavailable_reason"], "buyers": []fiber.Map{}, "sellers": []fiber.Map{}}, nil
	}

	buildSide := func(qtyKey string) []fiber.Map {
		sorted := make([]fiber.Map, 0, len(members))
		for _, row := range members {
			sorted = append(sorted, fiber.Map(row))
		}
		sortFiberMaps(sorted, func(left, right fiber.Map) bool {
			return parseFloat64Loose(left[qtyKey]) > parseFloat64Loose(right[qtyKey])
		})
		parties := make([]fiber.Map, 0, 5)
		seen := map[string]bool{}
		for _, row := range sorted {
			qty := lsInt64(row[qtyKey])
			// 99999 는 외국계 합계 줄이라 개별 회원사 순위에서 뺀다.
			if code := asString(row["member_code"]); qty <= 0 || code == "99999" || seen[code] {
				continue
			} else {
				seen[code] = true
			}
			parties = append(parties, fiber.Map{
				"code":    asString(row["member_code"]),
				"name":    asString(row["member_name"]),
				"qty":     qty,
				"ratio":   row["weight_pct"],
				"foreign": row["is_foreign"],
			})
			if len(parties) >= 5 {
				break
			}
		}
		return parties
	}

	var foreignNet any
	buyTotal, buyOK := parseFloat64Optional(payload["foreign_buy_total"]).(float64)
	sellTotal, sellOK := parseFloat64Optional(payload["foreign_sell_total"]).(float64)
	if buyOK && sellOK {
		foreignNet = int64(math.Round(buyTotal)) - int64(math.Round(sellTotal))
	}
	return fiber.Map{
		"source": "kis", "tr": "FHKST01010600", "snapshot_scope": "current", "basis_date": basisDate, "unavailable_reason": payload["unavailable_reason"],
		"foreign_net_qty":       foreignNet,
		"foreign_total_buy_qty": payload["foreign_buy_total"], "foreign_total_sell_qty": payload["foreign_sell_total"],
		"foreign_buy_ratio": payload["foreign_buy_ratio"], "foreign_sell_ratio": payload["foreign_sell_ratio"],
		"buyers": buildSide("buy_volume"), "sellers": buildSide("sell_volume"),
	}, nil
}

func parseBoolLoose(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(strings.TrimSpace(typed), "true")
	default:
		return false
	}
}

func fetchCoreMembers(d *Deps, c *fiber.Ctx, code, market, date string) (map[string]any, error) {
	return fetchCoreLSPayload(d, c, "/api/ls/members/"+url.PathEscape(code)+
		"?from="+date+"&to="+date+"&exchange="+lsExchangeForKISMarket(market))
}

// 과거 거래일 합산은 회원사 수십 곳을 한투에 하나씩 묻느라 20초 넘게 걸린다.
// 확정된 과거 값이라 하루 동안 종목·날짜별로 재사용한다.
var (
	memberDayCacheMu sync.Mutex
	memberDayCache   = map[string]struct {
		at      time.Time
		payload map[string]any
	}{}
)

func fetchCoreMembersCached(d *Deps, c *fiber.Ctx, code, market, date string) (map[string]any, error) {
	key := code + "|" + market + "|" + date
	memberDayCacheMu.Lock()
	defer memberDayCacheMu.Unlock()
	if hit, ok := memberDayCache[key]; ok && time.Since(hit.at) < 24*time.Hour {
		return hit.payload, nil
	}
	payload, err := fetchCoreMembers(d, c, code, market, date)
	if err == nil && len(asArray(payload["members"])) > 0 {
		memberDayCache[key] = struct {
			at      time.Time
			payload map[string]any
		}{time.Now(), payload}
	}
	return payload, err
}
