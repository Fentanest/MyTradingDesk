use super::*;
use std::sync::atomic::Ordering;
struct Root {
    root: String,
    _temp: crate::test_temp::TestTempDir,
}
impl Root {
    fn new() -> Self {
        let temp = crate::test_temp::TestTempDir::new("chart-native-segments");
        let root = temp.as_str().to_owned();
        Self { root, _temp: temp }
    }
}
impl Drop for Root {
    fn drop(&mut self) {
        let mut pins = PINS.lock().unwrap();
        pins.active.retain(|(root, _), _| root != &self.root);
        pins.views.retain(|(root, _), _| root != &self.root);
        pins.job_owners.retain(|(root, _), _| root != &self.root);
        drop(pins);
        STATUS.lock().unwrap().remove(&self.root);
    }
}
fn request(symbol: &str) -> Request {
    crate::history_cache::tests::common::request(
        "us",
        "NAS",
        symbol,
        "1m",
        false,
        "all",
        "2026-11-05",
        "2026-11-12",
        "2026-11-13T00:00:00Z",
        1,
    )
}
fn batch(count: usize) -> provider::Batch {
    let start = crate::us_session::local_yyyymmdd_hhmmss_to_epoch("20261105", "100000");
    batch_from(start, count)
}

fn batch_from(start: i64, count: usize) -> provider::Batch {
    let mut batch = provider::Batch::default();
    batch.received_at = Some("2026-11-13T00:00:00Z".parse().unwrap());
    let mut observation = crate::ls_rest::OverseasChartFetch {
        tr: "g3203".into(),
        request_generation: 17,
        first_page_requested_at: Some(start + count as i64 * 60 + 60),
        end_signal: Some(crate::ls_rest::EndSignal::TrContN),
        ..Default::default()
    };
    for i in 0..count {
        let c = Candle::new(
            start + i as i64 * 60,
            100.,
            102.,
            99.,
            101.,
            if i % 7 == 0 { 0. } else { 10. },
        );
        batch.bars.insert(c.ts, c);
        let session = crate::us_session::at(c.ts);
        observation.candles.push(crate::ls_rest::OverseasCandle {
            ts: c.ts,
            local_date: session.et_date.replace('-', ""),
            local_time: session.et_time.replace(':', ""),
            trading_date: session.trading_date,
            session: Some("regular"),
            open: c.open,
            high: c.high,
            low: c.low,
            close: c.close,
            volume: c.volume,
            amount: i as f64 + 0.25,
        });
    }
    batch.observation = Some(observation);
    batch
}

fn sparse_legacy(root: &Root, key: &Key, bytes: u64) -> PathBuf {
    let dir = Path::new(&root.root).join("history-cache");
    std::fs::create_dir_all(&dir).unwrap();
    let path = dir.join(format!("{}.json", key.file_id().unwrap()));
    std::fs::File::create(&path).unwrap().set_len(bytes).unwrap();
    path
}

fn period_request(axis: &str, timeframe: &str, label: &str) -> Request {
    let mut r = request("005930");
    r.key = Key {
        market: "kr".into(),
        axis: axis.into(),
        symbol: "005930".into(),
        timeframe: timeframe.into(),
        adjusted: true,
        session: axis.into(),
    };
    r.from = label.parse().unwrap();
    r.to = r.from;
    r
}

fn period_row(r: &Request, close: f64) -> Candle {
    let ts = r.to.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
    Candle::new(ts, close, close + 1., close - 1., close, 10.)
}

fn received_period(row: Candle, receipt: Option<DateTime<Utc>>) -> provider::Batch {
    provider::Batch {
        bars: [(row.ts, row)].into(),
        received_at: receipt,
        row_received: receipt.into_iter().map(|at| (row.ts, at)).collect(),
        ..Default::default()
    }
}

fn read_period_bar(root: &Root, r: &Request) -> (Saved, Bar) {
    let path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    let (saved, missing) =
        super::super::load_report(&path, &r.key, None, Some((r.from, r.to)), false, true).unwrap();
    assert!(missing.is_empty());
    let saved = saved.unwrap();
    let label = r.to.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
    let row = saved.bars.iter().find(|c| c.ts == label).unwrap();
    let bar = observed_bar_received(r, *row, saved.received_at.get(&row.ts).copied()).unwrap();
    (saved, bar)
}

#[test]
fn period_native_price_never_borrows_the_legacy_row_receipt() {
    let root = Root::new();
    let mut r = period_request("J", "D", "2026-11-12");
    r.as_of = "2026-11-12T22:00:00Z".parse().unwrap(); // 07:00 KST
    let row = period_row(&r, 100.);
    let old_row = Candle {
        ts: row.ts - 86400,
        ..row
    };
    let coverage_start = r.from.pred_opt();
    let late = "2026-11-12T21:30:00Z".parse().unwrap(); // 06:30 KST
    let early = "2026-11-12T20:38:00Z".parse().unwrap(); // 05:38 KST
    let legacy = Saved {
        key: r.key.clone(),
        bars: vec![old_row, row],
        pending_before: None,
        covered_from: coverage_start,
        first_supplied_ts: Some(old_row.ts),
        krx_finality_version: 2,
        received_at: [(old_row.ts, late), (row.ts, late)].into(),
    };
    let path = sparse_legacy(&root, &r.key, 0);
    std::fs::write(&path, serde_json::to_vec(&legacy).unwrap()).unwrap();
    std::fs::File::open(&path)
        .unwrap()
        .set_modified(r.as_of.into())
        .unwrap();
    let fresh = period_row(&r, 105.);
    for receipt in [Some(early), None] {
        write_received(&root.root, &r, &received_period(fresh, receipt), None).unwrap();
        let (saved, bar) = read_period_bar(&root, &r);
        assert_eq!(bar.candle, fresh);
        assert_eq!(bar.bar_observed_at, receipt);
        assert_eq!(bar.state, PeriodState::Forming);
        assert_eq!(saved.bars, [old_row, fresh]);
        assert_eq!(saved.received_at.get(&old_row.ts), Some(&late));
        assert_eq!(saved.covered_from, coverage_start);
        assert_eq!(saved.krx_finality_version, 2);
        let native = load_native(&root.root, &r.key, false).unwrap().unwrap();
        assert_eq!(native.saved.covered_from, coverage_start);
        assert_eq!(native.saved.received_at.get(&row.ts).copied(), receipt);
    }
}

#[test]
fn period_file_mtime_cannot_close_rows_without_receipts() {
    for native in [false, true] {
        let root = Root::new();
        let mut r = period_request("UN", "D", "2026-11-12");
        r.as_of = "2026-11-12T22:00:00Z".parse().unwrap(); // 07:00 KST
        let row = period_row(&r, 100.);
        let path = if native {
            write_received(&root.root, &r, &received_period(row, None), None).unwrap();
            let dir = directory(&root.root, &r.key).unwrap();
            let index = read_index(&dir, &r.key).unwrap().unwrap();
            dir.join(&index.parts["2026"].file)
        } else {
            let path = sparse_legacy(&root, &r.key, 0);
            let old = serde_json::json!({"key": r.key, "bars": [row]});
            std::fs::write(&path, serde_json::to_vec(&old).unwrap()).unwrap();
            path
        };
        let old: serde_json::Value =
            serde_json::from_slice(&std::fs::read(&path).unwrap()).unwrap();
        assert!(old.get("received_at").is_none());
        let file = std::fs::File::open(path).unwrap();
        file.set_modified(r.as_of.into()).unwrap();
        assert_eq!(
            file.metadata().unwrap().modified().unwrap(),
            SystemTime::from(r.as_of)
        );
        let (_, bar) = read_period_bar(&root, &r);
        assert_eq!(bar.candle, row);
        assert_eq!(bar.bar_observed_at, None);
        assert_eq!(bar.state, PeriodState::Forming);
        assert!(!bar.current_bar);
    }
}

#[test]
fn period_receipts_follow_the_six_am_kst_boundary_on_each_axis() {
    for axis in ["J", "NX", "UN"] {
        for (tf, label, end) in [
            ("D", "2026-11-12", "2026-11-12T21:00:00Z"),
            ("W", "2026-11-13", "2026-11-15T21:00:00Z"),
            ("M", "2026-11-30", "2026-11-30T21:00:00Z"),
            ("Y", "2026-12-31", "2026-12-31T21:00:00Z"),
        ] {
            let root = Root::new();
            let mut r = period_request(axis, tf, label);
            let boundary = end.parse::<DateTime<Utc>>().unwrap();
            for (minutes, close, state) in [
                (-506, 206500., PeriodState::Forming), // 21:34 KST
                (-207, 206600., PeriodState::Forming), // 02:33 KST
                (-22, 208000., PeriodState::Forming),  // 05:38 KST
                (-1, 208000., PeriodState::Forming),   // 05:59 KST
                (1, 208500., PeriodState::Closed),     // 06:01 KST
            ] {
                r.as_of = boundary + chrono::Duration::minutes(minutes);
                let row = period_row(&r, close);
                let coverage = (minutes == -506).then_some(Coverage {
                    from: r.from,
                    to: r.to,
                    as_of: r.as_of,
                    complete: true,
                });
                write_received(&root.root, &r, &received_period(row, Some(r.as_of)), coverage)
                    .unwrap();
                let (saved, bar) = read_period_bar(&root, &r);
                assert_eq!(saved.covered_from, Some(r.from), "{axis}/{tf}");
                assert_eq!(saved.krx_finality_version, 2, "{axis}/{tf}");
                assert_eq!(bar.candle, row, "{axis}/{tf}/{minutes}");
                assert_eq!(bar.bar_observed_at, Some(r.as_of), "{axis}/{tf}/{minutes}");
                assert_eq!(
                    bar.settlement_at,
                    boundary.timestamp(),
                    "{axis}/{tf}/{minutes}"
                );
                assert_eq!(bar.state, state, "{axis}/{tf}/{minutes}");
                if minutes == -22 {
                    let later = Request {
                        as_of: boundary + chrono::Duration::hours(1),
                        ..r.clone()
                    };
                    let (_, stale) = read_period_bar(&root, &later);
                    assert_eq!(stale.candle, row);
                    assert_eq!(stale.bar_observed_at, Some(r.as_of));
                    assert_eq!(stale.state, PeriodState::Forming);
                }
            }
            let row = period_row(&r, 208500.);
            let year = &label[..4];
            assert_eq!(date_bucket(&r.key, &row).unwrap(), year);
            let (start, end) = bucket_span(&r.key, year).unwrap();
            assert_eq!(start, format!("{year}-01-01").parse::<NaiveDate>().unwrap());
            assert_eq!(end, format!("{year}-12-31").parse::<NaiveDate>().unwrap());
            for snapshot in [
                load_window(&root.root, &r.key, r.from, r.to, false),
                load_native(&root.root, &r.key, false),
                load_recent(&root.root, &r.key, 1),
            ] {
                let saved = snapshot.unwrap().unwrap().saved;
                assert_eq!(saved.bars, [row], "{axis}/{tf}");
                assert_eq!(saved.received_at, [(row.ts, r.as_of)].into(), "{axis}/{tf}");
            }
            let next_period = crate::candle_expectations::Timeframe::parse(tf)
                .unwrap()
                .bounds(r.to)
                .unwrap()
                .1
                .succ_opt()
                .unwrap();
            let before = load_before(&root.root, &r.key, next_period, 1).unwrap();
            assert_eq!(before, [(row, Some(r.as_of))], "{axis}/{tf}");
        }
    }
}

struct DailyFixture {
    source: provider::Batch,
    requests: Vec<(NaiveDate, NaiveDate)>,
}

impl provider::Provider for DailyFixture {
    async fn fetch(
        &mut self,
        r: &Request,
        calls: &mut usize,
    ) -> Result<provider::Batch, provider::Failure> {
        *calls += 1;
        self.requests.push((r.from, r.to));
        let mut batch = self.source.clone();
        batch.bars.retain(|ts, _| {
            let date = provider::bar_date(&r.key, *ts).unwrap();
            (r.from..=r.to).contains(&date)
        });
        batch
            .row_received
            .retain(|ts, _| batch.bars.contains_key(ts));
        Ok(batch)
    }
}

// The first and last labels sit outside the requested periods.
fn check_official_period_window(tf: &str, labels: &[&str], from: &str, to: &str) {
    let root = Root::new();
    let mut r = period_request("J", tf, labels[0]);
    r.to = labels.last().unwrap().parse().unwrap();
    let rows = labels
        .iter()
        .enumerate()
        .map(|(i, label)| period_row(&period_request("J", tf, label), 100. + i as f64))
        .collect::<Vec<_>>();
    let receipt = Some(r.as_of);
    let mut source = provider::Batch {
        received_at: receipt,
        ..Default::default()
    };
    for &row in &rows {
        source.bars.insert(row.ts, row);
        source.row_received.insert(row.ts, r.as_of);
    }
    let coverage = Coverage {
        from: r.from,
        to: r.to,
        as_of: r.as_of,
        complete: true,
    };
    write_received(&root.root, &r, &source, Some(coverage)).unwrap();
    r.from = from.parse().unwrap();
    r.to = to.parse().unwrap();
    let selected = &rows[1..rows.len() - 1];
    let snapshot = load_window(&root.root, &r.key, r.from, r.to, false)
        .unwrap()
        .unwrap();
    assert_eq!(snapshot.saved.bars, selected);
    assert_eq!(
        snapshot.saved.received_at,
        selected
            .iter()
            .map(|c| (c.ts, r.as_of))
            .collect::<BTreeMap<_, _>>()
    );
    let [clipped] = snapshot.coverage.as_slice() else {
        panic!("expected one coverage range")
    };
    assert_eq!((clipped.from, clipped.to), (r.from, r.to));
    assert_eq!(clipped.as_of, r.as_of);
    assert!(clipped.complete);
    assert_eq!(
        load_before(&root.root, &r.key, r.from, 2).unwrap(),
        [(rows[0], receipt)]
    );

    let legacy = Root::new();
    let legacy_path = sparse_legacy(&legacy, &r.key, 0);
    let mut saved = snapshot.saved;
    saved.bars = rows;
    saved.received_at = source.row_received;
    std::fs::write(&legacy_path, serde_json::to_vec(&saved).unwrap()).unwrap();
    let native_path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    for planning in [false, true] {
        let load = |path| {
            super::super::load_report(path, &r.key, None, Some((r.from, r.to)), false, planning)
                .unwrap()
                .0
                .unwrap()
                .bars
        };
        assert_eq!(load(&legacy_path), load(&native_path));
    }
}

#[test]
fn official_period_window_cross_year_week_keeps_the_provider_label() {
    check_official_period_window(
        "W",
        &["2025-12-22", "2025-12-29", "2026-01-05", "2026-01-12"],
        "2026-01-01",
        "2026-01-10",
    );
}

#[test]
fn official_period_window_mid_month_keeps_start_and_end_labels() {
    check_official_period_window(
        "M",
        &["2026-04-01", "2026-05-01", "2026-06-01", "2026-07-01"],
        "2026-05-15",
        "2026-06-15",
    );
    check_official_period_window(
        "M",
        &["2025-12-31", "2026-01-30", "2026-02-27"],
        "2026-01-01",
        "2026-01-15",
    );
}

#[test]
fn official_period_window_mid_year_keeps_the_year_start_label() {
    check_official_period_window(
        "Y",
        &["2025-01-01", "2026-01-01", "2027-01-01"],
        "2026-06-01",
        "2026-11-01",
    );
}

#[tokio::test]
async fn official_weekly_read_persists_all_2100_rows() {
    let root = Root::new();
    let mut r = period_request("J", "W", "2026-11-13");
    r.from = r.to - chrono::Duration::weeks(2099);
    let rows = (0..2100)
        .map(|week| {
            period_row(
                &Request {
                    to: r.from + chrono::Duration::weeks(week),
                    ..r.clone()
                },
                100. + week as f64,
            )
        })
        .collect::<Vec<_>>();
    let mut p = DailyFixture {
        source: provider::Batch {
            bars: rows.iter().map(|c| (c.ts, *c)).collect(),
            row_received: rows.iter().map(|c| (c.ts, r.as_of)).collect(),
            received_at: Some(r.as_of),
            ..Default::default()
        },
        requests: vec![],
    };
    // Each request remains inside Request::validate's 20-year limit.
    for window in rows.chunks(700) {
        r.from = provider::bar_date(&r.key, window[0].ts).unwrap();
        r.to = provider::bar_date(&r.key, window.last().unwrap().ts).unwrap();
        let response = super::super::read(&root.root, &r, &mut p).await.unwrap();
        assert!(response.verified);
        assert_eq!(response.provider_calls, 1);
        assert_eq!(
            response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
            window
        );
    }
    assert_eq!(
        load_native(&root.root, &r.key, false)
            .unwrap()
            .unwrap()
            .saved
            .bars,
        rows
    );
    let legacy_path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    assert!(!legacy_path.exists());
}

#[tokio::test]
async fn official_wmy_read_persists_the_actual_post_boundary_receipt() {
    for axis in ["J", "NX", "UN"] {
        for (tf, label, end) in [
            ("W", "2026-11-13", "2026-11-15T21:00:00Z"),
            ("M", "2026-11-30", "2026-11-30T21:00:00Z"),
            ("Y", "2026-12-31", "2026-12-31T21:00:00Z"),
        ] {
            let root = Root::new();
            let mut r = period_request(axis, tf, label);
            let boundary: DateTime<Utc> = end.parse().unwrap();
            let early = boundary - chrono::Duration::minutes(22);
            let late = boundary + chrono::Duration::minutes(1);
            let row = period_row(&r, 100.);
            r.as_of = early;
            let mut p = DailyFixture {
                source: received_period(row, Some(early)),
                requests: vec![],
            };
            let first = super::super::read(&root.root, &r, &mut p).await.unwrap();
            assert_eq!(first.bars[0].state, PeriodState::Forming, "{axis}/{tf}");
            assert_eq!(first.bars[0].bar_observed_at, Some(early));

            r.as_of = boundary + chrono::Duration::hours(1);
            p.source = provider::Batch::default();
            let stale = super::super::read(&root.root, &r, &mut p).await.unwrap();
            assert_eq!(stale.provider_calls, 1);
            assert!(!stale.verified);
            assert_eq!(stale.bars[0].candle, row);
            assert_eq!(stale.bars[0].state, PeriodState::Forming, "{axis}/{tf}");
            assert_eq!(stale.bars[0].bar_observed_at, Some(early));

            p.source = received_period(row, Some(late));
            p.source.received_at = Some(boundary - chrono::Duration::minutes(1));
            let fresh = super::super::read(&root.root, &r, &mut p).await.unwrap();
            assert!(fresh.verified && fresh.bars[0].provider_received);
            assert_eq!(fresh.bars[0].state, PeriodState::Closed, "{axis}/{tf}");
            let snapshot = load_window(&root.root, &r.key, r.from, r.to, false)
                .unwrap()
                .unwrap();
            assert_eq!(snapshot.observed_at, Some(late));
            assert_eq!(snapshot.saved.krx_finality_version, 2);
            assert_eq!(snapshot.saved.received_at, [(row.ts, late)].into());
            let (_, reloaded) = read_period_bar(&root, &r);
            assert_eq!(reloaded.candle, row);
            assert_eq!(reloaded.bar_observed_at, Some(late));
            assert_eq!(reloaded.state, PeriodState::Closed, "{axis}/{tf}");
        }
    }
}

#[tokio::test]
async fn daily_native_window_keeps_2500_rows_and_rechecks_only_the_tail() {
    use chrono::{Datelike, Duration, Weekday};
    let root = Root::new();
    let mut r = period_request("J", "D", "2016-01-04");
    let trading_day = |day: &NaiveDate| !matches!(day.weekday(), Weekday::Sat | Weekday::Sun);
    let days: Vec<_> = r.from.iter_days().filter(trading_day).take(2501).collect();
    r.to = days[2499];
    r.as_of =
        r.to.succ_opt()
            .unwrap()
            .and_hms_opt(0, 0, 0)
            .unwrap()
            .and_utc();
    let rows: Vec<_> = days
        .iter()
        .enumerate()
        .map(|(i, day)| {
            let ts = day.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
            let close = 100. + i as f64;
            Candle::new(ts, close, close + 1., close - 1., close, 10.)
        })
        .collect();
    let at = r.as_of;
    let mut p = DailyFixture {
        source: provider::Batch {
            bars: rows[..2500].iter().map(|row| (row.ts, *row)).collect(),
            row_received: rows[..2500].iter().map(|row| (row.ts, at)).collect(),
            received_at: Some(at),
            ..Default::default()
        },
        requests: vec![],
    };
    let cold = super::super::read(&root.root, &r, &mut p).await.unwrap();
    assert_eq!(cold.provider_calls, 1);
    assert!(cold.verified);
    let path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    let stored = super::super::load(&path, &r.key).unwrap().unwrap();
    assert_eq!(stored.bars.len(), 2500);
    assert_eq!(stored.bars, rows[..2500]);
    assert!(!path.exists());
    let native = load_native(&root.root, &r.key, false).unwrap().unwrap();
    assert_eq!(native.saved.bars, rows[..2500]);

    let old_json = serde_json::to_vec(&serde_json::json!({"key":r.key, "bars":[rows[0]]})).unwrap();
    std::fs::write(&path, &old_json).unwrap();
    let old_mtime = std::fs::metadata(&path).unwrap().modified().unwrap();
    let dir = directory(&root.root, &r.key).unwrap();
    let index = read_index(&dir, &r.key).unwrap().unwrap();
    let untouched = dir.join(&index.parts.first_key_value().unwrap().1.file);
    let held = Path::new(&root.root).join("held-part");
    std::fs::rename(&untouched, &held).unwrap();
    std::fs::create_dir(&untouched).unwrap();
    r.from = days[2495];
    // Scrollback strictly before the verified tail needs no provider call.
    r.to = days[2498];
    let warm = super::super::read(&root.root, &r, &mut p).await.unwrap();
    assert_eq!(warm.provider_calls, 0);
    assert!(warm.verified);
    assert_eq!(
        warm.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
        rows[2495..2499]
    );
    assert!(warm
        .bars
        .iter()
        .all(|b| b.bar_observed_at == Some(at) && !b.provider_received));
    assert_eq!(p.requests.len(), 1);

    r.to = days[2500];
    r.as_of =
        r.to.succ_opt()
            .unwrap()
            .and_hms_opt(0, 0, 0)
            .unwrap()
            .and_utc()
            + Duration::minutes(1);
    p.source.bars.insert(rows[2500].ts, rows[2500]);
    p.source.received_at = Some(r.as_of);
    p.source
        .row_received
        .values_mut()
        .for_each(|receipt| *receipt = r.as_of);
    p.source.row_received.insert(rows[2500].ts, r.as_of);
    let updated = super::super::read(&root.root, &r, &mut p).await.unwrap();
    assert_eq!(updated.provider_calls, 1);
    assert!(updated.verified);
    assert_eq!(p.requests[1], (days[2498], days[2500]));
    assert_eq!(
        updated.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
        rows[2495..]
    );
    assert_eq!(updated.bars.last().unwrap().bar_observed_at, Some(r.as_of));
    assert!(untouched.is_dir());
    assert_eq!(std::fs::read(&path).unwrap(), old_json);
    assert_eq!(
        std::fs::metadata(path).unwrap().modified().unwrap(),
        old_mtime
    );
    std::fs::remove_dir(&untouched).unwrap();
    std::fs::rename(held, untouched).unwrap();
    assert_eq!(
        load_native(&root.root, &r.key, false)
            .unwrap()
            .unwrap()
            .saved
            .bars,
        rows
    );
}

#[tokio::test]
async fn daily_covered_krx_window_requires_a_receipt_after_six_am() {
    let root = Root::new();
    let mut r = period_request("J", "D", "2026-11-12");
    r.as_of = "2026-11-12T22:00:00Z".parse().unwrap(); // 07:00 KST
    let early = "2026-11-12T20:38:00Z".parse().unwrap();
    let row = period_row(&r, 100.);
    let source = received_period(row, Some(early));
    let coverage = Coverage {
        from: r.from,
        to: r.to,
        as_of: r.as_of,
        complete: true,
    };
    write_received(&root.root, &r, &source, Some(coverage)).unwrap();
    let mut p = DailyFixture {
        source,
        requests: vec![],
    };
    let old = super::super::read(&root.root, &r, &mut p).await.unwrap();
    assert_eq!(old.provider_calls, 1);
    assert_eq!(old.bars[0].state, PeriodState::Forming);
    assert_eq!(old.bars[0].bar_observed_at, Some(early));
    p.source = received_period(row, Some(r.as_of));
    let fresh = super::super::read(&root.root, &r, &mut p).await.unwrap();
    assert_eq!(fresh.provider_calls, 1);
    assert_eq!(fresh.bars[0].state, PeriodState::Closed);
    assert_eq!(fresh.bars[0].bar_observed_at, Some(r.as_of));
    // The newest verified day is always rechecked once.
    let tail = super::super::read(&root.root, &r, &mut p).await.unwrap();
    assert_eq!(tail.provider_calls, 1);
    let next = Coverage {
        from: r.from,
        to: r.to.succ_opt().unwrap(),
        as_of: r.as_of,
        complete: true,
    };
    write_received(&root.root, &r, &p.source, Some(next)).unwrap();
    let cached = super::super::read(&root.root, &r, &mut p).await.unwrap();
    assert_eq!(cached.provider_calls, 0);
    for (watch, periodic) in [(true, false), (false, true)] {
        let fresh = read_with_intent(&root.root, &r, &mut p, watch, periodic)
            .await
            .unwrap();
        assert_eq!(fresh.provider_calls, 1);
        assert!(fresh.verified && fresh.bars[0].provider_received);
        assert_eq!(fresh.bars[0].state, PeriodState::Closed);
    }
}

#[test]
fn traded_daily_uses_segment_prices_and_clocks_without_writing() {
    let root = Root::new();
    let mut r = period_request("J", "D", "2026-11-12");
    r.key.adjusted = false;
    r.as_of = "2026-11-12T22:00:00Z".parse().unwrap();
    let empty = Candle {
        volume: 0.,
        ..period_row(&r, 107.)
    };
    let latest = Candle {
        ts: empty.ts - 86400,
        ..period_row(&r, 105.)
    };
    let prior = Candle {
        ts: latest.ts - 86400,
        ..period_row(&r, 101.)
    };
    let row_at = r.as_of - chrono::Duration::minutes(1);
    let mut source = received_period(latest, Some(row_at));
    source.bars.extend([(prior.ts, prior), (empty.ts, empty)]);
    source.row_received.insert(prior.ts, row_at);
    source.received_at = Some(r.as_of);
    write_received(&root.root, &r, &source, None).unwrap();
    let native = directory(&root.root, &r.key).unwrap();
    let inventory = || {
        std::fs::read_dir(&native)
            .unwrap()
            .map(|e| {
                let path = e.unwrap().path();
                (
                    path.clone(),
                    (
                        std::fs::read(&path).unwrap(),
                        std::fs::metadata(path).unwrap().modified().unwrap(),
                    ),
                )
            })
            .collect::<BTreeMap<_, _>>()
    };
    let before = inventory();
    let read = |key: &Key, before, limit| {
        super::super::traded_snapshot::read_for_test(
            &root.root,
            serde_json::json!({"key":key,"as_of":r.as_of,"before":before,"limit":limit}),
        )
    };
    let path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    let check = |snapshot: Response| {
        assert_eq!(
            snapshot
                .bars
                .iter()
                .map(|b| (b.candle, b.bar_observed_at))
                .collect::<Vec<_>>(),
            [(prior, Some(row_at)), (latest, Some(row_at))]
        );
        assert_eq!(snapshot.cache_observed_at, Some(r.as_of));
        assert_eq!(snapshot.provider_calls, 0);
    };
    assert!(!path.exists());
    check(read(&r.key, None::<NaiveDate>, 2).unwrap());
    assert!(!path.exists());
    let older = read(&r.key, r.to.pred_opt(), 1).unwrap();
    assert_eq!(older.bars[0].candle, prior);
    let mut adjusted = r.key.clone();
    adjusted.adjusted = true;
    assert!(read(&adjusted, None, 2).unwrap().bars.is_empty());

    let legacy_row = Candle::new(latest.ts, 99., 99., 99., 99., 10.);
    let legacy = serde_json::json!({"key":r.key, "bars":[legacy_row],
        "received_at":{(latest.ts.to_string()):r.as_of - chrono::Duration::hours(3)}});
    let bytes = serde_json::to_vec(&legacy).unwrap();
    std::fs::write(&path, &bytes).unwrap();
    let meta = std::fs::File::open(&path).unwrap();
    let mtime = SystemTime::from(r.as_of - chrono::Duration::hours(2));
    meta.set_modified(mtime).unwrap();
    check(read(&r.key, None, 2).unwrap());
    assert_eq!(std::fs::read(&path).unwrap(), bytes);
    assert_eq!(meta.metadata().unwrap().modified().unwrap(), mtime);
    assert_eq!(inventory(), before);
    assert!(!Path::new(&root.root).join("history-cache/usage-v1").exists());
    std::fs::write(index_at(&native), b"torn").unwrap();
    assert!(read(&r.key, None, 2).is_err());
}

#[test]
fn s1_direct_native_isolated_across_durable_reads_and_shared_budget() {
    let root = Root::new();
    let v1 = request("S1");
    let mut v2 = v1.clone();
    v2.key.timeframe = "60m".into();
    let received = batch(1);
    let bar = *received.bars.values().next().unwrap();
    let old_bar = Candle::new(bar.ts + 3600, 90., 90., 90., 90., 10.);
    let old_first = bar.ts - 86400 * 30;
    let old_mtime = SystemTime::from(v2.as_of + chrono::Duration::days(1));
    let legacy_path = sparse_legacy(&root, &v2.key, 0);
    let legacy_bytes = serde_json::to_vec(&Saved {
        key: v2.key.clone(),
        bars: vec![old_bar],
        first_supplied_ts: Some(old_first),
        pending_before: None,
        covered_from: None,
        krx_finality_version: 0,
        received_at: BTreeMap::new(),
    }).unwrap();
    std::fs::write(&legacy_path, &legacy_bytes).unwrap();
    std::fs::File::open(&legacy_path).unwrap().set_modified(old_mtime).unwrap();

    write_received(&root.root, &v1, &batch(2), None).unwrap();
    let v1_dir = directory(&root.root, &v1.key).unwrap();
    let v1_files = || std::fs::read_dir(&v1_dir).unwrap().map(|entry| {
        let entry = entry.unwrap();
        (entry.file_name(), std::fs::read(entry.path()).unwrap())
    }).collect::<BTreeMap<_, _>>();
    let v1_bytes = v1_files();
    assert!(!base_v2(&root.root).exists());
    assert!(load_v2_report(&root.root, &v2.key, None, None).unwrap().0.is_none());

    write_received_v2(&root.root, &v2, &received, None).unwrap();
    let v2_dir = Path::new(&root.root).join("history-cache/segments-v2").join(v2.key.file_id().unwrap());
    let index = read_index(&v2_dir, &v2.key).unwrap().unwrap();
    assert_eq!(index.latest_ts, Some(bar.ts));
    assert_eq!(index.first_supplied_ts, Some(bar.ts));
    assert_eq!(index.observed_at, received.received_at);
    assert_eq!(std::fs::read(&legacy_path).unwrap(), legacy_bytes);
    assert_eq!(std::fs::metadata(&legacy_path).unwrap().modified().unwrap(), old_mtime);
    assert_eq!(v1_files(), v1_bytes);
    assert!(!directory(&root.root, &v2.key).unwrap().exists());

    STATUS.lock().unwrap().remove(&root.root);
    for (limit, range) in [(None, None), (Some(1), None), (None, Some((v2.from, v2.to)))] {
        let (saved, missing) = load_v2_report(&root.root, &v2.key, limit, range).unwrap();
        assert_eq!(saved.unwrap().bars, vec![bar]);
        assert!(missing.is_empty());
    }
    let outside = v2.from.pred_opt().unwrap();
    assert!(load_v2_report(&root.root, &v2.key, None, Some((outside, outside)))
        .unwrap().0.unwrap().bars.is_empty());
    assert_eq!(load_native(&root.root, &v1.key, false).unwrap().unwrap().saved.bars,
        batch(2).bars.into_values().collect::<Vec<_>>());
    {
        let _store = STORE.lock().unwrap();
        let legacy = load_legacy_locked(&legacy_path, &v2.key).unwrap().unwrap();
        assert_eq!(legacy.bars, vec![old_bar]);
        assert_eq!(legacy.first_supplied_ts, Some(old_first));
    }

    let view = "view:s1:minute";
    attach_view_owner(&root.root, view, 1, std::slice::from_ref(&v1.key)).unwrap();
    set_job_owner(&root.root, "s1-direct", std::slice::from_ref(&v2.key)).unwrap();
    let padding = v2_dir.join("sparse-budget-fixture");
    std::fs::File::create(padding).unwrap().set_len(MAX_DISK_BYTES).unwrap();
    let corrupt_path = index_at(&v2_dir);
    std::fs::write(&corrupt_path, b"{garbage").unwrap();
    assert!(load_v2_report(&root.root, &v2.key, None, None).unwrap().0.is_none());
    let stats = attach_view_owner(&root.root, view, 1, std::slice::from_ref(&v1.key)).unwrap().status;
    assert_eq!(stats.limit_bytes, 4 * 1024 * 1024 * 1024);
    let v1_size = v1_bytes.values().map(|b| b.len() as u64).sum::<u64>();
    assert!(stats.quarantined_bytes > MAX_DISK_BYTES);
    assert_eq!(stats.protected_bytes, v1_size + legacy_bytes.len() as u64 + stats.quarantined_bytes);
    assert_eq!(stats.used_bytes, stats.protected_bytes);
    assert!(stats.protected_overflow && stats.budget_overflow);
    assert!(v1_dir.exists() && v2_dir.exists() && legacy_path.exists());

    set_job_owner(&root.root, "s1-direct", &[]).unwrap();
    let stats = status(&root.root);
    assert!(!stats.protected_overflow && !stats.budget_overflow);
    assert_eq!(stats.quarantined_bytes, 0);
    assert_eq!(stats.protected_bytes, v1_size);
    assert_eq!(stats.used_bytes, v1_size + legacy_bytes.len() as u64);
    assert!(stats.issues.iter().any(|i| i.path == corrupt_path.to_string_lossy()
        && i.kind == "evicted_index"));
    assert!(!v2_dir.exists());
    assert_eq!(std::fs::read(&legacy_path).unwrap(), legacy_bytes);
    assert_eq!(v1_files(), v1_bytes);
    assert_eq!(detach_view_owner(&root.root, view, 1).unwrap().status.protected_bytes, 0);
}

#[test]
fn pin_and_owners_protect_only_the_resolved_source_and_existing_kr_legacy() {
    let root = Root::new();
    let now = Utc::now();
    for (market, axis, symbol, session, adjusted, timeframe, expected) in [
        ("kr", "NX", "005930", "NX", false, "5m", "1m"),
        ("kr", "J", "0001", "J", true, "1m", "1m"),
        ("kr", "J", "0001", "J", true, "5m", "5m"),
        ("us", "SPI", "SPI@SPX", "regular", true, "Y", "M"),
        ("us", "SPI", "SPI@SPX", "regular", true, "15m", "15m"),
        ("us", "NAS", "AAPL", "all", false, "5m", "5m"),
        ("kr", "UN", "005930", "UN", true, "Y", "Y"),
    ] {
        let key = Key { market: market.into(), axis: axis.into(), symbol: symbol.into(),
            session: session.into(), adjusted, timeframe: timeframe.into() };
        let source = Key { timeframe: expected.into(), ..key.clone() };
        let expected_ids = BTreeSet::from([source.file_id().unwrap()]);
        let pin = pin(&root.root, &key).unwrap();
        assert_eq!(protected(&root.root, now), expected_ids, "{key:?}");
        drop(pin);
        let view = attach_view_owner_at(&root.root, "view:s:chart", 1, &[key], now).unwrap();
        assert_eq!(view.protected_ids, expected_ids);
        assert!(detach_view_owner_at(&root.root, "view:s:chart", 1, now).unwrap().detached);
    }
    let kr = Key { market: "kr".into(), axis: "UN".into(), symbol: "005930".into(),
        timeframe: "5m".into(), adjusted: false, session: "UN".into() };
    let source = Key { timeframe: "1m".into(), ..kr.clone() };
    let legacy = sparse_legacy(&root, &kr, 100);
    let native = sparse_legacy(&root, &source, 100);
    let unused = sparse_legacy(&root, &Key { axis: "J".into(), session: "J".into(), ..source }, 100);
    set_job_owner(&root.root, "bot", &[kr]).unwrap();
    let _store = STORE.lock().unwrap();
    let capacity = make_room_at(&root.root, 0, 200, now).unwrap();
    assert_eq!(capacity.protected_bytes, 200);
    assert!(native.exists() && legacy.exists() && !unused.exists());
}

#[test]
fn view_generation_survives_pin_drop_and_rejects_late_operations() {
    let root = Root::new();
    let now = Utc::now();
    let old = request("OLD").key;
    let new = request("NEW").key;
    let owner = "view:session:chart";
    let old_file = sparse_legacy(&root, &old, 100);
    let new_file = sparse_legacy(&root, &new, 100);
    let pin = pin(&root.root, &new).unwrap();
    attach_view_owner_at(&root.root, owner, 1, std::slice::from_ref(&old), now).unwrap();
    attach_view_owner_at(&root.root, owner, 2, std::slice::from_ref(&new), now).unwrap();
    drop(pin);
    let stale = attach_view_owner_at(&root.root, owner, 1, &[old], now).unwrap();
    assert!(!stale.attached && stale.stale);
    assert_eq!(stale.generation, 2);
    assert_eq!(stale.protected_ids, BTreeSet::from([new.file_id().unwrap()]));
    let late = renew_view_owner_at(&root.root, owner, 1, now).unwrap();
    assert!(!late.renewed && !late.expired && late.stale);
    assert!(!detach_view_owner_at(&root.root, owner, 1, now).unwrap().detached);
    {
        let _store = STORE.lock().unwrap();
        assert_eq!(make_room_at(&root.root, 0, 100, now).unwrap().protected_bytes, 100);
    }
    assert!(!old_file.exists() && new_file.exists());
    assert!(detach_view_owner_at(&root.root, owner, 2, now).unwrap().detached);
    let _store = STORE.lock().unwrap();
    assert_eq!(make_room_at(&root.root, 0, 0, now).unwrap().protected_bytes, 0);
    assert!(!new_file.exists());
}

#[test]
fn view_lease_boundary_reclaims_only_the_disconnected_view() {
    let root = Root::new();
    let t: DateTime<Utc> = "2100-01-01T00:00:00Z".parse().unwrap();
    let t179 = t + chrono::TimeDelta::seconds(179);
    let t180 = t + chrono::TimeDelta::seconds(180);
    let expired = request("EXPIRED").key;
    let renewed = request("RENEWED").key;
    let other = request("OTHER").key;
    let job = request("JOB").key;
    let expired_path = sparse_legacy(&root, &expired, 100);
    for key in [&renewed, &other, &job] {
        sparse_legacy(&root, key, 100);
    }
    // An identical owner string is allowed across the two disjoint lifetimes.
    set_job_owner(&root.root, "view:s:tab", std::slice::from_ref(&job)).unwrap();
    attach_view_owner_at(&root.root, "view:s:tab", 1, std::slice::from_ref(&expired), t).unwrap();
    attach_view_owner_at(&root.root, "view:s:keep", 1, std::slice::from_ref(&renewed), t).unwrap();
    attach_view_owner_at(&root.root, "view:s2:tab", 1, std::slice::from_ref(&other), t179).unwrap();
    assert!(protected(&root.root, t179).contains(&expired.file_id().unwrap()));

    // A heartbeat must succeed with no cache directory available to scan.
    let dir = expired_path.parent().unwrap();
    let parked = dir.with_extension("parked");
    std::fs::rename(dir, &parked).unwrap();
    std::fs::write(dir, b"not a directory").unwrap();
    let live = renew_view_owner_at(&root.root, "view:s:keep", 1, t179).unwrap();
    assert!(live.renewed && !live.expired && !live.stale);
    assert_eq!(live.expires_at_ms, Some((t179 + chrono::TimeDelta::seconds(180)).timestamp_millis()));
    std::fs::remove_file(dir).unwrap();
    std::fs::rename(&parked, dir).unwrap();

    {
        let _store = STORE.lock().unwrap();
        assert_eq!(make_room_at(&root.root, 0, 300, t180).unwrap().protected_bytes, 300);
    }
    assert!(!expired_path.exists());
    let late = renew_view_owner_at(&root.root, "view:s:tab", 1, t180).unwrap();
    assert!(!late.renewed && late.expired && !late.stale);
    assert!(attach_view_owner_at(&root.root, "view:s:tab", 2, std::slice::from_ref(&expired), t180)
        .unwrap().attached);
    let ids = |keys: &[&Key]| keys.iter().map(|key| key.file_id().unwrap()).collect::<BTreeSet<_>>();
    assert_eq!(protected(&root.root, t180), ids(&[&expired, &renewed, &other, &job]));
    assert!(detach_view_prefix_at(&root.root, "view:s:", t180).unwrap().detached);
    assert_eq!(protected(&root.root, t180), ids(&[&other, &job]));
    set_job_owner(&root.root, "view:s:tab", &[]).unwrap();
    assert_eq!(protected(&root.root, t180), ids(&[&other]));
}

#[test]
fn legacy_file_count_evicts_unprotected_files_before_active_coordinates() {
    let root = Root::new();
    let key = Key { timeframe: "5m".into(), ..request("LARGE").key };
    let legacy = sparse_legacy(&root, &key, 100);
    std::fs::File::open(&legacy).unwrap().set_modified(SystemTime::UNIX_EPOCH).unwrap();
    let dir = legacy.parent().unwrap();
    for n in 1..MAX_FILES {
        std::fs::write(dir.join(format!("unused-{n}.json")), b"unused").unwrap();
    }
    attach_view_owner(&root.root, "view:s:chart", 1, &[key]).unwrap();
    let saved = Saved { key: request("NEW").key, bars: vec![], pending_before: None,
        covered_from: None, first_supplied_ts: None, krx_finality_version: 0, received_at: BTreeMap::new() };
    save(dir, &dir.join(format!("{}.json", saved.key.file_id().unwrap())), &saved).unwrap();
    assert!(legacy.exists());
    assert_eq!(std::fs::read_dir(dir).unwrap().count(), MAX_FILES);
}

#[tokio::test]
async fn protection_http_retains_overflow_and_validates_view_boundaries() {
    use serde_json::{json, Value};

    let root = Root::new();
    let key = request("LARGE").key;
    let file = sparse_legacy(&root, &key, MAX_DISK_BYTES + 1);
    let app = control::owner_routes::<()>(root.root.clone());
    let socket = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}/api/history-cache", socket.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(socket, app).await.unwrap() });
    let client = reqwest::Client::new();
    let post = |route: &str, body: Value| client.post(format!("{url}/owners/{route}")).json(&body);
    let owner = "view:s:chart";
    for (route, body) in [
        ("attach", json!({"owner":"job:x","generation":1,"keys":[key]})),
        ("attach", json!({"owner":owner,"generation":1,"keys":vec![key.clone(); 9]})),
        ("renew", json!({"owner":"job:x","generation":1})),
        ("detach", json!({"session_prefix":"view:"})),
        ("detach", json!({"owner":owner,"generation":1,"session_prefix":"view:s:"})),
    ] {
        assert_eq!(post(route, body).send().await.unwrap().status(), StatusCode::BAD_REQUEST);
    }
    let attached: Value = post("attach", json!({"owner":owner,"generation":1,"keys":[key]}))
        .send().await.unwrap().error_for_status().unwrap().json().await.unwrap();
    assert_eq!(attached["attached"], true);
    assert_eq!(attached["stale"], false);
    assert_eq!(attached["generation"], 1);
    assert_eq!(attached["protected_ids"], json!([key.file_id().unwrap()]));
    assert_eq!(attached["status"]["protected_overflow"], true);
    assert_eq!(attached["status"]["protected_bytes"], MAX_DISK_BYTES + 1);
    assert_eq!(std::fs::metadata(&file).unwrap().len(), MAX_DISK_BYTES + 1);
    let renewed: Value = post("renew", json!({"owner":owner,"generation":1}))
        .send().await.unwrap().error_for_status().unwrap().json().await.unwrap();
    assert_eq!(renewed["renewed"], true);
    assert_eq!(renewed["expired"], false);
    assert_eq!(renewed["stale"], false);
    assert!(renewed["expires_at_ms"].as_i64().unwrap() >= attached["expires_at_ms"].as_i64().unwrap());
    let status: Value = client.get(format!("{url}/status")).send().await.unwrap()
        .error_for_status().unwrap().json().await.unwrap();
    assert_eq!(status, attached["status"]);
    let stale: Value = post("detach", json!({"owner":owner,"generation":0}))
        .send().await.unwrap().error_for_status().unwrap().json().await.unwrap();
    assert_eq!(stale["detached"], false);
    assert!(file.exists());
    let detached: Value = post("detach", json!({"session_prefix":"view:s:"}))
        .send().await.unwrap().error_for_status().unwrap().json().await.unwrap();
    assert_eq!(detached["detached"], true);
    assert_eq!(detached["status"]["protected_overflow"], false);
    assert!(!file.exists());
    post("attach", json!({"owner":owner,"generation":2,"keys":[key]}))
        .send().await.unwrap().error_for_status().unwrap();
    let empty: Value = post("attach", json!({"owner":owner,"generation":3,"keys":[]}))
        .send().await.unwrap().error_for_status().unwrap().json().await.unwrap();
    assert_eq!(empty["attached"], false);
    assert_eq!(empty["protected_ids"], json!([]));
    let late: Value = post("renew", json!({"owner":owner,"generation":2}))
        .send().await.unwrap().error_for_status().unwrap().json().await.unwrap();
    assert_eq!(late["expired"], true);
    server.abort();
    assert!(server.await.unwrap_err().is_cancelled());
}

#[test]
fn segment_store_keeps_received_5000_and_legacy_bytes_unchanged() {
    let root = Root::new();
    let r = request("KEEP");
    let source = batch(5000);
    let dir = Path::new(&root.root).join("history-cache");
    std::fs::create_dir_all(&dir).unwrap();
    let old_path = dir.join(format!("{}.json", r.key.file_id().unwrap()));
    let old = Saved {
        key: r.key.clone(),
        bars: vec![Candle::new(
            source.bars.first_key_value().unwrap().0 - 60,
            90.,
            90.,
            90.,
            90.,
            1.,
        )],
        pending_before: None,
        covered_from: None,
        first_supplied_ts: None,
        krx_finality_version: 0,
        received_at: BTreeMap::new(),
    };
    let old_bytes = serde_json::to_vec(&old).unwrap();
    std::fs::write(&old_path, &old_bytes).unwrap();
    write_received(
        &root.root,
        &r,
        &source,
        Some(Coverage {
            from: r.from,
            to: r.to,
            as_of: r.as_of,
            complete: true,
        }),
    )
    .unwrap();
    let snapshot = load_native(&root.root, &r.key, false).unwrap().unwrap();
    assert_eq!(snapshot.saved.bars.len(), 5000);
    let index = read_index(&directory(&root.root, &r.key).unwrap(), &r.key)
        .unwrap()
        .unwrap();
    assert_eq!(
        index
            .parts
            .values()
            .map(
                |info| read_part(&directory(&root.root, &r.key).unwrap(), &r.key, info)
                    .unwrap()
                    .observation
                    .unwrap()
                    .candles
                    .len()
            )
            .sum::<usize>(),
        5000,
        "native observations are stored once, not duplicated into every date"
    );
    assert_eq!(
        load_recent(&root.root, &r.key, MAX_BARS)
            .unwrap()
            .unwrap()
            .saved
            .bars
            .len(),
        MAX_BARS,
        "trading reads only its bounded tail, not the full display window"
    );
    assert_eq!(
        snapshot.saved.bars,
        source.bars.values().copied().collect::<Vec<_>>()
    );
    assert_eq!(
        serde_json::to_value(snapshot.observation.unwrap()).unwrap(),
        serde_json::to_value(source.observation.clone().unwrap()).unwrap()
    );
    assert_eq!(
        std::fs::read(&old_path).unwrap(),
        old_bytes,
        "legacy rows must not be migrated or rewritten"
    );
    assert!(snapshot.coverage[0].complete);
    assert_eq!(snapshot.observed_at, source.received_at);
    let joined = super::super::load(&old_path, &r.key).unwrap().unwrap();
    assert_eq!(
        joined.bars.len(),
        5001,
        "legacy and new rows both remain readable"
    );
    let read = index_at(&directory(&root.root, &r.key).unwrap());
    let before = std::fs::read(&read).unwrap();
    let stamp = std::fs::metadata(&read).unwrap().modified().unwrap();
    let _ = load_native(&root.root, &r.key, false).unwrap();
    assert_eq!(std::fs::read(&read).unwrap(), before);
    assert_eq!(
        std::fs::metadata(&read).unwrap().modified().unwrap(),
        stamp,
        "readonly observations never write LRU metadata"
    );
    let _ = load_native(&root.root, &r.key, true).unwrap();
    assert_eq!(
        load_native(&root.root, &r.key, false)
            .unwrap()
            .unwrap()
            .observed_at,
        source.received_at,
        "LRU reads never renew the observation clock"
    );
}
#[test]
fn segment_store_lru_excludes_live_view_and_job_pins_and_reports_overflow() {
    let root = Root::new();
    let a = request("AAA");
    let b = request("BBB");
    let c = request("CCC");
    let received = batch(20);
    write_with_limit(&root.root, &a, &received, None, u64::MAX).unwrap();
    write_with_limit(&root.root, &b, &received, None, u64::MAX).unwrap();
    let limit = scan(&root.root).unwrap().iter().map(|c| c.bytes).sum::<u64>() + 1024;
    let mut index = read_index(&directory(&root.root, &b.key).unwrap(), &b.key)
        .unwrap()
        .unwrap();
    index.last_used_at = "2020-01-01T00:00:00Z".parse().unwrap();
    atomic(
        &index_at(&directory(&root.root, &b.key).unwrap()),
        &serde_json::to_vec(&index).unwrap(),
    )
    .unwrap();
    load_native(&root.root, &a.key, true).unwrap();
    write_with_limit(&root.root, &c, &received, None, limit).unwrap();
    assert!(load_native(&root.root, &a.key, false).unwrap().is_some());
    assert!(
        load_native(&root.root, &b.key, false).unwrap().is_none(),
        "least recently used unpinned coordinate must go first"
    );
    assert!(load_native(&root.root, &c.key, false).unwrap().is_some());
    STATUS.lock().unwrap().remove(&root.root); // A new process has no usage samples yet.
    attach_view_owner(&root.root, "view:session:first", 1, std::slice::from_ref(&a.key)).unwrap();
    assert!(
        status(&root.root).used_bytes > 0,
        "pin registration must account for existing disk data without a new provider write"
    );
    set_history_owner(&root.root, "job", std::slice::from_ref(&c.key)).unwrap();
    attach_view_owner(&root.root, "view:session:second", 1, std::slice::from_ref(&b.key)).unwrap();
    write_with_limit(&root.root, &b, &received, None, limit).unwrap();
    assert!(status(&root.root).protected_overflow);
    for r in [&a, &b, &c] {
        assert!(
            load_native(&root.root, &r.key, false).unwrap().is_some(),
            "active coordinate evicted"
        );
    }
    let mut n = c.key.clone();
    n.timeframe = "3m".into();
    set_job_owner(&root.root, "job", std::slice::from_ref(&n)).unwrap();
    let ids = protected(&root.root, Utc::now());
    assert!(ids.contains(&n.file_id().unwrap()));
    assert!(!ids.contains(&c.key.file_id().unwrap()), "US stock uses the requested minute source");
    assert!(
        write_received(&root.root, &Request { key: n, ..c }, &received, None).is_err(),
        "new storage must reject derived N-minute rows as native input"
    );
}
#[test]
fn segment_store_size_and_first_source_clock_are_explicit() {
    let row = Candle::new(1794441000, 187.24, 188.03, 186.77, 187.98, 18324567.0);
    assert_eq!(serde_json::to_vec(&row).unwrap().len() + 1, 94);
    let root = Root::new();
    let r = request("CLOCK");
    let source = batch(20);
    write_received(&root.root, &r, &source, None).unwrap();
    let mut older = source.clone();
    older
        .bars
        .retain(|ts, _| *ts < *source.bars.last_key_value().unwrap().0);
    older.received_at = Some(r.as_of + chrono::Duration::hours(1));
    write_received(&root.root, &r, &older, None).unwrap();
    assert_eq!(
        load_native(&root.root, &r.key, false)
            .unwrap()
            .unwrap()
            .observed_at,
        source.received_at,
        "older-only backfill must not confirm the latest observation"
    );
}

#[test]
fn segment_store_failed_index_commit_keeps_old_rows_and_clock() {
    let root = Root::new();
    let r = request("ATOMIC");
    let source = batch(20);
    write_received(&root.root, &r, &source, None).unwrap();
    let mut changed = source.clone();
    changed.received_at = Some(r.as_of + chrono::Duration::minutes(1));
    for row in changed.bars.values_mut() {
        row.close = 101.5;
    }
    for row in &mut changed.observation.as_mut().unwrap().candles {
        row.close = 101.5;
    }
    let dir = directory(&root.root, &r.key).unwrap();
    let blocked = index_at(&dir);
    FAIL_WRITE.lock().unwrap().push(blocked.clone());
    assert!(write_received(&root.root, &r, &changed, None).is_err());
    let old = load_native(&root.root, &r.key, false).unwrap().unwrap();
    assert_eq!(
        old.saved.bars,
        source.bars.values().copied().collect::<Vec<_>>()
    );
    assert_eq!(old.observed_at, source.received_at);
    FAIL_WRITE.lock().unwrap().retain(|p| p != &blocked);
    write_received(&root.root, &r, &changed, None).unwrap();
    let new = load_native(&root.root, &r.key, false).unwrap().unwrap();
    assert_eq!(
        new.saved.bars,
        changed.bars.values().copied().collect::<Vec<_>>()
    );
    assert_eq!(new.observed_at, changed.received_at);
    let index = read_index(&dir, &r.key).unwrap().unwrap();
    assert_eq!(
        std::fs::read_dir(&dir).unwrap().count(),
        index.parts.len() + 1,
        "superseded immutable chunks are reclaimed only after index commit"
    );
}

#[test]
fn segment_store_quarantined_duplicate_cannot_replace_official_row() {
    let root = Root::new();
    let r = request("DUP");
    let mut source = batch(1);
    let mut rejected = source.observation.as_ref().unwrap().candles[0].clone();
    rejected.close = 101.5;
    source.observation.as_mut().unwrap().candles.push(rejected);
    write_received(&root.root, &r, &source, None).unwrap();
    let cached = load_native(&root.root, &r.key, false).unwrap().unwrap();
    assert_eq!(cached.saved.bars[0].close, 101.0);
    assert_eq!(cached.observation.unwrap().candles[0].close, 101.0);
}

// Formal review rv_p1: one malformed index must not stop unrelated stores or pins.
#[test]
fn rv_p1_corrupt_index_isolated_from_other_writes_and_owner() {
    let root = Root::new();
    let a = request("BROKEN");
    let b = request("HEALTHY");
    let source = batch(20);
    write_received(&root.root, &a, &source, None).unwrap();
    let broken = index_at(&directory(&root.root, &a.key).unwrap());
    std::fs::write(&broken, b"{garbage").unwrap();
    write_received(&root.root, &b, &source, None).unwrap();
    set_history_owner(&root.root, "watch-job", std::slice::from_ref(&b.key)).unwrap();
    assert_eq!(
        load_native(&root.root, &b.key, false)
            .unwrap()
            .unwrap()
            .saved
            .bars,
        source.bars.values().copied().collect::<Vec<_>>()
    );
    assert!(status(&root.root)
        .issues
        .iter()
        .any(|i| i.kind == "corrupt_index"));
    assert_eq!(std::fs::read(broken).unwrap(), b"{garbage");
}
// Formal review rv_p2: the same blocked index.tmp cannot invalidate read prices.
#[test]
fn rv_p2_touch_failure_returns_rows_and_reports_io_without_deletion() {
    let root = Root::new();
    let r = request("TOUCH");
    let source = batch(20);
    write_received(&root.root, &r, &source, None).unwrap();
    let dir = directory(&root.root, &r.key).unwrap();
    let before = std::fs::read(index_at(&dir)).unwrap();
    FAIL_WRITE.lock().unwrap().push(index_at(&dir));
    let value = load_native(&root.root, &r.key, true).unwrap().unwrap();
    assert_eq!(
        value.saved.bars,
        source.bars.values().copied().collect::<Vec<_>>()
    );
    let legacy = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    assert_eq!(
        super::super::load(&legacy, &r.key).unwrap().unwrap().bars,
        value.saved.bars
    );
    assert_eq!(std::fs::read(index_at(&dir)).unwrap(), before);
    assert!(status(&root.root).issues.iter().any(|i| i.kind == "usage_io"));
    assert!(read_index(&dir, &r.key)
        .unwrap()
        .unwrap()
        .parts
        .values()
        .all(|p| dir.join(&p.file).is_file()));
}
// Formal review rv_p3: 10,802 shifting overlapping windows exceeded 1MiB.
#[test]
fn rv_p3_coverage_unions_and_symmetric_index_limit() {
    let root = Root::new();
    let r = request("EVIDENCE");
    let source = batch(20);
    write_received(&root.root, &r, &source, None).unwrap();
    let dir = directory(&root.root, &r.key).unwrap();
    let mut index = read_index(&dir, &r.key).unwrap().unwrap();
    for n in 0..10802 {
        index.coverage.push(Coverage {
            from: r.from + chrono::Duration::days(n),
            to: r.to + chrono::Duration::days(n),
            as_of: r.as_of + chrono::Duration::nanoseconds(123456789),
            complete: true,
        });
    }
    assert!(serde_json::to_vec(&index).unwrap().len() > INDEX_BYTES);
    // Seed the largest same-count pre-limit index, then exercise compaction
    // through write_received itself, so unplugging its call cannot pass.
    let mut previous = index.clone();
    for c in &mut previous.coverage {
        c.as_of = r.as_of;
    }
    let previous_raw = serde_json::to_vec(&previous).unwrap();
    assert!(previous_raw.len() <= INDEX_BYTES);
    atomic(&index_at(&dir), &previous_raw).unwrap();
    compact_coverage(&mut index.coverage);
    assert_eq!(index.coverage.len(), 1);
    assert_eq!(index.coverage[0].from, r.from);
    assert_eq!(index.coverage[0].to, r.to + chrono::Duration::days(10801));
    write_received(
        &root.root,
        &r,
        &source,
        Some(Coverage {
            from: r.from,
            to: r.to,
            as_of: r.as_of,
            complete: true,
        }),
    )
    .unwrap();
    assert!(std::fs::metadata(index_at(&dir)).unwrap().len() <= INDEX_BYTES as u64);
    assert_eq!(
        read_index(&dir, &r.key).unwrap().unwrap().coverage.len(),
        1,
        "the production writer must compact evidence too"
    );
    assert_eq!(
        load_native(&root.root, &r.key, false)
            .unwrap()
            .unwrap()
            .saved
            .bars
            .len(),
        20
    );
}
#[test]
fn damaged_or_missing_segment_only_excludes_its_range() {
    for missing in [false, true] {
        let root = Root::new();
        let r = request("POWERLOSS");
        let source = batch(5000);
        write_received(
            &root.root,
            &r,
            &source,
            Some(Coverage {
                from: r.from,
                to: r.to,
                as_of: r.as_of,
                complete: true,
            }),
        )
        .unwrap();
        let dir = directory(&root.root, &r.key).unwrap();
        let index = read_index(&dir, &r.key).unwrap().unwrap();
        let bad = index.parts.values().nth(1).unwrap();
        let healthy = index
            .parts
            .values()
            .filter(|p| p.file != bad.file)
            .map(|p| (p.file.clone(), std::fs::read(dir.join(&p.file)).unwrap()))
            .collect::<Vec<_>>();
        if missing {
            std::fs::remove_file(dir.join(&bad.file)).unwrap()
        } else {
            std::fs::write(dir.join(&bad.file), b"torn").unwrap()
        }
        let read = load_native(&root.root, &r.key, true).unwrap().unwrap();
        assert_eq!(read.saved.bars.len(), 5000 - bad.rows);
        assert_eq!(
            read.missing,
            vec![(
                provider::bar_date(&r.key, bad.first).unwrap(),
                provider::bar_date(&r.key, bad.last).unwrap()
            )]
        );
        let (from, to) = read.missing[0];
        assert_eq!(
            read.coverage
                .iter()
                .map(|c| (c.from, c.to))
                .collect::<Vec<_>>(),
            vec![
                (r.from, from.pred_opt().unwrap()),
                (to.succ_opt().unwrap(), r.to)
            ],
            "only the damaged span loses proof; healthy ranges retain it"
        );
        for (file, bytes) in &healthy {
            assert_eq!(std::fs::read(dir.join(file)).unwrap(), *bytes)
        }
        let mut repair = source.clone();
        repair
            .bars
            .retain(|ts, _| *ts >= bad.first && *ts <= bad.last);
        repair
            .observation
            .as_mut()
            .unwrap()
            .candles
            .retain(|c| repair.bars.contains_key(&c.ts));
        write_received(&root.root, &r, &repair, None).unwrap();
        let read = load_native(&root.root, &r.key, false).unwrap().unwrap();
        assert!(read.missing.is_empty());
        assert_eq!(
            read.saved.bars,
            source.bars.values().copied().collect::<Vec<_>>()
        );
        for (file, bytes) in healthy {
            assert_eq!(std::fs::read(dir.join(file)).unwrap(), bytes)
        }
    }
}
#[test]
fn legacy_merge_prefers_new_values_and_lru_reads_preserve_price_bytes() {
    let root = Root::new();
    let r = request("LEGACY");
    let source = batch(2);
    let mut old = source.bars.values().copied().collect::<Vec<_>>();
    old.truncate(1);
    old[0].close = 1.;
    old[0].open = 1.;
    old[0].high = 1.;
    old[0].low = 1.;
    let mut prefix = old[0];
    prefix.ts -= 60;
    prefix.close = 7.;
    prefix.open = 7.;
    prefix.high = 7.;
    prefix.low = 7.;
    old.insert(0, prefix);
    let path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    std::fs::create_dir_all(path.parent().unwrap()).unwrap();
    let bytes = serde_json::to_vec(&Saved {
        key: r.key.clone(),
        bars: old,
        pending_before: None,
        covered_from: None,
        first_supplied_ts: None,
        krx_finality_version: 0,
        received_at: BTreeMap::new(),
    })
    .unwrap();
    std::fs::write(&path, &bytes).unwrap();
    let stamp = std::fs::metadata(&path).unwrap().modified().unwrap();
    write_received(&root.root, &r, &source, None).unwrap();
    let joined = super::super::load(&path, &r.key).unwrap().unwrap();
    assert_eq!(
        joined
            .bars
            .iter()
            .map(|c| (c.ts - prefix.ts, c.close))
            .collect::<Vec<_>>(),
        vec![(0, 7.), (60, 101.), (120, 101.)]
    );
    assert_eq!(std::fs::read(&path).unwrap(), bytes);
    assert_eq!(std::fs::metadata(&path).unwrap().modified().unwrap(), stamp);
    let usage = usage_path(&root.root, &r.key.file_id().unwrap());
    assert!(usage.exists());
    assert!(
        scan(&root.root)
            .unwrap()
            .iter()
            .find(|c| c.id == r.key.file_id().unwrap())
            .unwrap()
            .used
            >= std::fs::metadata(usage).unwrap().modified().unwrap()
    );
}

#[cfg(not(debug_assertions))]
#[test]
fn release_storage_240k_timing() {
    let root = Root::new();
    let r = request("BENCH");
    let mut source = provider::Batch::default();
    let start = *batch(1).bars.first_key_value().unwrap().0;
    for day in 0..250 {
        for minute in 0..960 {
            let ts = start + day * 86400 + minute * 60;
            source
                .bars
                .insert(ts, Candle::new(ts, 100., 102., 99., 101., 10.));
        }
    }
    write_received(&root.root, &r, &source, None).unwrap();
    let day = provider::bar_date(&r.key, *source.bars.last_key_value().unwrap().0).unwrap();
    let expected = source
        .bars
        .values()
        .filter(|c| provider::bar_date(&r.key, c.ts).unwrap() == day)
        .copied()
        .collect::<Vec<_>>();
    let (all, full) = {
        let _store = STORE.lock().unwrap();
        let at = std::time::Instant::now();
        let value = load_locked(&root.root, &r.key, false).unwrap().unwrap();
        (value, at.elapsed())
    };
    let (selected, range) = {
        let _store = STORE.lock().unwrap();
        let at = std::time::Instant::now();
        let value = load_window_locked(&root.root, &r.key, day, day, false)
            .unwrap()
            .unwrap();
        (value, at.elapsed())
    };
    let (recent, tail) = {
        let _store = STORE.lock().unwrap();
        let at = std::time::Instant::now();
        let value = load_locked_limit(&root.root, &r.key, false, Some(2048))
            .unwrap()
            .unwrap();
        (value, at.elapsed())
    };
    assert_eq!(all.saved.bars.len(), 240000);
    assert_eq!(recent.saved.bars.len(), 2048);
    assert_eq!(selected.saved.bars, expected);
    println!("RELEASE_STORAGE rows=240000 full_locked_us={} selected_locked_us={} selected_rows={} recent_locked_us={} debug_assertions={}",full.as_micros(),range.as_micros(),selected.saved.bars.len(),tail.as_micros(),cfg!(debug_assertions));
}

#[test]
fn disjoint_evidence_is_bounded_without_dropping_prices() {
    let r = request("RANGES");
    let mut coverage = (0..10802)
        .map(|n| Coverage {
            from: r.from + chrono::Duration::days(n * 2),
            to: r.from + chrono::Duration::days(n * 2),
            as_of: r.as_of + chrono::Duration::seconds(n),
            complete: true,
        })
        .collect::<Vec<_>>();
    compact_coverage(&mut coverage);
    assert_eq!(coverage.len(), COVERAGE_RANGES);
    assert_eq!(
        coverage.last().unwrap().to,
        r.from + chrono::Duration::days(10801 * 2)
    );
    assert!(serde_json::to_vec(&coverage).unwrap().len() < INDEX_BYTES / 2);
}
#[test]
fn legacy_read_is_newer_for_eviction_without_rewriting_observation() {
    let root = Root::new();
    let mut legacy = request("OLD_ACTIVE");
    legacy.key.timeframe = "D".into();
    let native = request("OLD_UNUSED");
    let source = batch(20);
    write_received(&root.root, &native, &source, None).unwrap();
    let native_dir = directory(&root.root, &native.key).unwrap();
    let mut index = read_index(&native_dir, &native.key).unwrap().unwrap();
    index.last_used_at = "2020-01-01T00:00:00Z".parse().unwrap();
    atomic(&index_at(&native_dir), &serde_json::to_vec(&index).unwrap()).unwrap();
    let path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", legacy.key.file_id().unwrap()));
    let bytes = serde_json::to_vec(&Saved {
        key: legacy.key.clone(),
        bars: source.bars.values().copied().collect(),
        pending_before: None,
        covered_from: None,
        first_supplied_ts: None,
        krx_finality_version: 0,
        received_at: BTreeMap::new(),
    })
    .unwrap();
    std::fs::write(&path, &bytes).unwrap();
    let old_stamp = SystemTime::from("2019-01-01T00:00:00Z".parse::<DateTime<Utc>>().unwrap());
    std::fs::File::options()
        .write(true)
        .open(&path)
        .unwrap()
        .set_times(std::fs::FileTimes::new().set_modified(old_stamp))
        .unwrap();
    super::super::load(&path, &legacy.key).unwrap();
    let candidates = scan(&root.root).unwrap();
    let active = candidates
        .iter()
        .find(|c| c.id == legacy.key.file_id().unwrap())
        .unwrap();
    let unused = candidates
        .iter()
        .find(|c| c.id == native.key.file_id().unwrap())
        .unwrap();
    assert!(active.used > unused.used);
    make_room(&root.root, 0, active.bytes + 1).unwrap();
    assert!(!native_dir.exists());
    assert_eq!(std::fs::read(&path).unwrap(), bytes);
    assert_eq!(
        std::fs::metadata(&path).unwrap().modified().unwrap(),
        old_stamp
    );
}
#[test]
fn temporary_part_read_io_propagates_without_deleting_any_range() {
    let root = Root::new();
    let r = request("READ_IO");
    let source = batch(5000);
    write_received(&root.root, &r, &source, None).unwrap();
    let dir = directory(&root.root, &r.key).unwrap();
    let index = read_index(&dir, &r.key).unwrap().unwrap();
    let part = index.parts.values().next().unwrap();
    let path = dir.join(&part.file);
    let bytes = std::fs::read(&path).unwrap();
    std::fs::rename(&path, path.with_extension("held")).unwrap();
    std::fs::create_dir(&path).unwrap();
    let error = match load_native(&root.root, &r.key, true) {
        Err(e) => e,
        Ok(_) => panic!("I/O must remain visible"),
    };
    assert!(!error.is::<Corrupt>());
    assert!(error.downcast_ref::<std::io::Error>().is_some());
    assert_eq!(std::fs::read(path.with_extension("held")).unwrap(), bytes);
    assert_eq!(
        read_index(&dir, &r.key).unwrap().unwrap().parts.len(),
        index.parts.len()
    );
    std::fs::remove_dir(&path).unwrap();
    std::fs::rename(path.with_extension("held"), path).unwrap();
}

#[tokio::test]
async fn damaged_oldest_segment_fetches_only_tail_and_that_date() {
    struct Received {
        source: provider::Batch,
        requests: Vec<(NaiveDate, NaiveDate)>,
    }
    impl provider::Provider for Received {
        async fn fetch(
            &mut self,
            r: &Request,
            calls: &mut usize,
        ) -> std::result::Result<provider::Batch, provider::Failure> {
            *calls += 1;
            self.requests.push((r.from, r.to));
            let mut batch = self.source.clone();
            batch.bars.retain(|ts, _| {
                provider::bar_date(&r.key, *ts).is_ok_and(|d| (r.from..=r.to).contains(&d))
            });
            Ok(batch)
        }
    }
    let root = Root::new();
    let mut r = request("OLDEST_REPAIR");
    r.key.session = "regular".into();
    r.to = "2026-11-09".parse().unwrap();
    let mut source = provider::Batch::default();
    source.received_at = Some(r.as_of);
    for day in [0, 1, 4] {
        for c in batch(20).bars.values() {
            let mut c = *c;
            c.ts += day * 86400;
            source.bars.insert(c.ts, c);
        }
    }
    write_received(&root.root, &r, &source, None).unwrap();
    let dir = directory(&root.root, &r.key).unwrap();
    let index = read_index(&dir, &r.key).unwrap().unwrap();
    let oldest = index.parts.values().next().unwrap();
    std::fs::write(dir.join(&oldest.file), b"torn").unwrap();
    let middle = index.parts.values().nth(1).unwrap();
    let healthy = std::fs::read(dir.join(&middle.file)).unwrap();
    let mut p = Received {
        source: source.clone(),
        requests: vec![],
    };
    let response = super::super::read_owned(&root.root, &r, &mut p, false, false)
        .await
        .unwrap();
    assert_eq!(p.requests, vec![(r.to, r.to), (r.from, r.from)]);
    assert!(response.verified, "{:?}", response.reason);
    assert_eq!(
        response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
        source.bars.values().copied().collect::<Vec<_>>()
    );
    assert_eq!(std::fs::read(dir.join(&middle.file)).unwrap(), healthy);
    assert!(load_native(&root.root, &r.key, false)
        .unwrap()
        .unwrap()
        .missing
        .is_empty());
}

#[test]
fn r3_rv2_a_damaged_index_is_cold_then_refetch_replaces_only_its_directory() {
    for damage in ["parse", "empty", "oversize", "format"] {
        let root = Root::new();
        let r = request("RECOVER");
        let neighbor = request("NEIGHBOR");
        write_received(&root.root, &r, &batch(5000), None).unwrap();
        write_received(&root.root, &neighbor, &batch(20), None).unwrap();
        let dir = directory(&root.root, &r.key).unwrap();
        let other = directory(&root.root, &neighbor.key).unwrap();
        let neighbor_bytes = std::fs::read_dir(&other)
            .unwrap()
            .map(|e| {
                let p = e.unwrap().path();
                let bytes = std::fs::read(&p).unwrap();
                (p, bytes)
            })
            .collect::<BTreeMap<_, _>>();
        let raw = match damage {
            "parse" => b"{garbage".to_vec(),
            "empty" => vec![],
            "oversize" => vec![b'x'; INDEX_BYTES + 1],
            _ => {
                let mut index = read_index(&dir, &r.key).unwrap().unwrap();
                index.format = FORMAT + 1;
                serde_json::to_vec(&index).unwrap()
            }
        };
        std::fs::write(index_at(&dir), &raw).unwrap();
        assert!(
            load_native(&root.root, &r.key, true).unwrap().is_none(),
            "{damage}: damaged index is a refetch target"
        );
        assert!(status(&root.root)
            .issues
            .iter()
            .any(|i| i.kind == "corrupt_index"));
        let mut received = batch(20);
        for c in received.bars.values_mut() {
            c.close = 101.5;
        }
        received.observation = None;
        write_received(&root.root, &r, &received, None).unwrap();
        let recovered = load_native(&root.root, &r.key, false).unwrap().unwrap();
        assert_eq!(
            recovered.saved.bars,
            received.bars.values().copied().collect::<Vec<_>>(),
            "{damage}"
        );
        let index = read_index(&dir, &r.key).unwrap().unwrap();
        assert_eq!(
            std::fs::read_dir(&dir).unwrap().count(),
            index.parts.len() + 1,
            "orphan generations only in this coordinate are reclaimed"
        );
        assert!(
            status(&root.root)
                .issues
                .iter()
                .any(|i| i.kind == "recovered_index"),
            "damage remains visible after recovery"
        );
        for (p, bytes) in neighbor_bytes {
            assert_eq!(
                std::fs::read(p).unwrap(),
                bytes,
                "neighbor changed for {damage}"
            )
        }
    }
}
#[test]
fn r3_oversize_segment_is_missing_then_received_date_recovers() {
    let root = Root::new();
    let r = request("BIG_PART");
    let source = batch(5000);
    write_received(&root.root, &r, &source, None).unwrap();
    let dir = directory(&root.root, &r.key).unwrap();
    let index = read_index(&dir, &r.key).unwrap().unwrap();
    let bad = index.parts.values().nth(1).unwrap();
    let good = index
        .parts
        .values()
        .filter(|p| p.file != bad.file)
        .map(|p| (p.file.clone(), std::fs::read(dir.join(&p.file)).unwrap()))
        .collect::<BTreeMap<_, _>>();
    std::fs::write(dir.join(&bad.file), vec![b'x'; SEGMENT_BYTES + 1]).unwrap();
    let partial = load_native(&root.root, &r.key, false).unwrap().unwrap();
    assert_eq!(partial.saved.bars.len(), 5000 - bad.rows);
    assert_eq!(
        partial.missing,
        vec![(
            provider::bar_date(&r.key, bad.first).unwrap(),
            provider::bar_date(&r.key, bad.last).unwrap()
        )]
    );
    assert!(status(&root.root)
        .issues
        .iter()
        .any(|i| i.kind == "corrupt_segment"));
    let mut repair = source.clone();
    repair
        .bars
        .retain(|ts, _| *ts >= bad.first && *ts <= bad.last);
    repair
        .observation
        .as_mut()
        .unwrap()
        .candles
        .retain(|c| repair.bars.contains_key(&c.ts));
    write_received(&root.root, &r, &repair, None).unwrap();
    let recovered = load_native(&root.root, &r.key, false).unwrap().unwrap();
    assert!(recovered.missing.is_empty());
    assert_eq!(
        recovered.saved.bars,
        source.bars.values().copied().collect::<Vec<_>>()
    );
    for (p, bytes) in good {
        assert_eq!(std::fs::read(dir.join(p)).unwrap(), bytes)
    }
}
#[test]
fn r3_rv2_c_quarantine_does_not_evict_all_healthy_coordinates() {
    for pinned in [false, true] {
        let root = Root::new();
        let broken = request("QUARANTINE");
        let h1 = request("HEALTHY1");
        let h2 = request("HEALTHY2");
        let source = batch(20);
        write_received(&root.root, &broken, &source, None).unwrap();
        let broken_dir = directory(&root.root, &broken.key).unwrap();
        std::fs::write(index_at(&broken_dir), vec![b'x'; 830408]).unwrap();
        write_received(&root.root, &h1, &source, None).unwrap();
        if pinned {
            attach_view_owner(&root.root, "view:session:broken", 1, std::slice::from_ref(&broken.key)).unwrap();
        }
        write_with_limit(&root.root, &h2, &source, None, 1000).unwrap();
        let healthy = load_native(&root.root, &h1.key, false).unwrap();
        assert!(
            healthy.is_some(),
            "normal cache must not chase an impossible protected budget"
        );
        assert_eq!(
            healthy.unwrap().saved.bars,
            source.bars.values().copied().collect::<Vec<_>>()
        );
        let state = status(&root.root);
        assert!(state.budget_overflow && state.protected_overflow);
        if pinned {
            assert!(broken_dir.exists());
            assert!(state.quarantined_bytes >= 830408)
        } else {
            assert!(
                !broken_dir.exists(),
                "unprotected quarantine is reclaimable before healthy data"
            );
            assert_eq!(state.quarantined_bytes, 0);
        }
    }
}
#[test]
fn r3_coverage_union_keeps_oldest_observation_time() {
    let r = request("COVERAGE_TIME");
    let early = r.as_of - chrono::Duration::hours(2);
    let later = r.as_of;
    let mut coverage = vec![
        Coverage {
            from: r.from,
            to: r.to,
            as_of: later,
            complete: true,
        },
        Coverage {
            from: r.from.pred_opt().unwrap(),
            to: r.from,
            as_of: early,
            complete: true,
        },
    ];
    compact_coverage(&mut coverage);
    assert_eq!(coverage.len(), 1);
    assert_eq!(coverage[0].from, r.from.pred_opt().unwrap());
    assert_eq!(coverage[0].to, r.to);
    assert_eq!(
        coverage[0].as_of, early,
        "a newer overlapping query cannot confirm the older span at the newer time"
    );
}

#[test]
fn r3_index_io_is_not_content_damage_or_an_eviction_target() {
    let root = Root::new();
    let io = request("INDEX_IO");
    let h1 = request("IO_NEIGHBOR");
    let h2 = request("IO_INCOMING");
    let source = batch(20);
    write_received(&root.root, &io, &source, None).unwrap();
    let dir = directory(&root.root, &io.key).unwrap();
    std::fs::remove_file(index_at(&dir)).unwrap();
    std::fs::create_dir(index_at(&dir)).unwrap();
    let error = match load_native(&root.root, &io.key, false) {
        Err(e) => e,
        Ok(_) => panic!("real I/O must remain an error"),
    };
    assert!(!error.is::<Corrupt>());
    assert!(error.downcast_ref::<std::io::Error>().is_some());
    write_received(&root.root, &h1, &source, None).unwrap();
    write_with_limit(&root.root, &h2, &source, None, 1000).unwrap();
    assert_eq!(
        load_native(&root.root, &h1.key, false)
            .unwrap()
            .unwrap()
            .saved
            .bars,
        source.bars.values().copied().collect::<Vec<_>>()
    );
    assert!(dir.exists());
    assert!(status(&root.root).unreclaimable_bytes > 0);
    assert!(status(&root.root).issues.iter().any(|i| i.kind == "index_io"));
}

#[test]
fn r4_damage_is_evicted_before_an_older_healthy_coordinate() {
    let root = Root::new();
    let bad = request("PRIORITY_BAD");
    let healthy = request("PRIORITY_HEALTHY");
    let source = batch(20);
    write_received(&root.root, &bad, &source, None).unwrap();
    write_received(&root.root, &healthy, &source, None).unwrap();
    let good_dir = directory(&root.root, &healthy.key).unwrap();
    let mut index = read_index(&good_dir, &healthy.key).unwrap().unwrap();
    index.last_used_at = Utc::now() - chrono::Duration::hours(1);
    atomic(&index_at(&good_dir), &serde_json::to_vec(&index).unwrap()).unwrap();
    let bad_dir = directory(&root.root, &bad.key).unwrap();
    std::fs::write(index_at(&bad_dir), b"{garbage").unwrap();
    let limit = scan(&root.root)
        .unwrap()
        .iter()
        .filter(|c| c.id == healthy.key.file_id().unwrap())
        .map(|c| c.bytes)
        .sum::<u64>()
        + 1;
    make_room(&root.root, 0, limit).unwrap();
    assert!(
        !bad_dir.exists(),
        "damaged data must leave before older usable data"
    );
    assert_eq!(
        load_native(&root.root, &healthy.key, false)
            .unwrap()
            .unwrap()
            .saved
            .bars,
        source.bars.values().copied().collect::<Vec<_>>()
    );
}
#[test]
fn r4_recovery_and_eviction_history_survives_later_reads_and_writes() {
    for kind in ["recovered_index", "evicted_index"] {
        let root = Root::new();
        let r = request("HISTORY");
        let other = request("HISTORY_OTHER");
        let source = batch(20);
        write_received(&root.root, &r, &source, None).unwrap();
        let path = index_at(&directory(&root.root, &r.key).unwrap());
        std::fs::write(&path, b"{garbage").unwrap();
        if kind == "recovered_index" {
            write_received(&root.root, &r, &source, None).unwrap()
        } else {
            make_room(&root.root, 0, 0).unwrap();
        }
        assert!(status(&root.root)
            .issues
            .iter()
            .any(|i| i.path == path.to_string_lossy() && i.kind == kind));
        write_received(&root.root, &r, &source, None).unwrap();
        load_native(&root.root, &r.key, true).unwrap();
        write_received(&root.root, &other, &source, None).unwrap();
        load_native(&root.root, &r.key, true).unwrap();
        assert!(
            status(&root.root)
                .issues
                .iter()
                .any(|i| i.path == path.to_string_lossy() && i.kind == kind),
            "{kind} must survive touch and later commits"
        );
    }
}
#[test]
fn r4_healthy_legacy_file_is_not_bundled_with_damaged_native_directory() {
    let root = Root::new();
    let r = request("LEGACY_GOOD");
    let old = request("OLDER_NORMAL");
    let source = batch(20);
    write_received(&root.root, &r, &source, None).unwrap();
    write_received(&root.root, &old, &source, None).unwrap();
    let old_dir = directory(&root.root, &old.key).unwrap();
    let mut index = read_index(&old_dir, &old.key).unwrap().unwrap();
    index.last_used_at = Utc::now() - chrono::Duration::hours(1);
    atomic(&index_at(&old_dir), &serde_json::to_vec(&index).unwrap()).unwrap();
    let path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    let bytes = serde_json::to_vec(&Saved {
        key: r.key.clone(),
        bars: source.bars.values().take(2).copied().collect(),
        pending_before: None,
        covered_from: None,
        first_supplied_ts: None,
        krx_finality_version: 0,
        received_at: BTreeMap::new(),
    })
    .unwrap();
    std::fs::write(&path, &bytes).unwrap();
    super::super::load_legacy(&path, &r.key).unwrap();
    let native = directory(&root.root, &r.key).unwrap();
    std::fs::write(index_at(&native), b"{garbage").unwrap();
    let usage = usage_path(&root.root, &r.key.file_id().unwrap());
    let legacy_bytes =
        std::fs::metadata(&path).unwrap().len() + std::fs::metadata(&usage).unwrap().len();
    let old_bytes = scan(&root.root)
        .unwrap()
        .iter()
        .filter(|c| c.id == old.key.file_id().unwrap())
        .map(|c| c.bytes)
        .sum::<u64>();
    make_room(&root.root, 0, old_bytes + legacy_bytes + 1).unwrap();
    assert!(!native.exists());
    assert_eq!(
        std::fs::read(&path).unwrap(),
        bytes,
        "normal legacy bytes cannot be evicted as damaged native data"
    );
    assert!(old_dir.exists());
    assert!(usage.exists());
    make_room(&root.root, 0, legacy_bytes + 1).unwrap();
    assert!(
        !old_dir.exists(),
        "legacy sidecar belongs to its own normal LRU order"
    );
    assert_eq!(std::fs::read(&path).unwrap(), bytes);
    make_room(&root.root, 0, 0).unwrap();
    assert!(
        !path.exists() && !usage.exists(),
        "legacy remains eligible for normal unprotected LRU"
    );
}

#[test]
fn r5_window_and_display_consumers_skip_unrequested_unreadable_parts() {
    let root = Root::new();
    let mut r = request("WINDOW");
    let mut source = batch(4920);
    let latest_start = crate::us_session::local_yyyymmdd_hhmmss_to_epoch("20261109", "100000");
    let latest = batch_from(latest_start, 80);
    source.bars.extend(latest.bars);
    let mut observation = latest.observation.unwrap();
    let mut older = source.observation.unwrap().candles;
    older.append(&mut observation.candles);
    observation.candles = older;
    source.observation = Some(observation);
    write_received(
        &root.root,
        &r,
        &source,
        Some(Coverage {
            from: r.from,
            to: r.to,
            as_of: r.as_of,
            complete: true,
        }),
    )
    .unwrap();
    let dir = directory(&root.root, &r.key).unwrap();
    let index = read_index(&dir, &r.key).unwrap().unwrap();
    let (bucket, latest_part) = index.parts.last_key_value().unwrap();
    let day = bucket_span(&r.key, bucket).unwrap().0;
    assert_eq!(day, "2026-11-09".parse::<NaiveDate>().unwrap());
    let latest_file = dir.join(&latest_part.file);
    let latest_bytes = std::fs::read(&latest_file).unwrap();
    r.from = day;
    r.to = day;
    let bad = index.parts.first_key_value().unwrap().1;
    let blocked = dir.join(&bad.file);
    std::fs::remove_file(&blocked).unwrap();
    std::fs::create_dir(&blocked).unwrap();
    let expected = source
        .bars
        .values()
        .filter(|c| provider::bar_date(&r.key, c.ts).unwrap() == day)
        .copied()
        .collect::<Vec<_>>();
    assert_eq!(expected.len(), 80);
    let value = load_window(&root.root, &r.key, day, day, false)
        .unwrap()
        .unwrap();
    assert_eq!(value.saved.bars, expected);
    assert!(value.missing.is_empty());
    assert_eq!(
        value
            .observation
            .unwrap()
            .candles
            .iter()
            .map(|c| c.ts)
            .collect::<Vec<_>>(),
        expected.iter().map(|c| c.ts).collect::<Vec<_>>()
    );
    assert!(!status(&root.root)
        .issues
        .iter()
        .any(|i| i.path == blocked.to_string_lossy()));
    // The original whole-coordinate path really cannot read this fixture.
    assert!(load_native(&root.root, &r.key, false).is_err());
    let path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    let returned = super::super::display_acquisition::persist_received(
        &root.root,
        &r,
        &provider::Batch::default(),
        None,
    )
    .unwrap();
    assert_eq!(returned, expected);
    let expired = super::super::display_acquisition::received_after_expiry(&root.root, &r).unwrap();
    assert_eq!(
        expired.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
        expected
    );
    assert!(!expired.verified);
    assert_eq!(std::fs::read(latest_file).unwrap(), latest_bytes);
    assert!(blocked.is_dir());
}
#[test]
fn r5_window_merge_keeps_new_values_and_all_other_stored_rows() {
    let root = Root::new();
    let mut r = request("RANGE_MERGE");
    let source = batch(5000);
    write_received(&root.root, &r, &source, None).unwrap();
    let day = provider::bar_date(&r.key, *source.bars.last_key_value().unwrap().0).unwrap();
    r.from = day;
    r.to = day;
    let expected = source
        .bars
        .values()
        .filter(|c| provider::bar_date(&r.key, c.ts).unwrap() == day)
        .copied()
        .collect::<Vec<_>>();
    let mut duplicate = expected[0];
    duplicate.open = 90.;
    duplicate.high = 90.;
    duplicate.low = 90.;
    duplicate.close = 90.;
    let path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    let old = Saved {
        key: r.key.clone(),
        bars: vec![*source.bars.first_key_value().unwrap().1, duplicate],
        pending_before: None,
        covered_from: None,
        first_supplied_ts: None,
        krx_finality_version: 0,
        received_at: BTreeMap::new(),
    };
    let bytes = serde_json::to_vec(&old).unwrap();
    std::fs::write(&path, &bytes).unwrap();
    assert_eq!(
        super::super::load_request(&path, &r).unwrap().unwrap().bars,
        expected
    );
    assert_eq!(std::fs::read(path).unwrap(), bytes);
    assert_eq!(
        load_native(&root.root, &r.key, false)
            .unwrap()
            .unwrap()
            .saved
            .bars,
        source.bars.values().copied().collect::<Vec<_>>()
    );
}
#[test]
fn r5_window_edges_preserve_boundary_witnesses_and_year_filtering() {
    let root = Root::new();
    let mut r = request("EDGES");
    let source = batch(5000);
    write_received(&root.root, &r, &source, None).unwrap();
    let index = read_index(&directory(&root.root, &r.key).unwrap(), &r.key)
        .unwrap()
        .unwrap();
    let day = bucket_span(&r.key, index.parts.keys().nth(2).unwrap())
        .unwrap()
        .0;
    let exact = load_window(&root.root, &r.key, day, day, false)
        .unwrap()
        .unwrap();
    assert!(exact
        .saved
        .bars
        .iter()
        .all(|c| provider::bar_date(&r.key, c.ts).unwrap() == day));
    let edges = load_window_edges(&root.root, &r.key, day, day)
        .unwrap()
        .unwrap();
    assert!(provider::bar_date(&r.key, edges.saved.bars.first().unwrap().ts).unwrap() < day);
    assert!(provider::bar_date(&r.key, edges.saved.bars.last().unwrap().ts).unwrap() > day);
    let mut daily = provider::Batch::default();
    r.key.timeframe = "D".into();
    r.key.session = "regular".into();
    for date in ["2025-12-31", "2026-01-01", "2026-01-02"] {
        let ts = date
            .parse::<NaiveDate>()
            .unwrap()
            .and_hms_opt(0, 0, 0)
            .unwrap()
            .and_utc()
            .timestamp();
        daily
            .bars
            .insert(ts, Candle::new(ts, 100., 102., 99., 101., 10.));
    }
    write_received(&root.root, &r, &daily, None).unwrap();
    let day = "2026-01-01".parse().unwrap();
    let selected = load_window(&root.root, &r.key, day, day, false)
        .unwrap()
        .unwrap();
    assert_eq!(selected.saved.bars.len(), 1);
    assert_eq!(
        provider::bar_date(&r.key, selected.saved.bars[0].ts).unwrap(),
        day
    );
}
#[test]
fn r5_invalid_bucket_is_recoverable_index_damage() {
    let root = Root::new();
    let r = request("BUCKET");
    let source = batch(20);
    write_received(&root.root, &r, &source, None).unwrap();
    let dir = directory(&root.root, &r.key).unwrap();
    let mut index = read_index(&dir, &r.key).unwrap().unwrap();
    let (_, part) = index.parts.pop_first().unwrap();
    index.parts.insert("invalid-date".into(), part);
    atomic(&index_at(&dir), &serde_json::to_vec(&index).unwrap()).unwrap();
    assert!(load_window(&root.root, &r.key, r.from, r.to, false)
        .unwrap()
        .is_none());
    write_received(&root.root, &r, &source, None).unwrap();
    assert_eq!(
        load_window(&root.root, &r.key, r.from, r.to, false)
            .unwrap()
            .unwrap()
            .saved
            .bars
            .len(),
        20
    );
}

#[tokio::test]
async fn r5_after_window_uses_only_its_date_and_boundary_dates() {
    let root = Root::new();
    let mut r = request("005930");
    r.key.market = "kr".into();
    r.key.axis = "J".into();
    r.key.session = "J".into();
    let mut source = provider::Batch::default();
    for stamp in [
        "2025-01-01T09:00:00+09:00",
        "2026-11-11T09:00:00+09:00",
        "2026-11-12T09:00:00+09:00",
        "2026-11-12T16:01:00+09:00",
        "2026-11-12T18:01:00+09:00",
        "2026-11-13T09:00:00+09:00",
    ] {
        let ts = DateTime::parse_from_rfc3339(stamp).unwrap().timestamp();
        source
            .bars
            .insert(ts, Candle::new(ts, 100., 102., 99., 101., 10.));
    }
    write_received(&root.root, &r, &source, None).unwrap();
    let dir = directory(&root.root, &r.key).unwrap();
    let index = read_index(&dir, &r.key).unwrap().unwrap();
    let old = index.parts.first_key_value().unwrap().1;
    let blocked = dir.join(&old.file);
    std::fs::remove_file(&blocked).unwrap();
    std::fs::create_dir(&blocked).unwrap();
    let day = "2026-11-12".parse().unwrap();
    let input = super::super::after_window::WindowInput {
        key: Key {
            timeframe: "30m".into(),
            ..r.key.clone()
        },
        from: day,
        to: day,
        as_of: "2026-11-13T01:00:00Z".parse().unwrap(),
        min_bars: 1,
        window_start: "160000".into(),
        window_end: "200000".into(),
    };
    let scope = window_observation::Scope { key:r.key.clone(),day,
        lo:DateTime::parse_from_rfc3339("2026-11-12T16:00:00+09:00").unwrap().timestamp(),
        hi:DateTime::parse_from_rfc3339("2026-11-12T20:00:00+09:00").unwrap().timestamp(),
        until:DateTime::parse_from_rfc3339("2026-11-12T20:00:00+09:00").unwrap().timestamp() };
    let rows=source.bars.values().filter(|c|c.ts>=scope.lo&&c.ts<scope.hi).copied().collect::<Vec<_>>();
    let material=window_observation::Material {id:observation_id(&root.root,&r.key).unwrap(),rows:rows.clone()};
    window_observation::publish(&root.root,window_observation::Frame {scope,rows,covered:true},Some(&material),None).unwrap();
    let broker = provider::BrokerProvider {
        http: reqwest::Client::new(),
        gateway: "http://127.0.0.1:1".into(),
        coordinator: None,
        deadline: None,
    };
    let result = super::super::after_window::read(&root.root, &input, &broker)
        .await
        .unwrap();
    assert_eq!(result.provider_calls, 0);
    assert_eq!(result.bars.len(), 2);
    assert!(result.bars.iter().all(|b| b.candle.close == 101.));
    assert!(result.verified);
}

fn r6_seed_minutes() -> provider::Batch {
    let mut source = provider::Batch::default();
    for day in [
        "2026-09-21",
        "2026-09-22",
        "2026-09-23",
        "2026-09-24",
        "2026-09-25",
        "2026-09-28",
        "2026-09-29",
        "2026-09-30",
        "2026-10-01",
        "2026-10-02",
    ] {
        let date = day.parse::<NaiveDate>().unwrap();
        let start = chrono_tz::Asia::Seoul
            .from_local_datetime(&date.and_hms_opt(9, 0, 0).unwrap())
            .single()
            .unwrap()
            .timestamp();
        for minute in 0..381 {
            let ts = start + minute * 60;
            source
                .bars
                .insert(ts, Candle::new(ts, 100., 102., 99., 101., 10.));
        }
    }
    source.received_at = Some("2026-10-02T07:00:00Z".parse().unwrap());
    source
}
fn r6_request() -> Request {
    let mut r = request("005930");
    r.key.market = "kr".into();
    r.key.axis = "J".into();
    r.key.session = "J".into();
    r.from = "2026-09-21".parse().unwrap();
    r.to = "2026-10-02".parse().unwrap();
    r.as_of = "2026-10-02T07:00:00Z".parse().unwrap();
    r
}
#[tokio::test]
async fn r6_weekend_start_keeps_original_tail_day_and_provider_page_count() {
    use axum::{extract::Query, routing::get, Json, Router};
    use serde_json::{json, Value};
    for from in ["2026-09-27", "2026-09-26", "2026-09-28"] {
        let root = Root::new();
        let mut r = r6_request();
        let source = r6_seed_minutes();
        write_received(&root.root, &r, &source, None).unwrap();
        r.from = from.parse().unwrap();
        let rows = Arc::new(source.bars.clone());
        let pages = Arc::new(std::sync::Mutex::new(Vec::<String>::new()));
        let seen = pages.clone();
        let app=Router::new().route("/internal/candle-ingestion/history-cache/005930",get(move|Query(q):Query<BTreeMap<String,String>>|{
            let rows=rows.clone();let seen=seen.clone();async move {
                let day=NaiveDate::parse_from_str(&q["to"],"%Y%m%d").unwrap();seen.lock().unwrap().push(q["to"].clone());
                let time=chrono::NaiveTime::parse_from_str(&q["time"],"%H%M%S").unwrap();let until=chrono_tz::Asia::Seoul.from_local_datetime(&day.and_time(time)).single().unwrap().timestamp()+1;
                let output=rows.values().rev().filter(|c|provider::bar_date(&r6_request().key,c.ts).unwrap()==day&&c.ts<=until).take(120).map(|c|{
                    let at=DateTime::from_timestamp(c.ts,0).unwrap().with_timezone(&chrono_tz::Asia::Seoul);
                    json!({"stck_bsop_date":at.format("%Y%m%d").to_string(),"stck_cntg_hour":at.format("%H%M%S").to_string(),"stck_oprc":"100","stck_hgpr":"102","stck_lwpr":"99","stck_prpr":"101","cntg_vol":"10"})
                }).collect::<Vec<Value>>();Json(json!({"rt_cd":"0","output2":output}))
            }
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let mut broker = provider::BrokerProvider {
            http: reqwest::Client::new(),
            gateway: url,
            coordinator: None,
            deadline: None,
        };
        let response = super::super::read_owned(&root.root, &r, &mut broker, false, false)
            .await
            .unwrap();
        server.abort();
        assert_eq!(
            response.health,
            Health::Healthy,
            "{from}: {:?}",
            response.reason
        );
        assert!(response.verified);
        assert_eq!(response.bars.len(), 1905);
        assert_eq!(pages.lock().unwrap().as_slice(),vec!["20261002".to_string();5].as_slice(),"{from}: original whole-cache planning queried only the tail day, five physical KIS pages");
        assert_eq!(
            response.provider_calls, 5,
            "{from}: holiday boundary cannot add provider pages"
        );
    }
}
#[test]
fn r6_exact_window_matches_whole_then_cut_for_105_windows() {
    let root = Root::new();
    let mut r = r6_request();
    let source = r6_seed_minutes();
    write_received(&root.root, &r, &source, None).unwrap();
    let path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    let whole = super::super::load(&path, &r.key).unwrap().unwrap();
    let start = "2026-09-20".parse::<NaiveDate>().unwrap();
    let mut checked = 0;
    for first in 0..14 {
        for last in first..14 {
            r.from = start + chrono::Duration::days(first);
            r.to = start + chrono::Duration::days(last);
            let actual = super::super::load_request(&path, &r).unwrap().unwrap();
            let expected = whole
                .bars
                .iter()
                .filter(|c| {
                    provider::bar_date(&r.key, c.ts).is_ok_and(|d| (r.from..=r.to).contains(&d))
                })
                .copied()
                .collect::<Vec<_>>();
            assert_eq!(actual.bars, expected);
            assert_eq!(actual.pending_before, whole.pending_before);
            assert_eq!(actual.covered_from, whole.covered_from);
            assert_eq!(actual.first_supplied_ts, whole.first_supplied_ts);
            checked += 1;
        }
    }
    assert_eq!(checked, 105);
}

#[test]
fn r6_sparse_window_uses_nearest_real_overlap_witnesses() {
    let root = Root::new();
    let mut r = r6_request();
    let mut source = r6_seed_minutes();
    let dates = [
        "2026-09-21".parse::<NaiveDate>().unwrap(),
        "2026-09-25".parse().unwrap(),
        "2026-09-28".parse().unwrap(),
    ];
    let newest = source
        .bars
        .values()
        .filter(|c| provider::bar_date(&r.key, c.ts).unwrap() == dates[2])
        .next()
        .unwrap()
        .ts;
    source.bars.retain(|ts, c| {
        let day = provider::bar_date(&r.key, c.ts).unwrap();
        day == dates[0] || day == dates[1] || *ts == newest
    });
    write_received(&root.root, &r, &source, None).unwrap();
    // A farther unreadable bucket is not needed once real nearest witnesses exist.
    let dir = directory(&root.root, &r.key).unwrap();
    let index = read_index(&dir, &r.key).unwrap().unwrap();
    let blocked = dir.join(&index.parts.first_key_value().unwrap().1.file);
    std::fs::remove_file(&blocked).unwrap();
    std::fs::create_dir(&blocked).unwrap();
    let before = source
        .bars
        .values()
        .rev()
        .filter(|c| provider::bar_date(&r.key, c.ts).unwrap() == dates[1])
        .take(2)
        .copied()
        .collect::<Vec<_>>();
    let path = Path::new(&root.root)
        .join("history-cache")
        .join(format!("{}.json", r.key.file_id().unwrap()));
    for (from, to, needed) in [
        ("2026-09-27", "2026-09-27", 2),
        ("2026-09-27", "2026-09-28", 1),
        ("2026-09-28", "2026-09-28", 1),
    ] {
        r.from = from.parse().unwrap();
        r.to = to.parse().unwrap();
        let (saved, missing) =
            super::super::load_report(&path, &r.key, None, Some((r.from, r.to)), false, true)
                .unwrap();
        assert!(missing.is_empty());
        let saved = saved.unwrap();
        let prefix = saved
            .bars
            .iter()
            .rev()
            .filter(|c| provider::bar_date(&r.key, c.ts).unwrap() < r.from)
            .copied()
            .collect::<Vec<_>>();
        assert_eq!(prefix, before[..needed]);
        assert!(saved.bars.len() <= 2);
    }
}

fn repair_request() -> Request {
    let at: DateTime<Utc> = "2026-11-12T15:30:00Z".parse().unwrap();
    Request {
        key: Key { market: "us".into(), axis: "NAS".into(), symbol: "AAPL".into(), timeframe: "1m".into(),
            session: "regular".into(), adjusted: false },
        from: at.date_naive(), to: at.date_naive(), as_of: at, min_bars: 1,
    }
}
// Coordinator mock returning the two minute rows used by the repair tests.
async fn repair_mock() -> (String, tokio::task::JoinHandle<()>) {
    use axum::{routing::post, Json, Router};
    let app = Router::new().route("/v2/execute", post(|Json(_): Json<serde_json::Value>| async {
        Json(serde_json::json!({"status":200,"headers":{"tr_cont":"N"},"payload":{
            "rsp_cd":"00000","g3203OutBlock":{"cts_date":""},"g3203OutBlock1":[
                {"date":"20261112","loctime":"100200","open":104,"high":105,"low":103,"close":104,"exevol":11},
                {"date":"20261112","loctime":"100100","open":100,"high":101,"low":99,"close":100,"exevol":10}
            ]},"sent_at":"fixture","attempts":1,"result":"success","outcome_unknown":false,"error":null}))
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    (url, tokio::spawn(async move { axum::serve(listener, app).await.unwrap() }))
}

// single-thread runtime: spawn_blocking goes to the blocking pool while the
// heartbeat task runs on the one async thread; inlining the write (M3) blocks it.
#[tokio::test(flavor = "current_thread")]
async fn page_writes_over_a_thousand_files_never_rescan_or_stall_async_workers() {
    let root = Root::new();
    for i in 0..1200 {
        sparse_legacy(&root, &request(&format!("OLD{i}")).key, 1024);
    }
    let r = request("PERF");
    segments::write_received(&root.root, &r, &batch(50), None).unwrap();
    // Let the directory mtimes age past the racy window; the first make_room
    // after that builds the index and later writes must only update entries.
    std::thread::sleep(std::time::Duration::from_millis(200));
    segments::write_received(&root.root, &r, &batch(50), None).unwrap();
    let scans_of = || FULL_SCANS.lock().unwrap().get(&root.root).copied().unwrap_or(0);
    let scans = scans_of();
    let heartbeat = || {
        let stop = Arc::new(std::sync::atomic::AtomicBool::new(false));
        let task = {
            let stop = stop.clone();
            tokio::spawn(async move {
                let mut worst = std::time::Duration::ZERO;
                while !stop.load(Ordering::Relaxed) {
                    let t = std::time::Instant::now();
                    tokio::time::sleep(std::time::Duration::from_millis(5)).await;
                    worst = worst.max(t.elapsed().saturating_sub(std::time::Duration::from_millis(5)));
                }
                worst
            })
        };
        (stop, task)
    };
    // Control: the same heartbeat with no cache writes shows how much jitter this
    // loaded host adds by itself (parallel test threads, nice 15).
    let (stop, task) = heartbeat();
    tokio::time::sleep(std::time::Duration::from_millis(600)).await;
    stop.store(true, Ordering::Relaxed);
    let control_jitter = task.await.unwrap();
    let (url, server) = repair_mock().await;
    let client = crate::ls_coordinator::Client::test_fixture(url);
    let repair_request = repair_request();
    // Rows in the mock are 10:01 and 10:02 New York time (15:01Z, 15:02Z).
    let (repair_from, repair_until) = ("2026-11-12T15:01:00Z".parse::<DateTime<Utc>>().unwrap().timestamp(), "2026-11-12T15:02:00Z".parse::<DateTime<Utc>>().unwrap().timestamp());
    // One untimed call first: the shared HTTP client and the TLS roots build lazily
    // on first use, which is one-time process start-up work, not cache I/O.
    {
        let state = crate::state::EngineState { data_root: root.root.clone(), ..Default::default() };
        provider::TEST_COORDINATOR
            .scope(client.clone(), super::super::repair_watch_minutes(&state, &repair_request, repair_from, repair_until,
                tokio::time::Instant::now() + std::time::Duration::from_secs(20)))
            .await
            .unwrap();
    }
    let (stop, beat) = heartbeat();
    let mut times = vec![];
    for _ in 0..40 {
        let t = std::time::Instant::now();
        // The production async entry the watch bot uses: it offloads the store write itself.
        let state = crate::state::EngineState { data_root: root.root.clone(), ..Default::default() };
        provider::TEST_COORDINATOR
            .scope(client.clone(), super::super::repair_watch_minutes(&state, &repair_request, repair_from, repair_until,
                tokio::time::Instant::now() + std::time::Duration::from_secs(20)))
            .await
            .unwrap();
        times.push(t.elapsed());
    }
    stop.store(true, Ordering::Relaxed);
    let jitter = beat.await.unwrap();
    times.sort();
    let p95 = times[times.len() * 95 / 100];
    server.abort();
    eprintln!("L14B perf: jitter_max={jitter:?} write_p95={p95:?} full_scans_during_writes={}", scans_of() - scans);
    assert_eq!(scans_of(), scans, "page writes must not rescan the cache");
    eprintln!("L14B perf: control jitter={control_jitter:?}");
    // On current_thread: blocking() offloads writes so the heartbeat task runs
    // freely; inlining the write (M3) would block the single async thread for the
    // entire write duration, making jitter ≈ write_p95. Require jitter to be less
    // than half the measured write time (the same comparison fails with M3).
    assert!(
        jitter * 2 < p95.max(std::time::Duration::from_millis(5)),
        "async heartbeat stalled: jitter={jitter:?} write_p95={p95:?} (control={control_jitter:?})"
    );
    // Page write cost is dominated by rewriting the date bucket part (debug build,
    // shared host), so p95 is reported, not asserted. What this change owns is
    // capacity upkeep: with 1200 indexed entries it must stay cheap per call.
    let mut upkeep = (0..40)
        .map(|_| {
            let t = std::time::Instant::now();
            make_room(&root.root, 0, MAX_DISK_BYTES).unwrap();
            t.elapsed()
        })
        .collect::<Vec<_>>();
    upkeep.sort();
    let upkeep_p95 = upkeep[upkeep.len() * 95 / 100];
    let upkeep_p50 = upkeep[upkeep.len() / 2];
    assert_eq!(scans_of(), scans, "capacity upkeep must not rescan the cache");
    // Wall-clock limits are meaningless on a shared host, so compare against the
    // cost of the full scan every write used to pay twice, taken in this run.
    let mut full = (0..5)
        .map(|_| {
            let t = std::time::Instant::now();
            scan_full(&root.root).unwrap();
            t.elapsed()
        })
        .collect::<Vec<_>>();
    full.sort();
    let full_p50 = full[full.len() / 2];
    eprintln!("L14B perf: capacity upkeep p50={upkeep_p50:?} p95={upkeep_p95:?}; full scan p50={full_p50:?}");
    assert!(upkeep_p50 < full_p50, "cached upkeep {upkeep_p50:?} not cheaper than a full scan {full_p50:?}");
}

#[test]
fn our_own_mutations_never_trigger_a_full_rescan() {
    let root = Root::new();
    let keys = (0..1200).map(|i| request(&format!("MIX{i}")).key).collect::<Vec<_>>();
    for key in &keys {
        sparse_legacy(&root, key, 1024);
    }
    let r = request("MIXPAGE");
    segments::write_received(&root.root, &r, &batch(50), None).unwrap();
    std::thread::sleep(std::time::Duration::from_millis(200));
    segments::write_received(&root.root, &r, &batch(50), None).unwrap();
    let scans = || FULL_SCANS.lock().unwrap().get(&root.root).copied().unwrap_or(0);
    let base_scans = scans();
    for round in 0..6 {
        segments::write_received(&root.root, &r, &batch(40 + round), None).unwrap();
        let key = &keys[round];
        let path = Path::new(&root.root).join("history-cache").join(format!("{}.json", key.file_id().unwrap()));
        segments::touch_legacy(&path, key).unwrap();
        segments::write_received(&root.root, &request(&format!("MIXNEW{round}")), &batch(10), None).unwrap();
        segments::write_received(&root.root, &r, &batch(30), None).unwrap();
    }
    assert_eq!(scans(), base_scans, "own page/legacy-touch/new-coordinate writes must not rescan");
}

#[test]
fn crashed_temp_files_are_removed_by_the_next_scan_and_own_ones_are_kept() {
    let root = Root::new();
    let usage = Path::new(&root.root).join("history-cache/usage-v1");
    std::fs::create_dir_all(&usage).unwrap();
    // Old PID-only format (pre-nonce crash leftover): decimal PID, no boot nonce.
    let old_pid_format = usage.join(format!(".x.tmp-{}-1", std::process::id().wrapping_add(7)));
    // Same hex PID but a different nonce timestamp (simulates PID reuse after reboot).
    // Use 0000000000000000 which cannot be the real nonce (year 2026 nanos > 0).
    let fake_nonce = if !process_nonce().ends_with("0000000000000000") {
        format!("{:x}-0000000000000000", std::process::id())
    } else {
        format!("{:x}-ffffffffffffffff", std::process::id())
    };
    let same_pid_old_nonce = usage.join(format!(".x.tmp-{fake_nonce}-99"));
    // Current boot's nonce — must survive.
    let own = usage.join(format!(".y.tmp-{}-1", process_nonce()));
    std::fs::write(&old_pid_format, b"1").unwrap();
    std::fs::write(&same_pid_old_nonce, b"1").unwrap();
    std::fs::write(&own, b"1").unwrap();
    scan_full(&root.root).unwrap();
    assert!(!old_pid_format.exists(), "old PID-only format must be removed");
    assert!(!same_pid_old_nonce.exists(), "same-PID but different-nonce file must be removed");
    assert!(own.exists(), "own nonce file must be kept");
}

#[test]
fn a_failed_commit_resyncs_the_capacity_index() {
    let root = Root::new();
    let r = request("FAILSYNC");
    segments::write_received(&root.root, &r, &batch(5), None).unwrap();
    std::thread::sleep(std::time::Duration::from_millis(200));
    segments::write_received(&root.root, &r, &batch(5), None).unwrap();
    let dir = segments::base(&root.root).join(r.key.file_id().unwrap());
    FAIL_WRITE.lock().unwrap().push(index_at(&dir));
    assert!(segments::write_received(&root.root, &r, &batch(9), None).is_err());
    FAIL_WRITE.lock().unwrap().clear();
    let indexed = scan_protected(&root.root, &BTreeSet::new()).unwrap();
    let truth = scan_full(&root.root).unwrap();
    let sum = |v: &mut dyn Iterator<Item = u64>| v.sum::<u64>();
    assert_eq!(sum(&mut indexed.iter().map(|c| c.bytes)), sum(&mut truth.values().map(|c| c.bytes)));
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn a_cancel_ack_waits_for_the_running_store_write_and_the_lease_outlives_it() {
    let root = Root::new();
    let r = request("CANCELHOLD");
    segments::write_received(&root.root, &r, &batch(5), None).unwrap();
    let dir = segments::base(&root.root).join(r.key.file_id().unwrap());
    let (entered_tx, entered_rx) = std::sync::mpsc::channel();
    let release = Arc::new((std::sync::Mutex::new(false), std::sync::Condvar::new()));
    *HOLD_WRITE.lock().unwrap() = Some((r.key.file_id().unwrap(), entered_tx, release.clone()));
    // Drop guard: unblocks any waiting write thread and clears HOLD_WRITE even on panic.
    let _hold_guard = {
        struct G(Arc<(std::sync::Mutex<bool>, std::sync::Condvar)>);
        impl Drop for G {
            fn drop(&mut self) {
                *HOLD_WRITE.lock().unwrap_or_else(|e| e.into_inner()) = None;
                let (open, cv) = &*self.0;
                *open.lock().unwrap_or_else(|e| e.into_inner()) = true;
                cv.notify_all();
            }
        }
        G(release.clone())
    };
    let now = Utc::now().timestamp_millis();
    let c = super::super::control::Control {
        request_id: "cancel-hold".into(), owner_id: "cancel-hold-owner".into(),
        started_at_ms: now, deadline_ms: now + 20_000,
    };
    let owner = ownership::owner(&root.root, &r.key).unwrap();
    let lease = Arc::new(ownership::Lease::new(owner.clone(), Arc::new(ownership::Timing::default())));
    lease.acquire(None).await.unwrap();
    let write_completed = Arc::new(std::sync::atomic::AtomicBool::new(false));
    let (exited_tx, exited_rx) = std::sync::mpsc::channel::<()>();
    let (wait_tx, wait_rx) = std::sync::mpsc::channel::<()>();
    let wait_key = (c.owner_id.clone(), c.request_id.clone());
    super::super::control::CANCEL_WAIT.lock().unwrap().insert(wait_key.clone(), wait_tx);
    struct WaitGuard((String, String));
    impl Drop for WaitGuard {
        fn drop(&mut self) {
            super::super::control::CANCEL_WAIT.lock().unwrap_or_else(|e| e.into_inner()).remove(&self.0);
        }
    }
    let _wait_guard = WaitGuard(wait_key);
    let work = ownership::LEASE.scope(lease.clone(), {
        let (root_s, r2, done) = (root.root.clone(), r.clone(), write_completed.clone());
        async move {
            let respond = Response::new(&r2);
            super::super::blocking(move || {
                let out = segments::write_received(&root_s, &r2, &batch(9), None);
                done.store(true, std::sync::atomic::Ordering::SeqCst);
                let _ = exited_tx.send(());
                out
            })
            .await?;
            Ok(respond)
        }
    });
    let running = tokio::spawn(super::super::control::controlled(c.clone(), work));
    let entered = tokio::task::spawn_blocking(move || entered_rx.recv_timeout(std::time::Duration::from_secs(10)).is_ok());
    assert!(entered.await.unwrap(), "write never started");
    let before = std::fs::read(index_at(&dir)).unwrap();
    let cancel = tokio::spawn(super::super::control::cancel(Json(c.clone())));
    // Cancel makes the request future drop; the write is still running.
    let _ = running.await;
    drop(lease);
    let waiting = tokio::task::spawn_blocking(move || wait_rx.recv_timeout(std::time::Duration::from_secs(10)).is_ok());
    assert!(waiting.await.unwrap(), "cancel never started waiting for the store write");
    assert!(!cancel.is_finished(), "cancel ACK returned while a store write was still running");
    assert!(owner.try_lock().is_err(), "coordinate lease released while a store write was still running");
    assert!(!write_completed.load(std::sync::atomic::Ordering::SeqCst));
    assert_eq!(std::fs::read(index_at(&dir)).unwrap(), before);
    *HOLD_WRITE.lock().unwrap() = None;
    {
        let (open, cv) = &*release;
        *open.lock().unwrap() = true;
        cv.notify_all();
    }
    cancel.await.unwrap().unwrap();
    // ACK is final: the write finished first, the next owner enters, and nothing lands later.
    assert!(write_completed.load(std::sync::atomic::Ordering::SeqCst), "ACK came before the write finished");
    let at_ack = std::fs::read(index_at(&dir)).unwrap();
    assert_ne!(at_ack, before, "ACK came before the write reached the index");
    let _next = owner.try_lock().expect("lease must be free once the write ended");
    assert!(exited_rx.recv_timeout(std::time::Duration::from_secs(5)).is_ok(), "write thread never finished");
    assert_eq!(std::fs::read(index_at(&dir)).unwrap(), at_ack, "a detached write landed after the cancel ACK");
}

#[test]
fn a_legacy_store_caps_the_stored_copy_but_the_response_keeps_every_received_bar() {
    let root = Root::new();
    let mut r = request("RESPALL");
    r.key.timeframe = "1d".into();
    let n = MAX_BARS + 100;
    let mut b = provider::Batch::default();
    for i in 0..n as i64 {
        b.bars.insert(i * 86_400, Candle::new(i * 86_400, 1., 2., 1., 1., 1.));
    }
    let returned = super::super::display_acquisition::store_received(&root.root, &r, &b, None).unwrap();
    assert_eq!(returned.len(), n, "response bars must not be cut by the stored-copy cap");
    let path = Path::new(&root.root).join("history-cache").join(format!("{}.json", r.key.file_id().unwrap()));
    let stored = super::super::load_request(&path, &r).unwrap().unwrap();
    assert_eq!((stored.bars.len(), stored.bars[0].ts), (MAX_BARS, 100 * 86_400));
}

#[test]
fn legacy_bar_cap_reports_every_dropped_row_and_keeps_the_newest() {
    let key = request("CAP").key;
    let mut bars = (0..MAX_BARS as i64 + 5).map(|i| Candle::new(i * 60, 1., 2., 1., 1., 1.)).collect::<Vec<_>>();
    assert_eq!(super::super::cap_stored_bars(&key, &mut bars), 5);
    assert_eq!((bars.len(), bars[0].ts), (MAX_BARS, 5 * 60));
    assert_eq!(super::super::cap_stored_bars(&key, &mut bars), 0);
}

#[test]
fn atomic_write_leaves_no_unique_temp_file_and_a_new_empty_coordinate_is_not_created() {
    let root = Root::new();
    let r = request("TMPCHK");
    segments::write_received(&root.root, &r, &batch(5), None).unwrap();
    let dir = segments::base(&root.root).join(r.key.file_id().unwrap());
    assert!(std::fs::read_dir(&dir).unwrap().all(|e| !e.unwrap().file_name().to_string_lossy().contains(".tmp-")));
    let empty = request("EMPTYCHK");
    segments::write_received(&root.root, &empty, &provider::Batch::default(), None).unwrap();
    assert!(!segments::base(&root.root).join(empty.key.file_id().unwrap()).exists());
}

// M1c: a closure passed to blocking() must not be called when the request was
// already cancelled before blocking() was entered (InFlight::cancelled() == true).
#[tokio::test(flavor = "current_thread")]
async fn m1c_cancelled_before_blocking_entry_skips_the_write_closure() {
    use std::sync::atomic::{AtomicBool, Ordering};
    let now = Utc::now().timestamp_millis();
    let c = super::super::control::Control {
        request_id: "m1c-cancel-test".into(),
        owner_id: "m1c-cancel-owner".into(),
        started_at_ms: now,
        deadline_ms: now + 20_000,
    };
    // Register, then signal cancellation before blocking() is entered.
    super::super::control::register(&c, false).unwrap();
    super::super::control::finish(&c);
    let started = Arc::new(AtomicBool::new(false));
    let flag = started.clone();
    let result = super::super::control::CURRENT
        .scope(c, super::super::blocking(move || {
            flag.store(true, Ordering::Relaxed);
            Ok(())
        }))
        .await;
    assert!(result.is_err(), "blocking() must return error when cancelled before entry");
    assert!(!started.load(Ordering::Relaxed), "write closure must not start when already cancelled (M1c)");
}

#[path = "segments_finality.rs"]
mod finality_integration;
