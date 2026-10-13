// SPLIT-P3K3: display-only product history is a bounded KIS API query or
// the existing Toss bond-yield daily query (F1). Both share the 60s cache floor.
// The §6 stock/index cache has no product keys. Never read the candle store,
// persist history, page through a full history, or substitute another asset.
package handlers

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

const productHistoryWorkbook = "docs/broker-apis/attachments/kis/kis_api_collection-20261004.xlsx"

// These three tuples and five market axes are explicit workbook layout values.
func productHistorySelector(product, operation string) (path, tr, sheet, fixture string) {
	if isDomesticDerivativeProduct(product) {
		switch operation {
		case "chart_1d":
			return "/uapi/domestic-futureoption/v1/quotations/inquire-daily-fuopchartprice", "FHKIF03020100", "선물옵션기간별시세(일_주_월_년)", "domestic-derivative-daily.json"
		case "chart_intraday":
			return "/uapi/domestic-futureoption/v1/quotations/inquire-time-fuopchartprice", "FHKIF03020200", "선물옵션 분봉조회", "domestic-derivative-minute.json"
		}
	}
	if product == "bond_security" && operation == "chart_1d" {
		return "/uapi/domestic-bond/v1/quotations/inquire-daily-itemchartprice", "FHKBJ773701C0", "장내채권 기간별시세(일)", "bond-security-daily.json"
	}
	return "", "", "", ""
}

func productHistoryUnsupportedReason(broker, product string) string {
	if broker != "kis" {
		return "미지원: 공용 상품 차트는 한투 공식 TR 조회만 지원합니다"
	}
	switch product {
	case "overseas_future", "overseas_option":
		return "미지원: 해외 파생 차트 TR은 있으나 종목별 거래소·계산소수점·응답 시간대 근거가 현재 요청에 없습니다"
	case "bond_yield_indicator":
		return "미지원: 한투 금리 종합은 현재 지표이며 이 수익률 자산의 과거 차트 TR은 확인되지 않았습니다"
	case "bond_security":
		return "미지원: 장내채권 분봉 차트 TR은 공식 시트에서 확인되지 않았습니다"
	default:
		return "미지원: 해당 상품·주기의 한투 공식 차트 TR 근거가 없습니다"
	}
}

type historicalProductMarketReader struct {
	kis  kisProductMarketClient
	toss interface {
		MarketIndicatorCandles(context.Context, string, string, int, string) ([]byte, map[string]any, error)
	}
	mu sync.Mutex
}

func NewHistoricalProductMarketReader(d *Deps) HistoricalProductMarketReader {
	r := &historicalProductMarketReader{}
	if d != nil && d.KIS != nil {
		r.kis = d.KIS
	}
	if d != nil && d.Toss != nil {
		r.toss = d.Toss
	}
	return r
}

func (r *historicalProductMarketReader) Read(ctx context.Context, request ProductMarketDataRequest) (ProductMarketDataEnvelope, error) {
	path, tr, _, _ := productHistorySelector(request.Product, request.Operation)
	tossYield := request.Broker == "toss" && request.Product == "bond_yield_indicator" && request.Operation == "chart_1d"
	if tossYield {
		request.Symbol = strings.ToUpper(request.Symbol)
		if !validBondYieldSymbol(request.Symbol) {
			return ProductMarketDataEnvelope{}, fmt.Errorf("unsupported Toss bond-yield indicator symbol %q", request.Symbol)
		}
		path, tr = "/api/v1/market-indicators/"+request.Symbol+"/candles", "MARKET_INDICATOR_CHART"
	} else if request.Broker != "kis" || path == "" {
		return ProductMarketDataEnvelope{}, fmt.Errorf("%s", productHistoryUnsupportedReason(request.Broker, request.Product))
	}
	if r == nil || (tossYield && r.toss == nil) || (!tossYield && r.kis == nil) {
		return ProductMarketDataEnvelope{}, errHistoricalProductMarketUnavailable
	}
	if request.Profile != "prod" || request.Symbol == "" {
		return ProductMarketDataEnvelope{}, fmt.Errorf("product history requires prod and an exact symbol")
	}
	timeframe, err := historicalProductTimeframe(request.Operation, request.Timeframe)
	if err != nil {
		return ProductMarketDataEnvelope{}, err
	}
	now := time.Now().In(time.FixedZone("KST", 9*60*60))
	query, from, to, limit, err := productHistoryQuery(request, now)
	if err != nil {
		return ProductMarketDataEnvelope{}, err
	}
	values := url.Values{}
	for k, v := range query {
		values.Set(k, v)
	}
	key := marketCacheKey("product-history-"+request.Broker, request.UserID, request.Profile, request.Product, path, tr, values.Encode())
	// One production reader coalesces cold reads. Failures share the 60s floor;
	// expired values are never used as a hidden stale or store fallback.
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, cached := loadFreshMarketCache(key)
	if !cached {
		if !tossYield {
			waitInvestorFlowCallSlot()
		}
		if err := ctx.Err(); err != nil {
			return ProductMarketDataEnvelope{}, err
		}
		var raw []byte
		var callErr error
		if tossYield {
			raw, _, callErr = r.toss.MarketIndicatorCandles(ctx, request.Profile, request.Symbol, limit, query["before"])
		} else {
			raw, callErr = r.kis.Call(marketDataKISContext(ctx), request.UserID, request.Profile, http.MethodGet, path, tr, query, nil)
		}
		payload := fiber.Map{}
		var doc map[string]any
		if callErr == nil {
			doc, callErr = decodeProductMarketDocument(raw)
			if callErr == nil && !tossYield && mapString(doc, "rt_cd") != "0" {
				callErr = fmt.Errorf("KIS api error: %s %s", mapString(doc, "msg_cd"), mapString(doc, "msg1"))
			}
		}
		if callErr != nil {
			payload["error"] = callErr.Error()
		} else {
			payload["document"] = doc
		}
		storeMarketCache(key, tr, payload, kisRestCacheTTL, kisRestCacheTTL)
		entry.payload = payload
	}
	if message, _ := entry.payload["error"].(string); message != "" {
		return ProductMarketDataEnvelope{}, fmt.Errorf("%s", message)
	}
	var chart *NormalizedChartPayload
	if tossYield {
		chart, err = normalizeTossProductHistory(asMap(entry.payload["document"]))
	} else {
		chart, err = normalizeKISProductHistory(request, timeframe, asMap(entry.payload["document"]))
	}
	if err != nil {
		return ProductMarketDataEnvelope{}, err
	}
	points := make([]NormalizedChartPoint, 0, len(chart.Points))
	for _, point := range chart.Points {
		if (from == 0 || point.Timestamp >= from) && point.Timestamp <= to {
			points = append(points, point)
		}
	}
	if len(points) > limit {
		points = points[len(points)-limit:]
	}
	chart.Points = points
	if tossYield && len(points) == 0 {
		return ProductMarketDataEnvelope{}, fmt.Errorf("미확보: 토스 수익률 일봉이 요청 범위에 없습니다")
	}
	return ProductMarketDataEnvelope{
		SchemaVersion: productMarketDataSchemaVersion, Broker: request.Broker, Product: request.Product, Operation: request.Operation, Symbol: request.Symbol,
		Source:  ProductMarketDataSource{Provider: request.Broker, Selector: tr, Transport: "rest"},
		Payload: ProductMarketDataPayload{Chart: chart},
	}, nil
}

func historicalProductTimeframe(operation, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	switch operation {
	case "chart_1d":
		if requested == "" || strings.EqualFold(requested, "D") || strings.EqualFold(requested, "1d") {
			return "D", nil
		}
	case "chart_intraday":
		if requested == "" || strings.EqualFold(requested, "1m") {
			return "1m", nil
		}
	}
	return "", fmt.Errorf("미지원: %s timeframe %q (일봉 D, 분봉 1m만 지원)", operation, requested)
}

func productHistoryBound(value string, intraday, end bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t.In(time.FixedZone("KST", 9*60*60)), nil
	}
	for _, layout := range []string{"20060102", "2006-01-02"} {
		zone := time.UTC
		if intraday {
			zone = time.FixedZone("KST", 9*60*60)
		}
		if t, err := time.ParseInLocation(layout, value, zone); err == nil {
			if intraday && end {
				t = t.Add(24*time.Hour - time.Second)
			}
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("date must be YYYYMMDD, YYYY-MM-DD or RFC3339")
}

func productHistoryQuery(request ProductMarketDataRequest, now time.Time) (map[string]string, int64, int64, int, error) {
	intraday := request.Operation == "chart_intraday"
	end := now.Truncate(time.Minute)
	if !intraday {
		end = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	}
	var err error
	if request.To != "" {
		end, err = productHistoryBound(request.To, intraday, true)
		if err != nil {
			return nil, 0, 0, 0, err
		}
	}
	// Daily timestamps encode dates at UTC midnight, irrespective of offset.
	if !intraday {
		end = time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, time.UTC)
	}
	from := int64(0)
	start := end.AddDate(0, 0, -365)
	if request.From != "" {
		start, err = productHistoryBound(request.From, intraday, false)
		if err != nil {
			return nil, 0, 0, 0, err
		}
		if !intraday {
			start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
		}
		from = start.Unix()
		if start.After(end) {
			return nil, 0, 0, 0, fmt.Errorf("from must not be after to")
		}
	}
	limit := 100
	if intraday {
		limit = 102
	}
	if request.Product == "bond_security" {
		limit = 30
	}
	if request.Product == "bond_yield_indicator" {
		limit = 200
	}
	if request.Limit != "" {
		n, e := strconv.Atoi(request.Limit)
		if e != nil || n < 1 || n > 200000 {
			return nil, 0, 0, 0, fmt.Errorf("limit must be an integer in 1..200000")
		}
		if n < limit {
			limit = n
		}
	}
	if request.Product == "bond_yield_indicator" {
		// before is inclusive. Include the provider's timestamp anywhere on the
		// requested KST date; returned dates still encode UTC midnight.
		before := time.Date(end.Year(), end.Month(), end.Day(), 23, 59, 59, 0, time.FixedZone("KST", 9*60*60)).Format(time.RFC3339)
		return map[string]string{"count": strconv.Itoa(limit), "before": before}, from, end.Unix(), limit, nil
	}
	q := map[string]string{"FID_INPUT_ISCD": request.Symbol}
	if request.Product == "bond_security" {
		if !validBondSecuritySymbol(request.Symbol) {
			return nil, 0, 0, 0, fmt.Errorf("invalid KRX bond security symbol")
		}
		q["FID_COND_MRKT_DIV_CODE"] = "B"
	} else {
		q["FID_COND_MRKT_DIV_CODE"] = map[string]string{"domestic_index_future": "F", "domestic_index_option": "O", "domestic_stock_future": "JF", "domestic_stock_option": "JO", "domestic_commodity_future": "CF"}[request.Product]
		if intraday {
			q["FID_HOUR_CLS_CODE"], q["FID_PW_DATA_INCU_YN"], q["FID_FAKE_TICK_INCU_YN"] = "60", "Y", "N"
			q["FID_INPUT_DATE_1"], q["FID_INPUT_HOUR_1"] = end.Format("20060102"), end.Format("150405")
		} else {
			q["FID_PERIOD_DIV_CODE"] = "D"
			q["FID_INPUT_DATE_1"], q["FID_INPUT_DATE_2"] = start.Format("20060102"), end.Format("20060102")
		}
	}
	return q, from, end.Unix(), limit, nil
}

func normalizeKISProductHistory(request ProductMarketDataRequest, timeframe string, doc map[string]any) (*NormalizedChartPayload, error) {
	output, prefix := "output2", "futs_"
	if request.Product == "bond_security" {
		output, prefix = "output", "bond_"
	}
	rawRows, ok := doc[output].([]any)
	if !ok {
		return nil, fmt.Errorf("KIS chart response missing %s array", output)
	}
	chart := &NormalizedChartPayload{Timeframe: timeframe, Timezone: "Asia/Seoul", SeriesKind: "ohlcv", Points: make([]NormalizedChartPoint, 0, len(rawRows))}
	for i, item := range rawRows {
		row := asMap(item)
		if request.Product == "bond_security" && isKISBondNoTradeSnapshot(row) {
			continue
		}
		stamp, err := time.Parse("20060102", mapString(row, "stck_bsop_date"))
		volume := "acml_vol"
		if timeframe == "1m" {
			volume = "cntg_vol"
			stamp, err = time.ParseInLocation("20060102150405", mapString(row, "stck_bsop_date")+mapString(row, "stck_cntg_hour"), time.FixedZone("KST", 9*60*60))
		}
		if err != nil {
			return nil, fmt.Errorf("invalid KIS chart timestamp at row %d", i)
		}
		chart.Points = append(chart.Points, NormalizedChartPoint{Timestamp: stamp.Unix(), Open: marketDecimal(row[prefix+"oprc"]), High: marketDecimal(row[prefix+"hgpr"]), Low: marketDecimal(row[prefix+"lwpr"]), Close: marketDecimal(row[prefix+"prpr"]), Volume: marketDecimal(row[volume]), Finality: "unknown"})
	}
	sort.Slice(chart.Points, func(i, j int) bool { return chart.Points[i].Timestamp < chart.Points[j].Timestamp })
	return chart, nil
}

// Match the pre-split KisBondNoTradeSnapshot classification, including strict
// numeric presence. A last price alone must never manufacture an OHLCV candle.
func isKISBondNoTradeSnapshot(row map[string]any) bool {
	for _, field := range []string{"bond_oprc", "bond_hgpr", "bond_lwpr", "acml_vol"} {
		value, err := strconv.ParseFloat(marketDecimal(row[field]), 64)
		if err != nil || !(value <= 0) {
			return false
		}
	}
	close, err := strconv.ParseFloat(marketDecimal(row["bond_prpr"]), 64)
	return err == nil && close > 0
}

func normalizeTossProductHistory(doc map[string]any) (*NormalizedChartPayload, error) {
	rows, ok := asMap(doc["result"])["candles"].([]any)
	if !ok {
		return nil, fmt.Errorf("미확보: 토스 응답에 수익률 일봉 배열이 없습니다")
	}
	chart := &NormalizedChartPayload{Timeframe: "D", Timezone: "UTC", SeriesKind: "indicator", Points: make([]NormalizedChartPoint, 0, len(rows))}
	for i, item := range rows {
		row := asMap(item)
		// Preserve the old ingestion parser's non-market zero-padding exclusion.
		padding := true
		for _, field := range []string{"openPrice", "highPrice", "lowPrice", "closePrice"} {
			value, err := strconv.ParseFloat(marketDecimal(row[field]), 64)
			padding = padding && err == nil && !math.IsInf(value, 0) && value <= 0
		}
		if padding {
			continue
		}
		stamp, err := time.Parse(time.RFC3339, mapString(row, "timestamp"))
		if err != nil {
			return nil, fmt.Errorf("invalid Toss chart timestamp at row %d", i)
		}
		// Match candle_store::normalize_daily_ts: the KST calendar date at UTC midnight.
		date := stamp.In(time.FixedZone("KST", 9*60*60))
		stamp = time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
		close := marketDecimal(row["closePrice"])
		if close == "" {
			return nil, fmt.Errorf("미확보: 토스 수익률 일봉 종가가 없습니다 (row %d)", i)
		}
		chart.Points = append(chart.Points, NormalizedChartPoint{Timestamp: stamp.Unix(), Open: marketDecimal(row["openPrice"]), High: marketDecimal(row["highPrice"]), Low: marketDecimal(row["lowPrice"]), Close: close, Value: close, Volume: marketDecimal(row["volume"]), Finality: "unknown"})
	}
	sort.Slice(chart.Points, func(i, j int) bool { return chart.Points[i].Timestamp < chart.Points[j].Timestamp })
	return chart, nil
}

var _ HistoricalProductMarketReader = (*historicalProductMarketReader)(nil)
