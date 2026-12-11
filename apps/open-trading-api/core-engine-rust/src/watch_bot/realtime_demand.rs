//! Export enabled jobs and held symbols to the feed priority demand.
//!
//! From 2026-10-01 the LS feed subscribes only demanded symbols inside a fixed
//! session budget, and it cannot read the job store (its only mount is
//! `data/shared`, read-only). Core therefore publishes
//! `shared/market-feed/bot-demand.json` (schema 2). Every row is one demand
//! tuple `(market, confirmed_listing, symbol, market_session, tier)`; the tier
//! orders the feed's budget: `live_required` (live entries are blocked without a
//! fresh realtime orderbook, `execution_quality.rs`) > `dry_required` >
//! `non_required_holding` (the feed ranks its own watchlists between the two). The v1 row fields (`code`/`symbol`,
//! `exchange`, `live`) stay on every row. Universe codes (`@...`) are never
//! exported; they are being removed and must not expand into a subscription list.
//! Domestic live tuples union execution orderbook and opt-in dynamic VI axes
//! across jobs without changing the strategy session on the row.
//!
//! A required (live or dry-run job) symbol whose listing or session axis is not
//! explicitly known is never guessed: the document then carries
//! `"status":"unavailable"` and no rows, so the feed keeps its last valid plan
//! instead of replacing it with a smaller or wrong one.

use std::collections::{BTreeMap, BTreeSet};
use std::path::Path;
use std::sync::Arc;
use std::time::Duration;

use serde_json::json;

use super::execution_quality::domestic_watch_stock_supported;
use super::{WatchBotExecutionPolicy, WatchBotManager};

pub(crate) const BOT_DEMAND_RELATIVE_PATH: &str = "shared/market-feed/bot-demand.json";
pub(crate) const BOT_DEMAND_SCHEMA_VERSION: u64 = 2;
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

fn us_listing(exchange: &str) -> Option<&'static str> {
    match exchange {
        "NAS" => Some("us-nasdaq"),
        "NYS" => Some("us-nyse"),
        "AMS" => Some("us-amex"),
        _ => None,
    }
}

/// Only an explicit kospi/kosdaq value confirms a domestic listing.
fn kr_listing(exchange: &str, exchange_name: &str) -> Option<&'static str> {
    let pick = |value: &str| match value.trim().to_ascii_lowercase().as_str() {
        "kospi" => Some("kospi"),
        "kosdaq" => Some("kosdaq"),
        _ => None,
    };
    pick(exchange).or_else(|| pick(exchange_name))
}

pub(super) fn confirmed_listing(exchange: &str, exchange_name: &str, kr: bool) -> Option<&'static str> {
    if kr { kr_listing(exchange, exchange_name) } else { us_listing(us_exchange(exchange, exchange_name)) }
}

/// The job's explicit quote axis, validated for its market. It is never
/// inferred from the clock or an empty feed.
fn demand_session(value: Option<&str>, us: bool) -> Option<&'static str> {
    let value = value?.trim().to_ascii_lowercase();
    let allowed: &[&'static str] = if us {
        &["daytime", "premarket", "regular", "after"]
    } else {
        &["j", "nx", "un"]
    };
    allowed.iter().copied().find(|candidate| *candidate == value)
}

/// Declaration order is the feed's budget priority.
#[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
enum Tier {
    LiveRequired,
    DryRequired,
    NonRequiredHolding,
}

impl Tier {
    fn name(self) -> &'static str {
        match self {
            Tier::LiveRequired => "live_required",
            Tier::DryRequired => "dry_required",
            Tier::NonRequiredHolding => "non_required_holding",
        }
    }
}

/// One demand coordinate. Ordering preserves the existing row order.
#[derive(Clone, PartialEq, Eq, PartialOrd, Ord)]
struct DemandTuple {
    market: &'static str,
    symbol: String,
    tier: Tier,
    listing: &'static str, // "" = unconfirmed (never required rows)
    session: &'static str, // "" = unknown (never required rows)
    exchange: &'static str,
}

impl DemandTuple {
    fn row(&self, axes: &RequiredAxes) -> serde_json::Value {
        let mut row = if self.market == "kr" {
            json!({"market": "kr", "symbol": self.symbol, "code": self.symbol})
        } else {
            json!({"market": "us", "symbol": self.symbol, "exchange": self.exchange})
        };
        row["live"] = json!(self.tier == Tier::LiveRequired);
        row["tier"] = json!(self.tier.name());
        if !self.listing.is_empty() {
            row["confirmed_listing"] = json!(self.listing);
        }
        if !self.session.is_empty() {
            row["market_session"] = json!(self.session);
        }
        if !axes.orderbook.is_empty() {
            row["required_orderbook_axes"] = json!(axes.orderbook);
        }
        if !axes.vi.is_empty() {
            row["required_vi_axes"] = json!(axes.vi);
        }
        row
    }
}

#[derive(Default)]
struct RequiredAxes {
    orderbook: BTreeSet<&'static str>,
    vi: BTreeSet<&'static str>,
}

fn execution_orderbook_axes(
    session: &str,
    policy: &WatchBotExecutionPolicy,
) -> &'static [&'static str] {
    // Match gateway venue selection and the two-book comparison in evaluation.
    match (
        session,
        policy.venue_routing.as_deref(),
        policy.fixed_venue.as_deref(),
    ) {
        ("j", _, _) | ("un", Some("fixed"), Some("KRX")) => &["krx"],
        ("nx", _, _) | ("un", Some("fixed"), Some("NXT")) => &["nxt"],
        ("un", Some("best_explicit"), _) => &["krx", "nxt"],
        // Reserve the execution axes of watch_bot_orderbook_axis_at across sessions.
        _ => &["krx", "nxt", "unified"],
    }
}

impl WatchBotManager {
    /// The demand document for the current in-memory workspaces.
    pub(crate) async fn realtime_demand_document(&self) -> serde_json::Value {
        let state = self.inner.lock().await;
        let mut tuples = BTreeMap::<DemandTuple, RequiredAxes>::new();
        let mut unavailable = BTreeSet::<(String, String, String)>::new();
        for workspace in state.workspaces.values() {
            let live_workspace =
                super::workspace::normalize_workspace_kind(&workspace.workspace_kind)
                    == super::WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
            for job in &workspace.jobs {
                if !job.config.enabled {
                    continue;
                }
                let tier = if live_workspace && !job.config.dry_run {
                    Tier::LiveRequired
                } else {
                    Tier::DryRequired
                };
                for stock in &job.config.stocks {
                    let code = stock.code.trim().to_ascii_uppercase();
                    if code.is_empty() || code.starts_with('@') {
                        continue;
                    }
                    let kr = domestic_watch_stock_supported(
                        &stock.code,
                        &stock.exchange,
                        &stock.exchange_name,
                    );
                    let exchange = if kr {
                        ""
                    } else {
                        us_exchange(&stock.exchange, &stock.exchange_name)
                    };
                    let listing = confirmed_listing(&stock.exchange, &stock.exchange_name, kr);
                    let session = demand_session(job.config.market_session.as_deref(), !kr);
                    let (Some(listing), Some(session)) = (listing, session) else {
                        let missing = match (listing.is_some(), session.is_some()) {
                            (false, false) => "confirmed_listing,market_session",
                            (false, true) => "confirmed_listing",
                            _ => "market_session",
                        };
                        unavailable.insert((
                            if kr { "kr" } else { "us" }.to_string(),
                            code,
                            missing.to_string(),
                        ));
                        continue;
                    };
                    let axes = tuples
                        .entry(DemandTuple {
                            market: if kr { "kr" } else { "us" },
                            symbol: code,
                            listing,
                            session,
                            exchange,
                            tier,
                        })
                        .or_default();
                    if kr && tier == Tier::LiveRequired {
                        axes.orderbook.extend(execution_orderbook_axes(
                            session,
                            &job.config.execution_policy,
                        ));
                        if job.config.vi_guard.block_buy_on_vi {
                            axes.vi.extend(match session {
                                "nx" => Some("nxt"),
                                "un" => Some("unified"),
                                // J is covered by the fixed H0STVIC0 subscription.
                                _ => None,
                            });
                        }
                    }
                }
            }
        }
        if !unavailable.is_empty() {
            let reasons: Vec<_> = unavailable
                .into_iter()
                .map(|(market, symbol, missing)| {
                    json!({"market": market, "symbol": symbol, "missing": missing})
                })
                .collect();
            return json!({
                "schema_version": BOT_DEMAND_SCHEMA_VERSION,
                "status": "unavailable",
                "unavailable": reasons,
            });
        }
        let rows: Vec<_> = tuples.iter().map(|(tuple, axes)| tuple.row(axes)).collect();
        json!({"schema_version": BOT_DEMAND_SCHEMA_VERSION, "symbols": rows})
    }
}

// Only subscription coordinates leave this read; account identifiers and money
// are neither persisted nor exported. Holdings are independent of enabled jobs.
#[derive(Clone, serde::Deserialize)]
struct HoldingDemand {
    market: String,
    symbol: String,
    #[serde(default)]
    exchange: String,
    quantity: Option<f64>,
    #[serde(default)]
    quantity_decimal: Option<String>,
}

fn merge_holding_demand(document: &mut serde_json::Value, holdings: &[HoldingDemand]) {
    // An unavailable document has no rows: holdings must not turn it into a
    // partial plan the feed would accept.
    let Some(rows) = document.get_mut("symbols").and_then(|rows| rows.as_array_mut()) else {
        return;
    };
    for holding in holdings {
        let quantity = holding
            .quantity_decimal
            .as_deref()
            .and_then(|q| q.parse::<f64>().ok())
            .or(holding.quantity);
        let symbol = holding.symbol.trim().to_ascii_uppercase();
        if !quantity.is_some_and(|q| q.is_finite() && q > 0.0)
            || symbol.is_empty()
            || symbol.starts_with('@')
        {
            continue;
        }
        let market = holding.market.to_ascii_lowercase();
        let (key, exchange) = match market.as_str() {
            "kr" if domestic_watch_stock_supported(&symbol, "", "") => ("code", ""),
            "us" => ("symbol", us_exchange(&holding.exchange, "")),
            _ => continue,
        };
        // An unknown US exchange must not become the feed's default NAS.
        if market == "us" && exchange.is_empty() {
            continue;
        }
        // A symbol some job already demands keeps that tuple; a holding only
        // adds trade demand for symbols nothing else asks for.
        if rows
            .iter()
            .any(|r| r["market"] == market && r[key] == symbol)
        {
            continue;
        }
        let tier = Tier::NonRequiredHolding.name();
        if market == "kr" {
            // The feed's KRX master resolves the listing of a non-required row.
            rows.push(json!({"market":"kr", "symbol":symbol, "code":symbol, "live":false, "tier":tier}));
        } else if let Some(listing) = us_listing(exchange) {
            rows.push(json!({"market":"us", "symbol":symbol, "exchange":exchange, "live":false,
                "tier":tier, "confirmed_listing":listing}));
        }
    }
    rows.sort_by_key(|row| {
        (
            row["market"].as_str().unwrap_or_default().to_string(),
            row["code"]
                .as_str()
                .or(row["symbol"].as_str())
                .unwrap_or_default()
                .to_string(),
        )
    });
}

async fn refresh_holding_demand(
    client: &reqwest::Client,
    gateway: &str,
    previous: &mut Vec<HoldingDemand>,
) -> Result<(), String> {
    let response = client
        .get(format!(
            "{}/api/portfolio/performance",
            gateway.trim_end_matches('/')
        ))
        .timeout(Duration::from_secs(10))
        .send()
        .await
        .map_err(|e| e.to_string())?
        .error_for_status()
        .map_err(|e| e.to_string())?;
    let doc: serde_json::Value = response.json().await.map_err(|e| e.to_string())?;
    let data = doc.get("data").ok_or("보유 종목 미확인")?;
    let rows: Vec<HoldingDemand> =
        serde_json::from_value(data.get("holdings").cloned().ok_or("보유 종목 미확인")?)
            .map_err(|e| e.to_string())?;
    let complete = doc["status"] == "success"
        && data["stale"] == false
        && data["broker_errors"]
            .as_array()
            .is_some_and(|errors| errors.is_empty())
        && data["valuations"].as_array().is_some_and(|values| {
            !values.is_empty() && values.iter().all(|v| v["status"] == "complete")
        });
    if complete {
        previous.clear();
    }
    for row in rows {
        // Partial snapshots can add a confirmed holding, but cannot remove the
        // last subscription when the account fetch failed.
        if row
            .quantity_decimal
            .as_deref()
            .and_then(|q| q.parse::<f64>().ok())
            .or(row.quantity)
            .is_some_and(|q| q.is_finite() && q > 0.0)
        {
            previous.retain(|old| old.market != row.market || old.symbol != row.symbol);
            previous.push(row);
        }
    }
    Ok(())
}

/// Writes the demand file when its content changes. `generated_at` is left out
/// on purpose: the feed compares content, and a timestamp would force a rewrite
/// every interval.
pub(crate) fn spawn_realtime_demand_export(state: Arc<crate::state::EngineState>) {
    tokio::spawn(async move {
        let path = Path::new(&state.data_root).join(BOT_DEMAND_RELATIVE_PATH);
        let mut last = String::new();
        let mut holdings = Vec::new();
        loop {
            if let Err(error) = refresh_holding_demand(&state.http, &state.gateway_internal_url, &mut holdings).await {
                tracing::warn!("holding demand refresh failed: {error}");
            }
            let mut document = state.watch_bot.realtime_demand_document().await;
            merge_holding_demand(&mut document, &holdings);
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

    #[tokio::test]
    async fn swp4_holdings_demand_survives_failure_and_clears_on_confirmed_empty() {
        use axum::{http::StatusCode, routing::get, Json, Router};
        let payload = std::sync::Arc::new(std::sync::Mutex::new((
            StatusCode::OK,
            json!({"status":"success","data":{
            "stale":false,"broker_errors":[],"valuations":[{"status":"complete"}],"holdings":[
                {"market":"kr","symbol":"005930","quantity":1},
                {"market":"us","symbol":"KO","exchange":"NYS","quantity":0.25},
                {"market":"kr","symbol":"000660","quantity":0},
                {"market":"us","symbol":"UNKNOWN","quantity":1}
            ]}}),
        )));
        let shared = payload.clone();
        let app = Router::new().route(
            "/api/portfolio/performance",
            get(move || {
                let shared = shared.clone();
                async move {
                    let (status, body) = shared.lock().unwrap().clone();
                    (status, Json(body))
                }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move {
            axum::serve(listener, app).await.unwrap();
        });
        let client = reqwest::Client::new();
        let mut holdings = Vec::new();
        refresh_holding_demand(&client, &base, &mut holdings)
            .await
            .unwrap();
        let mut document = WatchBotManager::default().realtime_demand_document().await;
        merge_holding_demand(&mut document, &holdings);
        assert_eq!(
            document["symbols"],
            json!([
                {"market":"kr","symbol":"005930","code":"005930","live":false,"tier":"non_required_holding"},
                {"market":"us","symbol":"KO","exchange":"NYS","live":false,
                 "tier":"non_required_holding","confirmed_listing":"us-nyse"}
            ])
        );
        let mut live_job = json!({"symbols":[{"market":"kr","code":"005930","live":true,"tier":"live_required"}]});
        merge_holding_demand(&mut live_job, &holdings);
        assert_eq!(live_job["symbols"][0]["live"], true);
        assert_eq!(live_job["symbols"][0]["tier"], "live_required");
        assert_eq!(live_job["symbols"].as_array().unwrap().len(), 2, "held symbol already demanded adds no row");
        payload.lock().unwrap().0 = StatusCode::BAD_GATEWAY;
        assert!(refresh_holding_demand(&client, &base, &mut holdings)
            .await
            .is_err());
        let mut retained = json!({"symbols":[]});
        merge_holding_demand(&mut retained, &holdings);
        assert_eq!(retained["symbols"], document["symbols"]);
        *payload.lock().unwrap() = (
            StatusCode::OK,
            json!({"status":"success","data":{"stale":false,"broker_errors":[],"valuations":[{"status":"complete"}],"holdings":[]}}),
        );
        refresh_holding_demand(&client, &base, &mut holdings)
            .await
            .unwrap();
        assert!(holdings.is_empty());
        server.abort();
    }


    fn job(
        id: &str,
        enabled: bool,
        dry_run: bool,
        stocks: serde_json::Value,
    ) -> WatchBotPersistedJob {
        job_in_session(id, enabled, dry_run, stocks, json!("J"))
    }

    fn job_in_session(
        id: &str,
        enabled: bool,
        dry_run: bool,
        stocks: serde_json::Value,
        session: serde_json::Value,
    ) -> WatchBotPersistedJob {
        serde_json::from_value(json!({
            "config": {
                "id": id, "name": id, "strategy_name": "t",
                "enabled": enabled, "dry_run": dry_run, "stocks": stocks,
                "market_session": session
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

    fn insert(manager: &WatchBotManager, kind: &str, jobs: Vec<WatchBotPersistedJob>) {
        let mut state = manager.inner.try_lock().expect("test owns the manager");
        state
            .workspaces
            .insert(workspace_key("u1", "prod", kind), workspace("u1", kind, jobs));
    }

    #[tokio::test]
    async fn demand_exports_v2_tuples_with_tier_listing_and_session() {
        let manager = WatchBotManager::default();
        insert(
            &manager,
            "dry-run",
            vec![
                job(
                    "a",
                    true,
                    true,
                    json!([{"code": "005930", "exchange": "kospi"}, {"code": "@KOSPI"}]),
                ),
                job_in_session(
                    "us",
                    true,
                    true,
                    json!([{"code": "AAPL", "exchange": "NAS"}]),
                    json!("regular"),
                ),
                job(
                    "off",
                    false,
                    true,
                    json!([{"code": "000660", "exchange": "kospi"}]),
                ),
            ],
        );
        insert(
            &manager,
            "live-order",
            vec![
                job_in_session(
                    "b",
                    true,
                    false,
                    json!([{"code": "005930", "exchange": "kospi"}]),
                    json!("NX"),
                ),
                job_in_session(
                    "c",
                    true,
                    false,
                    json!([{"code": "KO", "exchange_name": "NYSE"}]),
                    json!("After"),
                ),
            ],
        );
        let document = manager.realtime_demand_document().await;
        assert_eq!(document["schema_version"], 2);
        assert!(document.get("status").is_none());
        let rows = document["symbols"].as_array().unwrap();
        // The same symbol in a live job (NX) and a dry-run job (J) stays two
        // tuples; the feed ranks the symbol by its highest tier.
        let samsung: Vec<_> = rows.iter().filter(|r| r["code"] == "005930").collect();
        assert_eq!(
            samsung,
            [
                &json!({"market":"kr","symbol":"005930","code":"005930","live":true,"tier":"live_required",
                        "confirmed_listing":"kospi","market_session":"nx",
                        "required_orderbook_axes":["nxt"]}),
                &json!({"market":"kr","symbol":"005930","code":"005930","live":false,"tier":"dry_required",
                        "confirmed_listing":"kospi","market_session":"j"}),
            ]
        );
        // Both markets expose the shared `symbol` key; KR keeps legacy `code` equal to it.
        for row in rows {
            assert!(row["symbol"].is_string(), "row without symbol: {row}");
            if row["market"] == "kr" {
                assert_eq!(row["symbol"], row["code"]);
            } else {
                assert!(row["exchange"].is_string() && row.get("code").is_none());
            }
        }
        assert!(rows.contains(&json!({"market":"us","symbol":"AAPL","exchange":"NAS","live":false,
            "tier":"dry_required","confirmed_listing":"us-nasdaq","market_session":"regular"})));
        assert!(rows.contains(&json!({"market":"us","symbol":"KO","exchange":"NYS","live":true,
            "tier":"live_required","confirmed_listing":"us-nyse","market_session":"after"})));
        assert!(rows.iter().all(|r| r["code"] != "000660"), "disabled job exported");
        assert!(
            rows.iter().all(|row| !row.to_string().contains('@')),
            "universe code exported: {rows:?}"
        );
        assert_eq!(rows.len(), 4);
    }

    #[tokio::test]
    async fn domestic_live_demand_exports_execution_books_and_opt_in_vi() {
        let manager = WatchBotManager::default();
        for (session, routing, fixed, books, vi) in [
            ("J", None, None, json!(["krx"]), None),
            ("NX", None, None, json!(["nxt"]), Some("nxt")),
            (
                "UN",
                Some("fixed"),
                Some("KRX"),
                json!(["krx"]),
                Some("unified"),
            ),
            (
                "UN",
                Some("fixed"),
                Some("NXT"),
                json!(["nxt"]),
                Some("unified"),
            ),
            (
                "UN",
                Some("best_explicit"),
                None,
                json!(["krx", "nxt"]),
                Some("unified"),
            ),
            (
                "UN",
                Some("selected_session"),
                None,
                json!(["krx", "nxt", "unified"]),
                Some("unified"),
            ),
        ] {
            let mut job = job_in_session(
                "fixture",
                true,
                false,
                json!([{"code": "005930", "exchange": "kospi"}]),
                json!(session),
            );
            job.config.execution_policy.venue_routing = routing.map(str::to_owned);
            job.config.execution_policy.fixed_venue = fixed.map(str::to_owned);
            for enabled in [false, true] {
                job.config.vi_guard.block_buy_on_vi = enabled;
                insert(&manager, "live-order", vec![job.clone()]);
                let document = manager.realtime_demand_document().await;
                let row = &document["symbols"][0];
                assert_eq!(
                    row["required_orderbook_axes"], books,
                    "{session} {routing:?} {fixed:?}"
                );
                assert_eq!(
                    row.get("required_vi_axes").cloned(),
                    vi.filter(|_| enabled).map(|axis| json!([axis])),
                    "{session} {routing:?} {fixed:?} halt option {enabled}",
                );
            }
        }
    }

    #[tokio::test]
    async fn domestic_live_demand_unions_axes_per_tuple_and_tracks_active_jobs() {
        let manager = WatchBotManager::default();
        let mut first = job_in_session(
            "a",
            true,
            false,
            json!([{"code": "005930", "exchange": "kospi"}]),
            json!("NX"),
        );
        let mut second = first.clone();
        second.config.id = "b".into();
        second.config.vi_guard.block_buy_on_vi = true;
        insert(&manager, "live-order", vec![first.clone(), second.clone()]);
        let document = manager.realtime_demand_document().await;
        assert_eq!(document["symbols"].as_array().unwrap().len(), 1);
        assert_eq!(document["symbols"][0]["required_vi_axes"], json!(["nxt"]));

        first.config.enabled = false;
        insert(&manager, "live-order", vec![first.clone(), second.clone()]);
        assert_eq!(manager.realtime_demand_document().await, document);
        second.config.vi_guard.block_buy_on_vi = false;
        insert(&manager, "live-order", vec![first.clone(), second.clone()]);
        let document = manager.realtime_demand_document().await;
        assert!(document["symbols"][0].get("required_vi_axes").is_none());

        first.config.enabled = true;
        for (job, venue) in [(&mut first, "NXT"), (&mut second, "KRX")] {
            job.config.market_session = Some("UN".into());
            job.config.execution_policy.venue_routing = Some("fixed".into());
            job.config.execution_policy.fixed_venue = Some(venue.into());
        }
        insert(&manager, "live-order", vec![first.clone(), second.clone()]);
        let document = manager.realtime_demand_document().await;
        assert_eq!(document["symbols"].as_array().unwrap().len(), 1);
        assert_eq!(
            document["symbols"][0]["required_orderbook_axes"],
            json!(["krx", "nxt"])
        );

        insert(&manager, "live-order", vec![second, first]);
        let reordered = manager.realtime_demand_document().await;
        assert_eq!(
            serde_json::to_vec_pretty(&reordered).unwrap(),
            serde_json::to_vec_pretty(&document).unwrap()
        );
    }

    #[tokio::test]
    async fn demand_with_an_unconfirmed_required_axis_is_unavailable_not_partial() {
        // Each required row below lacks one axis; none may be guessed or dropped
        // quietly, and the other symbols must not be published as the full plan.
        for (stocks, session, missing) in [
            (json!([{"code": "005930"}]), json!("J"), "confirmed_listing"),
            (json!([{"code": "005930", "exchange": "kospi"}]), json!(null), "market_session"),
            (json!([{"code": "005930", "exchange": "kospi"}]), json!("regular"), "market_session"),
            (json!([{"code": "AAPL"}]), json!("regular"), "confirmed_listing"),
            (json!([{"code": "AAPL", "exchange": "NAS"}]), json!("J"), "market_session"),
        ] {
            let manager = WatchBotManager::default();
            insert(
                &manager,
                "live-order",
                vec![
                    job_in_session("ok", true, false, json!([{"code": "000660", "exchange": "kospi"}]), json!("J")),
                    job_in_session("bad", true, false, stocks.clone(), session.clone()),
                ],
            );
            let mut document = manager.realtime_demand_document().await;
            assert_eq!(document["status"], "unavailable", "{stocks} {session}");
            assert_eq!(document["unavailable"][0]["missing"], missing, "{stocks} {session}");
            assert!(document.get("symbols").is_none(), "{stocks} {session}: rows published");
            // A holding cannot turn the unavailable document into a plan.
            merge_holding_demand(
                &mut document,
                &[HoldingDemand {
                    market: "kr".into(),
                    symbol: "035720".into(),
                    exchange: String::new(),
                    quantity: Some(1.0),
                    quantity_decimal: None,
                }],
            );
            assert!(document.get("symbols").is_none());
        }
    }
}
