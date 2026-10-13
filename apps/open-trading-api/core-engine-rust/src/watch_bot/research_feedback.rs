use super::{WatchBotFill, WatchBotJobConfig, WatchBotResearchOutcome};

const MAX_RESEARCH_OUTCOMES: usize = 500;

pub(super) fn capture_closed_outcome(
    rows: &mut Vec<WatchBotResearchOutcome>,
    config: &WatchBotJobConfig,
    currency: &str,
    symbol: &str,
    fills: &[WatchBotFill],
    fill: &WatchBotFill,
) -> bool {
    let Some(run_id) = config
        .risk_policy
        .research_run_id
        .as_deref()
        .map(str::trim)
        .filter(|value| !value.is_empty())
    else {
        return false;
    };
    let Some(_realized_pnl) = fill.realized_pnl else {
        return false;
    };
    if fill.position_qty_after != Some(0) || !fill.side.eq_ignore_ascii_case("SELL") {
        return false;
    }
    let identity = fill
        .order_id
        .as_deref()
        .or(fill.client_intent_id.as_deref())
        .unwrap_or(&fill.id);
    let id = format!("{run_id}:{symbol}:{identity}");
    if rows.iter().any(|row| row.id == id) {
        return false;
    }
    let closing_index = fills
        .iter()
        .position(|candidate| candidate.id == fill.id)
        .unwrap_or(fills.len().saturating_sub(1));
    let episode_start = fills[..closing_index]
        .iter()
        .rposition(|candidate| {
            candidate.stock_code.eq_ignore_ascii_case(symbol)
                && candidate.position_qty_after == Some(0)
        })
        .map(|index| index + 1)
        .unwrap_or(0);
    let episode = fills[episode_start..=closing_index]
        .iter()
        .filter(|candidate| candidate.stock_code.eq_ignore_ascii_case(symbol))
        .collect::<Vec<_>>();
    let episode_pnl = episode
        .iter()
        .filter_map(|candidate| candidate.realized_pnl)
        .sum::<i64>();
    let invested = episode
        .iter()
        .filter(|candidate| candidate.side.eq_ignore_ascii_case("BUY"))
        .map(|candidate| candidate.gross_amount.unwrap_or(candidate.amount))
        .sum::<u64>();
    let opened_at = episode
        .iter()
        .find(|candidate| candidate.side.eq_ignore_ascii_case("BUY"))
        .map(|candidate| candidate.timestamp.clone());
    let holding_seconds = opened_at
        .as_deref()
        .and_then(|opened| chrono::DateTime::parse_from_rfc3339(opened).ok())
        .and_then(|opened| {
            chrono::DateTime::parse_from_rfc3339(
                fill.reconciled_at.as_deref().unwrap_or(&fill.timestamp),
            )
            .ok()
            .map(|closed| (closed - opened).num_seconds().max(0))
        });
    rows.push(WatchBotResearchOutcome {
        id,
        research_run_id: run_id.to_string(),
        ticker: symbol.to_string(),
        thesis: config.strategy_name.clone(),
        source: format!("watch_bot_owned_fill:{}", config.execution_provider),
        realized_pnl: episode_pnl,
        raw_return_pct: (invested > 0).then_some(episode_pnl as f64 / invested as f64 * 100.0),
        currency: currency.to_string(),
        opened_at,
        closed_at: fill
            .reconciled_at
            .clone()
            .unwrap_or_else(|| fill.timestamp.clone()),
        holding_seconds,
        fill_order_id: fill.order_id.clone(),
    });
    if rows.len() > MAX_RESEARCH_OUTCOMES {
        rows.drain(0..rows.len() - MAX_RESEARCH_OUTCOMES);
    }
    true
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::watch_bot::WatchBotRiskPolicy;

    #[test]
    fn feedback_requires_owned_closing_fill_and_is_idempotent() {
        let config = WatchBotJobConfig {
            risk_policy: WatchBotRiskPolicy {
                research_run_id: Some("run-1".into()),
                ..WatchBotRiskPolicy::default()
            },
            strategy_name: "thesis".into(),
            execution_provider: "ls".into(),
            ..serde_json::from_value(serde_json::json!({
                "id":"j","name":"j","strategy_name":"thesis","stocks":[],
                "created_at":"","updated_at":""
            }))
            .unwrap()
        };
        let fill = WatchBotFill {
            id: "f1".into(),
            stock_code: "005930".into(),
            side: "SELL".into(),
            realized_pnl: Some(123),
            position_qty_after: Some(0),
            ..WatchBotFill::default()
        };
        let mut rows = Vec::new();
        assert!(capture_closed_outcome(
            &mut rows,
            &config,
            "KRW",
            "005930",
            &[fill.clone()],
            &fill
        ));
        assert!(!capture_closed_outcome(
            &mut rows,
            &config,
            "KRW",
            "005930",
            &[fill.clone()],
            &fill
        ));
        assert_eq!(rows[0].realized_pnl, 123);
    }
}
