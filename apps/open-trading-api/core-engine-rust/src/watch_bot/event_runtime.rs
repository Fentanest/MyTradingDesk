use std::collections::{BTreeMap, VecDeque};

use chrono::DateTime;
use serde_json::Value;

use crate::graph_runtime::interpreter::RuntimeGraphEvent;
use crate::graph_runtime::model::WATCH_BOT_GRAPH_TRIGGERS;

use super::{
    now_rfc3339, WatchBotPersistedJob, WatchBotRuntimeEventEnvelope, WatchBotRuntimeEventRecord,
};

const MAX_PROCESSED_RUNTIME_EVENTS: usize = 4_096;
const MAX_RUNTIME_EVENT_ATTEMPTS: u32 = 5;
pub(super) const MAX_RUNTIME_EVENT_QUEUE: usize = 1_024;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) enum RuntimeEventAccept {
    Accepted,
    Duplicate,
}

/// Per-job serial ingress buffer. Fill and lifecycle events are never dropped or
/// reordered. Only adjacent quote bursts may replace an older pending quote for
/// the same symbol; a non-quote event is an ordering barrier.
#[derive(Debug)]
pub(super) struct RuntimeEventQueue {
    events: VecDeque<WatchBotRuntimeEventEnvelope>,
    max_events: usize,
    coalesced_quotes: u64,
}

impl Default for RuntimeEventQueue {
    fn default() -> Self {
        Self {
            events: VecDeque::new(),
            max_events: MAX_RUNTIME_EVENT_QUEUE,
            coalesced_quotes: 0,
        }
    }
}

impl RuntimeEventQueue {
    pub(super) fn push(&mut self, event: WatchBotRuntimeEventEnvelope) -> Result<(), String> {
        validate_runtime_event(&event)?;
        if event.kind == "quote_tick" {
            for pending in self.events.iter_mut().rev() {
                if pending.kind != "quote_tick" {
                    break;
                }
                if pending.symbol.eq_ignore_ascii_case(&event.symbol)
                    && quote_bucket(pending) == quote_bucket(&event)
                {
                    merge_quote_event(pending, event);
                    self.coalesced_quotes = self.coalesced_quotes.saturating_add(1);
                    return Ok(());
                }
            }
        }
        if self.events.len() >= self.max_events {
            return Err(format!(
                "runtime event queue reached its bounded capacity ({})",
                self.max_events
            ));
        }
        self.events.push_back(event);
        Ok(())
    }

    pub(super) fn pop(&mut self) -> Option<WatchBotRuntimeEventEnvelope> {
        self.events.pop_front()
    }

    pub(super) fn is_full(&self) -> bool {
        self.events.len() >= self.max_events
    }

    pub(super) fn len(&self) -> usize {
        self.events.len()
    }

    pub(super) fn coalesced_quotes(&self) -> u64 {
        self.coalesced_quotes
    }

    #[cfg(test)]
    fn with_max_events(max_events: usize) -> Self {
        Self {
            events: VecDeque::new(),
            max_events,
            coalesced_quotes: 0,
        }
    }
}

fn quote_bucket(event: &WatchBotRuntimeEventEnvelope) -> Option<i64> {
    event.data.get("bucket_ts").and_then(Value::as_i64)
}

fn merge_quote_event(
    pending: &mut WatchBotRuntimeEventEnvelope,
    mut latest: WatchBotRuntimeEventEnvelope,
) {
    if pending.data.is_empty() || latest.data.is_empty() {
        *pending = latest;
        return;
    }
    let first_open = positive_number(pending.data.get("open"));
    let high = positive_number(pending.data.get("high"))
        .into_iter()
        .chain(positive_number(latest.data.get("high")))
        .reduce(f64::max);
    let low = positive_number(pending.data.get("low"))
        .into_iter()
        .chain(positive_number(latest.data.get("low")))
        .reduce(f64::min);
    let volume = nonnegative_number(pending.data.get("trade_volume")).unwrap_or_default()
        + nonnegative_number(latest.data.get("trade_volume")).unwrap_or_default();
    if let Some(open) = first_open {
        latest.data.insert("open".to_string(), Value::from(open));
    }
    if let Some(high) = high {
        latest.data.insert("high".to_string(), Value::from(high));
    }
    if let Some(low) = low {
        latest.data.insert("low".to_string(), Value::from(low));
    }
    latest
        .data
        .insert("trade_volume".to_string(), Value::from(volume));
    *pending = latest;
}

fn positive_number(value: Option<&Value>) -> Option<f64> {
    value
        .and_then(Value::as_f64)
        .filter(|value| value.is_finite() && *value > 0.0)
}

fn nonnegative_number(value: Option<&Value>) -> Option<f64> {
    value
        .and_then(Value::as_f64)
        .filter(|value| value.is_finite() && *value >= 0.0)
}

pub(super) fn validate_runtime_event(event: &WatchBotRuntimeEventEnvelope) -> Result<(), String> {
    let kind = event.kind.trim().to_ascii_lowercase();
    if !WATCH_BOT_GRAPH_TRIGGERS.contains(&kind.as_str()) {
        return Err(format!("지원하지 않는 워치봇 사건입니다: {}", event.kind));
    }
    if event.symbol.trim().is_empty() {
        return Err("워치봇 사건의 symbol이 비어 있습니다".to_string());
    }
    if event.market != "kr" && event.market != "us" {
        return Err(format!(
            "워치봇 사건 market은 kr/us 중 하나여야 합니다: {}",
            event.market
        ));
    }
    parse_explicit_event_time("event_at", &event.event_at)?;
    parse_explicit_event_time("received_at", &event.received_at)?;
    if event.source.trim().is_empty() {
        return Err("워치봇 사건의 source가 비어 있습니다".to_string());
    }

    if matches!(kind.as_str(), "order_fill" | "position_closed") {
        if event.provider.trim().is_empty() {
            return Err("fill 사건의 provider가 비어 있습니다".to_string());
        }
        if event.profile.trim().is_empty() && event.account.trim().is_empty() {
            return Err("fill 사건에는 profile 또는 account가 필요합니다".to_string());
        }
        required_text("order_id", event.order_id.as_deref())?;
        required_text("fill_id", event.fill_id.as_deref())?;
        match event.side.as_deref().map(str::trim) {
            Some(side) if side.eq_ignore_ascii_case("BUY") || side.eq_ignore_ascii_case("SELL") => {
            }
            _ => return Err("fill 사건의 side는 BUY/SELL이어야 합니다".to_string()),
        }
        if event.fill_qty.unwrap_or_default() == 0 {
            return Err("fill 사건의 증분 fill_qty는 0보다 커야 합니다".to_string());
        }
        if !event
            .fill_price
            .filter(|price| price.is_finite() && *price > 0.0)
            .is_some()
        {
            return Err("fill 사건의 fill_price는 유효한 양수여야 합니다".to_string());
        }
    } else if event.order_id.is_some()
        || event.fill_id.is_some()
        || event.side.is_some()
        || event.fill_qty.is_some()
        || event.fill_price.is_some()
    {
        return Err(format!(
            "{} 사건에는 fill 전용 필드를 실을 수 없습니다",
            event.kind
        ));
    }

    if kind == "quote_tick"
        && event
            .session
            .as_deref()
            .map(str::trim)
            .filter(|session| !session.is_empty())
            .is_none()
    {
        return Err("quote_tick 사건에는 명시적 시장 세션이 필요합니다".to_string());
    }
    Ok(())
}

fn parse_explicit_event_time(field: &str, value: &str) -> Result<(), String> {
    if value.trim().is_empty() || DateTime::parse_from_rfc3339(value).is_err() {
        return Err(format!(
            "워치봇 사건 {field}는 오프셋을 포함한 RFC3339 시각이어야 합니다: {value}"
        ));
    }
    Ok(())
}

fn required_text(field: &str, value: Option<&str>) -> Result<(), String> {
    if value
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .is_none()
    {
        return Err(format!("fill 사건의 {field}가 비어 있습니다"));
    }
    Ok(())
}

pub(super) fn runtime_event_dedupe_key(
    event: &WatchBotRuntimeEventEnvelope,
) -> Result<String, String> {
    validate_runtime_event(event)?;
    let identity = if matches!(event.kind.as_str(), "order_fill" | "position_closed") {
        vec![
            event.kind.as_str(),
            event.provider.as_str(),
            account_scope(event),
            event.order_id.as_deref().unwrap_or_default(),
            event.fill_id.as_deref().unwrap_or_default(),
        ]
    } else if event.kind == "quote_tick" {
        vec![
            event.kind.as_str(),
            event.provider.as_str(),
            event.market.as_str(),
            event.session.as_deref().unwrap_or_default(),
            event.symbol.as_str(),
            event.event_at.as_str(),
            event.received_at.as_str(),
            event.source.as_str(),
        ]
    } else {
        vec![
            event.kind.as_str(),
            event.provider.as_str(),
            event.market.as_str(),
            event.session.as_deref().unwrap_or_default(),
            event.symbol.as_str(),
            event.event_at.as_str(),
            event.source.as_str(),
        ]
    };
    Ok(identity
        .into_iter()
        .map(length_prefixed)
        .collect::<Vec<_>>()
        .join("|"))
}

fn account_scope(event: &WatchBotRuntimeEventEnvelope) -> &str {
    if event.account.trim().is_empty() {
        event.profile.as_str()
    } else {
        event.account.as_str()
    }
}

fn length_prefixed(value: &str) -> String {
    format!("{}:{value}", value.len())
}

/// Append this record to a private workspace candidate. The caller persists and
/// fsyncs that candidate before publishing it to the shared manager state.
pub(super) fn accept_runtime_event(
    job: &mut WatchBotPersistedJob,
    event: WatchBotRuntimeEventEnvelope,
) -> Result<RuntimeEventAccept, String> {
    let dedupe_key = runtime_event_dedupe_key(&event)?;
    if job
        .runtime_events
        .iter()
        .any(|record| record.dedupe_key == dedupe_key)
    {
        return Ok(RuntimeEventAccept::Duplicate);
    }
    job.runtime_events.push(WatchBotRuntimeEventRecord {
        dedupe_key,
        status: "accepted".to_string(),
        event,
        accepted_at: now_rfc3339(),
        processed_at: None,
        attempts: 0,
        last_error: None,
    });
    compact_runtime_event_ledger(&mut job.runtime_events);
    Ok(RuntimeEventAccept::Accepted)
}

/// Derive the strategy lifecycle event from the exact incremental sell fill
/// that changed this job's own ledger position from positive to flat. Account
/// holdings and periodic REST snapshots are deliberately not inputs here.
pub(super) fn derive_position_closed_event(
    fill_event: &WatchBotRuntimeEventEnvelope,
    strategy_qty_before: u64,
    strategy_qty_after: u64,
) -> Result<Option<WatchBotRuntimeEventEnvelope>, String> {
    validate_runtime_event(fill_event)?;
    if fill_event.kind != "order_fill"
        || !fill_event
            .side
            .as_deref()
            .is_some_and(|side| side.eq_ignore_ascii_case("SELL"))
        || strategy_qty_before == 0
        || strategy_qty_after != 0
    {
        return Ok(None);
    }

    let mut derived = fill_event.clone();
    derived.kind = "position_closed".to_string();
    derived.data.insert(
        "strategy_qty_before".to_string(),
        Value::from(strategy_qty_before),
    );
    derived.data.insert(
        "strategy_qty_after".to_string(),
        Value::from(strategy_qty_after),
    );
    validate_runtime_event(&derived)?;
    Ok(Some(derived))
}

#[cfg(test)]
pub(super) fn next_pending_runtime_event(
    job: &WatchBotPersistedJob,
) -> Option<WatchBotRuntimeEventRecord> {
    next_pending_runtime_event_except(job, &std::collections::HashSet::new())
}

/// Cool down only the blocked symbol; preserve event-time order within it.
pub(super) fn next_pending_runtime_event_except(
    job: &WatchBotPersistedJob,
    deferred_symbols: &std::collections::HashSet<String>,
) -> Option<WatchBotRuntimeEventRecord> {
    job.runtime_events
        .iter()
        .filter(|record| !deferred_symbols.contains(&record.event.symbol.to_ascii_uppercase()))
        .filter(|record| {
            record.status == "accepted"
                || (record.status == "failed" && record.attempts < MAX_RUNTIME_EVENT_ATTEMPTS)
        })
        .min_by_key(|record| chrono::DateTime::parse_from_rfc3339(&record.event.event_at).map(|at| at.timestamp_millis()).unwrap_or(i64::MAX))
        .cloned()
}

pub(super) fn mark_runtime_event_processed(
    job: &mut WatchBotPersistedJob,
    dedupe_key: &str,
) -> Result<(), String> {
    let record = job
        .runtime_events
        .iter_mut()
        .find(|record| record.dedupe_key == dedupe_key)
        .ok_or_else(|| format!("runtime event not found: {dedupe_key}"))?;
    record.status = "processed".to_string();
    record.processed_at = Some(now_rfc3339());
    record.last_error = None;
    compact_runtime_event_ledger(&mut job.runtime_events);
    Ok(())
}

pub(super) fn mark_runtime_event_failed(
    job: &mut WatchBotPersistedJob,
    dedupe_key: &str,
    error: &str,
) -> Result<(), String> {
    let record = job
        .runtime_events
        .iter_mut()
        .find(|record| record.dedupe_key == dedupe_key)
        .ok_or_else(|| format!("runtime event not found: {dedupe_key}"))?;
    record.attempts = record.attempts.saturating_add(1);
    record.status = "failed".to_string();
    record.last_error = Some(error.to_string());
    Ok(())
}

fn compact_runtime_event_ledger(records: &mut Vec<WatchBotRuntimeEventRecord>) {
    let processed = records
        .iter()
        .filter(|record| record.status == "processed")
        .count();
    let excess = processed.saturating_sub(MAX_PROCESSED_RUNTIME_EVENTS);
    if excess == 0 {
        return;
    }
    let mut remaining = excess;
    records.retain(|record| {
        if remaining > 0 && record.status == "processed" {
            remaining -= 1;
            false
        } else {
            true
        }
    });
}

pub(super) fn to_graph_event(event: &WatchBotRuntimeEventEnvelope) -> RuntimeGraphEvent {
    let mut values = BTreeMap::from([
        ("provider".to_string(), string_or_null(&event.provider)),
        ("profile".to_string(), string_or_null(&event.profile)),
        ("account".to_string(), string_or_null(&event.account)),
        ("market".to_string(), string_or_null(&event.market)),
        (
            "session".to_string(),
            option_string_or_null(event.session.as_deref()),
        ),
        ("symbol".to_string(), string_or_null(&event.symbol)),
        (
            "order_id".to_string(),
            option_string_or_null(event.order_id.as_deref()),
        ),
        (
            "fill_id".to_string(),
            option_string_or_null(event.fill_id.as_deref()),
        ),
        (
            "side".to_string(),
            option_string_or_null(event.side.as_deref()),
        ),
        (
            "fill_qty".to_string(),
            event.fill_qty.map(Value::from).unwrap_or(Value::Null),
        ),
        (
            "fill_price".to_string(),
            event.fill_price.map(Value::from).unwrap_or(Value::Null),
        ),
        ("event_at".to_string(), Value::from(event.event_at.clone())),
        (
            "received_at".to_string(),
            Value::from(event.received_at.clone()),
        ),
        ("source".to_string(), string_or_null(&event.source)),
    ]);
    for (key, value) in &event.data {
        values.entry(key.clone()).or_insert_with(|| value.clone());
    }
    RuntimeGraphEvent {
        kind: event.kind.clone(),
        entrypoint_id: None,
        values,
    }
}

fn string_or_null(value: &str) -> Value {
    option_string_or_null(Some(value))
}

fn option_string_or_null(value: Option<&str>) -> Value {
    value
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(Value::from)
        .unwrap_or(Value::Null)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn quote(symbol: &str, second: u32) -> WatchBotRuntimeEventEnvelope {
        WatchBotRuntimeEventEnvelope {
            kind: "quote_tick".to_string(),
            provider: "ls".to_string(),
            market: "kr".to_string(),
            session: Some("UN".to_string()),
            symbol: symbol.to_string(),
            event_at: format!("2026-08-25T09:00:{second:02}+09:00"),
            received_at: format!("2026-08-25T09:00:{second:02}+09:00"),
            source: "ls-redis-sse".to_string(),
            ..WatchBotRuntimeEventEnvelope::default()
        }
    }

    fn fill(fill_id: &str) -> WatchBotRuntimeEventEnvelope {
        WatchBotRuntimeEventEnvelope {
            kind: "order_fill".to_string(),
            provider: "kis".to_string(),
            profile: "prod".to_string(),
            account: "acct-1".to_string(),
            market: "kr".to_string(),
            symbol: "005930".to_string(),
            order_id: Some("order-1".to_string()),
            fill_id: Some(fill_id.to_string()),
            side: Some("BUY".to_string()),
            fill_qty: Some(3),
            fill_price: Some(72_500.0),
            event_at: "2026-08-25T09:00:01+09:00".to_string(),
            received_at: "2026-08-25T09:00:02+09:00".to_string(),
            source: "kis-h0stcni0".to_string(),
            ..WatchBotRuntimeEventEnvelope::default()
        }
    }

    fn empty_job() -> WatchBotPersistedJob {
        serde_json::from_value(serde_json::json!({
            "currency": "KRW",
            "money_scale": 1,
            "config": {
                "id": "job-1",
                "name": "job",
                "strategy_name": "strategy"
            }
        }))
        .expect("minimal persisted job")
    }

    #[test]
    fn quote_queue_coalesces_per_symbol_but_keeps_other_symbols() {
        let mut queue = RuntimeEventQueue::default();
        queue.push(quote("005930", 1)).unwrap();
        queue.push(quote("000660", 2)).unwrap();
        queue.push(quote("005930", 3)).unwrap();

        assert_eq!(queue.len(), 2);
        let first = queue.pop().unwrap();
        let second = queue.pop().unwrap();
        assert_eq!(
            (first.symbol.as_str(), first.event_at.as_str()),
            ("005930", "2026-08-25T09:00:03+09:00")
        );
        assert_eq!(second.symbol, "000660");
    }

    #[test]
    fn quote_queue_preserves_ohlcv_when_coalescing_one_bucket() {
        let mut first = quote("005930", 1);
        first.data = BTreeMap::from([
            ("bucket_ts".to_string(), Value::from(1_787_587_200i64)),
            ("price".to_string(), Value::from(100.0)),
            ("open".to_string(), Value::from(100.0)),
            ("high".to_string(), Value::from(102.0)),
            ("low".to_string(), Value::from(99.0)),
            ("trade_volume".to_string(), Value::from(3.0)),
        ]);
        let mut latest = quote("005930", 2);
        latest.data = BTreeMap::from([
            ("bucket_ts".to_string(), Value::from(1_787_587_200i64)),
            ("price".to_string(), Value::from(101.0)),
            ("open".to_string(), Value::from(101.0)),
            ("high".to_string(), Value::from(101.0)),
            ("low".to_string(), Value::from(98.0)),
            ("trade_volume".to_string(), Value::from(5.0)),
        ]);

        let mut queue = RuntimeEventQueue::default();
        queue.push(first).unwrap();
        queue.push(latest).unwrap();
        let merged = queue.pop().unwrap();
        assert_eq!(merged.data["price"], Value::from(101.0));
        assert_eq!(merged.data["open"], Value::from(100.0));
        assert_eq!(merged.data["high"], Value::from(102.0));
        assert_eq!(merged.data["low"], Value::from(98.0));
        assert_eq!(merged.data["trade_volume"], Value::from(8.0));
    }

    #[test]
    fn non_quote_event_is_an_ordering_barrier_and_fills_never_coalesce() {
        let mut queue = RuntimeEventQueue::default();
        queue.push(quote("005930", 1)).unwrap();
        queue.push(fill("fill-1")).unwrap();
        queue.push(quote("005930", 3)).unwrap();
        queue.push(fill("fill-2")).unwrap();

        assert_eq!(queue.len(), 4);
        assert_eq!(queue.pop().unwrap().event_at, "2026-08-25T09:00:01+09:00");
        assert_eq!(queue.pop().unwrap().fill_id.as_deref(), Some("fill-1"));
        assert_eq!(queue.pop().unwrap().event_at, "2026-08-25T09:00:03+09:00");
        assert_eq!(queue.pop().unwrap().fill_id.as_deref(), Some("fill-2"));
    }

    #[test]
    fn queue_capacity_is_hard_but_existing_quotes_can_still_coalesce() {
        let mut queue = RuntimeEventQueue::with_max_events(2);
        queue.push(fill("fill-1")).unwrap();
        queue.push(quote("005930", 1)).unwrap();
        assert!(queue.is_full());

        queue.push(quote("005930", 2)).unwrap();
        assert_eq!(queue.len(), 2);
        assert_eq!(queue.coalesced_quotes(), 1);
        assert!(queue.push(fill("fill-2")).is_err());
        assert_eq!(queue.len(), 2);
    }

    #[test]
    fn fill_identity_is_persistent_and_provider_account_scoped() {
        let mut job = empty_job();
        assert_eq!(
            accept_runtime_event(&mut job, fill("fill-1")).unwrap(),
            RuntimeEventAccept::Accepted
        );
        assert_eq!(
            accept_runtime_event(&mut job, fill("fill-1")).unwrap(),
            RuntimeEventAccept::Duplicate
        );
        let mut other_account = fill("fill-1");
        other_account.account = "acct-2".to_string();
        assert_eq!(
            accept_runtime_event(&mut job, other_account).unwrap(),
            RuntimeEventAccept::Accepted
        );
        assert_eq!(job.runtime_events.len(), 2);
    }

    #[test]
    fn accepted_event_replays_until_processed_and_keeps_dedupe_afterwards() {
        let mut job = empty_job();
        let event = fill("fill-replay");
        accept_runtime_event(&mut job, event.clone()).unwrap();
        let pending = next_pending_runtime_event(&job).expect("accepted event");
        mark_runtime_event_failed(&mut job, &pending.dedupe_key, "temporary").unwrap();
        assert_eq!(next_pending_runtime_event(&job).unwrap().attempts, 1);
        mark_runtime_event_processed(&mut job, &pending.dedupe_key).unwrap();
        assert!(next_pending_runtime_event(&job).is_none());
        assert_eq!(
            accept_runtime_event(&mut job, event).unwrap(),
            RuntimeEventAccept::Duplicate
        );
    }

    #[test]
    fn position_closed_is_derived_only_for_the_last_owned_sell_increment() {
        let mut sell = fill("fill-last");
        sell.side = Some("SELL".to_string());

        assert!(derive_position_closed_event(&sell, 5, 3).unwrap().is_none());
        assert!(derive_position_closed_event(&sell, 0, 0).unwrap().is_none());
        assert!(derive_position_closed_event(&fill("buy"), 5, 0)
            .unwrap()
            .is_none());

        let closed = derive_position_closed_event(&sell, 3, 0)
            .unwrap()
            .expect("positive-to-zero sell transition");
        assert_eq!(closed.kind, "position_closed");
        assert_eq!(closed.fill_id.as_deref(), Some("fill-last"));
        assert_eq!(closed.data["strategy_qty_before"], Value::from(3));
        assert_eq!(closed.data["strategy_qty_after"], Value::from(0));
    }

    #[test]
    fn derived_close_has_one_persistent_identity_distinct_from_order_fill() {
        let mut job = empty_job();
        let mut sell = fill("fill-last");
        sell.side = Some("SELL".to_string());
        let closed = derive_position_closed_event(&sell, 1, 0)
            .unwrap()
            .expect("close event");

        assert_eq!(
            accept_runtime_event(&mut job, sell).unwrap(),
            RuntimeEventAccept::Accepted
        );
        assert_eq!(
            accept_runtime_event(&mut job, closed.clone()).unwrap(),
            RuntimeEventAccept::Accepted
        );
        assert_eq!(
            accept_runtime_event(&mut job, closed).unwrap(),
            RuntimeEventAccept::Duplicate
        );
        assert_eq!(job.runtime_events.len(), 2);
        assert_ne!(
            job.runtime_events[0].dedupe_key,
            job.runtime_events[1].dedupe_key
        );
    }

    #[test]
    fn quote_graph_event_explicitly_nulls_every_fill_field() {
        let graph_event = to_graph_event(&quote("005930", 1));
        assert_eq!(graph_event.kind, "quote_tick");
        for field in ["order_id", "fill_id", "side", "fill_qty", "fill_price"] {
            assert_eq!(graph_event.values.get(field), Some(&Value::Null));
        }
    }

    #[test]
    fn event_times_require_an_explicit_rfc3339_offset() {
        let mut event = quote("005930", 1);
        event.event_at = "2026-08-25 09:00:01".to_string();
        assert!(validate_runtime_event(&event)
            .unwrap_err()
            .contains("오프셋을 포함한 RFC3339"));
    }
}
