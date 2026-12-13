//! Test-only fake LS coordinator shared by the WTS #125 piece 2 history and watch-bot tests.
//! It serves g3203 minute pages (newest first, 500 rows per page) from an in-memory model of
//! 04:00~20:00 ET bars. No real broker is contacted.
use axum::{routing::post, Json, Router};
use chrono::{Datelike, NaiveDate};
use serde_json::{json, Value};
use std::sync::{
    atomic::{AtomicI64, AtomicU64, AtomicUsize, Ordering},
    Arc, Mutex,
};

pub(crate) use super::provider::TEST_COORDINATOR;

pub(crate) struct Model {
    /// (bar start epoch, close). Visible rows are the ones with `start <= now`.
    pub rows: Mutex<Vec<(i64, f64)>>,
    pub step: i64,
    pub now: AtomicI64,
    pub hits: AtomicUsize,
    pub delay_ms: AtomicU64,
}

pub(crate) fn et_epoch(day: NaiveDate, hour: u32, minute: u32) -> i64 {
    crate::us_session::local_naive_to_epoch(day.and_hms_opt(hour, minute, 0).unwrap())
}

/// Weekday bars from 04:00 to 20:00 ET every `step` seconds.
pub(crate) fn model(first: NaiveDate, last: NaiveDate, now: i64, step: i64) -> Arc<Model> {
    let mut rows = Vec::new();
    let mut day = first;
    while day <= last {
        if day.weekday().num_days_from_monday() < 5 {
            let mut start = et_epoch(day, 4, 0);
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
                let delay = model.delay_ms.load(Ordering::SeqCst);
                if delay > 0 {
                    tokio::time::sleep(std::time::Duration::from_millis(delay)).await;
                }
                let block = &request["body"]["g3203InBlock"];
                let text = |name: &str| block[name].as_str().unwrap_or("").to_string();
                let (sdate, edate, cts_date, cts_time) = (text("sdate"), text("edate"), text("cts_date"), text("cts_time"));
                let now = model.now.load(Ordering::SeqCst);
                let mut visible: Vec<(i64, f64, (String, String))> = model
                    .rows
                    .lock()
                    .unwrap()
                    .iter()
                    .filter(|(start, _)| *start <= now)
                    .map(|&(start, close)| (start, close, label(start, model.step)))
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
                        "g3203OutBlock1": visible.iter().map(|(_, close, (date, time))| json!({
                            "date": date, "loctime": time, "open": close, "high": close + 1.0,
                            "low": close - 1.0, "close": close, "exevol": 10
                        })).collect::<Vec<_>>(),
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
