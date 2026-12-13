//! WTS #125 piece 2 (R5, V1~V3): the watch bot reads the chronological US `"all"` line
//! with `Tail` revalidation. A fake LS coordinator serves 5m g3203 pages from an
//! in-memory model of 04:00~20:00 ET bars; no real broker is contacted.
use super::*;
use super::super::test_ls::{et_epoch, model, serve};

const STEP: i64 = 300;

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
    let model = model(day - chrono::Duration::days(20), day, now, STEP);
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
    let model = model(day - chrono::Duration::days(20), day, now, STEP);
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
    let cold_clocks: Vec<_> = symbols.iter().map(|s| crate::test_chart_clock::Enabled::freeze(now, s)).collect();
    let cold = read_all(now).await;
    drop(cold_clocks);
    let cold_pages = model.hits.swap(0, Ordering::SeqCst);
    assert!(cold.iter().all(|r| r.health == Health::Healthy), "{:?}", cold.iter().map(|r| r.health).collect::<Vec<_>>());
    model.now.store(now + 300, Ordering::SeqCst);
    let _warm_clocks: Vec<_> = symbols.iter().map(|s| crate::test_chart_clock::Enabled::freeze(now + 300, s)).collect();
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
    let model = model(day - chrono::Duration::days(45), day, now, STEP);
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
                if pause == 0 {
                    assert_eq!(response.health, Health::Healthy, "a cold start finishes through the progress cursor");
                }
                break;
            }
            if pause > 0 {
                tokio::time::sleep(std::time::Duration::from_secs(pause)).await;
            }
        }
    }
    server.abort();
}

/// Adjacent bars are one step apart, or the gap is the overnight/weekend closure
/// (19:55 ET -> 04:00 ET): the stored line has no hole inside a trading day.
fn assert_contiguous(response: &Response, step: i64) {
    use chrono::Timelike;
    assert!(!response.bars.is_empty());
    for pair in response.bars.windows(2) {
        let (a, b) = (pair[0].candle.ts, pair[1].candle.ts);
        if b - a == step {
            continue;
        }
        let end = crate::us_session::local_naive_from_epoch(a + step);
        let next = crate::us_session::local_naive_from_epoch(b);
        assert!(
            end.time().hour() == 20 && end.time().minute() == 0 && next.time().hour() == 4 && next.time().minute() == 0,
            "hole between {a} and {b}"
        );
    }
}

/// Run budget-limited watch-bot cycles until `Healthy`; returns (cycles, pages per cycle, last response).
/// The cycle ends strictly on the fake LS's deterministic signal (`Model::stall_after_pages` ->
/// `TEST_BUDGET_EXPIRED`), with zero wall-clock timer dependence under any host load.
async fn cold_start_cycles(
    root: &str, base: &str, model: &Arc<crate::history_cache::test_ls::Model>, r: &Request,
    max_cycles: usize, mut between: impl FnMut(usize),
) -> (usize, Vec<usize>, Response) {
    let mut pages = Vec::new();
    loop {
        let mut p = provider(base, None);
        let budget_rx = model.begin_cycle_budget();
        let before = model.hits.load(Ordering::SeqCst);
        let response = crate::history_cache::test_ls::TEST_BUDGET_EXPIRED
            .scope(budget_rx, read_for_consumer(root, r, &mut p, true))
            .await
            .unwrap();
        pages.push(model.hits.load(Ordering::SeqCst) - before);
        if response.health == Health::Healthy || pages.len() >= max_cycles {
            return (pages.len(), pages, response);
        }
        assert_eq!(
            response.reason.as_deref(),
            Some("history_consumer_expired"),
            "partial cycle {} must end by cycle budget expiry, got {:?} ({:?})",
            pages.len(),
            response.health,
            response.reason
        );
        between(pages.len());
    }
}

/// Requests a cycle answers before the fake LS expires the cycle budget.
const V1_PAGES_PER_CYCLE: usize = 3;
// Deterministic: the fake LS answers 3 requests per cycle; counts follow from the window size.
const EXPECTED_V1_CYCLES: usize = 2;
const EXPECTED_V1_DAMAGED_CYCLES: usize = 3;

/// V1 regression: the progress cursor of a v2-stored US minute key survives the storage check,
/// so a budget-limited cold start finishes within a few cycles instead of never. The cycle
/// split is deterministic (no wall-clock timer): the fake LS answers three requests per cycle.
#[tokio::test]
async fn v1_budget_limited_cold_start_resumes_through_the_v2_store() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 15, 0) + 30;
    let model = model(day - chrono::Duration::days(20), day, now, STEP);
    model.stall_after_pages.store(V1_PAGES_PER_CYCLE, Ordering::SeqCst);
    let (base, server) = serve(model.clone()).await;
    let _clock = crate::test_chart_clock::Enabled::freeze(now, "V1FAST");
    let r = all_request("V1FAST", day, now, 100);
    let started = std::time::Instant::now();
    let (cycles, pages, response) = cold_start_cycles(root.root(), &base, &model, &r, 8, |_| {}).await;
    eprintln!("V1 fast regression: {cycles} cycles, pages per cycle {pages:?}, {:.1}s", started.elapsed().as_secs_f64());
    assert_eq!(response.health, Health::Healthy);
    assert_eq!(cycles, EXPECTED_V1_CYCLES, "deterministic resumed cycles {pages:?}");
    assert_eq!(&pages[..cycles - 1], &vec![V1_PAGES_PER_CYCLE + 1; cycles - 1][..], "every stalled cycle: 3 answered + the stalled request");
    crate::history_cache::test_ls::assert_cursor_reused(&model.cursors());
    assert_contiguous(&response, STEP);
    server.abort();
}

/// A damaged v2 part between cycles voids the cursor: the walk starts over and the final line
/// is still complete (fail-closed), never stitched across the hole.
#[tokio::test]
async fn v1_damaged_v2_part_discards_the_cursor_and_recollects_safely() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 15, 0) + 30;
    let model = model(day - chrono::Duration::days(20), day, now, STEP);
    model.stall_after_pages.store(V1_PAGES_PER_CYCLE, Ordering::SeqCst);
    let (base, server) = serve(model.clone()).await;
    let _clock = crate::test_chart_clock::Enabled::freeze(now, "V1DMG");
    let r = all_request("V1DMG", day, now, 100);
    let dir = std::path::Path::new(root.root())
        .join("history-cache/segments-v2")
        .join(r.key.file_id().unwrap());
    let mut damaged = false;
    let (cycles, pages, response) = cold_start_cycles(root.root(), &base, &model, &r, 10, |cycle| {
        if cycle == 1 && !damaged {
            let mut parts: Vec<_> = std::fs::read_dir(&dir)
                .expect("v2 store exists after the first cycle")
                .filter_map(|e| e.ok().map(|e| e.path()))
                .filter(|p| p.file_name().is_some_and(|n| n != "index.json"))
                .collect();
            parts.sort();
            let part = parts.into_iter().next().expect("a stored v2 part");
            std::fs::remove_file(part).unwrap();
            damaged = true;
        }
    })
    .await;
    eprintln!("V1 damaged part: {cycles} cycles, pages per cycle {pages:?}");
    assert!(damaged, "the first cycle must stay partial for the damage to matter");
    assert_eq!(response.health, Health::Healthy);
    assert_eq!(cycles, EXPECTED_V1_DAMAGED_CYCLES, "deterministic cycles {pages:?}");
    assert_eq!(&pages[..cycles - 1], &vec![V1_PAGES_PER_CYCLE + 1; cycles - 1][..], "every stalled cycle: 3 answered + the stalled request");
    crate::history_cache::test_ls::assert_cursor_discarded(&model.cursors(), 1);
    assert_contiguous(&response, STEP);
    server.abort();
}

/// Case C: an older `"all"` cache that still holds a daytime (ET 21:00) row. The watch bot's
/// `Tail` read returns only pre/regular/after rows and stays `Healthy`.
#[tokio::test]
async fn case_c_daytime_rows_in_an_old_all_cache_never_reach_the_watch_bot() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 15, 0) + 30;
    let model = model(day - chrono::Duration::days(20), day, now, STEP);
    let (base, server) = serve(model.clone()).await;
    let _clock = crate::test_chart_clock::Enabled::freeze(now, "CASEC");
    let mut p = provider(&base, None);
    let r = all_request("CASEC", day, now, 100);
    let cold = read_for_consumer(root.root(), &r, &mut p, true).await.unwrap();
    assert_eq!(cold.health, Health::Healthy);
    // An old cache wrote the previous evening's daytime bar next to the chronological rows.
    let daytime_ts = et_epoch(day.pred_opt().unwrap(), 21, 0);
    assert_eq!(crate::us_session::at(daytime_ts).code, crate::us_session::DAYTIME);
    let received = DateTime::from_timestamp(now, 0).unwrap();
    let batch = provider::Batch {
        bars: [(daytime_ts, candle(daytime_ts, 150.0))].into(),
        row_received: [(daytime_ts, received)].into(),
        received_at: Some(received),
        ..Default::default()
    };
    segments::write_received_v2(root.root(), &r, &batch, None).unwrap();
    let stored = segments::load_v2(root.root(), &r.key, None, None).unwrap().unwrap();
    assert!(stored.saved.bars.iter().any(|c| c.ts == daytime_ts), "the daytime row is really on disk");

    model.now.store(now + 300, Ordering::SeqCst);
    let mut later = r.clone();
    later.as_of = DateTime::from_timestamp(now + 300, 0).unwrap();
    let _clock = crate::test_chart_clock::Enabled::freeze(now + 300, "CASEC");
    model.hits.store(0, Ordering::SeqCst);
    let watch = read_for_consumer(root.root(), &later, &mut p, true).await.unwrap();
    eprintln!("Case C: {} pages, health {:?}, {} bars", model.hits.load(Ordering::SeqCst), watch.health, watch.bars.len());
    assert_eq!(watch.health, Health::Healthy);
    assert!(watch.bars.iter().all(|b| b.candle.ts != daytime_ts), "the stored daytime row is filtered");
    assert!(watch.bars.iter().all(|b| crate::us_minute::is_us_chronological_minute_bar(b.candle.ts, 5)));
    server.abort();
}
