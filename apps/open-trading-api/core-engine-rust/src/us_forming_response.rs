//! UC-2 D display only: API observed active prefix; regular/after provider D.
//! Values never enter canonical candles or persistence. In-memory preservation
//! is fenced by identity and request generation, not response completion order.
use crate::{
    provider_minute_cache::SupplyWindow,
    session_display_candle::{DisplayBarKind, DisplayOhlcv},
    us_forming_session::{
        AttachmentDecision, AttachmentRequest, DailyKey, DailyPeriod, FormingSession, SessionCode,
    },
    us_session_authority::DeskAuthorityContext,
};
use anyhow::Result;
use chrono::NaiveDate;
use serde_json::{json, Value};
use std::{
    collections::HashMap,
    sync::{Arc, LazyLock, Mutex},
};
pub(crate) const CONTRACT: &str = "uc2_session_forming_v1";
pub(crate) const REQUEST_TOKEN: &str = "uc2_v1";
/// UC-4: renewal of an expired F lifetime between periodic checks. It reuses
/// the last g3203 observation of the same identity and NEVER calls the
/// provider (0 LS calls); the next periodic check re-completes under budget.
pub(crate) const RENEW_TOKEN: &str = "uc4_renew_v1";
const FAILURE_VALID_SECS: i64 = 30;
const QUOTE_SEED_SOURCE: &str = "quote_seed";
const PROVIDER_DAILY_TR: &str = "g3204";

#[derive(Clone)]
pub(crate) struct FormingRequest {
    pub symbol: String,
    pub listing_exchange: Option<String>,
    pub exchcd: String,
    pub include_today: bool,
    pub explicit_to: Option<NaiveDate>,
    pub unsupported: bool,
    /// UC-4 renewal (`RENEW_TOKEN`): reuse only, never fetch.
    pub renew: bool,
}
#[derive(Default)]
struct Preserved {
    identity: String,
    issued: u64,
    value: Option<Value>,
}
static PRESERVED: LazyLock<Mutex<HashMap<String, Preserved>>> =
    LazyLock::new(|| Mutex::new(HashMap::new()));
type SourceSlot = Arc<tokio::sync::Mutex<Option<crate::ls_rest::OverseasChartFetch>>>;
static SOURCES: LazyLock<Mutex<HashMap<String, SourceSlot>>> =
    LazyLock::new(|| Mutex::new(HashMap::new()));

fn remember_complete_source(
    cached: &mut Option<crate::ls_rest::OverseasChartFetch>,
    fetched: &crate::ls_rest::OverseasChartFetch,
    complete: bool,
) {
    if complete {
        *cached = Some(fetched.clone());
    }
}

fn issue(key: &str, identity: &str, generation: u64) {
    let mut map = PRESERVED.lock().unwrap_or_else(|e| e.into_inner());
    if map.len() > 1024 {
        map.clear();
    }
    let p = map.entry(key.into()).or_default();
    if generation > p.issued {
        if p.identity != identity {
            p.value = None;
        }
        p.identity = identity.into();
        p.issued = generation;
    }
}
fn retain(key: &str, identity: &str, generation: u64, value: Option<Value>) -> bool {
    let mut map = PRESERVED.lock().unwrap_or_else(|e| e.into_inner());
    let Some(p) = map.get_mut(key) else {
        return false;
    };
    if p.identity != identity || p.issued != generation {
        return false;
    }
    // UC-4 N-2: an API error, a budget refusal or an incomplete walk is not a
    // new observation. It never erases the last observed prefix (F-4 value);
    // only a newer complete prefix replaces it, and `issue` drops it when the
    // identity (session instance) changes.
    if value.is_some() {
        p.value = value;
    }
    true
}
fn paused(key: &str, identity: &str, generation: u64, before: i64) -> Option<Value> {
    let map = PRESERVED.lock().unwrap_or_else(|e| e.into_inner());
    let p = map.get(key)?;
    if p.identity != identity || p.issued != generation {
        return None;
    }
    p.value
        .clone()
        .filter(|v| v["window_end"].as_i64().is_some_and(|t| t <= before))
}
fn supply_block(source: &str, pause: Option<&SupplyWindow>) -> Value {
    json!({"source":source,"state":if pause.is_some(){"supply_unavailable"}else{"unknown"},"reason":pause.map(|p|&p.reason),"window_id":pause.map(|p|&p.id),"window_start":pause.map(|p|p.start_ts),"window_end":pause.map(|p|p.end_ts_exclusive),"policy_revision":pause.map(|_|crate::provider_minute_cache::supply_revision()),"evidence_sha256":pause.map(|_|crate::provider_minute_cache::supply_evidence_sha256())})
}

pub(crate) async fn attach(
    body: &mut Value,
    data_root: &str,
    ls: Option<&crate::ls_rest::LsAuth>,
    slots: &tokio::sync::Semaphore,
    request: &FormingRequest,
    stale: bool,
    as_of: i64,
) {
    let generation = crate::us_chart_observation::next_generation();
    let context = request
        .listing_exchange
        .as_deref()
        .ok_or_else(|| anyhow::anyhow!("listing_exchange_required"))
        .and_then(|exchange| {
            crate::us_session_authority::desk_context(
                data_root,
                exchange,
                as_of,
                &[crate::us_session::at(as_of).trading_date],
            )
        });
    let mut block =
        attach_context(body, context, ls, slots, request, stale, as_of, generation).await;
    block["request_generation"] = json!(generation);
    body["session_forming"] = block;
}
#[allow(clippy::too_many_arguments)]
async fn attach_context(
    body: &Value,
    context: Result<DeskAuthorityContext>,
    ls: Option<&crate::ls_rest::LsAuth>,
    slots: &tokio::sync::Semaphore,
    r: &FormingRequest,
    stale: bool,
    as_of: i64,
    generation: u64,
) -> Value {
    if r.unsupported {
        return failure(as_of, "unsupported_forming_request");
    }
    let context = match context {
        Ok(c) => c,
        Err(error) => return failure(as_of, &error_class(&error, "authority_unavailable")),
    };
    let session = match crate::us_forming_session::from_context(&r.symbol, &context) {
        Ok(s) => s,
        Err(error) => return failure(as_of, &error_class(&error, "identity_unavailable")),
    };
    let mut block = identity_block(&session, as_of);
    let key = format!(
        "{}:{}:{}",
        r.exchcd,
        r.listing_exchange.as_deref().unwrap_or(""),
        r.symbol
    );
    let identity = serde_json::to_string(&session.preservation_key).unwrap_or_default();
    issue(&key, &identity, generation);
    let base = BaseDaily::from_body(body);
    let decision = crate::us_forming_session::attachment_decision(
        &session,
        AttachmentRequest {
            period: "D",
            include_today: r.include_today,
            explicit_to: r.explicit_to,
        },
        &base.finalized_official(&r.symbol),
    );
    if decision != AttachmentDecision::Eligible {
        block["state"] = json!(match session.identity.session_code {
            SessionCode::Closed => "closed",
            SessionCode::Unknown => "unknown",
            _ => "unavailable",
        });
        block["reason"] = json!("session_not_eligible");
        return block;
    }
    block["attachment"] = json!("eligible");
    if stale {
        block["reason"] = json!("base_response_stale");
        return block;
    }
    if matches!(
        session.identity.session_code,
        SessionCode::Regular | SessionCode::After
    ) {
        let observation = base.provider_observation();
        return match crate::us_forming_provider::produce(&session, &observation) {
            Ok(d) => provider_block(block, &session, &observation, d),
            Err(_) => failure(as_of, "provider_unavailable"),
        };
    }
    let Some(window) = context
        .windows
        .iter()
        .find(|w| Some(w.session_start_ts) == session.identity.session_start_ts)
    else {
        return failure(as_of, "session_window_missing");
    };
    let policy = crate::provider_minute_cache::supply_windows(
        "LS",
        "g3203",
        &r.symbol,
        "1m",
        &window.trading_date,
    )
    .into_iter()
    .find(|p| p.start_ts < as_of && p.end_ts_exclusive > window.session_start_ts);
    if let Some(policy) = policy {
        if let Some(old) = paused(&key, &identity, generation, policy.start_ts) {
            for field in [
                "forming_bar",
                "window_start",
                "window_end",
                "data_as_of",
                "observed_one_minute_count",
                "evidence_generation",
                "api_authority_before",
                "observed_at",
            ] {
                block[field] = old[field].clone();
            }
            block["reason"] = json!("last_observed_prefix");
        } else {
            block["reason"] = json!("no_observed_prefix");
        }
        block["state"] = json!("supply_paused");
        block["bar_kind"] = json!("own_feed_aggregate");
        block["price_basis"] = json!("raw");
        block["supply"] = supply_block("g3203", Some(policy));
        block["data_as_of_reason"] = json!("provider_asof_unknown");
        block["verified_no_trade_count"] = json!(0);
        return block;
    }
    let slot = {
        let mut map = SOURCES.lock().unwrap_or_else(|e| e.into_inner());
        if map.len() > 1024 {
            map.clear();
        }
        map.entry(format!("{key}:{identity}"))
            .or_insert_with(|| Arc::new(tokio::sync::Mutex::new(None)))
            .clone()
    };
    let mut cached = slot.lock().await;
    let cached_f = cached.as_ref().filter(|f| {
        !crate::us_chart_lane::validation()
            && f.completed_at.is_some_and(|t| as_of >= t && (r.renew || as_of - t < 20))
    });
    let fetched = if let Some(f) = cached_f {
        Ok(f.clone())
    } else if r.renew {
        Err(anyhow::anyhow!("renewal_observation_unavailable"))
    } else if let Some(ls) = ls {
        let start = session
            .minute_queries
            .first()
            .map(|q| q.et_date.format("%Y%m%d").to_string())
            .unwrap_or_default();
        let end = session
            .minute_queries
            .last()
            .map(|q| q.et_date.format("%Y%m%d").to_string())
            .unwrap_or_default();
        let _slot = slots.acquire().await.ok();
        match tokio::time::timeout(
            std::time::Duration::from_secs(12),
            ls.fetch_overseas_minute_chart(&r.exchcd, &r.symbol, 1, &start, &end, 4, None, None),
        )
        .await
        {
            Ok(v) => v,
            Err(_) => Err(anyhow::anyhow!("api_timeout")),
        }
    } else {
        Err(anyhow::anyhow!("api_unavailable"))
    };
    let f = match fetched {
        Ok(f) => f,
        Err(e) => {
            retain(&key, &identity, generation, None);
            let text = e.to_string();
            block["reason"] = json!(if text.contains("chart_validation_budget_exhausted") {
                "chart_validation_budget_exhausted"
            } else if text.contains("renewal_observation_unavailable") {
                "renewal_observation_unavailable"
            } else {
                "api_error"
            });
            return block;
        }
    };
    let c = crate::us_chart_observation::completion(&r.symbol, window, &f);
    // A failed walk is a recent attempt, never the source of a lifetime
    // renewal. Keep the last completed observation until this identity ends
    // or a newer successful re-completion replaces it.
    remember_complete_source(&mut cached, &f, c.window.complete);
    block["completion"] = json!(c);
    block["api_authority_before"] = json!(c.window.api_authority_before);
    block["window_start"] = json!(c.window.window_start);
    block["window_end"] = json!(c.window.window_end);
    block["bar_kind"] = json!("own_feed_aggregate");
    block["price_basis"] = json!("raw");
    block["data_as_of_reason"] = json!("provider_asof_unknown");
    block["data_as_of"] = Value::Null;
    block["observed_at"] = json!(f.completed_at);
    block["evidence_generation"] = json!(format!("api:{}", f.request_generation));
    block["observed_one_minute_count"] = json!(c.observed_one_minute_count);
    block["verified_no_trade_count"] = json!(0);
    block["required_prefix_count"] = json!((c.window.window_end - c.window.window_start) / 60);
    block["reason"] = json!(c.reason);
    block["supply"] = supply_block("g3203", None);
    block["valid_until"] = json!(session.valid_until.min(as_of + 30));
    block["retry_at"] = block["valid_until"].clone();
    if c.window.complete {
        let rows: Vec<_> = f
            .candles
            .iter()
            .filter(|r| r.ts >= c.window.window_start && r.ts < c.window.window_end)
            .collect();
        if let (Some(first), Some(last)) = (rows.first(), rows.last()) {
            block["forming_bar"] = json!(DisplayOhlcv {
                time: session.display_time.unwrap_or(0),
                open: first.open,
                high: rows
                    .iter()
                    .map(|r| r.high)
                    .fold(f64::NEG_INFINITY, f64::max),
                low: rows.iter().map(|r| r.low).fold(f64::INFINITY, f64::min),
                close: last.close,
                volume: rows.iter().map(|r| r.volume).sum()
            });
            block["state"] = json!("forming");
        }
    }
    let preserved = if c.window.complete {
        Some(block.clone())
    } else {
        None
    };
    if !retain(&key, &identity, generation, preserved) {
        return failure(as_of, "superseded_response");
    }
    block
}
pub(crate) fn failure(as_of: i64, reason: &str) -> Value {
    json!({
        "contract": CONTRACT,
        "schema_version": 1,
        "identity": null,
        "identity_key": null,
        "discard_previous": true,
        "as_of": as_of,
        "active_session": null,
        "session_state": null,
        "trading_date": null,
        "next_boundary_ts": null,
        "attachment": "identity_unavailable",
        "forming_bar": null,
        "state": "unavailable",
        "reason": reason,
        "bar_kind": null,
        "price_basis": null,
        "window_start": null,
        "window_end": null,
        "observed_one_minute_count": null,
        "verified_no_trade_count": null,
        "required_prefix_count": null,
        "evidence_generation": null,
        "data_as_of": null,
        "data_as_of_reason": "identity_unavailable",
        "observed_at": null,
        "valid_until": as_of.saturating_add(FAILURE_VALID_SECS),
        "retry_at": as_of.saturating_add(FAILURE_VALID_SECS),
        "calendar_generation": null,
        "slot_generation": null,
        "diagnostics": null,
        "supply": null,
    })
}

fn error_class(error: &anyhow::Error, fallback: &str) -> String {
    let raw = error.to_string();
    if !raw.is_empty()
        && raw.len() <= 64
        && raw.bytes().all(|b| b.is_ascii_lowercase() || b == b'_')
    {
        raw
    } else {
        fallback.into()
    }
}

fn identity_block(session: &FormingSession, as_of: i64) -> Value {
    let identity = &session.identity;
    let identity_json = json!({
        "schema": identity.schema,
        "symbol": identity.symbol,
        "period": "D",
        "trading_date": identity.trading_date.map(|d| d.to_string()),
        "session_code": identity.session_code,
        "session_start_ts": identity.session_start_ts,
        "authority_generation": identity.authority_generation,
    });
    let identity_key =
        crate::intraday_generation::hash(&json!(["n15-r3-2-identity.v1", identity_json])).ok();
    let window = session.session_window;
    json!({
        "contract": CONTRACT,
        "schema_version": 1,
        "identity": identity_json,
        "identity_key": identity_key,
        // Every response replaces the previous F wholesale (no field merge).
        "discard_previous": true,
        "as_of": as_of,
        "active_session": match identity.session_code {
            SessionCode::Daytime | SessionCode::Premarket | SessionCode::Regular | SessionCode::After => json!(identity.session_code),
            _ => Value::Null,
        },
        "session_state": match identity.session_code {
            SessionCode::Closed => "closed",
            SessionCode::Unknown => "unknown",
            SessionCode::Unavailable => "unavailable",
            _ => "open",
        },
        "trading_date": identity.trading_date.map(|d| d.to_string()),
        "next_boundary_ts": window.map(|w| w.window_end).unwrap_or(session.valid_until),
        "attachment": null,
        "forming_bar": null,
        "state": "unavailable",
        "reason": null,
        "bar_kind": null,
        "price_basis": null,
        "window_start": window.map(|w| w.window_start),
        "window_end": window.map(|w| w.window_end),
        "observed_one_minute_count": null,
        "verified_no_trade_count": null,
        "required_prefix_count": null,
        "evidence_generation": null,
        "data_as_of": null,
        "data_as_of_reason": "no_display_value",
        "observed_at": null,
        "valid_until": session.valid_until,
        "retry_at": session.valid_until,
        "calendar_generation": session.calendar_generation,
        "slot_generation": session.slot_generation,
        "diagnostics": null,
        "supply": null,
    })
}

fn provider_block(
    mut block: Value,
    session: &FormingSession,
    observation: &crate::us_forming_provider::ProviderDailyObservation,
    display: crate::session_display_candle::SessionDisplayCandle,
) -> Value {
    let seed = display.bar_kind == DisplayBarKind::QuoteSeed;
    // R3-3: the provider D keeps its own freshness/stop reason. The g3203
    // minute supply policy is never consulted here (a 1m gap is not a D gap).
    block["supply"] = supply_block(
        if seed {
            QUOTE_SEED_SOURCE
        } else {
            PROVIDER_DAILY_TR
        },
        None,
    );
    block["bar_kind"] = json!(display.bar_kind);
    block["state"] = json!(display.state);
    block["reason"] = json!(display.reason);
    block["price_basis"] = json!(display.price_basis);
    block["window_start"] = json!(display.window_start);
    block["window_end"] = json!(display.window_end);
    block["data_as_of"] = json!(display.data_as_of);
    block["data_as_of_reason"] = json!("provider_asof_unknown");
    // Capture time of the shown row/seed, or when the no-row/error state was
    // observed. Never the trade-through time.
    block["observed_at"] = json!(display.observed_at);
    block["valid_until"] = json!(display.valid_until.min(session.valid_until));
    block["retry_at"] = json!(display.valid_until.min(session.valid_until));
    block["forming_bar"] = match display.forming_bar {
        Some(bar) if Some(bar.time) == session.display_time => json!(bar),
        Some(_) => {
            block["state"] = json!("unavailable");
            block["reason"] = json!("display_label_mismatch");
            Value::Null
        }
        None => Value::Null,
    };
    block["provider_finality"] = json!(observation.current_finality);
    // Authority facts behind the state/reason, for tooltips and diagnosis.
    block["provider_authority"] = json!({
        "display_session": display.identity.session_code,
        "price_basis_session": "regular",
        "current_bar_state": observation.current_state,
        "daily_leg": observation.daily_leg,
        "quote_seed": observation.quote_seed,
        "captured_at": observation.captured_at,
    });
    block
}

struct DailyObservation {
    ts: i64,
    trading_date: Option<String>,
    ohlcv: [f64; 5],
    origin: Option<String>,
}

/// The rendered D response is the only base input (no store/Candle types).
struct BaseDaily {
    rows: Vec<DailyObservation>,
    current_ts: Option<i64>,
    current_state: String,
    current_finality: String,
    captured_at: Option<i64>,
    state_as_of: Option<i64>,
    daily_leg: String,
    quote_seed: String,
}

fn rfc3339_epoch(value: &Value) -> Option<i64> {
    value
        .as_str()
        .and_then(|raw| chrono::DateTime::parse_from_rfc3339(raw).ok())
        .map(|at| at.timestamp())
}

impl BaseDaily {
    fn from_body(body: &Value) -> Self {
        let rows = body["candles"]
            .as_array()
            .map(|rows| {
                rows.iter()
                    .filter_map(|row| {
                        Some(DailyObservation {
                            ts: row["ts"].as_i64()?,
                            trading_date: row["trading_date"].as_str().map(str::to_string),
                            ohlcv: ["open", "high", "low", "close", "volume"]
                                .map(|key| row[key].as_f64().unwrap_or(f64::NAN)),
                            origin: row["origin"].as_str().map(str::to_string),
                        })
                    })
                    .collect()
            })
            .unwrap_or_default();
        Self {
            rows,
            current_ts: body["current_bar_ts"].as_i64(),
            current_state: body["current_bar_state"].as_str().unwrap_or("").to_string(),
            current_finality: body["current_bar_finality"]
                .as_str()
                .unwrap_or("")
                .to_string(),
            captured_at: rfc3339_epoch(&body["provider_captured_at"]),
            state_as_of: rfc3339_epoch(&body["state_as_of"]),
            daily_leg: body["live_leg_outcome"].as_str().unwrap_or("").to_string(),
            quote_seed: body["quote_seed_outcome"]
                .as_str()
                .unwrap_or("")
                .to_string(),
        }
    }

    /// Typed input of the provider-D producer (R3-5). The current row is the
    /// base's own current bar; nothing is re-dated or recomputed here.
    fn provider_observation(&self) -> crate::us_forming_provider::ProviderDailyObservation {
        crate::us_forming_provider::ProviderDailyObservation {
            current_state: self.current_state.clone(),
            current_finality: self.current_finality.clone(),
            daily_leg: self.daily_leg.clone(),
            quote_seed: self.quote_seed.clone(),
            captured_at: self.captured_at,
            state_as_of: self.state_as_of,
            current_row: self.current_row().map(|row| {
                crate::us_forming_provider::ProviderDailyRow {
                    ts: row.ts,
                    trading_date: row.trading_date.clone(),
                    ohlcv: row.ohlcv,
                    origin: row.origin.clone(),
                }
            }),
        }
    }

    fn current_row(&self) -> Option<&DailyObservation> {
        let ts = self.current_ts?;
        self.rows
            .iter()
            .rev()
            .find(|row| row.ts == ts)
            .filter(|row| row.ohlcv.iter().all(|v| v.is_finite()))
    }

    /// Rows the base already treats as settled: every non-current row, and the
    /// current row only once the provider declares it final. A same-key F is
    /// then a duplicate and must yield to the official D.
    fn finalized_official(&self, symbol: &str) -> Vec<DailyKey> {
        self.rows
            .iter()
            .filter(|row| Some(row.ts) != self.current_ts || self.current_finality == "final")
            .filter_map(|row| {
                Some(DailyKey {
                    symbol: symbol.to_string(),
                    period: DailyPeriod::D,
                    trading_date: NaiveDate::parse_from_str(
                        row.trading_date.as_deref()?,
                        "%Y-%m-%d",
                    )
                    .ok()?,
                })
            })
            .collect()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        ls_rest::{EndSignal, OverseasCandle, OverseasChartFetch},
        us_session_authority::{Authority, DeskSessionWindow},
    };
    fn epoch(s: &str) -> i64 {
        chrono::DateTime::parse_from_rfc3339(s).unwrap().timestamp()
    }
    fn context(start: i64, at: i64, code: &str) -> DeskAuthorityContext {
        let date = crate::us_session::at(start).trading_date;
        let mut a = Authority::empty("NAS", at, "open", "synthetic");
        a.valid_until = at + 30;
        a.trading_date = Some(date.clone());
        a.active_session = Some(code.into());
        a.session_start_ts = Some(start);
        a.authority_generation = Some(format!("authority:{start}"));
        a.calendar_generation = Some("calendar".into());
        a.slot_generation = Some("slot".into());
        a.calendar_state = Some(crate::wts_calendar::types::CalendarState::ConfirmedOpen);
        DeskAuthorityContext {
            authority: a,
            windows: vec![DeskSessionWindow {
                trading_date: date,
                session: code.into(),
                session_start_ts: start,
                end_ts: start + 8 * 3600,
                calendar_generation: "calendar".into(),
                slot_generation: "slot".into(),
            }],
            calendar_generation: "calendar".into(),
            slot_generation: "slot".into(),
        }
    }
    fn request(symbol: &str) -> FormingRequest {
        FormingRequest {
            symbol: symbol.into(),
            listing_exchange: Some("NAS".into()),
            exchcd: "82".into(),
            include_today: true,
            explicit_to: None,
            unsupported: false,
            renew: false,
        }
    }
    fn cache(r: &FormingRequest, c: &DeskAuthorityContext, parse_errors: usize) {
        let s = crate::us_forming_session::from_context(&r.symbol, c).unwrap();
        let start = s.identity.session_start_ts.unwrap();
        let row = |ts, price, volume| OverseasCandle {
            ts,
            local_date: "20260909".into(),
            local_time: "040100".into(),
            session: Some("premarket"),
            trading_date: s.identity.trading_date.unwrap().to_string(),
            open: price,
            high: price + 2.0,
            low: price - 1.0,
            close: price + 1.0,
            volume,
            amount: 0.0,
        };
        let f = OverseasChartFetch {
            tr: "g3203".into(),
            first_page_requested_at: Some(c.authority.as_of),
            completed_at: Some(c.authority.as_of),
            request_generation: 99,
            requested_start_date: "20260801".into(),
            parse_errors,
            end_signal: Some(EndSignal::NoData),
            candles: vec![row(start + 60, 100.0, 7.0), row(start + 120, 103.0, 4.0)],
            ..Default::default()
        };
        let identity = serde_json::to_string(&s.preservation_key).unwrap();
        SOURCES.lock().unwrap().insert(
            format!(
                "{}:{}:{}:{identity}",
                r.exchcd,
                r.listing_exchange.as_deref().unwrap_or(""),
                r.symbol
            ),
            Arc::new(tokio::sync::Mutex::new(Some(f))),
        );
    }
    #[tokio::test]
    async fn uc2_active_prefix_observed_not_proven_and_reconnect_refetches() {
        let start = epoch("2026-09-09T04:00:00-04:00");
        let r = request("UC2A");
        let c = context(start, start + 180, "premarket");
        cache(&r, &c, 0);
        let slots = tokio::sync::Semaphore::new(2);
        let b = attach_context(
            &json!({}),
            Ok(c.clone()),
            None,
            &slots,
            &r,
            false,
            start + 180,
            100,
        )
        .await;
        assert_eq!(b["state"], "forming");
        assert_eq!(b["reason"], "api_observed");
        assert_eq!(b["forming_bar"]["volume"], 11.0);
        assert_eq!(b["forming_bar"]["open"], 100.0);
        assert!(b["data_as_of"].is_null());
        assert_eq!(b["data_as_of_reason"], "provider_asof_unknown");
        assert_eq!(b["verified_no_trade_count"], 0);
        let b = crate::us_chart_lane::VALIDATION
            .scope(
                true,
                attach_context(&json!({}), Ok(c), None, &slots, &r, false, start + 180, 101),
            )
            .await;
        assert_eq!(
            b["reason"], "api_error",
            "reconnect cannot reuse the successful cached walk"
        );
        assert!(b["forming_bar"].is_null());
    }
    #[tokio::test]
    async fn uc2_parsing_failure_and_holiday_never_publish_a_bar() {
        let start = epoch("2026-09-09T04:00:00-04:00");
        let r = request("UC2B");
        let c = context(start, start + 180, "premarket");
        cache(&r, &c, 1);
        let slots = tokio::sync::Semaphore::new(2);
        let b = attach_context(&json!({}), Ok(c), None, &slots, &r, false, start + 180, 102).await;
        assert_eq!(b["reason"], "parsing_failed");
        assert!(b["forming_bar"].is_null());
        let a = Authority::empty("NAS", start + 200, "closed", "confirmed_closed");
        let c = DeskAuthorityContext {
            authority: a,
            windows: vec![],
            calendar_generation: "calendar".into(),
            slot_generation: "slot".into(),
        };
        let b = attach_context(&json!({}), Ok(c), None, &slots, &r, false, start + 200, 103).await;
        assert_eq!(b["state"], "closed");
        assert!(b["forming_bar"].is_null());
    }
    #[tokio::test]
    async fn uc2_supply_pause_preserves_value_window_and_unknown_provider_asof() {
        let start = epoch("2026-08-06T20:00:00-04:00");
        let before = epoch("2026-08-07T03:19:00-04:00");
        let after = epoch("2026-08-07T03:30:00-04:00");
        let r = request("NFLX");
        let c = context(start, before, "daytime");
        cache(&r, &c, 0);
        let slots = tokio::sync::Semaphore::new(2);
        let first = attach_context(&json!({}), Ok(c), None, &slots, &r, false, before, 200).await;
        assert_eq!(first["state"], "forming");
        let b = attach_context(
            &json!({}),
            Ok(context(start, after, "daytime")),
            None,
            &slots,
            &r,
            false,
            after,
            201,
        )
        .await;
        assert_eq!(b["state"], "supply_paused");
        assert_eq!(b["reason"], "last_observed_prefix");
        for field in ["forming_bar", "window_end", "data_as_of", "observed_at"] {
            assert_eq!(b[field], first[field], "{field}");
        }
        let next = epoch("2026-08-07T04:00:00-04:00");
        let b = attach_context(
            &json!({}),
            Ok(context(next, next + 180, "premarket")),
            None,
            &slots,
            &r,
            false,
            next + 180,
            202,
        )
        .await;
        assert!(b["forming_bar"].is_null());
        assert_ne!(b["reason"], "last_observed_prefix");
    }
    /// UC-4 N-2: an API error, a budget refusal or an incomplete walk after a
    /// complete prefix keeps that prefix, so a following policy gap still
    /// shows the last observed prefix (F-4) instead of "no observed prefix".
    #[tokio::test]
    async fn uc4_error_budget_and_incomplete_keep_the_last_observed_prefix() {
        let start = epoch("2026-08-06T20:00:00-04:00");
        let before = epoch("2026-08-07T03:19:00-04:00");
        let after = epoch("2026-08-07T03:30:00-04:00");
        // Same dated NFLX policy, but its own preservation key (NYS/81), so the
        // generations here never race the UC-2 test's 82/NAS key.
        let mut r = request("NFLX");
        r.exchcd = "81".into();
        r.listing_exchange = Some("NYS".into());
        let c = context(start, before, "daytime");
        let slots = tokio::sync::Semaphore::new(2);
        for (round, failure) in ["api_error", "budget", "incomplete"].into_iter().enumerate() {
            let generation = 300 + round as u64 * 10;
            cache(&r, &c, 0);
            let first = attach_context(&json!({}), Ok(c.clone()), None, &slots, &r, false, before, generation).await;
            assert_eq!(first["state"], "forming", "{failure}");
            let failed = match failure {
                // No provider client + validation → the cached walk is not reused.
                "api_error" => {
                    crate::us_chart_lane::VALIDATION
                        .scope(true, attach_context(&json!({}), Ok(c.clone()), None, &slots, &r, false, before, generation + 1))
                        .await
                }
                "budget" => {
                    let lane = crate::us_chart_lane::test_lane(0.2, 0, std::time::Duration::ZERO);
                    let client = crate::ls_rest::LsAuth::test_fixture_at("http://127.0.0.1:1");
                    crate::us_chart_lane::TEST_LANE
                        .scope(lane, crate::us_chart_lane::VALIDATION.scope(true, attach_context(&json!({}), Ok(c.clone()), Some(&client), &slots, &r, false, before, generation + 1)))
                        .await
                }
                _ => {
                    cache(&r, &c, 1); // parsing error → incomplete
                    attach_context(&json!({}), Ok(c.clone()), None, &slots, &r, false, before, generation + 1).await
                }
            };
            assert!(failed["forming_bar"].is_null(), "{failure}: {failed:#}");
            if failure == "budget" {
                assert_eq!(failed["reason"], "chart_validation_budget_exhausted");
            }
            let paused = attach_context(
                &json!({}),
                Ok(context(start, after, "daytime")),
                None,
                &slots,
                &r,
                false,
                after,
                generation + 2,
            )
            .await;
            assert_eq!(paused["state"], "supply_paused", "{failure}");
            assert_eq!(paused["reason"], "last_observed_prefix", "{failure}: prefix kept");
            assert_eq!(paused["forming_bar"], first["forming_bar"], "{failure}");
        }
    }

    /// UC-4 renewal: an expired F is re-issued from the last observation of
    /// the same identity with no provider call, even past the old age cap;
    /// nothing reusable for another identity → an explicit unavailable reason.
    #[tokio::test]
    async fn uc4_renewal_reuses_observation_and_never_fetches() {
        let start = epoch("2026-09-09T04:00:00-04:00");
        let mut r = request("UC4R");
        r.renew = true;
        let c = context(start, start + 180, "premarket");
        cache(&r, &c, 0);
        let slots = tokio::sync::Semaphore::new(2);
        // 200 s after the observation: a normal request would refetch (20 s),
        // a renewal reuses it. The client points at a dead port: any call fails.
        let client = crate::ls_rest::LsAuth::test_fixture_at("http://127.0.0.1:1");
        let at = start + 180 + 200;
        let b = attach_context(&json!({}), Ok(context(start, at, "premarket")), Some(&client), &slots, &r, false, at, 400).await;
        assert_eq!(b["state"], "forming", "{b:#}");
        assert_eq!(b["evidence_generation"], "api:99");
        assert_eq!(b["api_authority_before"], (start + 180).div_euclid(60) * 60);
        assert_eq!(b["valid_until"], at + 30);
        let late = start + 180 + 300;
        let b = attach_context(&json!({}), Ok(context(start, late, "premarket")), Some(&client), &slots, &r, false, late, 401).await;
        assert_eq!(b["state"], "forming");
        assert_eq!(b["evidence_generation"], "api:99");
        assert_eq!(b["valid_until"], late + 30);
        let missing = request("UC4R-NO-SOURCE");
        let b = attach_context(&json!({}), Ok(context(start, late, "premarket")), Some(&client), &slots,
            &FormingRequest { renew: true, ..missing }, false, late, 402).await;
        assert_eq!(b["reason"], "renewal_observation_unavailable");
        assert!(b["forming_bar"].is_null());
    }

    #[tokio::test]
    async fn uc4_failed_walk_then_renewal_keeps_last_success_until_recompletion() {
        let start = epoch("2026-09-09T04:00:00-04:00");
        let r = request("UC4R2");
        let c = context(start, start + 180, "premarket");
        cache(&r, &c, 0);
        let slots = tokio::sync::Semaphore::new(2);
        let first = attach_context(&json!({}), Ok(c.clone()), None, &slots, &r, false, start + 180, 500).await;
        assert_eq!(first["state"], "forming");
        let identity = serde_json::to_string(&crate::us_forming_session::from_context(&r.symbol, &c).unwrap().preservation_key).unwrap();
        let key = format!("{}:{}:{}:{identity}", r.exchcd, r.listing_exchange.as_deref().unwrap(), r.symbol);
        let slot = SOURCES.lock().unwrap().get(&key).unwrap().clone();
        for reason in ["parsing_failed", "pagination_incomplete"] {
            let mut cached = slot.lock().await;
            let mut failed = cached.as_ref().unwrap().clone();
            if reason == "parsing_failed" {
                failed.parse_errors = 1;
            } else {
                failed.end_signal = None;
                failed.truncated = true;
            }
            let window = c.windows.first().unwrap();
            let verdict = crate::us_chart_observation::completion(&r.symbol, window, &failed);
            assert_eq!(verdict.reason, reason);
            remember_complete_source(&mut cached, &failed, verdict.window.complete);
            assert_eq!(cached.as_ref().unwrap().parse_errors, 0);
            assert!(cached.as_ref().unwrap().end_signal.is_some());
        }
        // Longer than the former 240 s cap: a failed periodic walk must not
        // remove this same-session prefix before a successful re-completion.
        let at = start + 180 + 300;
        let mut renew = request("UC4R2");
        renew.renew = true;
        let renewed = attach_context(&json!({}), Ok(context(start, at, "premarket")), None, &slots, &renew, false, at, 501).await;
        assert_eq!(renewed["state"], "forming", "{renewed:#}");
        assert_eq!(renewed["forming_bar"], first["forming_bar"]);
        assert_eq!(renewed["evidence_generation"], first["evidence_generation"]);
        assert_eq!(renewed["api_authority_before"], first["api_authority_before"]);
        assert_eq!(renewed["valid_until"], at + 30);
        let mut cached = slot.lock().await;
        let mut recovered = cached.as_ref().unwrap().clone();
        recovered.request_generation = 100;
        recovered.completed_at = Some(at + 1);
        recovered.first_page_requested_at = Some(at + 1);
        recovered.candles[0].volume = 20.0;
        let verdict = crate::us_chart_observation::completion(&r.symbol, c.windows.first().unwrap(), &recovered);
        assert!(verdict.window.complete);
        remember_complete_source(&mut cached, &recovered, verdict.window.complete);
        drop(cached);
        let after = at + 20;
        let replaced = attach_context(&json!({}), Ok(context(start, after, "premarket")), None, &slots, &renew, false, after, 502).await;
        assert_eq!(replaced["state"], "forming");
        assert_eq!(replaced["evidence_generation"], "api:100");
        assert_eq!(replaced["forming_bar"]["volume"], 24.0);
    }

    #[test]
    fn uc2_latest_issued_rejects_late_correction_and_previous_session() {
        let key = "uc2-generation-test";
        issue(key, "pre", 1);
        issue(key, "pre", 2);
        assert!(retain(
            key,
            "pre",
            2,
            Some(json!({"window_end":120,"forming_bar":{"close":11}}))
        ));
        assert!(!retain(
            key,
            "pre",
            1,
            Some(json!({"window_end":120,"forming_bar":{"close":9}}))
        ));
        assert_eq!(
            paused(key, "pre", 2, 180).unwrap()["forming_bar"]["close"],
            11
        );
        issue(key, "regular", 3);
        assert!(paused(key, "regular", 3, 180).is_none());
        assert!(!retain(key, "pre", 2, None));
    }
}
