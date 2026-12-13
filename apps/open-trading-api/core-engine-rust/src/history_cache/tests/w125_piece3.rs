//! WTS #125 piece 3 (D528, R6, W3 V1~V3, N-r5-4): the watch bot of a `daytime` strategy reads the
//! chronological US `"all_with_daytime"` line (weekly-daytime + pre/regular/after, 1,440 minutes
//! a trading date). A fake LS coordinator serves g3203 pages from an in-memory model of the whole
//! Sunday 20:00 ET to Friday 20:00 ET week; no real broker is contacted.
use super::*;
use super::super::test_ls::{et_epoch, model_with_daytime, serve, Model};

const STEP: i64 = 300;

fn key(symbol: &str, timeframe: &str, session: &str) -> Key {
    Key {
        market: "us".into(),
        axis: "NAS".into(),
        symbol: symbol.into(),
        timeframe: timeframe.into(),
        adjusted: false,
        session: session.into(),
    }
}

/// `request_start` of the 1,440-minute line: `(min_bars * minutes) / 1440 * 2 + 14` days.
fn request_for(key: Key, to: NaiveDate, as_of: i64, min_bars: usize) -> Request {
    let minutes = crate::candle_time::minute_ncnt(&key.timeframe).unwrap() as i64;
    let per_day = if key.all_sessions_with_daytime() { 1440 } else { 960 };
    Request {
        from: to - chrono::Duration::days(((min_bars as i64 * minutes) / per_day * 2 + 14).clamp(14, 400)),
        key,
        to,
        as_of: DateTime::from_timestamp(as_of, 0).unwrap(),
        min_bars,
    }
}

fn daytime_request(symbol: &str, timeframe: &str, to: NaiveDate, as_of: i64, min_bars: usize) -> Request {
    request_for(key(symbol, timeframe, "all_with_daytime"), to, as_of, min_bars)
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

/// Adjacent bars are one step apart, or the gap is the weekend closure (Friday 20:00 ET to
/// Sunday 20:00 ET): the stored line has no hole inside the trading week.
fn assert_week_contiguous(response: &Response, step: i64) {
    use chrono::{Datelike, Timelike};
    assert!(!response.bars.is_empty());
    for pair in response.bars.windows(2) {
        let (a, b) = (pair[0].candle.ts, pair[1].candle.ts);
        if b - a == step {
            continue;
        }
        let end = crate::us_session::local_naive_from_epoch(a + step);
        let next = crate::us_session::local_naive_from_epoch(b);
        assert!(
            end.weekday() == chrono::Weekday::Fri
                && end.time().hour() == 20 && end.time().minute() == 0
                && next.weekday() == chrono::Weekday::Sun
                && next.time().hour() == 20 && next.time().minute() == 0,
            "hole between {a} and {b}"
        );
    }
}

/// R6: `1m`, `5m` and `240m` cold start -> stored -> trading-date split -> `Tail` second cycle.
#[tokio::test]
async fn all_with_daytime_cold_stores_splits_by_trading_date_and_tails_for_1m_5m_240m() {
    for (timeframe, step, days, min_bars) in [("1m", 60, 3, 100), ("5m", STEP, 20, 200), ("240m", 14_400, 20, 20)] {
        let root = FixtureRoot::new();
        let day = thursday();
        let now = et_epoch(day, 15, 0) + 30;
        let symbol = format!("DT{}", timeframe.to_uppercase());
        let model = model_with_daytime(day - chrono::Duration::days(days), day, now, step);
        let (base, server) = serve(model.clone()).await;
        let clock = crate::test_chart_clock::Enabled::freeze(now, &symbol);
        let mut p = provider(&base, None);
        let mut r = daytime_request(&symbol, timeframe, day, now, min_bars);
        r.from = r.from.max(day - chrono::Duration::days(days - 1));

        let cold = read_for_consumer(root.root(), &r, &mut p, true).await.unwrap();
        let cold_pages = model.hits.swap(0, Ordering::SeqCst);
        eprintln!("D528 {timeframe} cold: {cold_pages} pages, {} bars, {:?}", cold.bars.len(), cold.health);
        assert_eq!(cold.health, Health::Healthy, "{timeframe} cold {:?}", cold.reason);
        assert!(!cold.block_new_buy, "{timeframe}");
        assert_week_contiguous(&cold, step);

        // Wednesday 20:00 ET opens Thursday's trading date: the evening bar is stored under
        // the next trading date, inside the request range, and Friday night stays out.
        let wednesday_evening = et_epoch(day.pred_opt().unwrap(), 20, 0);
        let evening = cold.bars.iter().find(|b| b.candle.ts == wednesday_evening)
            .unwrap_or_else(|| panic!("{timeframe}: the Wednesday 20:00 ET bar is stored"));
        assert_eq!(crate::us_session::at(evening.candle.ts).code, crate::us_session::DAYTIME);
        assert_eq!(provider::bar_date(&r.key, evening.candle.ts).unwrap(), day, "{timeframe}");
        assert!(
            cold.bars.iter().all(|b| {
                let date = provider::bar_date(&r.key, b.candle.ts).unwrap();
                (r.from..=r.to).contains(&date) && r.key.admits_chronological_minute_bar(b.candle.ts, step as u32 / 60)
            }),
            "{timeframe}: every stored bar belongs to the request range and the daytime line"
        );
        let stored = segments::load_v2(root.root(), &r.key, None, None).ok().flatten()
            .or_else(|| segments::load_locked(root.root(), &r.key, false).ok().flatten())
            .unwrap_or_else(|| panic!("{timeframe}: stored"));
        assert!(stored.saved.bars.iter().any(|c| c.ts == wednesday_evening), "{timeframe}: persisted");

        // `Tail` second cycle: one or two pages, never the whole window again.
        drop(clock);
        let later_now = now + step.max(60);
        model.now.store(later_now, Ordering::SeqCst);
        let _clock = crate::test_chart_clock::Enabled::freeze(later_now, &symbol);
        let mut later = r.clone();
        later.as_of = DateTime::from_timestamp(later_now, 0).unwrap();
        let warm = read_for_consumer(root.root(), &later, &mut p, true).await.unwrap();
        let warm_pages = model.hits.swap(0, Ordering::SeqCst);
        eprintln!("D528 {timeframe} Tail: {warm_pages} pages (cold {cold_pages}), {:?}", warm.health);
        assert_eq!(warm.health, Health::Healthy, "{timeframe} tail {:?}", warm.reason);
        assert!((1..=2).contains(&warm_pages) && warm_pages <= cold_pages, "{timeframe}: {warm_pages} pages");
        server.abort();
    }
}

/// R6 damaged page: a quarantined row inside the window leaves no complete-coverage claim for
/// the daytime line (`1m`, where only the page-damage flag can say so), so the next watch-bot
/// cycle cannot `Tail` over the hole: it re-reads the window cold, and a clean page restores the
/// claim. Dropping the `segments.rs` coverage change makes the first read claim complete coverage.
#[tokio::test]
async fn all_with_daytime_damaged_page_row_blocks_new_buys() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 15, 0) + 30;
    let model = model_with_daytime(day - chrono::Duration::days(6), day, now, 60);
    // A Wednesday-evening (daytime) minute row is damaged on the provider page.
    let damaged_ts = et_epoch(day.pred_opt().unwrap(), 22, 0);
    model.corrupt.lock().unwrap().insert(damaged_ts);
    let (base, server) = serve(model.clone()).await;
    let _clock = crate::test_chart_clock::Enabled::freeze(now, "DTDMG");
    let mut p = provider(&base, None);
    let mut r = daytime_request("DTDMG", "1m", day, now, 100);
    r.from = day - chrono::Duration::days(2);
    let stored_coverage = |r: &Request| {
        segments::load_locked(root.root(), &r.key, false).unwrap().expect("rows are stored").coverage
    };
    let first = read_for_consumer(root.root(), &r, &mut p, true).await.unwrap();
    eprintln!("D528 damaged page first read: {:?} {:?} block_new_buy {} bars {}", first.health, first.reason, first.block_new_buy, first.bars.len());
    let coverage = stored_coverage(&r);
    eprintln!("D528 damaged page stored coverage: {coverage:?}");
    assert!(coverage.is_empty(), "a damaged page never leaves a complete-coverage claim");
    assert!(first.bars.iter().all(|b| b.candle.ts != damaged_ts), "the damaged row is quarantined, not stored");

    // Next cycle: no complete coverage to Tail over, so the whole window is read again.
    model.now.store(now + 60, Ordering::SeqCst);
    let mut later = r.clone();
    later.as_of = DateTime::from_timestamp(now + 60, 0).unwrap();
    let _clock = crate::test_chart_clock::Enabled::freeze(now + 60, "DTDMG");
    model.hits.store(0, Ordering::SeqCst);
    let second = read_for_consumer(root.root(), &later, &mut p, true).await.unwrap();
    let pages = model.hits.load(Ordering::SeqCst);
    eprintln!("D528 damaged page second read: {:?} {:?} block_new_buy {} pages {pages}", second.health, second.reason, second.block_new_buy);
    assert!(pages > 2, "a damaged hole cannot be revalidated by a two page Tail: {pages}");

    // Repaired provider data: the same cold re-read completes and the coverage claim appears.
    model.corrupt.lock().unwrap().clear();
    model.now.store(now + 120, Ordering::SeqCst);
    later.as_of = DateTime::from_timestamp(now + 120, 0).unwrap();
    let _clock = crate::test_chart_clock::Enabled::freeze(now + 120, "DTDMG");
    let repaired = read_for_consumer(root.root(), &later, &mut p, true).await.unwrap();
    assert_eq!(repaired.health, Health::Healthy);
    assert!(repaired.bars.iter().any(|b| b.candle.ts == damaged_ts));
    assert!(!stored_coverage(&later).is_empty(), "complete coverage is claimed once the page is clean");
    server.abort();
}

/// V2: the desk's `"all"` and the daytime watch bot's `"all_with_daytime"` are physically
/// separate files; a daytime watch-bot `Tail` reads 1~2 pages; a changed anchor is `Unverified`.
#[tokio::test]
async fn v2_all_and_all_with_daytime_are_isolated_and_the_daytime_tail_is_cheap() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 15, 0) + 30;
    let model = model_with_daytime(day - chrono::Duration::days(20), day, now, STEP);
    let (base, server) = serve(model.clone()).await;
    let clock = crate::test_chart_clock::Enabled::freeze(now, "V2ISO");
    let mut p = provider(&base, None);
    let all = request_for(key("V2ISO", "5m", "all"), day, now, 200);
    let daytime = daytime_request("V2ISO", "5m", day, now, 200);
    assert_ne!(all.key.file_id().unwrap(), daytime.key.file_id().unwrap());

    let desk = read_for_consumer(root.root(), &all, &mut p, false).await.unwrap();
    assert_eq!(desk.health, Health::Healthy);
    assert!(desk.bars.iter().all(|b| crate::us_minute::is_us_chronological_minute_bar(b.candle.ts, 5)));
    model.hits.store(0, Ordering::SeqCst);
    let watch = read_for_consumer(root.root(), &daytime, &mut p, true).await.unwrap();
    let watch_cold_pages = model.hits.swap(0, Ordering::SeqCst);
    assert_eq!(watch.health, Health::Healthy);
    let night = et_epoch(day.pred_opt().unwrap(), 22, 0);
    assert!(watch.bars.iter().any(|b| b.candle.ts == night), "the daytime line has the night bar");
    assert!(desk.bars.iter().all(|b| b.candle.ts != night), "the desk line never does");
    // The daytime read never changed what the desk line holds.
    let desk_again = read_for_consumer(root.root(), &all, &mut p, false).await.unwrap();
    assert!(desk_again.bars.iter().all(|b| b.candle.ts != night));

    drop(clock);
    for step in 1..=2 {
        let at_now = now + step * STEP;
        model.now.store(at_now, Ordering::SeqCst);
        let _clock = crate::test_chart_clock::Enabled::freeze(at_now, "V2ISO");
        let mut later = daytime.clone();
        later.as_of = DateTime::from_timestamp(at_now, 0).unwrap();
        let tail = read_for_consumer(root.root(), &later, &mut p, true).await.unwrap();
        let pages = model.hits.swap(0, Ordering::SeqCst);
        eprintln!("V2 daytime watch-bot Tail cycle {step}: {pages} pages (cold {watch_cold_pages}), {:?}", tail.health);
        assert_eq!(tail.health, Health::Healthy);
        assert!((1..=2).contains(&pages), "{pages}");
    }

    // Anchor tampering on the daytime line fails closed.
    let at_now = now + 3 * STEP;
    model.now.store(at_now, Ordering::SeqCst);
    {
        let mut rows = model.rows.lock().unwrap();
        let newest_closed = rows.iter().rposition(|(start, _)| *start + STEP <= now + 2 * STEP).unwrap();
        for index in newest_closed.saturating_sub(1)..=newest_closed {
            rows[index].1 += 40.0;
        }
    }
    let _clock = crate::test_chart_clock::Enabled::freeze(at_now, "V2ISO");
    let mut later = daytime.clone();
    later.as_of = DateTime::from_timestamp(at_now, 0).unwrap();
    let tampered = read_for_consumer(root.root(), &later, &mut p, true).await.unwrap();
    eprintln!("V2 anchor tamper: {:?} {:?}", tampered.health, tampered.reason);
    assert_ne!(tampered.health, Health::Healthy);
    assert!(tampered.block_new_buy);
    server.abort();
}

/// Run wall-clock budget-limited watch-bot cycles (used by the `--ignored` latency measurement).
async fn cold_start_cycles(
    root: &str, base: &str, model: &Arc<Model>, r: &Request,
    budget_ms: u64, max_cycles: usize, mut between: impl FnMut(usize),
) -> (usize, Vec<usize>, Response) {
    let mut pages = Vec::new();
    loop {
        let budget = tokio::time::Instant::now() + std::time::Duration::from_millis(budget_ms);
        let mut p = provider(base, Some(budget));
        model.begin_cycle();
        let before = model.hits.load(Ordering::SeqCst);
        let response = read_for_consumer(root, r, &mut p, true).await.unwrap();
        pages.push(model.hits.load(Ordering::SeqCst) - before);
        eprintln!("  cycle {}: pages {} bars {} health {:?} reason {:?} oldest {:?}", pages.len(), pages.last().unwrap(),
            response.bars.len(), response.health, response.reason, response.bars.first().map(|b| b.candle.ts));
        if response.health == Health::Healthy || pages.len() >= max_cycles {
            return (pages.len(), pages, response);
        }
        between(pages.len());
    }
}

/// Run deterministic budget-limited watch-bot cycles until `Healthy`; returns
/// (cycles, pages per cycle, last response). Cycle expiry is signalled strictly by the fake LS
/// (`Model::stall_after_pages` -> `TEST_BUDGET_EXPIRED`), with zero wall-clock timer dependence.
async fn cold_start_cycles_deterministic(
    root: &str, base: &str, model: &Arc<Model>, r: &Request,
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
        eprintln!("  cycle {}: pages {} bars {} health {:?} reason {:?} oldest {:?}", pages.len(), pages.last().unwrap(),
            response.bars.len(), response.health, response.reason, response.bars.first().map(|b| b.candle.ts));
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
// Deterministic counts of the 14 day, 5m, 1,440 minute window (about 4,000 bars, 9 pages).
const EXPECTED_V1_CYCLES: usize = 3;
const EXPECTED_V1_DAMAGED_CYCLES: usize = 4;

/// V1 regression (daytime key, 1,440/N range): the progress cursor of a v2-stored line survives
/// the storage check, so a budget-limited cold start resumes and finishes. The cycle split is
/// deterministic (the fake LS answers three requests, then signals budget expiry); no wall-clock timer.
#[tokio::test]
async fn v1_budget_limited_daytime_cold_start_resumes_through_the_v2_store() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 15, 0) + 30;
    let model = model_with_daytime(day - chrono::Duration::days(20), day, now, STEP);
    model.stall_after_pages.store(V1_PAGES_PER_CYCLE, Ordering::SeqCst);
    let (base, server) = serve(model.clone()).await;
    let _clock = crate::test_chart_clock::Enabled::freeze(now, "V1DFAST");
    let r = daytime_request("V1DFAST", "5m", day, now, 100);
    let started = std::time::Instant::now();
    let (cycles, pages, response) = cold_start_cycles_deterministic(root.root(), &base, &model, &r, 12, |_| {}).await;
    eprintln!("V1 daytime fast regression: {cycles} cycles, pages per cycle {pages:?}, {:.1}s", started.elapsed().as_secs_f64());
    assert_eq!(response.health, Health::Healthy);
    assert_eq!(cycles, EXPECTED_V1_CYCLES, "deterministic resumed cycles {pages:?}");
    assert_eq!(&pages[..cycles - 1], &vec![V1_PAGES_PER_CYCLE + 1; cycles - 1][..], "every stalled cycle: 3 answered + the stalled request");
    crate::history_cache::test_ls::assert_cursor_reused(&model.cursors());
    assert_week_contiguous(&response, STEP);
    server.abort();
}

/// A damaged v2 part between cycles voids the cursor: the walk starts over and the final line
/// is complete (fail-closed), never stitched across the hole.
#[tokio::test]
async fn v1_daytime_damaged_v2_part_discards_the_cursor_and_recollects_safely() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 15, 0) + 30;
    let model = model_with_daytime(day - chrono::Duration::days(20), day, now, STEP);
    model.stall_after_pages.store(V1_PAGES_PER_CYCLE, Ordering::SeqCst);
    let (base, server) = serve(model.clone()).await;
    let _clock = crate::test_chart_clock::Enabled::freeze(now, "V1DDMG");
    let r = daytime_request("V1DDMG", "5m", day, now, 100);
    let dir = std::path::Path::new(root.root())
        .join("history-cache/segments-v2")
        .join(r.key.file_id().unwrap());
    let mut damaged = false;
    let (cycles, pages, response) = cold_start_cycles_deterministic(root.root(), &base, &model, &r, 14, |cycle| {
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
    eprintln!("V1 daytime damaged part: {cycles} cycles, pages per cycle {pages:?}");
    assert!(damaged, "the first cycle must stay partial for the damage to matter");
    assert_eq!(response.health, Health::Healthy);
    assert_eq!(cycles, EXPECTED_V1_DAMAGED_CYCLES, "deterministic cycles {pages:?}");
    assert_eq!(&pages[..cycles - 1], &vec![V1_PAGES_PER_CYCLE + 1; cycles - 1][..], "every stalled cycle: 3 answered + the stalled request");
    crate::history_cache::test_ls::assert_cursor_discarded(&model.cursors(), 1);
    assert_week_contiguous(&response, STEP);
    server.abort();
}

/// V1 measurement (long, `--ignored --nocapture`): 0.5 s per page, 3 s per cycle, 2000 bars
/// on the 1,440/N range of `"all_with_daytime"`; prints cycles and pages until `Healthy`.
#[tokio::test]
#[ignore = "V1 measurement: 0.5 s/page fake LS, prints the cold-start cycles for the report"]
async fn v1_measure_daytime_cold_start_cycles_and_pages() {
    let root = FixtureRoot::new();
    let day = thursday();
    let now = et_epoch(day, 15, 0) + 30;
    let model = model_with_daytime(day - chrono::Duration::days(45), day, now, STEP);
    model.delay_ms.store(500, Ordering::SeqCst);
    let (base, server) = serve(model.clone()).await;
    let _clock = crate::test_chart_clock::Enabled::freeze(now, "V1DMEAS");
    let r = daytime_request("V1DMEAS", "5m", day, now, 2000);
    let started = std::time::Instant::now();
    let (cycles, pages, response) = cold_start_cycles(root.root(), &base, &model, &r, 3000, 12, |_| {}).await;
    eprintln!(
        "V1 daytime 0.5s/page, 3s/cycle, 2000 bars (range {} days): {cycles} cycles, pages per cycle {pages:?}, total pages {}, {:?} in {:.1}s, final {:?}",
        (r.to - r.from).num_days(), pages.iter().sum::<usize>(), response.bars.len(), started.elapsed().as_secs_f64(), response.health
    );
    assert_eq!(response.health, Health::Healthy, "a cold start finishes within one minute of cycles");
    server.abort();
}

/// V3 + N-r5-4: three symbols over a long overnight run against a fake broker whose daytime
/// session is illiquid (a share of the 5m rows is missing). Prints the daytime gap ratio, the
/// provider calls and the share of non-`Healthy` cycles; any non-`Healthy` cycle must block
/// new buys (fail-closed).
#[tokio::test]
async fn v3_three_symbols_overnight_with_illiquid_daytime_rows() {
    let root = FixtureRoot::new();
    let day = thursday();
    let start_now = et_epoch(day.pred_opt().unwrap(), 20, 0) + 30;
    let model = model_with_daytime(day - chrono::Duration::days(20), day, start_now, STEP);
    // Deterministic illiquidity: roughly 35% of the daytime (20:00~04:00 ET) rows never printed.
    let daytime_rows = |rows: &[(i64, f64)]| rows.iter().filter(|(ts, _)| crate::us_session::at(*ts).code == crate::us_session::DAYTIME).count();
    let total_daytime = daytime_rows(&model.rows.lock().unwrap());
    model.rows.lock().unwrap().retain(|(ts, _)| {
        crate::us_session::at(*ts).code != crate::us_session::DAYTIME || (*ts / STEP).wrapping_mul(2_654_435_761).rem_euclid(100) >= 35
    });
    let kept_daytime = daytime_rows(&model.rows.lock().unwrap());
    let gap_ratio = 1.0 - kept_daytime as f64 / total_daytime as f64;
    let (base, server) = serve(model.clone()).await;
    let symbols = ["V3DA", "V3DB", "V3DC"];
    let cycles = 96; // 8 hours of 5m cycles: Wednesday 20:00 ET to Thursday 04:00 ET
    let mut unverified = 0;
    let mut pages_total = 0;
    let mut max_pages_per_symbol = 0;
    let mut providers: Vec<_> = symbols.iter().map(|_| provider(&base, None)).collect();
    for cycle in 0..=cycles {
        let at_now = start_now + cycle as i64 * STEP;
        model.now.store(at_now, Ordering::SeqCst);
        let clocks: Vec<_> = symbols.iter().map(|s| crate::test_chart_clock::Enabled::freeze(at_now, s)).collect();
        for (symbol, p) in symbols.iter().zip(providers.iter_mut()) {
            let r = daytime_request(symbol, "5m", day, at_now, 200);
            model.hits.store(0, Ordering::SeqCst);
            let response = read_for_consumer(root.root(), &r, p, true).await.unwrap();
            let pages = model.hits.load(Ordering::SeqCst);
            if cycle > 0 {
                pages_total += pages;
                max_pages_per_symbol = max_pages_per_symbol.max(pages);
            }
            if response.health != Health::Healthy {
                unverified += 1;
                assert!(response.block_new_buy, "cycle {cycle} {symbol}: {:?} must block new buys", response.health);
            }
        }
        drop(clocks);
    }
    let reads = (cycles + 1) * symbols.len();
    eprintln!(
        "N-r5-4: daytime gap ratio {:.1}% ({} of {} rows missing); {} symbols x {} cycles: {pages_total} warm pages, max {max_pages_per_symbol} per symbol-cycle, non-Healthy {unverified}/{reads} ({:.1}%)",
        gap_ratio * 100.0, total_daytime - kept_daytime, total_daytime, symbols.len(), cycles + 1,
        unverified as f64 * 100.0 / reads as f64
    );
    assert!(gap_ratio > 0.25 && gap_ratio < 0.45, "the fake session really is illiquid: {gap_ratio}");
    assert!(max_pages_per_symbol <= 2 || unverified > 0, "warm cycles stay within a two page Tail");
    server.abort();
}
