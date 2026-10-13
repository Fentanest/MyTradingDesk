//! F1 A0-min: export the symbols of enabled watch-bot jobs for the LS feed.
//!
//! From 2026-10-01 the LS feed subscribes only demanded symbols inside a fixed
//! session budget, and it cannot read the job store (its only mount is
//! `data/shared`, read-only). Core therefore publishes
//! `shared/market-feed/bot-demand.json` (schema 1). A live job's symbols come
//! first in the feed's priority because live entries are blocked without a
//! fresh realtime orderbook (`execution_quality.rs`). Universe codes (`@...`)
//! are never exported; they are being removed and must not expand into a
//! subscription list.

use std::collections::BTreeMap;
use std::path::Path;
use std::sync::Arc;
use std::time::Duration;

use serde_json::json;

use super::execution_quality::domestic_watch_stock_supported;
use super::WatchBotManager;

pub(crate) const BOT_DEMAND_RELATIVE_PATH: &str = "shared/market-feed/bot-demand.json";
const EXPORT_INTERVAL: Duration = Duration::from_secs(15);

fn us_exchange(exchange: &str, exchange_name: &str) -> &'static str {
    let pick = |value: &str| match value.trim().to_ascii_lowercase().as_str() {
        "nas" | "nasd" | "nasdaq" => Some("NAS"),
        "nys" | "nyse" => Some("NYS"),
        "ams" | "amex" | "arca" => Some("AMS"),
        _ => None,
    };
    pick(exchange).or_else(|| pick(exchange_name)).unwrap_or("")
}

/// One demanded symbol. `BTreeMap` keys keep the file byte-stable so an
/// unchanged demand never rewrites it.
#[derive(Default)]
struct Demand {
    market: &'static str,
    exchange: &'static str,
    live: bool,
}

impl WatchBotManager {
    /// The demand document for the current in-memory workspaces.
    pub(crate) async fn realtime_demand_document(&self) -> serde_json::Value {
        let state = self.inner.lock().await;
        let mut symbols = BTreeMap::<(String, String), Demand>::new();
        for workspace in state.workspaces.values() {
            let live_workspace =
                super::workspace::normalize_workspace_kind(&workspace.workspace_kind)
                    == super::WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
            for job in &workspace.jobs {
                if !job.config.enabled {
                    continue;
                }
                let live = live_workspace && !job.config.dry_run;
                for stock in &job.config.stocks {
                    let code = stock.code.trim().to_ascii_uppercase();
                    if code.is_empty() || code.starts_with('@') {
                        continue;
                    }
                    let (market, exchange) = if domestic_watch_stock_supported(
                        &stock.code,
                        &stock.exchange,
                        &stock.exchange_name,
                    ) {
                        ("kr", "")
                    } else {
                        ("us", us_exchange(&stock.exchange, &stock.exchange_name))
                    };
                    let entry = symbols
                        .entry((market.to_string(), code))
                        .or_insert_with(|| Demand {
                            market,
                            exchange,
                            live: false,
                        });
                    entry.live |= live;
                    if entry.exchange.is_empty() {
                        entry.exchange = exchange;
                    }
                }
            }
        }
        let rows: Vec<_> = symbols
            .into_iter()
            .map(|((_, code), demand)| {
                if demand.market == "kr" {
                    json!({"market": "kr", "code": code, "live": demand.live})
                } else {
                    json!({"market": "us", "exchange": demand.exchange, "symbol": code, "live": demand.live})
                }
            })
            .collect();
        json!({"schema_version": 1, "symbols": rows})
    }
}

/// Writes the demand file when its content changes. `generated_at` is left out
/// on purpose: the feed compares content, and a timestamp would force a rewrite
/// every interval.
pub(crate) fn spawn_realtime_demand_export(state: Arc<crate::state::EngineState>) {
    tokio::spawn(async move {
        let path = Path::new(&state.data_root).join(BOT_DEMAND_RELATIVE_PATH);
        let mut last = String::new();
        loop {
            let mut document = state.watch_bot.realtime_demand_document().await;
            // The socket source claims the KIS order key; gateway fills leave it
            // available to the feed. Keep the exported field for rollback.
            document["kis_order_key_wanted"] =
                serde_json::Value::Bool(state.realtime_hub.kis_order_key_in_use().await);
            match serde_json::to_string_pretty(&document) {
                Ok(body) if body != last => {
                    match crate::backfill_util::write_atomic(&path, &(body.clone() + "\n")) {
                        Ok(()) => last = body,
                        Err(error) => {
                            tracing::warn!("watch-bot realtime demand export failed: {error:#}")
                        }
                    }
                }
                Ok(_) => {}
                Err(error) => tracing::warn!("watch-bot realtime demand encode failed: {error}"),
            }
            tokio::time::sleep(EXPORT_INTERVAL).await;
        }
    });
}

#[cfg(test)]
mod tests {
    #[tokio::test]
    async fn an_idle_hub_does_not_claim_the_kis_order_key() {
        assert!(
            !crate::ws::RealtimeHub::new().kis_order_key_in_use().await,
            "no KIS subscription means the feed may use a shared order key"
        );
    }

    use super::super::model::{WatchBotPersistedJob, WatchBotWorkspaceFile};
    use super::super::workspace::workspace_key;
    use super::*;

    fn job(
        id: &str,
        enabled: bool,
        dry_run: bool,
        stocks: serde_json::Value,
    ) -> WatchBotPersistedJob {
        serde_json::from_value(json!({
            "config": {
                "id": id, "name": id, "strategy_name": "t",
                "enabled": enabled, "dry_run": dry_run, "stocks": stocks
            }
        }))
        .expect("minimal persisted job")
    }

    fn workspace(user: &str, kind: &str, jobs: Vec<WatchBotPersistedJob>) -> WatchBotWorkspaceFile {
        WatchBotWorkspaceFile {
            user_id: user.to_string(),
            mode: "prod".to_string(),
            workspace_kind: kind.to_string(),
            jobs,
            ..WatchBotWorkspaceFile::default()
        }
    }

    #[tokio::test]
    async fn demand_exports_enabled_symbols_marks_live_and_drops_universe_codes() {
        let manager = WatchBotManager::default();
        {
            let mut state = manager.inner.lock().await;
            let dry = workspace(
                "u1",
                "dry-run",
                vec![
                    job(
                        "a",
                        true,
                        true,
                        json!([
                            {"code": "005930", "exchange": "kospi"},
                            {"code": "@KOSPI"},
                            {"code": "AAPL", "exchange": "NAS"}
                        ]),
                    ),
                    job(
                        "off",
                        false,
                        true,
                        json!([{"code": "000660", "exchange": "kospi"}]),
                    ),
                ],
            );
            let live = workspace(
                "u1",
                "live-order",
                vec![job(
                    "b",
                    true,
                    false,
                    json!([
                        {"code": "005930", "exchange": "kospi"},
                        {"code": "KO", "exchange_name": "NYSE"}
                    ]),
                )],
            );
            state
                .workspaces
                .insert(workspace_key("u1", "prod", "dry-run"), dry);
            state
                .workspaces
                .insert(workspace_key("u1", "prod", "live-order"), live);
        }
        let document = manager.realtime_demand_document().await;
        assert_eq!(document["schema_version"], 1);
        let rows = document["symbols"].as_array().unwrap();
        let find = |market: &str, key: &str, value: &str| {
            rows.iter()
                .find(|row| row["market"] == market && row[key] == value)
                .cloned()
        };
        let samsung = find("kr", "code", "005930").expect("kr symbol");
        assert_eq!(
            samsung["live"], true,
            "a live-order job makes the shared symbol live"
        );
        let aapl = find("us", "symbol", "AAPL").expect("us symbol");
        assert_eq!(
            (aapl["exchange"].as_str(), aapl["live"].as_bool()),
            (Some("NAS"), Some(false))
        );
        let ko = find("us", "symbol", "KO").expect("exchange from name");
        assert_eq!(ko["exchange"], "NYS");
        assert!(
            find("kr", "code", "000660").is_none(),
            "disabled job exported"
        );
        assert!(
            rows.iter().all(|row| !row.to_string().contains('@')),
            "universe code exported: {rows:?}"
        );
        assert_eq!(rows.len(), 3);
    }
}
