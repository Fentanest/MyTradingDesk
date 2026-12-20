//! U8: freeze job/default values; never invent a WTS exit-policy ordering.
use std::collections::BTreeMap;

use serde::{Deserialize, Serialize};
use serde_json::Value;

use crate::parser::KisStrategy;

/// R5a/B1: 포트폴리오 위험 한도 5개 키. 작업 `risk` 덮어쓰기로는 설정할 수 없다(D540 보수적 병합 우회 차단).
pub const PORTFOLIO_RISK_KEYS: [&str; 5] = [
    "max_open_positions",
    "daily_loss_limit_pct",
    "max_drawdown_limit_pct",
    "min_cash_reserve_pct",
    "volatility_target",
];

/// 작업 `risk` 덮어쓰기에 포트폴리오 위험 키가 있으면 거절 사유를 돌려준다.
pub fn portfolio_overlay_rejection(risk: &serde_json::Map<String, Value>) -> Option<String> {
    let keys: Vec<&str> = PORTFOLIO_RISK_KEYS
        .iter()
        .copied()
        .filter(|k| risk.contains_key(*k))
        .collect();
    (!keys.is_empty()).then(|| {
        format!(
            "risk.{}: 포트폴리오 위험 한도는 전용 작업 필드(max_concurrent_positions·daily_loss_limit_pct·max_drawdown_limit_pct·min_cash_reserve_pct·risk_policy.volatility_*)로만 설정하세요",
            keys.join(", risk.")
        )
    })
}

#[derive(Debug, Clone, Default, Deserialize)]
pub struct JobRiskPolicy {
    pub risk: Option<serde_json::Map<String, Value>>,
    pub auto_sell: Option<bool>,
    pub protective_stop_price: Option<f64>,
    pub protective_take_profit_price: Option<f64>,
    pub entry_allowed_after_hhmm: Option<String>,
    pub entry_allowed_before_hhmm: Option<String>,
    pub force_exit_at_hhmm: Option<String>,
    pub allow_overnight: Option<bool>,
}

#[derive(Debug, Clone, Serialize)]
pub struct EffectiveRiskPolicy {
    pub auto_sell: bool,
    pub protective_stop_price: Option<f64>,
    pub protective_take_profit_price: Option<f64>,
    pub entry_after: Option<u32>,
    pub entry_before: Option<u32>,
    pub force_exit: Option<u32>,
    pub allow_overnight: bool,
    pub max_position_size: Option<f64>,
    /// R5a: YAML 포트폴리오 위험 한도(범위 검증 후 노출). 켜지 않으면 `None`.
    pub max_open_positions: Option<u64>,
    pub daily_loss_limit_pct: Option<f64>,
    pub max_drawdown_limit_pct: Option<f64>,
    pub min_cash_reserve_pct: Option<f64>,
    /// `enabled == true` 일 때만 채운다.
    pub volatility_target: Option<crate::parser::VolatilityTargetConfig>,
    pub snapshot: Value,
    pub sources: BTreeMap<String, String>,
    pub unresolved: Vec<String>,
    /// `unresolved` 중 작업에서 값을 정하면 풀리는 `risk.*` ↔ `watch_bot.time_window` 차이.
    pub job_resolvable_conflicts: Vec<String>,
    /// O1: 전략 `strategy.order` 가 `limit`+`DAY`+`offset_pct` 로 풀린 값(체결 허용 폭 %). `None` = 전략이
    /// 주문 유형을 정하지 않음(작업 설정 그대로). 스톱·BAR·틱 오프셋은 여기까지 오지 못하고 해석에서 거절된다.
    pub strategy_limit_cap_pct: Option<f64>,
}

impl Default for EffectiveRiskPolicy {
    fn default() -> Self {
        Self {
            auto_sell: true,
            protective_stop_price: None,
            protective_take_profit_price: None,
            allow_overnight: true,
            entry_after: None,
            entry_before: None,
            force_exit: None,
            max_position_size: None,
            max_open_positions: None,
            daily_loss_limit_pct: None,
            max_drawdown_limit_pct: None,
            min_cash_reserve_pct: None,
            volatility_target: None,
            snapshot: Value::Null,
            sources: BTreeMap::new(),
            unresolved: Vec::new(),
            job_resolvable_conflicts: Vec::new(),
            strategy_limit_cap_pct: None,
        }
    }
}

fn minutes(raw: Option<&str>) -> Result<Option<u32>, String> {
    let Some(raw) = raw.filter(|s| !s.trim().is_empty()) else {
        return Ok(None);
    };
    let digits = raw.trim().replace(':', "");
    if digits.len() == 4 && digits.is_ascii() {
        if let (Ok(h), Ok(m)) = (digits[..2].parse::<u32>(), digits[2..].parse::<u32>()) {
            if h < 24 && m < 60 {
                return Ok(Some(h * 60 + m));
            }
        }
    }
    Err(format!("시각 형식이 잘못됐습니다: {raw} — 09:05처럼 입력하세요"))
}

impl JobRiskPolicy {
    /// Preserve field presence: omitted enabled/percent inherit; false/zero override.
    pub fn apply(&self, doc: &KisStrategy) -> Result<KisStrategy, String> {
        let Some(request) = &self.risk else {
            return Ok(doc.clone());
        };
        if let Some(reason) = portfolio_overlay_rejection(request) {
            return Err(reason);
        }
        let mut document = serde_json::to_value(doc).map_err(|e| e.to_string())?;
        let mut risk = document
            .get("risk")
            .and_then(Value::as_object)
            .cloned()
            .unwrap_or_default();
        for (key, value) in request {
            if let (Some(current), Some(patch)) = (
                risk.get_mut(key).and_then(Value::as_object_mut),
                value.as_object(),
            ) {
                current.extend(patch.clone());
            } else {
                risk.insert(key.clone(), value.clone());
            }
        }
        document["risk"] = Value::Object(risk);
        // Use the canonical parser so request keys/types cannot bypass the YAML contract.
        crate::parser::parse_yaml_str(&serde_yaml::to_string(&document).map_err(|e| e.to_string())?)
            .map_err(|e| e.to_string())
    }
}

impl EffectiveRiskPolicy {
    pub fn resolve(original: &KisStrategy, job: &JobRiskPolicy) -> Self {
        // B1: 포트폴리오 한도는 덮어쓰기 전 원본 YAML 에서만 읽는다.
        let yaml_risk = original.risk.clone().unwrap_or_default();
        let doc = match job.apply(original) {
            Ok(doc) => doc,
            Err(reason) => {
                return Self {
                    unresolved: vec![reason],
                    ..Self::default()
                }
            }
        };
        let risk = doc.risk.clone().unwrap_or_default();
        let window = doc.watch_bot.as_ref().and_then(|w| w.time_window.as_ref());
        let entry = risk
            .entry_window
            .as_ref()
            .filter(|x| x.enabled == Some(true));
        let stop = risk.time_stop.as_ref().filter(|x| x.enabled == Some(true));
        let mut out = Self {
            auto_sell: job.auto_sell.unwrap_or(true),
            protective_stop_price: job.protective_stop_price,
            protective_take_profit_price: job.protective_take_profit_price,
            allow_overnight: true,
            snapshot: serde_json::to_value(&risk).unwrap(),
            ..Self::default()
        };
        for (key, value) in out.snapshot.as_object().unwrap() {
            out.sources.insert(format!("risk.{key}"), "risk".into());
            if let Some(fields) = value.as_object() {
                for field in fields.keys() {
                    out.sources
                        .insert(format!("risk.{key}.{field}"), "risk".into());
                }
            }
        }
        let mut choose = |name: &str,
                          request: Option<Value>,
                          risk_value: Option<Value>,
                          watch_value: Option<Value>| {
            let (value, source) = if request.is_some() {
                (request, "request")
            } else if risk_value.is_some()
                && job.risk.as_ref().is_some_and(|r| {
                    let (block, field) = match name {
                        "force_exit_at_hhmm" => ("time_stop", "force_exit_at_hhmm"),
                        "entry_allowed_after_hhmm" => ("entry_window", "allow_entry_after_hhmm"),
                        "entry_allowed_before_hhmm" => ("entry_window", "allow_entry_before_hhmm"),
                        _ => ("entry_window", "allow_overnight"),
                    };
                    r.get(block).and_then(|v| v.get(field)).is_some()
                })
            {
                (risk_value, "request")
            } else if risk_value.is_some() && watch_value.is_some() && risk_value != watch_value {
                let label = match name {
                    "force_exit_at_hhmm" => "강제 청산 시각",
                    "entry_allowed_after_hhmm" => "진입 허용 시작",
                    "entry_allowed_before_hhmm" => "진입 허용 마감",
                    _ => "오버나잇 보유",
                };
                let message = format!(
                    "{name}: 전략의 리스크 관리 값과 워치봇 기본값이 다릅니다 — 작업에서 {label}을(를) 정하세요"
                );
                out.job_resolvable_conflicts.push(message.clone());
                out.unresolved.push(message);
                (None, "unresolved")
            } else if risk_value.is_some() {
                (risk_value, "risk")
            } else {
                (watch_value, "watch_bot")
            };
            if value.is_some() {
                out.sources.insert(name.into(), source.into());
            }
            value
        };
        let after = choose(
            "entry_allowed_after_hhmm",
            job.entry_allowed_after_hhmm.clone().map(Value::String),
            entry
                .and_then(|x| x.allow_entry_after_hhmm.clone())
                .map(Value::String),
            window
                .and_then(|x| x.allow_entry_after_hhmm.clone())
                .map(Value::String),
        );
        let before = choose(
            "entry_allowed_before_hhmm",
            job.entry_allowed_before_hhmm.clone().map(Value::String),
            entry
                .and_then(|x| x.allow_entry_before_hhmm.clone())
                .map(Value::String),
            window
                .and_then(|x| x.allow_entry_before_hhmm.clone())
                .map(Value::String),
        );
        let force = choose(
            "force_exit_at_hhmm",
            job.force_exit_at_hhmm.clone().map(Value::String),
            stop.and_then(|x| x.force_exit_at_hhmm.clone())
                .map(Value::String),
            window
                .and_then(|x| x.force_exit_at_hhmm.clone())
                .map(Value::String),
        );
        let overnight = choose(
            "allow_overnight",
            job.allow_overnight.map(Value::Bool),
            entry.and_then(|x| x.allow_overnight).map(Value::Bool),
            window.and_then(|x| x.allow_overnight).map(Value::Bool),
        );
        out.allow_overnight = overnight.and_then(|x| x.as_bool()).unwrap_or(true);
        for (raw, target) in [
            (after, &mut out.entry_after),
            (before, &mut out.entry_before),
            (force, &mut out.force_exit),
        ] {
            match minutes(raw.as_ref().and_then(Value::as_str)) {
                Ok(value) => *target = value,
                Err(reason) => out.unresolved.push(reason),
            }
        }
        out.max_position_size = risk.max_position_size;
        if out
            .max_position_size
            .is_some_and(|x| !x.is_finite() || !(0.0..=1.0).contains(&x))
        {
            out.unresolved
                .push("risk.max_position_size: 최대 포지션 비중은 0에서 1 사이여야 합니다".into());
        }
        out.resolve_portfolio_risk(&yaml_risk);
        if let Some(request) = &job.risk {
            for (key, value) in request {
                if let Some(fields) = value.as_object() {
                    out.sources
                        .insert(format!("risk.{key}"), "request_overlay".into());
                    for field in fields.keys() {
                        out.sources
                            .insert(format!("risk.{key}.{field}"), "request".into());
                    }
                } else {
                    out.sources.insert(format!("risk.{key}"), "request".into());
                }
            }
        }
        out
    }

    /// R5a: YAML 포트폴리오 위험 한도를 노출하되, 범위 밖·비유한 값은 조용히 쓰지 않고 fail-closed 한다.
    fn resolve_portfolio_risk(&mut self, risk: &crate::parser::Risk) {
        let mut bad = |name: &str, why: &str| {
            self.unresolved.push(format!("risk.{name}: {why}"));
        };
        let pct = |v: f64, max_exclusive: bool| {
            v.is_finite() && v > 0.0 && if max_exclusive { v < 100.0 } else { v <= 100.0 }
        };
        let mut out = (None, None, None, None, None);
        match risk.max_open_positions {
            Some(0) => bad("max_open_positions", "최대 동시 보유 종목 수는 1 이상이어야 합니다"),
            v => out.0 = v,
        }
        match risk.daily_loss_limit_pct {
            Some(v) if !pct(v, false) => bad("daily_loss_limit_pct", "일일 손실 한도는 0 초과 100 이하여야 합니다"),
            v => out.1 = v,
        }
        match risk.max_drawdown_limit_pct {
            Some(v) if !pct(v, false) => bad("max_drawdown_limit_pct", "누적 낙폭 한도는 0 초과 100 이하여야 합니다"),
            v => out.2 = v,
        }
        match risk.min_cash_reserve_pct {
            Some(v) if !(v.is_finite() && (0.0..100.0).contains(&v)) => {
                bad("min_cash_reserve_pct", "최소 현금 유보 비율은 0 이상 100 미만이어야 합니다")
            }
            v => out.3 = v,
        }
        if let Some(vt) = risk.volatility_target.as_ref().filter(|v| v.enabled) {
            let ok = vt.target_annual_pct.is_some_and(|v| v.is_finite() && v > 0.0)
                && vt.lookback_bars.is_none_or(|n| n >= 3)
                && vt.max_scale.is_none_or(|v| v.is_finite() && v > 0.0);
            if ok {
                out.4 = Some(vt.clone());
            } else {
                bad("volatility_target", "target_annual_pct>0, lookback_bars>=3, max_scale>0 이어야 합니다");
            }
        }
        (
            self.max_open_positions,
            self.daily_loss_limit_pct,
            self.max_drawdown_limit_pct,
            self.min_cash_reserve_pct,
            self.volatility_target,
        ) = out;
    }

    pub fn validate(&self, intraday: bool) -> Result<(), String> {
        if !self.unresolved.is_empty() {
            return Err(format!(
                "RISK_POLICY_UNRESOLVED: {}",
                self.unresolved.join("; ")
            ));
        }
        self.validate_policy_rules(intraday)
    }

    /// Policy rules independent of `unresolved` — single source shared by the
    /// job path (`validate`) and the import/validate endpoints.
    pub fn validate_policy_rules(&self, intraday: bool) -> Result<(), String> {
        if !self.allow_overnight && self.force_exit.is_none() {
            return Err(
                "RISK_POLICY_UNRESOLVED: 오버나이트 금지(allow_overnight=false)를 쓰려면 장 마감 전 강제 청산 시각(force_exit_at_hhmm)을 함께 지정해야 합니다 — force_exit_at_hhmm(예: 국장 15:20, 미장 15:50)을 설정하거나 allow_overnight를 true로 변경하세요"
                    .into(),
            );
        }
        if !intraday && self.needs_clock() {
            return Err(
                "RISK_POLICY_UNRESOLVED: 진입 허용 시각·강제 청산 시각은 분봉 실행에서만 쓸 수 있습니다 — 시각 설정을 비우세요"
                    .into(),
            );
        }
        Ok(())
    }

    pub fn needs_clock(&self) -> bool {
        self.entry_after.is_some() || self.entry_before.is_some() || self.force_exit.is_some()
    }

    /// WTS protection pass precedes the ordinary graph pass, independently of auto_sell.
    /// Historical callers supply only the current completed bar's close and session clock.
    pub fn priority_exit(&self, quantity: i64, price: f64, minutes: Option<u32>) -> Option<&'static str> {
        if quantity <= 0 || !price.is_finite() || price <= 0.0 {
            return None;
        }
        if self.protective_stop_price.filter(|p| p.is_finite() && *p > 0.0).is_some_and(|p| price <= p) {
            return Some("보호 손절가 도달");
        }
        if self.protective_take_profit_price.filter(|p| p.is_finite() && *p > 0.0).is_some_and(|p| price >= p) {
            return Some("보호 익절가 도달");
        }
        if self.force_exit.zip(minutes).is_some_and(|(force, now)| now >= force) {
            return Some("FORCE_SELL");
        }
        None
    }

    pub fn entry_open(&self, minutes: u32) -> bool {
        self.entry_after.is_none_or(|x| minutes >= x)
            && self.entry_before.is_none_or(|x| minutes <= x)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn policy(allow_overnight: bool, force_exit: Option<u32>) -> EffectiveRiskPolicy {
        EffectiveRiskPolicy {
            allow_overnight,
            force_exit,
            ..EffectiveRiskPolicy::default()
        }
    }

    #[test]
    fn overnight_off_without_force_exit_is_rejected() {
        for intraday in [true, false] {
            let err = policy(false, None).validate(intraday).unwrap_err();
            assert!(err.contains("RISK_POLICY_UNRESOLVED"), "{err}");
            assert!(err.contains("force_exit_at_hhmm"), "{err}");
        }
    }

    #[test]
    fn force_exit_fires_when_allow_overnight_is_true() {
        let p = policy(true, Some(15 * 60 + 20));
        assert!(p.needs_clock());
        assert_eq!(p.priority_exit(10, 100.0, Some(15 * 60 + 19)), None);
        assert_eq!(p.priority_exit(10, 100.0, Some(15 * 60 + 20)), Some("FORCE_SELL"));
        // The allow_overnight=false without force_exit rule stays unchanged.
        assert!(policy(false, None).validate_policy_rules(true).is_err());
    }

    #[test]
    fn overnight_off_with_force_exit_or_overnight_on_passes() {
        assert!(policy(false, Some(15 * 60 + 20)).validate(true).is_ok());
        assert!(policy(true, None).validate(true).is_ok());
    }

    #[test]
    fn s2_risk_extensions_resolve_without_refusal() {
        let base = "version: \"1.2\"\nmetadata: {name: t}\nstrategy:\n  id: t\n  indicators: [{id: sma, alias: sma_1, params: {period: 5}}]\n  entry: {logic: AND, conditions: [{indicator: close, operator: greater_than, compare_to: sma_1}]}\n  exit: {logic: OR, conditions: [{indicator: close, operator: less_than, compare_to: sma_1}]}\nrisk:\n";
        for body in [
            "  stop_loss: {enabled: true, basis: atr, atr_period: 14, atr_multiplier: 2}\n",
            "  time_stop: {enabled: false, max_bars: 5}\n",
            "  reentry_cooldown: {enabled: true, bars: 2}\n",
            "  max_scale_in_count: 1\n",
        ] {
            let doc = crate::parser::parse_yaml_str(&format!("{base}{body}")).unwrap();
            let policy = EffectiveRiskPolicy::resolve(&doc, &JobRiskPolicy::default());
            assert!(policy.unresolved.is_empty(), "{body}: {:?}", policy.unresolved);
            policy.validate(true).unwrap_or_else(|e| panic!("{body}: {e}"));
        }
        // allow_overnight=false alone is still refused (no force-exit anchor).
        let overnight = crate::parser::parse_yaml_str(&format!("{base}  max_scale_in_count: 1\nwatch_bot:\n  time_window: {{allow_overnight: false}}\n")).unwrap();
        let err = EffectiveRiskPolicy::resolve(&overnight, &JobRiskPolicy::default()).validate(true).unwrap_err();
        assert!(err.contains("RISK_POLICY_UNRESOLVED") && err.contains("force_exit_at_hhmm"), "{err}");
        let plain = crate::parser::parse_yaml_str(&format!("{base}  stop_loss: {{enabled: true, percent: 3}}\n")).unwrap();
        assert!(EffectiveRiskPolicy::resolve(&plain, &JobRiskPolicy::default()).validate(true).is_ok());
    }

    #[test]
    fn r5a_portfolio_risk_resolves_and_invalid_values_fail_closed() {
        let base = "version: \"1.2\"\nmetadata: {name: t}\nstrategy:\n  id: t\n  indicators: [{id: sma, alias: sma_1, params: {period: 5}}]\n  entry: {logic: AND, conditions: [{indicator: close, operator: greater_than, compare_to: sma_1}]}\n  exit: {logic: OR, conditions: [{indicator: close, operator: less_than, compare_to: sma_1}]}\n";
        let resolve = |risk: &str| {
            let doc = crate::parser::parse_yaml_str(&format!("{base}risk:\n{risk}")).unwrap();
            EffectiveRiskPolicy::resolve(&doc, &JobRiskPolicy::default())
        };
        let ok = resolve("  max_open_positions: 2\n  daily_loss_limit_pct: 2\n  max_drawdown_limit_pct: 10\n  min_cash_reserve_pct: 0\n  volatility_target: {enabled: true, target_annual_pct: 15, lookback_bars: 20, max_scale: 1}\n");
        ok.validate(true).unwrap();
        assert_eq!(ok.max_open_positions, Some(2));
        assert_eq!(ok.daily_loss_limit_pct, Some(2.0));
        assert_eq!(ok.max_drawdown_limit_pct, Some(10.0));
        assert_eq!(ok.min_cash_reserve_pct, Some(0.0));
        assert_eq!(ok.volatility_target.as_ref().and_then(|v| v.target_annual_pct), Some(15.0));
        for bad in [
            "  max_open_positions: 0\n",
            "  daily_loss_limit_pct: 0\n",
            "  daily_loss_limit_pct: 101\n",
            "  max_drawdown_limit_pct: -1\n",
            "  min_cash_reserve_pct: 100\n",
            "  min_cash_reserve_pct: -1\n",
            "  volatility_target: {enabled: true, target_annual_pct: 15, lookback_bars: 2}\n",
            "  volatility_target: {enabled: true, target_annual_pct: 15, max_scale: 0}\n",
        ] {
            // The canonical parser and the policy resolver both reject it (fail-closed either way).
            let parsed = crate::parser::parse_yaml_str(&format!("{base}risk:\n{bad}"));
            if let Ok(doc) = parsed {
                let err = EffectiveRiskPolicy::resolve(&doc, &JobRiskPolicy::default()).validate(true).unwrap_err();
                assert!(err.contains("RISK_POLICY_UNRESOLVED"), "{bad}: {err}");
            }
        }
        // 꺼진 변동성 목표는 노출하지 않는다.
        assert!(resolve("  volatility_target: {enabled: false}\n").volatility_target.is_none());
        let sizing = |body: &str| {
            // The canonical parser may already reject the document with the same error code.
            let doc = crate::parser::parse_yaml_str(&format!("{base}  position_sizing: {body}\n")).map_err(|e| e.to_string())?;
            crate::graph_runtime::model::validate_position_sizing(&doc)
        };
        use crate::graph_runtime::model::PositionSizingRule::AtrRisk;
        // The parser contract (R2) requires explicit period/multiplier.
        assert!(sizing("{basis: atr_risk, value: 1}").is_err());
        assert_eq!(sizing("{basis: atr_risk, value: 1, atr_period: 3, atr_multiplier: 1.5}"), Ok(Some(AtrRisk { value_pct: 1.0, atr_period: 3, atr_multiplier: 1.5 })));
        for bad in [
            "{basis: atr_risk, value: 0}",
            "{basis: atr_risk, value: 101}",
            "{basis: atr_risk, value: 1, atr_period: 0}",
            "{basis: atr_risk, value: 1, atr_multiplier: 0}",
            "{basis: equity_pct, value: 10, atr_period: 3}",
        ] {
            assert!(sizing(bad).unwrap_err().starts_with("POSITION_SIZING_INVALID"), "{bad}");
        }
        // 일반 위험·사이징은 영향이 없다.
        let plain = crate::parser::parse_yaml_str(&format!("{base}  position_sizing: {{basis: equity_pct, value: 10}}\nrisk:\n  stop_loss: {{enabled: true, percent: 3}}\n")).unwrap();
        assert!(crate::graph_runtime::model::collect_strategy_risk_settings(&plain).is_ok());
    }

    #[test]
    fn builtin_surge_templates_pass_validation() {
        for name in [
            "surge_breakout_breakeven_1m.kis.yaml",
            "surge_breakout_trailing_1m.kis.yaml",
        ] {
            let path = format!(
                "{}/../backtester/templates/{name}",
                env!("CARGO_MANIFEST_DIR")
            );
            let text = std::fs::read_to_string(&path).unwrap();
            let doc = crate::parser::parse_yaml_str(&text).unwrap();
            let eff = EffectiveRiskPolicy::resolve(&doc, &JobRiskPolicy::default());
            assert_eq!(eff.force_exit, Some(15 * 60 + 20), "{name}");
            eff.validate(true).unwrap_or_else(|e| panic!("{name}: {e}"));
        }
    }
}
