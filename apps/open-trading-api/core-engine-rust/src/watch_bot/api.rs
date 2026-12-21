use std::collections::BTreeMap;

use axum::http::StatusCode;
use chrono::{DateTime, Duration, Utc};
use serde_json::Value;
use sha2::{Digest, Sha256};

use super::analytics::{
    aggregate_workspace_equity_tail, merge_distinct_account_snapshot, merge_workspace_performance,
};
use super::helpers::normalize_hhmm_value;
use super::lifecycle::{new_event, push_event};
use super::sizing::normalize_position_limit_basis;
use super::workspace::{
    job_summary, merge_stock_runtime_rows, new_job_id, normalize_mode_str,
    normalize_watch_stocks_with_defaults, normalize_workspace_kind,
};
use super::{
    default_buy_sizing_basis, default_execution_profile, default_execution_provider,
    default_paper_starting_cash, default_position_limit_basis, default_quantity_per_trade,
    default_sell_sizing_basis, default_signal_timeframe, default_strategy_kind, default_true,
    UpsertWatchBotJobRequest, WatchBotAccountSnapshot, WatchBotCreateIntentRecord,
    WatchBotDashboardResponse, WatchBotDashboardStockRow, WatchBotJobConfig, WatchBotJobRuntime,
    WatchBotMoney, WatchBotOrderTimelineEntry, WatchBotOwnershipLedger,
    WatchBotPerformanceSummary, WatchBotPersistedJob, WatchBotPortfolioAccount,
    WatchBotPortfolioPosition, WatchBotRiskPolicy, WatchBotStock, WatchBotStockDetailResponse,
    WatchBotWorkspaceFile, WatchBotWorkspaceSettingsResponse, DEFAULT_COOLDOWN_SECONDS,
    DEFAULT_INTERVAL_SECONDS, MIN_INTERVAL_SECONDS, WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
};

pub(super) const CREATE_INTENT_MAX_ID_CHARS: usize = 128;
pub(super) const CREATE_INTENT_TTL_HOURS: i64 = 24;
pub(super) const CLIENT_REQUEST_ID_INVALID_ERR: &str =
    "생성 요청 식별자는 1자 이상 128자 이하여야 합니다";
pub(super) const CLIENT_REQUEST_ID_CONFLICT_ERR: &str =
    "같은 생성 요청 식별자가 다른 작업 설정으로 이미 사용되었습니다";
pub(super) const CLIENT_REQUEST_ID_DELETED_ERR: &str =
    "같은 생성 요청 식별자로 만들었던 작업이 이미 삭제되어 다시 만들 수 없습니다";

/// Single source of truth for the per-job stock cap (user decision 4).
pub const MAX_WATCH_BOT_STOCKS_PER_JOB: usize = 50;

pub(super) fn validate_stock_cap(count: usize) -> Result<(), String> {
    if count > MAX_WATCH_BOT_STOCKS_PER_JOB {
        return Err(format!(
            "{STOCK_CAP_ERR_PREFIX} {MAX_WATCH_BOT_STOCKS_PER_JOB}종목까지 넣을 수 있습니다. 현재 {count}종목이라 저장·시작할 수 없습니다. 종목을 줄이거나 작업을 나눠 주세요."
        ));
    }
    Ok(())
}

/// Fail closed on stocks whose listing venue is not confirmed; an unconfirmed
/// listing would otherwise poison the realtime demand file as unavailable.
pub(super) fn validate_confirmed_listings(stocks: &[WatchBotStock]) -> Result<(), String> {
    let kr = !super::resolve_job_money(stocks)?.is_us();
    for stock in stocks {
        if super::realtime_demand::confirmed_listing(&stock.exchange, &stock.exchange_name, kr).is_none() {
            return Err(format!(
                "{UNCONFIRMED_LISTING_ERR_PREFIX} {} 종목의 상장 거래소를 확인할 수 없어 활성화할 수 없습니다. 거래소를 지정해 주세요.",
                stock.code
            ));
        }
    }
    Ok(())
}

const STOCK_CAP_ERR_PREFIX: &str = "작업당 최대";
const UNCONFIRMED_LISTING_ERR_PREFIX: &str = "상장 미확인:";
const MIN_CASH_RESERVE_ERR_PREFIX: &str = "최소 현금 유보";
const PORTFOLIO_RISK_OVERLAY_ERR_PREFIX: &str = "risk.";

pub(crate) fn upsert_error_http_status(message: &str) -> Option<StatusCode> {
    if message.starts_with(STOCK_CAP_ERR_PREFIX)
        || message.starts_with(UNCONFIRMED_LISTING_ERR_PREFIX)
        || message.starts_with(MIN_CASH_RESERVE_ERR_PREFIX)
        || (message.starts_with(PORTFOLIO_RISK_OVERLAY_ERR_PREFIX) && message.contains("포트폴리오 위험 한도"))
        || message.contains("미장 일봉 신호 시점") || message == CLIENT_REQUEST_ID_INVALID_ERR {
        Some(StatusCode::BAD_REQUEST)
    } else if message == CLIENT_REQUEST_ID_CONFLICT_ERR || message == CLIENT_REQUEST_ID_DELETED_ERR
    {
        Some(StatusCode::CONFLICT)
    } else {
        None
    }
}

pub(super) fn is_create_intent_active(
    record: &WatchBotCreateIntentRecord,
    now_utc: DateTime<Utc>,
) -> bool {
    let Ok(created_at) = DateTime::parse_from_rfc3339(&record.created_at) else {
        return false;
    };
    now_utc.signed_duration_since(created_at.with_timezone(&Utc))
        < Duration::hours(CREATE_INTENT_TTL_HOURS)
}

pub(super) fn prune_expired_create_intents(
    intents: &mut Vec<WatchBotCreateIntentRecord>,
    now_utc: DateTime<Utc>,
) {
    intents.retain(|record| is_create_intent_active(record, now_utc));
}

pub(super) fn upsert_request_digest(
    request: &UpsertWatchBotJobRequest,
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
) -> Result<String, String> {
    let mut canonical = request.clone();
    canonical.user_id = user_id.to_string();
    canonical.mode = mode.to_string();
    canonical.workspace_kind = workspace_kind.to_string();
    canonical.id.clear();
    canonical.name = canonical.name.trim().to_string();
    canonical.strategy_id = canonical.strategy_id.trim().to_string();
    canonical.strategy_name = canonical.strategy_name.trim().to_string();
    canonical.strategy_kind = canonical.strategy_kind.trim().to_string();
    canonical.client_request_id = None;
    canonical.live_confirmed = false;
    if canonical.block_buy_on_vi.is_none() {
        canonical.block_buy_on_vi = canonical.block_buy_on_market_halt;
    }
    let mut value =
        serde_json::to_value(&canonical).map_err(|error| format!("요청 정규화 실패: {error}"))?;
    if let Some(object) = value.as_object_mut() {
        object.remove("client_request_id");
        object.remove("live_confirmed");
    }
    let bytes =
        serde_jcs::to_vec(&value).map_err(|error| format!("요청 다이제스트 계산 실패: {error}"))?;
    Ok(hex::encode(Sha256::digest(bytes)))
}

pub(super) fn normalize_execution_provider(value: &str) -> String {
    match value.trim().to_ascii_lowercase().as_str() {
        "kis" => "kis".to_string(),
        "kiwoom" => "kiwoom".to_string(),
        "ls" => "ls".to_string(),
        "toss" | "tossinvest" => "toss".to_string(),
        _ => String::new(),
    }
}

fn normalize_buy_sizing_basis(value: &str) -> String {
    if value.eq_ignore_ascii_case("available_cash_pct") {
        "available_cash_pct".to_string()
    } else if value.eq_ignore_ascii_case("risk_per_trade_pct") {
        "risk_per_trade_pct".to_string()
    } else {
        "fixed_quantity".to_string()
    }
}

fn normalize_sell_sizing_basis(value: &str) -> String {
    if value.eq_ignore_ascii_case("fixed_quantity") {
        "fixed_quantity".to_string()
    } else if value.eq_ignore_ascii_case("holding_pct") {
        "holding_pct".to_string()
    } else {
        "full".to_string()
    }
}

pub(super) fn normalize_execution_profile(value: &str) -> String {
    if value.trim().eq_ignore_ascii_case("paper") || value.trim().eq_ignore_ascii_case("vps") {
        "paper".to_string()
    } else {
        "prod".to_string()
    }
}

pub(super) fn workspace_execution_profile(workspace_kind: &str) -> String {
    if normalize_workspace_kind(workspace_kind) == WATCH_BOT_WORKSPACE_KIND_DRY_RUN {
        "paper".to_string()
    } else {
        "prod".to_string()
    }
}

fn normalize_market_session(
    value: Option<&str>,
    money: WatchBotMoney,
) -> Result<Option<String>, String> {
    let Some(value) = value.map(str::trim).filter(|value| !value.is_empty()) else {
        return Err(
            "대상 세션을 선택해야 합니다"
                .to_string(),
        );
    };
    let normalized = if money.is_us() {
        match value.to_ascii_lowercase().as_str() {
            "daytime" => "daytime",
            "premarket" => "premarket",
            "regular" => "regular",
            "after" => "after",
            _ => {
                return Err("미장 대상 세션을 다시 선택해야 합니다".to_string())
            }
        }
    } else {
        match value.to_ascii_uppercase().as_str() {
            "J" => "J",
            "NX" => "NX",
            "UN" => "UN",
            _ => {
                return Err("국장 대상 세션을 다시 선택해야 합니다".to_string())
            }
        }
    };
    Ok(Some(normalized.to_string()))
}

pub(super) fn build_dashboard_response(
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    workspace: &WatchBotWorkspaceFile,
) -> WatchBotDashboardResponse {
    let mut jobs = Vec::new();
    let mut stocks = Vec::new();
    let mut workspace_account = WatchBotAccountSnapshot::default();
    let mut workspace_performance = WatchBotPerformanceSummary::default();
    let mut job_curves = Vec::new();
    let mut aggregate_domain: Option<(String, u64)> = None;
    let mut mixed_currency = false;
    let mut accounts_by_key = BTreeMap::<String, WatchBotPortfolioAccount>::new();
    let mut positions_by_key = BTreeMap::<String, WatchBotPortfolioPosition>::new();
    for job in &workspace.jobs {
        let summary = job_summary(job);
        let domain = (summary.currency.clone(), summary.money_scale.max(1));
        if let Some(current) = &aggregate_domain {
            if current != &domain {
                mixed_currency = true;
            }
        } else {
            aggregate_domain = Some(domain);
        }
        let account_scope = if job.config.dry_run {
            format!("virtual:{}", job.config.id)
        } else {
            format!(
                "{}:{}:{}",
                job.config.execution_provider, job.config.execution_profile, "profile"
            )
        };
        let stale_after_seconds = job.config.interval_seconds.saturating_mul(3).max(300) as i64;
        let stale = job
            .account
            .updated_at
            .as_deref()
            .and_then(|value| chrono::DateTime::parse_from_rfc3339(value).ok())
            .map(|updated| {
                chrono::Utc::now().signed_duration_since(updated.with_timezone(&chrono::Utc))
                    > chrono::Duration::seconds(stale_after_seconds)
            })
            .unwrap_or(true);
        let portfolio_account = WatchBotPortfolioAccount {
            key: account_scope.clone(),
            provider: if job.config.dry_run {
                "virtual".to_string()
            } else {
                job.config.execution_provider.clone()
            },
            profile: job.config.execution_profile.clone(),
            account: if job.config.dry_run {
                job.config.id.clone()
            } else {
                "profile".to_string()
            },
            currency: summary.currency.clone(),
            money_scale: summary.money_scale,
            stale,
            snapshot: job.account.clone(),
        };
        let replace_account = accounts_by_key.get(&account_scope).is_some_and(|existing| {
            let observed_at = |snapshot: &WatchBotAccountSnapshot| snapshot.updated_at.as_deref()
                .and_then(|value| chrono::DateTime::parse_from_rfc3339(value).ok());
            let previous = observed_at(&existing.snapshot);
            let incoming = observed_at(&portfolio_account.snapshot);
            incoming > previous || (incoming == previous
                && portfolio_account.snapshot.source == "unavailable")
        });
        if !accounts_by_key.contains_key(&account_scope) || replace_account {
            accounts_by_key.insert(account_scope.clone(), portfolio_account);
        }
        for position in &job.account_positions {
            let key = format!(
                "{}:{}",
                account_scope,
                position.stock_code.trim().to_ascii_uppercase()
            );
            let candidate = WatchBotPortfolioPosition {
                key: key.clone(),
                provider: if job.config.dry_run {
                    "virtual".to_string()
                } else {
                    job.config.execution_provider.clone()
                },
                profile: job.config.execution_profile.clone(),
                account: if job.config.dry_run {
                    job.config.id.clone()
                } else {
                    "profile".to_string()
                },
                currency: summary.currency.clone(),
                money_scale: summary.money_scale,
                stock_code: position.stock_code.clone(),
                stock_name: position.stock_name.clone(),
                quantity: position.quantity,
                avg_price: position.avg_price,
                current_price: position.current_price,
                eval_amount: position.eval_amount,
                stale,
                observed_at: job.account.updated_at.clone(),
            };
            let replace = positions_by_key
                .get(&key)
                .and_then(|existing| existing.observed_at.as_deref())
                < candidate.observed_at.as_deref();
            if !positions_by_key.contains_key(&key) || replace {
                positions_by_key.insert(key, candidate);
            }
        }
        jobs.push(summary);
        for stock in &job.stocks {
            let money =
                super::resolve_job_money(&job.config.stocks).unwrap_or(super::WatchBotMoney::KRW);
            stocks.push(WatchBotDashboardStockRow {
                currency: if job.currency.trim().is_empty() {
                    money.currency.to_string()
                } else {
                    job.currency.clone()
                },
                money_scale: if job.currency.trim().is_empty() {
                    money.scale
                } else {
                    job.money_scale.max(1)
                },
                job_id: job.config.id.clone(),
                job_name: job.config.name.clone(),
                code: stock.code.clone(),
                name: stock.name.clone(),
                last_signal_action: stock.last_signal_action.clone(),
                last_signal_reason: stock.last_signal_reason.clone(),
                last_signal_strength: stock.last_signal_strength,
                last_signal_at: stock.last_signal_at.clone(),
                strategy_unrealized_pnl: stock.strategy_unrealized_pnl,
                last_price: stock.last_price,
                holding_qty: stock.holding_qty,
                strategy_qty: stock.strategy_qty,
                pending_qty: stock.pending_qty,
                last_order_status: stock.last_order_status.clone(),
                last_order_at: stock.last_order_at.clone(),
                strategy_peak_price: stock.strategy_peak_price,
                strategy_trough_price: stock.strategy_trough_price,
                trailing_active: stock.trailing_active,
                trailing_reference_price: stock.trailing_reference_price,
                current_regime: stock.current_regime.clone(),
                current_regime_score: stock.current_regime_score,
                opening_range_high: stock.opening_range_high,
                opening_range_low: stock.opening_range_low,
            });
        }
    }
    let (currency, money_scale) = aggregate_domain.unwrap_or_else(|| ("KRW".to_string(), 1));
    let account_sources = accounts_by_key.into_values().collect::<Vec<_>>();
    let portfolio_positions = positions_by_key.into_values().collect::<Vec<_>>();
    let equity_tail = if mixed_currency {
        workspace_account.note = Some(
            "KRW와 USD 잡이 함께 있어 워크스페이스 금액 합계를 계산하지 않았습니다.".to_string(),
        );
        Vec::new()
    } else {
        for account in &account_sources {
            merge_distinct_account_snapshot(&mut workspace_account, &account.snapshot);
        }
        for job in &workspace.jobs {
            merge_workspace_performance(&mut workspace_performance, &job.performance);
            job_curves.push((job.equity_curve.as_slice(), job.performance.initial_capital));
        }
        aggregate_workspace_equity_tail(&job_curves)
    };
    WatchBotDashboardResponse {
        user_id: user_id.to_string(),
        mode: normalize_mode_str(mode),
        workspace_kind: normalize_workspace_kind(workspace_kind),
        currency: if mixed_currency {
            "MIXED".to_string()
        } else {
            currency
        },
        money_scale: if mixed_currency { 1 } else { money_scale },
        kill_switch: workspace.kill_switch,
        settings: workspace.settings.clone(),
        account: workspace_account,
        account_sources,
        portfolio_positions,
        performance: workspace_performance,
        equity_tail,
        jobs,
        stocks,
        recent_events: super::notifier::recent_events(workspace),
    }
}

pub(super) fn build_settings_response(
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    settings: super::WatchBotWorkspaceSettings,
) -> WatchBotWorkspaceSettingsResponse {
    WatchBotWorkspaceSettingsResponse {
        user_id: user_id.to_string(),
        mode: normalize_mode_str(mode),
        workspace_kind: normalize_workspace_kind(workspace_kind),
        settings,
    }
}

pub(super) fn build_stock_detail_response(
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    job: WatchBotPersistedJob,
    stock_code: &str,
) -> Option<WatchBotStockDetailResponse> {
    let money = super::resolve_job_money(&job.config.stocks).unwrap_or(super::WatchBotMoney::KRW);
    let stock = job
        .stocks
        .iter()
        .find(|stock| stock.code.eq_ignore_ascii_case(stock_code))?
        .clone();
    let events: Vec<_> = job
        .events
        .iter()
        .filter(|event| {
            event
                .stock_code
                .as_ref()
                .map(|code| code.eq_ignore_ascii_case(stock_code))
                .unwrap_or(false)
        })
        .cloned()
        .collect();
    let fills: Vec<_> = job
        .fills
        .iter()
        .filter(|fill| fill.stock_code.eq_ignore_ascii_case(stock_code))
        .cloned()
        .collect();
    let ownership_issues = super::ownership::ownership_issue_summaries(&job)
        .into_iter()
        .filter(|issue| issue.stock_code.eq_ignore_ascii_case(stock_code))
        .collect();
    let ownership_adjustment_history = super::ownership::ownership_adjustment_history(&job)
        .into_iter()
        .filter(|adjustment| adjustment.stock_code.eq_ignore_ascii_case(stock_code))
        .collect();
    let mut journal_entries: Vec<_> = job
        .journal_entries
        .iter()
        .filter(|entry| entry.stock_code.eq_ignore_ascii_case(stock_code))
        .cloned()
        .collect();
    journal_entries.sort_by(|left, right| {
        right
            .updated_at
            .cmp(&left.updated_at)
            .then_with(|| left.id.cmp(&right.id))
    });
    let mut order_timeline = Vec::new();
    for fill in &fills {
        let intent_id = fill.client_intent_id.clone();
        if intent_id.is_some() {
            order_timeline.push(WatchBotOrderTimelineEntry {
                id: format!("{}:intent", fill.id),
                timestamp: fill.timestamp.clone(),
                phase: "intent".to_string(),
                status: "intent_persisted".to_string(),
                source: "watch_bot_submission_journal".to_string(),
                side: fill.side.clone(),
                quantity: fill.submitted_quantity.unwrap_or(fill.quantity),
                remaining_quantity: fill.submitted_quantity,
                client_intent_id: intent_id.clone(),
                order_id: None,
                provider: fill.provider.clone(),
                profile: fill.profile.clone(),
                account: fill.account.clone(),
                message: fill.note.clone(),
            });
        }
        if let (Some(order_id), Some(bound_at)) =
            (fill.order_id.clone(), fill.broker_order_bound_at.clone())
        {
            order_timeline.push(WatchBotOrderTimelineEntry {
                id: format!("{}:submit", fill.id),
                timestamp: bound_at,
                phase: "broker_submit".to_string(),
                status: "submitted".to_string(),
                source: "broker_order_binding".to_string(),
                side: fill.side.clone(),
                quantity: fill.submitted_quantity.unwrap_or(fill.quantity),
                remaining_quantity: fill.submitted_quantity,
                client_intent_id: intent_id.clone(),
                order_id: Some(order_id),
                provider: fill.provider.clone(),
                profile: fill.profile.clone(),
                account: fill.account.clone(),
                message: None,
            });
        }
        if let Some(status) = fill.reconciliation_status.clone() {
            let reconciled_at = fill
                .reconciled_at
                .clone()
                .unwrap_or_else(|| fill.timestamp.clone());
            order_timeline.push(WatchBotOrderTimelineEntry {
                id: format!("{}:reconcile:{}", fill.id, status),
                timestamp: reconciled_at,
                phase: "reconciliation".to_string(),
                status,
                source: "broker_history_or_fill_notice".to_string(),
                side: fill.side.clone(),
                quantity: fill.quantity,
                remaining_quantity: fill.remaining_quantity,
                client_intent_id: intent_id,
                order_id: fill.order_id.clone(),
                provider: fill.provider.clone(),
                profile: fill.profile.clone(),
                account: fill.account.clone(),
                message: fill.note.clone(),
            });
        }
    }
    // Broker events can preserve intermediate partial/cancel/reject states that
    // the aggregate fill row has since advanced past. They are admitted only
    // when their broker order id is owned by one of the filtered fill rows.
    for event in &events {
        let Some(order_id) = event.order_id.as_deref().filter(|id| !id.trim().is_empty()) else {
            continue;
        };
        let Some(fill) = fills.iter().find(|fill| {
            fill.order_id
                .as_deref()
                .is_some_and(|owned| owned.eq_ignore_ascii_case(order_id))
        }) else {
            continue;
        };
        order_timeline.push(WatchBotOrderTimelineEntry {
            id: format!("event:{}", event.id),
            timestamp: event.timestamp.clone(),
            phase: "broker_event".to_string(),
            status: event.kind.clone(),
            source: "watch_bot_event_ledger".to_string(),
            side: event.action.clone().unwrap_or_else(|| fill.side.clone()),
            quantity: fill.quantity,
            remaining_quantity: fill.remaining_quantity,
            client_intent_id: fill.client_intent_id.clone(),
            order_id: Some(order_id.to_string()),
            provider: fill.provider.clone(),
            profile: fill.profile.clone(),
            account: fill.account.clone(),
            message: Some(event.message.clone()),
        });
    }
    order_timeline.sort_by(|left, right| {
        left.timestamp
            .cmp(&right.timestamp)
            .then_with(|| left.id.cmp(&right.id))
    });
    let recent_blocks = job
        .runtime
        .recent_blocks_by_symbol
        .get(&stock.code.trim().to_ascii_uppercase())
        .cloned()
        .unwrap_or_default();
    Some(WatchBotStockDetailResponse {
        recent_blocks,
        job_last_error: job.runtime.last_error.clone(),
        job_buy_halt: job.runtime.buy_halt.clone(),
        job_last_cycle_metrics: job.runtime.last_cycle_metrics.clone(),
        protective_stop_price: job.config.protective_stop_price,
        protective_take_profit_price: job.config.protective_take_profit_price,
        user_id: user_id.to_string(),
        mode: normalize_mode_str(mode),
        workspace_kind: normalize_workspace_kind(workspace_kind),
        job_id: job.config.id.clone(),
        job_name: job.config.name.clone(),
        strategy_id: job.config.strategy_id.clone(),
        strategy_name: job.config.strategy_name.clone(),
        signal_timeframe: job.config.signal_timeframe.clone(),
        us_daily_signal_timing: job.config.us_daily_signal_timing,
        market_session: job.config.market_session.clone(),
        commission_rate_pct: job.config.commission_rate_pct,
        tax_rate_pct: job.config.tax_rate_pct,
        slippage_rate_pct: job.config.slippage_rate_pct,
        currency: if job.currency.trim().is_empty() {
            money.currency.to_string()
        } else {
            job.currency.clone()
        },
        money_scale: if job.currency.trim().is_empty() {
            money.scale
        } else {
            job.money_scale.max(1)
        },
        stock,
        performance: job.performance.clone(),
        ownership_issues,
        ownership_adjustment_history,
        fills,
        order_timeline,
        journal_entries,
        events,
    })
}

fn normalize_risk_policy(policy: &mut WatchBotRiskPolicy) -> Result<(), String> {
    fn positive_pct(value: Option<f64>) -> Option<f64> {
        value
            .filter(|v| v.is_finite() && *v > 0.0)
            .map(|v| v.clamp(0.1, 100.0))
    }

    policy.research_run_id = policy
        .research_run_id
        .take()
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty());
    policy.research_confidence = policy
        .research_confidence
        .take()
        .map(|value| value.trim().to_ascii_lowercase())
        .filter(|value| matches!(value.as_str(), "low" | "medium" | "high"));
    policy.research_confidence_source = policy
        .research_confidence_source
        .take()
        .map(|value| value.trim().to_ascii_lowercase())
        .filter(|value| matches!(value.as_str(), "model" | "derived_from_rating"));
    policy.research_sizing_multiplier = policy
        .research_sizing_multiplier
        .filter(|value| value.is_finite() && *value > 0.0 && *value <= 1.0);
    let research_fields = [
        policy.research_run_id.is_some(),
        policy.research_confidence.is_some(),
        policy.research_confidence_source.is_some(),
        policy.research_sizing_multiplier.is_some(),
    ];
    if research_fields.iter().any(|present| *present)
        && !research_fields.iter().all(|present| *present)
    {
        return Err("리서치 수량 조정에는 실행 번호·신뢰도·신뢰도 출처·0 초과 1 이하 배수가 모두 필요합니다".to_string());
    }

    policy.regime_source = policy
        .regime_source
        .take()
        .map(|value| value.trim().to_ascii_lowercase())
        .filter(|value| value == "supercycle_score");
    if policy.regime_source.is_some() {
        policy.regime_update_every_bars =
            Some(policy.regime_update_every_bars.unwrap_or(1).clamp(1, 1_000));
        let on = policy
            .regime_bull_on_score
            .filter(|v| v.is_finite())
            .unwrap_or(0.5);
        let off = policy
            .regime_bull_off_score
            .filter(|v| v.is_finite())
            .unwrap_or(0.0);
        if off > on {
            return Err("강세 해제 점수는 강세 진입 점수보다 클 수 없습니다".to_string());
        }
        policy.regime_bull_on_score = Some(on);
        policy.regime_bull_off_score = Some(off);
        for weight in [
            &mut policy.regime_bull_weight,
            &mut policy.regime_bear_weight,
        ] {
            *weight = Some(
                (*weight)
                    .filter(|v| v.is_finite())
                    .unwrap_or(1.0)
                    .clamp(0.0, 1.0),
            );
        }
    } else {
        policy.regime_update_every_bars = None;
        policy.regime_bull_on_score = None;
        policy.regime_bull_off_score = None;
        policy.regime_bull_weight = None;
        policy.regime_bear_weight = None;
    }

    policy.long_term_thesis = policy
        .long_term_thesis
        .take()
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty());
    policy.long_term_target_price = policy
        .long_term_target_price
        .filter(|value| value.is_finite() && *value > 0.0);
    policy.long_term_horizon_date = policy
        .long_term_horizon_date
        .take()
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty());
    if let Some(date) = policy.long_term_horizon_date.as_deref() {
        chrono::NaiveDate::parse_from_str(date, "%Y-%m-%d")
            .map_err(|_| "보유 기한 날짜가 올바르지 않습니다".to_string())?;
    }
    policy.long_term_fundamental_metric = policy
        .long_term_fundamental_metric
        .take()
        .map(|value| value.trim().to_ascii_lowercase())
        .filter(|value| !value.is_empty());
    policy.long_term_fundamental_baseline = policy
        .long_term_fundamental_baseline
        .filter(|value| value.is_finite() && value.abs() > f64::EPSILON);
    policy.long_term_max_deterioration_pct = positive_pct(policy.long_term_max_deterioration_pct);
    policy.expected_dividend_yield_pct = positive_pct(policy.expected_dividend_yield_pct);
    policy.dividend_tax_rate_pct = policy
        .dividend_tax_rate_pct
        .filter(|value| value.is_finite() && *value >= 0.0)
        .map(|value| value.min(100.0));
    let long_term_enabled = policy.long_term_target_price.is_some()
        || policy.long_term_horizon_date.is_some()
        || policy.long_term_fundamental_metric.is_some();
    if long_term_enabled && policy.long_term_thesis.is_none() {
        return Err("장기 보유 관리에는 장기 투자 근거를 입력해야 합니다".to_string());
    }
    if policy.long_term_fundamental_metric.is_some()
        != policy.long_term_fundamental_baseline.is_some()
    {
        return Err(
            "악화 감시 재무지표와 기준값은 함께 입력해야 합니다".to_string(),
        );
    }

    policy.volatility_target_annual_pct = positive_pct(policy.volatility_target_annual_pct);
    if policy.volatility_target_annual_pct.is_some() {
        policy.volatility_lookback_bars = Some(
            policy
                .volatility_lookback_bars
                .unwrap_or(20)
                .clamp(3, 1_000),
        );
        policy.volatility_max_scale = Some(
            policy
                .volatility_max_scale
                .filter(|v| v.is_finite() && *v > 0.0)
                .unwrap_or(1.0)
                .clamp(0.01, 10.0),
        );
    } else {
        policy.volatility_lookback_bars = None;
        policy.volatility_max_scale = None;
    }
    policy.max_account_gross_exposure_pct = positive_pct(policy.max_account_gross_exposure_pct);
    policy.max_account_net_exposure_pct = positive_pct(policy.max_account_net_exposure_pct);
    policy.max_symbol_exposure_pct = positive_pct(policy.max_symbol_exposure_pct);
    policy.max_sector_exposure_pct = positive_pct(policy.max_sector_exposure_pct);
    policy.max_factor_exposure_pct = positive_pct(policy.max_factor_exposure_pct);
    policy.max_pair_correlation = policy
        .max_pair_correlation
        .filter(|v| v.is_finite() && *v >= 0.0 && *v < 1.0);
    if policy.max_pair_correlation.is_some() {
        policy.correlation_lookback_bars = Some(
            policy
                .correlation_lookback_bars
                .unwrap_or(60)
                .clamp(3, 1_000),
        );
    } else {
        policy.correlation_lookback_bars = None;
    }

    let mut classifications = std::collections::BTreeMap::new();
    for (symbol, mut classification) in std::mem::take(&mut policy.classifications) {
        let symbol = symbol.trim().to_uppercase();
        if symbol.is_empty() {
            continue;
        }
        classification.sector = classification
            .sector
            .map(|v| v.trim().to_string())
            .filter(|v| !v.is_empty());
        classification.sector_source = classification
            .sector_source
            .map(|v| v.trim().to_string())
            .filter(|v| !v.is_empty());
        classification.factors = classification
            .factors
            .into_iter()
            .map(|v| v.trim().to_string())
            .filter(|v| !v.is_empty())
            .collect();
        classification.factors.sort();
        classification.factors.dedup();
        classifications.insert(symbol, classification);
    }
    policy.classifications = classifications;

    policy.rejection_rate_limit_pct = positive_pct(policy.rejection_rate_limit_pct);
    if policy.rejection_rate_limit_pct.is_some() {
        let window = policy.rejection_window_orders.unwrap_or(50).clamp(2, 1_000);
        let min_samples = policy.rejection_min_samples.unwrap_or(10).clamp(1, window);
        policy.rejection_window_orders = Some(window);
        policy.rejection_min_samples = Some(min_samples);
    } else {
        policy.rejection_window_orders = None;
        policy.rejection_min_samples = None;
    }

    let classifications_required =
        policy.max_sector_exposure_pct.is_some() || policy.max_factor_exposure_pct.is_some();
    if classifications_required && policy.classifications.is_empty() {
        return Err(
            "업종·요인별 보유 비중 상한에는 종목별 업종·요인 분류와 출처가 필요합니다"
                .to_string(),
        );
    }
    Ok(())
}

pub(super) fn normalize_upsert_request(
    request: &mut UpsertWatchBotJobRequest,
    mode: &str,
    workspace_kind: &str,
) -> Result<(), String> {
    if let Some(raw_client_request_id) = request.client_request_id.as_deref() {
        let trimmed = raw_client_request_id.trim();
        if trimmed.is_empty() || trimmed.chars().count() > CREATE_INTENT_MAX_ID_CHARS {
            return Err(CLIENT_REQUEST_ID_INVALID_ERR.to_string());
        }
        request.client_request_id = Some(trimmed.to_string());
    }
    if request.name.trim().is_empty() {
        return Err("작업 이름을 입력해야 합니다".to_string());
    }
    if request.strategy_name.trim().is_empty() {
        return Err("전략을 선택해야 합니다".to_string());
    }
    if request.strategy_id.trim().is_empty() && request.builder_state.is_none() {
        return Err("전략을 선택해야 합니다".to_string());
    }
    request.position_limit_amount = request.position_limit_amount.filter(|value| *value > 0);
    request.position_limit_ratio_pct = request
        .position_limit_ratio_pct
        .map(|value| value.clamp(0.0, 100.0))
        .filter(|value| *value > 0.0);
    request.stocks = normalize_watch_stocks_with_defaults(
        request.stocks.clone(),
        request.position_limit_amount,
        request.position_limit_ratio_pct,
    );
    if request.stocks.is_empty() {
        return Err("종목을 하나 이상 넣어야 합니다".to_string());
    }
    validate_stock_cap(request.stocks.len())?;
    let money = super::resolve_job_money(&request.stocks)?;
    if request.enabled {
        validate_confirmed_listings(&request.stocks)?;
    }
    request.market_session = normalize_market_session(request.market_session.as_deref(), money)?;
    validate_broker_stop_options(request.broker_stop_slippage_pct, request.broker_stop_trailing_ratchet, request.use_broker_stop)?;
    if request.use_broker_stop {
        let market = if money.is_us() { "us" } else { "kr" };
        if !core_engine_rust::broker_stop_contract::is_supported(&normalize_execution_provider(&request.execution_provider), market) {
            let label = if money.is_us() { "미장" } else { "국장" };
            return Err(format!(
                "이 증권사의 {label} 작업은 브로커 잔류 보호스톱을 지원하지 않습니다. 보호 손절가·보호 익절가만 사용해 주세요."
            ));
        }
        if money.is_us() {
            if let Some(stop_price) = request.protective_stop_price {
                if super::WatchBotMoney::to_ledger_usd4_exact(stop_price).is_none() {
                    return Err(
                        "미장 증권사 손절가는 $0.0001 이상 소수점 4자리 이하의 정확한 값으로 입력해야 합니다."
                            .to_string(),
                    );
                }
            }
        }
    }
    request.interval_seconds = request.interval_seconds.max(MIN_INTERVAL_SECONDS);
    request.quantity_per_trade = request.quantity_per_trade.map(|value| value.max(1));
    request.buy_sizing_basis = request.buy_sizing_basis.as_deref().map(str::trim).filter(|value| !value.is_empty()).map(normalize_buy_sizing_basis);
    request.buy_sizing_value = request.buy_sizing_value.map(|value| value.max(0.0));
    if request.buy_sizing_basis.as_deref() == Some("available_cash_pct") {
        request.buy_sizing_value = request.buy_sizing_value.map(|value| value.clamp(0.0, 100.0));
    }
    if request.buy_sizing_basis.as_deref() == Some("risk_per_trade_pct") {
        // buy_sizing_value carries the per-trade risk budget as a % of equity.
        request.buy_sizing_value = request.buy_sizing_value.map(|value| value.clamp(0.0, 100.0));
        // Missing distance can inherit the effective YAML stop at activation.
        if let Some(stop_pct) = request.risk_stop_loss_pct {
            if !(stop_pct.is_finite() && stop_pct > 0.0) {
                return Err("손절까지 떨어질 비율(%)은 0보다 커야 합니다".into());
            }
            request.risk_stop_loss_pct = Some(stop_pct.clamp(0.01, 100.0));
        }
    } else {
        request.risk_stop_loss_pct = request.risk_stop_loss_pct.map(|value| value.clamp(0.0, 100.0));
    }
    request.sell_sizing_basis = normalize_sell_sizing_basis(&request.sell_sizing_basis);
    request.sell_sizing_value = request.sell_sizing_value.max(0.0);
    if request.sell_sizing_basis == "holding_pct" {
        request.sell_sizing_value = request.sell_sizing_value.clamp(0.0, 100.0);
    }
    request.signal_timeframe = crate::normalize_signal_timeframe(&request.signal_timeframe);
    // D513 — US 일봉 신호 시점. 미지정/빈 문자열은 기본 after_settlement,
    // 알 수 없는 값은 조용히 치환하지 않고 거부한다(fail-closed).
    request.us_daily_signal_timing = Some(
        match request.us_daily_signal_timing.as_deref().map(str::trim) {
            None | Some("") | Some("after_settlement") => "after_settlement",
            Some("at_market_close") => "at_market_close",
            Some(_) => {
                return Err(
                    "미장 일봉 신호 시점은 after_settlement 또는 at_market_close 여야 합니다"
                        .to_string(),
                )
            }
        }
        .to_string(),
    );
    request.position_limit_basis = normalize_position_limit_basis(&request.position_limit_basis);
    // Portfolio circuit breakers (테마 A): keep only positive, sane limits;
    // anything else normalises to None (= disabled) rather than erroring.
    request.daily_loss_limit_pct = request
        .daily_loss_limit_pct
        .filter(|v| v.is_finite() && *v > 0.0)
        .map(|v| v.clamp(0.1, 100.0));
    request.max_drawdown_limit_pct = request
        .max_drawdown_limit_pct
        .filter(|v| v.is_finite() && *v > 0.0)
        .map(|v| v.clamp(0.1, 100.0));
    request.consecutive_loss_limit = request.consecutive_loss_limit.filter(|v| *v > 0);
    request.max_concurrent_positions = request.max_concurrent_positions.filter(|v| *v > 0);
    // R5a: 범위 밖·비유한 값은 조용히 보정하지 않고 거절한다(D540 병합이 이 값을 그대로 쓴다).
    if request
        .min_cash_reserve_pct
        .is_some_and(|v| !(v.is_finite() && (0.0..100.0).contains(&v)))
    {
        return Err(format!(
            "{MIN_CASH_RESERVE_ERR_PREFIX} 비율은 0 이상 100 미만이어야 합니다"
        ));
    }
    if let Some(reason) = request
        .risk
        .as_ref()
        .and_then(crate::graph_runtime::risk_policy::portfolio_overlay_rejection)
    {
        return Err(reason);
    }
    normalize_risk_policy(&mut request.risk_policy)?;
    // Order execution quality (테마 B/B1): normalise the price type to
    // market|limit and bound the marketable-limit slippage cap.
    request.order_price_type = match request.order_price_type.as_deref() {
        Some(value) if value.eq_ignore_ascii_case("limit") => Some("limit".to_string()),
        _ => None, // None = market (default)
    };
    if request.order_price_type.as_deref() == Some("limit") {
        let cap = request
            .limit_slippage_cap_pct
            .filter(|v| v.is_finite() && *v >= 0.0)
            .map(|v| v.clamp(0.0, 10.0))
            .unwrap_or(0.5); // conservative default cap when limit is requested
        request.limit_slippage_cap_pct = Some(cap);
    } else {
        request.limit_slippage_cap_pct = None;
    }
    request.approval_mode = if request.approval_mode.eq_ignore_ascii_case("automatic") {
        "automatic".to_string()
    } else {
        "manual".to_string()
    };
    let policy = &mut request.execution_policy;
    policy.limit_timeout_seconds = policy
        .limit_timeout_seconds
        .map(|value| value.clamp(30, 3_600));
    policy.max_cancel_replace = policy.max_cancel_replace.map(|value| value.min(3));
    policy.partial_fill_policy = match policy.partial_fill_policy.as_deref() {
        Some("keep") => Some("keep".to_string()),
        Some("replace_remaining") => Some("replace_remaining".to_string()),
        Some("cancel_remaining") => Some("cancel_remaining".to_string()),
        _ => None,
    };
    if policy.limit_timeout_seconds.is_some() && policy.partial_fill_policy.is_none() {
        policy.partial_fill_policy = Some("cancel_remaining".to_string());
    }
    policy.slicing_mode = match policy.slicing_mode.as_deref() {
        Some("twap") => Some("twap".to_string()),
        Some("participation") => Some("participation".to_string()),
        _ => None,
    };
    if policy.slicing_mode.is_some() {
        policy.slice_count = Some(policy.slice_count.unwrap_or(2).clamp(2, 20));
        policy.slice_interval_seconds =
            Some(policy.slice_interval_seconds.unwrap_or(60).clamp(30, 3_600));
        policy.max_book_participation_pct = Some(
            policy
                .max_book_participation_pct
                .filter(|value| value.is_finite())
                .unwrap_or(10.0)
                .clamp(0.1, 100.0),
        );
    } else {
        policy.slice_count = None;
        policy.slice_interval_seconds = None;
        policy.max_book_participation_pct = None;
    }
    policy.venue_routing = match policy.venue_routing.as_deref() {
        Some("best_explicit") => Some("best_explicit".to_string()),
        Some("fixed") => Some("fixed".to_string()),
        _ => Some("selected_session".to_string()),
    };
    // AU-W-COST: an empty venue fee stays None (job/official rate), not 0.
    for fee in [&mut policy.krx_fee_bps, &mut policy.nxt_fee_bps] {
        *fee = (*fee).filter(|value| value.is_finite() && *value >= 0.0);
    }
    request.execution_provider = normalize_execution_provider(&request.execution_provider);
    let capabilities = super::execution_policy::execution_capabilities(&request.execution_provider, money);
    capabilities.validate_policy(policy)?;
    capabilities.validate_order_type(request.order_price_type.as_deref())?;
    request.paper_starting_cash = request.paper_starting_cash.max(1);
    // AU-W-COST: only user-entered rates are stored; None = official schedule.
    for rate in [&mut request.commission_rate_pct, &mut request.tax_rate_pct, &mut request.slippage_rate_pct] {
        *rate = (*rate).filter(|value| value.is_finite()).map(|value| value.max(0.0));
    }
    request.cooldown_seconds = request.cooldown_seconds.max(30);
    request.entry_allowed_after_hhmm =
        normalize_hhmm_value(request.entry_allowed_after_hhmm.as_deref());
    request.entry_allowed_before_hhmm =
        normalize_hhmm_value(request.entry_allowed_before_hhmm.as_deref());
    request.force_exit_at_hhmm = normalize_hhmm_value(request.force_exit_at_hhmm.as_deref());
    if let (Some(after), Some(before)) = (
        request.entry_allowed_after_hhmm.as_deref(),
        request.entry_allowed_before_hhmm.as_deref(),
    ) {
        if after > before {
            return Err("신규 진입 허용 시작 시각은 마감 시각보다 늦을 수 없습니다".to_string());
        }
    }
    request.execution_provider = normalize_execution_provider(&request.execution_provider);
    if request.enabled && request.execution_provider == "ls" && !money.is_us() {
        super::gateway::validate_ls_venue_policy(
            request.market_session.as_deref(),
            &request.execution_policy,
        )?;
    }
    if request.execution_provider.is_empty() {
        return Err(
            "주문 증권사를 선택해야 합니다".to_string(),
        );
    }
    request.execution_profile = workspace_execution_profile(workspace_kind);
    request.dry_run = workspace_kind == WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
    if mode == "prod" && request.enabled && !request.dry_run && !request.live_confirmed {
        return Err("실전 자동매매 시작 확인이 필요합니다".to_string());
    }
    Ok(())
}

pub(super) fn build_upserted_job(
    existing: Option<WatchBotPersistedJob>,
    request: UpsertWatchBotJobRequest,
    now: &str,
) -> WatchBotPersistedJob {
    let is_new = existing.is_none();
    let UpsertWatchBotJobRequest {
        id,
        name,
        strategy_id,
        strategy_name,
        strategy_kind,
        params,
        builder_state,
        stocks,
        interval_seconds,
        quantity_per_trade,
        buy_sizing_basis,
        buy_sizing_value,
        risk_stop_loss_pct,
        risk,
        sell_sizing_basis,
        sell_sizing_value,
        signal_timeframe,
        us_daily_signal_timing,
        position_limit_basis,
        position_limit_amount,
        position_limit_ratio_pct,
        daily_loss_limit_pct,
        max_drawdown_limit_pct,
        consecutive_loss_limit,
        max_concurrent_positions,
        min_cash_reserve_pct,
        risk_policy,
        protective_stop_price,
        protective_take_profit_price,
        use_broker_stop,
        broker_stop_slippage_pct,
        broker_stop_trailing_ratchet,
        block_buy_on_vi,
        block_buy_on_market_halt,
        rebalance_cadence,
        order_price_type,
        limit_slippage_cap_pct,
        approval_mode,
        allow_auto_protective_exit,
        execution_policy,
        paper_starting_cash,
        commission_rate_pct,
        tax_rate_pct,
        slippage_rate_pct,
        dry_run,
        auto_sell,
        enabled,
        cooldown_seconds,
        entry_allowed_after_hhmm,
        entry_allowed_before_hhmm,
        force_exit_at_hhmm,
        allow_overnight,
        execution_provider,
        execution_profile,
        market_session,
        ..
    } = request;

    let mut existing = existing.unwrap_or_else(|| WatchBotPersistedJob {
        currency: String::new(),
        money_scale: 1,
        config: WatchBotJobConfig {
            id: if id.trim().is_empty() {
                new_job_id(&name)
            } else {
                id.trim().to_string()
            },
            name: String::new(),
            strategy_id: String::new(),
            strategy_name: String::new(),
            strategy_kind: default_strategy_kind(),
            params: BTreeMap::<String, Value>::new(),
            builder_state: None,
            strategy_snapshot_yaml: None,
            strategy_snapshot_sha256: None,
            stocks: Vec::new(),
            interval_seconds: DEFAULT_INTERVAL_SECONDS,
            quantity_per_trade: Some(default_quantity_per_trade()),
            buy_sizing_basis: Some(default_buy_sizing_basis()),
            buy_sizing_value: Some(0.0),
            risk_stop_loss_pct: None,
            risk: None,
            sell_sizing_basis: default_sell_sizing_basis(),
            sell_sizing_value: 0.0,
            signal_timeframe: default_signal_timeframe(),
            us_daily_signal_timing: crate::history_cache::UsDailySignalTiming::AfterSettlement,
            position_limit_basis: default_position_limit_basis(),
            position_limit_amount: None,
            position_limit_ratio_pct: None,
            daily_loss_limit_pct: None,
            max_drawdown_limit_pct: None,
            consecutive_loss_limit: None,
            max_concurrent_positions: None,
            min_cash_reserve_pct: None,
            risk_policy: WatchBotRiskPolicy::default(),
            protective_stop_price: None,
            protective_take_profit_price: None,
            use_broker_stop: false,
            broker_stop_slippage_pct: None,
            broker_stop_trailing_ratchet: false,
            vi_guard: super::model::WatchBotViGuard::default(),
            rebalance_cadence: None,
            order_price_type: None,
            limit_slippage_cap_pct: None,
            approval_mode: super::model::default_approval_mode(),
            allow_auto_protective_exit: false,
            approval_policy_version: super::approval::CURRENT_APPROVAL_POLICY_VERSION,
            execution_policy: super::WatchBotExecutionPolicy::default(),
            paper_starting_cash: default_paper_starting_cash(),
            commission_rate_pct: None,
            tax_rate_pct: None,
            slippage_rate_pct: None,
            dry_run: false,
            auto_sell: default_true(),
            enabled: false,
            cooldown_seconds: DEFAULT_COOLDOWN_SECONDS,
            entry_allowed_after_hhmm: None,
            entry_allowed_before_hhmm: None,
            force_exit_at_hhmm: None,
            allow_overnight: Some(true),
            execution_provider: default_execution_provider(),
            execution_profile: default_execution_profile(),
            market_session: None,
            benchmark_resolutions: BTreeMap::new(),
            created_at: now.to_string(),
            updated_at: now.to_string(),
        },
        runtime: WatchBotJobRuntime::default(),
        account: WatchBotAccountSnapshot::default(),
        account_positions: Vec::new(),
        performance: WatchBotPerformanceSummary::default(),
        equity_curve: Vec::new(),
        symbol_curves: BTreeMap::new(),
        benchmark_curves: BTreeMap::new(),
        fills: Vec::new(),
        ownership: WatchBotOwnershipLedger::default(),
        stocks: Vec::new(),
        events: Vec::new(),
        runtime_events: Vec::new(),
        approval_candidates: Vec::new(),
        research_outcomes: Vec::new(),
        journal_entries: Vec::new(),
        execution_plans: Vec::new(),
        universe_cursors: BTreeMap::new(),
        authored_stocks: None,
    });

    existing.config.name = name.trim().to_string();
    existing.config.strategy_id = strategy_id.trim().to_string();
    existing.config.strategy_name = strategy_name.trim().to_string();
    existing.config.strategy_kind = strategy_kind.trim().to_string();
    existing.config.params = params;
    existing.config.builder_state = builder_state;
    existing.config.stocks = stocks.clone();
    if let Ok(money) = super::resolve_job_money(&stocks) {
        if existing.fills.is_empty()
            || super::persisted_money_matches(&existing.currency, existing.money_scale, money)
        {
            existing.currency = money.currency.to_string();
            existing.money_scale = money.scale;
        }
    }
    existing.config.interval_seconds = interval_seconds;
    existing.config.quantity_per_trade = quantity_per_trade;
    existing.config.buy_sizing_basis = buy_sizing_basis;
    existing.config.buy_sizing_value = buy_sizing_value;
    existing.config.risk_stop_loss_pct = risk_stop_loss_pct;
    existing.config.risk = risk;
    existing.config.sell_sizing_basis = sell_sizing_basis;
    existing.config.sell_sizing_value = sell_sizing_value;
    existing.config.signal_timeframe = signal_timeframe;
    existing.config.us_daily_signal_timing = match us_daily_signal_timing.as_deref() {
        Some("at_market_close") => crate::history_cache::UsDailySignalTiming::AtMarketClose,
        _ => crate::history_cache::UsDailySignalTiming::AfterSettlement,
    };
    existing.config.position_limit_basis = position_limit_basis;
    existing.config.position_limit_amount = position_limit_amount;
    existing.config.position_limit_ratio_pct = position_limit_ratio_pct;
    existing.config.daily_loss_limit_pct = daily_loss_limit_pct;
    existing.config.max_drawdown_limit_pct = max_drawdown_limit_pct;
    existing.config.consecutive_loss_limit = consecutive_loss_limit;
    existing.config.max_concurrent_positions = max_concurrent_positions;
    existing.config.min_cash_reserve_pct = min_cash_reserve_pct;
    existing.config.risk_policy = risk_policy;
    existing.config.protective_stop_price =
        protective_stop_price.filter(|v| v.is_finite() && *v > 0.0);
    existing.config.protective_take_profit_price =
        protective_take_profit_price.filter(|v| v.is_finite() && *v > 0.0);
    existing.config.use_broker_stop = use_broker_stop;
    existing.config.broker_stop_slippage_pct = broker_stop_slippage_pct;
    existing.config.broker_stop_trailing_ratchet = broker_stop_trailing_ratchet;
    // An old client omitting the option must preserve the saved choice.
    let vi_guard = &mut existing.config.vi_guard;
    if let Some(value) = block_buy_on_vi {
        vi_guard.block_buy_on_vi = value;
        vi_guard.vi_block_migrated_from_market_halt = false;
    } else if let Some(value) = block_buy_on_market_halt {
        vi_guard.block_buy_on_vi = value;
        vi_guard.vi_block_migrated_from_market_halt |= value;
    }
    existing.config.rebalance_cadence = match rebalance_cadence.as_deref().map(str::trim) {
        Some("weekly") => Some("weekly".to_string()),
        Some("monthly") => Some("monthly".to_string()),
        Some("quarterly") => Some("quarterly".to_string()),
        _ => None,
    };
    existing.config.order_price_type = order_price_type;
    existing.config.limit_slippage_cap_pct = limit_slippage_cap_pct;
    existing.config.approval_mode = approval_mode;
    existing.config.allow_auto_protective_exit = allow_auto_protective_exit;
    if is_new || dry_run {
        existing.config.approval_policy_version = super::approval::CURRENT_APPROVAL_POLICY_VERSION;
    }
    existing.config.execution_policy = execution_policy;
    existing.config.paper_starting_cash = paper_starting_cash.max(1);
    existing.config.commission_rate_pct = commission_rate_pct;
    existing.config.tax_rate_pct = tax_rate_pct;
    existing.config.slippage_rate_pct = slippage_rate_pct;
    existing.config.dry_run = dry_run;
    existing.config.auto_sell = auto_sell;
    existing.config.enabled = enabled;
    existing.config.cooldown_seconds = cooldown_seconds;
    existing.config.entry_allowed_after_hhmm = entry_allowed_after_hhmm;
    existing.config.entry_allowed_before_hhmm = entry_allowed_before_hhmm;
    existing.config.force_exit_at_hhmm = force_exit_at_hhmm;
    existing.config.allow_overnight = allow_overnight;
    existing.config.execution_provider = execution_provider;
    existing.config.market_session = market_session;
    existing.config.execution_profile = execution_profile;
    existing.config.updated_at = now.to_string();
    if existing.config.created_at.trim().is_empty() {
        existing.config.created_at = now.to_string();
    }
    existing.stocks = merge_stock_runtime_rows(&stocks, existing.stocks);
    push_event(
        &mut existing.events,
        new_event(
            "system",
            "info",
            None,
            None,
            format!(
                "작업 저장: {} / 종목 {}개 / 전략 {}",
                existing.config.name,
                existing.config.stocks.len(),
                existing.config.strategy_name
            ),
            existing.config.dry_run,
            None,
        ),
    );
    existing
}

// The KIS pending endpoint is scoped to the configured account and today's
// domestic orders. Never search all dates by order number or accept a UI venue
// as evidence of the original order.
impl super::WatchBotManager {
    pub(crate) async fn kis_cancel_original(
        &self, state: &crate::state::EngineState, user_id: &str,
        account: &str, order_no: &str, org_no: &str, stock_code: &str, requested_venue: &str,
    ) -> Result<(String, Option<String>), String> {
        let today = chrono::Utc::now().with_timezone(&chrono_tz::Asia::Seoul).date_naive();
        let guard = self.inner.lock().await;
        let intents = guard.workspaces.iter()
            .filter(|(key, _)| key.user_id == user_id && key.mode == "prod")
            .flat_map(|(_, workspace)| &workspace.jobs)
            .flat_map(|job| &job.fills)
            .filter(|fill| !fill.dry_run && fill.provider == "kis" && fill.profile == "prod"
                && fill.client_intent_id.is_some()
                && super::normalize_account_scope(&fill.account) == super::normalize_account_scope(account)
                && fill.order_id.as_deref() == Some(order_no)
                && (stock_code.is_empty() || fill.stock_code == stock_code)
                && (org_no.is_empty() || fill.broker_org_no.as_deref() == Some(org_no))
                && chrono::DateTime::parse_from_rfc3339(&fill.timestamp).ok()
                    .is_some_and(|at| at.with_timezone(&chrono_tz::Asia::Seoul).date_naive() == today))
            .map(|fill| (fill.venue.clone(), fill.broker_ord_dvsn.clone()))
            .collect::<Vec<_>>();
        drop(guard);
        let original = original_kis_cancel_original(
            &intents, &[], order_no, org_no, stock_code, requested_venue,
        )?;
        match original {
            Some((venue, Some(dvsn))) if !venue.trim().is_empty() && !dvsn.trim().is_empty() => {
                Ok((venue, Some(dvsn)))
            }
            _ => {
                let orders = super::fetch_gateway_pending(&state.http, &state.gateway_internal_url,
                    user_id, "prod", "kis", "prod").await
                    .map_err(|_| "원주문 거래소 확인 실패".to_string())?;
                original_kis_cancel_original(
                    &intents, &orders, order_no, org_no, stock_code, requested_venue,
                )?
                    .ok_or_else(|| "원주문 거래소 확인 실패".into())
            }
        }
    }
}

fn original_kis_cancel_original(
    intents: &[(Option<String>, Option<String>)], orders: &[super::GatewayPendingOrder],
    order_no: &str, org_no: &str, stock_code: &str, requested_venue: &str,
) -> Result<Option<(String, Option<String>)>, String> {
    let error = || "원주문 거래소 확인 실패".to_string();
    // Conflicting or duplicated intent identities are not evidence.
    if intents.len() > 1 { return Err(error()); }
    let requested = requested_venue.trim();
    let fill = intents.first().and_then(|intent| {
        intent.0.as_deref().map(str::trim).filter(|venue| !venue.is_empty())
            .map(|venue| (venue, intent.1.clone()))
    });
    let matches = orders.iter().filter(|row| !order_no.is_empty()
        && row.order_no == order_no && row.unfilled_qty > 0
        && (org_no.is_empty() || row.org_no == org_no)
        && (stock_code.is_empty() || row.stock_code == stock_code)).collect::<Vec<_>>();
    // A SOR split order appears as several KIS rows sharing one order number;
    // the UI venue only selects among those broker-reported rows.
    let pending = match matches.as_slice() {
        [] => None,
        [row] if requested.is_empty() || row.venue.trim().eq_ignore_ascii_case(requested) => Some(*row),
        [_] => return Err(error()),
        rows if !requested.is_empty() => {
            let legs = rows.iter().filter(|row| row.venue.trim().eq_ignore_ascii_case(requested))
                .collect::<Vec<_>>();
            match legs.as_slice() { [row] => Some(**row), _ => return Err(error()) }
        }
        _ => return Err(error()),
    };
    // The original fill's venue keeps priority over the gateway row (a SOR
    // order may be reported under its routed venue); only the row's venue is
    // validated when no fill venue exists. The UI venue may only confirm, never
    // replace, the recorded venue.
    let fill_venue = fill
        .as_ref()
        .map(|(venue, _)| {
            if !requested.is_empty() && !venue.eq_ignore_ascii_case(requested) {
                return Err(error());
            }
            crate::kis_rest::verified_cancel_venue(venue).map_err(|_| error())
        })
        .transpose()?;
    let pending_venue = if fill_venue.is_some() {
        None
    } else {
        pending
            .map(|row| crate::kis_rest::verified_cancel_venue(&row.venue).map_err(|_| error()))
            .transpose()?
    };
    let Some(venue) = fill_venue.or(pending_venue) else {
        return Ok(None);
    };
    let fill_dvsn = fill.and_then(|(_, dvsn)| dvsn).filter(|dvsn| !dvsn.trim().is_empty());
    let pending_dvsn = pending
        .map(|row| row.ord_dvsn_cd.trim().to_string())
        .filter(|dvsn| !dvsn.is_empty());
    if let (Some(fill_dvsn), Some(pending_dvsn)) = (fill_dvsn.as_deref(), pending_dvsn.as_deref()) {
        if fill_dvsn != pending_dvsn {
            return Err("원주문 주문구분 확인 실패".to_string());
        }
    }
    Ok(Some((venue.to_string(), fill_dvsn.or(pending_dvsn))))
}

#[cfg(test)]
mod swp4f1_tests {
    use super::*;
    #[test]
    fn swp4f2_latest_account_observation_wins_in_either_job_order() {
        let job = |id: &str, source: &str, at: &str| -> WatchBotPersistedJob {
            serde_json::from_value(serde_json::json!({
                "config":{"id":id,"name":id,"strategy_name":"fixture", "dry_run":false,
                    "execution_provider":"kiwoom","execution_profile":"prod"},
                "account":{"source":source,"updated_at":at,"deposit":100,
                    "available_cash":100,"total_equity":200}
            })).unwrap()
        };
        let known = job("active", "gateway", "2026-10-21T02:00:00Z");
        // Same absolute-time ordering, with a different offset representation.
        let old = job("stopped", "unavailable", "2026-10-21T10:00:00+09:00");
        let fresh = job("fresh-failure", "unavailable", "2026-10-21T03:00:00Z");
        for (other, expected) in [(old, "gateway"), (fresh, "unavailable")] {
            for jobs in [vec![known.clone(), other.clone()], vec![other.clone(), known.clone()]] {
                let workspace = WatchBotWorkspaceFile { jobs, ..Default::default() };
                let response = build_dashboard_response("fixture", "prod", "live-order", &workspace);
                assert_eq!(response.account_sources.len(), 1);
                assert_eq!(response.account_sources[0].snapshot.source, expected);
            }
        }
    }

    #[test]
    fn swp4f1_original_venue_priority_and_unknown_pending() {
        let wire: super::super::GatewayPendingResponse = serde_json::from_value(serde_json::json!({
            "data":{"orders":[{"order_no":"123", "org_no":"org", "stock_code":"005930",
                "unfilled_qty":1, "venue":"NXT", "ord_dvsn_cd":"00"}]}
        })).unwrap();
        let mut rows = wire.data.orders;
        let pick = |intents: &[(Option<String>, Option<String>)], rows: &[super::super::GatewayPendingOrder]| {
            original_kis_cancel_original(intents, rows, "123", "org", "005930", "")
        };
        assert_eq!(
            pick(&[(Some("SOR".into()), Some("00".into()))], &rows).unwrap().unwrap(),
            ("SOR".to_string(), Some("00".to_string()))
        );
        assert_eq!(
            pick(&[], &rows).unwrap().unwrap(),
            ("NXT".to_string(), Some("00".to_string()))
        );
        assert_eq!(
            pick(&[(Some("NXT".into()), Some("22".into()))], &rows).unwrap_err(),
            "원주문 주문구분 확인 실패"
        );
        assert_eq!(
            pick(&[(Some("KRX".into()), None)], &rows).unwrap().unwrap(),
            ("KRX".to_string(), Some("00".to_string()))
        );
        rows[0].venue.clear();
        assert_eq!(pick(&[], &rows).unwrap_err(), "원주문 거래소 확인 실패");
        assert_eq!(
            pick(&[(Some("KRX".into()), None)], &rows).unwrap().unwrap(),
            ("KRX".to_string(), Some("00".to_string()))
        );
    }

    #[test]
    fn rt3_48_sor_split_legs_need_requested_venue_from_broker_rows() {
        let wire: super::super::GatewayPendingResponse = serde_json::from_value(serde_json::json!({
            "data":{"orders":[
                {"order_no":"123","org_no":"org","stock_code":"005930","unfilled_qty":1,"venue":"KRX"},
                {"order_no":"123","org_no":"org","stock_code":"005930","unfilled_qty":2,"venue":"NXT"}]}
        })).unwrap();
        let rows = wire.data.orders;
        let pick = |venue: &str| {
            original_kis_cancel_original(&[], &rows, "123", "org", "005930", venue)
                .map(|opt| opt.map(|(v, _)| v))
        };
        assert_eq!(pick("KRX").unwrap().as_deref(), Some("KRX"));
        assert_eq!(pick("nxt").unwrap().as_deref(), Some("NXT"));
        assert!(pick("").is_err());
        assert!(pick("SOR").is_err());
        let single = &rows[..1];
        let one = |venue: &str| {
            original_kis_cancel_original(&[], single, "123", "org", "005930", venue)
                .map(|opt| opt.map(|(v, _)| v))
        };
        assert_eq!(one("").unwrap().as_deref(), Some("KRX"));
        assert_eq!(one("KRX").unwrap().as_deref(), Some("KRX"));
        assert!(one("NXT").is_err());
        // UI venue never overrides a recorded intent venue.
        assert!(original_kis_cancel_original(&[(Some("KRX".into()), None)], &[], "123", "org", "005930", "NXT").is_err());
    }
}

#[cfg(test)]
mod vi_option_tests {
    use serde_json::json;

    use super::super::{workspace::workspace_key, WatchBotManager};
    use super::*;

    #[tokio::test]
    async fn upsert_preserves_omitted_vi_option_and_applies_explicit_values() {
        let now = "2026-12-01T00:00:00Z";
        let request = |name, setting, legacy| {
            let mut body = json!({
                "id": "test", "name": name, "strategy_name": "fixture", "enabled": true,
                "market_session": "NX", "stocks": [{"code": "005930", "exchange": "kospi"}],
            });
            if let Some(setting) = setting {
                body["block_buy_on_vi"] = json!(setting);
            }
            if let Some(legacy) = legacy {
                body["block_buy_on_market_halt"] = json!(legacy);
            }
            serde_json::from_value(body).unwrap()
        };
        let manager = WatchBotManager::default();
        let key = workspace_key("fixture", "prod", "live-order");
        let mut existing = None;
        for (name, setting, legacy, expected, migrated) in [
            ("New", None, None, false, false),
            ("Legacy opted in", None, Some(true), true, true),
            ("Renamed", None, None, true, true),
            ("Opted out", Some(false), Some(true), false, false),
            ("Opted in", Some(true), Some(false), true, false),
            ("Legacy again", None, Some(true), true, true),
            ("Direct save", Some(true), None, true, false),
            ("Legacy opted out", None, Some(false), false, false),
        ] {
            let job = build_upserted_job(existing, request(name, setting, legacy), now);
            assert_eq!(job.config.name, name);
            assert_eq!(job.config.vi_guard.block_buy_on_vi, expected, "{name}");
            let saved = serde_json::to_value(&job).unwrap();
            assert_eq!(saved["config"]["block_buy_on_vi"], expected);
            assert!(saved["config"].get("block_buy_on_market_halt").is_none());
            assert_eq!(saved["config"]["vi_block_migrated_from_market_halt"].as_bool().unwrap_or(false), migrated);
            let reloaded: WatchBotPersistedJob = serde_json::from_value(saved).unwrap();
            manager.inner.lock().await.workspaces.insert(
                key.clone(),
                WatchBotWorkspaceFile {
                    workspace_kind: "live-order".into(),
                    jobs: vec![reloaded.clone()],
                    ..Default::default()
                },
            );
            existing = Some(reloaded);
            let document = manager.realtime_demand_document().await;
            let row = &document["symbols"][0];
            assert_eq!(row["code"], "005930");
            assert!(
                row.get("required_vi_axes").is_none(),
                "{name}: all three VI axes are fixed date-key registrations"
            );
        }
    }
}

#[cfg(test)]
mod b4_tests {
    use super::*;

    #[test]
    fn request_admission_uses_capability_without_changing_order_choice() {
        for (symbol, exchange, session, provider) in [("005930", "kospi", "J", "kis"), ("AAPL", "NAS", "regular", "ls")] {
            for requested in [Some("market"), None, Some("default"), Some("limit")] {
                let mut value = serde_json::json!({
                    "name":"fixture", "strategy_name":"fixture", "strategy_id":"fixture",
                    "stocks":[{"code":symbol,"exchange":exchange}], "market_session":session,
                    "execution_provider":provider,
                });
                if let Some(requested) = requested {
                    value["order_price_type"] = requested.into();
                }
                let mut request: UpsertWatchBotJobRequest = serde_json::from_value(value).unwrap();
                let result = normalize_upsert_request(&mut request, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
                assert!(result.is_ok(), "{symbol} {requested:?}: {result:?}");
                assert_eq!(request.order_price_type.as_deref(), if requested == Some("limit") { Some("limit") } else { None });
            }
        }
    }

    #[test]
    fn broker_stop_admission_follows_the_shared_contract() {
        for (provider, symbol, exchange, session, market) in [
            ("kis", "005930", "kospi", "J", "kr"),
            ("kiwoom", "005930", "kospi", "J", "kr"),
            ("ls", "005930", "kospi", "J", "kr"),
            ("toss", "005930", "kospi", "J", "kr"),
            ("kis", "AAPL", "NAS", "regular", "us"),
            ("kiwoom", "AAPL", "NAS", "regular", "us"),
            ("ls", "AAPL", "NAS", "regular", "us"),
            ("toss", "AAPL", "NAS", "regular", "us"),
        ] {
            let mut request: UpsertWatchBotJobRequest = serde_json::from_value(serde_json::json!({
                "name":"fixture", "strategy_name":"fixture", "strategy_id":"fixture",
                "stocks":[{"code":symbol,"exchange":exchange}], "market_session":session,
                "execution_provider":provider, "use_broker_stop":true,
            })).unwrap();
            let result = normalize_upsert_request(&mut request, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
            let allowed = core_engine_rust::broker_stop_contract::is_supported(provider, market);
            assert_eq!(result.is_ok(), allowed, "{provider}/{market}: {result:?}");
        }
        // B1: US broker-stop price must be exact to 4 decimal places and >= $0.0001.
        for (price, allowed) in [
            (0.0001, true),
            (100.0001, true),
            (0.00004, false),
            (100.00005, false),
            (128.00005, false),
        ] {
            let mut request: UpsertWatchBotJobRequest = serde_json::from_value(serde_json::json!({
                "name":"fixture", "strategy_name":"fixture", "strategy_id":"fixture",
                "stocks":[{"code":"AAPL","exchange":"NAS"}], "market_session":"regular",
                "execution_provider":"toss", "use_broker_stop":true, "protective_stop_price":price,
            })).unwrap();
            let result = normalize_upsert_request(&mut request, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
            assert_eq!(result.is_ok(), allowed, "price {price}: {result:?}");
        }
    }
    fn s3b_request(stocks: Vec<serde_json::Value>, enabled: bool) -> UpsertWatchBotJobRequest {
        serde_json::from_value(serde_json::json!({
            "name":"fixture", "strategy_name":"fixture", "strategy_id":"fixture",
            "stocks":stocks, "market_session":"J", "enabled":enabled, "execution_provider":"kis",
        })).unwrap()
    }

    fn kr_rows(count: usize) -> Vec<serde_json::Value> {
        (0..count)
            .map(|i| serde_json::json!({"code":format!("{:06}", 100 + i),"exchange":"kospi"}))
            .collect()
    }

    #[test]
    fn s3b_stock_cap_allows_fifty_and_rejects_fifty_one_with_count_and_limit() {
        let mut ok = s3b_request(kr_rows(MAX_WATCH_BOT_STOCKS_PER_JOB), false);
        assert!(normalize_upsert_request(&mut ok, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).is_ok());
        let mut over = s3b_request(kr_rows(MAX_WATCH_BOT_STOCKS_PER_JOB + 1), false);
        let error = normalize_upsert_request(&mut over, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).unwrap_err();
        assert!(error.contains("50") && error.contains("51"), "{error}");
        assert_eq!(upsert_error_http_status(&error), Some(StatusCode::BAD_REQUEST));
        assert!(validate_stock_cap(MAX_WATCH_BOT_STOCKS_PER_JOB + 1).is_err());
    }

    #[test]
    fn s3b_duplicate_codes_collapse_before_the_cap_and_markets_cannot_mix() {
        let mut dup = s3b_request(vec![serde_json::json!({"code":"005930","exchange":"kospi"}); 60], false);
        normalize_upsert_request(&mut dup, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).unwrap();
        assert_eq!(dup.stocks.len(), 1);
        let mut mixed = s3b_request(vec![
            serde_json::json!({"code":"005930","exchange":"kospi"}),
            serde_json::json!({"code":"AAPL","exchange":"NAS"}),
        ], false);
        assert!(normalize_upsert_request(&mut mixed, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).is_err());
    }

    #[test]
    fn s3b_unconfirmed_listing_is_rejected_on_enabled_upsert_and_by_the_activation_helper() {
        let mut enabled = s3b_request(vec![serde_json::json!({"code":"005930"})], true);
        let error = normalize_upsert_request(&mut enabled, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).unwrap_err();
        assert!(error.starts_with("상장 미확인:"), "{error}");
        assert_eq!(upsert_error_http_status(&error), Some(StatusCode::BAD_REQUEST));
        let mut confirmed = s3b_request(vec![serde_json::json!({"code":"005930","exchange":"kospi"})], true);
        assert!(normalize_upsert_request(&mut confirmed, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).is_ok());
        let stock = |code: &str, exchange: &str| -> WatchBotStock {
            serde_json::from_value(serde_json::json!({"code":code,"exchange":exchange})).unwrap()
        };
        assert!(validate_confirmed_listings(&[stock("AAPL", "")]).is_err());
        assert!(validate_confirmed_listings(&[stock("AAPL", "nas")]).is_ok());
        // A disabled save of an unconfirmed stock stays allowed; activation is the gate.
        let mut saved = s3b_request(vec![serde_json::json!({"code":"005930"})], false);
        assert!(normalize_upsert_request(&mut saved, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).is_ok());
    }
}


/// W3 save-time validation of the broker-stop slippage buffer and ratchet opt-in.
pub(super) fn validate_broker_stop_options(
    slippage_pct: Option<f64>,
    trailing_ratchet: bool,
    use_broker_stop: bool,
) -> Result<(), String> {
    if let Some(slippage) = slippage_pct {
        if !slippage.is_finite() || !(0.0..=super::model::broker_stop_w3::MAX_SLIPPAGE_PCT).contains(&slippage) {
            return Err("증권사 손절 슬리피지 여유(%)는 0 이상 10 이하의 유한한 값이어야 합니다.".to_string());
        }
    }
    if trailing_ratchet && !use_broker_stop {
        return Err("증권사 추적 상향 갱신은 증권사 손절을 켠 작업에서만 사용할 수 있습니다.".to_string());
    }
    Ok(())
}
