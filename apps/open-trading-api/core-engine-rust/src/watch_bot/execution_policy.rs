use super::{GatewayOrderbook, WatchBotExecutionPlan, WatchBotExecutionPolicy};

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
    pub stock_code: String,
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
    let max_replace = policy.max_cancel_replace.unwrap_or(0);
    fills
        .iter()
        .filter_map(|fill| {
            if fill.dry_run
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
                stock_code: fill.stock_code.clone(),
                remaining_quantity: remaining,
                next_replace_count: fill.cancel_replace_count.saturating_add(1),
                replace_remaining,
            })
        })
        .collect()
}

pub(super) fn commit_timeout_cancellation(
    fills: &mut [super::WatchBotFill],
    plans: &mut Vec<WatchBotExecutionPlan>,
    cancellation: &TimeoutCancellation,
) -> Result<(), String> {
    let fill = fills
        .iter_mut()
        .find(|fill| fill.id == cancellation.fill_id)
        .ok_or_else(|| format!("timeout fill not found: {}", cancellation.fill_id))?;
    fill.reconciliation_status = Some(if fill.quantity > 0 {
        "partial_cancelled".to_string()
    } else {
        "cancelled".to_string()
    });
    fill.remaining_quantity = Some(0);
    fill.reconciled_at = Some(chrono::Utc::now().to_rfc3339());
    if cancellation.replace_remaining {
        if let Some(plan) = plans
            .iter_mut()
            .find(|plan| plan.signal_key == cancellation.signal_key)
        {
            plan.remaining_quantity = cancellation.remaining_quantity;
            plan.status = "active".to_string();
            plan.replace_count = cancellation.next_replace_count;
            plan.last_submitted_at = None;
        } else {
            plans.push(WatchBotExecutionPlan {
                signal_key: cancellation.signal_key.clone(),
                stock_code: cancellation.stock_code.clone(),
                side: fill.side.clone(),
                total_quantity: cancellation.remaining_quantity,
                remaining_quantity: cancellation.remaining_quantity,
                next_slice: 0,
                total_slices: 1,
                status: "active".to_string(),
                replace_count: cancellation.next_replace_count,
                root_client_intent_id: Some(cancellation.root_client_intent_id.clone()),
                last_submitted_at: None,
                selected_venue: fill.venue.clone(),
                venue_evidence: Some(format!(
                    "timeout cancel-replace root_intent={}",
                    cancellation.root_client_intent_id
                )),
            });
        }
    }
    Ok(())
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

pub(super) fn choose_domestic_venue(
    krx: &GatewayOrderbook,
    nxt: &GatewayOrderbook,
    buy: bool,
    krx_fee_bps: f64,
    nxt_fee_bps: f64,
) -> Result<(String, String), String> {
    let krx_price = best_price(krx, buy).ok_or_else(|| "KRX 호가 축이 불완전합니다".to_string())?;
    let nxt_price = best_price(nxt, buy).ok_or_else(|| "NXT 호가 축이 불완전합니다".to_string())?;
    let adjusted = |price: f64, fee_bps: f64| {
        if buy {
            price * (1.0 + fee_bps / 10_000.0)
        } else {
            price * (1.0 - fee_bps / 10_000.0)
        }
    };
    let krx_cost = adjusted(krx_price, krx_fee_bps.max(0.0));
    let nxt_cost = adjusted(nxt_price, nxt_fee_bps.max(0.0));
    let venue = if (buy && krx_cost <= nxt_cost) || (!buy && krx_cost >= nxt_cost) {
        "KRX"
    } else {
        "NXT"
    };
    Ok((
        venue.to_string(),
        format!("KRX price={krx_price:.4} fee_bps={krx_fee_bps:.3}; NXT price={nxt_price:.4} fee_bps={nxt_fee_bps:.3}; side={}", if buy { "BUY" } else { "SELL" }),
    ))
}

#[cfg(test)]
mod tests {
    use super::*;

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
        let (venue, evidence) = choose_domestic_venue(&krx, &nxt, true, 0.0, 0.0).unwrap();
        assert_eq!(venue, "NXT");
        assert!(evidence.contains("KRX price=100.0000"));
        assert!(choose_domestic_venue(&krx, &GatewayOrderbook::default(), true, 0.0, 0.0).is_err());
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
        commit_timeout_cancellation(&mut fills, &mut plans, &rows[0]).unwrap();
        assert_eq!(
            fills[0].reconciliation_status.as_deref(),
            Some("partial_cancelled")
        );
        assert_eq!(plans[0].remaining_quantity, 3);
        assert_eq!(plans[0].replace_count, 1);
    }
}
