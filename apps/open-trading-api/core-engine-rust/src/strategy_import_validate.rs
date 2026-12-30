//! Single canonical import validation for `POST /api/strategy/validate`.
//!
//! Mirrors what the watch bot would build for a job (`watch_bot/decision.rs`)
//! without needing a job: structure, risk policy, and the execution plan.
//! Risk differences that a job can resolve by choosing a value are warnings;
//! everything that can never run is an error.

use std::collections::BTreeMap;

use serde_json::Value;

use crate::graph_runtime::model::{
    build_plan_from_builder_state, builder_policy_document,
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

fn signal_timeframe(doc: &KisStrategy) -> &str {
    doc.watch_bot
        .as_ref()
        .and_then(|watch| watch.signal_timeframe.as_deref())
        .map(str::trim)
        .filter(|timeframe| !timeframe.is_empty())
        .unwrap_or("1d")
}

fn minute_legacy_warnings(
    timeframe: &str,
    entry: Option<&crate::dsl::Condition>,
    trading: Option<&crate::dsl::Condition>,
    exit: Option<&crate::dsl::Condition>,
    warnings: &mut Vec<String>,
) {
    for conditions in [[entry, exit], [trading, None]] {
        if let Err(reason) = crate::c1_preparation::preparation::validate_minute_reproducibility(
            timeframe,
            "kr",
            None,
            conditions,
            None,
        ) {
            push_unique(warnings, reason);
        }
    }
}

fn minute_graph_warnings(
    timeframe: &str,
    plan: &crate::graph_runtime::model::RuntimeGraphPlan,
    warnings: &mut Vec<String>,
) {
    if let Err(reason) = crate::c1_preparation::preparation::validate_minute_reproducibility(
        timeframe,
        "kr",
        None,
        [None, None],
        Some(plan),
    ) {
        push_unique(warnings, reason);
    }
}

fn check_minute_reproducibility(
    doc: &KisStrategy,
    execution: &strategy::StrategyExecution,
    warnings: &mut Vec<String>,
) {
    let timeframe = signal_timeframe(doc);
    match execution {
        strategy::StrategyExecution::Graph(plan) => {
            minute_graph_warnings(timeframe, plan, warnings);
        }
        strategy::StrategyExecution::Legacy { entry, trading, exit } => {
            minute_legacy_warnings(
                timeframe,
                entry.as_ref(),
                trading.as_ref(),
                exit.as_ref(),
                warnings,
            );
        }
    }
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
    // Same rule set the watch bot applies on job save (`watch_bot/effective_policy.rs`).
    if let Err(err) = effective.validate_policy_rules(true) {
        push_unique(errors, err);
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
        match strategy::build_strategy_execution(&doc, &overrides) {
            Ok(execution) => {
                check_minute_reproducibility(&doc, &execution, &mut warnings);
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
                    Ok(Some(plan)) => {
                        minute_graph_warnings(signal_timeframe(&doc), &plan, &mut warnings);
                    }
                    Ok(None) => {
                        let legacy = strategy::ensure_builder_state_runtime_supported(&builder)
                            .and_then(|_| strategy::conditions_from_builder_state_staged(&builder));
                        match legacy {
                            Ok((entry, trading, exit)) => minute_legacy_warnings(
                                signal_timeframe(&doc),
                                entry.as_ref(),
                                trading.as_ref(),
                                exit.as_ref(),
                                &mut warnings,
                            ),
                            Err(err) => push_unique(&mut errors, err),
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

    const CONFLICT: &str = "전략의 리스크 관리 값과 워치봇 기본값이 다릅니다";

    #[test]
    fn yaml_and_builder_state_dedupe_warnings() {
        let yaml = with(
            "risk:\n  entry_window:\n    enabled: true\n    allow_entry_after_hhmm: \"09:30\"\nwatch_bot:\n  time_window:\n    allow_entry_after_hhmm: \"10:00\"\n",
        );
        let single = validate_import_yaml(&yaml);
        assert_eq!(single.warnings.iter().filter(|w| w.contains(CONFLICT)).count(), 1, "{:?}", single.warnings);
        // 같은 전략의 builder_state (frontend 가 만든 모양: camelCase risk + watch_bot).
        let state = json!({
            "risk": {"entryWindow": {"enabled": true, "allow_entry_after_hhmm": "09:30"}},
            "watchBot": {"time_window": {"allow_entry_after_hhmm": "10:00"}},
        });
        let state_only = validate_import_builder_state(&state);
        assert_eq!(state_only.warnings.iter().filter(|w| w.contains(CONFLICT)).count(), 1, "{:?}", state_only.warnings);
        let both = validate_request_body(&json!({"yaml": yaml, "builder_state": state}).to_string());
        assert_eq!(both.warnings.iter().filter(|w| w.contains(CONFLICT)).count(), 1, "{:?}", both.warnings);
        assert_eq!(both.warnings.len(), single.warnings.len().max(state_only.warnings.len()));
        let unique: std::collections::BTreeSet<_> = both.warnings.iter().collect();
        assert_eq!(unique.len(), both.warnings.len());
    }

    /// allow_overnight=false 단독(강제 청산 시각 없음)은 validate·import 에서도 job 저장과 같이 거절된다.
    #[test]
    fn allow_overnight_false_alone_is_rejected_on_all_import_paths() {
        let yamls = [
            ("watch_bot:\n  time_window:\n    allow_overnight: false\n", "watch_bot:\n  time_window:\n    allow_overnight: false\n    force_exit_at_hhmm: \"15:20\"\n"),
            ("risk:\n  entry_window:\n    enabled: true\n    allow_overnight: false\n", "risk:\n  entry_window:\n    enabled: true\n    allow_overnight: false\n  time_stop:\n    enabled: true\n    force_exit_at_hhmm: \"15:20\"\n"),
        ];
        let graph = json!({"algorithm": {"graph": {"entryTrigger": "bar_close", "nodes": [], "edges": []}}});
        let state = |window: Value| {
            let mut s = graph.clone();
            s["risk"] = json!({"entryWindow": window});
            s
        };
        let expect_rejected = |report: &ValidationReport, path: &str| {
            assert!(!report.valid, "{path}: {:?}", report.errors);
            assert!(
                report.errors.iter().any(|e| e.contains("RISK_POLICY_UNRESOLVED") && e.contains("force_exit_at_hhmm")),
                "{path}: {:?}", report.errors,
            );
        };
        for (alone, with_exit) in yamls {
            let (alone, with_exit) = (with(alone), with(with_exit));
            expect_rejected(&validate_import_yaml(&alone), "validate_import_yaml");
            expect_rejected(&validate_request_body(&json!({"yaml": alone}).to_string()), "validate_request_body");
            let ok = validate_import_yaml(&with_exit);
            assert!(ok.valid, "{:?}", ok.errors);
            assert!(validate_request_body(&json!({"yaml": with_exit}).to_string()).valid);
        }
        let alone = state(json!({"enabled": true, "allowOvernight": false}));
        expect_rejected(&validate_import_builder_state(&alone), "validate_import_builder_state");
        expect_rejected(&validate_request_body(&json!({"builder_state": alone}).to_string()), "builder_state body");
        let mut with_exit = alone.clone();
        with_exit["risk"]["timeStop"] = json!({"enabled": true, "forceExitAtHhmm": "15:20"});
        let ok = validate_import_builder_state(&with_exit);
        assert!(ok.valid, "{:?}", ok.errors);
    }

    #[test]
    fn builder_state_only_does_not_use_extract_yaml() {
        let valid = json!({"builder_state": {"algorithm": {"graph": {"entryTrigger": "bar_close", "nodes": [], "edges": []}}}});
        let report = validate_request_body(&valid.to_string());
        assert!(report.valid, "{:?}", report.errors);
        // 잘못된 builder_state 는 YAML 파싱 오류가 아니라 builder_state 오류로 거부된다.
        let bad = json!({"builder_state": {"maxPositionSize": 5}});
        let report = validate_request_body(&bad.to_string());
        assert!(!report.valid);
        assert!(report.errors.iter().any(|e| e.contains("max_position_size")), "{:?}", report.errors);
        assert!(report.errors.iter().all(|e| !e.contains("yaml") && !e.contains("did not find")), "{:?}", report.errors);
    }

    /// 공식 템플릿 14종을 frontend `parseYamlToBuilderState` 로 만든 builder_state 도 통과해야 한다.
    /// 픽스처: contracts/fixtures/builder-state-templates (frontend 변환 결과를 그대로 보관).
    #[test]
    fn all_official_templates_are_valid_as_builder_state() {
        let dir = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../contracts/fixtures/builder-state-templates");
        let mut count = 0;
        for entry in std::fs::read_dir(&dir).unwrap() {
            let path = entry.unwrap().path();
            if !path.to_string_lossy().ends_with(".builder.json") {
                continue;
            }
            let state: Value = serde_json::from_str(&std::fs::read_to_string(&path).unwrap()).unwrap();
            let report = validate_import_builder_state(&state);
            assert!(report.valid, "{}: {:?}", path.display(), report.errors);
            let body = json!({"yaml": null, "builder_state": state}).to_string();
            assert!(validate_request_body(&body).valid, "{}", path.display());
            count += 1;
        }
        assert_eq!(count, 14);
    }

    const BAD_EXPR_GRAPH: &str = r#"
metadata:
  name: bad expression
strategy:
  id: bad_expression
  graph:
    nodes:
      - {id: trig, kind: trigger, data: {trigger: bar_close}}
      - {id: gate, kind: condition, data: {mode: expression, expression: "close > ) 1"}}
      - {id: buy, kind: action, data: {action: buy}}
    edges:
      - {id: e1, source: trig, target: gate}
      - {id: e2, source: gate, target: buy, branch: "true"}
"#;

    /// F1-WTS 연동: 잘못된 expression 은 가져오기 검증에서 EXPRESSION_INVALID 로 거부된다.
    #[test]
    fn invalid_expression_is_rejected_on_import() {
        let report = validate_import_yaml(BAD_EXPR_GRAPH);
        assert!(!report.valid, "{:?}", report);
        assert!(report.errors.iter().any(|e| e.contains("EXPRESSION_INVALID")), "{:?}", report.errors);

        let state = json!({"algorithm": {"graph": {
            "entryTrigger": "bar_close",
            "nodes": [
                {"id": "trig", "kind": "trigger", "data": {"trigger": "bar_close"}},
                {"id": "gate", "kind": "condition", "data": {"mode": "expression", "expression": "close > ) 1"}},
                {"id": "buy", "kind": "action", "data": {"action": "buy"}}
            ],
            "edges": [
                {"source": "trig", "target": "gate"},
                {"source": "gate", "target": "buy", "branch": "true"}
            ]
        }}});
        let report = validate_import_builder_state(&state);
        assert!(!report.valid, "{:?}", report);
        assert!(report.errors.iter().any(|e| e.contains("EXPRESSION_INVALID")), "{:?}", report.errors);
    }

    /// #130 연동: stop_loss 가 켜져 있는데 percent 가 없으면 조용히 통과시키지 않고 거부한다.
    #[test]
    fn stop_loss_enabled_without_percent_is_rejected_on_import() {
        let report = validate_import_yaml(&with("risk:\n  stop_loss:\n    enabled: true\n"));
        assert!(!report.valid, "{:?}", report);
        assert!(report.errors.iter().any(|e| e.contains("RISK_FIELD_INVALID")), "{:?}", report.errors);

        let mut state: Value = json!({});
        state["risk"] = json!({"stopLoss": {"enabled": true}});
        let report = validate_import_builder_state(&state);
        assert!(!report.valid, "{:?}", report);
    }

    #[test]
    fn raw_yaml_body_stays_backward_compatible() {
        assert!(validate_request_body(BASE).valid);
        assert!(!validate_request_body("not: [valid").valid);
    }

    #[test]
    fn candlestick_condition_yaml_is_valid_and_empty_pattern_is_rejected() {
        let yaml = r#"
version: "1.2"
metadata:
  name: candle
strategy:
  id: candle
  candlesticks:
    - {id: engulfing, alias: bull}
  entry:
    logic: AND
    conditions:
      - {candlestick: bull, signal: bullish}
  exit:
    logic: OR
    conditions:
      - {candlestick: bull, signal: detected}
"#;
        let report = validate_import_yaml(yaml);
        assert!(report.valid, "{:?}", report.errors);

        let empty = yaml.replace("candlestick: bull, signal: bullish", "candlestick: \"  \", signal: bullish");
        let report = validate_import_yaml(&empty);
        assert!(!report.valid, "blank candlestick pattern must stay fail-closed");
        assert!(report.errors.iter().any(|e| e.contains("incomplete condition")), "{:?}", report.errors);
    }

    fn indicator_yaml(indicator_id: &str, timeframe: &str) -> String {
        let base = BASE.replace(
            "id: sma\n      alias: fast\n      params: {period: 5}\n    - id: sma\n      alias: slow\n      params: {period: 20}",
            &format!(
                "id: {indicator_id}\n      alias: fast\n      params: {{period: 5}}\n    - id: {indicator_id}\n      alias: slow\n      params: {{period: 20}}"
            ),
        );
        format!("{base}watch_bot:\n  signal_timeframe: {timeframe}\n")
    }

    fn indicator_builder_state(indicator_id: &str, timeframe: &str) -> Value {
        json!({
            "watchBot": {"signal_timeframe": timeframe},
            "algorithm": {"graph": {
                "entryTrigger": "bar_close",
                "nodes": [
                    {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
                    {"id": "ind", "kind": "indicator", "title": "ind", "data": {
                        "indicator_id": indicator_id, "alias": "ind", "output": "value",
                        "params": {"period": 10}
                    }},
                    {"id": "buy", "kind": "action", "data": {"action": "buy"}}
                ],
                "edges": [
                    {"source": "trigger", "target": "ind"},
                    {"source": "ind", "target": "buy"}
                ]
            }}
        })
    }

    #[test]
    fn minute_unconfirmed_indicators_surface_reproducibility_warnings_on_yaml_and_builder_state() {
        for indicator_id in ["kama", "supertrend", "dema"] {
            let yaml = indicator_yaml(indicator_id, "5m");
            let report = validate_import_yaml(&yaml);
            assert!(report.valid, "{indicator_id} yaml: {:?}", report.errors);
            assert!(
                report.warnings.iter().any(|w| w.contains("MINUTE_REPRODUCIBILITY") && w.contains("수렴 범위 미확인")),
                "{indicator_id} yaml: {:?}",
                report.warnings
            );

            let state = indicator_builder_state(indicator_id, "5m");
            let report = validate_import_builder_state(&state);
            assert!(report.valid, "{indicator_id} builder: {:?}", report.errors);
            assert!(
                report.warnings.iter().any(|w| w.contains("MINUTE_REPRODUCIBILITY") && w.contains("수렴 범위 미확인")),
                "{indicator_id} builder: {:?}",
                report.warnings
            );

            let both = validate_request_body(&json!({"yaml": yaml, "builder_state": state}).to_string());
            assert!(both.valid, "{indicator_id} both: {:?}", both.errors);
            assert_eq!(
                both.warnings.iter().filter(|w| w.contains("MINUTE_REPRODUCIBILITY")).count(),
                1,
                "{indicator_id} both: {:?}",
                both.warnings
            );
        }
    }

    #[test]
    fn daily_and_confirmed_minute_indicators_have_no_reproducibility_warning() {
        for (indicator_id, timeframe) in [
            ("kama", "1d"),
            ("sma", "5m"),
            ("ema", "5m"),
            ("rsi", "5m"),
        ] {
            let report = validate_import_yaml(&indicator_yaml(indicator_id, timeframe));
            assert!(report.valid, "{indicator_id}/{timeframe}: {:?}", report.errors);
            assert!(
                !report.warnings.iter().any(|w| w.contains("MINUTE_REPRODUCIBILITY")),
                "{indicator_id}/{timeframe}: {:?}",
                report.warnings
            );

            let state = indicator_builder_state(indicator_id, timeframe);
            let report = validate_import_builder_state(&state);
            assert!(report.valid, "{indicator_id}/{timeframe} builder: {:?}", report.errors);
            assert!(
                !report.warnings.iter().any(|w| w.contains("MINUTE_REPRODUCIBILITY")),
                "{indicator_id}/{timeframe} builder: {:?}",
                report.warnings
            );
        }
    }

    #[test]
    fn r4_empty_exit_conditions_and_time_stop_else_if_pass_import_validation() {
        // 1) volatility_trailing starter (empty exit.conditions, protection-only exit)
        let volatility_trailing = r#"
version: "1.2"
metadata:
  name: "20일 최고가 돌파"
strategy:
  id: volatility_trailing_test
  builder_mode: stage_builder
  indicators:
    - { id: highest, alias: hh20, params: { period: 20, source: high } }
  entry:
    logic: AND
    conditions:
      - { indicator: close, operator: greater_than, compare_to: hh20 }
  exit:
    logic: OR
    conditions: []
risk:
  stop_loss: { enabled: true, percent: 5 }
  trailing_stop: { enabled: true, percent: 8 }
"#;
        let report = validate_import_yaml(volatility_trailing);
        assert!(report.valid, "volatility_trailing: {:?}", report.errors);

        // 2) Re-serialized surge_breakout_breakeven_1m / surge_breakout_trailing_1m with explicit empty exit.conditions
        let dir = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../backtester/templates");
        for name in ["surge_breakout_breakeven_1m.kis.yaml", "surge_breakout_trailing_1m.kis.yaml"] {
            let raw = std::fs::read_to_string(dir.join(name)).unwrap();
            let mut val: serde_yaml::Value = serde_yaml::from_str(&raw).unwrap();
            val["strategy"]["exit"] = serde_yaml::from_str("logic: OR\nconditions: []\n").unwrap();
            let dumped = serde_yaml::to_string(&val).unwrap();
            let r = validate_import_yaml(&dumped);
            assert!(r.valid, "{name} re-serialized with empty exit: {:?}", r.errors);
        }

        // 3) Cleared-stage state_write graph (empty exit.conditions + dormant loop edge to state_write)
        let cleared_state_write = r#"
version: "1.2"
metadata: { name: "cleared_state_write" }
strategy:
  id: cleared_state_write
  builder_mode: algorithm_graph
  state:
    scope: per_symbol
    variables:
      - { id: state_flag, name: flag, value_type: number, initial_value: 0, scope: per_symbol }
  entry:
    logic: AND
    conditions:
      - { indicator: close, operator: greater_than, value: 100 }
  exit:
    logic: OR
    conditions: []
  graph:
    entry_trigger: bar_close
    entrypoints: [{ id: trigger_bar_close, trigger: bar_close }]
    nodes:
      - { id: trigger_bar_close, kind: trigger, data: { mode: trigger, trigger: bar_close } }
      - { id: entry_position_gate, kind: condition, data: { mode: expression, expression: 'state.position_state == "flat"' } }
      - { id: condition_entry_group, kind: condition, data: { mode: logic_group, logic: AND, condition_count: 1 } }
      - { id: entry_condition_1, kind: condition, data: { mode: condition, left_type: price, left_price_field: close, operator: greater_than, right_type: value, right_value: 100 } }
      - { id: action_buy, kind: action, data: { mode: action, action: buy } }
      - { id: trading_window, kind: flow, data: { flow: trading_window } }
      - { id: action_sell, kind: action, data: { mode: action, action: sell } }
      - { id: state_write_exit_flag, kind: state, data: { state_action: write, variable: flag, write_mode: overwrite, write_expression: "0" } }
    edges:
      - { id: e1, source: trigger_bar_close, target: entry_position_gate, branch: default }
      - { id: e2, source: entry_position_gate, target: entry_condition_1, branch: "true" }
      - { id: e3, source: entry_condition_1, target: condition_entry_group, branch: default }
      - { id: e4, source: condition_entry_group, target: action_buy, branch: "true" }
      - { id: e5, source: trigger_bar_close, target: trading_window, branch: default }
      - { id: e6, source: trading_window, target: action_sell, branch: loop }
      - { id: e7, source: action_sell, target: state_write_exit_flag, branch: default }
"#;
        let r = validate_import_yaml(cleared_state_write);
        assert!(r.valid, "cleared_state_write: {:?}", r.errors);

        // 4) time_stop (max_bars & max_days) + ELSE IF
        for (label, ts_risk, node_data) in [
            ("max_bars", "time_stop: { enabled: true, max_bars: 5 }", "{ rule: time_stop, max_bars: 5 }"),
            ("max_days", "time_stop: { enabled: true, max_days: 3 }", "{ rule: time_stop }"),
        ] {
            let graph_yaml = format!(
                r#"
version: "1.2"
metadata: {{ name: "time_stop_{label}" }}
strategy:
  id: time_stop_{label}
  builder_mode: algorithm_graph
  entry:
    logic: AND
    conditions:
      - {{ indicator: close, operator: greater_than, value: 100 }}
  exit:
    logic: OR
    conditions: []
  graph:
    entry_trigger: bar_close
    entrypoints: [{{ id: trigger_bar_close, trigger: bar_close }}]
    nodes:
      - {{ id: trigger_bar_close, kind: trigger, data: {{ mode: trigger, trigger: bar_close }} }}
      - {{ id: entry_position_gate, kind: condition, data: {{ mode: expression, expression: 'state.position_state == "flat"' }} }}
      - {{ id: condition_entry_group, kind: condition, data: {{ mode: logic_group, logic: AND, condition_count: 1 }} }}
      - {{ id: entry_condition_1, kind: condition, data: {{ mode: condition, left_type: price, left_price_field: close, operator: greater_than, right_type: value, right_value: 100 }} }}
      - {{ id: action_buy, kind: action, data: {{ mode: action, action: buy }} }}
      - {{ id: else_cond_entry_b1, kind: condition, data: {{ mode: expression, expression: 'close > 200' }} }}
      - {{ id: else_act_entry_b1, kind: action, data: {{ mode: action, action: buy }} }}
      - {{ id: trading_window, kind: flow, data: {{ flow: trading_window }} }}
      - {{ id: risk_time_stop, kind: risk, data: {node_data} }}
      - {{ id: action_sell, kind: action, data: {{ mode: action, action: sell }} }}
    edges:
      - {{ id: e1, source: trigger_bar_close, target: entry_position_gate, branch: default }}
      - {{ id: e2, source: entry_position_gate, target: entry_condition_1, branch: "true" }}
      - {{ id: e3, source: entry_condition_1, target: condition_entry_group, branch: default }}
      - {{ id: e4, source: condition_entry_group, target: action_buy, branch: "true" }}
      - {{ id: e5, source: condition_entry_group, target: else_cond_entry_b1, branch: "false" }}
      - {{ id: e6, source: else_cond_entry_b1, target: else_act_entry_b1, branch: "true" }}
      - {{ id: e7, source: trigger_bar_close, target: trading_window, branch: default }}
      - {{ id: e8, source: trading_window, target: risk_time_stop, branch: "true" }}
      - {{ id: e9, source: risk_time_stop, target: action_sell, branch: "true" }}
risk:
  {ts_risk}
"#
            );
            let r = validate_import_yaml(&graph_yaml);
            assert!(r.valid, "time_stop_{label}: {:?}", r.errors);
        }
    }

    #[test]
    fn r5_major2_hhmm_valid_and_omitted_pass_import_validation() {
        let base_prefix = r#"version: "1.2"
metadata:
  name: HHMM 테스트
strategy:
  id: hhmm_test
  builder_mode: stage_builder
  entry:
    logic: AND
    conditions:
      - indicator: close
        operator: greater_than
        value: 100
  exit:
    logic: OR
    conditions: []
"#;
        // 1) Omitted force_exit_at_hhmm with max_bars=5 passes
        let omitted = format!("{base_prefix}risk:\n  time_stop:\n    enabled: true\n    max_bars: 5\n");
        let r_omitted = validate_import_yaml(&omitted);
        assert!(r_omitted.valid, "omitted force_exit_at_hhmm: {:?}", r_omitted.errors);

        // 2) Normalized HH:MM ("15:15", "09:05", "15:00") passes
        let valid_hhmm = format!(
            "{base_prefix}risk:\n  time_stop:\n    enabled: true\n    max_bars: 5\n    force_exit_at_hhmm: \"15:15\"\n  entry_window:\n    enabled: true\n    allow_entry_after_hhmm: \"09:05\"\n    allow_entry_before_hhmm: \"15:00\"\n    allow_overnight: true\n"
        );
        let r_valid = validate_import_yaml(&valid_hhmm);
        assert!(r_valid.valid, "valid HH:MM: {:?}", r_valid.errors);

        // 3) Invalid "25:99" is rejected by time_window/hhmm validation
        let invalid_hhmm = format!(
            "{base_prefix}risk:\n  time_stop:\n    enabled: true\n    force_exit_at_hhmm: \"25:99\"\n"
        );
        let r_invalid = validate_import_yaml(&invalid_hhmm);
        assert!(!r_invalid.valid, "expected invalid 25:99 to be rejected: {:?}", r_invalid);
    }
}
