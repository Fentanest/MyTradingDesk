//! Test-only fake LS coordinator shared by the WTS #125 piece 2 history and watch-bot tests.
//! It serves g3203 minute pages (newest first, 500 rows per page) from an in-memory model of
//! 04:00~20:00 ET bars (or, for the D528 `"all_with_daytime"` line, the full Sunday 20:00 ET to
//! Friday 20:00 ET week). No real broker is contacted.
use axum::{routing::post, Json, Router};
use chrono::{Datelike, NaiveDate};
use serde_json::{json, Value};
use std::sync::{
    atomic::{AtomicI64, AtomicU64, AtomicUsize, Ordering},
    Arc, Mutex,
};

pub(crate) use super::provider::{TEST_BUDGET_EXPIRED, TEST_COORDINATOR};

pub(crate) struct Model {
    /// (bar start epoch, close). Visible rows are the ones with `start <= now`.
    pub rows: Mutex<Vec<(i64, f64)>>,
    pub step: i64,
    pub now: AtomicI64,
    pub hits: AtomicUsize,
    pub delay_ms: AtomicU64,
    /// Bar starts whose served row carries an unparsable price (a damaged page row).
    pub corrupt: Mutex<std::collections::HashSet<i64>>,
    /// Deterministic cycle control (no wall-clock dependence). `0` disables it. With `N > 0`
    /// the `1..=N`th request of a cycle answers at once and the `N + 1`th request triggers the
    /// cycle's budget signal (or stalls for 60 s for wall-clock deadline callers).
    pub stall_after_pages: AtomicUsize,
    /// Requests received since the last [`Model::begin_cycle`].
    pub cycle_hits: AtomicUsize,
    /// Per cycle, the `"cts_date|cts_time"` cursor of every received request, in order.
    pub seen_cursors: Mutex<Vec<Vec<String>>>,
    /// Optional signal for the current cycle, fired when `cycle_hit > stall_after_pages`.
    cycle_budget_tx: Mutex<Option<tokio::sync::watch::Sender<bool>>>,
}

impl Model {
    /// Start a new request cycle: resets the per-cycle count and opens a cursor record.
    pub(crate) fn begin_cycle(&self) {
        self.cycle_hits.store(0, Ordering::SeqCst);
        *self.cycle_budget_tx.lock().unwrap() = None;
        self.seen_cursors.lock().unwrap().push(Vec::new());
    }

    /// Start a deterministic request cycle whose budget expires strictly when the `(N + 1)`th
    /// request arrives (`stall_after_pages = N`), with zero wall-clock timer dependence.
    pub(crate) fn begin_cycle_budget(&self) -> tokio::sync::watch::Receiver<bool> {
        self.begin_cycle();
        let (tx, rx) = tokio::sync::watch::channel(false);
        *self.cycle_budget_tx.lock().unwrap() = Some(tx);
        rx
    }

    pub(crate) fn cursors(&self) -> Vec<Vec<String>> {
        self.seen_cursors.lock().unwrap().clone()
    }
}

/// A resumed cycle continues from the cursor the previous cycle ended on: that cursor is asked
/// again, and no cursor already answered in an earlier cycle is walked a second time (the head
/// recheck, whose cursor is empty, aside).
pub(crate) fn assert_cursor_reused(seen: &[Vec<String>]) {
    assert!(seen.len() >= 2, "at least one resumed cycle");
    let mut answered = std::collections::HashSet::new();
    for pair in seen.windows(2) {
        let (before, now) = (&pair[0], &pair[1]);
        let stalled = before.last().expect("a stalled cycle sent requests");
        assert!(!stalled.starts_with('|'), "the stalled request carried a cursor: {before:?}");
        answered.extend(before[..before.len() - 1].iter().cloned());
        assert!(now.contains(stalled), "cycle resumed at {stalled}: {now:?}");
        for cursor in now.iter().filter(|c| !c.starts_with('|')) {
            assert!(!answered.contains(cursor), "cursor {cursor} was already answered: {now:?}");
        }
    }
}

/// After the stored part is damaged the previous cursor is discarded and the walk restarts from
/// the newest page: the first two requests repeat the first cycle's, not the stalled cursor.
pub(crate) fn assert_cursor_discarded(seen: &[Vec<String>], damaged_after_cycle: usize) {
    let (before, restarted) = (&seen[damaged_after_cycle - 1], &seen[damaged_after_cycle]);
    let stalled = before.last().unwrap();
    assert!(before.len() >= 2 && restarted.len() >= 2);
    assert_eq!(restarted[0], before[0], "the walk starts again at the newest page");
    assert_eq!(restarted[1], before[1], "and repeats the first cycle's second page: {restarted:?} vs {before:?}");
    assert_ne!(restarted[1], *stalled, "the stalled cursor was not reused");
}

pub(crate) fn et_epoch(day: NaiveDate, hour: u32, minute: u32) -> i64 {
    crate::us_session::local_naive_to_epoch(day.and_hms_opt(hour, minute, 0).unwrap())
}

/// Weekday bars from 04:00 to 20:00 ET every `step` seconds.
pub(crate) fn model(first: NaiveDate, last: NaiveDate, now: i64, step: i64) -> Arc<Model> {
    build(first, last, now, step, false)
}

/// D528: every trading date's bars run from the previous calendar day 20:00 ET (Sunday 20:00 ET
/// for Monday) to 20:00 ET, i.e. 1,440 minutes a weekday trading date, weekends closed.
pub(crate) fn model_with_daytime(first: NaiveDate, last: NaiveDate, now: i64, step: i64) -> Arc<Model> {
    build(first, last, now, step, true)
}

fn build(first: NaiveDate, last: NaiveDate, now: i64, step: i64, daytime: bool) -> Arc<Model> {
    let mut rows = Vec::new();
    let mut day = first;
    while day <= last {
        if day.weekday().num_days_from_monday() < 5 {
            let mut start = if daytime { et_epoch(day.pred_opt().unwrap(), 20, 0) } else { et_epoch(day, 4, 0) };
            let end = et_epoch(day, 20, 0);
            while start < end {
                rows.push((start, 100.0 + (rows.len() % 7) as f64));
                start += step;
            }
        }
        day = day.succ_opt().unwrap();
    }
    Arc::new(Model {
        rows: Mutex::new(rows),
        step,
        now: AtomicI64::new(now),
        hits: AtomicUsize::new(0),
        delay_ms: AtomicU64::new(0),
        corrupt: Mutex::new(Default::default()),
        stall_after_pages: AtomicUsize::new(0),
        cycle_hits: AtomicUsize::new(0),
        seen_cursors: Mutex::new(Vec::new()),
        cycle_budget_tx: Mutex::new(None),
    })
}

fn label(start: i64, step: i64) -> (String, String) {
    let end = crate::us_session::local_naive_from_epoch(start + step);
    (end.format("%Y%m%d").to_string(), end.format("%H%M%S").to_string())
}

pub(crate) async fn serve(model: Arc<Model>) -> (String, tokio::task::JoinHandle<()>) {
    let app = Router::new().route(
        "/v2/execute",
        post(move |Json(request): Json<Value>| {
            let model = model.clone();
            async move {
                model.hits.fetch_add(1, Ordering::SeqCst);
                let cycle_hit = model.cycle_hits.fetch_add(1, Ordering::SeqCst) + 1;
                {
                    let block = &request["body"]["g3203InBlock"];
                    let cursor = format!("{}|{}", block["cts_date"].as_str().unwrap_or(""), block["cts_time"].as_str().unwrap_or(""));
                    if let Some(cycle) = model.seen_cursors.lock().unwrap().last_mut() {
                        cycle.push(cursor);
                    }
                }
                let stall_after = model.stall_after_pages.load(Ordering::SeqCst);
                if stall_after > 0 && cycle_hit > stall_after {
                    let tx = model.cycle_budget_tx.lock().unwrap().clone();
                    if let Some(tx) = tx {
                        // Signal the caller's deterministic cycle budget immediately (zero wall-clock
                        // sleep) and park until the cancelled HTTP request drops this handler.
                        tx.send_replace(true);
                        std::future::pending::<()>().await;
                    }
                    // Fallback for wall-clock deadline callers: the handler is dropped with the request.
                    tokio::time::sleep(std::time::Duration::from_secs(60)).await;
                }
                let delay = model.delay_ms.load(Ordering::SeqCst);
                if delay > 0 {
                    tokio::time::sleep(std::time::Duration::from_millis(delay)).await;
                }
                let block = &request["body"]["g3203InBlock"];
                let text = |name: &str| block[name].as_str().unwrap_or("").to_string();
                let (sdate, edate, cts_date, cts_time) = (text("sdate"), text("edate"), text("cts_date"), text("cts_time"));
                let now = model.now.load(Ordering::SeqCst);
                let corrupt = model.corrupt.lock().unwrap().clone();
                let mut visible: Vec<(i64, f64, (String, String))> = model
                    .rows
                    .lock()
                    .unwrap()
                    .iter()
                    .filter(|(start, _)| *start <= now)
                    .map(|&(start, close)| (start, if corrupt.contains(&start) { f64::NAN } else { close }, label(start, model.step)))
                    .filter(|(_, _, (date, time))| {
                        *date >= sdate && *date <= edate
                            && (cts_date.is_empty() || (date.clone(), time.clone()) < (cts_date.clone(), cts_time.clone()))
                    })
                    .collect();
                visible.reverse();
                let more = visible.len() > 500;
                visible.truncate(500);
                let next = visible.last().filter(|_| more).map(|(_, _, label)| label.clone());
                Json(json!({
                    "status": 200,
                    "headers": {"tr_cont": if next.is_some() {"Y"} else {"N"}, "tr_cont_key": "w125"},
                    "payload": {
                        "rsp_cd": "00000",
                        "g3203OutBlock": {
                            "cts_date": next.as_ref().map_or("", |(date, _)| date.as_str()),
                            "cts_time": next.as_ref().map_or("", |(_, time)| time.as_str()),
                        },
                        "g3203OutBlock1": visible.iter().map(|(_, close, (date, time))| if close.is_nan() {
                            // A damaged row: the price is not a number.
                            json!({"date": date, "loctime": time, "open": "n/a", "high": "n/a",
                                "low": "n/a", "close": "n/a", "exevol": 10})
                        } else {
                            json!({"date": date, "loctime": time, "open": close, "high": close + 1.0,
                                "low": close - 1.0, "close": close, "exevol": 10})
                        }).collect::<Vec<_>>(),
                    },
                    "attempts": 1, "result": "success", "outcome_unknown": false, "error": null
                }))
            }
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    (base, tokio::spawn(async move { axum::serve(listener, app).await.unwrap() }))
}
