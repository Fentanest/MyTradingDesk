use super::{GatewayOrderbook, WatchBotExecutionPlan, WatchBotExecutionPolicy};

use super::execution_quality::{execution_limit_price, PriceRules};
use super::market::{WatchBotMarket, WatchBotMoney};

pub(super) const MAX_CANCEL_REPLACE: u32 = 3;
/// 남은 수량 재주문을 고르고 횟수를 안 정했을 때의 기본 횟수.
const DEFAULT_CANCEL_REPLACE: u32 = 1;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) enum OrderAdapter {
    GatewayDomestic,
    GatewayOverseas,
    Unsupported,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) enum MarketOrderExecution {
    Native,
    MarketableLimit,
    Unsupported,
}

/// Verified watch-bot integration capability, not the broker's full catalogue.
/// Evidence: gateway.rs submit/cancel adapters; kis_rest.rs submit/cancel;
/// api-gateway-go/handlers/overseas_broker.go prepareOverseasCall.
/// The overseas watch-bot sender currently encodes ORD_DVSN=00 only. Its
/// market requests retain the existing marketable-limit implementation. Its
/// domestic cancel adapter cannot cancel overseas orders. Do not enable those
/// axes merely because a broker catalogue contains a related TR.
/// Slicing only schedules new child orders: prepare/commit_slice never cancel.
/// evaluation's owned pending quantity and unresolved-intent gates hold the next
/// child until the preceding order is reconciled; timeout cancellation is a
/// separate capability and remains unsupported for overseas orders.
#[derive(Debug, Clone, Copy)]
pub(super) struct ExecutionCapabilities {
    pub submit: OrderAdapter,
    pub cancel: OrderAdapter,
    pub market_order: MarketOrderExecution,
    pub limit_order: bool,
    pub slicing: bool,
    pub venue_candidates: &'static [&'static str],
    pub prices: PriceRules,
}

pub(super) fn execution_capabilities(
    provider: &str,
    money: WatchBotMoney,
) -> ExecutionCapabilities {
    use OrderAdapter::*;
    // Market/provider differences are inputs to the common plan/lifetime flow.
    let (submit, cancel, market_order, limit_order, slicing, venues, prices) =
        match (money.market, provider) {
            (WatchBotMarket::Domestic, "kis") => (
                GatewayDomestic,
                GatewayDomestic,
                MarketOrderExecution::Native,
                true,
                true,
                &["KRX", "NXT"][..],
                PriceRules::KRW,
            ),
            (WatchBotMarket::Domestic, "ls" | "kiwoom") => (
                GatewayDomestic,
                GatewayDomestic,
                MarketOrderExecution::Native,
                true,
                true,
                &["KRX", "NXT"][..],
                PriceRules::KRW,
            ),
            // The existing form forbids explicit venue selection for Toss;
            // keep that integration restriction in the shared input table.
            (WatchBotMarket::Domestic, "toss") => (
                GatewayDomestic,
                GatewayDomestic,
                MarketOrderExecution::Native,
                true,
                true,
                &[][..],
                PriceRules::KRW,
            ),
            // 증권사 손절(broker stop)은 이 제출/취소 표가 아니라 공용 계약
            // (contracts/broker-stop-contract.json)으로 판정한다: 현재 kiwoom/us
            // (trde_tp "34", 정규장 한정)·toss/us(조건주문 STOP, 미국 개장 전 세션)
            // 지원, kis/us·ls/us 미지원.
            // 취소 어댑터: kis·kiwoom·toss 는 게이트웨이 해외 취소 명세(TTTS6038U/
            // TTTT1004U·ust20003·toss cancel)를 확인했다. ls(COSAT00301)는 성공코드
            // 미확정·AMEX 미기재라 Unsupported(fail-closed)를 유지한다.
            (WatchBotMarket::UnitedStates, "kis" | "ls" | "kiwoom" | "toss") => (
                GatewayOverseas,
                if provider == "ls" { Unsupported } else { GatewayOverseas },
                MarketOrderExecution::MarketableLimit,
                true,
                true,
                &[][..],
                PriceRules::USD,
            ),
            _ => (
                Unsupported,
                Unsupported,
                MarketOrderExecution::Unsupported,
                false,
                false,
                &[][..],
                PriceRules::KRW,
            ),
        };
    ExecutionCapabilities {
        submit,
        cancel,
        market_order,
        limit_order,
        slicing,
        venue_candidates: venues,
        prices,
    }
}

impl ExecutionCapabilities {
    pub fn validate_policy(self, policy: &WatchBotExecutionPolicy) -> Result<(), String> {
        if policy.slicing_mode.is_some() && !self.slicing {
            return Err("선택한 증권사는 분할 주문을 지원하지 않습니다".into());
        }
        if policy.limit_timeout_seconds.is_some() && self.cancel == OrderAdapter::Unsupported {
            return Err("선택한 증권사는 시간 초과 주문 취소를 지원하지 않습니다".into());
        }
        if policy.max_cancel_replace.is_some_and(|n| n > MAX_CANCEL_REPLACE) {
            return Err("최대 취소·재주문 횟수는 3회 이하여야 합니다".into());
        }
        if policy.venue_routing.as_deref() == Some("best_explicit")
            && self.venue_candidates.len() < 2
        {
            return Err("선택한 증권사는 거래소 비교 주문을 지원하지 않습니다".into());
        }
        Ok(())
    }

    pub fn validate_order_type(self, requested: Option<&str>) -> Result<(), String> {
        let supported = if requested == Some("limit") {
            self.limit_order
        } else {
            self.market_order != MarketOrderExecution::Unsupported
        };
        if !supported {
            return Err(
                "선택한 주문 방식을 지원하지 않습니다. 주문 방식을 다시 선택해 주세요".into(),
            );
        }
        Ok(())
    }
}

/// Read-only form inputs derived from the same verified integration table that
/// admits jobs and guards evaluation. Unknown markets never inherit KR defaults.
pub(crate) fn execution_capability_input(provider: &str, market: &str) -> Result<serde_json::Value, String> {
    let money = match market {
        "kr" => WatchBotMoney::KRW,
        "us" => WatchBotMoney::USD,
        _ => return Err("감시 종목의 시장을 확인해 주세요".into()),
    };
    let capabilities = execution_capabilities(provider, money);
    let broker_stop = core_engine_rust::broker_stop_contract::is_supported(provider, market);
    Ok(serde_json::json!({
        // evaluation.rs broker_stop_eligible and cancel_broker_stop_any support
        // only these integrations. Scheduled orders have no watch-bot adapter.
        "broker_stop": broker_stop,
        "bracket_oco": broker_stop,
        "scheduled_order": false,
        "slicing": capabilities.slicing,
        "cancel": capabilities.cancel != OrderAdapter::Unsupported,
        "venue_candidates": capabilities.venue_candidates,
    }))
}

/// One submission plan supplies both the durable intent and wire adapter.
/// Market requests use the provider's verified execution format. A marketable
/// limit still requires a valid price; it never falls back to a native market.
#[derive(Debug, Clone, Copy)]
pub(super) struct OrderSubmission {
    limit: bool,
    pub price: f64,
}

impl OrderSubmission {
    pub fn build(
        capabilities: ExecutionCapabilities,
        requested: Option<&str>,
        market_price: f64,
        buy: bool,
        cap: f64,
    ) -> Result<Self, String> {
        capabilities.validate_order_type(requested)?;
        let limit = requested == Some("limit")
            || capabilities.market_order == MarketOrderExecution::MarketableLimit;
        let price = if limit {
            execution_limit_price(market_price, buy, cap, capabilities.prices)
        } else {
            0.0
        };
        if limit && (!price.is_finite() || price <= 0.0) {
            return Err("지정가를 확인할 수 없어 주문하지 않았습니다".into());
        }
        Ok(Self { limit, price })
    }

    pub fn is_limit(self) -> bool {
        self.limit
    }
    pub fn order_type(self) -> &'static str {
        if self.limit {
            "limit"
        } else {
            "market"
        }
    }
}

pub(super) enum SliceGate {
    Wait,
    Ready(u64),
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(super) struct TimeoutCancellation {
    pub fill_id: String,
    pub signal_key: String,
    pub root_client_intent_id: String,
    pub order_id: String,
    pub broker_org_no: String,
    /// 원주문 거래소·주문구분. 취소 요청은 이 값을 그대로 사용하거나, 미확인 시
    /// 빈 주문구분(`""`)으로 보내 코어가 원주문 원문에서 확인하게 한다.
    pub venue: Option<String>,
    pub broker_ord_dvsn: Option<String>,
    pub stock_code: String,
    pub side: String,
    /// 원주문 미장 세션(미장만). 없으면 해외 취소는 fail-closed.
    pub order_session: Option<String>,
    pub remaining_quantity: u64,
    pub next_replace_count: u32,
    pub replace_remaining: bool,
}

pub(super) fn timed_out_limit_orders(
    fills: &[super::WatchBotFill],
    policy: &WatchBotExecutionPolicy,
    now_ts: i64,
) -> Vec<TimeoutCancellation> {
    let Some(timeout) = policy.limit_timeout_seconds else {
        return Vec::new();
    };
    let max_replace = policy
        .max_cancel_replace
        .unwrap_or(DEFAULT_CANCEL_REPLACE)
        .min(MAX_CANCEL_REPLACE);
    fills
        .iter()
        .filter_map(|fill| {
            if fill.dry_run
                || fill.is_broker_stop_ledger
                || fill.order_type.as_deref() != Some("limit")
                || !matches!(
                    fill.reconciliation_status.as_deref(),
                    Some("submitted" | "partial")
                )
            {
                return None;
            }
            let submitted_at = chrono::DateTime::parse_from_rfc3339(&fill.timestamp).ok()?;
            if now_ts.saturating_sub(submitted_at.timestamp()) < timeout as i64 {
                return None;
            }
            let remaining = fill.remaining_quantity.unwrap_or_default();
            let order_id = fill.order_id.as_deref()?.trim();
            let signal_key = fill.signal_key.as_deref()?.trim();
            if remaining == 0 || order_id.is_empty() || signal_key.is_empty() {
                return None;
            }
            let replace_remaining = policy.partial_fill_policy.as_deref()
                == Some("replace_remaining")
                && fill.cancel_replace_count < max_replace;
            Some(TimeoutCancellation {
                fill_id: fill.id.clone(),
                signal_key: signal_key.to_string(),
                root_client_intent_id: fill
                    .root_client_intent_id
                    .clone()
                    .unwrap_or_else(|| fill.client_intent_id.clone().unwrap_or_default()),
                order_id: order_id.to_string(),
                broker_org_no: fill.broker_org_no.clone().unwrap_or_default(),
                venue: fill.venue.clone().filter(|venue| !venue.trim().is_empty()),
                broker_ord_dvsn: fill
                    .broker_ord_dvsn
                    .clone()
                    .filter(|dvsn| !dvsn.trim().is_empty()),
                stock_code: fill.stock_code.clone(),
                side: fill.side.clone(),
                order_session: fill
                    .order_session
                    .clone()
                    .filter(|session| !session.trim().is_empty()),
                remaining_quantity: remaining,
                next_replace_count: fill.cancel_replace_count.saturating_add(1),
                replace_remaining,
            })
        })
        .collect()
}

/// 취소 호출 결과를 원주문 기록에 반영한다. 취소 접수(HTTP 200)는 최종 미체결 잔량이
/// 아니므로 재주문 계획을 열지 않고 `cancel_pending` 으로 두어 브로커 대사를 기다린다.
/// 확정 거절은 원주문 상태를 보존하고, 불명(타임아웃·5xx)은 `cancel_unknown` 으로
/// 미해결 주문 게이트를 유지한다.
pub(super) fn complete_timeout_cancellation(
    fills: &mut [super::WatchBotFill],
    cancellation: &TimeoutCancellation,
    confirmed: Result<(), String>,
) -> Result<CancelDisposition, String> {
    let fill = fills
        .iter_mut()
        .find(|fill| fill.id == cancellation.fill_id)
        .ok_or_else(|| "시간 초과로 취소할 주문 기록을 찾을 수 없습니다".to_string())?;
    let disposition = match confirmed {
        Ok(()) => CancelDisposition::Accepted,
        Err(error) => match super::order_outcome::error_outcome(&error) {
            super::order_outcome::Outcome::Rejected(_) | super::order_outcome::Outcome::NotSent => {
                CancelDisposition::Rejected
            }
            _ => CancelDisposition::Unknown,
        },
    };
    match disposition {
        CancelDisposition::Accepted => {
            fill.reconciliation_status = Some("cancel_pending".to_string());
            fill.pending_replace_after_cancel = cancellation.replace_remaining;
        }
        CancelDisposition::Unknown => {
            fill.reconciliation_status = Some("cancel_unknown".to_string());
            fill.pending_replace_after_cancel = cancellation.replace_remaining;
        }
        CancelDisposition::Rejected => {}
    }
    Ok(disposition)
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) enum CancelDisposition {
    Accepted,
    Rejected,
    Unknown,
}

/// 브로커 대사가 취소 종결(잔량 0)을 확정한 행만 남은 수량 재주문 계획을 연다.
/// 취소 중 전량 체결됐거나 실제 미체결이 0이면 계획을 만들지 않는다.
pub(super) fn finalize_cancelled_replace_plans(
    fills: &mut [super::WatchBotFill],
    plans: &mut Vec<WatchBotExecutionPlan>,
) {
    for fill in fills.iter_mut().filter(|fill| fill.pending_replace_after_cancel) {
        let status = fill.reconciliation_status.as_deref().unwrap_or_default();
        match status {
            "cancelled" | "partial_cancelled" if fill.remaining_quantity == Some(0) => {}
            "filled" | "expired" | "rejected" => {
                fill.pending_replace_after_cancel = false;
                continue;
            }
            // cancel_pending/cancel_unknown/미종결: 계속 대사를 기다린다.
            _ => continue,
        }
        fill.pending_replace_after_cancel = false;
        let Some(submitted) = fill.submitted_quantity else { continue };
        let unfilled = submitted.saturating_sub(fill.quantity);
        let (Some(signal_key), true) = (fill.signal_key.clone(), unfilled > 0) else { continue };
        let next_count = fill.cancel_replace_count.saturating_add(1);
        if let Some(plan) = plans.iter_mut().find(|plan| plan.signal_key == signal_key) {
            plan.remaining_quantity = unfilled;
            plan.status = "active".to_string();
            plan.replace_count = next_count;
            plan.last_submitted_at = None;
        } else {
            plans.push(WatchBotExecutionPlan {
                signal_key,
                stock_code: fill.stock_code.clone(),
                side: fill.side.clone(),
                total_quantity: unfilled,
                remaining_quantity: unfilled,
                next_slice: 0,
                total_slices: 1,
                status: "active".to_string(),
                replace_count: next_count,
                root_client_intent_id: fill
                    .root_client_intent_id
                    .clone()
                    .or_else(|| fill.client_intent_id.clone()),
                last_submitted_at: None,
                selected_venue: fill.venue.clone(),
                venue_evidence: Some("시간 초과 취소 확정 뒤 남은 수량 재주문".to_string()),
            });
        }
    }
}

pub(super) fn has_remaining_plan(plans: &[WatchBotExecutionPlan], signal_key: &str) -> bool {
    plans.iter().any(|plan| {
        plan.signal_key == signal_key && plan.status == "active" && plan.remaining_quantity > 0
    })
}

pub(super) fn prepare_slice(
    plans: &mut Vec<WatchBotExecutionPlan>,
    policy: &WatchBotExecutionPolicy,
    signal_key: &str,
    stock_code: &str,
    side: &str,
    proposed_quantity: u64,
    visible_depth: u64,
    now_ts: i64,
) -> Result<SliceGate, String> {
    let mode = policy.slicing_mode.as_deref();
    let plan_index = plans.iter().position(|plan| plan.signal_key == signal_key);
    if mode.is_none() && plan_index.is_none() {
        return Ok(SliceGate::Ready(proposed_quantity));
    }
    let index = if let Some(index) = plan_index {
        index
    } else {
        plans.push(WatchBotExecutionPlan {
            signal_key: signal_key.to_string(),
            stock_code: stock_code.to_string(),
            side: side.to_string(),
            total_quantity: proposed_quantity,
            remaining_quantity: proposed_quantity,
            next_slice: 0,
            total_slices: policy.slice_count.unwrap_or(2),
            status: "active".to_string(),
            replace_count: 0,
            root_client_intent_id: None,
            last_submitted_at: None,
            selected_venue: None,
            venue_evidence: None,
        });
        plans.len() - 1
    };
    let plan = &mut plans[index];
    if plan.status != "active" || plan.remaining_quantity == 0 {
        return Ok(SliceGate::Wait);
    }
    if let Some(last) = plan
        .last_submitted_at
        .as_deref()
        .and_then(|value| chrono::DateTime::parse_from_rfc3339(value).ok())
    {
        let interval = policy.slice_interval_seconds.unwrap_or(60) as i64;
        if now_ts.saturating_sub(last.timestamp()) < interval {
            return Ok(SliceGate::Wait);
        }
    }
    let slices_left = plan.total_slices.saturating_sub(plan.next_slice).max(1) as u64;
    let balanced = plan.remaining_quantity.div_ceil(slices_left);
    let participation_cap = if mode == Some("participation") {
        ((visible_depth as f64) * policy.max_book_participation_pct.unwrap_or(10.0) / 100.0).floor()
            as u64
    } else {
        balanced
    };
    let quantity = balanced
        .min(participation_cap)
        .min(plan.remaining_quantity)
        .min(proposed_quantity);
    if quantity == 0 {
        return Err("호가 잔량 참여율 상한 아래 실행 가능한 최소 수량이 없습니다.".to_string());
    }
    Ok(SliceGate::Ready(quantity))
}

pub(super) fn commit_slice(
    plans: &mut [WatchBotExecutionPlan],
    signal_key: &str,
    quantity: u64,
    now: &str,
) {
    let Some(plan) = plans.iter_mut().find(|plan| plan.signal_key == signal_key) else {
        return;
    };
    plan.remaining_quantity = plan.remaining_quantity.saturating_sub(quantity);
    plan.next_slice = plan.next_slice.saturating_add(1);
    plan.last_submitted_at = Some(now.to_string());
    if plan.remaining_quantity == 0 {
        plan.status = "completed".to_string();
    }
}

fn best_price(book: &GatewayOrderbook, buy: bool) -> Option<f64> {
    let rows = if buy {
        &book.ask_prices
    } else {
        &book.bid_prices
    };
    rows.iter()
        .copied()
        .find(|price| price.is_finite() && *price > 0.0)
}

pub(super) fn choose_venue(
    candidates: &[(&str, &GatewayOrderbook, f64)],
    buy: bool,
) -> Result<(String, String), String> {
    if candidates.len() < 2 {
        return Err("거래소별 호가를 확인하지 못했습니다".into());
    }
    let mut best: Option<(&str, f64)> = None;
    let mut evidence = Vec::new();
    for &(venue, book, fee_bps) in candidates {
        let price =
            best_price(book, buy).ok_or_else(|| format!("{venue} 호가를 확인하지 못했습니다"))?;
        let adjusted = price
            * (1.0
                + if buy {
                    fee_bps.max(0.0)
                } else {
                    -fee_bps.max(0.0)
                } / 10_000.0);
        if best.is_none_or(|(_, value)| {
            if buy {
                adjusted < value
            } else {
                adjusted > value
            }
        }) {
            best = Some((venue, adjusted));
        }
        evidence.push(format!("{venue} 가격 {price:.4} 수수료 {fee_bps:.3}bp"));
    }
    Ok((
        best.unwrap().0.to_string(),
        format!(
            "{} · {}",
            evidence.join(" · "),
            if buy { "매수" } else { "매도" }
        ),
    ))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn capability_inputs_preserve_unverified_axes_and_explicit_order_choice() {
        let kr = execution_capabilities("kis", WatchBotMoney::KRW);
        let us = execution_capabilities("ls", WatchBotMoney::USD);
        let advanced = [
            WatchBotExecutionPolicy {
                slicing_mode: Some("twap".into()),
                ..Default::default()
            },
            WatchBotExecutionPolicy {
                limit_timeout_seconds: Some(30),
                ..Default::default()
            },
            WatchBotExecutionPolicy {
                venue_routing: Some("best_explicit".into()),
                ..Default::default()
            },
        ];
        for (index, policy) in advanced.into_iter().enumerate() {
            assert!(kr.validate_policy(&policy).is_ok());
            assert_eq!(us.validate_policy(&policy).is_ok(), index == 0);
        }
        assert_eq!(us.cancel, OrderAdapter::Unsupported);
        assert!(us.venue_candidates.is_empty());
        let market = OrderSubmission::build(kr, None, 100.0, true, 0.5).unwrap();
        assert_eq!(market.order_type(), "market");
        assert_eq!(market.price, 0.0);
        let marketable = OrderSubmission::build(us, None, 12.3456, true, 0.5).unwrap();
        assert_eq!(marketable.order_type(), "limit");
        assert!((marketable.price - 12.4074).abs() < 1e-9);
        let limit = OrderSubmission::build(us, Some("limit"), 12.3456, true, 0.5).unwrap();
        assert_eq!(limit.order_type(), "limit");
        assert!((limit.price - 12.4074).abs() < 1e-9);
        assert!(OrderSubmission::build(us, Some("limit"), f64::NAN, true, 0.5).is_err());
        assert!(OrderSubmission::build(us, None, 0.0, false, 0.5).is_err());
        assert!(execution_capabilities("unknown", WatchBotMoney::USD)
            .validate_order_type(Some("limit"))
            .is_err());
    }

    #[test]
    fn same_slice_and_timeout_state_machine_accepts_both_symbol_formats() {
        let policy = WatchBotExecutionPolicy {
            slicing_mode: Some("twap".into()),
            slice_count: Some(2),
            limit_timeout_seconds: Some(30),
            ..Default::default()
        };
        for (money, symbol) in [(WatchBotMoney::KRW, "005930"), (WatchBotMoney::USD, "AAPL")] {
            // Cancellation is mock-only; production overseas slicing works
            // without enabling its unsupported timeout/cancel axis.
            let mock = ExecutionCapabilities {
                slicing: true,
                cancel: OrderAdapter::GatewayDomestic,
                ..execution_capabilities("ls", money)
            };
            mock.validate_policy(&policy).unwrap();
            let mut plans = Vec::new();
            assert!(matches!(
                prepare_slice(&mut plans, &policy, "s", symbol, "BUY", 10, 20, 0).unwrap(),
                SliceGate::Ready(5)
            ));
            commit_slice(&mut plans, "s", 5, "1970-01-01T00:00:00+00:00");
            assert!(matches!(
                prepare_slice(&mut plans, &policy, "s", symbol, "BUY", 10, 20, 10).unwrap(),
                SliceGate::Wait
            ));
            let fill = super::super::WatchBotFill {
                id: "f".into(),
                stock_code: symbol.into(),
                signal_key: Some("s".into()),
                timestamp: "1970-01-01T00:00:00+00:00".into(),
                order_id: Some("o".into()),
                order_type: Some("limit".into()),
                venue: Some("NXT".into()),
                broker_ord_dvsn: Some("00".into()),
                remaining_quantity: Some(5),
                reconciliation_status: Some("submitted".into()),
                ..Default::default()
            };
            assert!(timed_out_limit_orders(&[fill.clone()], &policy, 29).is_empty());
            let cancellation = timed_out_limit_orders(&[fill.clone()], &policy, 30).remove(0);
            assert_eq!(cancellation.venue.as_deref(), Some("NXT"));
            assert_eq!(cancellation.broker_ord_dvsn.as_deref(), Some("00"));
            let mut fills = vec![fill];
            // 불명(타임아웃·5xx): 미해결 게이트 유지, 잔량 보존.
            complete_timeout_cancellation(&mut fills, &cancellation, Err("mock cancel unknown".into())).unwrap();
            assert_eq!(fills[0].reconciliation_status.as_deref(), Some("cancel_unknown"));
            assert_eq!(fills[0].remaining_quantity, Some(5));
        }
    }

    #[test]
    fn slices_are_deterministic_persistent_and_participation_bounded() {
        let policy = WatchBotExecutionPolicy {
            slicing_mode: Some("participation".into()),
            slice_count: Some(3),
            slice_interval_seconds: Some(60),
            max_book_participation_pct: Some(10.0),
            ..WatchBotExecutionPolicy::default()
        };
        let mut plans = Vec::new();
        let first =
            prepare_slice(&mut plans, &policy, "sig", "005930", "BUY", 30, 100, 100).unwrap();
        assert!(matches!(first, SliceGate::Ready(10)));
        commit_slice(&mut plans, "sig", 10, "1970-01-01T00:01:40+00:00");
        assert!(matches!(
            prepare_slice(&mut plans, &policy, "sig", "005930", "BUY", 30, 100, 120).unwrap(),
            SliceGate::Wait
        ));
        assert!(matches!(
            prepare_slice(&mut plans, &policy, "sig", "005930", "BUY", 30, 100, 160).unwrap(),
            SliceGate::Ready(10)
        ));
    }

    #[test]
    fn venue_choice_requires_both_axes_and_records_fee_adjusted_evidence() {
        let krx = GatewayOrderbook {
            ask_prices: vec![100.0],
            bid_prices: vec![99.0],
            ..GatewayOrderbook::default()
        };
        let nxt = GatewayOrderbook {
            ask_prices: vec![99.5],
            bid_prices: vec![99.2],
            ..GatewayOrderbook::default()
        };
        let (venue, evidence) =
            choose_venue(&[("KRX", &krx, 0.0), ("NXT", &nxt, 0.0)], true).unwrap();
        assert_eq!(venue, "NXT");
        assert!(evidence.contains("KRX 가격 100.0000"));
        assert!(choose_venue(
            &[
                ("KRX", &krx, 0.0),
                ("NXT", &GatewayOrderbook::default(), 0.0)
            ],
            true
        )
        .is_err());
    }

    #[test]
    fn timeout_replacement_is_bounded_and_preserves_root_identity() {
        let policy = WatchBotExecutionPolicy {
            limit_timeout_seconds: Some(30),
            max_cancel_replace: Some(1),
            partial_fill_policy: Some("replace_remaining".into()),
            ..WatchBotExecutionPolicy::default()
        };
        let fill = super::super::WatchBotFill {
            id: "f".into(),
            timestamp: "1970-01-01T00:00:00+00:00".into(),
            stock_code: "005930".into(),
            side: "BUY".into(),
            order_id: Some("o".into()),
            client_intent_id: Some("i2".into()),
            root_client_intent_id: Some("i1".into()),
            signal_key: Some("s".into()),
            order_type: Some("limit".into()),
            submitted_quantity: Some(5),
            remaining_quantity: Some(3),
            reconciliation_status: Some("partial".into()),
            quantity: 2,
            ..super::super::WatchBotFill::default()
        };
        let rows = timed_out_limit_orders(&[fill.clone()], &policy, 31);
        assert_eq!(rows.len(), 1);
        assert_eq!(rows[0].root_client_intent_id, "i1");
        let mut fills = vec![fill];
        let mut plans = Vec::new();
        // 취소 접수 직후에는 재주문 계획을 열지 않는다(cancel_pending).
        complete_timeout_cancellation(&mut fills, &rows[0], Ok(())).unwrap();
        assert_eq!(fills[0].reconciliation_status.as_deref(), Some("cancel_pending"));
        assert_eq!(fills[0].remaining_quantity, Some(3));
        assert!(fills[0].pending_replace_after_cancel);
        finalize_cancelled_replace_plans(&mut fills, &mut plans);
        assert!(plans.is_empty());
        // 브로커 대사가 partial_cancelled/remaining 0 을 확정하면 실제 미체결(5-2=3)만 재주문.
        fills[0].reconciliation_status = Some("partial_cancelled".into());
        fills[0].remaining_quantity = Some(0);
        finalize_cancelled_replace_plans(&mut fills, &mut plans);
        assert_eq!(plans[0].remaining_quantity, 3);
        assert_eq!(plans[0].replace_count, 1);
        assert!(!fills[0].pending_replace_after_cancel);
    }

    fn us_fill(status: &str) -> super::super::WatchBotFill {
        super::super::WatchBotFill {
            id: "f".into(),
            timestamp: "1970-01-01T00:00:00+00:00".into(),
            stock_code: "AAPL".into(),
            side: "BUY".into(),
            order_id: Some("o".into()),
            signal_key: Some("s".into()),
            order_type: Some("limit".into()),
            submitted_quantity: Some(10),
            remaining_quantity: Some(10),
            reconciliation_status: Some(status.into()),
            order_session: Some("regular".into()),
            venue: Some("NASD".into()),
            ..Default::default()
        }
    }

    fn us_replace_policy(max: Option<u32>) -> WatchBotExecutionPolicy {
        WatchBotExecutionPolicy {
            limit_timeout_seconds: Some(30),
            max_cancel_replace: max,
            partial_fill_policy: Some("replace_remaining".into()),
            ..WatchBotExecutionPolicy::default()
        }
    }

    #[test]
    fn us_cancel_capability_matrix_keeps_ls_fail_closed() {
        let usd = WatchBotMoney::USD;
        for provider in ["kis", "kiwoom", "toss"] {
            assert_eq!(execution_capabilities(provider, usd).cancel, OrderAdapter::GatewayOverseas);
            assert_eq!(execution_capability_input(provider, "us").unwrap()["cancel"], true);
        }
        let ls = execution_capabilities("ls", usd);
        assert_eq!(ls.cancel, OrderAdapter::Unsupported);
        assert_eq!(execution_capability_input("ls", "us").unwrap()["cancel"], false);
        assert!(ls.validate_policy(&us_replace_policy(Some(1))).is_err());
        assert!(execution_capabilities("kis", usd).validate_policy(&us_replace_policy(Some(3))).is_ok());
        assert!(execution_capabilities("kis", usd).validate_policy(&us_replace_policy(Some(4))).is_err());
    }

    #[test]
    fn replace_count_defaults_to_one_and_zero_disables_replace() {
        let fill = us_fill("submitted");
        let default = timed_out_limit_orders(&[fill.clone()], &us_replace_policy(None), 31);
        assert!(default[0].replace_remaining);
        assert_eq!(default[0].order_session.as_deref(), Some("regular"));
        assert_eq!(default[0].side, "BUY");
        let zero = timed_out_limit_orders(&[fill], &us_replace_policy(Some(0)), 31);
        assert!(!zero[0].replace_remaining);
    }

    fn pending_us(replace: bool) -> Vec<super::super::WatchBotFill> {
        let policy = us_replace_policy(replace.then_some(1).or(Some(0)));
        let c = timed_out_limit_orders(&[us_fill("submitted")], &policy, 31).remove(0);
        let mut fills = vec![us_fill("submitted")];
        complete_timeout_cancellation(&mut fills, &c, Ok(())).unwrap();
        fills
    }

    #[test]
    fn cancel_fault_injection_ack_then_partial_cancelled_replaces_only_unfilled() {
        let mut fills = pending_us(true);
        let mut plans = Vec::new();
        finalize_cancelled_replace_plans(&mut fills, &mut plans);
        assert!(plans.is_empty(), "ACK alone never opens a replace plan");
        fills[0].quantity = 4;
        fills[0].reconciliation_status = Some("partial_cancelled".into());
        fills[0].remaining_quantity = Some(0);
        finalize_cancelled_replace_plans(&mut fills, &mut plans);
        assert_eq!(plans.len(), 1);
        assert_eq!(plans[0].remaining_quantity, 6);
    }

    #[test]
    fn cancel_fault_injection_fill_race_opens_no_plan() {
        let mut fills = pending_us(true);
        let mut plans = Vec::new();
        fills[0].quantity = 10;
        fills[0].reconciliation_status = Some("filled".into());
        fills[0].remaining_quantity = Some(0);
        finalize_cancelled_replace_plans(&mut fills, &mut plans);
        assert!(plans.is_empty());
        assert!(!fills[0].pending_replace_after_cancel);
    }

    #[test]
    fn cancel_fault_injection_unknown_and_rejected_keep_original_order() {
        for (error, expect_status, expect_disposition) in [
            ("timeout", "cancel_unknown", CancelDisposition::Unknown),
            (
                r#"{"sent":false,"blocked":true,"phase":"admission_rejected","code":"order_input_unavailable","message":"x"}"#,
                "submitted",
                CancelDisposition::Rejected,
            ),
        ] {
            let c = timed_out_limit_orders(&[us_fill("submitted")], &us_replace_policy(Some(1)), 31).remove(0);
            let mut fills = vec![us_fill("submitted")];
            let mut plans = Vec::new();
            let got = complete_timeout_cancellation(&mut fills, &c, Err(error.into())).unwrap();
            assert_eq!(got, expect_disposition);
            assert_eq!(fills[0].reconciliation_status.as_deref(), Some(expect_status));
            assert_eq!(fills[0].remaining_quantity, Some(10));
            finalize_cancelled_replace_plans(&mut fills, &mut plans);
            assert!(plans.is_empty());
        }
    }
}
