//! Prometheus KIS outbound metrics facade (formats `origin=\"{}\"` labels via
//! [`crate::observability_core`]).

pub use crate::observability_core::{record_call, render};

pub fn infer_category(path: &str) -> &'static str {
    let normalized = path.to_ascii_lowercase();
    if normalized.contains("domestic-stock") {
        "domestic_stock"
    } else if normalized.contains("overseas-stock") {
        "overseas_stock"
    } else if normalized.contains("domestic-futureoption") {
        "domestic_futureoption"
    } else if normalized.contains("overseas-futureoption") {
        "overseas_futureoption"
    } else if normalized.contains("domestic-bond") {
        "domestic_bond"
    } else if normalized.contains("/oauth2/") {
        "auth"
    } else {
        "unknown"
    }
}

pub fn rt_cd_from_text(text: &str) -> Option<String> {
    serde_json::from_str::<serde_json::Value>(text)
        .ok()
        .and_then(|value| {
            value
                .get("rt_cd")
                .and_then(|rt_cd| rt_cd.as_str())
                .map(str::to_string)
        })
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;

    #[test]
    fn rendered_kis_metrics_keep_execution_and_market_data_origins_separate() {
        record_call(
            "market_data",
            "prod",
            "GET",
            "domestic_stock",
            "FHKST01010100",
            200,
            Some("0"),
            Duration::from_millis(10),
        );
        record_call(
            "execution",
            "prod",
            "POST",
            "domestic_stock",
            "TTTC0802U",
            200,
            Some("0"),
            Duration::from_millis(10),
        );
        let output = render();
        assert!(output.contains("origin=\"market_data\""));
        assert!(output.contains("origin=\"execution\""));
    }
}
