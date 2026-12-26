//! Strategy file lookup helpers. Strategy authoring moved to the backtester
//! strategy editor; WTS only imports and runs YAML (`/api/strategy/build` and
//! `/api/strategy/preview` answer 410 Gone).

use std::path::PathBuf;

use crate::series_fetch_core::sanitize_strategy_name;

pub(crate) fn strategy_candidates(data_root: &str, id: &str) -> Vec<PathBuf> {
    let mut ids = vec![id.trim().to_string()];
    if let Some(custom_name) = id.trim().strip_prefix("custom:") {
        ids.push(format!("custom_{}", sanitize_strategy_name(custom_name)));
    }
    if let Some(custom_name) = id.trim().strip_prefix("custom_") {
        ids.push(format!("custom:{custom_name}"));
    }

    let mut candidates = Vec::new();
    for alias in ids {
        candidates.push(
            PathBuf::from(data_root)
                .join("shared/strategies")
                .join(format!("{alias}.kis.yaml")),
        );
        candidates.push(
            PathBuf::from(data_root)
                .join("shared/strategies")
                .join(format!("{alias}.yaml")),
        );
        candidates.push(
            PathBuf::from("/opt/mytradingdesk/default-templates").join(format!("{alias}.kis.yaml")),
        );
        candidates.push(PathBuf::from("backtester/templates").join(format!("{alias}.kis.yaml")));
        candidates.push(PathBuf::from("../backtester/templates").join(format!("{alias}.kis.yaml")));
    }
    candidates
}
