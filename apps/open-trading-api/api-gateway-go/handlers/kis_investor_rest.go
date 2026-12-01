package handlers

// SPLIT P3-h1: ten read-only KIS surfaces, verified against the 360-sheet
// 2026-10-04 workbook. No tr_cont pagination, synthetic fields or bulk history
// persistence. Dates are query conditions only. Raw broker values are preserved;
// undocumented quantity/amount units are not inferred. 0430 is separate from 0440.
import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

type kisRestColumn struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}
type kisRestBox struct {
	path, tr, output, note string
	columns                []kisRestColumn
}

var kisRestBoxes = map[string]kisRestBox{
	"foreign-estimate":    {"/uapi/domestic-stock/v1/quotations/frgnmem-trade-estimate", "FHKST644100C0", "output", "원문 값 · 원문 수량·단위 미확인 · 금액 단위: 공식 시트 미기재(환산 안 함) · 다음조회 불가 · 금액순/매수순 가집계 · 순매도 필드 명칭/부호는 원문 유지", []kisRestColumn{{"stck_shrn_iscd", "주식단축종목코드"}, {"hts_kor_isnm", "HTS한글종목명"}, {"glob_total_shnu_qty", "외국계총매수2수량"}, {"glob_total_seln_qty", "외국계총매도수량"}, {"glob_ntsl_qty", "외국계순매도수량"}}},
	"member-ticks":        {"/uapi/domestic-stock/v1/quotations/frgnmem-trade-trend", "FHPST04320000", "output2", "원문 값 · 원문 수량·단위 미확인 · 금액 단위: 공식 시트 미기재(환산 안 함) · 다음조회 불가 · 최근 100건 · REST 조회", []kisRestColumn{{"bsop_hour", "영업시간"}, {"mbcr_name", "회원사명"}, {"hts_kor_isnm", "HTS한글종목명"}, {"cntg_vol", "체결거래량"}, {"acml_ntby_qty", "누적순매수수량"}, {"glob_ntby_qty", "외국계순매수수량"}}},
	"member-daily":        {"/uapi/domestic-stock/v1/quotations/inquire-member-daily", "FHPST04540000", "output", "원문 값 · 원문 수량·단위 미확인 · 금액 단위: 공식 시트 미기재(환산 안 함) · 다음조회 불가", []kisRestColumn{{"stck_bsop_date", "주식영업일자"}, {"total_shnu_qty", "총매수2수량"}, {"total_seln_qty", "총매도수량"}, {"ntby_qty", "순매수수량"}}},
	"program-time":        {"/uapi/domestic-stock/v1/quotations/comp-program-trade-today", "FHPPG04600101", "output1", "원문 값 · 원문 수량·단위 미확인 · 금액 단위: 공식 시트 미기재(환산 안 함) · 다음조회 불가 · 최근 30분 · 장후 시각은 동일 장마감 값", []kisRestColumn{{"bsop_hour", "영업 시간"}, {"arbt_smtn_ntby_tr_pbmn", "차익 합계 순매수 거래 대금"}, {"nabt_smtn_ntby_tr_pbmn", "비차익 합계 순매수 거래 대금"}, {"whol_smtn_ntby_tr_pbmn", "전체 합계 순매수 거래 대금"}}},
	"program-daily":       {"/uapi/domestic-stock/v1/quotations/comp-program-trade-daily", "FHPPG04600001", "output", "원문 값 · 원문 수량·단위 미확인 · 금액 단위: 공식 시트 미기재(환산 안 함) · 다음조회 불가 · 날짜는 해당 일자까지 조건 · 8개월 이전 미제공", []kisRestColumn{{"stck_bsop_date", "주식 영업 일자"}, {"arbt_smtn_ntby_qty", "차익 합계 순매수 수량"}, {"nabt_smtn_ntby_qty", "비차익 합계 순매수 수량"}, {"arbt_smtn_ntby_tr_pbmn", "차익 합계 순매수 거래 대금"}, {"nabt_smtn_ntby_tr_pbmn", "비차익 합계 순매수 거래 대금"}}},
	"program-investors":   {"/uapi/domestic-stock/v1/quotations/investor-program-trade-today", "HHPPG046600C1", "output1", "원문 값 · 원문 수량·단위 미확인 · 금액 단위: 공식 시트 미기재(환산 안 함) · 다음조회 불가", []kisRestColumn{{"invr_cls_code", "투자자코드"}, {"invr_cls_name", "투자자 구분 명"}, {"all_shnu_qty", "전체매수수량"}, {"all_seln_qty", "전체매도수량"}, {"all_ntby_qty", "전체순매수수량"}, {"all_ntby_amt", "전체순매수대금"}, {"arbt_ntby_qty", "차익순매수수량"}, {"arbt_ntby_amt", "차익순매수대금"}, {"nabt_ntby_qty", "비차익순매수수량"}, {"nabt_ntby_amt", "비차익순매수대금"}}},
	"stock-program-ticks": {"/uapi/domestic-stock/v1/quotations/program-trade-by-stock", "FHPPG04650101", "output", "원문 값 · 원문 수량·단위 미확인 · 금액 단위: 공식 시트 미기재(환산 안 함) · 다음조회 불가", []kisRestColumn{{"bsop_hour", "영업 시간"}, {"stck_prpr", "주식 현재가"}, {"whol_smtn_shnu_vol", "전체 합계 매수2 거래량"}, {"whol_smtn_seln_vol", "전체 합계 매도 거래량"}, {"whol_smtn_ntby_qty", "전체 합계 순매수 수량"}, {"whol_smtn_ntby_tr_pbmn", "전체 합계 순매수 거래 대금"}}},
	"stock-program-daily": {"/uapi/domestic-stock/v1/quotations/program-trade-by-stock-daily", "FHPPG04650201", "output", "원문 값 · 원문 수량·단위 미확인 · 금액 단위: 공식 시트 미기재(환산 안 함) · 다음조회 불가", []kisRestColumn{{"stck_bsop_date", "주식 영업 일자"}, {"stck_clpr", "주식 종가"}, {"whol_smtn_shnu_vol", "전체 합계 매수2 거래량"}, {"whol_smtn_seln_vol", "전체 합계 매도 거래량"}, {"whol_smtn_ntby_qty", "전체 합계 순매수 수량"}, {"whol_smtn_ntby_tr_pbmn", "전체 합계 순매수 거래 대금"}}},
	"short-top":           {"/uapi/domestic-stock/v1/ranking/short-sale", "FHPST04820000", "output", "원문 값 · 원문 수량·단위 미확인 · 금액 단위: 공식 시트 미기재(환산 안 함) · 다음조회 불가", []kisRestColumn{{"mksc_shrn_iscd", "유가증권 단축 종목코드"}, {"hts_kor_isnm", "HTS 한글 종목명"}, {"ssts_cntg_qty", "공매도 체결 수량"}, {"ssts_vol_rlim", "공매도 거래량 비중"}, {"ssts_tr_pbmn", "공매도 거래 대금"}, {"ssts_tr_pbmn_rlim", "공매도 거래대금 비중"}}},
	"trade-partition":     {"/uapi/domestic-stock/v1/quotations/tradprt-byamt", "FHKST111900C0", "output", "원문 값 · 원문 수량·단위 미확인 · 금액 단위: 공식 시트 미기재(환산 안 함) · 다음조회 불가", []kisRestColumn{{"prpr_name", "가격명"}, {"smtn_avrg_prpr", "합계 평균가격"}, {"acml_vol", "합계 거래량"}, {"whol_ntby_qty_rate", "합계 순매수비율"}, {"ntby_cntg_csnu", "합계 순매수건수"}, {"seln_cnqn_smtn", "매도 거래량"}, {"whol_seln_vol_rate", "매도 거래량비율"}, {"shnu_cnqn_smtn", "매수 거래량"}, {"whol_shun_vol_rate", "매수 거래량비율"}}},
}

const kisRestCacheTTL = 60 * time.Second

// Uses the approved 60s REST cache and shared investor call budget. The mutex
// coalesces concurrent cold reads, including the dedicated 0466 recorder.
var kisRestMu sync.Mutex

func kisRestQuery(name, code, exchange, market, member, from, to string) (map[string]string, error) {
	if exchange != "J" && exchange != "NX" && exchange != "UN" {
		return nil, fmt.Errorf("거래소는 J/NX/UN만 지원합니다")
	}
	if market != "kospi" && market != "kosdaq" {
		return nil, fmt.Errorf("시장은 코스피·코스닥만 지원합니다")
	}
	sector, foreignSector, marketLetter, marketNumber := "0001", "1001", "K", "1"
	if market == "kosdaq" {
		sector, foreignSector, marketLetter, marketNumber = "1001", "2001", "Q", "4"
	}
	q := map[string]string{"FID_COND_MRKT_DIV_CODE": exchange}
	switch name {
	case "foreign-estimate":
		if exchange != "J" {
			return nil, fmt.Errorf("외국계 매매종목 가집계는 KRX(J)만 제공")
		}
		q["FID_COND_SCR_DIV_CODE"], q["FID_INPUT_ISCD"], q["FID_RANK_SORT_CLS_CODE"], q["FID_RANK_SORT_CLS_CODE_2"] = "16441", foreignSector, "0", "0"
	case "member-ticks":
		if exchange != "J" {
			return nil, fmt.Errorf("회원사 실시간 매매동향은 KRX(J)만 제공")
		}
		q["FID_COND_SCR_DIV_CODE"], q["FID_INPUT_ISCD"], q["FID_INPUT_ISCD_2"], q["FID_MRKT_CLS_CODE"], q["FID_VOL_CNT"] = "20432", code, "99999", "", ""
	case "member-daily":
		if len(member) != 5 {
			return nil, fmt.Errorf("공식 회원사 코드 5자리를 입력하세요 (회원사 자동 선택 안 함)")
		}
		for _, ch := range member {
			if ch < '0' || ch > '9' {
				return nil, fmt.Errorf("회원사 코드는 숫자 5자리입니다")
			}
		}
		if from == "" || to == "" || from > to {
			return nil, fmt.Errorf("0454 조회 시작일·종료일을 입력하세요")
		}
		q["FID_INPUT_ISCD"], q["FID_INPUT_ISCD_2"], q["FID_INPUT_DATE_1"], q["FID_INPUT_DATE_2"], q["FID_SCTN_CLS_CODE"] = code, member, from, to, ""
	case "program-time":
		q["FID_MRKT_CLS_CODE"], q["FID_SCTN_CLS_CODE"], q["FID_INPUT_ISCD"], q["FID_COND_MRKT_DIV_CODE1"], q["FID_INPUT_HOUR_1"] = marketLetter, "", "", "", ""
	case "program-daily":
		q["FID_MRKT_CLS_CODE"], q["FID_INPUT_DATE_1"], q["FID_INPUT_DATE_2"] = marketLetter, from, ""
	case "program-investors":
		return map[string]string{"EXCH_DIV_CLS_CODE": exchange, "MRKT_DIV_CLS_CODE": marketNumber}, nil
	case "stock-program-ticks":
		q["FID_INPUT_ISCD"] = code
	case "stock-program-daily":
		q["FID_INPUT_ISCD"], q["FID_INPUT_DATE_1"] = code, from
	case "short-top":
		if exchange != "J" {
			return nil, fmt.Errorf("공매도 상위는 KRX(J)만 제공")
		}
		q["FID_APLY_RANG_VOL"], q["FID_COND_SCR_DIV_CODE"], q["FID_INPUT_ISCD"], q["FID_PERIOD_DIV_CODE"], q["FID_INPUT_CNT_1"], q["FID_TRGT_EXLS_CLS_CODE"], q["FID_TRGT_CLS_CODE"], q["FID_APLY_RANG_PRC_1"], q["FID_APLY_RANG_PRC_2"] = "", "20482", sector, "D", "0", "", "", "", ""
	case "trade-partition":
		q["FID_COND_SCR_DIV_CODE"], q["FID_INPUT_ISCD"] = "11119", code
	default:
		return nil, fmt.Errorf("알 수 없는 수급 조회")
	}
	if name == "member-ticks" || name == "member-daily" || name == "stock-program-ticks" || name == "stock-program-daily" || name == "trade-partition" {
		if !domesticShortCode.MatchString(code) {
			return nil, fmt.Errorf("종목 코드 6자리가 필요합니다")
		}
	}
	for _, date := range []string{from, to} {
		if date != "" {
			if _, err := time.Parse("20060102", date); err != nil {
				return nil, fmt.Errorf("날짜는 YYYYMMDD입니다")
			}
		}
	}
	return q, nil
}

func marketKISRestBox(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		name := c.Params("surface")
		box, ok := kisRestBoxes[name]
		if !ok {
			return errJSON(c, fiber.StatusBadRequest, "unknown investor surface")
		}
		exchange, market := c.Query("exchange", "J"), c.Query("market", "kospi")
		query, err := kisRestQuery(name, c.Query("code"), exchange, market, c.Query("member"), c.Query("from"), c.Query("to"))
		if err != nil {
			return c.JSON(successEnvelope(box.tr, fiber.Map{"available": false, "unavailable_reason": err.Error(), "rows": []map[string]any{}, "columns": box.columns}))
		}
		// The cached payload retains the query values.
		for key, value := range query {
			query[key] = strings.Clone(value)
		}
		kisRestMu.Lock()
		defer kisRestMu.Unlock()
		payload := fetchKISRestBoxLocked(d, c.Context(), name, query, time.Now())
		if name == "program-investors" {
			payload = cloneMarketPayload(payload)
			samples, reason := loadKISProgramSeries(d, exchange, market, time.Now())
			payload["series"] = samples
			if reason != "" {
				payload["recording_reason"] = reason
			}
		}
		return c.JSON(successEnvelope(box.tr, payload))
	}
}

func fetchKISRestBoxLocked(d *Deps, ctx context.Context, name string, query map[string]string, at time.Time) fiber.Map {
	box := kisRestBoxes[name]
	encoded, _ := json.Marshal(query)
	key := marketCacheKey("kis-investor-rest", name, kisInvestorDate(at), string(encoded))
	if cached, ok := loadFreshMarketCache(key); ok {
		return cloneMarketPayload(cached.payload)
	}
	result := fiber.Map{"source": "kis", "tr": box.tr, "query": query, "columns": box.columns, "rows": []map[string]any{}, "available": false, "note": box.note, "pagination": "not_supported", "observed_at": at.In(kisInvestorKST()).Format(time.RFC3339)}
	var err error
	if d == nil || d.KIS == nil {
		err = fmt.Errorf("KIS client is unavailable")
	} else {
		waitInvestorFlowCallSlot()
		var raw []byte
		raw, err = d.KIS.Call(marketDataKISContext(ctx), "default", "prod", http.MethodGet, box.path, box.tr, query, nil)
		if err == nil {
			var body map[string]any
			err = json.Unmarshal(raw, &body)
			if err == nil {
				err = ensureKISInvestorResult(body)
			}
			if err == nil {
				rows := kisOutputRows(body, box.output)
				// 0460 sheet layout says output1; its official example and Python use
				// output. Accept only these two documented containers, preserving fields.
				if name == "program-time" && len(rows) == 0 {
					rows = kisOutputRows(body, "output")
				}
				result["rows"], result["available"], result["raw_output"] = rows, len(rows) > 0, body
				if len(rows) == 0 {
					result["unavailable_reason"] = "공식 응답에 조회 결과가 없습니다"
				}
				if name == "program-investors" && len(rows) > 0 && kisProgramRecordingWindow(query["EXCH_DIV_CLS_CODE"], at) {
					if recordErr := recordKISProgramSample(d, query, rows, at); recordErr != nil {
						result["recording_reason"] = recordErr.Error()
					}
				}
			}
		}
	}
	if err != nil {
		result["unavailable_reason"] = err.Error()
	}
	storeMarketCache(key, box.tr, result, kisRestCacheTTL, kisRestCacheTTL)
	return result
}
