use super::*;

#[tokio::test]
async fn per_row_clock_across_kr_minute_us_and_krx_0600_finality() {
    let root = FixtureRoot::new();
    for (market, timeframe, at, prior, newest) in [
        ("kr", "1m", "2026-10-02T01:05:30Z", "2026-10-02T01:04:00Z", "2026-10-02T01:05:00Z"),
        ("us", "1m", "2026-10-02T14:05:30Z", "2026-10-02T14:04:00Z", "2026-10-02T14:05:00Z"),
        ("us", "D", "2026-10-02T14:05:30Z", "2026-10-01T00:00:00Z", "2026-10-02T00:00:00Z"),
        ("kr", "D", "2026-10-02T20:59:59Z", "2026-10-01T00:00:00Z", "2026-10-02T00:00:00Z"),
        ("index", "D", "2026-10-02T01:05:30Z", "2026-10-01T00:00:00Z", "2026-10-02T00:00:00Z"),
    ] {
        let mut r = request(timeframe);
        if market == "us" {
            r.key.market = "us".into(); r.key.axis = "NAS".into();
            r.key.symbol = "AAPL".into(); r.key.session = "regular".into();
        } else if market == "index" { r.key.symbol = "0001".into(); }
        r.as_of = at.parse().unwrap();
        r.min_bars = 1;
        let prior = prior.parse::<DateTime<Utc>>().unwrap().timestamp();
        let newest = newest.parse::<DateTime<Utc>>().unwrap().timestamp();
        let older_receipt = r.as_of - chrono::Duration::seconds(9);
        let tail_receipt = r.as_of - chrono::Duration::seconds(3);
        let source = || Batch { bars: [(prior,candle(prior,80.)), (newest,candle(newest,100.))].into(),
            received_at: Some(older_receipt), row_received: [(prior,older_receipt),(newest,tail_receipt)].into(), ..Default::default() };
        let response = read(root.root(), &r, &mut Fixture::new(vec![Ok(source())])).await.unwrap();
        let check = |bars: &[Bar]| {
            assert_eq!(bars.iter().map(|bar| bar.bar_observed_at).collect::<Vec<_>>(),
                [Some(older_receipt), Some(tail_receipt)], "{market}/{timeframe}");
        };
        check(&response.bars);
        assert_eq!(response.bars[1].state, PeriodState::Forming);
        let stored = load(&root.path(&r.key), &r.key).unwrap().unwrap();
        let unstored_forming = timeframe == "D" && (market == "us" || market == "index");
        if unstored_forming {
            // S4a: US 일봉 미정산 봉은 응답 메모리에는 남지만 저장하지 않는다.
            // P1-6: 국장 지수 기간봉도 같은 저장 차단 대상이다.
            assert_eq!(stored.received_at.get(&newest), None);
        } else {
            assert_eq!(stored.received_at.get(&newest), Some(&tail_receipt));
        }
        let cached = read(root.root(), &r, &mut Fixture::new(vec![Err(Failure::query())])).await.unwrap();
        if unstored_forming {
            assert_eq!(cached.bars.len(), 1);
            assert_eq!(cached.bars[0].bar_observed_at, Some(older_receipt));
        } else {
            check(&cached.bars);
        }
        if market == "kr" && timeframe == "D" {
            let condition = crate::dsl::parse_condition("close > 90", crate::dsl::Logic::And).unwrap();
            let entry = |bars| {
                let (rows, _) = crate::watch_bot::history::observed_history_rows(bars, false);
                crate::strategy::evaluate_staged("005930", &rows, Some(&condition), None, None, 0).action
            };
            assert!(matches!(entry(response.bars), crate::strategy::Action::Hold));
            r.as_of += chrono::Duration::seconds(2);
            let retained = observed(&root, &r);
            assert_eq!(retained.bars[1].state, PeriodState::Forming, "time passing alone cannot settle");
            assert!(matches!(entry(retained.bars), crate::strategy::Action::Hold));
            let mut receipt = source();
            receipt.row_received.insert(newest, r.as_of);
            let confirmed = read(root.root(), &r, &mut Fixture::new(vec![Ok(receipt)])).await.unwrap();
            assert_eq!(confirmed.bars[1].state, PeriodState::Closed);
            assert!(matches!(entry(confirmed.bars), crate::strategy::Action::Buy));
        }
    }
}

#[test]
fn partial_three_minute_save_keeps_row_clock_and_reads_legacy_without_one() {
    let root = FixtureRoot::new();
    let mut r = request("3m");
    r.as_of = "2026-10-02T01:04:30Z".parse().unwrap();
    let first = "2026-10-02T01:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let current = first + 180;
    let saved = serde_json::json!({"key": r.key, "bars": [candle(first,80.),candle(current,90.)],
        "pending_before": null, "covered_from": null});
    let path = root.path(&r.key);
    std::fs::create_dir_all(path.parent().unwrap()).unwrap();
    std::fs::write(&path, serde_json::to_vec(&saved).unwrap()).unwrap();
    let old = load(&path,&r.key).unwrap().unwrap();
    assert!(old.received_at.is_empty());
    let closed = observed_bar_received(&r, old.bars[0], None).unwrap();
    assert_eq!(closed.state, PeriodState::Closed);
    let forming = observed_bar_received(&r, old.bars[1], None).unwrap();
    assert_eq!((forming.state, forming.bar_observed_at), (PeriodState::Forming, None));
    let at = r.as_of - chrono::Duration::seconds(2);
    let batch = Batch { bars: [(current,candle(current,100.)),(current+60,candle(current+60,101.))].into(),
        row_received: [(current, at - chrono::Duration::seconds(10)),(current+60,at)].into(), ..Default::default() };
    display_acquisition::persist_received(root.root(), &r, &batch, Some(r.to)).unwrap();
    let stored = load(&path,&r.key).unwrap().unwrap();
    assert_eq!(stored.received_at, [(current,at)].into());
    assert_eq!(stored.bars[0], closed.candle);
    assert_eq!(stored.bars[1].close, 101.);
    // Legacy JSON contained only the actual rows, with no fabricated dates.
}

#[tokio::test]
async fn index_year_clock_is_the_latest_receipt_of_its_own_months() {
    let mut r = request("Y");
    r.key.market = "us".into(); r.key.axis = "SPI".into();
    r.key.symbol = "SPI@SPX".into(); r.key.session = "regular".into();
    r.from = "2025-01-01".parse().unwrap(); r.to = "2026-02-28".parse().unwrap();
    r.as_of = "2026-02-15T12:00:00Z".parse().unwrap();
    let old = "2025-12-01T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let jan = "2026-01-01T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let feb = "2026-02-01T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let at = r.as_of;
    let batch = Batch { bars: [(old,candle(old,80.)),(jan,candle(jan,100.)),(feb,candle(feb,120.))].into(),
        row_received: [(old,at),(jan,at-chrono::Duration::seconds(1)),(feb,at-chrono::Duration::seconds(2))].into(), ..Default::default() };
    let response = index_year::read(&r, &mut Fixture::new(vec![Ok(batch)])).await.unwrap();
    let newest_clock = Some(at - chrono::Duration::seconds(1));
    assert_eq!(response.bars.last().unwrap().bar_observed_at, newest_clock);
    assert_eq!(response.latest_received.map(|receipt| receipt.at), newest_clock);
}

fn observed(root: &FixtureRoot, r: &Request) -> Response {
    super::super::traded_snapshot::read_for_test(
        root.root(),
        serde_json::json!({
            "key":r.key,"as_of":r.as_of,"limit":2
        }),
    )
    .unwrap()
}

#[tokio::test]
async fn failed_queries_without_received_rows_never_renew_the_value_clock() {
    let root = FixtureRoot::new();
    let r = request("D");
    let initial = full(root.root(), &r);
    let time = initial.received_at.unwrap();
    read(root.root(), &r, &mut Fixture::new(vec![Ok(initial)]))
        .await
        .unwrap();
    // Daily rows live in segments-v1; the legacy single file is never created.
    let index = Path::new(root.root())
        .join("history-cache/segments-v1")
        .join(r.key.file_id().unwrap())
        .join("index.json");
    assert!(!root.path(&r.key).exists());
    // Reads only refresh the LRU stamp; every stored value and clock stays identical.
    let stored = || {
        let mut index: serde_json::Value = serde_json::from_slice(&std::fs::read(&index).unwrap()).unwrap();
        assert!(index.as_object_mut().unwrap().remove("last_used_at").is_some());
        index
    };
    let bytes = stored();
    let id = segments::observation_id(root.root(), &r.key).unwrap();
    assert!(id.is_some());
    assert_eq!(observed(&root, &r).cache_observed_at, Some(time));
    for _ in 0..3 {
        let mut failed = Fixture::new(vec![Err(Failure {
            health: Health::QueryFailed,
            reason: "fixture_failure",
        })]);
        let result = read(root.root(), &r, &mut failed).await.unwrap();
        assert_eq!(result.health, Health::QueryFailed);
        assert_eq!(stored(), bytes);
        assert_eq!(segments::observation_id(root.root(), &r.key).unwrap(), id);
        assert!(!root.path(&r.key).exists());
        let snapshot = observed(&root, &r);
        assert_eq!(snapshot.cache_observed_at, Some(time));
        assert_eq!(snapshot.bars.last().unwrap().candle.close, 100.0);
    }
}

#[tokio::test]
async fn historical_success_preserves_latest_clock_until_the_tail_is_confirmed() {
    let root = FixtureRoot::new();
    let r = request("D");
    let initial = full(root.root(), &r);
    let first = initial.received_at.unwrap();
    read(root.root(), &r, &mut Fixture::new(vec![Ok(initial)]))
        .await
        .unwrap();
    let mut old = r.clone();
    old.from = r.from - chrono::Duration::days(3);
    old.to = old.from;
    old.as_of = r.as_of + chrono::Duration::minutes(10);
    let ts = old.from.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
    let batch = Batch {
        bars: BTreeMap::from([(ts, candle(ts, 90.0))]),
        received_at: Some(old.as_of),
        row_received: [(ts, old.as_of)].into(),
        ..Batch::default()
    };
    read(root.root(), &old, &mut Fixture::new(vec![Ok(batch)]))
        .await
        .unwrap();
    assert!(load(&root.path(&r.key), &r.key)
        .unwrap()
        .unwrap()
        .bars
        .iter()
        .any(|b| b.ts == ts && b.close == 90.0));
    assert_eq!(observed(&root, &r).cache_observed_at, Some(first));
    let mut tail = full(root.root(), &r);
    let second = r.as_of + chrono::Duration::minutes(20);
    tail.received_at = Some(second);
    tail.row_received = tail.bars.keys().map(|ts| (*ts, second)).collect();
    read(root.root(), &r, &mut Fixture::new(vec![Ok(tail)]))
        .await
        .unwrap();
    let snapshot = observed(&root, &r);
    assert_eq!(snapshot.cache_observed_at, Some(second));
    assert_eq!(snapshot.bars.last().unwrap().candle.close, 100.0);
}

#[tokio::test]
async fn received_latest_rows_keep_their_success_clock_when_refetch_fails() {
    let root = FixtureRoot::new();
    let r = request("D");
    read(
        root.root(),
        &r,
        &mut Fixture::new(vec![Ok(full(root.root(), &r))]),
    )
    .await
    .unwrap();
    let mut changed = full(root.root(), &r);
    let latest = *changed.bars.last_key_value().unwrap().0;
    changed.bars.insert(latest, candle(latest, 200.0));
    let confirmed = r.as_of + chrono::Duration::minutes(10);
    changed.received_at = Some(confirmed);
    changed.row_received = changed.bars.keys().map(|ts| (*ts, confirmed)).collect();
    let mut source = Fixture::new(vec![
        Ok(changed),
        Err(Failure {
            health: Health::QueryFailed,
            reason: "fixture_failure",
        }),
    ]);
    let failed = read(root.root(), &r, &mut source).await.unwrap();
    assert_eq!(failed.health, Health::QueryFailed);
    let snapshot = observed(&root, &r);
    assert_eq!(snapshot.bars.last().unwrap().candle.close, 200.0);
    assert_eq!(snapshot.cache_observed_at, Some(confirmed));
}
