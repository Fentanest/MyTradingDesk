use super::*;

fn kr_request(timeframe: &str, label: &str) -> Request {
    let mut r = request("005930");
    r.key.market = "kr".into();
    r.key.axis = "J".into();
    r.key.session = "J".into();
    r.key.timeframe = timeframe.into();
    r.key.adjusted = !timeframe.ends_with('m');
    r.from = label.parse().unwrap();
    r.to = r.from;
    r
}
fn row(ts: i64, close: f64) -> Candle {
    Candle::new(ts, close, close, close, close, 10.)
}
fn received(candle: Candle, at: Option<DateTime<Utc>>) -> provider::Batch {
    provider::Batch {
        bars: [(candle.ts, candle)].into(),
        received_at: at,
        row_received: at.map(|at| (candle.ts, at)).into_iter().collect(),
        ..Default::default()
    }
}
fn state(r: &Request, snapshot: &Snapshot, ts: i64) -> PeriodState {
    let candle = *snapshot.saved.bars.iter().find(|c| c.ts == ts).unwrap();
    observed_bar_received(r, candle, snapshot.saved.received_at.get(&ts).copied())
        .unwrap()
        .state
}

#[test]
fn period_segment_receipts_survive_index_window_and_old_format_refetch() {
    // The storage API already accepts period keys, even though product routing
    // uses segments only for 1m. It must not lose or invent period evidence.
    for (tf, day, boundary) in [
        ("D", "2026-11-12", "2026-11-12T21:00:00Z"),
        ("W", "2026-11-13", "2026-11-15T21:00:00Z"),
        ("M", "2026-11-30", "2026-11-30T21:00:00Z"),
        ("Y", "2026-12-31", "2026-12-31T21:00:00Z"),
    ] {
        let root = Root::new();
        let mut r = kr_request(tf, day);
        let ts = r.from.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
        let boundary: DateTime<Utc> = boundary.parse().unwrap();
        assert_eq!(bar_timing(&r.key, ts).unwrap().1, boundary.timestamp());
        r.as_of = boundary + chrono::Duration::hours(1);
        let early = boundary - chrono::Duration::hours(1);
        let mut source = received(row(ts, 206500.), Some(early));
        if tf == "D" {
            source.bars.insert(ts - 86400, row(ts - 86400, 206000.));
            source.row_received.insert(ts - 86400, early);
        }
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
        let saved = load_window(&root.root, &r.key, r.from, r.to, true)
            .unwrap()
            .unwrap();
        assert_eq!(saved.saved.received_at, [(ts, early)].into());
        assert_eq!(state(&r, &saved, ts), PeriodState::Forming);
        // Receiving the corrected row before 06:00 still does not close it.
        r.as_of = boundary - chrono::Duration::seconds(1);
        write_received(
            &root.root,
            &r,
            &received(row(ts, 208000.), Some(r.as_of)),
            None,
        )
        .unwrap();
        let saved = load_native(&root.root, &r.key, false).unwrap().unwrap();
        assert_eq!(state(&r, &saved, ts), PeriodState::Forming);
        r.as_of = boundary;
        assert_eq!(
            state(&r, &saved, ts),
            PeriodState::Forming,
            "time alone is not a receipt"
        );
        write_received(
            &root.root,
            &r,
            &received(row(ts, 208000.), Some(boundary)),
            None,
        )
        .unwrap();
        let saved = load_recent(&root.root, &r.key, 1).unwrap().unwrap();
        assert_eq!(saved.saved.received_at, [(ts, boundary)].into());
        assert_eq!(state(&r, &saved, ts), PeriodState::Closed);
        if tf == "D" {
            let all = load_native(&root.root, &r.key, false).unwrap().unwrap();
            assert_eq!(
                all.saved.received_at[&(ts - 86400)],
                early,
                "unreceived row keeps its own clock"
            );
        }

        // Recreate a valid v1 generation from before row receipt metadata existed.
        let dir = directory(&root.root, &r.key).unwrap();
        let mut index = read_index(&dir, &r.key).unwrap().unwrap();
        let (bucket, info) = index.parts.iter_mut().find(|(_, p)| p.last == ts).unwrap();
        let mut part: serde_json::Value =
            serde_json::from_slice(&std::fs::read(dir.join(&info.file)).unwrap()).unwrap();
        part.as_object_mut().unwrap().remove("received_at");
        let raw = serde_json::to_vec(&part).unwrap();
        info.file = format!("{bucket}-{}.json", crate::calendar_contract::hash(&raw));
        info.bytes = raw.len() as u64;
        std::fs::write(dir.join(&info.file), raw).unwrap();
        index.observed_at = Some(boundary + chrono::Duration::hours(1));
        atomic(&index_at(&dir), &serde_json::to_vec(&index).unwrap()).unwrap();
        let old = load_native(&root.root, &r.key, true).unwrap().unwrap();
        assert!(old.saved.received_at.is_empty());
        assert_eq!(
            state(&r, &old, ts),
            PeriodState::Forming,
            "index/LRU/coverage cannot certify old rows"
        );
        let fresh = boundary + chrono::Duration::minutes(1);
        r.as_of = fresh;
        write_received(&root.root, &r, &received(row(ts, 208500.), Some(fresh)), None).unwrap();
        let repaired = load_window(&root.root, &r.key, r.from, r.to, false)
            .unwrap()
            .unwrap();
        assert_eq!(repaired.saved.bars[0].close, 208500.);
        assert_eq!(repaired.saved.received_at, [(ts, fresh)].into());
        assert_eq!(state(&r, &repaired, ts), PeriodState::Closed);
        write_received(&root.root, &r, &received(row(ts, 209000.), None), None).unwrap();
        let unknown = load_native(&root.root, &r.key, false).unwrap().unwrap();
        assert!(!unknown.saved.received_at.contains_key(&ts));
        assert_eq!(
            state(&r, &unknown, ts),
            PeriodState::Forming,
            "new unclocked values cannot borrow old proof"
        );
    }
}

#[test]
fn kr_minute_segment_window_does_not_wait_for_daily_finality_or_receipts() {
    let root = Root::new();
    let mut r = kr_request("1m", "2026-11-12");
    let ts = "2026-11-12T00:00:00Z"
        .parse::<DateTime<Utc>>()
        .unwrap()
        .timestamp();
    r.as_of = "2026-11-12T00:03:00Z".parse().unwrap();
    let source = provider::Batch {
        bars: (0..4)
            .map(|i| (ts + i * 60, row(ts + i * 60, 100. + i as f64)))
            .collect(),
        ..Default::default()
    };
    write_received(&root.root, &r, &source, None).unwrap();
    let saved = load_window(&root.root, &r.key, r.from, r.to, false)
        .unwrap()
        .unwrap();
    assert_eq!(
        saved.saved.bars,
        source.bars.values().copied().collect::<Vec<_>>()
    );
    assert!(saved.saved.received_at.is_empty());
    assert_eq!(state(&r, &saved, ts), PeriodState::Closed);
    assert_eq!(state(&r, &saved, ts + 120), PeriodState::Closed);
    assert_eq!(state(&r, &saved, ts + 180), PeriodState::Forming);
    assert_eq!(bar_timing(&r.key, ts).unwrap().1, ts + 60);
}
