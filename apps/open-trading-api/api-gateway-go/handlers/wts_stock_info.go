package handlers

// SPLIT-P3E: fixed read-only KIS tuples for the core's existing stock-info routes.
// The gateway owns KIS authentication; this private bridge accepts neither a URL
// nor an origin, method, account or order supplied by the caller.
import (
	"fmt"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

var wtsMemberMasterClient = &http.Client{Timeout: 10 * time.Second}

func RegisterWTSStockInfoInternal(app fiber.Router, d *Deps) {
	app.Get("/internal/wts-stock-info/:tr", func(c *fiber.Ctx) error {
		if kis.RetiredFinancialTR(c.Params("tr")) {
			return errJSON(c, fiber.StatusGone, "한국투자증권 재무분석 API 서비스 종료 (2026-11-11)")
		}
		var path, keys string
		switch c.Params("tr") {
		case "FHKST01010100":
			path = "/uapi/domestic-stock/v1/quotations/inquire-price"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD"
		case "CTPF1002R":
			path = "/uapi/domestic-stock/v1/quotations/search-stock-info"
			keys = "PRDT_TYPE_CD PDNO"
		case "FHPTJ04400000":
			path = "/uapi/domestic-stock/v1/quotations/foreign-institution-total"
			keys = "FID_COND_MRKT_DIV_CODE FID_COND_SCR_DIV_CODE FID_INPUT_ISCD FID_DIV_CLS_CODE FID_RANK_SORT_CLS_CODE FID_ETC_CLS_CODE"
		case "FHPTJ04040000":
			path = "/uapi/domestic-stock/v1/quotations/inquire-investor-daily-by-market"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD FID_INPUT_DATE_1 FID_INPUT_ISCD_1 FID_INPUT_DATE_2 FID_INPUT_ISCD_2"
		case "FHKUP03500100":
			path = "/uapi/domestic-stock/v1/quotations/inquire-daily-indexchartprice"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD FID_INPUT_DATE_1 FID_INPUT_DATE_2 FID_PERIOD_DIV_CODE"
		case "FHPUP02140000":
			path = "/uapi/domestic-stock/v1/quotations/inquire-index-category-price"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD FID_COND_SCR_DIV_CODE FID_MRKT_CLS_CODE FID_BLNG_CLS_CODE"
		case "FHPUP02100000":
			path = "/uapi/domestic-stock/v1/quotations/inquire-index-price"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD"
		case "FHKST01010600":
			path = "/uapi/domestic-stock/v1/quotations/inquire-member"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD"
		case "FHPST04830000":
			path = "/uapi/domestic-stock/v1/quotations/daily-short-sale"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD FID_INPUT_DATE_1 FID_INPUT_DATE_2"
		case "HHPST074500C0":
			path = "/uapi/domestic-stock/v1/quotations/daily-loan-trans"
			keys = "MRKT_DIV_CLS_CODE MKSC_SHRN_ISCD START_DATE END_DATE CTS"
		case "FHMIF10000000":
			path = "/uapi/domestic-futureoption/v1/quotations/inquire-price"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD"
		case "MEMCODE":
			// Official example stocks_info/member_code.py; no caller URL or credentials.
			raw, err := wtsMemberMasterBytes()
			if err != nil {
				log.Printf("KIS member master unavailable: %v", err)
				return errJSON(c, fiber.StatusBadGateway, "KIS member master unavailable")
			}
			return c.JSON(fiber.Map{"rt_cd": "0", "master_bytes": raw})
		case "FHPST04540000":
			path = "/uapi/domestic-stock/v1/quotations/inquire-member-daily"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD FID_INPUT_ISCD_2 FID_INPUT_DATE_1 FID_INPUT_DATE_2 FID_SCTN_CLS_CODE"
		case "FHMIF10010000":
			path = "/uapi/domestic-futureoption/v1/quotations/inquire-asking-price"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD"
		case "FHPIF05030200":
			path = "/uapi/domestic-futureoption/v1/quotations/display-board-futures"
			keys = "FID_COND_MRKT_DIV_CODE FID_COND_SCR_DIV_CODE FID_COND_MRKT_CLS_CODE"
		case "FHPTJ04160001":
			path = "/uapi/domestic-stock/v1/quotations/investor-trade-by-stock-daily"
			keys = "FID_COND_MRKT_DIV_CODE FID_INPUT_ISCD FID_INPUT_DATE_1 FID_ORG_ADJ_PRC FID_ETC_CLS_CODE"
		default:
			return errJSON(c, fiber.StatusBadRequest, "지원하지 않는 종목 정보 조회입니다. 조회 항목을 다시 선택해 주세요.")
		}
		if d == nil || d.KIS == nil {
			return errJSON(c, fiber.StatusServiceUnavailable, "한국투자증권에 연결할 수 없습니다. 계좌 연결 상태를 확인해 주세요.")
		}
		query := map[string]string{}
		for _, key := range strings.Fields(keys) {
			query[key] = c.Query(key)
		}
		waitInvestorFlowCallSlot()
		headers := map[string]string{}
		if cont := c.Get("tr_cont"); cont != "" {
			if c.Params("tr") != "FHPTJ04160001" || cont != "N" {
				return errJSON(c, fiber.StatusBadRequest, "unsupported continuation")
			}
			headers["tr_cont"] = cont
		}
		raw, responseHeaders, err := d.KIS.CallWithHeaders(marketDataKISContext(c.Context()), "default", "prod", http.MethodGet, path, c.Params("tr"), query, nil, headers)
		if err != nil {
			return errJSON(c, fiber.StatusBadGateway, err.Error())
		}
		c.Set("tr_cont", responseHeaders.Get("tr_cont"))
		c.Type("json")
		return c.Send(raw)
	})
}

// The member master changes rarely and the CDN lookup is sometimes flaky, so keep
// the last good copy for a day and fall back to it when a refresh fails.
var (
	wtsMemberMasterMu    sync.Mutex
	wtsMemberMasterRaw   []byte
	wtsMemberMasterStamp time.Time
)

func wtsMemberMasterBytes() ([]byte, error) {
	wtsMemberMasterMu.Lock()
	defer wtsMemberMasterMu.Unlock()
	if wtsMemberMasterRaw != nil && time.Since(wtsMemberMasterStamp) < 24*time.Hour {
		return wtsMemberMasterRaw, nil
	}
	raw, err := fetchWTSMemberMaster()
	if err != nil {
		if wtsMemberMasterRaw != nil {
			return wtsMemberMasterRaw, nil
		}
		return nil, err
	}
	wtsMemberMasterRaw, wtsMemberMasterStamp = raw, time.Now()
	return raw, nil
}

func fetchWTSMemberMaster() ([]byte, error) {
	response, err := wtsMemberMasterClient.Get("https://new.real.download.dws.co.kr/common/master/memcode.mst")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP status=%d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1024*1024+1))
	if err != nil || len(raw) > 1024*1024 {
		return nil, fmt.Errorf("read failed")
	}
	return raw, nil
}
