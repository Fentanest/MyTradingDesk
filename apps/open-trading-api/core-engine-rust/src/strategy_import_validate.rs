//! Single canonical import validation for `POST /api/strategy/validate`.
//!
//! Mirrors what the watch bot would build for a job (`watch_bot/decision.rs`)
//! without needing a job: structure, risk policy, and the execution plan.
//! Risk differences that a job can resolve by choosing a value are warnings;
//! everything that can never run is an error.

use std::collections::BTreeMap;

use serde_json::Value;

use crate::graph_runtime::model::{
    build_plan_from_builder_state, build_plan_from_strategy, builder_policy_document,
};
use crate::graph_runtime::risk_policy::{EffectiveRiskPolicy, JobRiskPolicy};
use crate::parser::{self, KisStrategy, ValidationReport, ValidationSummary};
use crate::strategy;

fn push_unique(list: &mut Vec<String>, item: String) {
    if !list.contains(&item) {
        list.push(item);
    }
}

fn finish(errors: Vec<String>, warnings: Vec<String>, summary: ValidationSummary) -> ValidationReport {
    ValidationReport { valid: errors.is_empty(), errors, warnings, summary }
}

/// Risk-policy checks shared by both entry points. Returns the document with
/// the default job policy applied (what the watch bot sees).
fn check_risk_policy(
    doc: &KisStrategy,
    errors: &mut Vec<String>,
    warnings: &mut Vec<String>,
) -> Option<KisStrategy> {
    let job = JobRiskPolicy::default();
    let effective = EffectiveRiskPolicy::resolve(doc, &job);
    for message in &effective.unresolved {
        if effective.job_resolvable_conflicts.contains(message) {
            push_unique(warnings, message.clone());
        } else {
            push_unique(errors, message.clone());
        }
    }
    match job.apply(doc) {
        Ok(applied) => Some(applied),
        Err(err) => {
            push_unique(errors, err);
            None
        }
    }
}

pub(crate) fn validate_import_yaml(yaml: &str) -> ValidationReport {
    let doc = match parser::parse_yaml_str(yaml) {
        Ok(doc) => doc,
        Err(err) => return finish(vec![err.to_string()], vec![], ValidationSummary::default()),
    };
    let report = parser::validate(&doc);
    let mut errors = report.errors.clone();
    let mut warnings = report.warnings.clone();
    if check_risk_policy(&doc, &mut errors, &mut warnings).is_some() {
        let overrides = BTreeMap::new();
        match build_plan_from_strategy(&doc, &overrides) {
            Ok(Some(_)) => {}
            Ok(None) => {
                let legacy = strategy::ensure_strategy_runtime_supported(&doc)
                    .and_then(|_| strategy::conditions_from_strategy_staged_with_params(&doc, &overrides).map(|_| ()));
                if let Err(err) = legacy {
                    push_unique(&mut errors, err);
                }
            }
            Err(err) => push_unique(&mut errors, err),
        }
    }
    finish(errors, warnings, report.summary)
}

pub(crate) fn validate_import_builder_state(builder_state: &Value) -> ValidationReport {
    let mut errors = Vec::new();
    let mut warnings = Vec::new();
    let doc = match builder_policy_document(builder_state) {
        Ok(doc) => doc,
        Err(err) => return finish(vec![err], vec![], ValidationSummary::default()),
    };
    if let Some(applied) = check_risk_policy(&doc, &mut errors, &mut warnings) {
        // Same rewrite as watch_bot/decision.rs resolve_job_runtime.
        let mut builder = builder_state.clone();
        match serde_json::to_value(&applied.risk) {
            Ok(risk) => {
                builder["risk"] = risk;
                let overrides = BTreeMap::new();
                match build_plan_from_builder_state(&builder, &overrides) {
                    Ok(Some(_)) => {}
                    Ok(None) => {
                        let legacy = strategy::ensure_builder_state_runtime_supported(&builder)
                            .and_then(|_| strategy::conditions_from_builder_state_staged(&builder).map(|_| ()));
                        if let Err(err) = legacy {
                            push_unique(&mut errors, err);
                        }
                    }
                    Err(err) => push_unique(&mut errors, err),
                }
            }
            Err(err) => push_unique(&mut errors, err.to_string()),
        }
    }
    finish(errors, warnings, ValidationSummary::default())
}

/// Request-body dispatcher: JSON `{yaml?, builder_state?}` or a raw YAML body.
pub(crate) fn validate_request_body(body: &str) -> ValidationReport {
    if let Ok(Value::Object(map)) = serde_json::from_str::<Value>(body) {
        let yaml = map.get("yaml").and_then(Value::as_str);
        let state = map.get("builder_state").filter(|v| !v.is_null());
        if yaml.is_some() || state.is_some() {
            let mut reports = Vec::new();
            if let Some(yaml) = yaml {
                reports.push(validate_import_yaml(yaml));
            }
            if let Some(state) = state {
                reports.push(validate_import_builder_state(state));
            }
            let mut errors = Vec::new();
            let mut warnings = Vec::new();
            let mut summary = None;
            for report in reports {
                for e in report.errors {
                    push_unique(&mut errors, e);
                }
                for w in report.warnings {
                    push_unique(&mut warnings, w);
                }
                if summary.is_none() {
                    summary = Some(report.summary);
                }
            }
            return finish(errors, warnings, summary.unwrap_or_default());
        }
    }
    validate_import_yaml(body)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    const BASE: &str = r#"
version: "1.0"
metadata:
  name: t
  description: t
strategy:
  id: t
  category: trend
  indicators:
    - id: sma
      alias: fast
      params: {period: 5}
    - id: sma
      alias: slow
      params: {period: 20}
  entry:
    logic: AND
    conditions:
      - {indicator: fast, operator: cross_above, compare_to: slow}
  exit:
    logic: OR
    conditions:
      - {indicator: fast, operator: cross_below, compare_to: slow}
"#;

    fn with(extra: &str) -> String {
        format!("{BASE}{extra}")
    }

    #[test]
    fn base_yaml_is_valid() {
        let report = validate_import_yaml(BASE);
        assert!(report.valid, "{:?}", report.errors);
    }

    #[test]
    fn all_official_templates_are_valid() {
        let dir = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../backtester/templates");
        let mut count = 0;
        for entry in std::fs::read_dir(&dir).unwrap() {
            let path = entry.unwrap().path();
            if !path.to_string_lossy().ends_with(".kis.yaml") {
                continue;
            }
            let report = validate_import_yaml(&std::fs::read_to_string(&path).unwrap());
            assert!(report.valid, "{}: {:?}", path.display(), report.errors);
            count += 1;
        }
        assert_eq!(count, 14, "expected 14 official templates");
    }

    #[test]
    fn bad_time_format_and_position_size_are_errors() {
        let report = validate_import_yaml(&with(
            "risk:\n  entry_window:\n    enabled: true\n    allow_entry_after_hhmm: \"25:99\"\n",
        ));
        assert!(!report.valid, "{:?}", report.warnings);
        let report = validate_import_yaml(&with("risk:\n  max_position_size: 5\n"));
        assert!(!report.valid);
        assert!(report.errors.iter().any(|e| e.contains("max_position_size")), "{:?}", report.errors);
    }

    #[test]
    fn unsupported_indicator_in_use_is_error() {
        let yaml = BASE.replace("id: sma\n      alias: slow", "id: not_a_real_indicator\n      alias: slow");
        let report = validate_import_yaml(&yaml);
        assert!(!report.valid, "{:?}", report);
    }

    #[test]
    fn invalid_u36_parameter_is_error() {
        let yaml = BASE.replace("id: sma\n      alias: fast\n      params: {period: 5}", "id: hma\n      alias: fast\n      params: {period: 1}");
        let report = validate_import_yaml(&yaml);
        assert!(!report.valid, "{:?}", report.warnings);
        assert!(report.errors.iter().any(|e| e.starts_with("INDICATOR_PARAMETER_INVALID")), "{:?}", report.errors);
    }

    #[test]
    fn job_resolvable_risk_conflict_is_a_warning_not_an_error() {
        let yaml = with(
            "risk:\n  entry_window:\n    enabled: true\n    allow_entry_after_hhmm: \"09:30\"\nwatch_bot:\n  time_window:\n    allow_entry_after_hhmm: \"10:00\"\n",
        );
        let report = validate_import_yaml(&yaml);
        assert!(report.valid, "{:?}", report.errors);
        assert!(report.warnings.iter().any(|w| w.contains("작업에서")), "{:?}", report.warnings);
        // Runtime path still blocks until the job picks a value.
        let doc = parser::parse_yaml_str(&yaml).unwrap();
        let effective = EffectiveRiskPolicy::resolve(&doc, &JobRiskPolicy::default());
        assert!(effective.validate(true).unwrap_err().starts_with("RISK_POLICY_UNRESOLVED"));
    }

    #[test]
    fn yaml_and_builder_state_dedupe_warnings() {
        let yaml = with(
            "risk:\n  entry_window:\n    enabled: true\n    allow_entry_after_hhmm: \"09:30\"\nwatch_bot:\n  time_window:\n    allow_entry_after_hhmm: \"10:00\"\n",
        );
        let single = validate_import_yaml(&yaml);
        let state = json!({
            "risk": {"entryWindow": {"enabled": true, "allow_entry_after_hhmm": "09:30"}},
            "watch_bot": {"time_window": {"allow_entry_after_hhmm": "10:00"}},
        });
        let body = json!({"yaml": yaml, "builder_state": state}).to_string();
        let both = validate_request_body(&body);
        let conflicts = both.warnings.iter().filter(|w| w.contains("작업에서")).count();
        assert!(conflicts <= single.warnings.iter().filter(|w| w.contains("작업에서")).count().max(1));
        let unique: std::collections::BTreeSet<_> = both.warnings.iter().collect();
        assert_eq!(unique.len(), both.warnings.len());
    }

    #[test]
    fn builder_state_only_does_not_use_extract_yaml() {
        let body = json!({"builder_state": {"algorithm": {"graph": {"nodes": [], "edges": []}}}}).to_string();
        let report = validate_request_body(&body);
        // No panic / no YAML parse error text: the body was routed to builder_state validation.
        assert!(report.errors.iter().all(|e| !e.contains("yaml") || e.contains("graph")), "{:?}", report.errors);
    }

    #[test]
    fn raw_yaml_body_stays_backward_compatible() {
        assert!(validate_request_body(BASE).valid);
        assert!(!validate_request_body("not: [valid").valid);
    }
}
