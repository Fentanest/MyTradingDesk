use super::*;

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
    let bytes = std::fs::read(root.path(&r.key)).unwrap();
    assert_eq!(observed(&root, &r).cache_observed_at, Some(time));
    for _ in 0..3 {
        let mut failed = Fixture::new(vec![Err(Failure {
            health: Health::QueryFailed,
            reason: "fixture_failure",
        })]);
        let result = read(root.root(), &r, &mut failed).await.unwrap();
        assert_eq!(result.health, Health::QueryFailed);
        assert_eq!(std::fs::read(root.path(&r.key)).unwrap(), bytes);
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
