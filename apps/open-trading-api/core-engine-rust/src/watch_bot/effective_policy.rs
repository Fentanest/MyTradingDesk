//! SPL-S8: adapt persisted job overrides to the shared WTS/candle policy snapshot.
use super::{
    decision::ResolvedJobRuntime, PositionSizingSnapshot, WatchBotJobConfig, WatchBotMoney,
};
use crate::graph_runtime::{
    model::PositionSizingRule,
    risk_policy::{EffectiveRiskPolicy, JobRiskPolicy},
};

pub(crate) enum SizingRequestState {
    Omitted,
    Committed,
}

/// Shared by activation, order sizing and the policy summary. This classifies
/// request presence, not numeric validity. Explicit legacy quantities retain
/// their existing meaning, including quantity + fixed_quantity serialization.
pub(crate) fn sizing_request_state(
    config: &WatchBotJobConfig,
) -> Result<SizingRequestState, &'static str> {
    if config.quantity_per_trade.is_some() {
        return Ok(SizingRequestState::Committed);
    }
    // SPL-S8-F2 c2 / plan v4.16: a partial pair is rejected even when its
    // basis matches YAML. Do not restore F1's same-basis value inheritance.
    match (&config.buy_sizing_basis, config.buy_sizing_value) {
        (None, None) => Ok(SizingRequestState::Omitted),
        (Some(_), Some(_)) => Ok(SizingRequestState::Committed),
        (Some(_), None) => Err("RISK_POLICY_UNRESOLVED: buy_sizing_value: 한 번에 얼마나 살지 고른 뒤 값도 입력해야 합니다"),
        (None, Some(_)) => Err("RISK_POLICY_UNRESOLVED: buy_sizing_basis: 한 번에 얼마나 살지 방식을 골라야 합니다"),
    }
}

/// O1: `strategy.order` 를 워치봇 실행 정책으로 푼다. 워치봇이 실행하는 것은 `limit` + `time_in_force: DAY`
/// + `offset_pct`(0~10, 시장가 대비 체결 허용 폭)뿐이다. 그 밖의 설정은 **조용히 시장가로 내리지 않고**
/// `RISK_POLICY_UNRESOLVED: strategy.order.<필드>` 로 활성화·해석 시점에 거절한다.
/// 생략·`market` = `None`(작업 설정 그대로). 작업이 이미 지정가(`order_price_type = limit`)를 확정했다면
/// 전략 오프셋과 작업 허용 폭이 같아야 하고, 다르면 어느 한쪽을 고르지 않고 거절한다.
pub(super) fn strategy_order_limit_cap(
    doc: &crate::parser::KisStrategy,
    config: &WatchBotJobConfig,
) -> Result<Option<f64>, String> {
    use crate::graph_runtime::model::{validate_strategy_order, OrderOffset, StrategyOrderKind};
    let Some(rule) = validate_strategy_order(doc)? else {
        return Ok(None);
    };
    let unresolved = |field: &str, why: &str| format!("RISK_POLICY_UNRESOLVED: strategy.order.{field}: {why}");
    if rule.kind == StrategyOrderKind::Stop {
        return Err(unresolved("type", "스톱 주문은 워치봇이 지원하지 않습니다(백테스트 전용). 시장가 또는 지정가로 바꿔 주세요"));
    }
    if !rule.day {
        return Err(unresolved("time_in_force", "봉 단위 자동 취소(BAR)는 워치봇이 지원하지 않습니다(백테스트 전용). 당일 유효(DAY)로 바꿔 주세요"));
    }
    let cap = match rule.offset {
        OrderOffset::Ticks(_) => {
            return Err(unresolved("offset_ticks", "틱 단위 오프셋은 워치봇이 지원하지 않습니다(백테스트 전용). % 오프셋으로 바꿔 주세요"));
        }
        OrderOffset::Pct(pct) => pct,
    };
    if !(0.0..=10.0).contains(&cap) {
        return Err(unresolved("offset_pct", "워치봇 지정가 오프셋은 시장가 대비 체결 허용 폭이라 0 이상 10 이하(%)만 지원합니다"));
    }
    if config.order_price_type.as_deref() == Some("limit") {
        let job_cap = config.limit_slippage_cap_pct.unwrap_or(0.5);
        if (job_cap - cap).abs() > 1e-9 {
            return Err(unresolved(
                "offset_pct",
                &format!("작업의 지정가 허용 폭({job_cap}%)과 전략 오프셋({cap}%)이 다릅니다. 한쪽을 맞춰 주세요"),
            ));
        }
    }
    Ok(Some(cap))
}

/// O1: 주문 제출에 쓸 (주문 방식, 지정가 허용 폭 %). 전략이 지정가를 정했으면 일반 진입·청산 신호(`BUY`·`SELL`)에만
/// 적용한다. 보호·강제 청산은 전략 주문 유형과 무관하게 작업의 기존 주문 방식 그대로 나간다.
pub(super) fn submission_order_request<'a>(
    strategy_limit_cap_pct: Option<f64>,
    is_protective_exit: bool,
    signal_label: &str,
    job_order_type: Option<&'a str>,
    job_limit_cap_pct: Option<f64>,
) -> (Option<&'a str>, f64) {
    match strategy_limit_cap_pct.filter(|_| !is_protective_exit && matches!(signal_label, "BUY" | "SELL")) {
        Some(cap) => (Some("limit"), cap),
        None => (job_order_type, job_limit_cap_pct.unwrap_or(0.5)),
    }
}

pub(super) fn resolve(
    doc: &crate::parser::KisStrategy,
    config: &WatchBotJobConfig,
) -> Result<(crate::parser::KisStrategy, EffectiveRiskPolicy), String> {
    let (doc, mut policy) = resolve_risk(doc, config)?;
    policy.strategy_limit_cap_pct = strategy_order_limit_cap(&doc, config)?;
    Ok((doc, policy))
}

/// 위험 정책만 푼다. 신규 진입을 만들지 않는 보호 전용 런타임이 쓰며 전략 주문 유형은 보지 않는다
/// (보유분 보호 청산은 항상 작업의 기존 주문 방식 그대로 나간다).
pub(super) fn resolve_risk(
    doc: &crate::parser::KisStrategy,
    config: &WatchBotJobConfig,
) -> Result<(crate::parser::KisStrategy, EffectiveRiskPolicy), String> {
    let job = JobRiskPolicy {
        risk: config.risk.clone(),
        auto_sell: Some(config.auto_sell),
        protective_stop_price: config.protective_stop_price,
        protective_take_profit_price: config.protective_take_profit_price,
        entry_allowed_after_hhmm: config.entry_allowed_after_hhmm.clone(),
        entry_allowed_before_hhmm: config.entry_allowed_before_hhmm.clone(),
        force_exit_at_hhmm: config.force_exit_at_hhmm.clone(),
        allow_overnight: config.allow_overnight,
    };
    let policy = EffectiveRiskPolicy::resolve(doc, &job);
    // WTS has a selected-session live wall clock even for daily signal bars.
    policy.validate(true)?;
    if config.allow_overnight == Some(false) && policy.force_exit.is_none() {
        return Err("RISK_POLICY_UNRESOLVED: force_exit_at_hhmm: 오버나잇 보유를 허용하지 않으면 강제 청산 시각을 입력해야 합니다".into());
    }
    let doc = job.apply(doc)?;
    sizing_request_state(config)?;
    if config.buy_sizing_basis.as_deref() == Some("risk_per_trade_pct") {
        let stop = config.risk_stop_loss_pct.or_else(|| {
            doc.risk
                .as_ref()?
                .stop_loss
                .as_ref()
                .filter(|s| s.enabled)
                .and_then(|s| s.percent)
        });
        let yaml_atr_stop = config.risk_stop_loss_pct.is_none()
            && doc
                .risk
                .as_ref()
                .and_then(|r| r.stop_loss.as_ref())
                .is_some_and(|s| {
                    s.enabled
                        && s.basis
                            .as_deref()
                            .is_some_and(|b| b.trim().eq_ignore_ascii_case("atr"))
                        && s.atr_period.is_some_and(|p| p >= 1)
                        && s.atr_multiplier
                            .is_some_and(|m| m.is_finite() && m > 0.0)
                });
        if !stop.is_some_and(|s| s.is_finite() && s > 0.0) && !yaml_atr_stop {
            return Err("한 번에 잃어도 되는 금액에 맞춰 사려면 손절까지 몇 % 떨어질지 입력해야 합니다".into());
        }
    }
    Ok((doc, policy))
}

/// ATR-based 1R risk-per-share sizing for `risk_pct` / `risk_per_trade_pct`.
/// Returns 0 (fail-closed) when ATR, equity, or the risk budget cannot produce a safe size.
pub(super) fn atr_stop_risk_quantity(
    candles: &[crate::candle::Candle],
    equity: u64,
    risk_pct: f64,
    rule: crate::graph_runtime::model::AtrRule,
    money: WatchBotMoney,
) -> u64 {
    super::portfolio_risk::atr_risk_quantity(
        candles,
        equity,
        risk_pct,
        rule.period,
        rule.multiplier,
        money,
    )
    .unwrap_or(0)
}

/// Convert YAML sizing only when the job did not commit a sizing choice. Existing
/// job values (including zero) retain the existing job sizing behavior and caps.
pub(super) fn order_config(
    config: &WatchBotJobConfig,
    runtime: &ResolvedJobRuntime,
    sizing: &PositionSizingSnapshot,
    money: WatchBotMoney,
    // `atr_risk` quantity computed from candles by the caller (`atr_risk_quantity`).
    atr_quantity: Option<u64>,
    // ATR-based risk quantity for `risk_pct`/`risk_per_trade_pct` when stop_loss.basis=atr.
    atr_stop_quantity: Option<u64>,
) -> WatchBotJobConfig {
    let mut out = config.clone();
    if out.buy_sizing_basis.as_deref() == Some("risk_per_trade_pct")
        && out.risk_stop_loss_pct.is_none()
    {
        if let Some(qty) = atr_stop_quantity.filter(|_| runtime.risk().stop_loss_atr.is_some()) {
            let unit = sizing.estimated_unit_amount.max(1);
            let qty = qty.min(sizing.available_cash / unit);
            out.buy_sizing_basis = Some(
                if qty == 0 {
                    "available_cash_pct"
                } else {
                    "fixed_quantity"
                }
                .into(),
            );
            out.buy_sizing_value = Some(qty as f64);
            out.quantity_per_trade = Some(qty);
            return out;
        }
        out.risk_stop_loss_pct = runtime.risk().stop_loss_pct;
    }
    // Only an omitted request inherits YAML; rejected partial requests are
    // left untouched even if this helper is called without activation first.
    if !matches!(sizing_request_state(config), Ok(SizingRequestState::Omitted)) {
        return out;
    }
    let Some(default) = runtime.position_sizing() else {
        return out;
    };
    let unit = sizing.estimated_unit_amount.max(1) as f64;
    let equity = sizing.total_basis_amount as f64;
    let cash = sizing.available_cash as f64;
    let qty = match default {
        PositionSizingRule::FixedQty(qty) => qty.floor(),
        PositionSizingRule::FixedCash(amount) => (amount * money.scale as f64 / unit).floor(),
        PositionSizingRule::EquityPct(pct) => (equity * pct / 100.0 / unit).floor(),
        PositionSizingRule::CashPct(pct) => (cash * pct / 100.0 / unit).floor(),
        PositionSizingRule::AtrRisk { .. } => atr_quantity.unwrap_or(0) as f64,
        PositionSizingRule::RiskPct(pct) => {
            if let Some(qty) =
                atr_stop_quantity.filter(|_| runtime.risk().stop_loss_atr.is_some())
            {
                qty as f64
            } else {
                super::sizing::risk_based_quantity(
                    pct,
                    config
                        .risk_stop_loss_pct
                        .or(runtime.risk().stop_loss_pct)
                        .unwrap_or_default(),
                    sizing.total_basis_amount,
                    sizing.estimated_unit_amount.max(1),
                ) as f64
            }
        }
    };
    let qty = if qty.is_finite() && qty >= 1.0 {
        qty as u64
    } else {
        0
    };
    // `atr_risk` is capped by cash only after volatility targeting (planned_cash_balance).
    let qty = if matches!(default, PositionSizingRule::AtrRisk { .. }) {
        qty
    } else {
        qty.min(sizing.available_cash / sizing.estimated_unit_amount.max(1))
    };
    // available_cash_pct=0 is an existing explicit no-buy path (fixed quantity
    // historically rounds up to one). No new fallback for an unaffordable size.
    out.buy_sizing_basis = Some(
        if qty == 0 {
            "available_cash_pct"
        } else {
            "fixed_quantity"
        }
        .into(),
    );
    out.buy_sizing_value = Some(qty as f64);
    out.quantity_per_trade = Some(qty);
    out
}

pub(super) fn cap_order(
    decision: super::OrderDecision,
    runtime: &ResolvedJobRuntime,
    sizing: &PositionSizingSnapshot,
) -> super::OrderDecision {
    let Some(cap) = runtime.risk().policy.max_position_size else {
        return decision;
    };
    match decision {
        super::OrderDecision::Ready {
            side: super::Side::Buy,
            quantity,
            signal_label,
            note,
        } => {
            let maximum = (sizing.total_basis_amount as f64 * cap).floor() as u64;
            let remaining = maximum.saturating_sub(sizing.holding_eval_amount);
            let quantity = quantity.min(remaining / sizing.estimated_unit_amount.max(1));
            if quantity == 0 {
                super::OrderDecision::Blocked {
                    signal_label,
                    message: "전략의 최대 보유 비중 상한으로 신규 진입을 막았습니다.".into(),
                }
            } else {
                super::OrderDecision::Ready {
                    side: super::Side::Buy,
                    quantity,
                    signal_label,
                    note,
                }
            }
        }
        other => other,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn config(extra: serde_json::Value) -> WatchBotJobConfig {
        let mut value = json!({"id":"s8", "name":"s8", "strategy_name":"s8"});
        value
            .as_object_mut()
            .unwrap()
            .extend(extra.as_object().unwrap().clone());
        serde_json::from_value(value).unwrap()
    }

    #[test]
    fn s8_policy_presence_roundtrip_and_inclusive_clock() {
        let doc = crate::parser::parse_yaml_str(r#"
metadata: {name: policy}
strategy: {id: policy}
watch_bot:
  time_window: {allow_entry_after_hhmm: '09:01', allow_entry_before_hhmm: '09:02', force_exit_at_hhmm: '09:03', allow_overnight: false}
"#).unwrap();
        let omitted = config(json!({}));
        let saved = serde_json::to_value(&omitted).unwrap();
        for key in [
            "quantity_per_trade",
            "buy_sizing_basis",
            "buy_sizing_value",
            "allow_overnight",
        ] {
            assert!(saved.get(key).is_none(), "{key}");
        }
        let restored = serde_json::from_value(saved).unwrap();
        let (_, p) = resolve(&doc, &restored).unwrap();
        assert!(!p.entry_open(540));
        assert!(p.entry_open(541) && p.entry_open(542));
        assert!(!p.entry_open(543));
        assert_eq!(p.priority_exit(1, 100.0, Some(543)), Some("FORCE_SELL"));
        assert_eq!(p.sources["allow_overnight"], "watch_bot");
        let explicit = config(
            json!({"allow_overnight":true, "entry_allowed_after_hhmm":"09:00", "risk":{"max_position_size":0}}),
        );
        let explicit = serde_json::from_value(serde_json::to_value(explicit).unwrap()).unwrap();
        let (_, p) = resolve(&doc, &explicit).unwrap();
        assert!(p.entry_open(540));
        // P1-19: force_exit_at_hhmm is independent of allow_overnight (true by default).
        assert_eq!(p.priority_exit(1, 100.0, Some(543)), Some("FORCE_SELL"));
        assert_eq!(p.max_position_size, Some(0.0));
        assert_eq!(p.sources["allow_overnight"], "request");
    }

    #[test]
    fn s8_sizing_request_precedence_and_zero_cap() {
        let doc = crate::parser::parse_yaml_str(
            r#"
metadata: {name: policy}
strategy:
  id: policy
  position_sizing: {basis: equity_pct, value: 1, fixed_cash: 800}
  entry: {conditions: [{indicator: close, operator: greater_than, value: 0}]}
risk: {max_position_size: 0}
"#,
        )
        .unwrap();
        let omitted = config(json!({}));
        let runtime = super::super::decision::runtime_from_strategy(&doc, &omitted).unwrap();
        let sizing = PositionSizingSnapshot {
            basis: "purchase".into(),
            holding_eval_amount: 0,
            holding_purchase_amount: 0,
            holding_basis_amount: 0,
            total_basis_amount: 1000,
            available_cash: 1000,
            holding_ratio_pct: None,
            estimated_unit_amount: 100,
        };
        assert_eq!(
            order_config(&omitted, &runtime, &sizing, WatchBotMoney::KRW, None, None).buy_sizing_value,
            Some(8.0)
        );
        let explicit = config(
            json!({"buy_sizing_basis":"available_cash_pct", "buy_sizing_value":0, "allow_overnight":false}),
        );
        assert_eq!(
            order_config(&explicit, &runtime, &sizing, WatchBotMoney::KRW, None, None).buy_sizing_value,
            Some(0.0)
        );
        let quantity = config(json!({"quantity_per_trade":2}));
        let quantity_runtime = super::super::decision::runtime_from_strategy(&doc, &quantity).unwrap();
        assert_eq!(
            order_config(&quantity, &quantity_runtime, &sizing, WatchBotMoney::KRW, None, None).quantity_per_trade,
            Some(2)
        );
        assert!(super::super::decision::runtime_from_strategy(&doc, &config(json!({"buy_sizing_value":10}))).err().unwrap().starts_with("RISK_POLICY_UNRESOLVED:"));
        let partial = config(json!({"buy_sizing_basis":"available_cash_pct"}));
        // SPL-S8-F1/B4: fixed_cash=800 is money, not 800% of available cash.
        // The old Some(10.0) assertion pinned the unit-mixing defect.
        assert_eq!(
            order_config(&partial, &runtime, &sizing, WatchBotMoney::KRW, None, None).buy_sizing_value,
            None
        );
        assert!(super::super::decision::runtime_from_strategy(&doc, &partial)
            .err().unwrap().starts_with("RISK_POLICY_UNRESOLVED:"));
        let same_basis = config(json!({"buy_sizing_basis":"fixed_amount"}));
        // SPL-S8-F2 c2 / plan v4.16 supersedes F1: even a matching YAML
        // basis cannot supply the missing half of a request sizing pair.
        assert!(super::super::decision::runtime_from_strategy(&doc, &same_basis)
            .err().unwrap().starts_with("RISK_POLICY_UNRESOLVED:"));
        assert_eq!(
            order_config(&same_basis, &runtime, &sizing, WatchBotMoney::KRW, None, None).buy_sizing_value,
            None
        );
        // Existing saved fixed-quantity forms keep their effective shares
        // through deserialize/serialize, activation and the sizing consumer.
        for saved in [
            json!({"quantity_per_trade":2, "buy_sizing_basis":"fixed_quantity"}),
            json!({"quantity_per_trade":2, "buy_sizing_basis":"fixed_quantity", "buy_sizing_value":0}),
            json!({"buy_sizing_basis":"fixed_quantity", "buy_sizing_value":7}),
        ] {
            let legacy = config(saved);
            let legacy = serde_json::from_value(serde_json::to_value(legacy).unwrap()).unwrap();
            let legacy_runtime = super::super::decision::runtime_from_strategy(&doc, &legacy).unwrap();
            let order = order_config(&legacy, &legacy_runtime, &sizing, WatchBotMoney::KRW, None, None);
            assert_eq!(
                super::super::sizing::resolve_buy_quantity(
                    &order, None, &sizing, 0, false, 0, WatchBotMoney::KRW,
                ).quantity,
                Some(if legacy.quantity_per_trade.is_some() { 2 } else { 7 })
            );
        }
        assert!(matches!(
            cap_order(
                super::super::OrderDecision::Ready {
                    side: super::super::Side::Buy,
                    quantity: 8,
                    signal_label: "BUY",
                    note: None
                },
                &runtime,
                &sizing
            ),
            super::super::OrderDecision::Blocked { .. }
        ));
        let builder = json!({"risk":{"entryWindow":{"enabled":true,"allowOvernight":false},"timeStop":{"enabled":true,"forceExitAtHhmm":"15:20"}}, "positionSizing":{"enabled":false,"basis":"fixed_qty","value":5}});
        let doc = crate::graph_runtime::model::builder_policy_document(&builder).unwrap();
        assert!(doc.strategy.position_sizing.is_none());
        assert!(!resolve(&doc, &omitted).unwrap().1.allow_overnight);
    }

    #[test]
    fn s8_builder_top_level_position_cap_reaches_order() {
        let builder = json!({"maxPositionSize":0.3});
        let doc = crate::graph_runtime::model::builder_policy_document(&builder).unwrap();
        let runtime = super::super::decision::runtime_from_strategy(&doc, &config(json!({}))).unwrap();
        assert_eq!(runtime.risk().policy.max_position_size, Some(0.3));
        let sizing = PositionSizingSnapshot {
            basis: "evaluation".into(), holding_eval_amount: 100,
            holding_purchase_amount: 100, holding_basis_amount: 100,
            total_basis_amount: 1000, available_cash: 900,
            holding_ratio_pct: None, estimated_unit_amount: 100,
        };
        assert!(matches!(cap_order(
            super::super::OrderDecision::Ready {
                side: super::super::Side::Buy, quantity: 8, signal_label: "BUY", note: None,
            }, &runtime, &sizing,
        ), super::super::OrderDecision::Ready { quantity: 2, .. }));
    }

    /// Job-save leg of the validate·import·job equivalence (see strategy_import_validate tests).
    #[test]
    fn allow_overnight_false_alone_is_rejected_for_both_yaml_spellings() {
        for (alone, with_exit) in [
            ("watch_bot:\n  time_window: {allow_overnight: false}\n", "watch_bot:\n  time_window: {allow_overnight: false, force_exit_at_hhmm: '15:20'}\n"),
            ("risk:\n  entry_window: {enabled: true, allow_overnight: false}\n", "risk:\n  entry_window: {enabled: true, allow_overnight: false}\n  time_stop: {enabled: true, force_exit_at_hhmm: '15:20'}\n"),
        ] {
            let head = "metadata: {name: policy}\nstrategy: {id: policy}\n";
            let doc = crate::parser::parse_yaml_str(&format!("{head}{alone}")).unwrap();
            let err = resolve(&doc, &config(json!({}))).err().unwrap();
            assert!(err.contains("RISK_POLICY_UNRESOLVED") && err.contains("force_exit_at_hhmm"), "{err}");
            let doc = crate::parser::parse_yaml_str(&format!("{head}{with_exit}")).unwrap();
            assert!(resolve(&doc, &config(json!({}))).is_ok());
        }
    }

    #[test]
    fn s8_explicit_no_overnight_requires_effective_clock() {
        let doc = crate::parser::parse_yaml_str(
            "metadata: {name: policy}\nstrategy: {id: policy}\nwatch_bot:\n  time_window: {allow_overnight: false}\n"
        ).unwrap();
        // #137 S2B-1: allow_overnight=false without a force-exit clock is fail-closed, YAML-only too.
        assert!(resolve(&doc, &config(json!({})))
            .err().unwrap().starts_with("RISK_POLICY_UNRESOLVED:"));
        assert!(resolve(&doc, &config(json!({"allow_overnight":false})))
            .err().unwrap().starts_with("RISK_POLICY_UNRESOLVED:"));
        let explicit = config(json!({"allow_overnight":false,"force_exit_at_hhmm":"15:15"}));
        assert_eq!(resolve(&doc, &explicit).unwrap().1.force_exit, Some(915));
        let mut yaml_clock = doc;
        yaml_clock.watch_bot.as_mut().unwrap().time_window.as_mut().unwrap().force_exit_at_hhmm = Some("15:15".into());
        assert_eq!(resolve(&yaml_clock, &config(json!({"allow_overnight":false}))).unwrap().1.force_exit, Some(915));
    }

    /// O1: `strategy.order` 의 5가지 설정. 허용 2종은 실행 정책으로 풀리고, 스톱·BAR·틱 오프셋은
    /// 활성화·해석 시점에 `RISK_POLICY_UNRESOLVED: strategy.order.<필드>` 로 거절한다(침묵 시장가 폴백 없음).
    #[test]
    fn o1_strategy_limit_applies_to_general_signals_only() {
        let job = (Some("market"), Some(0.7));
        let pick = |cap, protective, label| submission_order_request(cap, protective, label, job.0, job.1);
        assert_eq!(pick(Some(0.3), false, "BUY"), (Some("limit"), 0.3));
        assert_eq!(pick(Some(0.3), false, "SELL"), (Some("limit"), 0.3));
        // 보호·강제 청산과 그 밖의 표지는 작업 설정 그대로.
        assert_eq!(pick(Some(0.3), true, "SELL"), (Some("market"), 0.7));
        for label in ["PROTECTIVE_SELL", "FORCE_SELL", "PROTECT_TRAIL", "PROTECT_PROFIT", "LONG_HORIZON_SELL"] {
            assert_eq!(pick(Some(0.3), false, label), (Some("market"), 0.7), "{label}");
        }
        // 전략이 주문 유형을 정하지 않았으면 작업 설정(없으면 기본 허용 폭 0.5).
        assert_eq!(pick(None, false, "BUY"), (Some("market"), 0.7));
        assert_eq!(submission_order_request(None, false, "BUY", None, None), (None, 0.5));
    }

    #[test]
    fn o1_strategy_order_is_mapped_or_explicitly_refused_never_silently_market() {
        let doc_with = |order: &str| {
            let order = if order.is_empty() { String::new() } else { format!("  order: {order}\n") };
            crate::parser::parse_yaml_str(&format!("metadata: {{name: o1}}\nstrategy:\n  id: o1\n{order}")).unwrap()
        };
        let cap = |order: &str, job: serde_json::Value| resolve(&doc_with(order), &config(job)).map(|(_, p)| p.strategy_limit_cap_pct);
        // 허용 1: 생략·market = 작업 설정 그대로.
        assert_eq!(cap("", json!({})).unwrap(), None);
        assert_eq!(cap("{type: market}", json!({})).unwrap(), None);
        // 허용 2: limit + DAY + offset_pct(오프셋 생략 = 0).
        assert_eq!(cap("{type: limit, time_in_force: DAY, offset_pct: 0.3}", json!({})).unwrap(), Some(0.3));
        assert_eq!(cap("{type: limit, time_in_force: DAY}", json!({})).unwrap(), Some(0.0));
        // 거절 3종과 그 경로.
        for (order, field) in [
            ("{type: limit, offset_pct: 0.3}", "time_in_force"),
            ("{type: limit, time_in_force: BAR, offset_pct: 0.3}", "time_in_force"),
            ("{type: limit, time_in_force: DAY, offset_ticks: 2}", "offset_ticks"),
            ("{type: stop, offset_pct: 1}", "type"),
            ("{type: stop, offset_pct: 1, time_in_force: DAY}", "type"),
            ("{type: stop, offset_ticks: 1, time_in_force: DAY}", "type"),
            ("{type: limit, time_in_force: DAY, offset_pct: -0.5}", "offset_pct"),
            ("{type: limit, time_in_force: DAY, offset_pct: 10.5}", "offset_pct"),
        ] {
            let err = cap(order, json!({})).err().unwrap_or_else(|| panic!("{order} must be refused"));
            assert!(err.starts_with(&format!("RISK_POLICY_UNRESOLVED: strategy.order.{field}")), "{order} -> {err}");
            // 활성화 경로(런타임 해석)도 같은 거절이다.
            let runtime = super::super::decision::runtime_from_strategy(&doc_with(order), &config(json!({})));
            assert!(runtime.err().unwrap().starts_with(&format!("RISK_POLICY_UNRESOLVED: strategy.order.{field}")), "{order}");
        }
        // 작업이 지정가를 이미 확정했다면 허용 폭이 같아야 하고, 다르면 거절한다.
        let job = json!({"order_price_type":"limit","limit_slippage_cap_pct":0.3});
        assert_eq!(cap("{type: limit, time_in_force: DAY, offset_pct: 0.3}", job.clone()).unwrap(), Some(0.3));
        let err = cap("{type: limit, time_in_force: DAY, offset_pct: 0.4}", job).err().unwrap();
        assert!(err.starts_with("RISK_POLICY_UNRESOLVED: strategy.order.offset_pct"), "{err}");
        // 보호 전용 런타임은 전략 주문 유형을 보지 않는다(보유분 보호 청산 경로를 막지 않는다).
        assert!(resolve_risk(&doc_with("{type: stop, offset_pct: 1}"), &config(json!({}))).is_ok());
        // 편집기가 저장한 builder_state 의 strategyOrder 도 같은 정책 문서로 들어온다.
        let builder = json!({"strategyOrder":{"type":"stop","offset_pct":1}});
        let doc = crate::graph_runtime::model::builder_policy_document(&builder).unwrap();
        assert!(resolve(&doc, &config(json!({}))).err().unwrap().starts_with("RISK_POLICY_UNRESOLVED: strategy.order.type"));
        let builder = json!({"strategyOrder":{"type":"limit","offset_pct":0.2,"time_in_force":"DAY"}});
        let doc = crate::graph_runtime::model::builder_policy_document(&builder).unwrap();
        assert_eq!(resolve(&doc, &config(json!({}))).unwrap().1.strategy_limit_cap_pct, Some(0.2));
    }

    #[test]
    fn atr_stop_loss_allows_risk_per_trade_and_sizes_from_one_r() {
        let doc = crate::parser::parse_yaml_str(
            r#"
metadata: {name: atr-risk}
strategy:
  id: atr-risk
  position_sizing: {basis: risk_pct, value: 1}
  entry: {conditions: [{indicator: close, operator: greater_than, value: 0}]}
risk:
  stop_loss: {enabled: true, basis: atr, atr_period: 3, atr_multiplier: 2}
"#,
        )
        .unwrap();
        let job = config(json!({
            "buy_sizing_basis": "risk_per_trade_pct", "buy_sizing_value": 1.0
        }));
        let runtime = super::super::decision::runtime_from_strategy(&doc, &job).unwrap();
        assert_eq!(runtime.risk().stop_loss_atr.map(|r| r.period), Some(3));
        let rule = crate::graph_runtime::model::AtrRule { period: 3, multiplier: 2.0 };
        let candles: Vec<crate::candle::Candle> = (0..3)
            .map(|i| crate::candle::Candle::new(i, 100.0, 102.0, 98.0, 100.0, 1.0))
            .collect();
        // ATR=4, multiplier=2 -> 1R=8; equity 100,000 * 1% / 8 = 125.
        assert_eq!(atr_stop_risk_quantity(&candles, 100_000, 1.0, rule, WatchBotMoney::KRW), 125);
        // USD ledger scale is applied to 1R.
        assert_eq!(
            atr_stop_risk_quantity(&candles, 100_000_000, 1.0, rule, WatchBotMoney::USD),
            12
        );
        // Fail-closed: short history, ATR=0, non-finite ATR, zero equity.
        assert_eq!(atr_stop_risk_quantity(&candles[..2], 100_000, 1.0, rule, WatchBotMoney::KRW), 0);
        let flat: Vec<_> = (0..3)
            .map(|i| crate::candle::Candle::new(i, 100.0, 100.0, 100.0, 100.0, 1.0))
            .collect();
        assert_eq!(atr_stop_risk_quantity(&flat, 100_000, 1.0, rule, WatchBotMoney::KRW), 0);
        let nan: Vec<_> = (0..3)
            .map(|i| crate::candle::Candle::new(i, 100.0, f64::NAN, 98.0, 100.0, 1.0))
            .collect();
        assert_eq!(atr_stop_risk_quantity(&nan, 100_000, 1.0, rule, WatchBotMoney::KRW), 0);
        assert_eq!(atr_stop_risk_quantity(&candles, 0, 1.0, rule, WatchBotMoney::KRW), 0);

        let sizing = PositionSizingSnapshot {
            basis: "purchase".into(),
            holding_eval_amount: 0,
            holding_purchase_amount: 0,
            holding_basis_amount: 0,
            total_basis_amount: 100_000,
            available_cash: 1_000_000,
            holding_ratio_pct: None,
            estimated_unit_amount: 100,
        };
        // Job-level risk_per_trade_pct + YAML ATR stop uses the ATR 1R quantity.
        let order = order_config(&job, &runtime, &sizing, WatchBotMoney::KRW, None, Some(125));
        assert_eq!((order.buy_sizing_basis.as_deref(), order.buy_sizing_value), (Some("fixed_quantity"), Some(125.0)));
        // Available cash caps the order (1,000 / 100 = 10 shares).
        let mut cash_capped = sizing.clone();
        cash_capped.available_cash = 1_000;
        let order = order_config(&job, &runtime, &cash_capped, WatchBotMoney::KRW, None, Some(125));
        assert_eq!(order.buy_sizing_value, Some(10.0));
        // Fail-closed 0 quantity stays an explicit no-buy.
        let order = order_config(&job, &runtime, &sizing, WatchBotMoney::KRW, None, Some(0));
        assert_eq!((order.buy_sizing_basis.as_deref(), order.buy_sizing_value), (Some("available_cash_pct"), Some(0.0)));

        // YAML PositionSizingRule::RiskPct with omitted job sizing uses ATR 1R too.
        let omitted = config(json!({}));
        let runtime = super::super::decision::runtime_from_strategy(&doc, &omitted).unwrap();
        let order = order_config(&omitted, &runtime, &sizing, WatchBotMoney::KRW, None, Some(125));
        assert_eq!((order.buy_sizing_basis.as_deref(), order.buy_sizing_value), (Some("fixed_quantity"), Some(125.0)));
        let order = order_config(&omitted, &runtime, &sizing, WatchBotMoney::KRW, None, Some(0));
        assert_eq!((order.buy_sizing_basis.as_deref(), order.buy_sizing_value), (Some("available_cash_pct"), Some(0.0)));
    }
}
