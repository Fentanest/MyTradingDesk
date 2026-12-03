use super::*;

#[tokio::test]
async fn kr_daily_rollback_requires_a_post_boundary_provider_receipt_on_every_axis() {
    for axis in ["J", "NX", "UN"] {
        let root = FixtureRoot::new();
        let mut r = request("D");
        r.key.axis = axis.into();
        r.key.session = axis.into();
        r.from = "2026-11-11".parse().unwrap();
        r.to = "2026-11-12".parse().unwrap();
        r.min_bars = 1;
        let ts = "2026-11-12T00:00:00Z"
            .parse::<DateTime<Utc>>()
            .unwrap()
            .timestamp();
        let prior = candle(ts - 86400, 206000.);
        let mut previous = None;
        for (at, close, want) in [
            ("2026-11-12T12:34:00Z", 206500., PeriodState::Forming),
            ("2026-11-12T17:33:00Z", 206500., PeriodState::Forming),
            ("2026-11-12T20:38:03Z", 208000., PeriodState::Forming),
            ("2026-11-12T21:00:00Z", 208000., PeriodState::Closed),
        ] {
            r.as_of = at.parse().unwrap();
            let row = candle(ts, close);
            let batch = Batch {
                bars: [(prior.ts, prior), (ts, row)].into(),
                received_at: Some(r.as_of),
                row_received: [(prior.ts, r.as_of), (ts, r.as_of)].into(),
                ..Batch::default()
            };
            let mut p = Fixture::new(vec![Ok(batch)]);
            let response = read(root.root(), &r, &mut p).await.unwrap();
            assert_eq!(response.bars.last().unwrap().state, want, "{axis} {at}");
            assert_eq!(response.bars.last().unwrap().candle.close, close);
            assert_eq!(response.bars.last().unwrap().settlement_at, ts + 21 * 3600);
            assert_eq!(
                response.last_required_closed_ts,
                Some(if want == PeriodState::Closed {
                    ts
                } else {
                    prior.ts
                })
            );
            // Watch-bot and preview use this shared entry check and Closed selection.
            crate::watch_bot::history::entry_health(&response).unwrap();
            assert_eq!(
                response
                    .bars
                    .iter()
                    .filter(|b| b.state == PeriodState::Closed)
                    .map(|b| b.candle.ts)
                    .collect::<Vec<_>>(),
                if want == PeriodState::Closed {
                    vec![prior.ts, ts]
                } else {
                    vec![prior.ts]
                }
            );
            previous = Some(response);
        }
        assert_eq!(previous.unwrap().bars.last().unwrap().candle.close, 208000.);
        // Replaying a pre-rollback snapshot at 07:00 cannot manufacture finality.
        let mut stored = load(&root.path(&r.key), &r.key).unwrap().unwrap();
        // Segment rows outrank a legacy file: start from a legacy-only state.
        discard(&root.path(&r.key)).unwrap();
        *stored.bars.last_mut().unwrap() = candle(ts, 206500.);
        stored
            .received_at
            .insert(ts, "2026-11-12T17:33:00Z".parse().unwrap());
        save(
            root.path(&r.key).parent().unwrap(),
            &root.path(&r.key),
            &stored,
        )
        .unwrap();
        r.as_of = "2026-11-12T22:00:00Z".parse().unwrap();
        let retained = traded_snapshot::read_for_test(
            root.root(),
            serde_json::json!({"key":r.key,"as_of":r.as_of,"limit":2}),
        )
        .unwrap();
        assert_eq!(retained.bars.last().unwrap().state, PeriodState::Forming);
        assert!(!retained.bars.last().unwrap().current_bar);
        stored.received_at.clear(); // Legacy snapshots: mtime is no receipt.
        save(
            root.path(&r.key).parent().unwrap(),
            &root.path(&r.key),
            &stored,
        )
        .unwrap();
        let retained = traded_snapshot::read_for_test(
            root.root(),
            serde_json::json!({"key":r.key,"as_of":r.as_of,"limit":2}),
        )
        .unwrap();
        assert!(retained
            .bars
            .iter()
            .all(|b| b.state == PeriodState::Forming));
        // A narrow display read upgrades the receipt-less saved span as well.
        // Otherwise the older rows would remain unusable behind the two anchors.
        r.from = r.to;
        let batch = Batch {
            bars: [(prior.ts, prior), (ts, candle(ts, 208000.))].into(),
            received_at: Some(r.as_of),
            row_received: [(prior.ts, r.as_of), (ts, r.as_of)].into(),
            ..Batch::default()
        };
        let mut provider = Fixture::new(vec![Ok(batch)]);
        let upgraded = read(root.root(), &r, &mut provider).await.unwrap();
        assert_eq!(
            provider.requests[0].from,
            "2026-11-11".parse::<NaiveDate>().unwrap()
        );
        assert_eq!(upgraded.bars.len(), 1);
        assert_eq!(upgraded.bars[0].state, PeriodState::Closed);
        let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
        assert!(saved.received_at.contains_key(&prior.ts));
    }
}

#[test]
fn kr_period_end_and_friday_finality_use_calendar_days_and_row_receipts() {
    for (tf, label, boundary) in [
        ("D", "2026-11-13T00:00:00Z", "2026-11-13T21:00:00Z"),
        ("W", "2026-11-13T00:00:00Z", "2026-11-15T21:00:00Z"),
        ("M", "2026-11-30T00:00:00Z", "2026-11-30T21:00:00Z"),
        ("Y", "2026-12-31T00:00:00Z", "2026-12-31T21:00:00Z"),
    ] {
        let mut r = request(tf);
        r.as_of = boundary.parse().unwrap();
        let c = candle(label.parse::<DateTime<Utc>>().unwrap().timestamp(), 100.);
        assert_eq!(bar_timing(&r.key, c.ts).unwrap().1, r.as_of.timestamp());
        assert_eq!(
            observed_bar_received(&r, c, Some(r.as_of - chrono::Duration::seconds(1)))
                .unwrap()
                .state,
            PeriodState::Forming
        );
        assert_eq!(
            observed_bar_received(&r, c, Some(r.as_of)).unwrap().state,
            PeriodState::Closed
        );
    }
}
