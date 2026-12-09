//! WTS K2 S4a + D513: US 주식 D/W/M/Y 저장 정산 확정 경계.
use super::*;

fn us_request(period: &str, session: &str) -> Request {
    Request {
        key: Key {
            market: "us".into(),
            axis: "NAS".into(),
            symbol: "AAPL".into(),
            timeframe: period.into(),
            adjusted: true,
            session: session.into(),
        },
        from: NaiveDate::from_ymd_opt(2026, 12, 1).unwrap(),
        to: NaiveDate::from_ymd_opt(2026, 12, 7).unwrap(),
        as_of: "2026-12-07T15:00:00Z".parse().unwrap(),
        min_bars: 1,
    }
}
fn temp_root() -> crate::test_temp::TestTempDir {
    crate::test_temp::TestTempDir::new("s4a-us-daily")
}
fn root_str(root: &crate::test_temp::TestTempDir) -> &str {
    root.path().to_str().unwrap()
}
fn midnight(date: NaiveDate) -> i64 {
    date.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp()
}
fn settled_batch(r: &Request, rows: &[(i64, f64, f64)]) -> Batch {
    let at: DateTime<Utc> = r.as_of;
    Batch {
        bars: rows.iter().map(|(ts, close, volume)| (*ts, Candle::new(*ts, *close, *close + 1.0, *close - 1.0, *close, *volume))).collect(),
        received_at: Some(at),
        row_received: rows.iter().map(|(ts, _, _)| (*ts, at)).collect(),
        ..Default::default()
    }
}

#[test]
fn write_filter_drops_unsettled_us_period_rows_and_truncates_coverage() {
    let old_ts = midnight(NaiveDate::from_ymd_opt(2026, 12, 4).unwrap());
    let new_ts = midnight(NaiveDate::from_ymd_opt(2026, 12, 7).unwrap());
    let coverage = segments::Coverage {
        from: NaiveDate::from_ymd_opt(2026, 12, 1).unwrap(),
        to: NaiveDate::from_ymd_opt(2026, 12, 7).unwrap(),
        as_of: "2026-12-07T15:00:00Z".parse().unwrap(),
        complete: true,
    };
    for session in ["regular", "after", "daytime", "premarket"] {
        let root = temp_root();
        let r = us_request("D", session);
        let settled_at = finality::storage_settled_at(&r.key, new_ts).unwrap();
        assert!(r.as_of.timestamp() < settled_at, "{session}");
        let batch = settled_batch(&r, &[(old_ts, 100.0, 10.0), (new_ts, 101.0, 1.0)]);
        write_minute_received(root_str(&root), &r, &batch, Some(coverage.clone())).unwrap();
        let snapshot = segments::load_native(root_str(&root), &r.key, false).unwrap().unwrap();
        assert_eq!(snapshot.saved.bars.iter().map(|c| c.ts).collect::<Vec<_>>(), [old_ts], "{session}");
        assert_eq!(snapshot.saved.received_at.keys().copied().collect::<Vec<_>>(), [old_ts]);
        assert_eq!(snapshot.saved.krx_finality_version, 0);
        let last = snapshot.coverage.iter().map(|c| c.to).max().unwrap();
        assert_eq!(last, NaiveDate::from_ymd_opt(2026, 12, 4).unwrap(), "{session}");
    }
    // Every received row was unsettled: no zero-row segment is written.
    let root = temp_root();
    let r = us_request("D", "regular");
    let batch = settled_batch(&r, &[(new_ts, 101.0, 1.0)]);
    write_minute_received(root_str(&root), &r, &batch, Some(coverage)).unwrap();
    assert!(segments::load_native(root_str(&root), &r.key, false).unwrap().is_none());
}

#[test]
fn planning_window_rejects_us_daily_rows_without_settled_receipt() {
    for receipt in [None, Some("2026-12-07T14:29:59Z".parse::<DateTime<Utc>>().unwrap())] {
        let root = temp_root();
        let mut r = us_request("D", "regular");
        r.to = NaiveDate::from_ymd_opt(2026, 12, 7).unwrap();
        r.as_of = "2026-12-09T15:00:00Z".parse().unwrap();
        let old_ts = midnight(NaiveDate::from_ymd_opt(2026, 12, 4).unwrap());
        let new_ts = midnight(NaiveDate::from_ymd_opt(2026, 12, 7).unwrap());
        let mut batch = settled_batch(&r, &[(old_ts, 100.0, 10.0)]);
        batch.bars.insert(new_ts, candle(new_ts, 101.0));
        if let Some(receipt) = receipt {
            batch.row_received.insert(new_ts, receipt);
        } else {
            batch.row_received.remove(&new_ts);
        }
        segments::write_received(
            root_str(&root),
            &r,
            &batch,
            Some(segments::Coverage {
                from: NaiveDate::from_ymd_opt(2026, 12, 1).unwrap(),
                to: NaiveDate::from_ymd_opt(2026, 12, 8).unwrap(),
                as_of: r.as_of,
                complete: true,
            }),
        ).unwrap();
        assert!(planning::daily_window(root_str(&root), &r).unwrap().is_none(), "{receipt:?}");
    }
}

#[test]
fn krx_finality_version_is_kr_two_and_us_zero() {
    let ts = midnight(NaiveDate::from_ymd_opt(2026, 12, 4).unwrap());
    let mut kr = request("D");
    kr.from = NaiveDate::from_ymd_opt(2026, 12, 1).unwrap();
    kr.to = NaiveDate::from_ymd_opt(2026, 12, 4).unwrap();
    kr.as_of = "2026-12-07T15:00:00Z".parse().unwrap();
    let kr_root = temp_root();
    write_minute_received(
        root_str(&kr_root),
        &kr,
        &settled_batch(&kr, &[(ts, 100.0, 10.0)]),
        None,
    ).unwrap();
    assert_eq!(
        segments::load_native(root_str(&kr_root), &kr.key, false).unwrap().unwrap().saved.krx_finality_version,
        2
    );
    let us_root = temp_root();
    let us = us_request("D", "regular");
    write_minute_received(
        root_str(&us_root),
        &us,
        &settled_batch(&us, &[(ts, 100.0, 10.0)]),
        None,
    ).unwrap();
    assert_eq!(
        segments::load_native(root_str(&us_root), &us.key, false).unwrap().unwrap().saved.krx_finality_version,
        0
    );
}

#[tokio::test]
async fn holiday_partial_volume_is_healed_by_two_settled_anchor_overlap() {
    let root = temp_root();
    let mut r = us_request("D", "regular");
    r.from = NaiveDate::from_ymd_opt(2026, 9, 1).unwrap();
    r.to = NaiveDate::from_ymd_opt(2026, 9, 30).unwrap();
    r.as_of = "2026-09-09T15:00:00Z".parse().unwrap();
    let prior = midnight(NaiveDate::from_ymd_opt(2026, 9, 4).unwrap());
    let holiday = midnight(NaiveDate::from_ymd_opt(2026, 9, 7).unwrap()); // Labor Day
    let receipt: DateTime<Utc> = "2026-09-08T14:00:00Z".parse().unwrap();
    let path = std::path::Path::new(root_str(&root)).join("history-cache").join(format!("{}.json", r.key.file_id().unwrap()));
    save(
        path.parent().unwrap(),
        &path,
        &Saved {
            key: r.key.clone(),
            bars: vec![candle(prior, 100.0), candle(holiday, 100.0)],
            pending_before: None,
            covered_from: Some(r.from),
            first_supplied_ts: Some(prior),
            krx_finality_version: 0,
            received_at: [(prior, receipt), (holiday, receipt)].into(),
        },
    ).unwrap();
    let corrected = |volume: f64| Batch {
        bars: [
            (prior, Candle::new(prior, 100.0, 101.0, 99.0, 100.0, 100.0)),
            (holiday, Candle::new(holiday, 100.0, 101.0, 99.0, 100.0, volume)),
        ].into(),
        received_at: Some(r.as_of),
        row_received: [(prior, r.as_of), (holiday, r.as_of)].into(),
        ..Default::default()
    };
    let mut p = Fixture::new(vec![Ok(corrected(30_017_582.0)), Ok(corrected(30_017_582.0))]);
    let response = read(root_str(&root), &r, &mut p).await.unwrap();
    assert!(response.discarded && response.verified, "reason={:?}", response.reason);
    let saved = load(&path, &r.key).unwrap().unwrap();
    let healed = saved.bars.iter().find(|bar| bar.ts == holiday).unwrap();
    assert_eq!(healed.volume, 30_017_582.0);
    assert_eq!(saved.received_at.get(&holiday), Some(&r.as_of));
}

#[tokio::test]
async fn settled_us_daily_segment_is_reused_without_a_provider_call() {
    let root = temp_root();
    let mut write = us_request("D", "regular");
    write.from = NaiveDate::from_ymd_opt(2026, 12, 1).unwrap();
    write.to = NaiveDate::from_ymd_opt(2026, 12, 4).unwrap();
    write.as_of = "2026-12-09T15:00:00Z".parse().unwrap();
    let ts = midnight(NaiveDate::from_ymd_opt(2026, 12, 4).unwrap());
    let batch = settled_batch(&write, &[(ts, 100.0, 10.0)]);
    write_minute_received(
        root_str(&root),
        &write,
        &batch,
        Some(segments::Coverage {
            from: write.from,
            to: NaiveDate::from_ymd_opt(2026, 12, 7).unwrap(),
            as_of: write.as_of,
            complete: true,
        }),
    ).unwrap();
    let mut read_request = write.clone();
    read_request.min_bars = 1;
    let mut provider = Fixture::new(vec![]);
    let response = read(root_str(&root), &read_request, &mut provider).await.unwrap();
    assert_eq!(response.provider_calls, 0);
    assert!(response.verified, "reason={:?}", response.reason);
    assert_eq!(response.bars.iter().map(|b| b.candle.ts).collect::<Vec<_>>(), [ts]);
}
