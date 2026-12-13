//! #138 Slice C: US block, empty/stale rejection and required-date rule for the
//! KR investor-flow indicators, plus KIS raw-row parsing.
use super::*;
use serde_json::json;

fn row(date: &str) -> model::RuntimeInvestorFlowRow {
    model::RuntimeInvestorFlowRow {
        date: date.into(), foreign_value: 1.0, foreign_qty: 1.0, inst_value: 1.0,
        inst_qty: 1.0, retail_value: 1.0, retail_qty: 1.0,
    }
}

fn kst_ts(date: &str, hhmm: &str) -> i64 {
    let naive = chrono::NaiveDateTime::parse_from_str(&format!("{date}{hhmm}"), "%Y%m%d%H%M").unwrap();
    crate::candle_time::kst_naive_to_epoch(naive)
}

#[test]
fn us_market_is_refused() {
    let error = validate_investor_flow_market(true).unwrap_err();
    assert!(error.starts_with("INVESTOR_FLOW_MARKET_UNSUPPORTED"), "{error}");
    assert!(validate_investor_flow_market(false).is_ok());
    assert!(eval_market_for_symbol("AAPL").unwrap().is_us());
    assert!(!eval_market_for_symbol("005930").unwrap().is_us());
}

#[test]
fn empty_rows_are_unavailable() {
    let error = validate_investor_flow_freshness("005930", &[], "20260612").unwrap_err();
    assert!(error.starts_with("INVESTOR_FLOW_UNAVAILABLE"), "{error}");
}

#[test]
fn stale_rows_are_refused_and_current_rows_pass() {
    let stale = [row("20260608"), row("20260609")];
    let error = validate_investor_flow_freshness("005930", &stale, "20260612").unwrap_err();
    assert!(error.starts_with("INVESTOR_FLOW_STALE"), "{error}");
    assert!(error.contains("20260612") && error.contains("20260609"), "{error}");
    assert!(validate_investor_flow_freshness("005930", &[row("20260612")], "20260612").is_ok());
}

#[test]
fn required_date_rule_is_deterministic() {
    let d = kst_ts("20260612", "1000");
    // Daily: the candle's own day.
    assert_eq!(required_investor_flow_date(kst_ts("20260612", "0000"), None, false, kst_ts("20260612", "1000")).as_deref(), Some("20260612"));
    // Intraday before 15:40 on the same day: previous confirmed day.
    assert_eq!(required_investor_flow_date(d, Some("20260611"), true, kst_ts("20260612", "1000")).as_deref(), Some("20260611"));
    // No prior candle day: previous weekday (Fri before Mon).
    assert_eq!(required_investor_flow_date(kst_ts("20260615", "1000"), None, true, kst_ts("20260615", "1000")).as_deref(), Some("20260612"));
    // Intraday at/after 15:40 or on a later day: the candle's day.
    assert_eq!(required_investor_flow_date(d, Some("20260611"), true, kst_ts("20260612", "1540")).as_deref(), Some("20260612"));
    assert_eq!(required_investor_flow_date(d, Some("20260611"), true, kst_ts("20260613", "0900")).as_deref(), Some("20260612"));
}

#[test]
fn kis_raw_rows_parse_to_runtime_rows() {
    let raw = [
        json!({"stck_bsop_date":"20260612","frgn_ntby_tr_pbmn":"80","frgn_ntby_qty":"2,100",
               "orgn_ntby_tr_pbmn":"-5","orgn_ntby_qty":"-50","prsn_ntby_tr_pbmn":"-75","prsn_ntby_qty":"-2050"}),
        json!({"stck_bsop_date":"20260611","frgn_ntby_tr_pbmn":70,"frgn_ntby_qty":700,
               "orgn_ntby_tr_pbmn":1,"orgn_ntby_qty":10,"prsn_ntby_tr_pbmn":-71,"prsn_ntby_qty":-710}),
        // Missing a number or a bad date is dropped, never zero-filled.
        json!({"stck_bsop_date":"20260610","frgn_ntby_tr_pbmn":"1"}),
        json!({"stck_bsop_date":"bad","frgn_ntby_tr_pbmn":1,"frgn_ntby_qty":1,"orgn_ntby_tr_pbmn":1,
               "orgn_ntby_qty":1,"prsn_ntby_tr_pbmn":1,"prsn_ntby_qty":1}),
    ];
    let rows = crate::ls_api::parse_kis_investor_flow_rows(&raw);
    assert_eq!(rows.len(), 2);
    assert_eq!(rows[0].date, "20260611");
    assert_eq!(rows[1], model::RuntimeInvestorFlowRow {
        date: "20260612".into(), foreign_value: 80.0, foreign_qty: 2100.0, inst_value: -5.0,
        inst_qty: -50.0, retail_value: -75.0, retail_qty: -2050.0,
    });
}
