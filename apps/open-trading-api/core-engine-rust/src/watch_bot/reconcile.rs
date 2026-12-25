use std::{collections::BTreeMap, io::Read};

use chrono::{DateTime, Utc};

use crate::graph_runtime::state::{apply_graph_state_updates, sync_builtin_state_from_fill};

use super::execution_types::cost_unknown_note;
use super::ledger::StrategyFillOutcome;
use super::lifecycle::now_rfc3339;
use super::model::WatchBotApprovalCandidate;
use super::{
    GatewayOrderHistoryOrder, JobExecutionCostSettings, Side, WatchBotFill, WatchBotMoney,
    WatchBotStockRuntime,
};

pub(super) fn new_attempt_id() -> Result<String, String> {
    let mut bytes = [0; 16];
    std::fs::File::open("/dev/urandom")
        .and_then(|mut source| source.read_exact(&mut bytes))
        .map_err(|error| format!("주문 식별번호 생성 실패: {error}"))?;
    Ok(format!("intent_{}", hex::encode(bytes)))
}

/// Build the job-owned intent that must be persisted before an external order
/// request is allowed to leave the process. `id` and `client_intent_id` are the
/// same stable value so the broker order number can be bound to this exact row
/// without relying on symbol-only matching in the normal success path.
#[allow(clippy::too_many_arguments)]
pub(super) fn new_live_order_intent(
    row: &WatchBotStockRuntime,
    side: Side,
    submitted_quantity: u64,
    reference_price: f64,
    money: WatchBotMoney,
    provider: &str,
    profile: &str,
    account: &str,
    signal_key: &str,
    order_type: &str,
    venue: Option<&str>,
    root_client_intent_id: Option<&str>,
    cancel_replace_count: u32,
    note: Option<String>,
    graph_state_updates: BTreeMap<String, serde_json::Value>,
) -> Result<StrategyFillOutcome, String> {
    let intent_id = new_attempt_id()?;
    Ok(StrategyFillOutcome {
        cash_delta: 0,
        fill: WatchBotFill {
            broker_stop_intent: None,
            is_broker_stop_ledger: false,
            parent_stop_order_id: None,
            cancel_operation_id: None,
            buy_slot: None,
            id: intent_id.clone(),
            timestamp: now_rfc3339(),
            stock_code: row.code.clone(),
            stock_name: row.name.clone(),
            side: match side {
                Side::Buy => "BUY".to_string(),
                Side::Sell => "SELL".to_string(),
            },
            quantity: 0,
            price: money.to_ledger(reference_price),
            amount: 0,
            gross_amount: Some(0),
            fee_amount: Some(0),
            tax_amount: Some(0),
            slippage_amount: Some(0),
            dry_run: false,
            provider: provider.trim().to_ascii_lowercase(),
            profile: profile.trim().to_ascii_lowercase(),
            account: normalize_account_scope(account),
            client_intent_id: Some(intent_id.clone()),
            order_id: None,
            broker_order_bound_at: None,
            signal_key: Some(signal_key.to_string()),
            root_client_intent_id: Some(root_client_intent_id.unwrap_or(&intent_id).to_string()),
            order_type: Some(order_type.to_string()),
            venue: venue.map(str::to_string),
            broker_ord_dvsn: None,
            broker_org_no: None,
            order_session: None,
            pending_replace_after_cancel: false,
            cancel_replace_count,
            submitted_quantity: Some(submitted_quantity),
            remaining_quantity: Some(submitted_quantity),
            reconciliation_status: Some("intent_persisted".to_string()),
            reconciled_at: Some(now_rfc3339()),
            note,
            realized_pnl: None,
            position_qty_after: row.strategy_qty,
            graph_state_updates,
            fund_tax: None,
            cost_settled: false,
            estimated_fee_amount: None,
            estimated_tax_amount: None,
            folded_cost_reserve: None,
        },
    })
}

pub(super) fn bind_live_order_intent(
    fills: &mut [WatchBotFill],
    intent_id: &str,
    broker_order_id: &str,
) -> Result<(), String> {
    let broker_order_id = broker_order_id.trim();
    if broker_order_id.is_empty() {
        return Err("증권사 주문번호가 비어 있습니다".to_string());
    }
    let target = fills
        .iter()
        .find(|fill| fill.client_intent_id.as_deref() == Some(intent_id))
        .ok_or_else(|| "저장된 주문 기록을 찾을 수 없습니다".to_string())?;
    let target_key = order_identity(
        &fill_order_date(target),
        broker_order_id,
        &target.stock_code,
    )
    .ok_or_else(|| "주문 날짜 미확인".to_string())?;
    if fills.iter().any(|fill| {
        fill.client_intent_id.as_deref() != Some(intent_id)
            && fill.provider == target.provider
            && fill.profile == target.profile
            && normalize_account_scope(&fill.account) == normalize_account_scope(&target.account)
            && fill
                .order_id
                .as_deref()
                .and_then(|id| order_identity(&fill_order_date(fill), id, &fill.stock_code))
                .as_ref()
                == Some(&target_key)
    }) {
        return Err("같은 주문이 이미 연결되어 있습니다".to_string());
    }
    let fill = fills
        .iter_mut()
        .find(|fill| fill.client_intent_id.as_deref() == Some(intent_id))
        .ok_or_else(|| "저장된 주문 기록을 찾을 수 없습니다".to_string())?;
    fill.order_id = Some(broker_order_id.to_string());
    fill.broker_order_bound_at = Some(now_rfc3339());
    fill.reconciliation_status = Some("submitted".to_string());
    fill.reconciled_at = Some(now_rfc3339());
    Ok(())
}

pub(super) fn mark_live_order_intent_unknown(
    fills: &mut [WatchBotFill],
    intent_id: &str,
    error: &str,
) -> Result<(), String> {
    let fill = fills
        .iter_mut()
        .find(|fill| fill.client_intent_id.as_deref() == Some(intent_id))
        .ok_or_else(|| "저장된 주문 기록을 찾을 수 없습니다".to_string())?;
    let outcome = super::order_outcome::error_outcome(error);
    let terminal = matches!(outcome, super::order_outcome::Outcome::Rejected(_) | super::order_outcome::Outcome::NotSent);
    fill.reconciliation_status = Some(super::order_outcome::status(&outcome).into());
    if terminal {
        fill.remaining_quantity = Some(0);
        if let Some(slot) = &mut fill.buy_slot {
            if slot.state == super::model::WatchBotBuySlotState::Reserved { slot.state = super::model::WatchBotBuySlotState::Released; }
        }
    }
    fill.reconciled_at = Some(now_rfc3339());
    tracing::warn!(%intent_id, %error, terminal, "live order submission failed");
    let message = super::order_outcome::message(&outcome).to_string();
    fill.note = Some(match fill.note.take() {
        Some(note) if !note.trim().is_empty() => format!("{note}; {message}"),
        _ => message,
    });
    Ok(())
}

pub(super) fn has_unresolved_live_order_intent(fills: &[WatchBotFill]) -> bool {
    fills.iter().any(|fill| {
        !fill.dry_run && (fill.broker_stop_intent.as_ref().is_some_and(|child| child.unresolved())
            || (fill.client_intent_id.is_some()
                && fill.order_id.is_none()
                && matches!(fill.reconciliation_status.as_deref(), Some("intent_persisted" | "submission_unknown"))))
    })
}

/// Keep the recovered broker identity and its exact approval in the same job update.
pub(super) fn bind_reconciled_live_order_intent(
    fills: &mut [WatchBotFill],
    approvals: &mut [WatchBotApprovalCandidate],
    intent_id: &str,
    broker_order_id: &str,
) -> Result<(), String> {
    bind_live_order_intent(fills, intent_id, broker_order_id)?;
    if let Some(signal_key) = fills.iter()
        .find(|fill| fill.client_intent_id.as_deref() == Some(intent_id))
        .and_then(|fill| fill.signal_key.as_deref())
    {
        super::approval::consume_candidate(approvals, signal_key);
    }
    Ok(())
}

/// Bind a crash-surviving intent only when the scoped order-history response
/// has exactly one same-day symbol/side/quantity candidate that is not already
/// owned by another intent. Ambiguous or absent matches remain fail-closed.
pub(super) fn reconcile_unbound_live_order_intents(
    fills: &mut [WatchBotFill],
    approvals: &mut [WatchBotApprovalCandidate],
    order_history: &[GatewayOrderHistoryOrder],
    market: &str,
) -> usize {
    let claimed = fills
        .iter()
        .filter_map(|fill| fill.order_id.as_deref().and_then(|id|
            order_identity(&fill_order_date(fill), id, &fill.stock_code)))
        .chain(fills.iter().filter_map(|fill| {
            // E01: a number held by a broker stop (parent intent) is never a
            // candidate for an unrelated outside-channel order.
            fill.broker_stop_intent.as_ref().and_then(|child| child.order_id.as_deref())
                .and_then(|id| order_identity(&fill_order_date(fill), id, &fill.stock_code))
        }))
        .collect::<std::collections::HashSet<_>>();
    let mut bindings = Vec::<(String, String)>::new();
    for intent in fills
        .iter()
        .filter(|fill| !fill.dry_run && !fill.is_broker_stop_ledger && fill.cancel_operation_id.is_none()
            && fill.client_intent_id.is_some() && fill.order_id.is_none()
            && matches!(fill.reconciliation_status.as_deref(), Some("intent_persisted" | "submission_unknown")))
    {
        let intent_date = intent_order_date(&intent.timestamp, market, &intent.provider);
        let candidates = order_history
            .iter()
            .filter(|order| {
                let order_id = order.order_no.trim().to_ascii_uppercase();
                !order_id.is_empty()
                    && order_identity(&order.order_date, &order_id, &order.stock_code)
                        .is_some_and(|key| !claimed.contains(&key))
                    && order.stock_code.eq_ignore_ascii_case(&intent.stock_code)
                    && order.order_qty == intent.submitted_quantity.unwrap_or_default()
                    && order_side(&order.order_type)
                        .is_some_and(|side| side.eq_ignore_ascii_case(&intent.side))
                    && !intent_date.is_empty()
                    && compact_date(&order.order_date) == intent_date
                    // E01: a limit intent must match the broker's limit price too.
                    && (intent.price == 0 || order.order_price == 0 || order.order_price == intent.price)
            })
            .collect::<Vec<_>>();
        if candidates.len() == 1 {
            bindings.push((
                intent.client_intent_id.clone().unwrap_or_default(),
                candidates[0].order_no.clone(),
            ));
        }
    }
    let mut bound = 0usize;
    for (intent_id, order_id) in bindings {
        if bind_reconciled_live_order_intent(fills, approvals, &intent_id, &order_id).is_ok() {
            bound += 1;
        }
    }
    bound
}

/// Apply one normalized, already-deduped incremental broker fill to the exact
/// job-owned order. This mutates the aggregate fill ledger before graph
/// evaluation; `ownership::rebuild_job_owned_state` then folds the terminal
/// delta into the durable checkpoint and projects cash/average/quantity.
pub(super) fn apply_runtime_fill_event(
    fills: &mut [WatchBotFill],
    event: &super::WatchBotRuntimeEventEnvelope,
    costs: &super::cost_schedule::JobCostPolicy,
    money: WatchBotMoney,
) -> Result<bool, String> {
    if event.kind != "order_fill" {
        return Err("체결 사건이 아닙니다".to_string());
    }
    let order_id = event.order_id.as_deref().unwrap_or_default().trim();
    let event_side = event.side.as_deref().unwrap_or_default().trim();
    let fill = fills
        .iter_mut()
        .find(|fill| {
            !fill.dry_run
                && fill
                    .order_id
                    .as_deref()
                    .is_some_and(|owned| owned.eq_ignore_ascii_case(order_id))
                && fill.provider.eq_ignore_ascii_case(&event.provider)
                && fill.stock_code.eq_ignore_ascii_case(&event.symbol)
                && fill.side.eq_ignore_ascii_case(event_side)
                && fill_scope_matches_event(fill, event)
                && event.data.get("client_intent_id").and_then(serde_json::Value::as_str)
                    .is_none_or(|id| fill.client_intent_id.as_deref() == Some(id))
                && !fill_order_date(fill).is_empty()
                && fill_order_date(fill) == event.data.get("order_date")
                    .and_then(serde_json::Value::as_str).map(compact_date)
                    .unwrap_or_else(|| intent_order_date(&event.event_at, &event.market, &event.provider))
        })
        .ok_or_else(|| {
            format!(
                "이 작업이 낸 주문의 체결이 아닙니다 (주문 {}, 종목 {})",
                order_id, event.symbol
            )
        })?;
    let submitted = fill.submitted_quantity.unwrap_or(fill.quantity);
    let cumulative_qty = event
        .data
        .get("cumulative_filled_qty")
        .and_then(serde_json::Value::as_u64);
    if fill.is_broker_stop_ledger && cumulative_qty.is_none() {
        return Err("보호 주문의 누적 체결 수량이 없습니다".into());
    }
    if cumulative_qty.is_some_and(|quantity| quantity > submitted) {
        return Err(format!(
            "누적 체결 수량 {}주가 주문 수량 {submitted}주보다 많습니다",
            cumulative_qty.unwrap_or_default()
        ));
    }
    if cumulative_qty.is_some_and(|quantity| quantity <= fill.quantity) {
        // A native notice may have reached the durable ledger before a REST gap
        // event already waiting in the inbox. Treat that cursor event as
        // successfully consumed without evaluating the graph a second time.
        return Ok(false);
    }
    let delta_qty = cumulative_qty
        .map(|quantity| quantity.saturating_sub(fill.quantity))
        .unwrap_or_else(|| event.fill_qty.unwrap_or_default());
    let remaining = submitted.saturating_sub(fill.quantity);
    if delta_qty == 0 || delta_qty > remaining {
        return Err(format!(
            "체결 수량 {delta_qty}주가 남은 주문 수량 {remaining}주와 맞지 않습니다"
        ));
    }
    let previous_gross = fill
        .gross_amount
        .unwrap_or_else(|| fill.price.saturating_mul(fill.quantity));
    let cumulative_gross = event
        .data
        .get("cumulative_filled_amount")
        .and_then(serde_json::Value::as_u64);
    if fill.is_broker_stop_ledger && cumulative_qty.is_some()
        && cumulative_gross.is_none_or(|gross| gross <= previous_gross)
    {
        return Err("보호 주문의 누적 실제 체결 금액이 없습니다".into());
    }
    let event_price = cumulative_gross
        .filter(|gross| *gross > previous_gross)
        .map(|gross| gross.saturating_sub(previous_gross) / delta_qty.max(1))
        .filter(|price| *price > 0)
        .unwrap_or_else(|| money.to_ledger(event.fill_price.unwrap_or_default()));
    if event_price == 0 {
        return Err("체결 가격을 기록할 수 없습니다".to_string());
    }
    let previous_quantity = fill.quantity;
    let next_quantity = previous_quantity.saturating_add(delta_qty);
    let next_gross = cumulative_gross
        .filter(|gross| *gross > previous_gross)
        .unwrap_or_else(|| previous_gross.saturating_add(event_price.saturating_mul(delta_qty)));
    let weighted_price = ((next_gross as u128) / (next_quantity as u128)) as u64;
    // WTS #33: price this fill at the rate schedule of its own trade date.
    let is_us = costs.market() == Some("us");
    let trade_date = fill_trade_date_key(fill, is_us);
    let fill_costs = costs.for_stock_on_date(&fill.stock_code, fill.venue.as_deref(), trade_date.as_deref());
    let is_sell = event_side.eq_ignore_ascii_case("SELL");
    let breakdown = actual_fill_breakdown(is_sell, next_quantity, weighted_price, next_gross, &fill_costs);
    // A newer quantity has no settlement yet: the estimate applies again.
    fill.cost_settled = false;
    fill.fund_tax = fill_costs.fund_tax_record(fill.fund_tax.take(), &fill.timestamp);
    fill.quantity = next_quantity;
    fill.price = weighted_price.max(1);
    fill.amount = breakdown.total_amount;
    fill.gross_amount = Some(breakdown.gross_amount);
    fill.fee_amount = breakdown.fee_amount;
    fill.tax_amount = breakdown.tax_amount;
    // WTS #33: the trade-date-rate estimate at this fill's current quantity,
    // kept for a later settlement comparison.
    fill.estimated_fee_amount = breakdown.fee_amount;
    fill.estimated_tax_amount = breakdown.tax_amount;
    fill.note = cost_unknown_note(fill.note.take(), breakdown.fee_amount, breakdown.tax_amount, is_sell && fill_costs.sell_estimated, false);
    fill.remaining_quantity = Some(submitted.saturating_sub(next_quantity));
    fill.reconciliation_status = Some(if next_quantity == submitted {
        "filled".to_string()
    } else {
        "partial".to_string()
    });
    fill.reconciled_at = Some(now_rfc3339());
    super::protect_ledger::confirm(fill);
    Ok(true)
}

/// Replay only the quantity dimension of this job's actual fill ledger. This is
/// the authoritative pre-event quantity for lifecycle transitions; broker
/// account holdings can include manual trades or positions owned by other jobs.
#[cfg(test)]
pub(super) fn live_strategy_quantity_for_symbol(fills: &[WatchBotFill], symbol: &str) -> u64 {
    let mut ordered = fills
        .iter()
        .filter(|fill| !fill.dry_run && fill.stock_code.eq_ignore_ascii_case(symbol))
        .collect::<Vec<_>>();
    ordered.sort_by_key(|fill| fill_sort_timestamp_key(&fill.timestamp));
    ordered.into_iter().fold(0u64, |quantity, fill| {
        if fill.side.eq_ignore_ascii_case("SELL") {
            quantity.saturating_sub(fill.quantity)
        } else {
            quantity.saturating_add(fill.quantity)
        }
    })
}

pub(super) fn reconcile_live_fill_records(
    fills: &mut [WatchBotFill],
    order_history: &[GatewayOrderHistoryOrder],
    costs: &super::cost_schedule::JobCostPolicy,
) {
    let reconciled_at = now_rfc3339();
    for fill in fills.iter_mut().filter(|fill| !fill.dry_run) {
        let submitted_quantity = fill.submitted_quantity.unwrap_or(fill.quantity);
        if fill.submitted_quantity.is_none() {
            fill.submitted_quantity = Some(submitted_quantity);
        }
        let Some(_order_id) = fill.order_id.clone() else {
            continue;
        };
        let Some(history) = matching_order_history(fill, order_history) else {
            fill.remaining_quantity = Some(submitted_quantity.saturating_sub(fill.quantity));
            fill.reconciliation_status = Some(
                fill.reconciliation_status
                    .clone()
                    .unwrap_or_else(|| "submitted".to_string()),
            );
            fill.reconciled_at = Some(reconciled_at.clone());
            continue;
        };

        if history.filled_qty < fill.quantity {
            // A late REST response must not roll price/status/remaining back
            // after a newer native fill has already been committed.
            continue;
        }
        if fill.is_broker_stop_ledger {
            // Its exact execution cursor and terminal disposition come from
            // the stop reconciliation path, which proves the original order.
            continue;
        }
        let status = match history.status.trim().to_ascii_uppercase().as_str() {
            "CANCELED" | "CANCELLED" => if history.filled_qty > 0 { "partial_cancelled" } else { "cancelled" }.to_string(),
            "REJECTED" => "rejected".to_string(),
            _ => derive_live_order_status(history),
        };
        // Filled quantity is monotonic. A native notice can outrun the REST
        // history endpoint by one request; never roll that newer ledger state
        // backwards while the history view catches up.
        let actual_quantity = history
            .filled_qty
            .max(fill.quantity)
            .min(submitted_quantity.max(history.filled_qty));
        let previous_reference_price = fill.price;
        let actual_price = derive_order_history_price(history, previous_reference_price);
        // WTS #33: price this fill at the rate schedule of its own trade date.
        let is_us = costs.market() == Some("us");
        let trade_date = fill_trade_date_key(fill, is_us);
        let fill_costs = costs.for_stock_on_date(&fill.stock_code, fill.venue.as_deref(), trade_date.as_deref());
        let is_sell = fill.side.eq_ignore_ascii_case("SELL");
        let mut breakdown = actual_fill_breakdown(
            is_sell,
            actual_quantity,
            actual_price,
            history.total_filled_amount.max(fill.gross_amount.unwrap_or_default()),
            &fill_costs,
        );
        // WTS #33: the trade-date-rate estimate, kept even when settlement
        // replaces fee_amount/tax_amount, so both can be compared.
        let trade_estimated_fee = breakdown.fee_amount;
        let trade_estimated_tax = breakdown.tax_amount;
        let mut estimated = is_sell && fill_costs.sell_estimated;
        // AU-W-COST-F3: a broker-settled per-order cost replaces the estimate
        // (never added to it). Only KRW history rows carry it (scale 1).
        let settled = fill_costs.scale == 1 && history.fee_amount.is_some() && (!is_sell || history.tax_amount.is_some());
        // AU-W-COST-F4: settled amounts stand until the quantity changes; an
        // estimate is never put back over them. F6: the settlement replaces the
        // commission and transaction taxes only — no broker source says its tax
        // includes the KR ETF/ETN 배당소득세, so the fund tax (unknown or
        // estimated) stays on the fill.
        let keep_settled = !settled && fill.cost_settled && actual_quantity == fill.quantity;
        if settled {
            breakdown.fee_amount = history.fee_amount;
            breakdown.tax_amount = if is_sell { history.tax_amount } else { Some(history.tax_amount.unwrap_or_default()) };
            estimated = false;
        } else if keep_settled {
            breakdown.fee_amount = fill.fee_amount;
            breakdown.tax_amount = fill.tax_amount;
            estimated = false;
        } else if actual_quantity == fill.quantity {
            // A cost unresolved this cycle (e.g. the schedule read failed) does
            // not erase the amount already recorded for the same quantity.
            breakdown.fee_amount = breakdown.fee_amount.or(fill.fee_amount);
            breakdown.tax_amount = breakdown.tax_amount.or(fill.tax_amount);
        }
        breakdown.total_amount = breakdown
            .gross_amount
            .saturating_add(breakdown.fee_amount.unwrap_or_default())
            .saturating_add(breakdown.tax_amount.unwrap_or_default());
        fill.fund_tax = fill_costs.fund_tax_record(fill.fund_tax.take(), &fill.timestamp);
        fill.cost_settled = settled || keep_settled;
        // WTS #33: preserve the trade-date estimate across settlement; before
        // settlement, keep it current with the latest computed estimate. When
        // this cycle sees a different quantity (e.g. a partial 5-share estimate
        // then 10 shares filled and settled at once), the old estimate is for
        // another quantity: rebuild it from the current one.
        if settled {
            if actual_quantity == fill.quantity {
                fill.estimated_fee_amount = fill.estimated_fee_amount.or(trade_estimated_fee);
                fill.estimated_tax_amount = fill.estimated_tax_amount.or(trade_estimated_tax);
            } else {
                fill.estimated_fee_amount = trade_estimated_fee;
                fill.estimated_tax_amount = trade_estimated_tax;
            }
        } else if !keep_settled {
            if actual_quantity == fill.quantity {
                fill.estimated_fee_amount = trade_estimated_fee.or(fill.estimated_fee_amount);
                fill.estimated_tax_amount = trade_estimated_tax.or(fill.estimated_tax_amount);
            } else {
                fill.estimated_fee_amount = trade_estimated_fee;
                fill.estimated_tax_amount = trade_estimated_tax;
            }
        }

        if fill.stock_name.trim().is_empty() && !history.stock_name.trim().is_empty() {
            fill.stock_name = history.stock_name.clone();
        }
        fill.quantity = actual_quantity;
        super::protect_ledger::confirm(fill);
        fill.price = actual_price;
        fill.amount = breakdown.total_amount;
        fill.gross_amount = Some(breakdown.gross_amount);
        fill.fee_amount = breakdown.fee_amount;
        fill.tax_amount = breakdown.tax_amount;
        // The fund tax state is the one the last row rebuild recorded.
        let fund_tax_unknown = is_sell && fill.fund_tax.as_ref().is_some_and(|record| record.estimate.is_none());
        let fund_tax_estimated = is_sell && fill.fund_tax.as_ref().is_some_and(|record| record.estimate.is_some());
        fill.note = cost_unknown_note(fill.note.take(), breakdown.fee_amount, breakdown.tax_amount.filter(|_| !fund_tax_unknown), estimated || fund_tax_estimated, fill.cost_settled);
        fill.slippage_amount = Some(
            previous_reference_price
                .abs_diff(actual_price)
                .saturating_mul(actual_quantity),
        );
        let cancel_requested = matches!(
            fill.reconciliation_status.as_deref(),
            Some("cancel_pending" | "cancel_unknown")
        );
        if cancel_requested && matches!(status.as_str(), "submitted" | "pending" | "partial") {
            // 브로커가 아직 주문을 미종결로 보고한다. 취소 접수는 최종 확정이 아니므로
            // 취소 상태를 유지해 재주문·중복 취소가 나가지 않게 하고 체결 누적만 반영한다.
            fill.remaining_quantity = Some(history.unfilled_qty);
            fill.reconciled_at = Some(reconciled_at.clone());
            continue;
        }
        // 취소 요청 뒤 브로커가 취소 종결을 확정하면 그 주문의 미체결은 더 없다.
        fill.remaining_quantity = Some(
            if cancel_requested && matches!(status.as_str(), "cancelled" | "partial_cancelled") {
                0
            } else {
                history.unfilled_qty
            },
        );
        fill.reconciliation_status = Some(status);
        fill.reconciled_at = Some(reconciled_at.clone());
    }
}

pub(super) fn apply_reconciled_fill_to_row(
    row: &mut WatchBotStockRuntime,
    fill: &mut WatchBotFill,
    money: WatchBotMoney,
) -> i64 {
    let side = if fill.side.eq_ignore_ascii_case("SELL") {
        Side::Sell
    } else {
        Side::Buy
    };
    let quantity = fill.quantity;
    if quantity == 0 {
        fill.position_qty_after = row.strategy_qty;
        return 0;
    }
    let previous_qty = row.strategy_qty.unwrap_or_default();
    let prev_avg_entry = row.strategy_avg_entry_price;
    let previous_cost = row.strategy_cost_amount.unwrap_or_default();
    let gross_amount = fill
        .gross_amount
        .unwrap_or_else(|| fill.price.saturating_mul(quantity));
    let fee_amount = fill.fee_amount.unwrap_or_default();
    let tax_amount = fill.tax_amount.unwrap_or_default();

    match side {
        Side::Buy => {
            super::ledger::add_cost_reserve(row, super::cost_schedule::unconfirmed_cost_bound(money.is_us(), money.scale, gross_amount, 0, fill.fee_amount.is_none(), false, false));
            super::ledger::fund_tax_on_buy(row, previous_qty, quantity, fill.fund_tax.as_ref());
            let total_cost = gross_amount
                .saturating_add(fee_amount)
                .saturating_add(tax_amount);
            let next_qty = previous_qty.saturating_add(quantity);
            let next_cost = previous_cost.saturating_add(total_cost);
            row.strategy_qty = Some(next_qty);
            row.strategy_cost_amount = Some(next_cost);
            row.strategy_avg_entry_price =
                Some(money.to_display(next_cost) / next_qty.max(1) as f64);
            sync_builtin_state_from_fill(row, side, previous_qty, money.to_display(fill.price));
            apply_graph_state_updates(row, &fill.graph_state_updates);
            // The initial-entry order carries `entry_time`; a later partial fill of that same
            // order has `previous_qty > 0` but is not a scale-in, so keep the count at 0.
            if previous_qty > 0 && fill.graph_state_updates.contains_key(crate::graph_runtime::state::STATE_ENTRY_TIME) {
                row.graph_state.insert(crate::graph_runtime::state::STATE_SCALE_IN_COUNT.to_string(), serde_json::Value::from(0));
            }
            fill.realized_pnl = None;
            fill.position_qty_after = row.strategy_qty;
            -(total_cost as i64)
        }
        Side::Sell => {
            let closable_qty = previous_qty.min(quantity);
            if closable_qty == 0 {
                fill.position_qty_after = row.strategy_qty;
                fill.realized_pnl = Some(0);
                return 0;
            }
            let closed_cost = super::ledger::sold_cost(previous_cost, closable_qty, previous_qty);
            let gross = proportional_amount(gross_amount, closable_qty, quantity);
            let fee = proportional_amount(fee_amount, closable_qty, quantity);
            let tax = proportional_amount(tax_amount, closable_qty, quantity);
            let (fund_tax, fund_tax_unknown) = super::ledger::fund_tax_on_sell(row, previous_qty, closable_qty, fill.fund_tax.as_mut(), gross as i64 - closed_cost as i64);
            let net_amount = gross.saturating_sub(fee.saturating_add(tax).saturating_add(fund_tax));
            let remaining_qty = previous_qty.saturating_sub(closable_qty);
            let remaining_cost = previous_cost.saturating_sub(closed_cost);
            let pnl = net_amount as i64 - closed_cost as i64;
            // Confirmed and estimated amounts; unknown components become a reserve.
            let reserve = super::cost_schedule::unconfirmed_cost_bound(money.is_us(), money.scale, gross, pnl, fill.fee_amount.is_none(), fill.tax_amount.is_none(), fund_tax_unknown);
            if fill.fund_tax.is_some() {
                let estimated = fill.fund_tax.as_ref().is_some_and(|record| record.estimate.is_some());
                fill.note = cost_unknown_note(fill.note.take(), fill.fee_amount, fill.tax_amount.filter(|_| !fund_tax_unknown), estimated, fill.cost_settled);
            }
            super::ledger::add_cost_reserve(row, reserve);

            row.strategy_qty = Some(remaining_qty);
            row.strategy_cost_amount = Some(remaining_cost);
            row.strategy_avg_entry_price = if remaining_qty > 0 {
                Some(money.to_display(remaining_cost) / remaining_qty as f64)
            } else {
                None
            };
            row.strategy_realized_pnl = Some(row.strategy_realized_pnl.unwrap_or_default() + pnl);
            row.strategy_closed_trades = row.strategy_closed_trades.saturating_add(1);
            if pnl - reserve as i64 >= 0 {
                row.strategy_winning_trades = row.strategy_winning_trades.saturating_add(1);
            } else {
                row.strategy_losing_trades = row.strategy_losing_trades.saturating_add(1);
            }
            sync_builtin_state_from_fill(row, side, previous_qty, money.to_display(fill.price));
            let mut sell_updates = fill.graph_state_updates.clone();
            if row.strategy_qty.unwrap_or_default() > 0 {
                crate::graph_runtime::state::strip_full_exit_updates(&mut sell_updates);
            }
            apply_graph_state_updates(row, &sell_updates);
            super::ledger::record_full_exit(row, &fill.graph_state_updates, prev_avg_entry, money.to_display(fill.price));
            fill.realized_pnl = Some(pnl);
            fill.position_qty_after = row.strategy_qty;
            net_amount as i64
        }
    }
}

fn proportional_amount(amount: u64, numerator: u64, denominator: u64) -> u64 {
    if amount == 0 || numerator == 0 || denominator == 0 {
        return 0;
    }
    ((amount as f64) * (numerator as f64 / denominator as f64)).round() as u64
}

struct ActualFillBreakdown {
    gross_amount: u64,
    /// None = rate unknown (never recorded as 0).
    fee_amount: Option<u64>,
    tax_amount: Option<u64>,
    total_amount: u64,
}

fn actual_fill_breakdown(
    is_sell: bool,
    quantity: u64,
    actual_price: u64,
    total_filled_amount: u64,
    settings: &JobExecutionCostSettings,
) -> ActualFillBreakdown {
    let gross_amount = if total_filled_amount > 0 {
        total_filled_amount
    } else {
        quantity.saturating_mul(actual_price)
    };
    let fee_amount = settings.fee_amount(gross_amount, quantity);
    let tax_amount = if is_sell {
        settings.sell_tax_amount(gross_amount, quantity)
    } else {
        Some(0)
    };
    ActualFillBreakdown {
        gross_amount,
        fee_amount,
        tax_amount,
        total_amount: gross_amount
            .saturating_add(fee_amount.unwrap_or_default())
            .saturating_add(tax_amount.unwrap_or_default()),
    }
}

fn derive_order_history_price(order: &GatewayOrderHistoryOrder, fallback_price: u64) -> u64 {
    if order.avg_price > 0 {
        order.avg_price
    } else if order.total_filled_amount > 0 && order.filled_qty > 0 {
        (order.total_filled_amount / order.filled_qty).max(1)
    } else if order.order_price > 0 {
        order.order_price
    } else {
        fallback_price.max(1)
    }
}

fn derive_live_order_status(order: &GatewayOrderHistoryOrder) -> String {
    match (
        order.cancelled,
        order.filled_qty,
        order.unfilled_qty,
        order.order_qty,
    ) {
        (true, filled, unfilled, _) if filled > 0 && unfilled > 0 => {
            "partial_cancelled".to_string()
        }
        (true, _, _, _) => "cancelled".to_string(),
        (_, filled, _, total) if total > 0 && filled >= total => "filled".to_string(),
        (_, filled, unfilled, _) if filled > 0 && unfilled > 0 => "partial".to_string(),
        (_, _, unfilled, _) if unfilled > 0 => "pending".to_string(),
        _ => "submitted".to_string(),
    }
}

pub(super) fn normalize_account_scope(value: &str) -> String {
    value
        .trim()
        .chars()
        .filter(|ch| ch.is_ascii_alphanumeric())
        .flat_map(char::to_uppercase)
        .collect()
}

fn fill_scope_matches_event(
    fill: &WatchBotFill,
    event: &super::WatchBotRuntimeEventEnvelope,
) -> bool {
    let owned_account = normalize_account_scope(&fill.account);
    let event_account = normalize_account_scope(&event.account);
    if !owned_account.is_empty() || !event_account.is_empty() {
        return !owned_account.is_empty()
            && !event_account.is_empty()
            && owned_account == event_account;
    }
    !fill.profile.trim().is_empty()
        && !event.profile.trim().is_empty()
        && fill.profile.eq_ignore_ascii_case(&event.profile)
}

pub(super) fn order_side(value: &str) -> Option<&'static str> {
    let normalized = value.trim().to_ascii_uppercase();
    if normalized.contains("매도")
        || normalized.contains("SELL")
        || matches!(normalized.as_str(), "1" | "01")
    {
        Some("SELL")
    } else if normalized.contains("매수")
        || normalized.contains("BUY")
        || matches!(normalized.as_str(), "2" | "02")
    {
        Some("BUY")
    } else {
        None
    }
}

fn compact_date(value: &str) -> String {
    let value = value.trim();
    let format = match value.len() {
        8 => "%Y%m%d",
        10 => "%Y-%m-%d",
        _ => return String::new(),
    };
    chrono::NaiveDate::parse_from_str(value, format)
        .map(|date| date.format("%Y%m%d").to_string())
        .unwrap_or_default()
}

pub(super) fn order_identity(
    date: &str,
    number: &str,
    symbol: &str,
) -> Option<(String, String, String)> {
    let date = compact_date(date);
    let number = number.trim().to_ascii_uppercase();
    let symbol = symbol.trim().to_ascii_uppercase();
    if date.is_empty() || number.is_empty() || symbol.is_empty() {
        return None;
    }
    Some((date, number, symbol))
}

pub(super) fn fill_order_date(fill: &WatchBotFill) -> String {
    let market =
        if super::execution_quality::domestic_watch_stock_supported(&fill.stock_code, "", "") {
            "kr"
        } else {
            "us"
        };
    intent_order_date(&fill.timestamp, market, &fill.provider)
}

/// WTS #33: the trade date whose rate schedule prices this fill. The broker's
/// own order date wins when it has the 8-digit civil form; otherwise the
/// market's civil date of the fill timestamp.
pub(super) fn fill_trade_date_key(fill: &WatchBotFill, us: bool) -> Option<String> {
    let order_date = if fill.stock_code.trim().is_empty() {
        intent_order_date(&fill.timestamp, if us { "us" } else { "kr" }, &fill.provider)
    } else {
        fill_order_date(fill)
    };
    if order_date.len() == 8 && order_date.bytes().all(|byte| byte.is_ascii_digit()) {
        return Some(order_date);
    }
    super::cost_schedule::market_date_key_for_timestamp(&fill.timestamp, us)
}

pub(super) fn matching_order_history<'a>(
    fill: &WatchBotFill,
    history: &'a [GatewayOrderHistoryOrder],
) -> Option<&'a GatewayOrderHistoryOrder> {
    let key = order_identity(
        &fill_order_date(fill),
        fill.order_id.as_deref()?,
        &fill.stock_code,
    )?;
    let mut matches = history.iter().filter(|order| {
        order_identity(&order.order_date, &order.order_no, &order.stock_code).as_ref() == Some(&key)
    });
    let found = matches.next()?;
    // Conflicting duplicate rows cannot establish a cumulative fill cursor.
    if matches.next().is_some() {
        return None;
    }
    Some(found)
}

fn intent_order_date(timestamp: &str, market: &str, provider: &str) -> String {
    let Ok(parsed) = DateTime::parse_from_rfc3339(timestamp) else {
        return String::new();
    };
    let epoch = parsed.timestamp();
    if market == "us" {
        let session = crate::us_session::at(epoch);
        // 키움 ust21150 ord_dt 는 자정이 아니라 ET 20:30(정산 종료 후)에 다음
        // 날로 넘어간다(공지 seqid=71). 원장 대사일은 브로커 정책에서 나온다.
        if let Some(date) = crate::us_session::broker_order_date_yyyymmdd(provider, epoch) {
            return date;
        }
        // 미등록 provider 만 ET 날짜 폴백.
        return session.et_date.replace('-', "");
    }
    DateTime::<Utc>::from_timestamp(epoch.saturating_add(crate::util::KST_OFFSET_SECS), 0)
        .map(|value| value.format("%Y%m%d").to_string())
        .unwrap_or_default()
}

#[cfg(test)]
fn fill_sort_timestamp_key(value: &str) -> i64 {
    DateTime::parse_from_rfc3339(value)
        .map(|dt| dt.timestamp())
        .unwrap_or_default()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn swp4_undated_orders_do_not_bind_but_exact_dated_order_does() {
        let mut fill = intent("12345");
        fill.order_id = None;
        fill.reconciliation_status = Some("submission_unknown".into());
        let mut order = GatewayOrderHistoryOrder {
            order_no: "141".into(),
            stock_code: "005930".into(),
            order_type: "BUY".into(),
            order_qty: 5,
            ..Default::default()
        };
        assert_eq!(
            reconcile_unbound_live_order_intents(
                std::slice::from_mut(&mut fill),
                &mut [],
                &[order.clone()],
                "kr"
            ),
            0
        );
        order.order_date = "20260825".into();
        assert_eq!(
            reconcile_unbound_live_order_intents(std::slice::from_mut(&mut fill), &mut [], &[order], "kr"),
            1
        );
        assert_eq!(fill.order_id.as_deref(), Some("141"));
    }

    #[test]
    fn swp4_reused_number_is_scoped_by_date_and_symbol() {
        let mut older = intent("12345");
        let mut newer = older.clone();
        newer.id = "intent-2".into();
        newer.client_intent_id = Some("intent-2".into());
        newer.timestamp = "2026-08-26T09:00:00+09:00".into();
        newer.order_id = None;
        let mut fills = vec![older.clone(), newer];
        bind_live_order_intent(&mut fills, "intent-2", "1001").unwrap();
        let order = GatewayOrderHistoryOrder {
            order_no: "1001".into(),
            stock_code: "005930".into(),
            order_date: "20260826".into(),
            order_qty: 5,
            filled_qty: 5,
            avg_price: 70000,
            ..Default::default()
        };
        let mut wrong_symbol = order.clone();
        wrong_symbol.stock_code = "000660".into();
        wrong_symbol.order_date = "20260825".into();
        reconcile_live_fill_records(&mut fills, &[order.clone(), wrong_symbol], &costs());
        assert_eq!((fills[0].quantity, fills[1].quantity), (0, 5));
        let mut delayed = order.clone();
        delayed.filled_qty = 2; delayed.unfilled_qty = 3; delayed.avg_price = 1;
        reconcile_live_fill_records(&mut fills, &[delayed], &costs());
        assert_eq!((fills[1].quantity, fills[1].price, fills[1].remaining_quantity), (5, 70000, Some(0)));

        older.order_id = None;
        older.client_intent_id = Some("intent-3".into());
        fills.push(older);
        assert!(bind_live_order_intent(&mut fills, "intent-3", "1001").is_err());
        // A delayed REST cursor must not update the earlier order with the same number.
        let mut event = fill_event("12345", "cursor", 5, 70000.0);
        event
            .data
            .insert("order_date".into(), serde_json::json!("20260826"));
        event
            .data
            .insert("client_intent_id".into(), serde_json::json!("intent-2"));
        event
            .data
            .insert("cumulative_filled_qty".into(), serde_json::json!(5));
        assert!(!apply_runtime_fill_event(&mut fills, &event, &costs(), WatchBotMoney::KRW).unwrap());
        assert_eq!(fills[0].quantity, 0);
    }

    #[test]
    fn swp4_kiwoom_daytime_matches_broker_date_before_and_after_midnight() {
        // 시행일(2026-12-07) 분기 — 비교 기준은 et_date 가 아니라 trading_date 다.
        //  - 시행 전(trading_date < 2026-12-07): 구 규칙 ET 20:00 롤오버.
        //  - 시행 후(trading_date >= 2026-12-07): 신 규칙 ET 20:30 롤오버.
        // EDT·EST 를 모두 고정해 두어야 오프셋 하드코딩 회귀도 같이 잡힌다.
        for (stamp, date) in [
            // 시행 전(legacy) EDT: 20:00 부터 익일.
            ("2026-10-20T19:59:59-04:00", "20261020"),
            ("2026-10-20T20:00:00-04:00", "20261021"),
            ("2026-10-20T20:01:00-04:00", "20261021"),
            // 시행 전(legacy) EST: 20:00 부터 익일.
            ("2026-12-03T19:59:59-05:00", "20261203"),
            ("2026-12-03T20:00:00-05:00", "20261204"),
            ("2026-12-03T20:15:00-05:00", "20261204"),
            // 시행 첫날: trading_date=2026-12-07 이므로 20:15 는 아직 당일,
            // 20:30 부터 신 규칙으로 익일.
            ("2026-12-06T20:15:00-05:00", "20261206"),
            ("2026-12-06T20:30:00-05:00", "20261207"),
            // 시행 후 EST: 20:00~20:29:59 는 당일, 20:30 부터 익일.
            ("2026-12-07T19:59:59-05:00", "20261207"),
            ("2026-12-07T20:00:00-05:00", "20261207"),
            ("2026-12-07T20:29:59-05:00", "20261207"),
            ("2026-12-07T20:30:00-05:00", "20261208"),
            ("2026-12-08T00:01:00-05:00", "20261208"),
            // 시행 후 EDT(2027-08-05 목): 같은 신 규칙이 DST 에서도 유지된다.
            ("2027-08-05T19:59:59-04:00", "20270805"),
            ("2027-08-05T20:00:00-04:00", "20270805"),
            ("2027-08-05T20:29:59-04:00", "20270805"),
            ("2027-08-05T20:30:00-04:00", "20270806"),
            ("2027-08-06T00:01:00-04:00", "20270806"),
        ] {
            assert_eq!(
                intent_order_date(stamp, "us", "kiwoom"),
                date,
                "kiwoom {stamp}"
            );
            let mut fill = intent("12345");
            fill.provider = "kiwoom".into();
            fill.stock_code = "AAPL".into();
            fill.timestamp = stamp.into();
            fill.order_id = None;
            fill.reconciliation_status = Some("submission_unknown".into());
            let order = GatewayOrderHistoryOrder {
                order_no: "141".into(),
                stock_code: "AAPL".into(),
                order_type: "BUY".into(),
                order_date: date.into(),
                order_qty: 5,
                ..Default::default()
            };
            assert_eq!(
                reconcile_unbound_live_order_intents(
                    std::slice::from_mut(&mut fill),
                    &mut [],
                    &[order.clone()],
                    "us"
                ),
                1,
                "bind {stamp}"
            );
            assert!(matching_order_history(&fill, &[order]).is_some());
        }
        // 다른 브로커는 ET 날짜 그대로다(20:01·20:35 모두 당일).
        for provider in ["ls", "kis", "toss"] {
            for at in [
                "2026-10-20T20:01:00-04:00",
                "2026-10-20T20:35:00-04:00",
                "2026-12-07T20:01:00-05:00",
                "2026-12-07T20:35:00-05:00",
            ] {
                let want = at[..10].replace('-', "");
                assert_eq!(intent_order_date(at, "us", provider), want, "{provider} {at}");
            }
        }
        assert!(order_identity("", "141", "AAPL").is_none());
    }


    // AU-W-COST-F3: a settled per-order cost replaces the estimate (no double
    // count); a cycle that cannot resolve costs keeps the recorded amount.
    #[test]
    fn settled_cost_replaces_estimate_and_unresolved_cycle_keeps_recorded() {
        let mut fill = intent("12345");
        fill.side = "SELL".into();
        let mut order = GatewayOrderHistoryOrder {
            order_no: "1001".into(),
            stock_code: "005930".into(),
            order_date: "20260825".into(),
            order_qty: 5,
            filled_qty: 5,
            avg_price: 70000,
            total_filled_amount: 350_000,
            ..Default::default()
        };
        let estimate = super::super::cost_schedule::JobCostPolicy::explicit(0.015, 0.2, 0.0);
        reconcile_live_fill_records(std::slice::from_mut(&mut fill), std::slice::from_ref(&order), &estimate);
        assert_eq!((fill.fee_amount, fill.tax_amount, fill.amount), (Some(52), Some(700), 350_752));
        order.fee_amount = Some(50);
        order.tax_amount = Some(700);
        reconcile_live_fill_records(std::slice::from_mut(&mut fill), std::slice::from_ref(&order), &estimate);
        assert_eq!((fill.fee_amount, fill.tax_amount, fill.amount), (Some(50), Some(700), 350_750));
        assert_eq!(fill.note.as_deref(), Some("증권사 정산 비용"));
        order.fee_amount = None;
        order.tax_amount = None;
        let unread = super::super::cost_schedule::JobCostPolicy::default();
        reconcile_live_fill_records(std::slice::from_mut(&mut fill), std::slice::from_ref(&order), &unread);
        assert_eq!((fill.fee_amount, fill.tax_amount), (Some(50), Some(700)));
        // F4: a later cycle with a readable schedule (no settlement in the
        // history row) keeps the settled amounts; no estimate is put back.
        reconcile_live_fill_records(std::slice::from_mut(&mut fill), std::slice::from_ref(&order), &estimate);
        assert_eq!((fill.fee_amount, fill.tax_amount, fill.cost_settled), (Some(50), Some(700), true));
        assert_eq!(fill.note.as_deref(), Some("증권사 정산 비용"));
    }

    // WTS #33: a fill reconciled after a rate revision uses the trade-date
    // rate, and the trade-date estimate survives a late broker settlement.
    #[test]
    fn wts33_late_settlement_keeps_the_fill_date_estimate() {
        let response: super::super::cost_schedule::OrderScheduleResponse = serde_json::from_value(serde_json::json!({"data":{"items":[
            {"symbol":"005930","status":"classified","instrument_type":"stock",
             "schedule":{"commission":{"KRX":{"status":"resolved","charge":{"notional_rate":"0.0005","rounding_mode":"down","rounding_increment":"1","calculation_order":["rate","round"]}}},"sell_status":"available","sell_charges":[]},
             "schedules_by_date":{"20261015":{"commission":{"KRX":{"status":"resolved","charge":{"notional_rate":"0.0003","rounding_mode":"down","rounding_increment":"1","calculation_order":["rate","round"]}}},"sell_status":"available","sell_charges":[]}}}
        ]}})).unwrap();
        let policy = super::super::cost_schedule::JobCostPolicy::scheduled_for_test(Some(false), Some("KRX"), response);
        let mut fill = intent("12345");
        fill.timestamp = "2026-10-15T09:00:00+09:00".into();
        let mut order = GatewayOrderHistoryOrder {
            order_no: "1001".into(),
            stock_code: "005930".into(),
            order_date: "20261015".into(),
            order_qty: 5,
            filled_qty: 5,
            avg_price: 100_000,
            total_filled_amount: 500_000,
            ..Default::default()
        };
        reconcile_live_fill_records(std::slice::from_mut(&mut fill), std::slice::from_ref(&order), &policy);
        // 0.03% (the fill-date rate), not 0.05% (today's rate).
        assert_eq!(fill.fee_amount, Some(150));
        assert_eq!(fill.estimated_fee_amount, Some(150));
        assert!(!fill.cost_settled);
        order.fee_amount = Some(140);
        order.tax_amount = Some(0);
        reconcile_live_fill_records(std::slice::from_mut(&mut fill), std::slice::from_ref(&order), &policy);
        assert_eq!(fill.fee_amount, Some(140)); // settled stands
        assert_eq!(fill.estimated_fee_amount, Some(150)); // estimate kept for comparison
        assert!(fill.cost_settled);
    }

    // WTS #33: a partial estimate (5 shares) must not survive as a fake
    // comparison when 10 shares are filled and settled in the same cycle.
    #[test]
    fn wts33_full_settlement_rebuilds_a_partial_estimate() {
        let response: super::super::cost_schedule::OrderScheduleResponse = serde_json::from_value(serde_json::json!({"data":{"items":[
            {"symbol":"005930","status":"classified","instrument_type":"stock",
             "schedule":{"commission":{"KRX":{"status":"resolved","charge":{"notional_rate":"0.001","rounding_mode":"down","rounding_increment":"1","calculation_order":["rate","round"]}}},"sell_status":"available","sell_charges":[]}}
        ]}})).unwrap();
        let policy = super::super::cost_schedule::JobCostPolicy::scheduled_for_test(Some(false), Some("KRX"), response);
        let mut fill = intent("12345");
        fill.quantity = 0;
        fill.submitted_quantity = Some(10);
        fill.timestamp = "2026-08-25T09:00:00+09:00".into();
        let mut order = GatewayOrderHistoryOrder {
            order_no: "1001".into(),
            stock_code: "005930".into(),
            order_date: "20260825".into(),
            order_qty: 10,
            filled_qty: 5,
            avg_price: 10_000,
            total_filled_amount: 50_000,
            ..Default::default()
        };
        reconcile_live_fill_records(std::slice::from_mut(&mut fill), std::slice::from_ref(&order), &policy);
        assert_eq!((fill.quantity, fill.estimated_fee_amount), (5, Some(50)));
        order.filled_qty = 10;
        order.total_filled_amount = 100_000;
        order.fee_amount = Some(100);
        order.tax_amount = Some(0);
        reconcile_live_fill_records(std::slice::from_mut(&mut fill), std::slice::from_ref(&order), &policy);
        assert_eq!(
            (fill.quantity, fill.fee_amount, fill.estimated_fee_amount, fill.cost_settled),
            (10, Some(100), Some(100), true)
        );
    }

    fn intent(account: &str) -> WatchBotFill {
        WatchBotFill {
            id: "intent-1".to_string(),
            timestamp: "2026-08-25T09:00:00+09:00".to_string(),
            stock_code: "005930".to_string(),
            side: "BUY".to_string(),
            provider: "kis".to_string(),
            profile: "prod".to_string(),
            account: normalize_account_scope(account),
            client_intent_id: Some("intent-1".to_string()),
            order_id: Some("1001".to_string()),
            submitted_quantity: Some(5),
            remaining_quantity: Some(5),
            reconciliation_status: Some("submitted".to_string()),
            ..WatchBotFill::default()
        }
    }

    fn fill_event(
        account: &str,
        fill_id: &str,
        quantity: u64,
        price: f64,
    ) -> super::super::WatchBotRuntimeEventEnvelope {
        super::super::WatchBotRuntimeEventEnvelope {
            kind: "order_fill".to_string(),
            provider: "kis".to_string(),
            profile: "prod".to_string(),
            account: account.to_string(),
            market: "kr".to_string(),
            symbol: "005930".to_string(),
            order_id: Some("1001".to_string()),
            fill_id: Some(fill_id.to_string()),
            side: Some("BUY".to_string()),
            fill_qty: Some(quantity),
            fill_price: Some(price),
            event_at: "2026-08-25T09:01:00+09:00".to_string(),
            received_at: "2026-08-25T09:01:01+09:00".to_string(),
            source: "kis-h0stcni0".to_string(),
            ..super::super::WatchBotRuntimeEventEnvelope::default()
        }
    }

    fn costs() -> super::super::cost_schedule::JobCostPolicy {
        super::super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0)
    }

    #[test]
    fn swp4f3_us_late_fill_uses_et_date_and_empty_market_is_rejected_at_ingress() {
        for at in ["2026-10-20T20:05:00-04:00", "2026-10-20T23:59:00-04:00"] {
            let mut fill = intent("12345");
            fill.stock_code = "AAPL".into();
            fill.timestamp = "2026-10-20T20:00:00-04:00".into();
            let mut event = fill_event("12345", "late-fill", 1, 10.0);
            event.symbol = "AAPL".into();
            event.market = "us".into();
            event.event_at = at.into();
            event.received_at = at.into();
            assert_eq!(fill_order_date(&fill), "20261020");
            assert_eq!(intent_order_date(at, "kr", "kis"), "20261021");
            super::super::event_runtime::validate_runtime_event(&event).unwrap();
            assert!(apply_runtime_fill_event(std::slice::from_mut(&mut fill), &event, &costs(), WatchBotMoney::USD).unwrap());
            assert_eq!(fill.quantity, 1);

            event.market.clear();
            let mut job: super::super::WatchBotPersistedJob = serde_json::from_value(
                serde_json::json!({"config":{"id":"us-fill","name":"US fill","strategy_name":"fixture"}}),
            ).unwrap();
            assert!(super::super::event_runtime::accept_runtime_event(&mut job, event).unwrap_err().contains("시장"));
            assert!(job.runtime_events.is_empty());
        }
    }

    // W2: 취소 접수(cancel_pending) 뒤 브로커 대사가 종결을 확정해야 잔량이 0 이 되고
    // 재주문 계획이 열린다. 아직 미종결로 보이면 취소 상태를 유지한다.
    #[test]
    fn w2_cancel_pending_waits_for_broker_terminal_then_opens_replace_plan() {
        let mut fill = intent("12345");
        fill.submitted_quantity = Some(10);
        fill.remaining_quantity = Some(10);
        fill.reconciliation_status = Some("cancel_pending".into());
        fill.pending_replace_after_cancel = true;
        fill.signal_key = Some("sig".into());
        let mut order = GatewayOrderHistoryOrder {
            order_no: "1001".into(),
            stock_code: "005930".into(),
            order_date: "20260825".into(),
            order_qty: 10,
            filled_qty: 4,
            unfilled_qty: 6,
            avg_price: 70_000,
            total_filled_amount: 280_000,
            ..Default::default()
        };
        let mut fills = vec![fill];
        let mut plans = Vec::new();
        reconcile_live_fill_records(&mut fills, std::slice::from_ref(&order), &costs());
        super::super::execution_policy::finalize_cancelled_replace_plans(&mut fills, &mut plans);
        assert_eq!(fills[0].reconciliation_status.as_deref(), Some("cancel_pending"));
        assert!(plans.is_empty());
        order.cancelled = true;
        reconcile_live_fill_records(&mut fills, std::slice::from_ref(&order), &costs());
        assert_eq!(fills[0].reconciliation_status.as_deref(), Some("partial_cancelled"));
        assert_eq!(fills[0].remaining_quantity, Some(0));
        super::super::execution_policy::finalize_cancelled_replace_plans(&mut fills, &mut plans);
        assert_eq!(plans.len(), 1);
        assert_eq!(plans[0].remaining_quantity, 6);
    }

    #[test]
    fn swp4f3_domestic_fill_keeps_kst_order_date() {
        let mut fill = intent("12345");
        let event = fill_event("12345", "kr-fill", 1, 70_000.0);
        super::super::event_runtime::validate_runtime_event(&event).unwrap();
        assert_eq!(fill_order_date(&fill), "20260825");
        assert!(apply_runtime_fill_event(std::slice::from_mut(&mut fill), &event, &costs(), WatchBotMoney::KRW).unwrap());
        assert_eq!(fill.quantity, 1);
        assert_eq!(fill.price, 70_000);
    }

    #[test]
    fn runtime_fill_requires_exact_account_and_applies_incremental_partials() {
        let mut fills = vec![intent("123-45")];
        let wrong = fill_event("99999", "f0", 1, 70_000.0);
        assert!(
            apply_runtime_fill_event(&mut fills, &wrong, &costs(), WatchBotMoney::KRW).is_err()
        );
        assert_eq!(fills[0].quantity, 0);

        apply_runtime_fill_event(
            &mut fills,
            &fill_event("12345", "f1", 2, 70_000.0),
            &costs(),
            WatchBotMoney::KRW,
        )
        .unwrap();
        assert_eq!(fills[0].quantity, 2);
        assert_eq!(fills[0].remaining_quantity, Some(3));
        assert_eq!(fills[0].reconciliation_status.as_deref(), Some("partial"));

        apply_runtime_fill_event(
            &mut fills,
            &fill_event("123-45", "f2", 3, 72_000.0),
            &costs(),
            WatchBotMoney::KRW,
        )
        .unwrap();
        assert_eq!(fills[0].quantity, 5);
        assert_eq!(fills[0].price, 71_200);
        assert_eq!(fills[0].remaining_quantity, Some(0));
        assert_eq!(fills[0].reconciliation_status.as_deref(), Some("filled"));
    }

    #[test]
    fn restart_reconciliation_binds_only_one_unclaimed_exact_candidate() {
        let mut unbound = intent("12345");
        unbound.order_id = None;
        unbound.reconciliation_status = Some("submission_unknown".to_string());
        let exact = GatewayOrderHistoryOrder {
            order_no: "2001".to_string(),
            stock_code: "005930".to_string(),
            order_type: "BUY".to_string(),
            order_qty: 5,
            order_date: "20260825".to_string(),
            ..GatewayOrderHistoryOrder::default()
        };
        let mut fills = vec![unbound.clone()];
        assert_eq!(
            reconcile_unbound_live_order_intents(&mut fills, &mut [], std::slice::from_ref(&exact), "kr"),
            1
        );
        assert_eq!(fills[0].order_id.as_deref(), Some("2001"));

        let mut ambiguous = vec![unbound];
        let mut second = exact.clone();
        second.order_no = "2002".to_string();
        assert_eq!(
            reconcile_unbound_live_order_intents(&mut ambiguous, &mut [], &[exact, second], "kr"),
            0
        );
        assert!(ambiguous[0].order_id.is_none());
        assert!(has_unresolved_live_order_intent(&ambiguous));
    }

    #[test]
    fn cumulative_rest_cursor_subtracts_newer_native_progress_and_then_noops() {
        let mut fills = vec![intent("12345")];
        apply_runtime_fill_event(
            &mut fills,
            &fill_event("12345", "native-1", 2, 70_000.0),
            &costs(),
            WatchBotMoney::KRW,
        )
        .unwrap();

        let mut cursor = fill_event("12345", "rest:1001:5", 5, 71_000.0);
        cursor.source = "broker-fill-kis-reconcile".to_string();
        cursor.data.insert(
            "cumulative_filled_qty".to_string(),
            serde_json::Value::from(5),
        );
        cursor.data.insert(
            "cumulative_filled_amount".to_string(),
            serde_json::Value::from(355_000),
        );
        assert!(
            apply_runtime_fill_event(&mut fills, &cursor, &costs(), WatchBotMoney::KRW).unwrap()
        );
        assert_eq!(fills[0].quantity, 5);
        assert_eq!(fills[0].price, 71_000);
        assert!(
            !apply_runtime_fill_event(&mut fills, &cursor, &costs(), WatchBotMoney::KRW).unwrap()
        );
        assert_eq!(fills[0].quantity, 5);
    }

    #[test]
    fn partial_sell_derives_close_only_on_the_final_increment() {
        let mut buy = intent("12345");
        buy.quantity = 5;
        buy.remaining_quantity = Some(0);
        buy.reconciliation_status = Some("filled".to_string());

        let mut sell = intent("12345");
        sell.id = "intent-sell".to_string();
        sell.client_intent_id = Some("intent-sell".to_string());
        sell.order_id = Some("2002".to_string());
        sell.side = "SELL".to_string();
        sell.timestamp = "2026-08-25T09:05:00+09:00".to_string();
        let mut fills = vec![buy, sell];

        let mut first = fill_event("12345", "sell-1", 2, 72_000.0);
        first.order_id = Some("2002".to_string());
        first.side = Some("SELL".to_string());
        let before_first = live_strategy_quantity_for_symbol(&fills, "005930");
        assert!(
            apply_runtime_fill_event(&mut fills, &first, &costs(), WatchBotMoney::KRW).unwrap()
        );
        let after_first = live_strategy_quantity_for_symbol(&fills, "005930");
        assert_eq!((before_first, after_first), (5, 3));
        assert!(super::super::event_runtime::derive_position_closed_event(
            &first,
            before_first,
            after_first,
        )
        .unwrap()
        .is_none());

        let mut last = fill_event("12345", "sell-2", 3, 73_000.0);
        last.order_id = Some("2002".to_string());
        last.side = Some("SELL".to_string());
        let before_last = live_strategy_quantity_for_symbol(&fills, "005930");
        assert!(apply_runtime_fill_event(&mut fills, &last, &costs(), WatchBotMoney::KRW).unwrap());
        let after_last = live_strategy_quantity_for_symbol(&fills, "005930");
        assert_eq!((before_last, after_last), (3, 0));
        assert!(super::super::event_runtime::derive_position_closed_event(
            &last,
            before_last,
            after_last,
        )
        .unwrap()
        .is_some());
    }
}
