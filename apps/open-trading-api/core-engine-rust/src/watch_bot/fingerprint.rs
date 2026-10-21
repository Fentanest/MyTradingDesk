//! SPL-S4B: contract path projection, then RFC 8785 JCS + SHA-256.
use super::*;
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
use std::collections::BTreeMap;

fn remove(value: &mut Value, keys: &str) {
    if let Some(object) = value.as_object_mut() {
        for key in keys.split_whitespace() { object.remove(key); }
    }
}
fn omit_nulls(value: &mut Value) {
    match value {
        Value::Object(object) => {
            object.retain(|_, v| !v.is_null());
            for v in object.values_mut() { omit_nulls(v); }
        }
        Value::Array(items) => for v in items { omit_nulls(v); },
        _ => (),
    }
}
pub(super) fn document_digest(mut document: Value, params: &BTreeMap<String, Value>, timeframe: &str, session: &str) -> Result<String, String> {
    // U7 null = missing must also precede U1 default insertion.
    omit_nulls(&mut document);
    let mut yaml = serde_yaml::to_value(document).map_err(|e| e.to_string())?;
    crate::parser::normalization::normalize_document(&mut yaml)?;
    let effective = crate::param_resolution::effective_params(&yaml, params)?;
    for (name, value) in effective { yaml["strategy"]["params"][name.as_str()]["default"] = value; }
    let mut doc = serde_json::to_value(yaml).map_err(|e| e.to_string())?;
    remove(&mut doc, "metadata ui");
    let strategy = &mut doc["strategy"];
    remove(strategy, "id category version param_groups");
    if let Some(params) = strategy["params"].as_object_mut() {
        for definition in params.values_mut() {
            remove(definition, "title label description runtime_input group");
            if let Some(options) = definition["options"].as_array_mut() {
                for option in options { remove(option, "label"); }
            }
        }
    }
    if let Some(items) = strategy["indicators"].as_array_mut() {
        for item in items { remove(item, "name note"); }
    }
    if let Some(items) = strategy.pointer_mut("/graph/nodes").and_then(Value::as_array_mut) {
        for item in items {
            remove(item, "title subtitle description position");
            remove(&mut item["data"], "param_group");
        }
    }
    if let Some(items) = strategy.pointer_mut("/graph/edges").and_then(Value::as_array_mut) {
        for item in items { remove(item, "label"); }
    }
    if let Some(items) = strategy.pointer_mut("/state/variables").and_then(Value::as_array_mut) {
        for item in items { remove(item, "id"); }
    }
    remove(&mut doc["watch_bot"], "note");
    omit_nulls(&mut doc);
    let input = json!({"document": doc, "signal_timeframe": timeframe, "session": session});
    let bytes = serde_jcs::to_vec(&input).map_err(|e| e.to_string())?;
    Ok(hex::encode(Sha256::digest(bytes)))
}

pub(super) fn digest(state: &EngineState, config: &WatchBotJobConfig) -> Result<String, String> {
    let document = if let Some(builder) = &config.builder_state {
        super::fingerprint_builder::document(builder)?
    } else {
        // Read the normalized document itself: the AST intentionally discards
        // some preserved document keys and must not be used as the hash source.
        let raw = crate::strategy_candidates(&state.data_root, &config.strategy_id).into_iter()
            .find_map(|p| std::fs::read_to_string(p).ok())
            .ok_or_else(|| format!("전략을 찾을 수 없습니다: {}", config.strategy_id))?;
        serde_yaml::from_str::<Value>(&raw).map_err(|e| e.to_string())?
    };
    document_digest(document, &config.params, &config.signal_timeframe, config.market_session.as_deref().unwrap_or_default())
}

pub(super) fn validate_combination(state: &EngineState, config: &WatchBotJobConfig) -> Result<(), String> {
    if config.use_broker_stop {
        let runtime = resolve_job_runtime(state, config)?;
        let (settings, _) = super::protect_ledger::settings(&runtime);
        // Presence is forbidden even for a disabled regime block.
        let present = if let Some(builder) = &config.builder_state {
            !builder["risk"]["regimeGuard"]["bullSellFraction"].is_null()
        } else {
            crate::load_strategy_doc(state, &config.strategy_id).map_err(|e| e.to_string())?
                .risk.and_then(|r| r.regime_guard).is_some_and(|r| r.bull_sell_fraction.is_some())
        };
        if present || settings.regime.is_some_and(|r| r.bull_sell_fraction.is_some()) {
            return Err("RISK_BROKER_STOP_FRACTION_UNSUPPORTED: regime_guard.bull_sell_fraction + use_broker_stop: '브로커 잔류 보호스톱'과 '강세장 일반 매도 비율'은 함께 쓸 수 없습니다 — 둘 중 하나를 빼세요".into());
        }
    }
    Ok(())
}

fn same_scope(a: &WatchBotJobConfig, b: &WatchBotJobConfig) -> bool {
    // Account selection is server-owned per provider. Live peers include other
    // workspaces; simulated workspaces remain separate virtual accounts.
    a.execution_provider == b.execution_provider && a.execution_profile == b.execution_profile && a.dry_run == b.dry_run
}
pub(super) fn validate_duplicate(state: &EngineState, candidate: &WatchBotPersistedJob, jobs: &[WatchBotPersistedJob]) -> Result<(), String> {
    let fingerprint = digest(state, &candidate.config)?;
    for other in jobs {
        if !(other.config.enabled || other.runtime.status == "running") || !same_scope(&candidate.config, &other.config) { continue; }
        // Duplicate cleanup cannot buy, so it must not block the original job.
        if other.runtime.buy_halt.as_ref().is_some_and(|halt| halt.reason == "DUPLICATE_STRATEGY_FINGERPRINT") { continue; }
        let overlap: Vec<_> = candidate.config.stocks.iter().filter(|s| other.config.stocks.iter().any(|o| o.code.eq_ignore_ascii_case(&s.code))).map(|s| s.code.clone()).collect();
        if !overlap.is_empty() && fingerprint == digest(state, &other.config)? {
            return Err(format!("STRATEGY_DUPLICATE_ACTIVE: {} ({})", other.config.name, overlap.join(", ")));
        }
    }
    Ok(())
}

pub(super) fn revalidate_restart(state: &EngineState, jobs: &mut [WatchBotPersistedJob]) -> bool {
    let mut indices: Vec<_> = (0..jobs.len()).collect();
    indices.sort_by(|&a, &b| jobs[a].config.created_at.cmp(&jobs[b].config.created_at).then(jobs[a].config.id.cmp(&jobs[b].config.id)));
    let mut accepted = Vec::new();
    let mut changed = false;
    for index in indices {
        let job = &mut jobs[index];
        // Disabled saved jobs also need the strategy's read-only display limit.
        if let Ok(runtime) = resolve_job_runtime(state, &job.config) {
            let limit = super::protect_ledger::settings(&runtime).1;
            changed |= job.runtime.max_daily_buys_per_symbol != limit;
            job.runtime.max_daily_buys_per_symbol = limit;
        }
        if !job.config.enabled { continue; }
        if let Err(error) = validate_combination(state, &job.config).and_then(|_| digest(state, &job.config).map(|_| ())) {
            job.config.enabled = false;
            job.runtime.status = "error".into();
            job.runtime.last_error = Some(error);
            changed = true;
            continue;
        }
        if let Err(error) = validate_duplicate(state, job, &accepted) {
            if job.runtime.buy_halt.is_none() {
                job.runtime.buy_halt = Some(super::model::WatchBotBuyHalt { reason: "DUPLICATE_STRATEGY_FINGERPRINT".into(), since: now_rfc3339() });
            }
            job.runtime.last_error = Some(error);
            changed = true;
        }
        accepted.push(job.clone());
        changed |= finish_halted(job);
    }
    changed
}

pub(super) fn finish_halted(job: &mut WatchBotPersistedJob) -> bool {
    let Some(halt) = &job.runtime.buy_halt else { return false; };
    if !job.config.enabled || job.stocks.iter().any(|r| r.strategy_qty.unwrap_or_default() > 0)
        || job.ownership.positions.values().any(|p| p.accounting.strategy_qty.unwrap_or_default() > 0)
        || !job.ownership.ambiguous_symbols.is_empty()
        || super::ownership::job_has_active_owned_intents(job) { return false; }
    job.config.enabled = false;
    job.runtime.status = "stopped".into();
    job.runtime.last_error = Some(halt.reason.clone());
    job.runtime.recovery_note = Some(format!("{}: 보유·미해결 주문이 없어 종료했습니다.", halt.reason));
    true
}
