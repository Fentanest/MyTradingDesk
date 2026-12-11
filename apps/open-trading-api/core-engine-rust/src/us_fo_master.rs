//! LS `o3101` 해외선물 마스터 단일 수집기(U5: 미장 계열 원천은 LS).
//!
//! 수집은 `LsAuth::fetch_overseas_future_master`(ls-coordinator 경유, `tr_cont=Y`
//! 다중 페이지 병합)만 쓴다. KIS 호출·LS REST 직접 도메인 호출은 없다.
//! Go 게이트웨이(`product_catalog_us_fo.go`)가 같은 파일을 읽기 전용으로 읽는다.

use std::collections::HashSet;
use std::future::Future;
use std::path::{Path, PathBuf};

use anyhow::{anyhow, Result};
use serde::{Deserialize, Serialize};
use serde_json::Value;

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct OverseasFOMasterRecord {
    pub symbol: String,
    pub name: String,
    pub underlying_code: String,
    pub underlying_name: String,
    pub exchange: String,
    pub exchange_name: String,
    pub currency: String,
    pub tick_size: String,
    pub tick_value: String,
    pub multiplier: String,
    pub contract_year: String,
    pub contract_month: String,
    pub settlement_price: String,
    pub trade_start_kst: String,
    pub trade_end_kst: String,
    pub initial_margin: String,
    pub maintenance_margin: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub seq_no: Option<i64>,
}

pub fn catalog_path(data_root: &str) -> PathBuf {
    Path::new(data_root)
        .join("shared")
        .join("catalog")
        .join("us")
        .join("overseas-fo.json")
}

pub fn receipt_path(data_root: &str) -> PathBuf {
    Path::new(data_root)
        .join("shared")
        .join("catalog")
        .join("us")
        .join("ls-overseas-fo-date.txt")
}

fn text(row: &Value, key: &str) -> String {
    match row.get(key) {
        Some(Value::String(s)) => s.trim().to_string(),
        Some(Value::Number(n)) => n.to_string(),
        Some(Value::Bool(b)) => b.to_string(),
        _ => String::new(),
    }
}

pub fn parse_o3101_master_rows(payload: &Value) -> Result<Vec<OverseasFOMasterRecord>> {
    let rows = payload
        .get("o3101OutBlock")
        .and_then(Value::as_array)
        .ok_or_else(|| anyhow!("o3101OutBlock 배열이 없다"))?;
    let mut seen = HashSet::new();
    let mut out = Vec::with_capacity(rows.len());
    for row in rows {
        let symbol = text(row, "Symbol").to_uppercase();
        if symbol.is_empty() || !seen.insert(symbol.clone()) {
            continue;
        }
        out.push(OverseasFOMasterRecord {
            symbol,
            name: text(row, "SymbolNm"),
            underlying_code: text(row, "BscGdsCd"),
            underlying_name: text(row, "BscGdsNm"),
            exchange: text(row, "ExchCd").to_uppercase(),
            exchange_name: text(row, "ExchNm"),
            currency: text(row, "CrncyCd").to_uppercase(),
            tick_size: text(row, "UntPrc"),
            tick_value: text(row, "MnChgAmt"),
            multiplier: text(row, "CtrtPrAmt"),
            contract_year: text(row, "LstngYr"),
            contract_month: text(row, "LstngM"),
            settlement_price: text(row, "EcPrc"),
            trade_start_kst: text(row, "DlStrtTm"),
            trade_end_kst: text(row, "DlEndTm"),
            initial_margin: text(row, "OpngMgn"),
            maintenance_margin: text(row, "MntncMgn"),
            seq_no: row.get("SeqNo").and_then(|v| {
                v.as_i64()
                    .or_else(|| v.as_str().and_then(|s| s.trim().parse().ok()))
            }),
        });
    }
    Ok(out)
}

/// 빈/급감 수집이 기존 카탈로그를 덮지 않게 막는다(`master.rs` 와 같은 문턱).
pub fn guard_json_array_floor(path: &Path, next: usize) -> Result<()> {
    if next == 0 {
        anyhow::bail!(
            "해외선물 마스터 파싱 결과가 0건 — {} 를 덮어쓰지 않는다",
            path.display()
        );
    }
    let prev = std::fs::read_to_string(path)
        .ok()
        .and_then(|t| serde_json::from_str::<Vec<Value>>(&t).ok())
        .map(|v| v.len())
        .unwrap_or(0);
    if prev == 0 {
        return Ok(());
    }
    let ratio = crate::master::sanity_min_ratio();
    let floor = (prev as f64 * ratio).ceil() as usize;
    if next < floor {
        anyhow::bail!(
            "해외선물 마스터가 {next}건으로 직전 {prev}건 대비 {:.0}% 미만이다 — 기존 명단을 유지한다",
            ratio * 100.0
        );
    }
    Ok(())
}

static LS_OVERSEAS_FO_REFRESH: tokio::sync::Mutex<()> = tokio::sync::Mutex::const_new(());

fn existing_count(path: &Path) -> Option<usize> {
    std::fs::read_to_string(path)
        .ok()
        .and_then(|t| serde_json::from_str::<Vec<Value>>(&t).ok())
        .map(|v| v.len())
        .filter(|n| *n > 0)
}

fn ls_client() -> Option<crate::ls_rest::LsAuth> {
    crate::ls_rest::LsAuth::from_env(reqwest::Client::new())
}

pub async fn refresh_if_due(data_root: &str, force: bool) -> Result<usize> {
    refresh_with_fetcher(data_root, force, || async {
        let client = ls_client()
            .ok_or_else(|| anyhow!("LS coordinator 미구성 — 해외선물 마스터를 수집하지 않는다"))?;
        client
            .fetch_overseas_future_master()
            .await
            .map(|fetch| fetch.payload)
    })
    .await
}

async fn refresh_with_fetcher<F, Fut>(data_root: &str, force: bool, fetch: F) -> Result<usize>
where
    F: FnOnce() -> Fut,
    Fut: Future<Output = Result<Value>>,
{
    let _lock = LS_OVERSEAS_FO_REFRESH.lock().await;
    let path = catalog_path(data_root);
    let receipt = receipt_path(data_root);
    let today = crate::util::today_kst_yyyymmdd();
    if !force
        && std::fs::read_to_string(&receipt)
            .ok()
            .as_deref()
            .map(str::trim)
            == Some(today.as_str())
    {
        if let Some(n) = existing_count(&path) {
            return Ok(n);
        }
    }
    let payload = fetch().await?;
    let rows = parse_o3101_master_rows(&payload)?;
    guard_json_array_floor(&path, rows.len())?;
    let body = serde_json::to_string(&rows)?;
    crate::backfill_util::write_atomic(&path, &body)?;
    crate::backfill_util::write_atomic(&receipt, &today)?;
    Ok(rows.len())
}

/// 카탈로그가 비어 있을 때만 한 번 수집한다. LS 미구성이면 조용히 `None`.
pub async fn collect_if_missing(data_root: &str) -> Option<Result<usize>> {
    if existing_count(&catalog_path(data_root)).is_some() {
        return None;
    }
    ls_client()?;
    Some(refresh_if_due(data_root, false).await)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    use std::sync::atomic::{AtomicUsize, Ordering};

    fn fixture_payload() -> Value {
        let pages: Vec<Value> =
            serde_json::from_str(include_str!("../tests/fixtures/o3101-paged-master.json"))
                .unwrap();
        let mut merged = Vec::new();
        for page in &pages {
            merged.extend(page["payload"]["o3101OutBlock"].as_array().unwrap().clone());
        }
        json!({ "o3101OutBlock": merged })
    }

    fn write_n(path: &Path, n: usize) {
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();
        let rows: Vec<Value> = (0..n)
            .map(|i| json!({ "symbol": format!("S{i}") }))
            .collect();
        std::fs::write(path, serde_json::to_string(&rows).unwrap()).unwrap();
    }

    #[test]
    fn paged_fixture_keeps_all_five_contracts() {
        let rows = parse_o3101_master_rows(&fixture_payload()).unwrap();
        let symbols: Vec<_> = rows.iter().map(|r| r.symbol.as_str()).collect();
        assert_eq!(symbols, ["HSIZ26", "MCHZ26", "NKZ26", "NQZ26", "ESZ26"]);
    }

    #[test]
    fn full_fields_mixed_types_dedup_and_blank_symbol() {
        let payload = json!({ "o3101OutBlock": [
            { "Symbol": " nqz26 ", "SymbolNm": "E-mini NASDAQ", "BscGdsCd": "NQ", "BscGdsNm": "Nasdaq",
              "ExchCd": "cme", "ExchNm": "CME", "CrncyCd": "usd", "UntPrc": 0.25, "MnChgAmt": "5.00",
              "CtrtPrAmt": 20, "LstngYr": "2026", "LstngM": "12", "EcPrc": null, "DlStrtTm": "080000",
              "DlEndTm": "065900", "OpngMgn": 1000, "MntncMgn": "900", "SeqNo": 3 },
            { "Symbol": "NQZ26", "SymbolNm": "dup" },
            { "Symbol": "  " },
            { "SymbolNm": "no symbol" }
        ]});
        let rows = parse_o3101_master_rows(&payload).unwrap();
        assert_eq!(rows.len(), 1);
        let r = &rows[0];
        assert_eq!(r.symbol, "NQZ26");
        assert_eq!(r.name, "E-mini NASDAQ");
        assert_eq!(r.exchange, "CME");
        assert_eq!(r.currency, "USD");
        assert_eq!(r.tick_size, "0.25");
        assert_eq!(r.multiplier, "20");
        assert_eq!(r.settlement_price, "");
        assert_eq!(r.initial_margin, "1000");
        assert_eq!(r.seq_no, Some(3));
        assert!(parse_o3101_master_rows(&json!({})).is_err());
        assert!(parse_o3101_master_rows(&json!({"o3101OutBlock": "x"})).is_err());
    }

    #[test]
    fn floor_guard_rejects_empty_and_collapse() {
        let dir = crate::test_temp::TestTempDir::new("us-fo-master");
        let path = dir.path().join("overseas-fo.json");
        write_n(&path, 10);
        let before = std::fs::read(&path).unwrap();
        assert!(guard_json_array_floor(&path, 0).is_err());
        assert!(guard_json_array_floor(&path, 6).is_err());
        assert_eq!(std::fs::read(&path).unwrap(), before);
        assert!(guard_json_array_floor(&path, 7).is_ok());
    }

    #[tokio::test]
    async fn daily_receipt_skips_fetch_unless_forced() {
        let dir = crate::test_temp::TestTempDir::new("us-fo-master");
        let root = dir.path().to_str().unwrap();
        let calls = AtomicUsize::new(0);
        let fetch = || async {
            calls.fetch_add(1, Ordering::SeqCst);
            Ok(fixture_payload())
        };
        assert_eq!(refresh_with_fetcher(root, false, fetch).await.unwrap(), 5);
        assert_eq!(calls.load(Ordering::SeqCst), 1);
        assert_eq!(refresh_with_fetcher(root, false, fetch).await.unwrap(), 5);
        assert_eq!(calls.load(Ordering::SeqCst), 1);
        assert_eq!(refresh_with_fetcher(root, true, fetch).await.unwrap(), 5);
        assert_eq!(calls.load(Ordering::SeqCst), 2);
        let receipt = std::fs::read_to_string(receipt_path(root)).unwrap();
        assert_eq!(receipt, crate::util::today_kst_yyyymmdd());
    }

    #[tokio::test]
    async fn collect_if_missing_none_when_present_or_ls_unconfigured() {
        let dir = crate::test_temp::TestTempDir::new("us-fo-master");
        let root = dir.path().to_str().unwrap();
        // LS coordinator 환경이 없으면(시험 환경) 조용히 None.
        assert!(collect_if_missing(root).await.is_none());
        write_n(&catalog_path(root), 2);
        assert!(collect_if_missing(root).await.is_none());
    }
}
