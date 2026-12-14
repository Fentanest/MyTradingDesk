//! W3: derived broker-stop prices, slippage buffer and the pure pre-cancel
//! invariants of the trailing ratchet. Nothing here talks to a broker; the only
//! mutation chain is `broker_stop.rs` Preflight → Cancel → Observation::cancellation
//! → restore. No amend/modify TR exists anywhere in this path.
use super::broker_stop::Phase;
use super::super::{execution_quality, WatchBotMoney, WatchBotStockRuntime};
use crate::graph_runtime::model::{RuntimeRiskSettings, StopLossBasis};

pub(in crate::watch_bot) const MAX_SLIPPAGE_PCT: f64 = 10.0;

fn valid(value: f64) -> bool {
    value.is_finite() && value > 0.0
}

fn state_f64(row: &WatchBotStockRuntime, key: &str) -> Option<f64> {
    row.graph_state.get(key).and_then(serde_json::Value::as_f64).filter(|v| valid(*v))
}

/// Raw (display-currency) broker-stop trigger + derivation source tag.
/// Source tags: `"explicit"` (명시값), `"trailing_stop"` (추적), `"stop_loss_atr"` (ATR),
/// `"stop_loss"` (전략 손절). Priority: explicit `protective_stop_price` first, then the
/// highest valid strategy-derived protection line.
pub(in crate::watch_bot) fn derive_broker_stop_trigger_with_source(
    explicit: Option<f64>,
    risk: Option<&RuntimeRiskSettings>,
    row: &WatchBotStockRuntime,
    position: Option<(u64, f64)>,
    entry_atr_override: Option<f64>,
) -> Option<(f64, bool, &'static str)> {
    if let Some(price) = explicit.filter(|p| valid(*p)) {
        return Some((price, true, "explicit"));
    }
    let (qty, avg) = match position {
        Some((qty, avg)) => (qty, avg),
        None => (row.strategy_qty.filter(|q| *q > 0)?, row.strategy_avg_entry_price?),
    };
    if qty == 0 || !valid(avg) {
        return None;
    }
    let mut candidates: Vec<(f64, &'static str)> = Vec::new();
    if position.is_none() {
        if let Some(level) = row.protect.exit_level {
            candidates.push((level, "trailing_stop"));
        }
    }
    if let Some(risk) = risk {
        if let Some(rule) = risk.stop_loss_atr {
            if let (Some(atr), true) = (
                entry_atr_override.filter(|v| valid(*v)).or_else(|| state_f64(row, "entry_atr")),
                valid(rule.multiplier),
            ) {
                candidates.push((avg - atr * rule.multiplier, "stop_loss_atr"));
            }
        } else if let Some(pct) = risk.stop_loss_pct.filter(|p| valid(*p)) {
            match risk.stop_loss_basis {
                StopLossBasis::EntryPct => candidates.push((avg * (1.0 - pct / 100.0), "stop_loss")),
                StopLossBasis::EquityPct => {
                    if let Some(equity) = state_f64(row, "account_equity") {
                        candidates.push((avg - equity * pct / 100.0 / qty as f64, "stop_loss"));
                    }
                }
            }
        }
    }
    candidates
        .into_iter()
        .filter(|(p, _)| valid(*p))
        .max_by(|(a, _), (b, _)| a.total_cmp(b))
        .map(|(p, source)| (p, false, source))
}

/// Raw (display-currency) broker-stop trigger. Priority: explicit
/// `protective_stop_price` (unchanged pre-W3 behaviour), then the highest valid
/// strategy-derived protection line. `position` overrides the row's holding for
/// a fresh entry whose fill is not booked yet. `None` = no broker stop.
pub(in crate::watch_bot) fn derive_broker_stop_trigger(
    explicit: Option<f64>,
    risk: Option<&RuntimeRiskSettings>,
    row: &WatchBotStockRuntime,
    position: Option<(u64, f64)>,
    entry_atr_override: Option<f64>,
) -> Option<(f64, bool)> {
    derive_broker_stop_trigger_with_source(explicit, risk, row, position, entry_atr_override)
        .map(|(price, explicit, _)| (price, explicit))
}

/// US prices from $1.00 up trade on a $0.01 tick; below that the $0.0001 grid is kept.
pub(in crate::watch_bot) fn floor_us_tick(usd4: u64) -> u64 {
    if usd4 >= 10_000 { usd4 / 100 * 100 } else { usd4 }
}

fn floor_krx_tick(price: u64) -> u64 {
    let tick = execution_quality::krx_tick_size(price).max(1);
    price / tick * tick
}

/// Ledger-unit `(trigger, limit)` (KR: won, US: USD×10_000). Slippage `None`/0 keeps
/// `limit == trigger`; otherwise the limit is floored onto the tick grid and must
/// satisfy `0 < limit <= trigger` or the whole stop is refused (`None`).
pub(in crate::watch_bot) fn broker_stop_ledger_prices(
    raw_trigger: f64,
    explicit: bool,
    slippage_pct: Option<f64>,
    money: WatchBotMoney,
) -> Option<(u64, u64)> {
    if !valid(raw_trigger) {
        return None;
    }
    let trigger = if money.is_us() {
        let raw = if explicit { raw_trigger } else { (raw_trigger * 10_000.0).floor() / 10_000.0 };
        let exact = WatchBotMoney::to_ledger_usd4_exact(raw)?;
        if explicit { exact } else { floor_us_tick(exact) }
    } else if explicit {
        raw_trigger.round().max(1.0) as u64
    } else {
        floor_krx_tick(raw_trigger.floor().max(1.0) as u64).max(1)
    };
    if trigger == 0 {
        return None;
    }
    let limit = match slippage_pct {
        None => trigger,
        Some(s) if s == 0.0 => trigger,
        Some(s) if s.is_finite() && s > 0.0 && s <= MAX_SLIPPAGE_PCT => {
            let raw = (trigger as f64 * (1.0 - s / 100.0)).floor();
            if !(raw >= 1.0) {
                return None;
            }
            let raw = raw as u64;
            if money.is_us() { floor_us_tick(raw) } else { floor_krx_tick(raw) }
        }
        Some(_) => return None,
    };
    (limit > 0 && limit <= trigger).then_some((trigger, limit))
}

/// Everything the five pre-cancel invariants need. Built by the caller from the
/// job; `current_trigger` comes from the broker preflight of the resting stop.
pub(in crate::watch_bot) struct RatchetInputs<'a> {
    pub provider: &'a str,
    pub market: &'a str,
    pub kill_switch: bool,
    pub halted: bool,
    pub scope_blocked: bool,
    pub session_open: bool,
    pub venue_confirmed: bool,
    pub protection_phase: Option<Phase>,
    pub unresolved_live_intent: bool,
    pub latched: bool,
    pub resting_order_present: bool,
    pub current_trigger: Option<u64>,
    pub desired: Option<(u64, u64)>,
    pub live_price: Option<u64>,
}

/// Single pure gate. `Err(code)` ⇒ no cancel is sent and the resting stop is untouched.
pub(in crate::watch_bot) fn check_ratchet_preconditions(i: &RatchetInputs) -> Result<(u64, u64), &'static str> {
    // 1. supported combination only
    if !core_engine_rust::broker_stop_contract::is_supported(i.provider, i.market) {
        return Err("unsupported_combination");
    }
    // 2. session / halt state
    if i.kill_switch || i.halted || i.scope_blocked || !i.session_open || !i.venue_confirmed {
        return Err("session_or_halt");
    }
    // 3. quiescent residual stop
    if !i.resting_order_present
        || i.unresolved_live_intent
        || i.latched
        || i.protection_phase.as_ref().is_some_and(|p| !matches!(p, Phase::Active | Phase::Terminal))
    {
        return Err("residual_stop_not_quiescent");
    }
    // 4. strictly monotonic and price-coherent
    let (trigger, limit) = i.desired.ok_or("no_desired_target")?;
    let current = i.current_trigger.ok_or("current_trigger_unknown")?;
    if trigger <= current || limit == 0 || limit > trigger {
        return Err("not_strictly_upward");
    }
    // At least +0.5% per ratchet: a one-tick wiggle must not cost a cancel/re-register
    // cycle (unprotected window and rate-limit budget).
    if trigger < current.saturating_add((current / 200).max(1)) {
        return Err("ratchet_step_too_small");
    }
    if !i.live_price.is_some_and(|live| live > 0 && trigger < live) {
        return Err("trigger_not_below_live_price");
    }
    // 5 is enforced by the caller: the target is persisted in `State` (Preflight +
    // ReattachIntent-style record) before the cancel transport runs.
    Ok((trigger, limit))
}
