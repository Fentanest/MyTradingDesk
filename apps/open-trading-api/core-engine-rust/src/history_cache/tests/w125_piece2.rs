//! WTS #125 piece 2 (R5, V1~V3): the watch bot reads the chronological US `"all"` line
//! with `Tail` revalidation. A fake LS coordinator serves 5m g3203 pages from an
//! in-memory model of 04:00~20:00 ET bars; no real broker is contacted.
use super::*;
use axum::{routing::post, Router};
use serde_json::{json, Value};
use std::sync::Mutex;

const STEP: i64 = 300;

struct Model {
    /// (bar start epoch, close). Visible rows are the ones with `start <= now`.
    rows: Mutex<Vec<(i64, f64)>>,
    now: std::sync::atomic::AtomicI64,
    hits: AtomicUsize,
    delay_ms: std::sync::atomic::AtomicU64,
}

fn et_epoch(day: NaiveDate, hour: u32, minute: u32) -> i64 {
    crate::us_session::local_naive_to_epoch(day.and_hms_opt(hour, minute, 0).unwrap())
}

fn model(first: NaiveDate, last: NaiveDate, now: i64) -> Arc<Model> {
    let mut rows = Vec::new();
    let mut day = first;
    while day <= last {
        if day.weekday().num_days_from_monday() < 5 {
            let mut start = et_epoch(day, 4, 0);
            let end = et_epoch(day, 20, 0);
            while start < end {
                rows.push((start, 100.0 + (rows.len() % 7) as f64));
                start += STEP;
            }
        }
        day = day.succ_opt().unwrap();
    }
    Arc::new(Model {
        rows: Mutex::new(rows),
        now: std::sync::atomic::AtomicI64::new(now),
        hits: AtomicUsize::new(0),
        delay_ms: std::sync::atomic::AtomicU64::new(0),
    })
}

fn label(start: i64) -> (String, String) {
    let end = crate::us_session::local_naive_from_epoch(start + STEP);
    (end.format("%Y%m%d").to_string(), end.format("%H%M%S").to_string())
}

async fn serve(model: Arc<Model>) -> (String, tokio::task::JoinHandle<()>) {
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
                    .map(|&(start, close)| (start, close, label(start)))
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

fn all_request(symbol: &str, to: NaiveDate, as_of: i64, min_bars: usize) -> Request {
    Request {
        key: Key {
            market: "us".into(),
            axis: "NAS".into(),
            symbol: symbol.into(),
            timeframe: "5m".into(),
            adjusted: false,
            session: "all".into(),
        },
        // `request_start` for the chronological line: (min_bars * 5 / 960) * 2 + 14 days.
        from: to - chrono::Duration::days(((min_bars as i64 * 5) / 960 * 2 + 14).clamp(14, 400)),
        to,
        as_of: DateTime::from_timestamp(as_of, 0).unwrap(),
        min_bars,
    }
}

fn provider(base: &str, deadline: Option<tokio::time::Instant>) -> provider::BrokerProvider {
    provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: base.to_string(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(base.to_string())),
        deadline,
    }
}

fn thursday() -> NaiveDate {
    NaiveDate::from_ymd_opt(2026, 10, 8).unwrap()
}

/// R5 + V2: after a cold read the watch bot reads one or two pages (`Tail`), never the whole
/// window, and stays `Healthy`; the order of a desk-style read and a watch-bot read does not
/// matter; a changed anchor row fails closed (`Unverified`, no new buy).
#[tokio::test]
async fn watch_bot_tail_revalidates_the_all_line_in_one_or_two_pages() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 15, 0) + 30;
    let model = model(day - chrono::Duration::days(20), day, now);
    let (base, server) = serve(model.clone()).await;
    let clock = crate::test_chart_clock::Enabled::freeze(now, "TAILW");
    let mut p = provider(&base, None);
    let r = all_request("TAILW", day, now, 200);

    // V2: desk-style (not watch bot) cold read first, then the watch bot's cycle.
    let desk = read_for_consumer(root.root(), &r, &mut p, false).await.unwrap();
    let cold_pages = model.hits.swap(0, Ordering::SeqCst);
    assert_eq!(desk.health, Health::Healthy, "cold desk read");
    eprintln!("V3/V2 cold desk read: {cold_pages} pages, {} bars", desk.bars.len());

    model.now.store(now + 300, Ordering::SeqCst);
    let mut later = r.clone();
    later.as_of = DateTime::from_timestamp(now + 300, 0).unwrap();
    drop(clock);
    let _clock = crate::test_chart_clock::Enabled::freeze(now + 300, "TAILW");
    let watch = read_for_consumer(root.root(), &later, &mut p, true).await.unwrap();
    let tail_pages = model.hits.swap(0, Ordering::SeqCst);
    eprintln!("V2 watch bot after desk: {tail_pages} pages, health {:?}", watch.health);
    assert_eq!(watch.health, Health::Healthy);
    assert!(!watch.block_new_buy);
    assert!(
        (1..=2).contains(&tail_pages) && tail_pages < cold_pages,
        "warm watch-bot read must be a 1~2 page tail, got {tail_pages} (cold {cold_pages})"
    );

    // Next watch-bot cycle (Tail again, never Reuse).
    model.now.store(now + 600, Ordering::SeqCst);
    later.as_of = DateTime::from_timestamp(now + 600, 0).unwrap();
    let _clock = crate::test_chart_clock::Enabled::freeze(now + 600, "TAILW");
    let again = read_for_consumer(root.root(), &later, &mut p, true).await.unwrap();
    let pages = model.hits.swap(0, Ordering::SeqCst);
    assert_eq!(again.health, Health::Healthy);
    assert!((1..=2).contains(&pages), "second watch-bot cycle {pages} pages");
    // And the desk may read after the watch bot with the same stored line.
    let desk_after = read_for_consumer(root.root(), &later, &mut p, false).await.unwrap();
    assert_eq!(desk_after.health, Health::Healthy);
    model.hits.store(0, Ordering::SeqCst);

    // Anchor tampering: the newest closed rows no longer match the stored ones.
    model.now.store(now + 900, Ordering::SeqCst);
    {
        let mut rows = model.rows.lock().unwrap();
        let newest_closed = rows.iter().rposition(|(start, _)| *start + STEP <= now + 600).unwrap();
        for index in newest_closed.saturating_sub(1)..=newest_closed {
            rows[index].1 += 40.0;
        }
    }
    later.as_of = DateTime::from_timestamp(now + 900, 0).unwrap();
    let _clock = crate::test_chart_clock::Enabled::freeze(now + 900, "TAILW");
    let tampered = read_for_consumer(root.root(), &later, &mut p, true).await.unwrap();
    eprintln!("anchor tamper: health {:?} reason {:?}", tampered.health, tampered.reason);
    assert_ne!(tampered.health, Health::Healthy);
    assert!(tampered.block_new_buy);
    server.abort();
}

/// V3: several symbols in the same cycle stay within two pages each once warm.
#[tokio::test]
async fn watch_bot_tail_call_count_scales_with_symbols_not_with_window() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 11, 0) + 30;
    let model = model(day - chrono::Duration::days(20), day, now);
    let (base, server) = serve(model.clone()).await;
    let symbols = ["V3A", "V3B", "V3C"];
    let read_all = |as_of: i64| {
        let root = root.root().to_string();
        let base = base.clone();
        async move {
            let reads = symbols.iter().map(|symbol| {
                let root = root.clone();
                let base = base.clone();
                async move {
                    let r = all_request(symbol, day, as_of, 200);
                    let mut p = provider(&base, None);
                    read_for_consumer(&root, &r, &mut p, true).await.unwrap()
                }
            });
            futures::future::join_all(reads).await
        }
    };
    let cold = read_all(now).await;
    let cold_pages = model.hits.swap(0, Ordering::SeqCst);
    assert!(cold.iter().all(|r| r.health == Health::Healthy), "{:?}", cold.iter().map(|r| r.health).collect::<Vec<_>>());
    model.now.store(now + 300, Ordering::SeqCst);
    let warm = read_all(now + 300).await;
    let warm_pages = model.hits.swap(0, Ordering::SeqCst);
    eprintln!("V3 {} symbols: cold {cold_pages} pages, warm {warm_pages} pages", symbols.len());
    assert!(warm.iter().all(|r| r.health == Health::Healthy));
    assert!(warm_pages <= 2 * symbols.len(), "warm cycle {warm_pages} pages for {} symbols", symbols.len());
    server.abort();
}

/// V1 (long, run with `--ignored`): a cold start whose per-cycle page budget is too small
/// finishes through the progress cursor only while consecutive cycles stay within its 60
/// second retention. The measured cycle counts are printed for the report.
#[tokio::test]
#[ignore = "waits 61 seconds to measure the progress cursor retention"]
async fn v1_cold_start_needs_the_progress_cursor_to_finish() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 15, 0) + 30;
    let model = model(day - chrono::Duration::days(45), day, now);
    model.delay_ms.store(500, Ordering::SeqCst);
    let (base, server) = serve(model.clone()).await;
    let _clock = crate::test_chart_clock::Enabled::freeze(now, "V1COLD");
    let r = all_request("V1COLD", day, now, 2000);
    let cases: &[(&str, u64)] = if std::env::var_os("W125_V1_SLEEP").is_some() {
        &[("within 60s", 0), ("after 61s", 61)]
    } else {
        &[("within 60s", 0)]
    };
    for &(case, pause) in cases {
        let r = Request { key: Key { symbol: format!("V1{}", if pause == 0 { "A" } else { "B" }), ..r.key.clone() }, ..r.clone() };
        let _clock = crate::test_chart_clock::Enabled::freeze(now, &r.key.symbol);
        model.hits.store(0, Ordering::SeqCst);
        let mut cycles = 0;
        let mut pages = Vec::new();
        loop {
            cycles += 1;
            let budget = tokio::time::Instant::now() + std::time::Duration::from_millis(3000);
            let mut p = provider(&base, Some(budget));
            let before = model.hits.load(Ordering::SeqCst);
            let response = read_for_consumer(root.root(), &r, &mut p, true).await.unwrap();
            pages.push(model.hits.load(Ordering::SeqCst) - before);
            eprintln!("V1 {case} cycle {cycles}: pages {} bars {} health {:?} reason {:?} oldest {:?}",
                pages.last().unwrap(), response.bars.len(), response.health, response.reason,
                response.bars.first().map(|b| b.candle.ts));
            if response.health == Health::Healthy || cycles >= 8 {
                eprintln!("V1 {case}: {cycles} cycles, pages per cycle {pages:?}, final {:?}", response.health);
                break;
            }
            if pause > 0 {
                tokio::time::sleep(std::time::Duration::from_secs(pause)).await;
            }
        }
    }
    server.abort();
}
