//! KRX after-hours display read: ONE trading date and ONE time window of a stock's
//! 30m bars. Used by the daily chart's after-hours display. It needs a few pages
//! (or none, when the same axis' stored 1m series already covers the window)
//! instead of the whole 09:00-20:00 day. Observations are persisted separately;
//! they never enter strategy/history rows and certify no continuity.
use super::*;

#[derive(Clone, Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct WindowInput {
    pub key: Key,
    pub from: NaiveDate,
    pub to: NaiveDate,
    pub as_of: DateTime<Utc>,
    #[allow(dead_code)] // same request shape as the 30m read; the window path needs no minimum
    pub min_bars: usize,
    /// HHMMSS, Asia/Seoul. Rows with window_start <= time < window_end.
    pub window_start: String,
    pub window_end: String,
}

fn hms_ts(day: NaiveDate, hms: &str) -> Result<i64> {
    let time = chrono::NaiveTime::parse_from_str(hms, "%H%M%S").context("window time")?;
    chrono_tz::Asia::Seoul
        .from_local_datetime(&day.and_time(time))
        .single()
        .map(|t| t.timestamp())
        .context("window time zone")
}

/// Stored 1m rows of the same axis, only when the ROWS THEMSELVES prove they cover
/// the window: fully backfilled, a stored row at or before the window start, the
/// newest stored row at or after its end, and rows inside the window. Read only
/// that date plus its nearest stored dates as boundary witnesses. The legacy
/// file is bounded to 2048 rows; `first_supplied_ts` is never a coverage proof.
fn stored_minutes(root: &str, key: &Key, lo: i64, hi: i64, until: i64) -> Option<window_observation::Material> {
    let key_1m = Key { timeframe: "1m".into(), ..key.clone() };
    let path = Path::new(root).join("history-cache").join(format!("{}.json", key_1m.file_id().ok()?));
    let day=provider::bar_date(&key_1m,lo).ok()?;
    let saved = load_window_edges(&path, &key_1m, day).ok()??;
    let first = saved.bars.first()?.ts;
    let last = saved.bars.last()?.ts;
    if saved.pending_before.is_some() || first > lo || last < hi {
        return None;
    }
    let rows: BTreeMap<i64, Candle> = saved.bars.iter().filter(|c| c.ts >= lo && c.ts < hi).map(|c| (c.ts, *c)).collect();
    // An empty window in storage is not evidence of "no data": ask the provider.
    if rows.is_empty() { return None; }
    Some(window_observation::Material {
        id: segments::observation_id(root, &key_1m).ok()?,
        rows: rows.into_values().filter(|c| c.ts <= until).collect(),
    })
}

#[derive(Clone, Copy)]
pub(super) struct ReadOptions {
    pub max_pages: usize,
    pub retry_transient: bool,
    pub skip_observation: bool,
}
impl Default for ReadOptions {
    fn default() -> Self {
        Self { max_pages: provider::MAX_CALLS, retry_transient: false, skip_observation: false }
    }
}

pub(super) async fn read(root: &str, input: &WindowInput, provider: &provider::BrokerProvider) -> Result<Response> {
    read_with_options(root, input, provider, ReadOptions::default()).await
}

pub(super) async fn read_with_options(
    root: &str,
    input: &WindowInput,
    provider: &provider::BrokerProvider,
    options: ReadOptions,
) -> Result<Response> {
    let key = &input.key;
    key.validate()?;
    if key.market != "kr" || key.axis != "J" || key.timeframe != "30m" || key.index() || key.adjusted
        || input.from != input.to
    {
        bail!("unsupported after-hours window request");
    }
    let day = input.from;
    let (lo, hi) = (hms_ts(day, &input.window_start)?, hms_ts(day, &input.window_end)?);
    if lo >= hi {
        bail!("empty window");
    }
    let request = Request { key: key.clone(), from: day, to: day, as_of: input.as_of, min_bars: 1 };
    let mut response = Response::new(&request);
    if input.as_of.timestamp() < lo {
        // The requested window has not opened yet at as_of; no trade can exist
        // in [lo, hi) yet, and an unstarted window is never a provider failure.
        return Ok(response.fail(Health::NoTrade, "window_no_trade_so_far"));
    }
    // Share acquisition + publication order with ALL producers of this native key.
    // No global lock is held across a provider wait.
    let native_key = Key { timeframe: "1m".into(), ..key.clone() };
    let owner = ownership::owner(root, &native_key)?;
    let _owner = owner.lock().await;
    let _pin = segments::pin(root, &native_key)?;
    let scope = window_observation::Scope { key: native_key.clone(), day, lo, hi,
        until: input.as_of.timestamp().min(hi) };
    let prior = if options.skip_observation {
        None
    } else {
        window_observation::load(root, &native_key).map_err(window_observation::unavailable)?
    };
    let native = stored_minutes(root, key, lo, hi, scope.until);
    // Older builds published partially walked windows. Keep their revision
    // lineage, but require a fresh, covered walk before reusing any rows.
    let reusable = if options.skip_observation {
        false
    } else {
        prior.as_ref().filter(|p| p.frame.covered).zip(native.as_ref())
            .map(|(p,n)|p.reusable(&scope,n)).transpose()
            .map_err(window_observation::unavailable)?.unwrap_or(false)
    };
    let (rows, covered, unparsed) = if reusable {
        let prior = prior.as_ref().unwrap();
        response.window_observation = Some(prior.revision().map_err(window_observation::unavailable)?);
        (prior.frame.rows.iter().map(|c|(c.ts,*c)).collect(), prior.frame.covered, 0)
    } else {
        let request_1m = Request { key: native_key, ..request.clone() };
        let mut calls = 0;
        let result = provider.kis_window(&request_1m, day,
            (&input.window_start, &input.window_end), &mut calls,
            options.max_pages.max(1), options.retry_transient).await;
        response.provider_calls = calls;
        match result {
            Ok(rows) => rows,
            Err(failure) => return Ok(response.fail(failure.health, failure.reason)),
        }
    };
    let rows = rows.into_values().filter(|c| c.ts <= input.as_of.timestamp()).collect::<Vec<_>>();
    if unparsed > 0 {
        // A row of the window could not be read: the window is not verified. The rows
        // that were read are still returned, and the failure is reported, not dropped.
        tracing::warn!(symbol = %key.symbol, %day, unparsed, "after-hours window rows could not be parsed");
        let bars = crate::candle_time::aggregate_minute_bars(&rows, 30);
        response.bars = bars.into_iter().map(|c| observed_bar(&request, c)).collect::<Result<_>>()?;
        return Ok(response.fail(Health::Unverified, "window_rows_unparsed"));
    }
    if rows.is_empty() {
        if covered && input.as_of.timestamp() >= hi {
            // A successful walk reached below the window start and the window has
            // closed: a verified window with no trade. No bar is made up for it.
            response.health = Health::NoTrade;
            response.reason = Some("window_no_trade".into());
            response.verified = true;
            if !options.skip_observation {
                response.window_observation = Some(window_observation::publish(root,
                    window_observation::Frame { scope, rows, covered },native.as_ref(),prior.as_ref())
                    .map_err(window_observation::unavailable)?);
            }
            return Ok(response);
        }
        if covered {
            // The window is still open: no trade SO FAR, not a final no-trade day.
            return Ok(response.fail(Health::NoTrade, "window_no_trade_so_far"));
        }
        // Neither storage nor the provider proved the window: "not provided".
        return Ok(response.fail(Health::ProviderNotProvided, "window_rows_not_provided"));
    }
    let bars = crate::candle_time::aggregate_minute_bars(&rows, 30);
    response.bars = bars.into_iter().map(|c| observed_bar(&request, c)).collect::<Result<_>>()?;
    if !covered {
        return Ok(response.fail(Health::Unverified, "window_rows_incomplete"));
    }
    response.health = Health::Healthy;
    response.verified = true;
    response.block_new_buy = false;
    response.block_additional_entry = false;
    if !options.skip_observation && response.window_observation.is_none() {
        response.window_observation = Some(window_observation::publish(root,
            window_observation::Frame { scope, rows, covered },native.as_ref(),prior.as_ref())
            .map_err(window_observation::unavailable)?);
    }
    Ok(response)
}

pub async fn api(
    State(state): State<Arc<crate::state::EngineState>>,
    headers: axum::http::HeaderMap,
    Json(input): Json<WindowInput>,
) -> Result<Json<Response>, (StatusCode, Json<serde_json::Value>)> {
    let number = |name: &str| headers.get(name)
        .and_then(|v| v.to_str().ok())
        .and_then(|v| v.trim().parse::<u64>().ok());
    let regular_close = headers.get("x-mtd-window-purpose")
        .and_then(|v| v.to_str().ok())
        .is_some_and(|v| v.trim().eq_ignore_ascii_case("regular-close"));
    let mut options = ReadOptions::default();
    let mut budget = std::time::Duration::from_secs(120);
    if regular_close {
        // Lightweight single closing-print lookup: a few provider pages at most
        // and a short wall-clock bound; never waits for the full original day.
        options.max_pages = number("x-mtd-window-max-pages").unwrap_or(3).clamp(1, 3) as usize;
        options.retry_transient = true;
        options.skip_observation = true;
        budget = std::time::Duration::from_millis(number("x-mtd-window-budget-ms").unwrap_or(1500).clamp(1, 1500));
    }
    // Dropping the HTTP request (the gateway cancelled it) drops this future, which
    // ends the provider paging; the deadline only bounds a request nobody cancelled.
    let provider = provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: state.gateway_internal_url.clone(),
        coordinator: None,
        deadline: Some(tokio::time::Instant::now() + budget),
    };
    read_with_options(&state.data_root, &input, &provider, options).await.map(Json).map_err(|error| {
        if error.is::<window_observation::Unavailable>() {
            return (StatusCode::SERVICE_UNAVAILABLE, Json(serde_json::json!({"error":"window_observation_unavailable"})));
        }
        (StatusCode::BAD_REQUEST, Json(serde_json::json!({"error": "invalid after-hours window request"})))
    })
}
