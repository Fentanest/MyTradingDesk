pub mod explain;
pub mod expression;
pub mod interpreter;
pub mod model;
pub mod replay;
pub mod state;

#[cfg(test)]
mod u7_tests;

#[cfg(test)]
mod u7_legacy_builder_tests;

#[cfg(test)]
mod flow_editor_audit_tests;

pub mod protection;

pub mod risk_policy;

#[cfg(test)]
mod default_template_signal_tests;

/// Canonical price fields exposed by the candle model in expressions and graph plans.
pub(crate) fn is_price_field(name: &str) -> bool {
    matches!(
        name.trim(),
        "close" | "open" | "high" | "low" | "volume" | "change" | "price"
    )
}

/// Canonical trimmed, non-empty JSON string reader.
pub(crate) fn json_string(value: Option<&serde_json::Value>) -> Option<String> {
    value
        .and_then(serde_json::Value::as_str)
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(ToOwned::to_owned)
}

/// Canonical trimmed, non-empty YAML scalar string reader.
pub(crate) fn yaml_string_value(value: &serde_yaml::Value) -> Option<String> {
    match value {
        serde_yaml::Value::String(text) if !text.trim().is_empty() => Some(text.trim().to_string()),
        _ => None,
    }
}

/// [`yaml_string_value`] over an optional mapping/field lookup.
pub(crate) fn yaml_string(value: Option<&serde_yaml::Value>) -> Option<String> {
    value.and_then(yaml_string_value)
}

#[cfg(test)]
mod tests {
    use super::is_price_field;

    #[test]
    fn price_fields_are_the_seven_candle_fields() {
        for field in [
            "close", "open", "high", "low", "volume", "change", "price", " close ", " price ",
        ] {
            assert!(is_price_field(field), "{field}");
        }
        for field in ["close_pct", "hl2", "value", "amount", "turnover", ""] {
            assert!(!is_price_field(field), "{field}");
        }
    }
}
