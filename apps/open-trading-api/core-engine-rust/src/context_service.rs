//! Context-service fundamentals client.
//!
//! P4c 결론: E4-DISP 전수 처분 뒤 candle cache DTO·GET·POST client를 제거했다.
//! 기업 개요·재무제표 조회는 watch-bot의 별도 활성 계약이므로 함께 제거하는
//! 안을 기각하고 이 모듈에 유지한다.

/// Fetch + parse per-symbol fundamentals from context-service (테마 E §1.5
/// Layer1 data source). Merges the company-overview panel (richest for ratios:
/// EPS/ROE/margins/debt/dividend/marketcap) with the financials panel (statement
/// line items). Returns canonical `name -> value` (ratios in percent), empty on
/// any error so a value screen simply fails to find data rather than erroring.
pub async fn load_fundamentals(
    client: &reqwest::Client,
    base_url: &str,
    market: &str,
    symbol: &str,
    analysis_date: &str,
) -> std::collections::BTreeMap<String, f64> {
    let base = base_url.trim_end_matches('/');
    let mut merged = std::collections::BTreeMap::new();
    if base.is_empty() || market.is_empty() || symbol.is_empty() {
        return merged;
    }
    // company-overview first so its ratios win over statement-derived duplicates.
    for scope in ["company-overview", "financials"] {
        let url = format!("{base}/api/context/{market}/{symbol}/{scope}");
        let response = match client
            .get(&url)
            .query(&[("analysis_date", analysis_date)])
            .send()
            .await
        {
            Ok(response) if response.status().is_success() => response,
            Ok(_) => continue,
            Err(err) => {
                tracing::debug!("fundamentals fetch skipped for {symbol}/{scope}: {err}");
                continue;
            }
        };
        let Ok(payload) = response.json::<serde_json::Value>().await else {
            continue;
        };
        for (key, value) in crate::fundamentals::parse_fundamentals(&payload) {
            merged.entry(key).or_insert(value);
        }
    }
    merged
}
