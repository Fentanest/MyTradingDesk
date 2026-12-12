//! Strategy file lookup helpers. Strategy authoring moved to the backtester
//! strategy editor; WTS only imports and runs YAML (`/api/strategy/build` and
//! `/api/strategy/preview` answer 410 Gone).

use std::path::PathBuf;

fn sanitize_strategy_name(raw: &str) -> String {
    let mut normalized = String::new();
    let mut previous_was_separator = false;
    for ch in raw.chars() {
        if ch.is_ascii_alphanumeric() {
            normalized.push(ch.to_ascii_lowercase());
            previous_was_separator = false;
            continue;
        }
        if previous_was_separator {
            continue;
        }
        normalized.push('_');
        previous_was_separator = true;
    }
    let normalized = normalized.trim_matches('_').to_string();
    let mut sanitized = if normalized.is_empty() {
        "builder".to_string()
    } else {
        normalized
    };
    if sanitized
        .chars()
        .next()
        .map(|ch| ch.is_ascii_digit())
        .unwrap_or(false)
    {
        sanitized = format!("strategy_{sanitized}");
    }
    sanitized.chars().take(64).collect()
}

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
