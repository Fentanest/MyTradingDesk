use super::{WatchBotRiskPolicy, WatchBotStockRuntime};

fn timeframe_seconds(timeframe: &str) -> Option<i64> {
    match timeframe.trim().to_ascii_lowercase().as_str() {
        "1m" => Some(60),
        "3m" => Some(180),
        "5m" => Some(300),
        "15m" => Some(900),
        "30m" => Some(1_800),
        "60m" | "1h" => Some(3_600),
        "1d" | "d" => Some(86_400),
        _ => None,
    }
}

pub(super) fn regime_quantity(
    row: &mut WatchBotStockRuntime,
    policy: &WatchBotRiskPolicy,
    timeframe: &str,
    candle_ts: i64,
    quantity: u64,
) -> Result<(u64, f64, bool), String> {
    let Some(source) = policy.regime_source.as_deref() else {
        return Ok((quantity, 1.0, true));
    };
    if source != "supercycle_score" {
        return Err("지원하지 않는 regime source로 BUY를 차단합니다.".to_string());
    }
    let score = row
        .current_regime_score
        .filter(|value| value.is_finite())
        .ok_or_else(|| "레짐 점수 근거가 없어 BUY를 차단합니다.".to_string())?;
    let interval = timeframe_seconds(timeframe)
        .ok_or_else(|| "레짐 갱신주기를 해석할 수 없는 timeframe입니다.".to_string())?;
    let cadence = interval.saturating_mul(policy.regime_update_every_bars.unwrap_or(1) as i64);
    let due = row
        .regime_policy_observed_ts
        .map(|previous| candle_ts.saturating_sub(previous) >= cadence)
        .unwrap_or(true);
    let mut active = row.regime_policy_active.unwrap_or(false);
    if due {
        let on = policy.regime_bull_on_score.unwrap_or(0.5);
        let off = policy.regime_bull_off_score.unwrap_or(0.0);
        active = if active { score >= off } else { score >= on };
        row.regime_policy_active = Some(active);
        row.regime_policy_source = Some(source.to_string());
        row.regime_policy_observed_ts = Some(candle_ts);
        row.regime_policy_observed_at =
            chrono::DateTime::from_timestamp(candle_ts, 0).map(|value| value.to_rfc3339());
    }
    let weight = if active {
        policy.regime_bull_weight.unwrap_or(1.0)
    } else {
        policy.regime_bear_weight.unwrap_or(1.0)
    };
    if !(weight.is_finite() && (0.0..=1.0).contains(&weight)) {
        return Err("레짐 비중 계약이 유효하지 않아 BUY를 차단합니다.".to_string());
    }
    let adjusted = ((quantity as f64) * weight).floor() as u64;
    if adjusted == 0 {
        return Err(format!(
            "레짐 정책({source}, active={active}, score={score:.3}) 비중이 0이라 BUY를 차단합니다."
        ));
    }
    Ok((adjusted.min(quantity), weight, active))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hysteresis_and_cadence_are_persistent_and_reduction_only() {
        let policy = WatchBotRiskPolicy {
            regime_source: Some("supercycle_score".into()),
            regime_update_every_bars: Some(2),
            regime_bull_on_score: Some(1.0),
            regime_bull_off_score: Some(0.5),
            regime_bull_weight: Some(1.0),
            regime_bear_weight: Some(0.25),
            ..WatchBotRiskPolicy::default()
        };
        let mut row = WatchBotStockRuntime {
            current_regime_score: Some(1.2),
            ..WatchBotStockRuntime::default()
        };
        assert_eq!(
            regime_quantity(&mut row, &policy, "1m", 120, 8).unwrap().0,
            8
        );
        row.current_regime_score = Some(0.4);
        // one bar later: cadence holds the prior bull decision
        assert_eq!(
            regime_quantity(&mut row, &policy, "1m", 180, 8).unwrap().0,
            8
        );
        // two bars later: off threshold applies
        assert_eq!(
            regime_quantity(&mut row, &policy, "1m", 240, 8).unwrap().0,
            2
        );
    }
}
