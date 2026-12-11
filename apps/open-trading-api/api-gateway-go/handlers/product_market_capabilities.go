// SPLIT-P3K3/F1: product charts use bounded KIS or existing Toss yield display queries, with no seed/store gate.
package handlers

import "fmt"

type capabilityMeasurement struct {
	adapter  string
	selector string
	source   string
	basis    string
	fixture  string
}

var productMarketCapabilityMeasurements = map[string]capabilityMeasurement{
	"kis|etf|snapshot":               {"kis", "FHPST02400000", "apps/open-trading-api/examples_user/etfetn/etfetn_functions.py", "ETF/ETN 현재가 공식 함수", "fixtures/product-market-data/kis/etf-snapshot.json"},
	"kis|etf|instrument_detail":      {"kis", "CTPF1002R", "apps/open-trading-api/examples_user/domestic_stock/domestic_stock_functions.py", "상품유형 300의 ETF/ETN/ELW 종목정보", "fixtures/product-market-data/kis/instrument-detail.json"},
	"kis|etf|nav":                    {"kis", "FHPST02440000", "apps/open-trading-api/examples_user/etfetn/etfetn_functions.py", "ETF/ETN NAV 비교 추이", "fixtures/product-market-data/kis/etf-nav.json"},
	"kis|etf|components":             {"kis", "FHKST121600C0", "apps/open-trading-api/examples_user/etfetn/etfetn_functions.py", "ETF/ETN 구성종목", "fixtures/product-market-data/kis/etf-components.json"},
	"kis|etn|snapshot":               {"kis", "FHPST02400000", "apps/open-trading-api/examples_user/etfetn/etfetn_functions.py", "ETN은 Q 접두 종목코드로 조회", "fixtures/product-market-data/kis/etn-snapshot.json"},
	"kis|etn|instrument_detail":      {"kis", "CTPF1002R", "apps/open-trading-api/examples_user/domestic_stock/domestic_stock_functions.py", "상품유형 300의 ETF/ETN/ELW 종목정보", "fixtures/product-market-data/kis/instrument-detail.json"},
	"kis|etn|nav":                    {"kis", "FHPST02440000", "apps/open-trading-api/examples_user/etfetn/etfetn_functions.py", "ETF/ETN NAV 비교 추이", "fixtures/product-market-data/kis/etn-nav.json"},
	"kis|etn|components":             {"kis", "FHKST121600C0", "apps/open-trading-api/examples_user/etfetn/etfetn_functions.py", "ETF/ETN 구성종목", "fixtures/product-market-data/kis/etn-components.json"},
	"kis|elw|instrument_detail":      {"kis", "CTPF1002R", "apps/open-trading-api/examples_user/domestic_stock/domestic_stock_functions.py", "상품유형 300의 ETF/ETN/ELW 종목정보", "fixtures/product-market-data/kis/instrument-detail.json"},
	"kis|elw|snapshot":               {"kis", "FHKEW15010000", "apps/open-trading-api/examples_llm/domestic_stock/inquire_elw_price/inquire_elw_price.py", "ELW 현재가 시세 공식 selector", "fixtures/product-market-data/kis/elw-snapshot.json"},
	"kis|elw|lp_metrics":             {"kis", "FHPEW03760000", "apps/open-trading-api/examples_llm/elw/lp_trade_trend/lp_trade_trend.py", "ELW LP매매추이의 전환비율·패리티·레버리지·LP보유비율", "fixtures/product-market-data/kis/elw-lp-metrics.json"},
	"kis|elw|derivative_metrics":     {"kis", "FHPEW02830200", "apps/open-trading-api/examples_llm/elw/sensitivity_trend_daily/sensitivity_trend_daily.py", "ELW 민감도 추이(일별)의 델타·감마·세타·베가·로", "fixtures/product-market-data/kis/elw-sensitivity-daily.json"},
	"ls|etf|snapshot":                {"ls", "t1901", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "ETF 현재가/상세/NAV", "fixtures/product-market-data/ls/t1901.json"},
	"ls|etf|instrument_detail":       {"ls", "t1901", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "ETF 현재가/상세/NAV", "fixtures/product-market-data/ls/t1901.json"},
	"ls|etf|nav":                     {"ls", "t1901", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "ETF 현재가/상세/NAV", "fixtures/product-market-data/ls/t1901.json"},
	"ls|etf|components":              {"ls", "t1904", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "ETF 구성종목", "fixtures/product-market-data/ls/t1904.json"},
	"ls|elw|snapshot":                {"ls", "t1950", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "ELW 현재가/상세/민감도", "fixtures/product-market-data/ls/t1950.json"},
	"ls|elw|instrument_detail":       {"ls", "t1950", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "ELW 현재가/상세/민감도", "fixtures/product-market-data/ls/t1950.json"},
	"ls|elw|derivative_metrics":      {"ls", "t1950", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "ELW 현재가/상세/민감도", "fixtures/product-market-data/ls/t1950.json"},
	"ls|elw|orderbook":               {"ls", "t1971", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "ELW 10단계 호가", "fixtures/product-market-data/ls/t1971.json"},
	"kiwoom|etf|snapshot":            {"kiwoom", "ka40007", "docs/broker-apis/kiwoom-rest-api.xlsx", "ETF 시간대별 체결", "fixtures/product-market-data/kiwoom/ka40007.json"},
	"kiwoom|etf|instrument_detail":   {"kiwoom", "ka40002", "docs/broker-apis/kiwoom-rest-api.xlsx", "ETF 종목정보", "fixtures/product-market-data/kiwoom/ka40002.json"},
	"kiwoom|etf|nav":                 {"kiwoom", "ka40009", "docs/broker-apis/kiwoom-rest-api.xlsx", "ETF 시간대별 NAV", "fixtures/product-market-data/kiwoom/ka40009.json"},
	"kiwoom|elw|snapshot":            {"kiwoom", "ka30012", "docs/broker-apis/kiwoom-rest-api.xlsx", "ELW 종목상세", "fixtures/product-market-data/kiwoom/ka30012.json"},
	"kiwoom|elw|instrument_detail":   {"kiwoom", "ka30012", "docs/broker-apis/kiwoom-rest-api.xlsx", "ELW 종목상세", "fixtures/product-market-data/kiwoom/ka30012.json"},
	"kiwoom|elw|derivative_metrics":  {"kiwoom", "ka30012", "docs/broker-apis/kiwoom-rest-api.xlsx", "ELW 종목상세", "fixtures/product-market-data/kiwoom/ka30012.json"},
	"toss|etf|instrument_detail":     {"toss", "GET /api/v1/stocks securityType=ETF|FOREIGN_ETF", "docs/broker-apis/toss_openapi.json", "securityType별 부분 지원", "fixtures/product-market-data/toss/stocks.json"},
	"toss|etn|instrument_detail":     {"toss", "GET /api/v1/stocks securityType=ETN", "docs/broker-apis/toss_openapi.json", "securityType별 부분 지원", "fixtures/product-market-data/toss/stocks.json"},
	"toss|warrant|instrument_detail": {"toss", "GET /api/v1/stocks securityType=STOCK_WARRANTS", "docs/broker-apis/toss_openapi.json", "warrant는 ELW와 별도 상품", "fixtures/product-market-data/toss/stocks.json"},
}

var g2CapabilityMeasurements = map[string]capabilityMeasurement{
	"kis|domestic_index_future|snapshot":           {"kis", "FHMIF10000000", "apps/open-trading-api/examples_user/domestic_futureoption/domestic_futureoption_functions.py", "공식 F(지수선물) 현재가 예제", "fixtures/product-market-data/kis/domestic-derivative-quote.json"},
	"kis|domestic_index_future|orderbook":          {"kis", "FHMIF10010000", "apps/open-trading-api/examples_user/domestic_futureoption/domestic_futureoption_functions.py", "공식 F(지수선물) 5단계 호가 예제", "fixtures/product-market-data/kis/domestic-derivative-orderbook.json"},
	"kis|domestic_index_future|instrument_detail":  {"kis", "FHMIF10000000", "apps/open-trading-api/examples_llm/domestic_futureoption/inquire_price/chk_inquire_price.py", "현재가 응답의 종목명·최종거래일", "fixtures/product-market-data/kis/domestic-derivative-quote.json"},
	"kis|domestic_index_future|derivative_metrics": {"kis", "FHMIF10000000", "apps/open-trading-api/examples_llm/domestic_futureoption/inquire_price/chk_inquire_price.py", "미결제약정·결제/베이시스·파생 민감도 필드", "fixtures/product-market-data/kis/domestic-derivative-quote.json"},
	"kis|domestic_index_option|snapshot":           {"kis", "FHMIF10000000", "apps/open-trading-api/examples_user/domestic_futureoption/domestic_futureoption_functions.py", "공식 O(지수옵션) 현재가 예제", "fixtures/product-market-data/kis/domestic-derivative-quote.json"},
	"kis|domestic_index_option|orderbook":          {"kis", "FHMIF10010000", "apps/open-trading-api/examples_user/domestic_futureoption/domestic_futureoption_functions.py", "선물옵션 5단계 호가와 O 상품축", "fixtures/product-market-data/kis/domestic-derivative-orderbook.json"},
	"kis|domestic_index_option|instrument_detail":  {"kis", "FHMIF10000000", "apps/open-trading-api/examples_llm/domestic_futureoption/inquire_price/chk_inquire_price.py", "현재가 응답의 종목명·행사가·최종거래일", "fixtures/product-market-data/kis/domestic-derivative-quote.json"},
	"kis|domestic_index_option|derivative_metrics": {"kis", "FHMIF10000000", "apps/open-trading-api/examples_llm/domestic_futureoption/inquire_price/chk_inquire_price.py", "행사가·내재변동성·Greeks", "fixtures/product-market-data/kis/domestic-derivative-quote.json"},
	"kis|domestic_stock_future|snapshot":           {"kis", "FHMIF10010000", "apps/open-trading-api/examples_user/domestic_futureoption/domestic_futureoption_functions.py", "공식 JF(주식선물) 시세호가 예제의 현재가 블록", "fixtures/product-market-data/kis/domestic-derivative-orderbook.json"},
	"kis|domestic_stock_future|orderbook":          {"kis", "FHMIF10010000", "apps/open-trading-api/examples_user/domestic_futureoption/domestic_futureoption_functions.py", "공식 JF(주식선물) 시세호가 예제", "fixtures/product-market-data/kis/domestic-derivative-orderbook.json"},

	"ls|domestic_index_future|snapshot":           {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "선물/옵션 현재가 공식 응답", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_index_future|orderbook":          {"ls", "t2112", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "선물/옵션 5단계 호가 공식 응답", "fixtures/product-market-data/ls/t2112.json"},
	"ls|domestic_index_future|instrument_detail":  {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "종목명·최종거래일·기초지수 필드", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_index_future|derivative_metrics": {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "미결제약정·결제/베이시스·Greeks 필드", "fixtures/product-market-data/ls/t2111.json"},

	"ls|domestic_index_option|snapshot":           {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "선물/옵션 현재가 공식 응답", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_index_option|orderbook":          {"ls", "t2112", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "선물/옵션 5단계 호가 공식 응답", "fixtures/product-market-data/ls/t2112.json"},
	"ls|domestic_index_option|instrument_detail":  {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "종목명·행사가·최종거래일 필드", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_index_option|derivative_metrics": {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "행사가·내재변동성·Greeks", "fixtures/product-market-data/ls/t2111.json"},

	"ls|domestic_stock_future|snapshot":           {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "선물/옵션 현재가 공식 응답", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_stock_future|orderbook":          {"ls", "t2112", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "선물/옵션 5단계 호가 공식 응답", "fixtures/product-market-data/ls/t2112.json"},
	"ls|domestic_stock_future|instrument_detail":  {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "종목명·최종거래일 필드", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_stock_future|derivative_metrics": {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "미결제약정·결제/베이시스 필드", "fixtures/product-market-data/ls/t2111.json"},

	"ls|domestic_stock_option|snapshot":           {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "선물/옵션 현재가 공식 응답", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_stock_option|orderbook":          {"ls", "t2112", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "선물/옵션 5단계 호가 공식 응답", "fixtures/product-market-data/ls/t2112.json"},
	"ls|domestic_stock_option|instrument_detail":  {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "종목명·행사가·최종거래일 필드", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_stock_option|derivative_metrics": {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "행사가·내재변동성·Greeks", "fixtures/product-market-data/ls/t2111.json"},

	"ls|domestic_commodity_future|snapshot":           {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "선물/옵션 현재가 공식 응답", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_commodity_future|orderbook":          {"ls", "t2112", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "선물/옵션 5단계 호가 공식 응답", "fixtures/product-market-data/ls/t2112.json"},
	"ls|domestic_commodity_future|instrument_detail":  {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "종목명·최종거래일 필드", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_commodity_future|derivative_metrics": {"ls", "t2111", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "미결제약정·결제/베이시스 필드", "fixtures/product-market-data/ls/t2111.json"},
	"ls|domestic_commodity_future|investor_flow":      {"ls", "t2541", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "상품선물 투자자 전용 공식 응답; 타 파생 전파 금지", "fixtures/product-market-data/ls/t2541.json"},
}

var g3CapabilityMeasurements = map[string]capabilityMeasurement{
	"kis|overseas_future|snapshot":          {"kis", "HHDFC55010000", "apps/open-trading-api/examples_llm/overseas_futureoption/inquire_price/chk_inquire_price.py", "해외선물종목현재가 공식 selector", "fixtures/product-market-data/kis/overseas-future-quote.json"},
	"kis|overseas_future|orderbook":         {"kis", "HHDFC86000000", "apps/open-trading-api/examples_llm/overseas_futureoption/inquire_asking_price/chk_inquire_asking_price.py", "해외선물 호가 공식 selector", "fixtures/product-market-data/kis/overseas-future-orderbook.json"},
	"kis|overseas_future|instrument_detail": {"kis", "HHDFC55010100", "apps/open-trading-api/examples_llm/overseas_futureoption/stock_detail/chk_stock_detail.py", "해외선물종목상세 공식 selector", "fixtures/product-market-data/kis/overseas-future-detail.json"},

	"kis|overseas_option|snapshot":          {"kis", "HHDFO55010000", "apps/open-trading-api/examples_llm/overseas_futureoption/opt_price/chk_opt_price.py", "해외옵션종목현재가 공식 selector", "fixtures/product-market-data/kis/overseas-option-quote.json"},
	"kis|overseas_option|orderbook":         {"kis", "HHDFO86000000", "apps/open-trading-api/examples_llm/overseas_futureoption/opt_asking_price/chk_opt_asking_price.py", "해외옵션 호가 공식 selector", "fixtures/product-market-data/kis/overseas-option-orderbook.json"},
	"kis|overseas_option|instrument_detail": {"kis", "HHDFO55010100", "apps/open-trading-api/examples_llm/overseas_futureoption/opt_detail/chk_opt_detail.py", "해외옵션종목상세 공식 selector", "fixtures/product-market-data/kis/overseas-option-detail.json"},

	"ls|overseas_future|snapshot":          {"ls", "o3105", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "o3105 해외선물 현재가·종목정보", "fixtures/product-market-data/ls/o3105.json"},
	"ls|overseas_future|orderbook":         {"ls", "o3106", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "o3106 해외선물 5단계 현재가호가", "fixtures/product-market-data/ls/o3106.json"},
	"ls|overseas_future|instrument_detail": {"ls", "o3105", "docs/broker-apis/ls-sec-openapi-tr-field-spec.json", "o3101 master로 future 축을 확인하고 exact-symbol o3105 metadata를 사용", "fixtures/product-market-data/ls/o3105.json"},
}

var g4CapabilityMeasurements = map[string]capabilityMeasurement{
	"kis|bond_security|snapshot":          {"kis", "FHKBJ773400C0", "apps/open-trading-api/examples_llm/domestic_bond/inquire_price/chk_inquire_price.py", "장내채권 현재가·현재수익률 공식 selector", "fixtures/product-market-data/kis/bond-security-quote.json"},
	"kis|bond_security|orderbook":         {"kis", "FHKBJ773401C0", "apps/open-trading-api/examples_llm/domestic_bond/inquire_asking_price/chk_inquire_asking_price.py", "장내채권 5단계 호가 공식 selector", "fixtures/product-market-data/kis/bond-security-orderbook.json"},
	"kis|bond_security|instrument_detail": {"kis", "CTPF1101R", "apps/open-trading-api/examples_llm/domestic_bond/issue_info/chk_issue_info.py", "장내채권 발행정보의 상품명·발행기관·상장/만기일", "fixtures/product-market-data/kis/bond-security-issue-info.json"},
	"kis|bond_security|bond_metrics":      {"kis", "CTPF1114R", "apps/open-trading-api/examples_llm/domestic_bond/search_bond_info/chk_search_bond_info.py", "장내채권 기본정보의 표면이율·상환/이자 방식", "fixtures/product-market-data/kis/bond-security-basic-info.json"},

	"toss|bond_yield_indicator|snapshot":          {"toss", "GET /api/v1/market-indicators/prices", "docs/broker-apis/toss_openapi.json", "KR_BOND_2Y~30Y 현재 수익률(%) 공식 카탈로그", "fixtures/product-market-data/toss/bond-yield-price.json"},
	"toss|bond_yield_indicator|indicator_metrics": {"toss", "GET /api/v1/market-indicators/prices", "docs/broker-apis/toss_openapi.json", "거래 증권이 아닌 tenor별 국채금리 지표", "fixtures/product-market-data/toss/bond-yield-price.json"},
	"toss|bond_yield_indicator|chart_1d":          {"toss", "GET /api/v1/market-indicators/{symbol}/candles", "docs/broker-apis/toss_openapi.json", "KR_BOND_* 수익률 일봉(1d), MARKET_INDICATOR_CHART · 기존 MarketIndicatorCandles · 한 페이지만 · 60초 캐시 · 저장 안 함", "fixtures/product-market-data/toss/bond-yield-daily.json"},
}

var pendingProductMarketMeasurement = map[string]bool{}

func init() {
	for _, measurements := range []map[string]capabilityMeasurement{g2CapabilityMeasurements, g3CapabilityMeasurements, g4CapabilityMeasurements} {
		for key, measurement := range measurements {
			if _, exists := productMarketCapabilityMeasurements[key]; exists {
				panic("duplicate product market capability measurement: " + key)
			}
			productMarketCapabilityMeasurements[key] = measurement
		}
	}
}

func measuredProductMarketCapability(broker, product, operation string) ProductMarketCapability {
	if isChartOperation(operation) && !(broker == "toss" && product == "bond_yield_indicator" && operation == "chart_1d") {
		path, tr, sheet, fixture := productHistorySelector(product, operation)
		if broker == "kis" && path != "" {
			return ProductMarketCapability{Broker: broker, Product: product, Operation: operation, Status: "supported", Supported: true, Available: true,
				Adapter: "kis", Fixture: "apps/open-trading-api/tests/fixtures/product-market-data/kis/" + fixture,
				Evidence: MarketDataEvidence{Source: productHistoryWorkbook, Selector: tr, Basis: sheet + " · 공식 응답 한 페이지만 · 60초 캐시 · 저장 안 함"}}
		}
		reason := productHistoryUnsupportedReason(broker, product)
		return ProductMarketCapability{Broker: broker, Product: product, Operation: operation, Status: "unsupported", UnavailableReason: reason,
			Evidence: MarketDataEvidence{Source: productHistoryWorkbook, Selector: product + "/" + operation, Basis: reason}}
	}
	key := broker + "|" + product + "|" + operation
	if measured, ok := productMarketCapabilityMeasurements[key]; ok {
		return ProductMarketCapability{
			Broker: broker, Product: product, Operation: operation, Status: "supported", Supported: true, Available: true,
			Adapter: measured.adapter, Fixture: "apps/open-trading-api/tests/" + measured.fixture,
			Evidence: MarketDataEvidence{Source: measured.source, Selector: measured.selector, Basis: measured.basis},
		}
	}
	status := "unsupported"
	basis := "공식 체크인 명세/fixture에서 해당 product×operation 수용 근거 없음"
	if pendingProductMarketMeasurement[product] {
		status = "pending_measurement"
		basis = "G1 종료 후 §0-4 DTO 재측정 대상; G2~G4 착수 전 비활성"
	}
	return ProductMarketCapability{
		Broker: broker, Product: product, Operation: operation, Status: status,
		Evidence: MarketDataEvidence{Source: "docs/open-trading-api/p6-2-track-g-market-matrix-20260902.md", Selector: fmt.Sprintf("%s/%s/%s", broker, product, operation), Basis: basis},
	}
}
