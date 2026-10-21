use std::collections::BTreeMap;

use chrono::NaiveDate;

use super::WatchBotRiskPolicy;

#[derive(Debug, Clone, PartialEq)]
pub(super) enum LongHorizonDecision {
    Disabled,
    Hold(String),
    Exit(String),
    EvidenceUnavailable(String),
}

pub(super) fn evaluate(
    policy: &WatchBotRiskPolicy,
    market_price: f64,
    fundamentals: &BTreeMap<String, f64>,
    today: NaiveDate,
) -> LongHorizonDecision {
    let enabled = policy.long_term_thesis.is_some()
        || policy.long_term_target_price.is_some()
        || policy.long_term_horizon_date.is_some()
        || policy.long_term_fundamental_metric.is_some();
    if !enabled {
        return LongHorizonDecision::Disabled;
    }
    let thesis = policy
        .long_term_thesis
        .as_deref()
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .unwrap_or("장기 투자 근거 없음");
    if let Some(target) = policy.long_term_target_price {
        if market_price.is_finite() && market_price >= target {
            return LongHorizonDecision::Exit(format!(
                "장기 목표가 도달: 현재가 {market_price:.4}, 목표가 {target:.4} · 투자 근거: {thesis}"
            ));
        }
    }
    if let Some(raw) = policy.long_term_horizon_date.as_deref() {
        let Ok(horizon) = NaiveDate::parse_from_str(raw, "%Y-%m-%d") else {
            return LongHorizonDecision::EvidenceUnavailable(
                "보유 기한 날짜가 올바르지 않습니다.".to_string(),
            );
        };
        if today >= horizon {
            return LongHorizonDecision::Exit(format!(
                "보유 기한 도달: {today} (기한 {horizon}) · 투자 근거: {thesis}"
            ));
        }
    }
    if let Some(metric) = policy.long_term_fundamental_metric.as_deref() {
        let label = match metric {
            "roe" => "자기자본이익률",
            "operating_margin" => "영업이익률",
            other => other,
        };
        let Some(baseline) = policy.long_term_fundamental_baseline else {
            return LongHorizonDecision::EvidenceUnavailable(format!(
                "{label} 기준값이 없어 재무 악화를 판정할 수 없습니다."
            ));
        };
        let Some(current) = fundamentals
            .get(metric)
            .copied()
            .filter(|value| value.is_finite())
        else {
            return LongHorizonDecision::EvidenceUnavailable(format!(
                "{label}의 현재 값이 없어 재무 악화를 판정할 수 없습니다."
            ));
        };
        let deterioration = ((baseline - current) / baseline.abs().max(f64::EPSILON)) * 100.0;
        let limit = policy.long_term_max_deterioration_pct.unwrap_or(20.0);
        if deterioration >= limit {
            return LongHorizonDecision::Exit(format!(
                "재무 악화: {label} {baseline:.4} → {current:.4} (악화 {deterioration:.2}%, 허용 {limit:.2}%) · 투자 근거: {thesis}"
            ));
        }
    }
    let after_tax_yield = policy.expected_dividend_yield_pct.map(|yield_pct| {
        yield_pct * (1.0 - policy.dividend_tax_rate_pct.unwrap_or_default() / 100.0)
    });
    LongHorizonDecision::Hold(format!(
        "장기 보유 유지 · 투자 근거: {thesis} · 세후 예상 배당수익률 {}",
        after_tax_yield
            .map(|value| format!("{value:.3}%"))
            .unwrap_or_else(|| "미설정".to_string())
    ))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn target_horizon_and_deterioration_are_explicit_exits() {
        let today = NaiveDate::from_ymd_opt(2026, 8, 29).unwrap();
        let mut policy = WatchBotRiskPolicy {
            long_term_thesis: Some("quality compounder".into()),
            long_term_target_price: Some(120.0),
            ..WatchBotRiskPolicy::default()
        };
        assert!(matches!(
            evaluate(&policy, 121.0, &BTreeMap::new(), today),
            LongHorizonDecision::Exit(_)
        ));
        policy.long_term_target_price = None;
        policy.long_term_fundamental_metric = Some("roe".into());
        policy.long_term_fundamental_baseline = Some(20.0);
        policy.long_term_max_deterioration_pct = Some(25.0);
        assert!(matches!(
            evaluate(
                &policy,
                100.0,
                &BTreeMap::from([("roe".into(), 14.0)]),
                today
            ),
            LongHorizonDecision::Exit(_)
        ));
        assert!(matches!(
            evaluate(&policy, 100.0, &BTreeMap::new(), today),
            LongHorizonDecision::EvidenceUnavailable(_)
        ));
    }
}
