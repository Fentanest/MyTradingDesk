//! BT editor pre-check ↔ WTS watch bot: the shared vector
//! `contracts/strategy/fixtures/wts-compatibility-cases.json` (byte-identical in both
//! repositories) is run through this repository's real parser, risk policy,
//! `build_strategy_execution` (→ `build_plan_from_strategy`) and
//! `validate_minute_reproducibility`. `incompatible` cases must be refused here with the
//! recorded code; `compatible`/`warning` cases must be accepted.
use std::collections::BTreeMap;

use serde_json::Value;

use crate::graph_runtime::risk_policy::{EffectiveRiskPolicy, JobRiskPolicy};
use crate::strategy::StrategyExecution;

fn wts_verdict(yaml: &str, interval: &str, market: &str) -> Result<(), String> {
    let doc = crate::parser::parse_yaml_str(yaml).map_err(|e| format!("PARSE: {e}"))?;
    let policy = EffectiveRiskPolicy::resolve(&doc, &JobRiskPolicy::default());
    if let Some(message) = policy.unresolved.iter().find(|m| !policy.job_resolvable_conflicts.contains(m)) {
        return Err(format!("RISK_POLICY_UNRESOLVED: {message}"));
    }
    policy.validate_policy_rules(true)?;
    let execution = crate::strategy::build_strategy_execution(&doc, &BTreeMap::new())?;
    let venue = (!market.eq_ignore_ascii_case("us")).then_some("J");
    use crate::c1_preparation::preparation::validate_minute_reproducibility as minute;
    match &execution {
        StrategyExecution::Graph(plan) => {
            minute(interval, market, venue, [None, None], Some(plan))?;
            crate::graph_runtime::model::validate_daily_moving_average_periods(plan, interval)?;
        }
        StrategyExecution::Legacy { entry, trading, exit } => {
            minute(interval, market, venue, [entry.as_ref(), trading.as_ref()], None)?;
            minute(interval, market, venue, [exit.as_ref(), None], None)?;
        }
    }
    Ok(())
}

#[test]
fn shared_compatibility_vector_matches_the_real_watch_bot_rules() {
    let fixture: Value = serde_json::from_str(include_str!("../../../../../contracts/strategy/fixtures/wts-compatibility-cases.json")).unwrap();
    let cases = fixture["cases"].as_array().unwrap();
    assert!(cases.len() >= 10);
    let mut failures = Vec::new();
    for case in cases {
        let id = case["id"].as_str().unwrap();
        let verdict = wts_verdict(
            case["yaml"].as_str().unwrap(),
            case["signal_timeframe"].as_str().unwrap(),
            case["market"].as_str().unwrap(),
        );
        let expects_accept = case["wts_accepts"].as_bool().unwrap();
        match (&verdict, expects_accept) {
            (Ok(()), true) => {}
            (Err(error), false) => {
                let code = case["expected_code"].as_str().unwrap();
                if !error.contains(code) { failures.push(format!("{id}: refused without {code}: {error}")); }
            }
            (Ok(()), false) => failures.push(format!("{id}: WTS accepted a case the vector marks incompatible")),
            (Err(error), true) => failures.push(format!("{id}: WTS refused a case the vector marks acceptable: {error}")),
        }
    }
    assert!(failures.is_empty(), "\n{}", failures.join("\n"));
}
