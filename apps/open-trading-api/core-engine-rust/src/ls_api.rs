//! LS 시장데이터 REST 핸들러 (투자자·업종·지수·미세구조) — `/api/ls/*`.
//! main.rs에서 그대로 이동한 behavior-preserving move.
//!
//! P1 B2 conclusion: o3101 returns a bounded response-shape diagnostic on the
//! existing NQ/ES proxy call. A second probe and an undocumented `gubun=0` were
//! rejected, preserving the central coordinator budget and scheduled-only rule.
//! The follow-up fix walks the response `tr_cont` pages before contract selection;
//! the diagnostic includes received page count so the scheduled run proves that
//! the proxy no longer decides from the HKEX-only first page.
//!
//! P4d removes the three historical index proxy handlers: automatic consumers
//! now use the canonical candle-store route and E1 typed store-miss contract.
//! Keeping direct t8409/t8429/t3518 HTTP readers was rejected because it let UI
//! requests bypass the single writer; the typed LS methods remain ingestion-only.
//!
//! V1c separates t8424 catalog reads from t1511 quotes. F-1 restores the official
//! representative roots (001 KOSPI / 101 KOSPI200 / 301 KOSDAQ) on this raw
//! quote handler so the major-index surface can use the live snapshot again.
//! The category-list gateway still rejects roots; returning a root as one of its
//! sector rows was rejected because that would recreate the V1c duplication.
//!
//! P3R-3 live conclusion (2026-09-01): LS t3320 can return a syntactically
//! successful all-zero ratio block for an unusable input. Zero PER/PBR from that
//! block must not mask the populated t1102 values; non-zero t3320 values retain
//! priority and negative ratios remain data. Rendering the successful zero block
//! as a real valuation was rejected because it hid the verified 52.25/5.92 quote
//! fields for Samsung Electronics.

use std::{collections::BTreeMap, sync::Arc};

use axum::{
    extract::{Path, Query, State},
    http::StatusCode,
    Json,
};
use serde::Deserialize;
use serde_json::{json, Value};

use crate::ls_rest;
use crate::state::EngineState;

// ---------------------------------------------------------------------------
// LS 시장데이터 REST 핸들러 (투자자·업종·지수) — /api/ls/*
// 게이트웨이 프록시 대상. 캐시 없음(게이트웨이 몫), pace() 경유 순수 fetch.
// 근거: docs/broker-apis/ls-sec-openapi-tr-field-spec-ko.md (t1702/t1665/t1514/
// t1752/t1927/t1941/t2111/t2112/t2424/t8424/
// o3101/o3105/o3106).
// ---------------------------------------------------------------------------

type LsApiError = (StatusCode, Json<Value>);

fn ls_or_unavailable(state: &EngineState) -> Result<&ls_rest::LsAuth, LsApiError> {
    state.ls_auth.as_ref().ok_or_else(|| {
        (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({
                "error": "LS central egress is not configured or its caller secret is unavailable"
            })),
        )
    })
}

fn ls_upstream_error(err: anyhow::Error) -> LsApiError {
    (
        StatusCode::BAD_GATEWAY,
        Json(json!({ "error": err.to_string() })),
    )
}

fn value_rows(value: Option<&Value>) -> Vec<Value> {
    match value {
        Some(Value::Array(rows)) => rows.clone(),
        Some(Value::Object(_)) => value.cloned().into_iter().collect(),
        _ => Vec::new(),
    }
}

fn value_text<'a>(value: &'a Value, key: &str) -> &'a str {
    value.get(key).and_then(Value::as_str).unwrap_or("").trim()
}

fn value_u64(value: &Value, key: &str) -> Option<u64> {
    value.get(key).and_then(|field| {
        field
            .as_u64()
            .or_else(|| field.as_str()?.trim().parse().ok())
    })
}

fn value_counts(rows: &[Value], key: &str) -> (BTreeMap<String, usize>, usize) {
    let mut counts = BTreeMap::new();
    let mut missing = 0;
    for row in rows {
        let value = value_text(row, key);
        if value.is_empty() {
            missing += 1;
        } else {
            *counts.entry(value.to_string()).or_default() += 1;
        }
    }
    (counts, missing)
}

fn o3101_diagnostic(rows: &[Value], product: &str, page_count: u32) -> Value {
    let (exch_cd_counts, missing_exch_cd_rows) = value_counts(rows, "ExchCd");
    let (bsc_gds_cd_counts, missing_bsc_gds_cd_rows) = value_counts(rows, "BscGdsCd");
    let matching_product_row_count = rows
        .iter()
        .filter(|row| {
            value_text(row, "BscGdsCd").eq_ignore_ascii_case(product)
                || value_text(row, "Symbol")
                    .to_ascii_uppercase()
                    .starts_with(product)
        })
        .count();
    json!({
        "request_gubun": ls_rest::OVERSEAS_FUTURE_MASTER_GUBUN,
        "gubun_spec": {
            "meaning": "입력구분(예비)",
            "enumerated_values": [],
            "decision": "preserve_reserved_empty_value",
        },
        "response": {
            "page_count": page_count,
            "row_count": rows.len(),
            "matching_product_row_count": matching_product_row_count,
            "exch_cd_counts": exch_cd_counts,
            "bsc_gds_cd_counts": bsc_gds_cd_counts,
            "missing_exch_cd_rows": missing_exch_cd_rows,
            "missing_bsc_gds_cd_rows": missing_bsc_gds_cd_rows,
        }
    })
}

fn value_f64(value: Option<&Value>, key: &str) -> Option<f64> {
    let field = value?.get(key)?;
    field
        .as_f64()
        .or_else(|| field.as_i64().map(|v| v as f64))
        .or_else(|| field.as_u64().map(|v| v as f64))
        .or_else(|| field.as_str()?.trim().replace(',', "").parse().ok())
}

#[cfg(test)]
fn nonzero_value_f64(value: Option<&Value>, key: &str) -> Option<f64> {
    value_f64(value, key).filter(|parsed| *parsed != 0.0)
}

/// YYYYMMDD 쿼리값 정리: 8자리면 그대로, 아니면 KST 오늘−`days_back`일.
/// (KST 기준 오늘이 LS 조회 기본 구간의 상한 — UTC를 쓰면 KST 자정~09시
/// 사이에 전일로 밀려 당일 데이터가 빠진다.)
fn ls_yyyymmdd_or_days_back(v: Option<&str>, days_back: i64) -> String {
    match v.map(str::trim).filter(|s| s.len() == 8) {
        Some(s) => s.to_string(),
        None => (crate::util::today_kst_date() - chrono::Duration::days(days_back))
            .format("%Y%m%d")
            .to_string(),
    }
}

/// 거래소구분 정규화 → LS `exchgubun` (K:KRX / N:NXT / U:통합). 데스크 별칭
/// (krx/nxt/unified/un)도 수용. 그 외 입력은 LS가 KRX로 처리하므로 여기서
/// default로 강제해 의도치 않은 세션 downgrade를 막는다.
fn ls_exchgubun(v: Option<&str>, default: &str) -> String {
    match v.map(str::trim).map(str::to_ascii_uppercase).as_deref() {
        Some("K") | Some("KRX") | Some("J") => "K".to_string(),
        Some("N") | Some("NXT") | Some("NX") => "N".to_string(),
        Some("U") | Some("UN") | Some("UNIFIED") => "U".to_string(),
        _ => default.to_string(),
    }
}

#[derive(Debug, Deserialize)]
pub(crate) struct LsDomesticFundamentalsQuery {
    /// K | N | U. t1102는 선택된 국내 세션 축을 그대로 따른다.
    exchange: Option<String>,
}

/// SPLIT-P3E KIS stock information; legacy route/function name retained for existing consumers.
pub(crate) async fn ls_domestic_fundamentals(
    State(state): State<Arc<EngineState>>,
    Path(code): Path<String>,
    Query(q): Query<LsDomesticFundamentalsQuery>,
) -> Result<Json<Value>, LsApiError> {
    let code = crate::domestic_stock_code::normalize(&code)
        .ok_or_else(|| wts_bad_input("invalid KR short code"))?;
    let code = code.as_str();
    let exchange = ls_exchgubun(q.exchange.as_deref(), "U");
    let axis = kis_axis(&exchange);
    let (quote, basic) = tokio::join!(
        wts_kis(
            &state,
            "FHKST01010100",
            &[("FID_COND_MRKT_DIV_CODE", axis), ("FID_INPUT_ISCD", code)]
        ),
        wts_kis(
            &state,
            "CTPF1002R",
            &[("PRDT_TYPE_CD", "300"), ("PDNO", code)]
        )
    );
    let block = quote.as_ref().ok().and_then(|v| v.get("output"));
    let fields = kis_fundamental_fields(block);
    let errors: Vec<String> = [
        ("FHKST01010100", &quote),
        ("CTPF1002R", &basic),
    ]
    .into_iter()
    .filter_map(|(tr, r)| r.as_ref().err().map(|e| format!("{tr}:{}", e.1 .0)))
    .collect();
    Ok(Json(
        json!({"source":"kis","trs":["FHKST01010100","CTPF1002R"],"code":code,"exchange":exchange,
      "available":block.is_some_and(|b|b.as_object().is_some_and(|o|!o.is_empty())),"partial":!errors.is_empty() || fields.as_object().is_some_and(|o|o.values().any(Value::is_null)),"fields":fields,"errors":errors,
      "financial_ratios":null,"basic_info":basic.as_ref().ok().and_then(|v|v.get("output")),
      "raw_availability":{"FHKST01010100":quote.is_ok(),"FHKST66430300":false,"CTPF1002R":basic.is_ok()},
      "unavailable_reason":"KIS financial-ratio service ended 2026-11-11; financial_ratios remains null; missing or blank provider fields remain null; financial/basic information is issuer-level, independent of the selected quote venue"}),
    ))
}

#[derive(Debug, Deserialize)]
pub(crate) struct LsOverseasQuoteDetailQuery {
    /// NAS/NASD/82 또는 NYS/NYSE/AMS/AMEX/81. LS g3101은 81/82만 받는다.
    exchange: Option<String>,
}

fn ls_overseas_exchange_code(exchange: Option<&str>) -> Option<&'static str> {
    match exchange
        .map(str::trim)
        .map(str::to_ascii_uppercase)
        .as_deref()
    {
        Some("NAS") | Some("NASD") | Some("NASDAQ") | Some("82") | None => Some("82"),
        Some("NYS") | Some("NYSE") | Some("AMS") | Some("AMEX") | Some("81") => Some("81"),
        _ => None,
    }
}

/// GET /api/ls/overseas-quote/:symbol — g3101 US hero detail.
pub(crate) async fn ls_overseas_quote_detail(
    State(state): State<Arc<EngineState>>,
    Path(symbol): Path<String>,
    Query(q): Query<LsOverseasQuoteDetailQuery>,
) -> Result<Json<Value>, LsApiError> {
    let ls = ls_or_unavailable(&state)?;
    let symbol = symbol.trim().to_ascii_uppercase();
    if symbol.is_empty()
        || symbol.len() > 16
        || !symbol
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '-'))
    {
        return Err((
            StatusCode::BAD_REQUEST,
            Json(json!({"error": "invalid overseas symbol", "message": "미국 주식 종목코드를 확인해 주세요."})),
        ));
    }
    let Some(exchcd) = ls_overseas_exchange_code(q.exchange.as_deref()) else {
        return Err((
            StatusCode::BAD_REQUEST,
            Json(json!({"error": "exchange must map to LS 81 or 82", "message": "나스닥·뉴욕·아멕스 중 거래소를 선택해 주세요."})),
        ));
    };
    let payload = ls
        .fetch_overseas_quote_detail(exchcd, &symbol)
        .await
        .map_err(ls_upstream_error)?;
    let block = payload.get("g3101OutBlock");
    if block.is_none() {
        return Err((
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({"error": "LS g3101 returned no quote detail", "message": "미국 주식 시세 상세 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."})),
        ));
    }
    Ok(Json(json!({
        "source": "ls",
        "tr": "g3101",
        "symbol": symbol,
        "exchange_code": exchcd,
        "fields": {
            "name": block.and_then(|v| v.get("korname")),
            "industry": block.and_then(|v| v.get("induname")),
            "currency": block.and_then(|v| v.get("currency")),
            "price": value_f64(block, "price"),
            "open": value_f64(block, "open"),
            "high": value_f64(block, "high"),
            "low": value_f64(block, "low"),
            "volume": value_f64(block, "volume"),
            "turnover": value_f64(block, "amount"),
            "w52_high": value_f64(block, "high52p"),
            "w52_low": value_f64(block, "low52p"),
            "per": value_f64(block, "perv"),
            "eps": value_f64(block, "epsv"),
            // Verified g3101 has no market-cap field. Do not turn absence into
            // zero or guess an unverified replacement TR.
            "market_cap": Value::Null,
            "market_cap_status": "unsupported",
            "market_cap_reason": "LS g3101 does not provide market capitalization",
        },
    })))
}

#[derive(Debug, Deserialize)]
pub(crate) struct LsInvestorFlowQuery {
    /// YYYYMMDD (기본: KST 오늘−30일)
    from: Option<String>,
    /// YYYYMMDD (기본: KST 오늘)
    to: Option<String>,
    /// value(금액, 기본) | volume(수량) | price(단가) → t1702 volvalgb 0/1/2
    unit: Option<String>,
    /// net(순매수, 기본) | buy | sell → t1702 msmdgb 0/1/2
    side: Option<String>,
    /// true면 누적(gubun 1), 기본 일간(0)
    cumulative: Option<bool>,
    /// K | N | U (기본 U 통합; krx/nxt/unified 별칭 수용)
    exchange: Option<String>,
}

/// API-only KIS daily investor flow; no saved LS history is read or written.
pub(crate) async fn ls_investor_flow(
    State(state): State<Arc<EngineState>>,
    Path(code): Path<String>,
    Query(q): Query<LsInvestorFlowQuery>,
) -> Result<Json<Value>, LsApiError> {
    let code = code.trim();
    if !crate::domestic_stock_code::is_short_code(code) {
        return Err(wts_bad_input("invalid KR short code"));
    }
    let exchange = ls_exchgubun(q.exchange.as_deref(), "U");
    let unit = q.unit.as_deref().unwrap_or("value");
    let side = q.side.as_deref().unwrap_or("net");
    if !matches!(unit, "value" | "volume") || !matches!(side, "net" | "buy" | "sell") {
        return Err(wts_bad_input(
            "unit must be value|volume; side must be net|buy|sell",
        ));
    }
    let from = ls_yyyymmdd_or_days_back(q.from.as_deref(), 365 * 5);
    let to = ls_yyyymmdd_or_days_back(q.to.as_deref(), 0);
    let (raw, pages, complete, cache_error) =
        kis_stock_investor_history(&state, code, &exchange, &from, &to).await?;
    let mut rows: Vec<Value> = raw.into_iter().filter(|r| {
        let date = value_text(r, "stck_bsop_date"); date >= from.as_str() && date <= to.as_str()
    }).map(|r| json!({"date":r.get("stck_bsop_date"),"close":value_f64(Some(&r),"stck_clpr"),
        "sign":r.get("prdy_vrss_sign"),"change":value_f64(Some(&r),"prdy_vrss"),"diff_pct":value_f64(Some(&r),"prdy_ctrt"),
        "volume":value_f64(Some(&r),"acml_vol"),"value":value_f64(Some(&r),"acml_tr_pbmn").map(|v|v/1_000_000.0),
        "investors":kis_investors_side(&r,unit,side)})).collect();
    rows.sort_by(|a, b| value_text(a, "date").cmp(value_text(b, "date")));
    if q.cumulative.unwrap_or(false) {
        kis_cumulative(&mut rows, &["investors"]);
    }
    Ok(Json(
        json!({"source":"kis","tr":"FHPTJ04160001","code":code,"exchange":exchange,"from":from,"to":to,
        "unit":unit,"side":side,"cumulative":q.cumulative.unwrap_or(false),"rows":rows,"count":rows.len(),
        "pages":pages,"history_complete":complete,"truncated":!complete,"cache_error":cache_error,
        "history_scope":"KIS continuation and KIS-only disk history; requested range",
        "unavailable_reason":if complete {"blank provider fields remain null; today's rows are published after 15:40 KST"} else {"KIS history incomplete: page limit, repeated page or upstream failure"}}),
    ))
}

#[derive(Debug, Deserialize)]
pub(crate) struct LsInvestorRankingQuery {
    /// kospi | kosdaq | all(기본) — symbols.json market 기준 필터.
    market: Option<String>,
    /// 주체 (기본 foreign). foreign|institution|individual|pension|invest_trust|
    /// insurance|bank|securities|merchant_bank|other_corp|state_org|other_total|
    /// private_fund|foreign_registered|foreign_unregistered (별칭 수용).
    subject: Option<String>,
    /// net(순매수 상위, 기본) | sell(순매도 상위 — 순매수 오름차순). buy 는 스토어가
    /// 순매수만 축적하므로 400.
    side: Option<String>,
    /// YYYYMMDD (기본: 스토어 최신일).
    date: Option<String>,
    /// 상위 반환 수 (기본 30, 최대 500).
    limit: Option<usize>,
    /// 스토어 venue: krx(기본)|nxt|unified (K/N/U 별칭 수용).
    venue: Option<String>,
}

/// SPLIT-P3E KIS stock information; legacy route/function name retained for existing consumers.
pub(crate) async fn ls_investor_ranking(
    State(state): State<Arc<EngineState>>,
    Query(q): Query<LsInvestorRankingQuery>,
) -> Result<Json<Value>, LsApiError> {
    let market = q.market.as_deref().unwrap_or("all");
    let subject = q.subject.as_deref().unwrap_or("foreign");
    let side = q.side.as_deref().unwrap_or("net");
    let unsupported = q.date.is_some()
        || q.venue
            .as_deref()
            .is_some_and(|v| !matches!(v, "krx" | "K"))
        || !matches!(subject, "foreign" | "institution")
        || !matches!(side, "net" | "sell");
    if unsupported {
        return Ok(Json(
            json!({"source":"kis","tr":"FHPTJ04400000","rows":[],"unsupported":true,"unavailable_reason":"0440 is current provisional foreign/institution net ranking on KRX; historical dates, other subjects and venues are unsupported","message":"외국인·기관 순위는 당일 한국거래소 잠정치만 제공합니다. 조회 날짜·투자자·시장을 확인해 주세요."}),
        ));
    }
    let code = match market {
        "all" => "0000",
        "kospi" => "0001",
        "kosdaq" => "1001",
        _ => return Err(wts_bad_input("market must be all|kospi|kosdaq")),
    };
    let payload = wts_kis(
        &state,
        "FHPTJ04400000",
        &[
            ("FID_COND_MRKT_DIV_CODE", "V"),
            ("FID_COND_SCR_DIV_CODE", "16449"),
            ("FID_INPUT_ISCD", code),
            ("FID_DIV_CLS_CODE", "1"),
            (
                "FID_RANK_SORT_CLS_CODE",
                if side == "sell" { "1" } else { "0" },
            ),
            (
                "FID_ETC_CLS_CODE",
                if subject == "institution" { "2" } else { "1" },
            ),
        ],
    )
    .await?;
    let mut rows:Vec<Value>=value_rows(payload.get("output")).into_iter().take(q.limit.unwrap_or(30).clamp(1,500)).map(|r|json!({"code":r.get("mksc_shrn_iscd"),"name":r.get("hts_kor_isnm"),"net_value":value_f64(Some(&r),if subject=="institution"{"orgn_ntby_tr_pbmn"}else{"frgn_ntby_tr_pbmn"}),"close":value_f64(Some(&r),"stck_prpr"),"volume":value_f64(Some(&r),"acml_vol"),"sign":r.get("prdy_vrss_sign"),"change":kis_signed_change(Some(&r),"prdy_vrss"),"diff_pct":value_f64(Some(&r),"prdy_ctrt"),"value":value_f64(Some(&r),"acml_tr_pbmn").map(|v|v/1_000_000.0)})).collect();
    for row in &mut rows {
        let stock = value_text(row, "code").to_owned();
        if crate::domestic_stock_code::is_short_code(&stock) {
            match wts_kis(
                &state,
                "FHKST01010100",
                &[("FID_COND_MRKT_DIV_CODE", "J"), ("FID_INPUT_ISCD", &stock)],
            )
            .await
            {
                Ok(quote) => {
                    row["value"] = json!(
                        value_f64(quote.get("output"), "acml_tr_pbmn").map(|v| v / 1_000_000.0)
                    )
                }
                Err(e) => row["value_unavailable_reason"] = e.1 .0,
            }
            row["value_tr"] = json!("FHKST01010100");
            row["value_scope"] =
                json!("current quote at request time; provider timestamp unreported");
        }
    }
    Ok(Json(
        json!({"source":"kis","tr":"FHPTJ04400000","market":market,"subject":subject,"side":side,"date":null,"provisional":true,"unit":"value","count":rows.len(),"rows":rows,"unavailable_reason":"provider does not report a ranking business date"}),
    ))
}

/// t1665 시장 식별자: (market, upcode, 표준 라벨). LS 스펙 market
/// 1@코스피 2@KP200 3@코스닥, upcode 001/101/301.
fn ls_investor_trend_market(v: Option<&str>) -> Option<(&'static str, &'static str, &'static str)> {
    match v
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_ascii_lowercase)
        .as_deref()
        .unwrap_or("kospi")
    {
        "kospi" | "1" | "001" => Some(("1", "001", "kospi")),
        "kospi200" | "kp200" | "2" | "101" => Some(("2", "101", "kospi200")),
        "kosdaq" | "3" | "301" => Some(("3", "301", "kosdaq")),
        _ => None,
    }
}

#[derive(Debug, Deserialize)]
pub(crate) struct LsInvestorTrendQuery {
    /// kospi(기본) | kospi200 | kosdaq (숫자/업종코드 별칭 수용)
    market: Option<String>,
    /// D(일, 기본) | W(주) | M(월) → t1665 gubun3 1/2/3
    period: Option<String>,
    /// YYYYMMDD (기본: KST 오늘−30일)
    from: Option<String>,
    /// YYYYMMDD (기본: KST 오늘)
    to: Option<String>,
    /// true면 누적(gubun2 2), 기본 수치(1)
    cumulative: Option<bool>,
    /// 지정 시에만 t1665 exchgubun에 실림 (K/N/U; 미지정=LS 기본 KRX 문맥)
    exchange: Option<String>,
}

/// SPLIT-P3E KIS stock information; legacy route/function name retained for existing consumers.
pub(crate) async fn ls_investor_trend(
    State(state): State<Arc<EngineState>>,
    Query(q): Query<LsInvestorTrendQuery>,
) -> Result<Json<Value>, LsApiError> {
    let Some((_, upcode, market)) = ls_investor_trend_market(q.market.as_deref()) else {
        return Err(wts_bad_input("market must be kospi|kosdaq|kospi200"));
    };
    let exchange = ls_exchgubun(q.exchange.as_deref(), "K");
    let period = q.period.as_deref().unwrap_or("D");
    if !matches!(period, "D" | "W" | "M") {
        return Err(wts_bad_input("period must be D|W|M"));
    }
    if exchange != "K" {
        return Ok(Json(
            json!({"source":"kis","tr":"FHPTJ04040000","market":market,"rows":[],"unsupported":true,
            "unavailable_reason":"한투 원천 없음: 0404 accepts KSP/KSQ industry codes, no NXT/unified market axis"}),
        ));
    }
    let from = ls_yyyymmdd_or_days_back(q.from.as_deref(), 30);
    let to = ls_yyyymmdd_or_days_back(q.to.as_deref(), 0);
    let code = kis_index_code(upcode)?;
    let (raw, complete) = kis_market_investor_history(&state, &code, &from, &to).await?;
    let rows: Vec<Value> = raw.into_iter().map(|r| json!({"date":r.get("stck_bsop_date"),
        "index_value":value_f64(Some(&r),"bstp_nmix_prpr"),"change":kis_signed_change(Some(&r),"bstp_nmix_prdy_vrss"),
        "diff_pct":value_f64(Some(&r),"bstp_nmix_prdy_ctrt"),"amount":kis_investors(&r,"value"),"volume":kis_investors(&r,"volume")})).collect();
    let mut rows = kis_investor_period(rows, period);
    if q.cumulative.unwrap_or(false) {
        kis_cumulative(&mut rows, &["amount", "volume"]);
    }
    Ok(Json(
        json!({"source":"kis","tr":"FHPTJ04040000","market":market,"upcode":upcode,"market_code":code,
        "market_name":match market {"kosdaq"=>"코스닥","kospi200"=>"코스피200",_=>"코스피"},
        "period":period,"cumulative":q.cumulative.unwrap_or(false),"exchange":exchange,"from":from,"to":to,
        "count":rows.len(),"rows":rows,"history_complete":complete,"truncated":!complete,
        "unavailable_reason":"한투 일별 원천; 주·월은 ISO 주/달력 월 합계, 누적은 요청 시작일부터; 결측은 null"}),
    ))
}

#[derive(Debug, Deserialize)]
pub(crate) struct LsIndexTrendQuery {
    /// LS 업종코드 (기본 001 코스피; 101 코스피200, 301 코스닥, t8424 목록 참조)
    upcode: Option<String>,
    /// D(일, 기본) | W(주) | M(월) → t1514 gubun2 1/2/3
    period: Option<String>,
    /// 조회 건수 (기본 30, 최대 500)
    count: Option<u32>,
    /// volume(거래량비중, 기본) | value(거래대금비중) → t1514 rate_gbn 1/2
    rate: Option<String>,
}

/// SPLIT-P3E KIS stock information; legacy route/function name retained for existing consumers.
pub(crate) async fn ls_index_trend(
    State(state): State<Arc<EngineState>>,
    Query(q): Query<LsIndexTrendQuery>,
) -> Result<Json<Value>, LsApiError> {
    let upcode = q.upcode.as_deref().unwrap_or("001");
    let code = kis_index_code(upcode)?;
    let to = crate::util::today_kst_yyyymmdd();
    let from = ls_yyyymmdd_or_days_back(None, 365);
    let period = q.period.as_deref().unwrap_or("D");
    if !matches!(period, "D" | "W" | "M") {
        return Err(wts_bad_input("period must be D|W|M"));
    }
    let payload = wts_kis(
        &state,
        "FHKUP03500100",
        &[
            ("FID_COND_MRKT_DIV_CODE", "U"),
            ("FID_INPUT_ISCD", &code),
            ("FID_INPUT_DATE_1", &from),
            ("FID_INPUT_DATE_2", &to),
            ("FID_PERIOD_DIV_CODE", period),
        ],
    )
    .await?;
    let (investor_raw, complete, investor_error) =
        match kis_market_investor_history(&state, &code, &from, &to).await {
            Ok((rows, complete)) => (rows, complete, None),
            Err(e) => (Vec::new(), false, Some(e.1 .0)),
        };
    let investor_rows = kis_investor_period(investor_raw.into_iter().map(|r| json!({"date":r.get("stck_bsop_date"),"amount":kis_investors(&r,"value"),"volume":kis_investors(&r,"volume")})).collect(),period);
    let unit = if q.rate.as_deref() == Some("value") {
        "amount"
    } else {
        "volume"
    };
    let mut rows:Vec<Value>=value_rows(payload.get("output2")).into_iter().take(q.count.unwrap_or(30).clamp(1,500) as usize).map(|r|json!({"date":r.get("stck_bsop_date"),"open":value_f64(Some(&r),"bstp_nmix_oprc"),"high":value_f64(Some(&r),"bstp_nmix_hgpr"),"low":value_f64(Some(&r),"bstp_nmix_lwpr"),"close":value_f64(Some(&r),"bstp_nmix_prpr"),"volume":value_f64(Some(&r),"acml_vol"),"value":value_f64(Some(&r),"acml_tr_pbmn"),"foreign":null,"institution":null})).collect();
    for row in &mut rows {
        if let Some(flow) = investor_rows.iter().find(|r| {
            kis_period_key(value_text(r, "date"), period)
                == kis_period_key(value_text(row, "date"), period)
        }) {
            row["foreign"] = flow[unit]["foreign_total"].clone();
            row["institution"] = flow[unit]["institution_total"].clone();
        }
    }
    rows.sort_by(|a, b| value_text(a, "date").cmp(value_text(b, "date")));
    Ok(Json(
        json!({"source":"kis","tr":"FHKUP03500100","upcode":upcode,"period":period,"rate":q.rate,"count":rows.len(),"rows":rows,"investor_tr":"FHPTJ04040000","investor_history_complete":complete,"investor_error":investor_error,"investor_unit":unit}),
    ))
}

#[derive(Debug, Deserialize)]
pub(crate) struct LsMembersQuery {
    /// YYYYMMDD (기본: KST 오늘−30일)
    from: Option<String>,
    /// YYYYMMDD (기본: KST 오늘)
    to: Option<String>,
    /// true면 외국계 회원사만 (t1752 fwgubun1 1)
    foreign_only: Option<bool>,
    /// 지정 시에만 t1752 exchgubun에 실림 (K/N/U; 미지정=LS 기본 KRX 문맥)
    exchange: Option<String>,
}

/// SPLIT-P3E KIS stock information; legacy route/function name retained for existing consumers.
pub(crate) async fn ls_members(
    State(state): State<Arc<EngineState>>,
    Path(code): Path<String>,
    Query(q): Query<LsMembersQuery>,
) -> Result<Json<Value>, LsApiError> {
    let exchange = ls_exchgubun(q.exchange.as_deref(), "K");
    let from = ls_yyyymmdd_or_days_back(q.from.as_deref(), 0);
    let to = ls_yyyymmdd_or_days_back(q.to.as_deref(), 0);
    if from != crate::util::today_kst_yyyymmdd() || to != from || q.foreign_only.unwrap_or(false) {
        return Ok(Json(
            kis_period_members(
                &state,
                &code,
                &exchange,
                &from,
                &to,
                q.foreign_only.unwrap_or(false),
            )
            .await?,
        ));
    }
    let payload = wts_kis(
        &state,
        "FHKST01010600",
        &[
            ("FID_COND_MRKT_DIV_CODE", kis_axis(&exchange)),
            ("FID_INPUT_ISCD", &code),
        ],
    )
    .await?;
    // KIS may return its single snapshot as a one-row output array.
    let rows = value_rows(payload.get("output"));
    let block = rows.first().unwrap_or(&Value::Null);
    let mut members = Vec::new();
    for (side, prefix, qty) in [
        ("sell", "seln", "total_seln_qty"),
        ("buy", "shnu", "total_shnu_qty"),
    ] {
        for rank in 1..=5 {
            let id = format!("{prefix}_mbcr_no{rank}");
            if value_text(block, &id).is_empty() {
                continue;
            }
            members.push(json!({"member_code":block.get(&id),"member_name":block.get(format!("{prefix}_mbcr_name{rank}")),"side":side,"buy_volume":if side=="buy"{value_f64(Some(block),&format!("{qty}{rank}"))}else{None},"sell_volume":if side=="sell"{value_f64(Some(block),&format!("{qty}{rank}"))}else{None},"weight_pct":value_f64(Some(block),&format!("{prefix}_mbcr_rlim{rank}")),"is_foreign":block.get(format!("{prefix}_mbcr_glob_yn_{rank}")).and_then(Value::as_str).map(|v|v=="Y")}));
        }
    }
    Ok(Json(
        json!({"source":"kis","tr":"FHKST01010600","code":code,"exchange":exchange,"snapshot_scope":"current","foreign_buy_total":value_f64(Some(block),"glob_total_shnu_qty"),"foreign_sell_total":value_f64(Some(block),"glob_total_seln_qty"),"foreign_buy_ratio":value_f64(Some(block),"glob_shnu_rlim"),"foreign_sell_ratio":value_f64(Some(block),"glob_seln_rlim"),"count":members.len(),"members":members,"unavailable_reason":"unranked opposite-side quantities remain null"}),
    ))
}

/// KIS 회원사 마스터(memcode.mst)를 이름 선택 목록으로 내린다.
pub(crate) async fn ls_member_master(
    State(state): State<Arc<EngineState>>,
) -> Result<Json<Value>, LsApiError> {
    use base64::Engine;
    let master = wts_kis(&state, "MEMCODE", &[]).await?;
    let bytes = base64::engine::general_purpose::STANDARD
        .decode(value_text(&master, "master_bytes"))
        .map_err(|_| wts_bad_upstream("invalid KIS member master"))?;
    let (text, _, invalid) = encoding_rs::EUC_KR.decode(&bytes);
    if invalid {
        return Err(wts_bad_upstream("invalid CP949 KIS member master"));
    }
    let members: Vec<Value> = text
        .lines()
        .map(str::trim_end)
        .filter(|l| l.len() >= 7 && l.as_bytes()[..5].iter().all(u8::is_ascii_digit))
        .map(|l| json!({"code": &l[..5], "name": l[5..l.len() - 1].trim(), "foreign": l.ends_with('1')}))
        .collect();
    Ok(Json(json!({"members": members})))
}

#[derive(Debug, Deserialize, Default)]
pub(crate) struct KisCategoryQuery {
    root: Option<String>,
    division: Option<String>,
}

/// SPLIT-P3E KIS stock information; legacy route/function name retained for existing consumers.
pub(crate) async fn ls_index_category(
    State(state): State<Arc<EngineState>>,
    Query(query): Query<KisCategoryQuery>,
) -> Result<Json<Value>, LsApiError> {
    let mut categories = Vec::new();
    let mut prices = Vec::new();
    let division = query.division.as_deref().unwrap_or("0");
    if !matches!(division, "0" | "1" | "2" | "3") {
        return Err(wts_bad_input("unsupported category division"));
    }
    for (code, market) in [("0001", "K"), ("1001", "Q"), ("2001", "K2")] {
        if query
            .root
            .as_deref()
            .is_some_and(|root| root != ls_index_code(code))
        {
            continue;
        }
        let payload = wts_kis(
            &state,
            "FHPUP02140000",
            &[
                ("FID_COND_MRKT_DIV_CODE", "U"),
                ("FID_INPUT_ISCD", code),
                ("FID_COND_SCR_DIV_CODE", "20214"),
                ("FID_MRKT_CLS_CODE", market),
                ("FID_BLNG_CLS_CODE", division),
            ],
        )
        .await?;
        categories.push(json!({"upcode":ls_index_code(code),"name":market}));
        for mut row in value_rows(payload.get("output2")) {
            let root = ls_index_code(code);
            let code = value_text(&row, "bstp_cls_code");
            if code.len() != 4 {
                continue;
            }
            categories.push(json!({"upcode":code,"name":row.get("hts_kor_isnm"),"root":root}));
            row["root"] = json!(root);
            prices.push(row);
        }
    }
    Ok(Json(
        json!({"source":"kis","tr":"FHPUP02140000","count":categories.len(),"categories":categories,"output2":prices}),
    ))
}

/// SPLIT-P3E KIS stock information; legacy route/function name retained for existing consumers.
pub(crate) async fn ls_index_quote(
    State(state): State<Arc<EngineState>>,
    Path(upcode): Path<String>,
) -> Result<Json<Value>, LsApiError> {
    let code = kis_index_code(&upcode)?;
    let payload = wts_kis(
        &state,
        "FHPUP02100000",
        &[("FID_COND_MRKT_DIV_CODE", "U"), ("FID_INPUT_ISCD", &code)],
    )
    .await?;
    let block = payload.get("output");
    Ok(Json(
        json!({"source":"kis","tr":"FHPUP02100000","upcode":upcode,"name":block.and_then(|v|v.get("hts_kor_isnm")),
      "index_value":value_f64(block,"bstp_nmix_prpr"),"change":kis_signed_change(block,"bstp_nmix_prdy_vrss"),"diff_pct":value_f64(block,"bstp_nmix_prdy_ctrt"),"prev_index":value_f64(block,"bstp_nmix_prpr").zip(kis_signed_change(block,"bstp_nmix_prdy_vrss")).map(|(p,c)|p-c),
      "open":value_f64(block,"bstp_nmix_oprc"),"high":value_f64(block,"bstp_nmix_hgpr"),"low":value_f64(block,"bstp_nmix_lwpr"),"volume":value_f64(block,"acml_vol"),"advancing":value_f64(block,"ascn_issu_cnt"),"declining":value_f64(block,"down_issu_cnt"),"flat":value_f64(block,"stnr_issu_cnt"),"unavailable_reason":"blank provider fields remain null"}),
    ))
}


#[derive(Debug, Deserialize)]
pub(crate) struct LsShortLoanQuery {
    /// YYYYMMDD. 기본은 KST 오늘-30일.
    from: Option<String>,
    /// YYYYMMDD. 기본은 KST 오늘.
    to: Option<String>,
}

/// SPLIT-P3E KIS stock information; legacy route/function name retained for existing consumers.
pub(crate) async fn ls_short_loan(
    State(state): State<Arc<EngineState>>,
    Path(code): Path<String>,
    Query(q): Query<LsShortLoanQuery>,
) -> Result<Json<Value>, LsApiError> {
    if !crate::domestic_stock_code::is_short_code(&code) {
        return Err(wts_bad_input("invalid KR short code"));
    }
    let from = ls_yyyymmdd_or_days_back(q.from.as_deref(), 30);
    let to = ls_yyyymmdd_or_days_back(q.to.as_deref(), 0);
    let (short, loan) = tokio::join!(
        wts_kis(
            &state,
            "FHPST04830000",
            &[
                ("FID_COND_MRKT_DIV_CODE", "J"),
                ("FID_INPUT_ISCD", &code),
                ("FID_INPUT_DATE_1", &from),
                ("FID_INPUT_DATE_2", &to)
            ]
        ),
        wts_kis(
            &state,
            "HHPST074500C0",
            &[
                ("MRKT_DIV_CLS_CODE", "3"),
                ("MKSC_SHRN_ISCD", &code),
                ("START_DATE", &from),
                ("END_DATE", &to),
                ("CTS", "")
            ]
        )
    );
    if short.is_err() && loan.is_err() {
        return Err(wts_bad_upstream("both KIS short-sale and loan legs failed"));
    }
    let short_rows:Vec<Value>=short.as_ref().ok().map(|v|value_rows(v.get("output2"))).unwrap_or_default().into_iter().map(|r|json!({"date":r.get("stck_bsop_date"),"close":r.get("stck_clpr"),"gm_vo":r.get("ssts_cntg_qty"),"gm_va":null,"gm_per":r.get("ssts_vol_rlim"),"gm_avg":null,"raw":r})).collect();
    let loan_rows:Vec<Value>=loan.as_ref().ok().map(|v|value_rows(v.get("output1").or_else(||v.get("output")))).unwrap_or_default().into_iter().map(|r|json!({"date":r.get("bsop_date"),"price":r.get("stck_prpr"),"upvolume":r.get("new_stcn"),"dnvolume":r.get("rdmp_stcn"),"tovolume":r.get("rmnd_stcn"),"tovoldif":r.get("prdy_rmnd_vrss"),"tovalue":null,"raw":r})).collect();
    Ok(Json(
        json!({"source":"kis","short_sale_tr":"FHPST04830000","loan_tr":"HHPST074500C0","code":code,"from":from,"to":to,"short_sale_rows":short_rows,"loan_rows":loan_rows,
      "short_sale_error":short.err().map(|e|e.1.0),"loan_error":loan.err().map(|e|e.1.0),"unavailable_reason":"한투 명세에 ssts_tr_pbmn·avrg_prc·rmnd_amt 단위 표기가 없어 금액·평균가격은 null; 원문 raw 보존; one API page per leg"}),
    ))
}

#[derive(Debug, Deserialize)]
pub(crate) struct LsDomesticFutureQuery {
    /// LS master(t9943)에 실제로 존재하는 8자리 종목코드. 없으면 master 첫 근월물.
    contract: Option<String>,
}

/// SPLIT-P3E KIS stock information; legacy route/function name retained for existing consumers.
pub(crate) async fn ls_domestic_future_summary(
    State(state): State<Arc<EngineState>>,
    Query(q): Query<LsDomesticFutureQuery>,
) -> Result<Json<Value>, LsApiError> {
    let board_result = wts_kis(
        &state,
        "FHPIF05030200",
        &[
            ("FID_COND_MRKT_DIV_CODE", "F"),
            ("FID_COND_SCR_DIV_CODE", "20503"),
            ("FID_COND_MRKT_CLS_CODE", ""),
        ],
    )
    .await;
    let master_rows = value_rows(
        board_result
            .as_ref()
            .ok()
            .and_then(|v| v.get("output").or_else(|| v.get("output1"))),
    );
    let master = if let Some(contract) = q.contract.as_deref().filter(|v| !v.is_empty()) {
        master_rows
            .iter()
            .find(|r| value_text(r, "futs_shrn_iscd") == contract)
    } else {
        master_rows
            .iter()
            .filter(|r| {
                !value_text(r, "futs_shrn_iscd").is_empty()
                    && value_f64(Some(r), "hts_rmnn_dynu").is_some_and(|n| n >= 0.0)
            })
            .min_by(|a, b| {
                value_f64(Some(a), "hts_rmnn_dynu")
                    .partial_cmp(&value_f64(Some(b), "hts_rmnn_dynu"))
                    .unwrap_or(std::cmp::Ordering::Equal)
            })
    };
    let contract = q
        .contract
        .as_deref()
        .filter(|v| !v.is_empty())
        .unwrap_or_else(|| {
            master
                .map(|r| value_text(r, "futs_shrn_iscd"))
                .unwrap_or("")
        });
    if contract.is_empty() {
        return Ok(Json(
            json!({"source":"kis","quote":null,"unsupported":true,"unavailable_reason":"KIS board has no active contract with remaining days"}),
        ));
    }
    if !contract.bytes().all(|b| b.is_ascii_alphanumeric()) || contract.len() > 9 {
        return Err(wts_bad_input("invalid futures contract"));
    }
    let asking = wts_kis(
        &state,
        "FHMIF10010000",
        &[
            ("FID_COND_MRKT_DIV_CODE", "F"),
            ("FID_INPUT_ISCD", contract),
        ],
    )
    .await;
    let payload = wts_kis(
        &state,
        "FHMIF10000000",
        &[
            ("FID_COND_MRKT_DIV_CODE", "F"),
            ("FID_INPUT_ISCD", contract),
        ],
    )
    .await?;
    let block = payload.get("output1");
    let orderbook = asking
        .as_ref()
        .ok()
        .and_then(|v| v.get("output2"))
        .and_then(|v| value_rows(Some(v)).into_iter().next())
        .map(|raw| {
            let mut normalized = json!({"raw":raw});
            for level in 1..=5 {
                for (key, field) in [
                    ("bidho", "futs_bidp"),
                    ("offerho", "futs_askp"),
                    ("bidrem", "bidp_rsqn"),
                    ("offerrem", "askp_rsqn"),
                ] {
                    normalized[format!("{key}{level}")] =
                        json!(value_f64(Some(&raw), &format!("{field}{level}")));
                }
            }
            normalized
        });
    let master = master.map(|r| {
        let mut v = r.clone();
        v["shcode"] = r["futs_shrn_iscd"].clone();
        v["hname"] = r["hts_kor_isnm"].clone();
        v
    });
    Ok(Json(
        json!({"source":"kis","quote_tr":"FHMIF10000000","contract":contract,"master_tr":"FHPIF05030200","master_error":board_result.as_ref().err().map(|e|&e.1.0),"master":master,"quote":{
      "hname":block.and_then(|b|b.get("hts_kor_isnm")),"price":value_f64(block,"futs_prpr"),"change":kis_signed_change(block,"futs_prdy_vrss"),"diff":value_f64(block,"futs_prdy_ctrt"),"volume":value_f64(block,"acml_vol"),"open":value_f64(block,"futs_oprc"),"high":value_f64(block,"futs_hgpr"),"low":value_f64(block,"futs_lwpr"),"basis":value_f64(block,"basis"),"open_interest":value_f64(block,"hts_otst_stpl_qty"),"mgjv":value_f64(block,"hts_otst_stpl_qty"),"mgjvdiff":value_f64(block,"otst_stpl_qty_icdc"),"kospijisu":value_f64(block,"kospi200_nmix")},"orderbook_tr":"FHMIF10010000","orderbook":orderbook,"orderbook_error":asking.as_ref().err().map(|e|&e.1.0),"open_interest":{"summary":{"open_interest":value_f64(block,"hts_otst_stpl_qty"),"openyak":value_f64(block,"hts_otst_stpl_qty")},"rows":[]},"unsupported_fields":{"open_interest.rows":"한투 원천 없음: FHKIF03020100 output2 contains date/OHLCV only; OI is current output1 summary"}}),
    ))
}

#[derive(Debug, Deserialize)]
pub(crate) struct LsOverseasFutureQuery {
    /// 분기 월물 계산 결과. o3101 master에 실제 존재할 때만 허용한다.
    contract: Option<String>,
}

/// GET /api/ls/overseas-future-proxy/:product — NQ/ES o3101+o3105+o3106.
pub(crate) async fn ls_overseas_future_proxy(
    State(state): State<Arc<EngineState>>,
    Path(product): Path<String>,
    Query(q): Query<LsOverseasFutureQuery>,
) -> Result<Json<Value>, LsApiError> {
    let ls = ls_or_unavailable(&state)?;
    let product = product.trim().to_ascii_uppercase();
    if product != "NQ" && product != "ES" {
        return Err((
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "product must be NQ or ES" })),
        ));
    }
    let master = ls
        .fetch_overseas_future_master()
        .await
        .map_err(ls_upstream_error)?;
    let rows = value_rows(master.payload.get("o3101OutBlock"));
    let requested = q
        .contract
        .as_deref()
        .map(str::trim)
        .filter(|v| !v.is_empty());
    let product_rows = rows
        .iter()
        .filter(|row| {
            value_text(row, "BscGdsCd").eq_ignore_ascii_case(&product)
                || value_text(row, "Symbol")
                    .to_ascii_uppercase()
                    .starts_with(&product)
        })
        .collect::<Vec<_>>();
    let o3101_diagnostic = o3101_diagnostic(&rows, &product, master.pages);
    let selected = product_rows
        .iter()
        .copied()
        .find(|row| {
            requested.is_some_and(|code| value_text(row, "Symbol").eq_ignore_ascii_case(code))
        })
        .or_else(|| {
            if requested.is_none() {
                product_rows
                    .iter()
                    .copied()
                    .min_by_key(|row| value_u64(row, "SeqNo").unwrap_or(u64::MAX))
            } else {
                None
            }
        })
        .ok_or_else(|| {
            (
                StatusCode::SERVICE_UNAVAILABLE,
                Json(json!({
                    "error": "LS o3101 has no matching active proxy contract",
                    "product": product,
                    "requested_contract": requested,
                    "o3101_diagnostic": o3101_diagnostic,
                })),
            )
        })?;
    let contract = value_text(selected, "Symbol").to_string();
    let (quote, orderbook) = tokio::join!(
        ls.fetch_overseas_future_quote(&contract),
        ls.fetch_overseas_future_orderbook(&contract),
    );
    let quote = quote.map_err(ls_upstream_error)?;
    let orderbook = orderbook.map_err(ls_upstream_error)?;
    Ok(Json(json!({
        "source": "ls",
        "master_tr": "o3101",
        "quote_tr": "o3105",
        "orderbook_tr": "o3106",
        "product": product,
        "contract": contract,
        "o3101_diagnostic": o3101_diagnostic,
        "master": selected,
        "quote": quote.get("o3105OutBlock"),
        "orderbook": orderbook.get("o3106OutBlock"),
        "delay_status": "unverified",
    })))
}

#[cfg(test)]
mod tests {
    use super::{
        ls_overseas_exchange_code, nonzero_value_f64, o3101_diagnostic,
        value_f64,
    };
    use serde_json::json;

    #[test]
    fn g3101_exchange_aliases_map_only_to_verified_ls_codes() {
        for alias in [None, Some("NAS"), Some("NASD"), Some("NASDAQ"), Some("82")] {
            assert_eq!(ls_overseas_exchange_code(alias), Some("82"));
        }
        for alias in [
            Some("NYS"),
            Some("NYSE"),
            Some("AMS"),
            Some("AMEX"),
            Some("81"),
        ] {
            assert_eq!(ls_overseas_exchange_code(alias), Some("81"));
        }
        assert_eq!(ls_overseas_exchange_code(Some("BAQ")), None);
        assert_eq!(ls_overseas_exchange_code(Some("guess")), None);
    }

    #[test]
    fn o3101_diagnostic_counts_response_shape_without_raw_rows() {
        let rows = vec![
            json!({"Symbol":"NQU26", "BscGdsCd":"NQ", "ExchCd":"CME"}),
            json!({"Symbol":"ESU26", "BscGdsCd":"ES", "ExchCd":"CME"}),
            json!({"Symbol":"NQZ26", "BscGdsCd":"NQ", "ExchCd":""}),
        ];
        let diagnostic = o3101_diagnostic(&rows, "NQ", 3);
        assert_eq!(diagnostic["request_gubun"], "");
        assert_eq!(diagnostic["response"]["page_count"], 3);
        assert_eq!(diagnostic["response"]["row_count"], 3);
        assert_eq!(diagnostic["response"]["matching_product_row_count"], 2);
        assert_eq!(diagnostic["response"]["exch_cd_counts"]["CME"], 2);
        assert_eq!(diagnostic["response"]["bsc_gds_cd_counts"]["NQ"], 2);
        assert_eq!(diagnostic["response"]["missing_exch_cd_rows"], 1);
        assert!(diagnostic.get("rows").is_none());
    }

    #[test]
    fn t3320_zero_ratio_falls_back_without_discarding_negative_values() {
        let empty_financial = json!({"per": "0", "pbr": 0});
        let quote = json!({"per": "52.25", "pbrx": "5.92"});
        let per = nonzero_value_f64(Some(&empty_financial), "per")
            .or_else(|| value_f64(Some(&quote), "per"));
        let pbr = nonzero_value_f64(Some(&empty_financial), "pbr")
            .or_else(|| value_f64(Some(&quote), "pbrx"));
        assert_eq!(per, Some(52.25));
        assert_eq!(pbr, Some(5.92));

        let loss_making = json!({"per": "-3.5"});
        assert_eq!(nonzero_value_f64(Some(&loss_making), "per"), Some(-3.5));
    }

}

// SPLIT-P3E: use the gateway's existing KIS owner and internal URL; no credentials in core requests.
fn wts_kis(
    state: &EngineState,
    tr: &str,
    params: &[(&str, &str)],
) -> impl std::future::Future<Output = Result<Value, LsApiError>> {
    wts_kis_cont(state, tr, params, "")
}
fn wts_kis_cont(
    state: &EngineState,
    tr: &str,
    params: &[(&str, &str)],
    cont: &str,
) -> impl std::future::Future<Output = Result<Value, LsApiError>> {
    let request = state
        .http
        .get(format!(
            "{}/internal/wts-stock-info/{tr}",
            state.gateway_internal_url.trim_end_matches('/')
        ))
        .query(params)
        .header("tr_cont", cont);
    async move {
        let response = request
            .send()
            .await
            .map_err(|e| wts_bad_upstream(&e.to_string()))?;
        let status = response.status();
        let cont = response
            .headers()
            .get("tr_cont")
            .and_then(|v| v.to_str().ok())
            .unwrap_or("")
            .to_owned();
        let mut payload: Value = response
            .json()
            .await
            .map_err(|e| wts_bad_upstream(&e.to_string()))?;
        if !status.is_success() || payload.get("rt_cd").and_then(Value::as_str) != Some("0") {
            return Err(wts_bad_upstream(
                payload
                    .get("msg1")
                    .and_then(Value::as_str)
                    .unwrap_or("KIS stock-info request failed"),
            ));
        }
        payload["_tr_cont"] = json!(cont);
        Ok(payload)
    }
}
fn wts_bad_input(message: &str) -> LsApiError {
    (StatusCode::BAD_REQUEST, Json(json!({"error":message})))
}
fn wts_bad_upstream(message: &str) -> LsApiError {
    (StatusCode::BAD_GATEWAY, Json(json!({"error":message})))
}
fn kis_axis(exchange: &str) -> &str {
    match exchange {
        "N" => "NX",
        "U" => "UN",
        _ => "J",
    }
}
fn kis_index_code(upcode: &str) -> Result<String, LsApiError> {
    if upcode.len() == 4 && upcode.bytes().all(|b| b.is_ascii_digit()) {
        return Ok(upcode.into());
    }
    match upcode {
        "001" => Ok("0001".into()),
        "301" => Ok("1001".into()),
        "101" => Ok("2001".into()),
        _ => Err(wts_bad_input(
            "unmapped LS category; use the official four-digit KIS catalog code",
        )),
    }
}
fn ls_index_code(code: &str) -> String {
    match code {
        "0001" => "001".into(),
        "1001" => "301".into(),
        "2001" => "101".into(),
        _ => code.into(),
    }
}
fn kis_signed_change(block: Option<&Value>, key: &str) -> Option<f64> {
    value_f64(block, key).map(|v| {
        if matches!(
            block
                .and_then(|b| b.get("prdy_vrss_sign"))
                .and_then(Value::as_str),
            Some("4" | "5")
        ) {
            -v.abs()
        } else {
            v
        }
    })
}
fn kis_fundamental_fields(block: Option<&Value>) -> Value {
    let ownership = match (
        value_f64(block, "frgn_hldn_qty"),
        value_f64(block, "lstn_stcn"),
    ) {
        (Some(held), Some(total)) if total > 0.0 => Some(held / total * 100.0),
        _ => None,
    };
    json!({"w52_high":value_f64(block,"w52_hgpr"),"w52_low":value_f64(block,"w52_lwpr"),"w52_high_date":block.and_then(|b|b.get("w52_hgpr_date")),"w52_low_date":block.and_then(|b|b.get("w52_lwpr_date")),"market_cap":value_f64(block,"hts_avls").map(|v|v*100_000_000.0),"foreign_ownership":ownership,"per":value_f64(block,"per"),"pbr":value_f64(block,"pbr"),"eps":value_f64(block,"eps"),"bps":value_f64(block,"bps"),"credit_ratio":value_f64(block,"whol_loan_rmnd_rate")})
}
fn kis_investors(row: &Value, unit: &str) -> Value {
    kis_investors_side(row, unit, "net")
}
fn kis_investors_side(row: &Value, unit: &str, side: &str) -> Value {
    let mut result = serde_json::Map::new();
    for (key, prefix) in [
        ("individual", "prsn"),
        ("foreign_total", "frgn"),
        ("institution_total", "orgn"),
        ("securities", "scrt"),
        ("invest_trust", "ivtr"),
        ("private_fund", "pe_fund"),
        ("bank", "bank"),
        ("insurance", "insu"),
        ("merchant_bank", "mrbn"),
        ("pension_fund", "fund"),
        ("other_corp", "etc_corp"),
        ("state_org", "etc_orgt"),
        ("other_total", "etc"),
        ("foreign_registered", "frgn_reg"),
        ("foreign_unregistered", "frgn_nreg"),
    ] {
        let field = if side != "net" {
            if matches!(prefix, "frgn_reg" | "frgn_nreg") {
                format!(
                    "{prefix}_{}_{}",
                    if side == "buy" { "bidp" } else { "askp" },
                    if unit == "volume" { "qty" } else { "pbmn" }
                )
            } else {
                format!(
                    "{prefix}_{}_{}",
                    if side == "buy" { "shnu" } else { "seln" },
                    if unit == "volume" { "vol" } else { "tr_pbmn" }
                )
            }
        } else if unit == "volume" {
            format!(
                "{prefix}_ntby_{}",
                if matches!(prefix, "pe_fund" | "etc_corp" | "etc_orgt") {
                    "vol"
                } else {
                    "qty"
                }
            )
        } else {
            format!(
                "{prefix}_ntby_{}",
                if matches!(prefix, "frgn_reg" | "frgn_nreg") {
                    "pbmn"
                } else {
                    "tr_pbmn"
                }
            )
        };
        result.insert(key.into(), json!(value_f64(Some(row), &field)));
    }
    Value::Object(result)
}

async fn kis_period_members(
    state: &EngineState,
    code: &str,
    exchange: &str,
    from: &str,
    to: &str,
    foreign_only: bool,
) -> Result<Value, LsApiError> {
    use base64::Engine;
    let master = wts_kis(state, "MEMCODE", &[]).await?;
    let bytes = base64::engine::general_purpose::STANDARD
        .decode(value_text(&master, "master_bytes"))
        .map_err(|_| wts_bad_upstream("invalid KIS member master"))?;
    let (text, _, invalid) = encoding_rs::EUC_KR.decode(&bytes);
    if invalid {
        return Err(wts_bad_upstream("invalid CP949 KIS member master"));
    }
    let mut members = Vec::new();
    let (mut foreign_buy, mut foreign_sell, mut total_buy, mut total_sell) =
        (Some(0.0), Some(0.0), Some(0.0), Some(0.0));
    let mut member_count = 0;
    for line in text.lines().map(str::trim_end).filter(|s| !s.is_empty()) {
        if line.len() < 7
            || !line.as_bytes()[..5].iter().all(u8::is_ascii_digit)
            || !matches!(line.as_bytes().last(), Some(b'0' | b'1'))
        {
            return Err(wts_bad_upstream("unrecognized KIS member master row"));
        }
        member_count += 1;
        let id = &line[..5];
        let name = line[5..line.len() - 1].trim();
        let foreign = line.ends_with('1');
        let mut cursor = to.to_owned();
        let mut daily = BTreeMap::new();
        let mut complete = false;
        for _ in 0..64 {
            let payload = wts_kis(
                state,
                "FHPST04540000",
                &[
                    ("FID_COND_MRKT_DIV_CODE", kis_axis(exchange)),
                    ("FID_INPUT_ISCD", code),
                    ("FID_INPUT_ISCD_2", id),
                    ("FID_INPUT_DATE_1", from),
                    ("FID_INPUT_DATE_2", &cursor),
                    ("FID_SCTN_CLS_CODE", ""),
                ],
            )
            .await?;
            let page = value_rows(payload.get("output"));
            if page.is_empty() {
                complete = true;
                break;
            }
            let oldest = page
                .iter()
                .filter_map(|r| {
                    chrono::NaiveDate::parse_from_str(value_text(r, "stck_bsop_date"), "%Y%m%d")
                        .ok()
                })
                .min();
            for row in page {
                let date = value_text(&row, "stck_bsop_date");
                if date >= from && date <= to {
                    daily.insert(date.to_owned(), row);
                }
            }
            let Some(oldest) = oldest else {
                break;
            };
            if oldest.format("%Y%m%d").to_string().as_str() <= from {
                complete = true;
                break;
            }
            let Some(previous) = oldest.pred_opt() else {
                break;
            };
            let next = previous.format("%Y%m%d").to_string();
            if next >= cursor {
                break;
            }
            cursor = next;
        }
        if !complete {
            return Err(wts_bad_upstream(
                "KIS member history incomplete; period rankings cannot be inferred",
            ));
        }
        if daily.is_empty() {
            continue;
        }
        let sum = |field: &str| {
            daily
                .values()
                .try_fold(0.0, |a, r| value_f64(Some(r), field).map(|b| a + b))
        };
        let buy = sum("total_shnu_qty");
        let sell = sum("total_seln_qty");
        total_buy = total_buy.zip(buy).map(|(a, b)| a + b);
        total_sell = total_sell.zip(sell).map(|(a, b)| a + b);
        if foreign {
            foreign_buy = foreign_buy.zip(buy).map(|(a, b)| a + b);
            foreign_sell = foreign_sell.zip(sell).map(|(a, b)| a + b);
        }
        if !foreign_only || foreign {
            members.push(json!({"member_code":id,"member_name":name,"buy":buy,"sell":sell,"is_foreign":foreign}));
        }
    }
    if member_count == 0 {
        return Err(wts_bad_upstream("empty KIS member master"));
    }
    let mut ranked = Vec::new();
    for (side, total) in [("buy", total_buy), ("sell", total_sell)] {
        if members.iter().any(|r| r[side].is_null()) {
            return Err(wts_bad_upstream(
                "KIS member quantity missing; ranking unavailable",
            ));
        }
        members.sort_by(|a, b| {
            b[side]
                .as_f64()
                .partial_cmp(&a[side].as_f64())
                .unwrap_or(std::cmp::Ordering::Equal)
        });
        for r in members.iter().take(5) {
            ranked.push(json!({"member_code":r["member_code"],"member_name":r["member_name"],"is_foreign":r["is_foreign"],"side":side,
                "buy_volume":if side=="buy" {r[side].as_f64()} else {None},"sell_volume":if side=="sell" {r[side].as_f64()} else {None},
                "weight_pct":r[side].as_f64().zip(total).filter(|(_,t)|*t>0.0).map(|(n,t)|n/t*100.0)}));
        }
    }
    Ok(
        json!({"source":"kis","tr":"FHPST04540000","master_source":"KIS memcode.mst","code":code,"exchange":exchange,"from":from,"to":to,
        "foreign_only":foreign_only,"snapshot_scope":"period sum from daily member quantities","members":ranked,"count":ranked.len(),
        "foreign_buy_total":foreign_buy,"foreign_sell_total":foreign_sell,
        "foreign_buy_ratio":foreign_buy.zip(total_buy).filter(|(_,t)|*t>0.0).map(|(n,t)|n/t*100.0),
        "foreign_sell_ratio":foreign_sell.zip(total_sell).filter(|(_,t)|*t>0.0).map(|(n,t)|n/t*100.0),
        "unavailable_reason":"한투 회원사별 일별 수량 합계; 순위 반대편 수량은 null 유지"}),
    )
}

// SPLIT-P3E2: the same mutex + source-tagged JSON + atomic rename pattern as
// the 0403 recorder, scoped to this existing stock-info handler. Never read LS CSVs.
static KIS_INVESTOR_HISTORY_LOCK: tokio::sync::Mutex<()> = tokio::sync::Mutex::const_new(());
async fn kis_stock_investor_history(
    state: &EngineState,
    code: &str,
    exchange: &str,
    from: &str,
    to: &str,
) -> Result<(Vec<Value>, usize, bool, Option<String>), LsApiError> {
    let _guard = KIS_INVESTOR_HISTORY_LOCK.lock().await;
    let path = std::path::Path::new(&state.data_root)
        .join("wts-stock-info/kis-investor-daily")
        .join(exchange)
        .join(format!("{code}.json"));
    let cached: Value = std::fs::read(&path)
        .ok()
        .and_then(|b| serde_json::from_slice(&b).ok())
        .filter(|v: &Value| {
            v["source"] == "kis"
                && v["tr"] == "FHPTJ04160001"
                && v["code"] == code
                && v["exchange"] == exchange
        })
        .unwrap_or(Value::Null);
    let mut saved: BTreeMap<String, Value> = value_rows(cached.get("rows"))
        .into_iter()
        .map(|r| (value_text(&r, "stck_bsop_date").to_owned(), r))
        .collect();
    let mut current = BTreeMap::new();
    let (mut pages, mut complete, mut cont) = (0, false, "");
    for _ in 0..64 {
        let result = wts_kis_cont(
            state,
            "FHPTJ04160001",
            &[
                ("FID_COND_MRKT_DIV_CODE", kis_axis(exchange)),
                ("FID_INPUT_ISCD", code),
                ("FID_INPUT_DATE_1", to),
                ("FID_ORG_ADJ_PRC", ""),
                ("FID_ETC_CLS_CODE", "1"),
            ],
            cont,
        )
        .await;
        let payload = match result {
            Ok(v) => v,
            Err(e) if pages == 0 => return Err(e),
            Err(_) => break,
        };
        pages += 1;
        let before = current.len();
        for row in value_rows(payload.get("output2")) {
            let date = value_text(&row, "stck_bsop_date");
            if chrono::NaiveDate::parse_from_str(date, "%Y%m%d").is_ok() {
                current.insert(date.to_owned(), row);
            }
        }
        let oldest = current.keys().next().map(String::as_str).unwrap_or("");
        let cached_overlap = cached["complete"] == true
            && value_text(&cached, "from") <= from
            && value_text(&cached, "to") <= to
            && !oldest.is_empty()
            && oldest <= value_text(&cached, "to");
        if !matches!(value_text(&payload, "_tr_cont"), "M" | "F")
            || (!oldest.is_empty() && oldest <= from)
            || cached_overlap
        {
            complete = true;
            break;
        }
        if current.len() == before {
            break;
        }
        cont = "N";
    }
    let cache_used = cached["complete"] == true
        && value_text(&cached, "from") <= from
        && value_text(&cached, "to") <= to
        && current
            .keys()
            .next()
            .is_some_and(|d| d.as_str() <= value_text(&cached, "to"));
    // Old pages are usable only when the prior complete range overlaps the freshly fetched prefix.
    let mut returned = if cache_used {
        saved.clone()
    } else {
        BTreeMap::new()
    };
    returned.extend(current.clone());
    saved.extend(current);
    let file = json!({"source":"kis","tr":"FHPTJ04160001","code":code,"exchange":exchange,
        "from":if cache_used {value_text(&cached,"from")} else {from},"to":to,"complete":complete,
        "rows":saved.into_values().collect::<Vec<_>>()});
    let cache_error = (|| -> std::io::Result<()> {
        std::fs::create_dir_all(path.parent().unwrap())?;
        let temp = path.with_extension("json.tmp");
        std::fs::write(&temp, serde_json::to_vec(&file)?)?;
        std::fs::rename(temp, &path)
    })()
    .err()
    .map(|e| e.to_string());
    Ok((
        returned.into_values().collect(),
        pages,
        complete,
        cache_error,
    ))
}

/// KIS `FHPTJ04160001` raw rows → ascending, de-duplicated investor-flow rows.
/// Amounts are million KRW (`*_ntby_tr_pbmn`), quantities shares (`*_ntby_qty`).
/// A row missing any of the six numbers is dropped, never zero-filled.
pub(crate) fn parse_kis_investor_flow_rows(
    rows: &[Value],
) -> Vec<crate::graph_runtime::model::RuntimeInvestorFlowRow> {
    let mut by_date = BTreeMap::new();
    for row in rows {
        let date = value_text(row, "stck_bsop_date");
        if chrono::NaiveDate::parse_from_str(date, "%Y%m%d").is_err() {
            continue;
        }
        let get = |key: &str| value_f64(Some(row), key).filter(|v| v.is_finite());
        let (Some(fv), Some(fq), Some(iv), Some(iq), Some(rv), Some(rq)) = (
            get("frgn_ntby_tr_pbmn"),
            get("frgn_ntby_qty"),
            get("orgn_ntby_tr_pbmn"),
            get("orgn_ntby_qty"),
            get("prsn_ntby_tr_pbmn"),
            get("prsn_ntby_qty"),
        ) else {
            continue;
        };
        by_date.insert(
            date.to_owned(),
            crate::graph_runtime::model::RuntimeInvestorFlowRow {
                date: date.to_owned(),
                foreign_value: fv,
                foreign_qty: fq,
                inst_value: iv,
                inst_qty: iq,
                retail_value: rv,
                retail_qty: rq,
            },
        );
    }
    by_date.into_values().collect()
}

/// Read-only local cache reader for the live watch-bot chart indicator lines.
/// No broker call is made; missing or invalid cache files return `None`.
pub(crate) fn read_cached_watch_bot_investor_flow(
    data_root: &str,
    code: &str,
    exchange: &str,
) -> Option<Vec<crate::graph_runtime::model::RuntimeInvestorFlowRow>> {
    let path = std::path::Path::new(data_root)
        .join("wts-stock-info/kis-investor-daily")
        .join(exchange)
        .join(format!("{code}.json"));
    let cached: Value = std::fs::read(&path)
        .ok()
        .and_then(|bytes| serde_json::from_slice(&bytes).ok())
        .filter(|value: &Value| {
            value["source"] == "kis"
                && value["tr"] == "FHPTJ04160001"
                && value["code"] == code
                && value["exchange"] == exchange
        })?;
    let rows = parse_kis_investor_flow_rows(&value_rows(cached.get("rows")));
    (!rows.is_empty()).then_some(rows)
}

/// Watch-bot read of the KR daily investor flow through the existing KIS
/// `FHPTJ04160001` history (and its `kis-investor-daily` cache). No LS CSV.
pub(crate) async fn load_watch_bot_investor_flow(
    state: &EngineState,
    code: &str,
    exchange: &str,
    from: &str,
    to: &str,
) -> Result<Vec<crate::graph_runtime::model::RuntimeInvestorFlowRow>, String> {
    let (raw, _pages, _complete, _cache_error) =
        kis_stock_investor_history(state, code, exchange, from, to)
            .await
            .map_err(|(status, _)| {
                format!("INVESTOR_FLOW_UNAVAILABLE: {code}의 KIS 일별 투자자 수급(FHPTJ04160001) 조회에 실패했습니다(HTTP {status}).")
            })?;
    Ok(parse_kis_investor_flow_rows(&raw))
}

// 0404 explicitly forbids tr_cont; request the day before the oldest returned date.
async fn kis_market_investor_history(
    state: &EngineState,
    code: &str,
    from: &str,
    to: &str,
) -> Result<(Vec<Value>, bool), LsApiError> {
    let mut cursor = to.to_owned();
    let mut rows = BTreeMap::new();
    let mut complete = false;
    for _ in 0..64 {
        let payload = wts_kis(
            state,
            "FHPTJ04040000",
            &[
                ("FID_COND_MRKT_DIV_CODE", "U"),
                ("FID_INPUT_ISCD", code),
                ("FID_INPUT_DATE_1", &cursor),
                (
                    "FID_INPUT_ISCD_1",
                    if code.starts_with('1') { "KSQ" } else { "KSP" },
                ),
                ("FID_INPUT_DATE_2", &cursor),
                ("FID_INPUT_ISCD_2", code),
            ],
        )
        .await?;
        let page = value_rows(payload.get("output"));
        if page.is_empty() {
            complete = true;
            break;
        }
        let oldest = page
            .iter()
            .filter_map(|r| {
                chrono::NaiveDate::parse_from_str(value_text(r, "stck_bsop_date"), "%Y%m%d").ok()
            })
            .min();
        for row in page {
            let date = value_text(&row, "stck_bsop_date");
            if date >= from && date <= to {
                rows.insert(date.to_owned(), row);
            }
        }
        let Some(oldest) = oldest else {
            break;
        };
        if oldest.format("%Y%m%d").to_string().as_str() <= from {
            complete = true;
            break;
        }
        let Some(previous) = oldest.pred_opt() else {
            break;
        };
        let next = previous.format("%Y%m%d").to_string();
        if next >= cursor {
            break;
        }
        cursor = next;
    }
    Ok((rows.into_values().collect(), complete))
}
fn kis_period_key(date: &str, period: &str) -> String {
    let Ok(day) = chrono::NaiveDate::parse_from_str(date, "%Y%m%d") else {
        return date.into();
    };
    day.format(match period {
        "W" => "%G%V",
        "M" => "%Y%m",
        _ => "%Y%m%d",
    })
    .to_string()
}
// Missing operands propagate null: neither a period total nor a cumulative prefix
// silently treats provider blanks as zero. Index prices are period-end snapshots.
fn kis_investor_period(mut rows: Vec<Value>, period: &str) -> Vec<Value> {
    rows.sort_by(|a, b| value_text(a, "date").cmp(value_text(b, "date")));
    let mut grouped: Vec<Value> = Vec::new();
    for row in rows {
        if grouped.last().is_some_and(|last| {
            kis_period_key(value_text(last, "date"), period)
                == kis_period_key(value_text(&row, "date"), period)
        }) {
            let mut total = row.clone();
            for field in ["amount", "volume"] {
                if let Some(values) = total[field].as_object_mut() {
                    for (key, value) in values {
                        *value = json!(value
                            .as_f64()
                            .zip(grouped.last().unwrap()[field][key].as_f64())
                            .map(|(a, b)| a + b));
                    }
                }
            }
            // Period index change = last index - the index preceding its first day.
            let first = grouped.last().unwrap();
            let previous = first["index_value"]
                .as_f64()
                .zip(first["change"].as_f64())
                .map(|(p, c)| p - c);
            total["change"] = json!(total["index_value"]
                .as_f64()
                .zip(previous)
                .map(|(p, prev)| p - prev));
            total["diff_pct"] = json!(total["change"]
                .as_f64()
                .zip(previous)
                .filter(|(_, prev)| *prev != 0.0)
                .map(|(c, prev)| c / prev * 100.0));
            *grouped.last_mut().unwrap() = total;
        } else {
            grouped.push(row);
        }
    }
    grouped
}
fn kis_cumulative(rows: &mut [Value], fields: &[&str]) {
    let mut sums: BTreeMap<(String, String), Option<f64>> = BTreeMap::new();
    for row in rows {
        for field in fields {
            if let Some(values) = row[*field].as_object_mut() {
                for (key, value) in values {
                    let prior = sums
                        .entry((field.to_string(), key.clone()))
                        .or_insert(Some(0.0));
                    *prior = prior.zip(value.as_f64()).map(|(a, b)| a + b);
                    *value = json!(*prior);
                }
            }
        }
    }
}

#[cfg(test)]
mod p3e_tests {
    #[test]
    fn p3e2_investor_sides_periods_and_null_prefixes() {
        let row = json!({"frgn_shnu_vol":"15","frgn_seln_vol":"7","frgn_shnu_tr_pbmn":"1.5","frgn_reg_bidp_qty":"13","frgn_nreg_askp_pbmn":"0.2","fund_seln_vol":"8"});
        assert_eq!(
            kis_investors_side(&row, "volume", "buy")["foreign_total"],
            15.0
        );
        assert_eq!(
            kis_investors_side(&row, "value", "buy")["foreign_total"],
            1.5
        );
        assert_eq!(
            kis_investors_side(&row, "volume", "buy")["foreign_registered"],
            13.0
        );
        assert_eq!(
            kis_investors_side(&row, "value", "sell")["foreign_unregistered"],
            0.2
        );
        assert_eq!(
            kis_investors_side(&row, "volume", "sell")["pension_fund"],
            8.0
        );
        let daily = vec![
            json!({"date":"20260102","index_value":100.0,"change":2.0,"amount":{"foreign_total":1.0,"individual":null},"volume":{"foreign_total":10.0}}),
            json!({"date":"20260105","index_value":104.0,"change":4.0,"amount":{"foreign_total":2.0,"individual":3.0},"volume":{"foreign_total":20.0}}),
            json!({"date":"20260106","index_value":103.0,"change":-1.0,"amount":{"foreign_total":3.0,"individual":4.0},"volume":{"foreign_total":30.0}}),
        ];
        let weekly = kis_investor_period(daily.clone(), "W");
        assert_eq!(weekly.len(), 2);
        assert_eq!(weekly[1]["amount"]["foreign_total"], 5.0);
        assert_eq!(weekly[1]["change"], 3.0);
        let monthly = kis_investor_period(daily.clone(), "M");
        assert_eq!(monthly[0]["amount"]["foreign_total"], 6.0);
        assert_eq!(monthly[0]["volume"]["foreign_total"], 60.0);
        assert_eq!(monthly[0]["change"], 5.0);
        assert!(monthly[0]["amount"]["individual"].is_null());
        let mut cumulative = daily;
        kis_cumulative(&mut cumulative, &["amount", "volume"]);
        assert_eq!(cumulative[2]["amount"]["foreign_total"], 6.0);
        assert!(cumulative[2]["amount"]["individual"].is_null());
    }
    #[tokio::test]
    async fn p3e2_continuation_disk_history_and_recovered_surfaces() {
        let calls = Arc::new(Mutex::new(Vec::new()));
        let seen = calls.clone();
        let app=axum::Router::new().route("/internal/wts-stock-info/:tr",axum::routing::get(move |Path(tr):Path<String>,Query(q):Query<std::collections::HashMap<String,String>>,headers:axum::http::HeaderMap| {
            let seen=seen.clone();async move {
                let cont=headers.get("tr_cont").and_then(|v|v.to_str().ok()).unwrap_or("");
                seen.lock().unwrap().push((tr.clone(),q.clone(),cont.to_owned()));
                let data=match tr.as_str() {
                    "FHPTJ04160001"=>json!({"output2":[{"stck_bsop_date":if cont=="N" {"20230102"} else {"20261002"},"frgn_ntby_qty":"7","frgn_shnu_vol":"15","frgn_seln_vol":"8","frgn_ntby_tr_pbmn":"1.5"}]}),
                    "FHPTJ04040000"=>json!({"output":[{"stck_bsop_date":"20261002","bstp_nmix_prpr":"103","bstp_nmix_prdy_vrss":"3","frgn_ntby_qty":"7","orgn_ntby_qty":"8"}]}),
                    "FHPTJ04400000"=>json!({"output":[{"mksc_shrn_iscd":"005930","prdy_vrss_sign":"5","prdy_vrss":"2","prdy_ctrt":"-1","frgn_ntby_tr_pbmn":"1.5"}]}),
                    "FHKST01010100"=>json!({"output":{"acml_tr_pbmn":"9000000"}}),
                    "FHPUP02100000"=>json!({"output":{"bstp_nmix_prpr":"100","bstp_nmix_prdy_vrss":"2","prdy_vrss_sign":"5"}}),
                    "FHKUP03500100"=>json!({"output2":[{"stck_bsop_date":"20261002"}]}),
                    "FHPIF05030200"=>json!({"output":[{"futs_shrn_iscd":"101Z12","hts_rmnn_dynu":"70"},{"futs_shrn_iscd":"101Z09","hts_rmnn_dynu":"-2"},{"futs_shrn_iscd":"101Z10","hts_rmnn_dynu":"20"}]}),
                    "FHMIF10010000"=>json!({"output2":{"futs_bidp1":"300","futs_askp1":"301","bidp_rsqn1":"4","askp_rsqn1":"5"}}),
                    "FHMIF10000000"=>json!({"output1":{"hts_otst_stpl_qty":"123"}}),
                    "MEMCODE"=>json!({"master_bytes":base64::Engine::encode(&base64::engine::general_purpose::STANDARD,b"00001Local0\n00002Foreign1\n00003OtherForeign1\n")}),
                    "FHPST04540000"=>{let buy=match q["FID_INPUT_ISCD_2"].as_str() {"00001"=>"100","00002"=>"50",_=>"40"};json!({"output":[{"stck_bsop_date":"20261002","total_shnu_qty":buy,"total_seln_qty":"20"},{"stck_bsop_date":"20261001","total_shnu_qty":buy,"total_seln_qty":"20"}]})},
                    "FHKST01010600"=>json!({"output":[{"shnu_mbcr_no1":"001","total_shnu_qty1":"12","glob_total_shnu_qty":"12","glob_total_seln_qty":"4"}]}),
                    "FHPST04830000"=>json!({"output2":[{"ssts_tr_pbmn":"999","avrg_prc":"123"}]}),
                    "HHPST074500C0"=>json!({"output1":[{"rmnd_stcn":"456","rmnd_amt":"999"}]}),
                    _=>panic!("unexpected TR {tr}")
                };
                let mut body=data;body["rt_cd"]=json!("0");
                ([("tr_cont",if tr=="FHPTJ04160001" && cont.is_empty() {"M"} else {""})],Json(body))
            }
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let test_temp = crate::test_temp::TestTempDir::new("p3e2-history");
        let root = test_temp.path().to_path_buf();
        let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
        let (raw, pages, complete, error) =
            kis_stock_investor_history(&state, "005930", "N", "20200101", "20261002")
                .await
                .unwrap();
        assert_eq!(raw.len(), 2);
        assert_eq!(pages, 2);
        assert!(complete);
        assert!(error.is_none());
        // Reopen state, then reuse the old KIS range after refreshing its overlapping prefix.
        let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
        let (raw, pages, complete, _) =
            kis_stock_investor_history(&state, "005930", "N", "20200101", "20261002")
                .await
                .unwrap();
        assert_eq!(raw.len(), 2);
        assert_eq!(pages, 1);
        assert!(complete);
        let flow = ls_investor_flow(
            State(state.clone()),
            Path("005930".into()),
            Query(LsInvestorFlowQuery {
                from: Some("20200101".into()),
                to: Some("20261002".into()),
                unit: Some("volume".into()),
                side: Some("buy".into()),
                cumulative: Some(true),
                exchange: Some("N".into()),
            }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(flow["rows"][1]["investors"]["foreign_total"], 30.0);
        let daily = ls_investor_trend(
            State(state.clone()),
            Query(LsInvestorTrendQuery {
                market: Some("kospi200".into()),
                period: Some("W".into()),
                from: Some("20261002".into()),
                to: Some("20261002".into()),
                cumulative: Some(true),
                exchange: None,
            }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(daily["market_code"], "2001");
        assert_eq!(daily["market_name"], "코스피200");
        assert_eq!(daily["rows"][0]["change"], 3.0);
        let index = ls_index_trend(
            State(state.clone()),
            Query(LsIndexTrendQuery {
                upcode: None,
                period: None,
                count: None,
                rate: None,
            }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(index["rows"][0]["foreign"], 7.0);
        assert_eq!(index["rows"][0]["institution"], 8.0);
        let rank = ls_investor_ranking(
            State(state.clone()),
            Query(LsInvestorRankingQuery {
                market: None,
                subject: None,
                side: None,
                date: None,
                limit: None,
                venue: None,
            }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(rank["rows"][0]["value"], 9.0);
        assert_eq!(rank["rows"][0]["change"], -2.0);
        assert_eq!(rank["rows"][0]["diff_pct"], -1.0);
        let index = ls_index_quote(State(state.clone()), Path("001".into()))
            .await
            .unwrap()
            .0;
        assert_eq!(index["prev_index"], 102.0);
        let members = ls_members(
            State(state.clone()),
            Path("005930".into()),
            Query(LsMembersQuery {
                from: None,
                to: None,
                foreign_only: None,
                exchange: Some("U".into()),
            }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(members["members"][0]["buy_volume"], 12.0);
        assert!(members["members"][0]["sell_volume"].is_null());
        let short = ls_short_loan(
            State(state.clone()),
            Path("005930".into()),
            Query(LsShortLoanQuery {
                from: None,
                to: None,
            }),
        )
        .await
        .unwrap()
        .0;
        assert!(short["short_sale_rows"][0]["gm_va"].is_null());
        assert!(short["short_sale_rows"][0]["gm_avg"].is_null());
        assert_eq!(short["loan_rows"][0]["tovolume"], "456");
        assert!(short["loan_rows"][0]["tovalue"].is_null());
        let future = ls_domestic_future_summary(
            State(state.clone()),
            Query(LsDomesticFutureQuery { contract: None }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(future["contract"], "101Z10");
        assert_eq!(future["orderbook"]["bidho1"], 300.0);
        assert_eq!(future["orderbook"]["offerrem1"], 5.0);
        assert_eq!(future["open_interest"]["rows"], json!([]));
        let period_members = ls_members(
            State(state.clone()),
            Path("005930".into()),
            Query(LsMembersQuery {
                from: Some("20261001".into()),
                to: Some("20261002".into()),
                foreign_only: None,
                exchange: Some("U".into()),
            }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(period_members["members"][0]["member_code"], "00001");
        assert_eq!(period_members["members"][0]["buy_volume"], 200.0);
        assert_eq!(period_members["foreign_buy_total"], 180.0);
        let foreign_members = ls_members(
            State(state.clone()),
            Path("005930".into()),
            Query(LsMembersQuery {
                from: Some("20261002".into()),
                to: Some("20261002".into()),
                foreign_only: Some(true),
                exchange: Some("U".into()),
            }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(foreign_members["members"][0]["member_code"], "00002");
        assert_eq!(foreign_members["members"][0]["buy_volume"], 50.0);
        assert!(foreign_members["members"]
            .as_array()
            .unwrap()
            .iter()
            .all(|r| r["is_foreign"] == true));
        let calls = calls.lock().unwrap();
        assert!(calls
            .iter()
            .any(|(tr, q, c)| tr == "FHPTJ04160001" && c == "N" && q["FID_ETC_CLS_CODE"] == "1"));
        assert!(calls.iter().any(|(tr, q, _)| tr == "FHPTJ04040000"
            && q["FID_INPUT_ISCD"] == "2001"
            && q["FID_INPUT_ISCD_1"] == "KSP"));
        assert!(calls
            .iter()
            .any(|(tr, q, _)| tr == "FHKST01010600" && q["FID_COND_MRKT_DIV_CODE"] == "UN"));
        assert!(calls
            .iter()
            .any(|(tr, q, _)| tr == "FHPIF05030200" && q["FID_COND_MRKT_CLS_CODE"] == ""));
        server.abort();
    }

    use super::*;
    use std::sync::{
        atomic::{AtomicUsize, Ordering},
        Mutex,
    };
    #[tokio::test]
    async fn p3e_scoped_routes_use_kis_with_zero_ls_calls_and_no_investor_store() {
        let ls_calls = Arc::new(AtomicUsize::new(0));
        let calls = Arc::new(Mutex::new(Vec::new()));
        let counter = ls_calls.clone();
        let seen = calls.clone();
        let today = crate::util::today_kst_yyyymmdd();
        let date = today.clone();
        let app=axum::Router::new().route("/internal/wts-stock-info/:tr",axum::routing::get(move |Path(tr):Path<String>,Query(params):Query<std::collections::HashMap<String,String>>| {
            let seen=seen.clone();let date=date.clone();async move {
                seen.lock().unwrap().push((tr.clone(),params.clone()));
                let output=json!({"w52_hgpr":"80000","per":"-3.5","hts_avls":"2","frgn_hldn_qty":"25","lstn_stcn":"100","bstp_nmix_prpr":"3200","bstp_nmix_prdy_vrss":"2","prdy_vrss_sign":"5","seln_mbcr_no1":"001","seln_mbcr_name1":"member","total_seln_qty1":"10","seln_mbcr_rlim1":"5.1","shnu_mbcr_no1":"002","shnu_mbcr_name1":"buyer","total_shnu_qty1":"12","glob_total_shnu_qty":"12","glob_total_seln_qty":"4"});
                let row=json!({"stck_bsop_date":date,"stck_clpr":"70000","frgn_ntby_tr_pbmn":"-1.25","frgn_ntby_qty":"-2","bstp_cls_code":"0002","hts_kor_isnm":"대형주"});
                Json(json!({"rt_cd":"0","output":if tr=="FHPIF05030200" {json!([{"futs_shrn_iscd":"101S09","hts_rmnn_dynu":"20"}])} else if tr=="FHPTJ04040000" {if params.get("FID_INPUT_DATE_1").is_some_and(|d| d<&date) {json!([])} else {json!([row.clone()])}} else if tr=="HHPST074500C0" || tr=="FHPTJ04400000" {json!([row.clone()])}else{output},"output1":{"futs_prpr":"300","futs_prdy_vrss":"2","prdy_vrss_sign":"5","hts_otst_stpl_qty":"123"},"output2":[row]}))
            }
        })).fallback(move ||{counter.fetch_add(1,Ordering::SeqCst);async {StatusCode::BAD_GATEWAY}});
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let test_temp = crate::test_temp::TestTempDir::new("p3e-test");
        let root = test_temp.path().to_path_buf();
        // An old LS CSV must neither satisfy a query nor be rewritten by it.
        let stored = root.join("candle-store/investor-flow/krx/005930.csv");
        std::fs::create_dir_all(stored.parent().unwrap()).unwrap();
        std::fs::write(&stored, b"old LS history\n").unwrap();
        let mut state = crate::series_fetch::tests::n7f_test_state(&root, &base);
        state.ls_auth = Some(ls_rest::LsAuth::test_fixture_at(&base));
        let state = Arc::new(state);
        let fundamentals = ls_domestic_fundamentals(
            State(state.clone()),
            Path("005930".into()),
            Query(LsDomesticFundamentalsQuery {
                exchange: Some("U".into()),
            }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(fundamentals["fields"]["market_cap"], 200_000_000.0);
        assert_eq!(fundamentals["fields"]["foreign_ownership"], 25.0);
        assert_eq!(fundamentals["fields"]["per"], -3.5);
        assert!(fundamentals["fields"]["credit_ratio"].is_null());
        assert!(fundamentals["financial_ratios"].is_null());
        assert_eq!(fundamentals["raw_availability"]["FHKST66430300"], false);
        let flow = ls_investor_flow(
            State(state.clone()),
            Path("005930".into()),
            Query(LsInvestorFlowQuery {
                from: Some(today.clone()),
                to: Some(today.clone()),
                unit: Some("value".into()),
                side: None,
                cumulative: None,
                exchange: Some("N".into()),
            }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(flow["history_complete"], true);
        assert_eq!(flow["rows"][0]["investors"]["foreign_total"], -1.25);
        assert!(flow["rows"][0]["investors"]["individual"].is_null());
        ls_investor_ranking(
            State(state.clone()),
            Query(LsInvestorRankingQuery {
                market: Some("kospi".into()),
                subject: None,
                side: None,
                date: None,
                limit: None,
                venue: None,
            }),
        )
        .await
        .unwrap();
        ls_investor_trend(
            State(state.clone()),
            Query(LsInvestorTrendQuery {
                market: None,
                period: None,
                from: None,
                to: None,
                cumulative: None,
                exchange: None,
            }),
        )
        .await
        .unwrap();
        ls_index_trend(
            State(state.clone()),
            Query(LsIndexTrendQuery {
                upcode: None,
                period: None,
                count: None,
                rate: None,
            }),
        )
        .await
        .unwrap();
        let current_members = ls_members(
            State(state.clone()),
            Path("005930".into()),
            Query(LsMembersQuery {
                from: Some(today.clone()),
                to: Some(today),
                foreign_only: None,
                exchange: Some("K".into()),
            }),
        )
        .await
        .unwrap();
        // Each ranked side keeps the unreported opposite-side quantity unknown.
        assert_eq!(current_members.0["count"], 2);
        assert_eq!(current_members.0["members"][0]["side"], "sell");
        assert_eq!(current_members.0["members"][0]["sell_volume"], 10.0);
        assert!(current_members.0["members"][0]["buy_volume"].is_null());
        assert_eq!(current_members.0["members"][1]["side"], "buy");
        assert_eq!(current_members.0["members"][1]["buy_volume"], 12.0);
        assert!(current_members.0["members"][1]["sell_volume"].is_null());
        assert_eq!(current_members.0["foreign_buy_total"], 12.0);
        assert_eq!(current_members.0["foreign_sell_total"], 4.0);
        let categories =
            ls_index_category(State(state.clone()), Query(KisCategoryQuery::default()))
                .await
                .unwrap()
                .0;
        assert_eq!(categories["categories"][1]["upcode"], "0002");
        let quote = ls_index_quote(State(state.clone()), Path("0002".into()))
            .await
            .unwrap()
            .0;
        assert_eq!(quote["change"], -2.0);
        ls_short_loan(
            State(state.clone()),
            Path("005930".into()),
            Query(LsShortLoanQuery {
                from: None,
                to: None,
            }),
        )
        .await
        .unwrap();
        let future = ls_domestic_future_summary(
            State(state.clone()),
            Query(LsDomesticFutureQuery {
                contract: Some("101S09".into()),
            }),
        )
        .await
        .unwrap()
        .0;
        assert_eq!(future["quote"]["open_interest"], 123.0);
        assert_eq!(future["quote"]["change"], -2.0);
        assert!(future["orderbook"]["bidho1"].is_null());
        assert_eq!(future["master"]["shcode"], "101S09");
        assert_eq!(ls_calls.load(Ordering::SeqCst), 0);
        let calls = calls.lock().unwrap();
        // 2 fundamentals + 1 stock flow + 1 ranking + 2 market history +
        // 1 index chart + 2 index investor pages + 1 member + 3 catalogs +
        // 1 index quote + 2 short/loan + 3 future legs.
        assert_eq!(calls.len(), 19);
        assert!(!calls.iter().any(|(tr, _)| tr == "FHKST66430300"));
        assert!(calls.iter().any(|(tr, q)| tr == "HHPST074500C0"
            && q.get("MRKT_DIV_CLS_CODE").map(String::as_str) == Some("3")));
        assert!(calls.iter().any(|(tr, q)| tr == "FHPTJ04160001"
            && q.get("FID_COND_MRKT_DIV_CODE").map(String::as_str) == Some("NX")));
        assert!(calls.iter().any(|(tr, q)| tr == "FHPTJ04400000"
            && q.get("FID_INPUT_ISCD").map(String::as_str) == Some("0001")
            && q.get("FID_DIV_CLS_CODE").map(String::as_str) == Some("1")));
        assert_eq!(std::fs::read(&stored).unwrap(), b"old LS history\n");
        server.abort();
    }
}

// SPLIT-P3D: WTS overseas indices use LS, independently of the candle ledger.
fn overseas_index_symbol(code: &str) -> Option<&'static str> {
    match code
        .trim()
        .trim_start_matches('.')
        .to_ascii_uppercase()
        .as_str()
    {
        "SPX" | "SPI@SPX" => Some("SPI@SPX"),
        "COMP" | "IXIC" | "NAS@IXIC" => Some("NAS@IXIC"),
        "DJI" | "DJI@DJI" => Some("DJI@DJI"),
        "SOXX" | "USI@SOXX" => Some("USI@SOXX"),
        _ => None,
    }
}

#[derive(Deserialize)]
pub(crate) struct OverseasIndexQuery {
    timeframe: Option<String>,
    count: Option<usize>,
}

pub(crate) async fn overseas_index_series(
    State(state): State<Arc<EngineState>>,
    Path(code): Path<String>,
    Query(query): Query<OverseasIndexQuery>,
) -> Result<Json<Value>, LsApiError> {
    let symbol = overseas_index_symbol(&code).ok_or_else(|| {
        (
            StatusCode::BAD_REQUEST,
            Json(json!({"error":"unsupported overseas index"})),
        )
    })?;
    let timeframe = query.timeframe.as_deref().unwrap_or("1m");
    if !matches!(
        timeframe,
        "1m" | "3m" | "5m" | "10m" | "15m" | "30m" | "60m" | "1d" | "1w" | "1mo"
    ) {
        return Err((
            StatusCode::BAD_REQUEST,
            Json(json!({"error":"unsupported overseas index timeframe"})),
        ));
    }
    let result = tokio::time::timeout(
        std::time::Duration::from_secs(8),
        ls_or_unavailable(&state)?.fetch_overseas_index_series_in(
            Some(&state.data_root),
            symbol,
            timeframe,
            query.count.unwrap_or(500),
        ),
    )
    .await
    .map_err(|_| ls_upstream_error(anyhow::anyhow!("LS index budget exceeded")))?
    .map_err(ls_upstream_error)?;
    Ok(Json(result))
}

pub(crate) async fn overseas_index_quote(
    State(state): State<Arc<EngineState>>,
    Path(code): Path<String>,
) -> Result<Json<Value>, LsApiError> {
    let symbol = overseas_index_symbol(&code).ok_or_else(|| {
        (
            StatusCode::BAD_REQUEST,
            Json(json!({"error":"unsupported overseas index"})),
        )
    })?;
    let payload = tokio::time::timeout(
        std::time::Duration::from_secs(8),
        ls_or_unavailable(&state)?.fetch_overseas_index_quote(symbol),
    )
    .await
    .map_err(|_| ls_upstream_error(anyhow::anyhow!("LS index budget exceeded")))?
    .map_err(ls_upstream_error)?;
    Ok(Json(
        json!({"source":"ls-t3521", "tr":"t3521", "symbol":symbol, "data":payload}),
    ))
}
