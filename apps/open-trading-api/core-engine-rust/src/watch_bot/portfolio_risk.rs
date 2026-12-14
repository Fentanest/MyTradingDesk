//! Portfolio-level circuit breakers (개선계획 테마 A: A5 일일손실 / A6 드로다운 /
//! A7 연속손실). Pure decision logic — no I/O — so it is fully unit-testable and
//! carries no live-order-path risk on its own. The evaluation loop builds a
//! [`PortfolioRiskState`] from the job's performance snapshot each cycle and asks
//! [`evaluate_circuit_breakers`] whether new entries are still allowed.
//!
//! Design invariants:
//! - Breakers gate **new entries only**. Exits/sells are never blocked, so a
//!   tripped breaker can only ever *reduce* risk, never trap a position.
//! - Every limit is opt-in. `None`/non-positive = disabled, so existing jobs see
//!   no behaviour change until an owner sets a limit.
//! - The first breaker to trip wins (checked most-severe first: drawdown, then
//!   daily loss, then consecutive losses) and its reason is surfaced to the UI.

use std::collections::{BTreeMap, HashMap};

#[cfg(test)]
use super::model::WatchBotRiskClassification;
use super::{
    WatchBotJobConfig, WatchBotMoney, WatchBotOrderAttempt, WatchBotRiskPolicy, WatchBotRiskUsage,
};
use crate::candle::Candle;

/// The portfolio-risk limits configured on a job, normalised to positive values.
#[derive(Debug, Clone, Copy, Default)]
pub(super) struct PortfolioRiskLimits {
    pub(super) daily_loss_limit_pct: Option<f64>,
    pub(super) max_drawdown_limit_pct: Option<f64>,
    pub(super) consecutive_loss_limit: Option<u64>,
}

impl PortfolioRiskLimits {
    pub(super) fn from_config(config: &WatchBotJobConfig) -> Self {
        fn positive(value: Option<f64>) -> Option<f64> {
            value.filter(|v| v.is_finite() && *v > 0.0)
        }
        Self {
            daily_loss_limit_pct: positive(config.daily_loss_limit_pct),
            max_drawdown_limit_pct: positive(config.max_drawdown_limit_pct),
            consecutive_loss_limit: config.consecutive_loss_limit.filter(|v| *v > 0),
        }
    }

    /// D540 merged limits (YAML ↔ job); `consecutive_loss_limit` is job-only.
    pub(super) fn from_merged(merged: &MergedPortfolioRisk, config: &WatchBotJobConfig) -> Self {
        Self {
            daily_loss_limit_pct: merged.daily_loss_limit_pct,
            max_drawdown_limit_pct: merged.max_drawdown_limit_pct,
            consecutive_loss_limit: config.consecutive_loss_limit.filter(|v| *v > 0),
        }
    }

    pub(super) fn any_enabled(&self) -> bool {
        self.daily_loss_limit_pct.is_some()
            || self.max_drawdown_limit_pct.is_some()
            || self.consecutive_loss_limit.is_some()
    }
}

/// A snapshot of the live portfolio numbers a breaker decision needs.
#[derive(Debug, Clone, Copy, Default)]
pub(super) struct PortfolioRiskState {
    pub(super) equity: u64,
    pub(super) day_start_equity: u64,
    pub(super) peak_equity: u64,
    pub(super) consecutive_losses: u64,
}

#[derive(Debug, Clone, PartialEq)]
pub(super) enum PortfolioRiskGate {
    Allow,
    /// New entries are halted this cycle. `breaker` is a stable machine code for
    /// events/telemetry; `message` is the Korean UI string.
    BlockNewEntries {
        breaker: &'static str,
        message: String,
    },
}

impl PortfolioRiskGate {
    pub(super) fn is_blocked(&self) -> bool {
        matches!(self, PortfolioRiskGate::BlockNewEntries { .. })
    }
}

/// 실전 잡이 포트폴리오 한도를 켰는데 계좌 평가액을 확인하지 못했으면 한도를 판정할 수 없으므로
/// 신규 진입을 막는다(fail-closed). 매도·보호 청산은 `BlockNewEntries` 가 막지 않는다.
/// 모의(`dry_run`)이거나 평가액이 확인된 경우, 한도가 꺼진 경우는 `None`(기존 판정 유지).
pub(super) fn unconfirmed_equity_gate(
    limits: &PortfolioRiskLimits,
    dry_run: bool,
    risk_equity: Option<u64>,
) -> Option<PortfolioRiskGate> {
    if limits.any_enabled() && !dry_run && risk_equity.is_none() {
        Some(PortfolioRiskGate::BlockNewEntries {
            breaker: "unconfirmed_equity",
            message: "계좌 평가액이 확인되지 않아 포트폴리오 위험 한도를 판정할 수 없습니다 — 신규 진입을 차단합니다.".into(),
        })
    } else {
        None
    }
}

/// Drawdown from the equity peak, as a positive percentage (0 when at/above peak).
pub(super) fn drawdown_pct(equity: u64, peak_equity: u64) -> f64 {
    if peak_equity == 0 || equity >= peak_equity {
        return 0.0;
    }
    ((peak_equity - equity) as f64 / peak_equity as f64) * 100.0
}

/// Day loss from the day-start equity, as a positive percentage (0 when flat/up).
pub(super) fn daily_loss_pct(equity: u64, day_start_equity: u64) -> f64 {
    if day_start_equity == 0 || equity >= day_start_equity {
        return 0.0;
    }
    ((day_start_equity - equity) as f64 / day_start_equity as f64) * 100.0
}

/// Decide whether new entries are allowed given the configured breakers and the
/// current portfolio state. Most-severe breaker checked first.
pub(super) fn evaluate_circuit_breakers(
    limits: &PortfolioRiskLimits,
    state: &PortfolioRiskState,
) -> PortfolioRiskGate {
    if let Some(limit) = limits.max_drawdown_limit_pct {
        let dd = drawdown_pct(state.equity, state.peak_equity);
        if dd >= limit {
            return PortfolioRiskGate::BlockNewEntries {
                breaker: "max_drawdown",
                message: format!(
                    "드로다운 서킷: 고점 대비 -{dd:.2}% (한도 -{limit:.2}%) — 신규 진입을 중단합니다.",
                ),
            };
        }
    }

    if let Some(limit) = limits.daily_loss_limit_pct {
        let loss = daily_loss_pct(state.equity, state.day_start_equity);
        if loss >= limit {
            return PortfolioRiskGate::BlockNewEntries {
                breaker: "daily_loss",
                message: format!(
                    "일일 손실 서킷: 당일 -{loss:.2}% (한도 -{limit:.2}%) — 신규 진입을 중단합니다.",
                ),
            };
        }
    }

    if let Some(limit) = limits.consecutive_loss_limit {
        if state.consecutive_losses >= limit {
            return PortfolioRiskGate::BlockNewEntries {
                breaker: "consecutive_loss",
                message: format!(
                    "연속 손실 서킷: {}연속 손절 (한도 {limit}회) — 신규 진입을 중단합니다.",
                    state.consecutive_losses
                ),
            };
        }
    }

    PortfolioRiskGate::Allow
}

/// A3 — whether a *new-symbol* entry is allowed under the max-concurrent-positions
/// cap. Adding to a symbol already held never increases the count, so it always
/// passes. `max` of `None`/0 disables the cap (no behaviour change).
pub(super) fn position_count_allows_new_entry(
    currently_open: u64,
    opened_this_cycle: u64,
    is_new_symbol: bool,
    max_concurrent: Option<u64>,
) -> bool {
    let Some(max) = max_concurrent.filter(|m| *m > 0) else {
        return true;
    };
    if !is_new_symbol {
        return true;
    }
    currently_open.saturating_add(opened_this_cycle) < max
}

/// D540 — the conservative YAML ↔ job merge of the portfolio-level risk values. Single source
/// of truth for both order evaluation and `effective_policy_view`. Source codes:
/// `risk` (YAML only) / `request` (job only) / `merged_conservative` (both set).
#[derive(Debug, Clone, Default, PartialEq)]
pub(super) struct MergedPortfolioRisk {
    pub(super) max_open_positions: Option<u64>,
    pub(super) daily_loss_limit_pct: Option<f64>,
    pub(super) max_drawdown_limit_pct: Option<f64>,
    pub(super) min_cash_reserve_pct: Option<f64>,
    pub(super) volatility_target_annual_pct: Option<f64>,
    pub(super) volatility_lookback_bars: Option<u64>,
    pub(super) volatility_max_scale: Option<f64>,
    pub(super) strategy_volatility_lookback_bars: Option<u64>,
    pub(super) job_volatility_lookback_bars: Option<u64>,
    pub(super) sources: BTreeMap<String, String>,
}

fn merge_pair<T: Copy>(
    yaml: Option<T>,
    job: Option<T>,
    both: impl Fn(T, T) -> T,
) -> (Option<T>, Option<&'static str>) {
    match (yaml, job) {
        (Some(y), Some(j)) => (Some(both(y, j)), Some("merged_conservative")),
        (Some(y), None) => (Some(y), Some("risk")),
        (None, Some(j)) => (Some(j), Some("request")),
        (None, None) => (None, None),
    }
}

pub(super) fn merge_portfolio_risk(
    policy: &crate::graph_runtime::risk_policy::EffectiveRiskPolicy,
    config: &WatchBotJobConfig,
) -> MergedPortfolioRisk {
    let positive = |v: Option<f64>| v.filter(|v| v.is_finite() && *v > 0.0);
    let mut out = MergedPortfolioRisk::default();
    let mut note = |key: &str, source: Option<&'static str>| {
        if let Some(source) = source {
            out.sources.insert(key.to_string(), source.to_string());
        }
    };
    let (v, src) = merge_pair(
        policy.max_open_positions.filter(|v| *v > 0),
        config.max_concurrent_positions.filter(|v| *v > 0),
        u64::min,
    );
    out.max_open_positions = v;
    note("max_open_positions", src);
    let (v, src) = merge_pair(
        positive(policy.daily_loss_limit_pct),
        positive(config.daily_loss_limit_pct),
        f64::min,
    );
    out.daily_loss_limit_pct = v;
    note("daily_loss_limit_pct", src);
    let (v, src) = merge_pair(
        positive(policy.max_drawdown_limit_pct),
        positive(config.max_drawdown_limit_pct),
        f64::min,
    );
    out.max_drawdown_limit_pct = v;
    note("max_drawdown_limit_pct", src);
    // Higher reserve is the safer one.
    let valid_reserve = |v: Option<f64>| v.filter(|v| v.is_finite() && (0.0..100.0).contains(v));
    let (v, src) = merge_pair(
        valid_reserve(policy.min_cash_reserve_pct),
        valid_reserve(config.min_cash_reserve_pct),
        f64::max,
    );
    out.min_cash_reserve_pct = v;
    note("min_cash_reserve_pct", src);

    let yaml_vol = policy
        .volatility_target
        .as_ref()
        .filter(|v| v.enabled)
        .and_then(|v| positive(v.target_annual_pct).map(|t| (t, v.lookback_bars, v.max_scale)));
    let job_policy = &config.risk_policy;
    let job_vol = positive(job_policy.volatility_target_annual_pct);
    out.strategy_volatility_lookback_bars = yaml_vol.map(|(_, l, _)| l.unwrap_or(20));
    out.job_volatility_lookback_bars = job_vol.and(job_policy.volatility_lookback_bars);
    let (target, src) = merge_pair(yaml_vol.map(|v| v.0), job_vol, f64::min);
    out.volatility_target_annual_pct = target;
    note("volatility_target", src);
    if target.is_some() {
        let yaml_scale = yaml_vol.map(|v| v.2.unwrap_or(1.0));
        let job_scale = job_vol.map(|_| job_policy.volatility_max_scale.unwrap_or(1.0));
        out.volatility_max_scale = merge_pair(yaml_scale, job_scale, f64::min).0;
        out.volatility_lookback_bars = Some(
            out.job_volatility_lookback_bars
                .or(out.strategy_volatility_lookback_bars)
                .unwrap_or(20),
        );
    }
    out
}

/// Exact conservative reserve `ceil(equity * pct / 100)` in ledger units. The percent is read
/// as its shortest decimal text so `10%` of `10_000_000` is exactly `1_000_000` (no binary
/// rounding artefact); a non-finite percent reserves everything (fail-closed).
pub(super) fn cash_reserve_amount(equity: u64, min_cash_reserve_pct: f64) -> u64 {
    if !min_cash_reserve_pct.is_finite() || min_cash_reserve_pct >= 100.0 {
        return equity;
    }
    if min_cash_reserve_pct <= 0.0 {
        return 0;
    }
    let text = format!("{min_cash_reserve_pct}");
    let (int, frac) = text.split_once('.').unwrap_or((&text, ""));
    if frac.len() <= 18 {
        if let Ok(numerator) = format!("{int}{frac}").parse::<u128>() {
            let denominator = 10u128.pow(frac.len() as u32) * 100;
            if let Some(product) = (equity as u128).checked_mul(numerator) {
                return product.div_ceil(denominator).min(equity as u128) as u64;
            }
        }
    }
    ((equity as f64 * min_cash_reserve_pct / 100.0).ceil() as u64).min(equity)
}

/// B3: `atr_risk` and `volatility_target` size from confirmed bars only — never the forming bar.
pub(super) fn closed_sizing_candles(candles: &[Candle], closed_count: usize) -> &[Candle] {
    &candles[..closed_count.min(candles.len())]
}

pub(super) fn spendable_cash_with_reserve(
    available_cash: u64,
    equity: u64,
    min_cash_reserve_pct: Option<f64>,
) -> u64 {
    available_cash.saturating_sub(min_cash_reserve_pct.map_or(0, |pct| cash_reserve_amount(equity, pct)))
}

/// `atr_risk` sizing: `floor(equity * value% / (ATR * multiplier))` from Wilder ATR over the
/// confirmed candles. Any missing/non-positive input is an explicit error — never a fallback.
pub(super) fn atr_risk_quantity(
    candles: &[Candle],
    equity: u64,
    value_pct: f64,
    atr_period: usize,
    atr_multiplier: f64,
    money: WatchBotMoney,
) -> Result<u64, String> {
    if equity == 0 {
        return Err("ATR 위험 사이징: 총자산을 확인할 수 없어 신규 진입을 차단합니다".to_string());
    }
    if atr_period == 0 || candles.len() < atr_period {
        return Err(format!(
            "ATR 위험 사이징 데이터 부족: 필요 {atr_period}봉, 보유 {}봉",
            candles.len()
        ));
    }
    let highs: Vec<f64> = candles.iter().map(|c| c.high).collect();
    let lows: Vec<f64> = candles.iter().map(|c| c.low).collect();
    let closes: Vec<f64> = candles.iter().map(|c| c.close).collect();
    let atr = crate::indicators::atr(&highs, &lows, &closes, atr_period)
        .last()
        .copied()
        .unwrap_or(f64::NAN);
    if !(atr.is_finite() && atr > 0.0) {
        return Err("ATR 위험 사이징: ATR이 유효하지 않거나 0입니다".to_string());
    }
    let risk_per_share = atr * atr_multiplier * money.scale as f64;
    if !(risk_per_share.is_finite() && risk_per_share > 0.0) {
        return Err("ATR 위험 사이징: 주당 위험폭이 유효하지 않습니다".to_string());
    }
    let risk_budget = equity as f64 * (value_pct / 100.0);
    let quantity = (risk_budget / risk_per_share).floor();
    if !(quantity.is_finite() && quantity >= 1.0) {
        return Err("ATR 위험 사이징 결과 주문 수량이 0입니다(위험 예산 부족)".to_string());
    }
    Ok(quantity as u64)
}

#[derive(Debug, Clone, PartialEq)]
pub(super) struct VolatilitySizingDecision {
    pub(super) realised_annual_pct: f64,
    pub(super) scale: f64,
    pub(super) quantity: u64,
}

/// Minutes per trading day of the minute input line a US stock strategy reads.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum MinuteSessionSpan {
    /// KR `J` minutes and any non-chronological input: the 390-minute regular session.
    Regular,
    /// KR `NX`/`UN` (NXT·통합) minutes: 720 minutes a day.
    KrExtended,
    /// US pre/regular/after chronological line (`"all"`): 04:00–20:00 ET, 960 minutes a day.
    Chronological,
    /// D528 `daytime` selection (`"all_with_daytime"`): 20:00–20:00 ET, 1,440 minutes a day.
    ChronologicalWithDaytime,
}

impl MinuteSessionSpan {
    pub(super) fn of(key: &crate::history_cache::Key) -> Self {
        if key.all_sessions_with_daytime() {
            Self::ChronologicalWithDaytime
        } else if key.all_sessions() {
            Self::Chronological
        } else if key.market == "kr" && matches!(key.session.as_str(), "NX" | "UN") {
            Self::KrExtended
        } else {
            Self::Regular
        }
    }

    fn minutes_per_day(self) -> f64 {
        match self {
            Self::Regular => 390.0,
            Self::KrExtended => 720.0,
            Self::Chronological => 960.0,
            Self::ChronologicalWithDaytime => 1440.0,
        }
    }
}

/// Annualisation factor for close-to-close returns. Intraday factors are keyed by the
/// stored timeframe instead of host time. `span` counts the minutes a day the input line
/// holds: the 390-minute regular session, the 960-minute chronological line (04:00–20:00 ET)
/// or the 1,440-minute line that includes the weekly-daytime session. Unknown/calendar frames
/// fail closed when volatility targeting is enabled.
pub(super) fn bars_per_year_for(timeframe: &str, span: MinuteSessionSpan) -> Option<f64> {
    let session_minutes = span.minutes_per_day();
    let minutes = match timeframe.trim().to_ascii_lowercase().as_str() {
        "1m" => 1.0,
        "3m" => 3.0,
        "5m" => 5.0,
        "10m" => 10.0,
        "15m" => 15.0,
        "30m" => 30.0,
        "60m" | "1h" => 60.0,
        "120m" => 120.0,
        "240m" => 240.0,
        "1d" | "d" | "day" => return Some(252.0),
        "1w" | "w" | "week" => return Some(52.0),
        "1mo" | "1month" | "month" => return Some(12.0),
        _ => return None,
    };
    Some(252.0 * (session_minutes / minutes))
}

/// Scale an already risk/cash-sized quantity to an annualised realised-volatility
/// target. Every one of the latest `lookback + 1` closes must be finite/positive;
/// invalid or zero-variance data is an explicit error so an enabled policy never
/// falls back to the unscaled quantity.
pub(super) fn volatility_target_quantity(
    candles: &[Candle],
    base_quantity: u64,
    timeframe: &str,
    target_annual_pct: f64,
    lookback: usize,
    max_scale: f64,
    span: MinuteSessionSpan,
) -> Result<VolatilitySizingDecision, String> {
    let annual_bars = bars_per_year_for(timeframe, span)
        .ok_or_else(|| "이 전략 캔들 기준은 변동성 계산을 지원하지 않습니다".to_string())?;
    if !(target_annual_pct.is_finite() && target_annual_pct > 0.0) {
        return Err("변동성 목표가 유한한 양수여야 합니다".to_string());
    }
    if !(max_scale.is_finite() && max_scale > 0.0) {
        return Err("변동성 배수 상한이 유한한 양수여야 합니다".to_string());
    }
    if lookback < 3 || candles.len() < lookback.saturating_add(1) {
        return Err(format!(
            "변동성 산출 데이터 부족: 필요 {}봉, 보유 {}봉",
            lookback.saturating_add(1),
            candles.len()
        ));
    }
    let closes = candles[candles.len() - lookback - 1..]
        .iter()
        .map(|candle| candle.close)
        .collect::<Vec<_>>();
    if closes
        .iter()
        .any(|close| !close.is_finite() || *close <= 0.0)
    {
        return Err("변동성 산출 구간에 비유한/비양수 종가가 있습니다".to_string());
    }
    let returns = closes
        .windows(2)
        .map(|pair| (pair[1] / pair[0]).ln())
        .collect::<Vec<_>>();
    let mean = returns.iter().sum::<f64>() / returns.len() as f64;
    let variance = returns
        .iter()
        .map(|value| (value - mean).powi(2))
        .sum::<f64>()
        / (returns.len() - 1) as f64;
    if !(variance.is_finite() && variance > f64::EPSILON) {
        return Err("변동성 산출 구간의 분산이 0이거나 유효하지 않습니다".to_string());
    }
    let realised_annual_pct = variance.sqrt() * annual_bars.sqrt() * 100.0;
    if !(realised_annual_pct.is_finite() && realised_annual_pct > 0.0) {
        return Err("연율화 실현변동성을 계산할 수 없습니다".to_string());
    }
    let scale = (target_annual_pct / realised_annual_pct).min(max_scale);
    let quantity = ((base_quantity as f64) * scale).floor() as u64;
    if quantity == 0 {
        return Err(format!(
            "변동성 목표 적용 후 주문 수량이 0입니다(실현 {:.2}%, 목표 {:.2}%)",
            realised_annual_pct, target_annual_pct
        ));
    }
    Ok(VolatilitySizingDecision {
        realised_annual_pct,
        scale,
        quantity,
    })
}

/// Apply the immutable TradingAgents research judgement after ordinary sizing.
/// This is intentionally a reduction-only function: malformed values fail
/// closed and values above one are never accepted as leverage.
pub(super) fn research_confidence_quantity(
    base_quantity: u64,
    multiplier: f64,
) -> Result<u64, String> {
    if base_quantity == 0 {
        return Err("리서치 신뢰도 배수 적용 전 주문 수량이 0입니다".to_string());
    }
    if !multiplier.is_finite() || multiplier <= 0.0 || multiplier > 1.0 {
        return Err("리서치 신뢰도 배수는 0보다 크고 1 이하여야 합니다".to_string());
    }
    let quantity = ((base_quantity as f64) * multiplier).floor() as u64;
    if quantity == 0 {
        Err(format!(
            "리서치 신뢰도 배수 {multiplier:.2} 적용 뒤 주문 수량이 0입니다"
        ))
    } else {
        Ok(quantity.min(base_quantity))
    }
}

/// Build a broker-account/currency scoped long-only exposure snapshot from the
/// normalized gateway holdings. The caller supplies one account only; different
/// providers/accounts/currencies must call this independently.
pub(super) fn build_risk_usage(
    policy: &WatchBotRiskPolicy,
    scope: &str,
    currency: &str,
    equity: u64,
    holdings: impl IntoIterator<Item = (String, u64)>,
) -> WatchBotRiskUsage {
    let mut symbol_exposure = BTreeMap::new();
    for (symbol, value) in holdings {
        let symbol = symbol.trim().to_uppercase();
        if symbol.is_empty() || value == 0 {
            continue;
        }
        *symbol_exposure.entry(symbol).or_insert(0_u64) = symbol_exposure
            .get(&symbol)
            .copied()
            .unwrap_or_default()
            .saturating_add(value);
    }
    let gross_exposure = symbol_exposure.values().copied().sum::<u64>();
    let mut sector_exposure = BTreeMap::new();
    let mut factor_exposure = BTreeMap::new();
    let mut unclassified_symbols = Vec::new();
    for (symbol, value) in &symbol_exposure {
        let Some(classification) = policy.classifications.get(symbol) else {
            unclassified_symbols.push(symbol.clone());
            continue;
        };
        let sector = classification
            .sector
            .as_deref()
            .map(str::trim)
            .unwrap_or("");
        let source = classification
            .sector_source
            .as_deref()
            .map(str::trim)
            .unwrap_or("");
        if sector.is_empty() || source.is_empty() {
            unclassified_symbols.push(symbol.clone());
        } else {
            *sector_exposure.entry(sector.to_string()).or_insert(0_u64) = sector_exposure
                .get(sector)
                .copied()
                .unwrap_or_default()
                .saturating_add(*value);
        }
        for factor in &classification.factors {
            let factor = factor.trim();
            if !factor.is_empty() {
                *factor_exposure.entry(factor.to_string()).or_insert(0_u64) = factor_exposure
                    .get(factor)
                    .copied()
                    .unwrap_or_default()
                    .saturating_add(*value);
            }
        }
    }
    unclassified_symbols.sort();
    unclassified_symbols.dedup();

    WatchBotRiskUsage {
        status: "ready".to_string(),
        scope: scope.to_string(),
        currency: currency.to_string(),
        equity,
        gross_exposure,
        net_exposure: gross_exposure.min(i64::MAX as u64) as i64,
        symbol_exposure,
        sector_exposure,
        factor_exposure,
        unclassified_symbols,
        max_observed_correlation: None,
        daily_entry_orders: 0,
        rejection_samples: 0,
        rejection_rate_pct: None,
        blocked_reason: None,
        updated_at: Some(super::lifecycle::now_rfc3339()),
    }
}

pub(super) fn activity_usage(
    attempts: &[WatchBotOrderAttempt],
    policy: &WatchBotRiskPolicy,
    now_secs: i64,
    money: WatchBotMoney,
) -> (u64, u64, Option<f64>) {
    let date = market_date_key(now_secs, money);
    let daily_entries = attempts
        .iter()
        .filter(|attempt| {
            if !attempt.side.eq_ignore_ascii_case("BUY") {
                return false;
            }
            chrono::DateTime::parse_from_rfc3339(&attempt.timestamp)
                .ok()
                .map(|timestamp| market_date_key(timestamp.timestamp(), money) == date)
                .unwrap_or(false)
        })
        .count() as u64;
    let window = policy.rejection_window_orders.unwrap_or(50).max(1) as usize;
    let live = attempts
        .iter()
        .rev()
        .filter(|attempt| !attempt.status.eq_ignore_ascii_case("simulated"))
        .take(window)
        .collect::<Vec<_>>();
    let samples = live.len() as u64;
    let failures = live
        .iter()
        .filter(|attempt| {
            attempt.status.eq_ignore_ascii_case("rejected")
                || attempt.status.eq_ignore_ascii_case("unknown")
        })
        .count() as u64;
    let rate = (samples > 0).then_some((failures as f64 / samples as f64) * 100.0);
    (daily_entries, samples, rate)
}

pub(super) fn activity_block_reason(
    policy: &WatchBotRiskPolicy,
    _daily_entries: u64,
    rejection_samples: u64,
    rejection_rate_pct: Option<f64>,
) -> Option<String> {
    if let Some(limit) = policy.rejection_rate_limit_pct {
        let minimum = policy.rejection_min_samples.unwrap_or(10).max(1);
        if rejection_samples >= minimum
            && rejection_rate_pct
                .map(|rate| rate >= limit)
                .unwrap_or(false)
        {
            return Some(format!(
                "최근 주문 거부/불명확 비율 {:.1}%가 한도 {:.1}%를 넘어 신규 매수를 멈춥니다.",
                rejection_rate_pct.unwrap_or_default(),
                limit
            ));
        }
    }
    None
}

pub(super) fn exposure_block_reason(
    policy: &WatchBotRiskPolicy,
    usage: &WatchBotRiskUsage,
    symbol: &str,
    candidate_amount: u64,
) -> Option<String> {
    let exposure_policy_enabled = policy.max_account_gross_exposure_pct.is_some()
        || policy.max_account_net_exposure_pct.is_some()
        || policy.max_symbol_exposure_pct.is_some()
        || policy.max_sector_exposure_pct.is_some()
        || policy.max_factor_exposure_pct.is_some();
    if !exposure_policy_enabled {
        return None;
    }
    // The numbers of an unavailable usage are the last cycle's; they never size a BUY.
    if usage.status == "unavailable" {
        return Some("계좌 미확인".to_string());
    }
    let equity = usage.equity;
    if equity == 0 {
        return Some("계좌 총자산이 0/미확정이라 노출 한도를 평가할 수 없습니다.".to_string());
    }
    let pct = |amount: u64| (amount as f64 / equity as f64) * 100.0;
    let next_gross = usage.gross_exposure.saturating_add(candidate_amount);
    if let Some(limit) = policy.max_account_gross_exposure_pct {
        if pct(next_gross) > limit {
            return Some(format!(
                "계좌 총보유 비중 {:.2}%가 상한 {:.2}%를 넘습니다.",
                pct(next_gross),
                limit
            ));
        }
    }
    let next_net = usage
        .net_exposure
        .saturating_add(candidate_amount.min(i64::MAX as u64) as i64)
        .unsigned_abs();
    if let Some(limit) = policy.max_account_net_exposure_pct {
        if pct(next_net) > limit {
            return Some(format!(
                "계좌 순보유 비중 {:.2}%가 상한 {:.2}%를 넘습니다.",
                pct(next_net),
                limit
            ));
        }
    }
    let symbol = symbol.trim().to_uppercase();
    let next_symbol = usage
        .symbol_exposure
        .get(&symbol)
        .copied()
        .unwrap_or_default()
        .saturating_add(candidate_amount);
    if let Some(limit) = policy.max_symbol_exposure_pct {
        if pct(next_symbol) > limit {
            return Some(format!(
                "단일종목 {symbol} 노출 {:.2}%가 한도 {:.2}%를 넘습니다.",
                pct(next_symbol),
                limit
            ));
        }
    }

    let classification_limits =
        policy.max_sector_exposure_pct.is_some() || policy.max_factor_exposure_pct.is_some();
    let classification = policy.classifications.get(&symbol);
    if classification_limits
        && classification
            .and_then(|item| item.sector.as_deref())
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .is_none()
    {
        return Some(format!(
            "{symbol}의 업종 분류가 없어 신규 매수를 막았습니다."
        ));
    }
    if classification_limits
        && classification
            .and_then(|item| item.sector_source.as_deref())
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .is_none()
    {
        return Some(format!(
            "{symbol}의 업종 분류 출처가 없어 신규 매수를 막았습니다."
        ));
    }
    if policy.max_sector_exposure_pct.is_some() && !usage.unclassified_symbols.is_empty() {
        return Some(format!(
            "업종 분류가 없는 계좌 보유 종목: {}",
            usage.unclassified_symbols.join(",")
        ));
    }
    if let (Some(limit), Some(classification)) = (policy.max_sector_exposure_pct, classification) {
        let sector = classification.sector.as_deref().unwrap_or_default().trim();
        let next = usage
            .sector_exposure
            .get(sector)
            .copied()
            .unwrap_or_default()
            .saturating_add(candidate_amount);
        if pct(next) > limit {
            return Some(format!(
                "업종 {sector} 보유 비중 {:.2}%가 상한 {:.2}%를 넘습니다.",
                pct(next),
                limit
            ));
        }
    }
    if let (Some(limit), Some(classification)) = (policy.max_factor_exposure_pct, classification) {
        if classification.factors.is_empty() {
            return Some(format!(
                "{symbol}의 요인 분류가 없어 신규 매수를 막았습니다."
            ));
        }
        for factor in &classification.factors {
            let next = usage
                .factor_exposure
                .get(factor)
                .copied()
                .unwrap_or_default()
                .saturating_add(candidate_amount);
            if pct(next) > limit {
                return Some(format!(
                    "요인 {factor} 보유 비중 {:.2}%가 상한 {:.2}%를 넘습니다.",
                    pct(next),
                    limit
                ));
            }
        }
    }
    None
}

pub(super) fn reserve_candidate_exposure(
    policy: &WatchBotRiskPolicy,
    usage: &mut WatchBotRiskUsage,
    symbol: &str,
    amount: u64,
) {
    let symbol = symbol.trim().to_uppercase();
    usage.gross_exposure = usage.gross_exposure.saturating_add(amount);
    usage.net_exposure = usage
        .net_exposure
        .saturating_add(amount.min(i64::MAX as u64) as i64);
    *usage.symbol_exposure.entry(symbol.clone()).or_insert(0) = usage
        .symbol_exposure
        .get(&symbol)
        .copied()
        .unwrap_or_default()
        .saturating_add(amount);
    if let Some(classification) = policy.classifications.get(&symbol) {
        if let Some(sector) = classification
            .sector
            .as_deref()
            .map(str::trim)
            .filter(|value| !value.is_empty())
        {
            *usage.sector_exposure.entry(sector.to_string()).or_insert(0) = usage
                .sector_exposure
                .get(sector)
                .copied()
                .unwrap_or_default()
                .saturating_add(amount);
        }
        for factor in &classification.factors {
            *usage.factor_exposure.entry(factor.clone()).or_insert(0) = usage
                .factor_exposure
                .get(factor)
                .copied()
                .unwrap_or_default()
                .saturating_add(amount);
        }
    }
}

fn returns_by_ts(candles: &[Candle], lookback: usize) -> Result<HashMap<i64, f64>, String> {
    if candles.len() < lookback.saturating_add(1) {
        return Err("상관 산출 데이터가 부족합니다".to_string());
    }
    let slice = &candles[candles.len() - lookback - 1..];
    let mut returns = HashMap::new();
    for pair in slice.windows(2) {
        if !pair[0].close.is_finite()
            || pair[0].close <= 0.0
            || !pair[1].close.is_finite()
            || pair[1].close <= 0.0
            || pair[1].ts <= pair[0].ts
        {
            return Err("상관 산출 구간에 잘못된 종가/시각이 있습니다".to_string());
        }
        returns.insert(pair[1].ts, (pair[1].close / pair[0].close).ln());
    }
    Ok(returns)
}

pub(super) fn aligned_return_correlation(
    left: &[Candle],
    right: &[Candle],
    lookback: usize,
) -> Result<f64, String> {
    let left = returns_by_ts(left, lookback)?;
    let right = returns_by_ts(right, lookback)?;
    let mut paired = left
        .iter()
        .filter_map(|(ts, value)| right.get(ts).map(|other| (*ts, *value, *other)))
        .collect::<Vec<_>>();
    paired.sort_by_key(|row| row.0);
    if paired.len() < 3 {
        return Err("상관 계산에 쓸 공통 봉이 부족합니다".to_string());
    }
    let left_mean = paired.iter().map(|row| row.1).sum::<f64>() / paired.len() as f64;
    let right_mean = paired.iter().map(|row| row.2).sum::<f64>() / paired.len() as f64;
    let covariance = paired
        .iter()
        .map(|row| (row.1 - left_mean) * (row.2 - right_mean))
        .sum::<f64>();
    let left_ss = paired
        .iter()
        .map(|row| (row.1 - left_mean).powi(2))
        .sum::<f64>();
    let right_ss = paired
        .iter()
        .map(|row| (row.2 - right_mean).powi(2))
        .sum::<f64>();
    let denominator = (left_ss * right_ss).sqrt();
    if !(denominator.is_finite() && denominator > f64::EPSILON) {
        return Err("상관 산출 구간의 분산이 0이거나 유효하지 않습니다".to_string());
    }
    let correlation = covariance / denominator;
    if correlation.is_finite() {
        Ok(correlation.clamp(-1.0, 1.0))
    } else {
        Err("상관계수를 계산할 수 없습니다".to_string())
    }
}

pub(super) fn push_order_attempt(
    attempts: &mut Vec<WatchBotOrderAttempt>,
    side: &str,
    status: &str,
) {
    attempts.push(WatchBotOrderAttempt {
        timestamp: super::lifecycle::now_rfc3339(),
        side: side.to_ascii_uppercase(),
        status: status.to_ascii_lowercase(),
    });
    const MAX_ATTEMPTS: usize = 1_000;
    if attempts.len() > MAX_ATTEMPTS {
        let overflow = attempts.len() - MAX_ATTEMPTS;
        attempts.drain(0..overflow);
    }
}

/// Calendar/trading date for the job's market. Domestic jobs roll in KST; US
/// jobs use the shared ET session contract, including its overnight trading-day
/// attribution. The host/container timezone never participates.
pub(super) fn market_date_key(now_secs: i64, money: WatchBotMoney) -> String {
    if money.is_us() {
        return crate::us_session::at(now_secs).trading_date;
    }
    let kst = crate::util::kst_offset();
    chrono::DateTime::from_timestamp(now_secs, 0)
        .unwrap_or_else(chrono::Utc::now)
        .with_timezone(&kst)
        .format("%Y-%m-%d")
        .to_string()
}

/// L4 — the current market-local rebalance period key for a cadence, or `None` for an
/// unknown/continuous cadence. New entries are gated to the first cycle of each
/// period so a value portfolio rebalances on schedule instead of churning every
/// cycle. `weekly` = ISO year-week, `monthly` = YYYY-MM, `quarterly` = YYYY-Qn.
pub(super) fn rebalance_period_key(
    now_secs: i64,
    cadence: &str,
    money: WatchBotMoney,
) -> Option<String> {
    use chrono::Datelike;
    let date =
        chrono::NaiveDate::parse_from_str(&market_date_key(now_secs, money), "%Y-%m-%d").ok()?;
    match cadence.trim().to_ascii_lowercase().as_str() {
        "weekly" => Some(date.format("%G-W%V").to_string()),
        "monthly" => Some(date.format("%Y-%m").to_string()),
        "quarterly" => Some(format!("{}-Q{}", date.year(), (date.month0() / 3) + 1)),
        _ => None,
    }
}

/// L4 — whether new entries are allowed this cycle: a never-rebalanced job, or one
/// whose current period differs from the last rebalanced period, is "due".
pub(super) fn rebalance_due(current_period: &str, last_period: Option<&str>) -> bool {
    last_period != Some(current_period)
}

/// The persisted circuit-breaker tracking fields after a cycle's equity refresh.
#[derive(Debug, Clone, PartialEq)]
pub(super) struct CircuitTracking {
    pub(super) day_start_equity: u64,
    pub(super) day_start_date: Option<String>,
    pub(super) peak_equity: u64,
    pub(super) consecutive_losses: u64,
}

// 서킷이 새로 걸린 사이클에서만 `risk_trip` 알림 이벤트를 한 번 낸다. 같은 서킷이 유지되는 동안은 반복하지 않는다.
pub(super) fn record_trip_transition(job: &mut super::WatchBotPersistedJob, gate: &PortfolioRiskGate) {
    match gate {
        PortfolioRiskGate::BlockNewEntries { breaker, message }
            if job.runtime.risk_trip_breaker.as_deref() != Some(*breaker) =>
        {
            job.runtime.risk_trip_breaker = Some((*breaker).to_string());
            let event = super::new_event("risk", "critical", None, None, message.clone(), job.config.dry_run, None)
                .alert("risk_trip");
            super::push_event(&mut job.events, event);
        }
        PortfolioRiskGate::Allow => job.runtime.risk_trip_breaker = None,
        _ => {}
    }
}

/// Advance the breaker tracking state given the freshly recomputed equity and the
/// change in closed-trade win/loss counts since the previous cycle. Pure so the
/// rollover/peak/streak rules are unit-testable independent of the cycle plumbing.
///
/// - `peak_equity` ratchets up and never down (drawdown basis).
/// - `day_start_equity` is reseeded to the current equity on the first cycle of a
///   new KST day (or when uninitialised), giving A5 a same-day loss baseline.
/// - `consecutive_losses` resets on any newly booked win and extends by each
///   newly booked loss.
#[allow(clippy::too_many_arguments)]
pub(super) fn update_circuit_tracking(
    prev_day_start_equity: u64,
    prev_day_start_date: Option<&str>,
    prev_peak_equity: u64,
    prev_consecutive_losses: u64,
    current_equity: u64,
    market_trading_date: &str,
    new_wins: u64,
    new_losses: u64,
) -> CircuitTracking {
    let peak_equity = prev_peak_equity.max(current_equity);

    let day_changed = prev_day_start_date != Some(market_trading_date);
    let (day_start_equity, day_start_date) = if day_changed || prev_day_start_equity == 0 {
        (current_equity, Some(market_trading_date.to_string()))
    } else {
        (
            prev_day_start_equity,
            prev_day_start_date.map(str::to_string),
        )
    };

    let mut consecutive_losses = prev_consecutive_losses;
    if new_wins > 0 {
        consecutive_losses = 0;
    }
    consecutive_losses = consecutive_losses.saturating_add(new_losses);

    CircuitTracking {
        day_start_equity,
        day_start_date,
        peak_equity,
        consecutive_losses,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn limits(daily: Option<f64>, dd: Option<f64>, streak: Option<u64>) -> PortfolioRiskLimits {
        PortfolioRiskLimits {
            daily_loss_limit_pct: daily,
            max_drawdown_limit_pct: dd,
            consecutive_loss_limit: streak,
        }
    }

    #[test]
    fn live_unconfirmed_equity_blocks_new_entries_only_when_limits_enabled() {
        let on = limits(Some(3.0), None, None);
        let off = limits(None, None, None);
        let blocked = unconfirmed_equity_gate(&on, false, None).expect("blocked");
        assert!(matches!(&blocked, PortfolioRiskGate::BlockNewEntries { breaker: "unconfirmed_equity", .. }));
        assert!(blocked.is_blocked());
        assert_eq!(unconfirmed_equity_gate(&on, true, None), None); // 모의
        assert_eq!(unconfirmed_equity_gate(&on, false, Some(1_000)), None); // 확인됨
        assert_eq!(unconfirmed_equity_gate(&off, false, None), None); // 한도 꺼짐
    }

    #[test]
    fn disabled_limits_always_allow() {
        let l = limits(None, None, None);
        let s = PortfolioRiskState {
            equity: 50,
            day_start_equity: 100,
            peak_equity: 100,
            consecutive_losses: 99,
        };
        assert_eq!(evaluate_circuit_breakers(&l, &s), PortfolioRiskGate::Allow);
        assert!(!l.any_enabled());
    }

    #[test]
    fn daily_loss_trips_at_threshold() {
        let l = limits(Some(3.0), None, None);
        // -3% exactly → trip.
        let s = PortfolioRiskState {
            equity: 970,
            day_start_equity: 1000,
            peak_equity: 1000,
            consecutive_losses: 0,
        };
        let gate = evaluate_circuit_breakers(&l, &s);
        assert!(gate.is_blocked());
        if let PortfolioRiskGate::BlockNewEntries { breaker, .. } = gate {
            assert_eq!(breaker, "daily_loss");
        }
        // -2.9% → still allowed.
        let s2 = PortfolioRiskState { equity: 971, ..s };
        assert_eq!(evaluate_circuit_breakers(&l, &s2), PortfolioRiskGate::Allow);
    }

    #[test]
    fn drawdown_trips_and_takes_priority_over_daily() {
        let l = limits(Some(3.0), Some(10.0), None);
        let s = PortfolioRiskState {
            equity: 880,
            day_start_equity: 1000,
            peak_equity: 1000,
            consecutive_losses: 0,
        };
        let gate = evaluate_circuit_breakers(&l, &s);
        match gate {
            PortfolioRiskGate::BlockNewEntries { breaker, .. } => {
                assert_eq!(breaker, "max_drawdown")
            }
            other => panic!("expected drawdown breaker, got {other:?}"),
        }
    }

    #[test]
    fn consecutive_losses_trip_at_count() {
        let l = limits(None, None, Some(3));
        let s = PortfolioRiskState {
            equity: 1000,
            day_start_equity: 1000,
            peak_equity: 1000,
            consecutive_losses: 3,
        };
        assert!(evaluate_circuit_breakers(&l, &s).is_blocked());
        let s2 = PortfolioRiskState {
            consecutive_losses: 2,
            ..s
        };
        assert_eq!(evaluate_circuit_breakers(&l, &s2), PortfolioRiskGate::Allow);
    }

    #[test]
    fn rebalance_period_and_due() {
        // 2026-06-29 09:00 KST ≈ 1782... use a known ts: 2026-06-29T00:00Z.
        let ts = chrono::NaiveDate::from_ymd_opt(2026, 6, 29)
            .unwrap()
            .and_hms_opt(3, 0, 0)
            .unwrap()
            .and_utc()
            .timestamp();
        assert_eq!(
            rebalance_period_key(ts, "monthly", WatchBotMoney::KRW).as_deref(),
            Some("2026-06")
        );
        assert_eq!(
            rebalance_period_key(ts, "quarterly", WatchBotMoney::KRW).as_deref(),
            Some("2026-Q2")
        );
        assert!(rebalance_period_key(ts, "weekly", WatchBotMoney::KRW)
            .unwrap()
            .starts_with("2026-W"));
        assert_eq!(rebalance_period_key(ts, "none", WatchBotMoney::KRW), None);
        // Due when never rebalanced or period changed; not due within the same period.
        assert!(rebalance_due("2026-06", None));
        assert!(rebalance_due("2026-06", Some("2026-05")));
        assert!(!rebalance_due("2026-06", Some("2026-06")));
    }

    #[test]
    fn market_date_uses_kst_for_domestic_and_et_for_us() {
        let ts = chrono::NaiveDate::from_ymd_opt(2026, 6, 29)
            .unwrap()
            .and_hms_opt(22, 0, 0)
            .unwrap()
            .and_utc()
            .timestamp();
        assert_eq!(market_date_key(ts, WatchBotMoney::KRW), "2026-06-30");
        assert_eq!(market_date_key(ts, WatchBotMoney::USD), "2026-06-29");
    }

    #[test]
    fn position_count_cap_blocks_new_symbols_only() {
        // 3 open, cap 3: a NEW symbol is blocked, adding to an existing one is fine.
        assert!(!position_count_allows_new_entry(3, 0, true, Some(3)));
        assert!(position_count_allows_new_entry(3, 0, false, Some(3)));
        // Under cap → allowed; this-cycle opens count toward the cap.
        assert!(position_count_allows_new_entry(2, 0, true, Some(3)));
        assert!(!position_count_allows_new_entry(2, 1, true, Some(3)));
        // Disabled cap always allows.
        assert!(position_count_allows_new_entry(99, 9, true, None));
        assert!(position_count_allows_new_entry(99, 9, true, Some(0)));
    }

    #[test]
    fn tracking_seeds_day_start_and_peak_on_first_cycle() {
        let t = update_circuit_tracking(0, None, 0, 0, 1000, "2026-06-29", 0, 0);
        assert_eq!(t.day_start_equity, 1000);
        assert_eq!(t.day_start_date.as_deref(), Some("2026-06-29"));
        assert_eq!(t.peak_equity, 1000);
        assert_eq!(t.consecutive_losses, 0);
    }

    #[test]
    fn tracking_ratchets_peak_and_holds_day_start_within_day() {
        // Same day, equity dropped: peak holds at the prior high, day_start holds.
        let t = update_circuit_tracking(1000, Some("2026-06-29"), 1200, 0, 950, "2026-06-29", 0, 0);
        assert_eq!(t.peak_equity, 1200);
        assert_eq!(t.day_start_equity, 1000);
        // New day reseeds day_start to current equity.
        let t2 =
            update_circuit_tracking(1000, Some("2026-06-29"), 1200, 0, 950, "2026-06-30", 0, 0);
        assert_eq!(t2.day_start_equity, 950);
        assert_eq!(t2.day_start_date.as_deref(), Some("2026-06-30"));
        assert_eq!(t2.peak_equity, 1200); // peak still ratchets across days
    }

    #[test]
    fn tracking_loss_streak_extends_and_resets() {
        // Two new losses extend the streak.
        let t =
            update_circuit_tracking(1000, Some("2026-06-29"), 1000, 1, 1000, "2026-06-29", 0, 2);
        assert_eq!(t.consecutive_losses, 3);
        // A win resets even if a loss also booked in the same cycle.
        let t2 =
            update_circuit_tracking(1000, Some("2026-06-29"), 1000, 5, 1000, "2026-06-29", 1, 1);
        assert_eq!(t2.consecutive_losses, 1);
    }

    #[test]
    fn drawdown_and_daily_loss_pct_math() {
        assert!((drawdown_pct(900, 1000) - 10.0).abs() < 1e-9);
        assert_eq!(drawdown_pct(1100, 1000), 0.0); // above peak
        assert_eq!(drawdown_pct(900, 0), 0.0); // uninitialised peak
        assert!((daily_loss_pct(950, 1000) - 5.0).abs() < 1e-9);
        assert_eq!(daily_loss_pct(1050, 1000), 0.0); // up day
    }

    fn candles(closes: &[f64]) -> Vec<Candle> {
        closes
            .iter()
            .enumerate()
            .map(|(index, close)| {
                Candle::new(index as i64 * 86_400, *close, *close, *close, *close, 1.0)
            })
            .collect()
    }

    #[test]
    fn volatility_target_scales_and_fails_closed_on_bad_series() {
        let series = candles(&[100.0, 102.0, 101.0, 104.0, 103.0, 106.0]);
        let decision = volatility_target_quantity(&series, 100, "1d", 15.0, 5, 1.0, MinuteSessionSpan::Regular).unwrap();
        assert!(decision.realised_annual_pct > 0.0);
        assert!(decision.scale > 0.0 && decision.scale <= 1.0);
        assert!(decision.quantity > 0 && decision.quantity <= 100);
        assert!(volatility_target_quantity(&series[..3], 100, "1d", 15.0, 5, 1.0, MinuteSessionSpan::Regular).is_err());
        assert!(
            volatility_target_quantity(&candles(&[100.0; 6]), 100, "1d", 15.0, 5, 1.0, MinuteSessionSpan::Regular).is_err()
        );
    }

    #[test]
    fn research_confidence_is_reduction_only_and_fails_closed() {
        assert_eq!(research_confidence_quantity(10, 0.75).unwrap(), 7);
        assert_eq!(research_confidence_quantity(10, 1.0).unwrap(), 10);
        assert!(research_confidence_quantity(1, 0.5).is_err());
        assert!(research_confidence_quantity(10, 1.01).is_err());
        assert!(research_confidence_quantity(10, f64::NAN).is_err());
    }

    #[test]
    fn account_exposure_aggregates_symbols_and_enforces_classified_limits() {
        let mut policy = WatchBotRiskPolicy {
            max_account_gross_exposure_pct: Some(60.0),
            max_symbol_exposure_pct: Some(30.0),
            max_sector_exposure_pct: Some(40.0),
            ..WatchBotRiskPolicy::default()
        };
        policy.classifications.insert(
            "AAA".to_string(),
            WatchBotRiskClassification {
                sector: Some("tech".to_string()),
                sector_source: Some("fixture".to_string()),
                factors: vec!["growth".to_string()],
            },
        );
        policy.classifications.insert(
            "BBB".to_string(),
            WatchBotRiskClassification {
                sector: Some("tech".to_string()),
                sector_source: Some("fixture".to_string()),
                factors: vec!["value".to_string()],
            },
        );
        let usage = build_risk_usage(
            &policy,
            "ls:prod:acct",
            "KRW",
            1_000,
            vec![("AAA".to_string(), 250), ("BBB".to_string(), 100)],
        );
        assert_eq!(usage.gross_exposure, 350);
        assert_eq!(usage.sector_exposure.get("tech"), Some(&350));
        let reason = exposure_block_reason(&policy, &usage, "BBB", 100).unwrap();
        assert!(reason.contains("업종 tech"));
        // SELL has no call site into this BUY-only gate; the pure exposure gate
        // itself remains deterministic for candidate additions.
        assert!(
            exposure_block_reason(&WatchBotRiskPolicy::default(), &usage, "CCC", 999).is_none()
        );
    }

    #[test]
    fn activity_breaker_uses_market_date_and_persisted_window() {
        let policy = WatchBotRiskPolicy {
            rejection_rate_limit_pct: Some(50.0),
            rejection_window_orders: Some(4),
            rejection_min_samples: Some(2),
            ..WatchBotRiskPolicy::default()
        };
        let attempts = vec![
            WatchBotOrderAttempt {
                timestamp: "2026-08-29T00:01:00+09:00".to_string(),
                side: "BUY".to_string(),
                status: "accepted".to_string(),
            },
            WatchBotOrderAttempt {
                timestamp: "2026-08-29T00:02:00+09:00".to_string(),
                side: "BUY".to_string(),
                status: "unknown".to_string(),
            },
        ];
        let now = chrono::DateTime::parse_from_rfc3339("2026-08-29T12:00:00+09:00")
            .unwrap()
            .timestamp();
        let (daily, samples, rate) = activity_usage(&attempts, &policy, now, WatchBotMoney::KRW);
        assert_eq!((daily, samples), (2, 2));
        assert_eq!(rate, Some(50.0));
        let reason = activity_block_reason(&policy, daily, samples, rate).unwrap();
        assert!(reason.contains("거부/불명확"));
        // Old saved setting is ignored and omitted on the next serialization.
        let old_only: WatchBotRiskPolicy = serde_json::from_value(serde_json::json!({"max_daily_entry_orders": 1})).unwrap();
        assert!(serde_json::to_value(&old_only).unwrap().get("max_daily_entry_orders").is_none());
        assert!(activity_block_reason(&old_only, 20, 0, None).is_none());
    }

    #[test]
    fn correlation_aligns_on_timestamp_and_rejects_zero_variance() {
        let left = candles(&[100.0, 101.0, 103.0, 106.0, 110.0]);
        let right = candles(&[200.0, 202.0, 206.0, 212.0, 220.0]);
        let correlation = aligned_return_correlation(&left, &right, 4).unwrap();
        assert!(correlation > 0.99);
        assert!(aligned_return_correlation(&left, &candles(&[5.0; 5]), 4).is_err());
    }

    // AU-W-COST-F5 (r3 B1): an unresolved-cost bound carried from earlier days
    // is not today's loss. Day-start/peak are tracked net of the bound like the
    // equity the breakers compare, so a new day with no trades is 0% down.
    #[test]
    fn carried_cost_reserve_does_not_trip_daily_loss_or_drawdown() {
        let rows = vec![super::super::WatchBotStockRuntime { code: "069500".into(), strategy_cost_reserve: Some(5_000_000), ..Default::default() }];
        let yesterday = super::super::WatchBotPerformanceSummary {
            cash_balance: 100_000_000,
            day_start_equity: 100_000_000,
            day_start_date: Some("2000-01-01".into()),
            peak_equity: 100_000_000,
            ..Default::default()
        };
        let today = super::super::rebuild_job_performance(yesterday, &rows, &Default::default(), WatchBotMoney::KRW);
        // Same as evaluation.rs: equity - Σ strategy_cost_reserve.
        let state = PortfolioRiskState {
            equity: today.current_equity.saturating_sub(5_000_000),
            day_start_equity: today.day_start_equity,
            peak_equity: today.peak_equity,
            consecutive_losses: today.consecutive_losses,
        };
        assert_eq!(daily_loss_pct(state.equity, state.day_start_equity), 0.0);
        assert_eq!(evaluate_circuit_breakers(&limits(Some(3.0), None, None), &state), PortfolioRiskGate::Allow);
        // The peak recorded before the bound existed still counts it once (5%),
        // below a 10% drawdown limit; it does not grow day after day.
        assert!(!evaluate_circuit_breakers(&limits(None, Some(10.0), None), &state).is_blocked());
        let next_day = super::super::rebuild_job_performance(super::super::WatchBotPerformanceSummary { day_start_date: Some("2000-01-02".into()), ..today }, &rows, &Default::default(), WatchBotMoney::KRW);
        assert_eq!((next_day.day_start_equity, next_day.cost_reserve), (95_000_000, 5_000_000));
    }

    #[test]
    fn bars_per_year_for_counts_the_us_chronological_line_only_when_asked() {
        use MinuteSessionSpan::{Chronological, ChronologicalWithDaytime, Regular};
        for (tf, regular, chronological, with_daytime) in [
            ("1m", 390.0, 960.0, 1440.0),
            ("3m", 130.0, 320.0, 480.0),
            ("5m", 78.0, 192.0, 288.0),
            ("10m", 39.0, 96.0, 144.0),
            ("15m", 26.0, 64.0, 96.0),
            ("30m", 13.0, 32.0, 48.0),
            ("60m", 6.5, 16.0, 24.0),
            ("1h", 6.5, 16.0, 24.0),
        ] {
            assert_eq!(bars_per_year_for(tf, Regular), Some(252.0 * regular), "{tf} regular");
            assert_eq!(bars_per_year_for(tf, Chronological), Some(252.0 * chronological), "{tf} chronological");
            assert_eq!(bars_per_year_for(tf, ChronologicalWithDaytime), Some(252.0 * with_daytime), "{tf} with daytime");
        }
        assert_eq!(bars_per_year_for("5m", Chronological), Some(252.0 * 192.0));
        assert_eq!(bars_per_year_for("5m", Regular), Some(252.0 * 78.0));
        assert_eq!(bars_per_year_for("5m", ChronologicalWithDaytime), Some(252.0 * 288.0));
        for span in [Regular, Chronological, ChronologicalWithDaytime] {
            assert_eq!(bars_per_year_for("1d", span), Some(252.0));
            assert_eq!(bars_per_year_for("1w", span), Some(52.0));
            assert_eq!(bars_per_year_for("1mo", span), Some(12.0));
        }
        assert_eq!(bars_per_year_for("120m", Regular), Some(252.0 * 3.25));
        assert_eq!(bars_per_year_for("120m", Chronological), Some(252.0 * 8.0));
        assert_eq!(bars_per_year_for("120m", ChronologicalWithDaytime), Some(252.0 * 12.0));
        assert_eq!(bars_per_year_for("240m", Regular), Some(252.0 * 1.625));
        assert_eq!(bars_per_year_for("240m", Chronological), Some(252.0 * 4.0));
        assert_eq!(bars_per_year_for("240m", ChronologicalWithDaytime), Some(252.0 * 6.0));
    }
}
