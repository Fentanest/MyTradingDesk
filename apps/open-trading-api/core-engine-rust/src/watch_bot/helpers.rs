//! Watch-bot 내부 순수 공용 헬퍼.
//!
//! Track 2에서는 fill/quote supervisor가 똑같이 쓰던 1s→30s 지수 재연결
//! backoff만 여기로 수렴했다. LS REST/coordinator의 backoff는 admission 종류,
//! base/cap, jitter가 서로 달라 같은 의미가 아니므로 합치지 않는다.

use std::collections::BTreeMap;

use chrono::{DateTime, Utc};
use serde_json::Value;

use crate::{candle::Candle, graph_runtime::state::sync_builtin_state_from_price, indicators};

use super::model::{builder_state_indicator_params, json_param_f64, json_param_u64};
use super::{WatchBotJobConfig, WatchBotStockRuntime};

pub(super) const STREAM_RECONNECT_INITIAL_SECONDS: u64 = 1;

pub(super) fn next_stream_reconnect_backoff_seconds(current: u64) -> u64 {
    (current * 2).min(30)
}

#[derive(Debug, Clone, Default)]
pub(super) struct WatchBotStrategyStateSnapshot {
    pub regime: Option<String>,
    pub regime_score: Option<f64>,
    pub trailing_active: bool,
    pub trailing_reference_price: Option<f64>,
    pub opening_range_high: Option<f64>,
    pub opening_range_low: Option<f64>,
    pub opening_range_mid: Option<f64>,
    pub opening_range_range_pct: Option<f64>,
}

pub(super) fn format_krw(value: u64) -> String {
    let digits = value.to_string();
    let mut out = String::with_capacity(digits.len() + digits.len() / 3 + 1);
    let chars: Vec<char> = digits.chars().collect();
    for (index, ch) in chars.iter().enumerate() {
        out.push(*ch);
        let remaining = chars.len() - index - 1;
        if remaining > 0 && remaining % 3 == 0 {
            out.push(',');
        }
    }
    out.push('원');
    out
}

pub(super) fn is_within_cooldown(last_attempt: &str, cooldown_seconds: u64) -> bool {
    let Ok(parsed) = DateTime::parse_from_rfc3339(last_attempt) else {
        return false;
    };
    Utc::now() - parsed.with_timezone(&Utc) < chrono::Duration::seconds(cooldown_seconds as i64)
}

pub(super) fn normalize_hhmm_value(raw: Option<&str>) -> Option<String> {
    let raw = raw?.trim();
    if raw.is_empty() {
        return None;
    }
    let (hour_raw, minute_raw) = raw.split_once(':')?;
    let hour: u32 = hour_raw.trim().parse().ok()?;
    let minute: u32 = minute_raw.trim().parse().ok()?;
    if hour > 23 || minute > 59 {
        return None;
    }
    Some(format!("{hour:02}:{minute:02}"))
}

#[cfg(test)]
fn hhmm_to_minutes(raw: Option<&str>) -> Option<u32> {
    let normalized = normalize_hhmm_value(raw)?;
    let (hour_raw, minute_raw) = normalized.split_once(':')?;
    let hour: u32 = hour_raw.parse().ok()?;
    let minute: u32 = minute_raw.parse().ok()?;
    Some(hour * 60 + minute)
}

#[cfg(test)]
pub(super) fn is_new_entry_window_open_at_minutes(
    after_hhmm: Option<&str>,
    before_hhmm: Option<&str>,
    current_minutes: u32,
) -> bool {
    let now = current_minutes;
    if let Some(after) = hhmm_to_minutes(after_hhmm) {
        if now < after {
            return false;
        }
    }
    if let Some(before) = hhmm_to_minutes(before_hhmm) {
        if now > before {
            return false;
        }
    }
    true
}

#[cfg(test)]
pub(super) fn is_force_exit_due_at_minutes(
    force_exit_hhmm: Option<&str>,
    current_minutes: u32,
) -> bool {
    let Some(target) = hhmm_to_minutes(force_exit_hhmm) else {
        return false;
    };
    current_minutes >= target
}

pub(super) fn signal_dedup_key(
    signal_label: &str,
    candle_ts: i64,
    force_exit_due: bool,
    decision_holding_qty: u64,
) -> String {
    if force_exit_due && decision_holding_qty > 0 {
        format!("FORCE_SELL:{candle_ts}")
    } else {
        format!("{signal_label}:{candle_ts}")
    }
}

pub(super) fn should_skip_duplicate_signal(
    last_processed_signal_key: Option<&str>,
    next_signal_key: &str,
) -> bool {
    last_processed_signal_key
        .map(|value| value == next_signal_key)
        .unwrap_or(false)
}

pub(super) fn capture_runtime_state(row: &WatchBotStockRuntime) -> WatchBotStrategyStateSnapshot {
    WatchBotStrategyStateSnapshot {
        regime: row.current_regime.clone(),
        regime_score: row.current_regime_score,
        trailing_active: row.trailing_active,
        trailing_reference_price: row.trailing_reference_price,
        opening_range_high: row.opening_range_high,
        opening_range_low: row.opening_range_low,
        opening_range_mid: row.opening_range_mid,
        opening_range_range_pct: row.opening_range_range_pct,
    }
}

fn same_optional_f64(left: Option<f64>, right: Option<f64>) -> bool {
    match (left, right) {
        (Some(l), Some(r)) => (l - r).abs() < 0.0001,
        (None, None) => true,
        _ => false,
    }
}

fn format_price_snapshot(value: Option<f64>) -> String {
    value
        .filter(|raw| raw.is_finite() && *raw > 0.0)
        .map(|raw| format_krw(raw.round().max(0.0) as u64))
        .unwrap_or_else(|| "-".to_string())
}

fn format_pct_snapshot(value: Option<f64>) -> String {
    value
        .filter(|raw| raw.is_finite())
        .map(|raw| format!("{raw:.2}%"))
        .unwrap_or_else(|| "-".to_string())
}

pub(super) fn runtime_state_transition_messages(
    before: &WatchBotStrategyStateSnapshot,
    after: &WatchBotStrategyStateSnapshot,
) -> Vec<String> {
    let mut messages = Vec::new();

    let opening_range_changed =
        !same_optional_f64(before.opening_range_high, after.opening_range_high)
            || !same_optional_f64(before.opening_range_low, after.opening_range_low);
    if opening_range_changed
        && after.opening_range_high.is_some()
        && after.opening_range_low.is_some()
    {
        messages.push(format!(
            "시초 범위가 확보되었습니다: 상단 {} / 하단 {} / 중간 {} / 범위 {}",
            format_price_snapshot(after.opening_range_high),
            format_price_snapshot(after.opening_range_low),
            format_price_snapshot(after.opening_range_mid),
            format_pct_snapshot(after.opening_range_range_pct),
        ));
    }

    if before.regime != after.regime {
        if let Some(next) = after.regime.as_deref() {
            let label = if next == "supercycle" {
                "슈퍼사이클"
            } else {
                "일반"
            };
            let score_text = after
                .regime_score
                .filter(|value| value.is_finite())
                .map(|value| format!(" (점수 {:.2})", value))
                .unwrap_or_default();
            messages.push(format!(
                "현재 레짐이 {} 상태로 전환되었습니다{}",
                label, score_text
            ));
        }
    }

    if before.trailing_active != after.trailing_active {
        if after.trailing_active {
            messages.push(format!(
                "적응형 트레일이 활성화되었습니다. 기준가 {}",
                format_price_snapshot(after.trailing_reference_price)
            ));
        } else {
            messages.push("적응형 트레일이 비활성화되었습니다.".to_string());
        }
    }

    messages
}

fn is_intraday_timeframe(value: &str) -> bool {
    let trimmed = value.trim().to_ascii_lowercase();
    trimmed.ends_with('m') && !trimmed.ends_with("mo")
}

fn runtime_indicator_params(
    config: &WatchBotJobConfig,
    aliases: &[&str],
    fallback_keys: &[&str],
) -> Option<BTreeMap<String, Value>> {
    for alias in aliases {
        if let Some(params) = builder_state_indicator_params(config.builder_state.as_ref(), alias) {
            return Some(params);
        }
    }
    if fallback_keys
        .iter()
        .any(|key| config.params.contains_key(*key))
    {
        return Some(config.params.clone());
    }
    None
}

fn latest_finite(series: Vec<f64>) -> Option<f64> {
    series.into_iter().rev().find(|value| value.is_finite())
}

pub(super) fn refresh_runtime_context(
    row: &mut WatchBotStockRuntime,
    config: &WatchBotJobConfig,
    candles: &[Candle],
    market_price: f64,
) {
    if candles.is_empty() {
        return;
    }

    let latest_price = if market_price.is_finite() && market_price > 0.0 {
        Some(market_price)
    } else {
        candles
            .last()
            .map(|candle| candle.close)
            .filter(|value| value.is_finite())
    };

    if let Some(price) = latest_price {
        if row.strategy_qty.unwrap_or_default() > 0 {
            row.strategy_peak_price = Some(
                row.strategy_peak_price
                    .map(|value| value.max(price))
                    .unwrap_or(price),
            );
            row.strategy_trough_price = Some(
                row.strategy_trough_price
                    .map(|value| value.min(price))
                    .unwrap_or(price),
            );
        } else {
            row.strategy_peak_price = None;
            row.strategy_trough_price = None;
            row.trailing_active = false;
            row.trailing_reference_price = None;
            row.current_regime = None;
            row.current_regime_score = None;
        }

        sync_builtin_state_from_price(row, Some(price));
    }

    if is_intraday_timeframe(&config.signal_timeframe) {
        let params = runtime_indicator_params(
            config,
            &["opening_band", "opening_range"],
            &["opening_bars"],
        )
        .unwrap_or_else(|| {
            let mut map = BTreeMap::new();
            map.insert("opening_bars".to_string(), Value::from(1));
            map
        });
        let opening_bars = json_param_u64(&params, "opening_bars", 1) as usize;
        // Compute the opening-range bundle once and read all four outputs from it
        // (the per-output wrappers each recompute the identical bundle).
        let us_session = indicators::us_opening_session_code(
            Some(crate::us_session::ZONE_NAME),
            config.market_session.as_deref(),
        )
        .is_some();
        if us_session {
            // US input is one chronological pre/regular/after line: scope the range to
            // the selected window and read the current bar, so outside the window (or
            // before the range freezes) yesterday's value is not shown as today's.
            let (or_high, or_low, or_mid, or_range_pct) = indicators::opening_range_components_for_session(
                candles,
                opening_bars.max(1),
                Some(crate::us_session::ZONE_NAME),
                config.market_session.as_deref(),
            );
            let current = |series: Vec<f64>| series.last().copied().filter(|value| value.is_finite());
            row.opening_range_high = current(or_high);
            row.opening_range_low = current(or_low);
            row.opening_range_mid = current(or_mid);
            row.opening_range_range_pct = current(or_range_pct);
        } else {
            let (or_high, or_low, or_mid, or_range_pct) =
                indicators::opening_range_components(candles, opening_bars.max(1));
            row.opening_range_high = latest_finite(or_high);
            row.opening_range_low = latest_finite(or_low);
            row.opening_range_mid = latest_finite(or_mid);
            row.opening_range_range_pct = latest_finite(or_range_pct);
        }
    } else {
        row.opening_range_high = None;
        row.opening_range_low = None;
        row.opening_range_mid = None;
        row.opening_range_range_pct = None;
    }

    let adaptive_params = runtime_indicator_params(
        config,
        &["adaptive_guard", "adaptive_exit"],
        &[
            "lookback_bars",
            "offset_bars",
            "trend_period",
            "rsi_period",
            "regime_lookback",
            "base_trail_pct",
            "bull_trail_pct",
            "overheat_rsi",
        ],
    );
    let supercycle_params = runtime_indicator_params(
        config,
        &["supercycle", "supercycle_regime"],
        &[
            "slope_lookback",
            "atr_period",
            "atr_long_period",
            "min_atr_ratio",
            "volume_period",
            "min_volume_ratio",
            "min_score",
        ],
    );
    // Compute the adaptive-exit bundle once when adaptive params exist: the
    // bull_mode (regime) and trail_level (trailing stop) reads below both come
    // from the identical bundle, and each per-output wrapper would recompute it.
    let (adaptive_trail_level, adaptive_bull_mode) = match adaptive_params.as_ref() {
        Some(params) => {
            let bundle = indicators::adaptive_exit_components(
                candles,
                json_param_u64(params, "lookback_bars", 20) as usize,
                json_param_u64(params, "offset_bars", 1) as usize,
                json_param_u64(params, "trend_period", 20) as usize,
                json_param_u64(params, "rsi_period", 14) as usize,
                json_param_u64(params, "regime_lookback", 10) as usize,
                json_param_f64(params, "bull_floor", 40.0),
                json_param_f64(params, "base_trail_pct", 2.5),
                json_param_f64(params, "bull_trail_pct", 4.5),
                json_param_f64(params, "overheat_rsi", 72.0),
            );
            (Some(bundle.0), Some(bundle.4))
        }
        None => (None, None),
    };

    if let Some(params) = supercycle_params.as_ref() {
        // Compute the supercycle bundle once and read active + score from it.
        let (active_series, score_series) = indicators::supercycle_regime_components(
            candles,
            json_param_u64(params, "trend_period", 20) as usize,
            json_param_u64(params, "slope_lookback", 3) as usize,
            json_param_u64(params, "rsi_period", 14) as usize,
            json_param_u64(params, "regime_lookback", 10) as usize,
            json_param_f64(params, "bull_floor", 40.0),
            json_param_u64(params, "atr_period", 14) as usize,
            json_param_u64(params, "atr_long_period", 28) as usize,
            json_param_f64(params, "min_atr_ratio", 1.05),
            json_param_u64(params, "volume_period", 5) as usize,
            json_param_f64(params, "min_volume_ratio", 1.2),
            json_param_f64(params, "min_score", 3.0),
        );
        let active = latest_finite(active_series);
        let score = latest_finite(score_series);
        row.current_regime_score = score;
        row.current_regime = match active {
            Some(value) if value > 0.5 => Some("supercycle".to_string()),
            Some(_) => Some("normal".to_string()),
            None => row.current_regime.clone(),
        };
    } else if let Some(bull_mode_series) = adaptive_bull_mode {
        let bull_mode = latest_finite(bull_mode_series);
        row.current_regime_score = bull_mode;
        row.current_regime = match bull_mode {
            Some(value) if value > 0.5 => Some("supercycle".to_string()),
            Some(_) => Some("normal".to_string()),
            None => row.current_regime.clone(),
        };
    }

    if let Some(trail_level_series) = adaptive_trail_level {
        row.trailing_reference_price = latest_finite(trail_level_series);
        row.trailing_active = row.strategy_qty.unwrap_or_default() > 0
            && row
                .trailing_reference_price
                .map(|value| value.is_finite())
                .unwrap_or(false);
    } else if row.strategy_qty.unwrap_or_default() == 0 {
        row.trailing_active = false;
        row.trailing_reference_price = None;
    }
}

#[cfg(test)]
mod track2_helper_tests {
    use super::{
        latest_finite, next_stream_reconnect_backoff_seconds, refresh_runtime_context,
        STREAM_RECONNECT_INITIAL_SECONDS,
    };
    use crate::{candle::Candle, indicators};
    use crate::watch_bot::{WatchBotJobConfig, WatchBotStockRuntime};

    /// Without an explicit `lookback_bars`, the runtime context must use the same
    /// default (20) as `indicator_map.rs` adaptive_exit, not a drifted 12.
    #[test]
    fn adaptive_exit_runtime_context_defaults_lookback_bars_to_twenty() {
        let candles: Vec<Candle> = (0..40)
            .map(|i| {
                let base = 100.0 + ((i * 7) % 11) as f64 + i as f64 * 0.3;
                // One spike at bar 24 lies inside a 20-bar reference window but
                // outside a 12-bar one when evaluated at the last bar.
                let high = if i == 24 { base + 40.0 } else { base + 2.0 };
                Candle::new(1_780_000_000 + i * 900, base, high, base - 3.0 - (i % 5) as f64, base + 0.5, 100.0)
            })
            .collect();
        let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id": "job", "name": "job", "strategy_name": "adaptive",
            "params": { "offset_bars": 1 },
            "signal_timeframe": "15m"
        }))
        .expect("minimal config");
        let mut row = WatchBotStockRuntime {
            code: "005930".to_string(),
            name: "t".to_string(),
            strategy_qty: Some(1),
            ..WatchBotStockRuntime::default()
        };
        refresh_runtime_context(&mut row, &config, &candles, 110.0);

        let trail = |lookback: usize| {
            latest_finite(
                indicators::adaptive_exit_components(
                    &candles, lookback, 1, 20, 14, 10, 40.0, 2.5, 4.5, 72.0,
                )
                .0,
            )
        };
        assert!(trail(20).is_some());
        assert_ne!(trail(20), trail(12), "inputs must discriminate 12 from 20");
        assert_eq!(row.trailing_reference_price, trail(20));
    }

    #[test]
    fn fill_and_quote_stream_backoff_keeps_the_previous_sequence() {
        let mut current = STREAM_RECONNECT_INITIAL_SECONDS;
        let mut seen = vec![current];
        for _ in 0..7 {
            current = next_stream_reconnect_backoff_seconds(current);
            seen.push(current);
        }
        assert_eq!(seen, vec![1, 2, 4, 8, 16, 30, 30, 30]);
    }
}
