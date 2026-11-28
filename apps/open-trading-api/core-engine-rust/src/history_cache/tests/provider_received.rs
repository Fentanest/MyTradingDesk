use super::*;

/// `provider_received` marks exactly the returned bars the provider delivered in
/// this call. A failed refresh that only brought an earlier bar (outside the
/// requested window) leaves the in-window stored bar unmarked, so a consumer never
/// reads a replay of saved data as a fresh observation of that bar.
#[tokio::test]
async fn provider_received_marks_only_bars_delivered_inside_the_returned_window() {
    let root = FixtureRoot::new();
    let r = request("D");
    let all = full(root.root(), &r);
    read(root.root(), &r, &mut Fixture::new(vec![Ok(all.clone())])).await.unwrap();
    let (&first_ts, &first) = all.bars.first_key_value().unwrap();
    let (&last_ts, &last) = all.bars.last_key_value().unwrap();
    let mut narrow = r.clone();
    narrow.from = provider::bar_date(&narrow.key, last_ts).unwrap();
    narrow.to = narrow.from;

    let failure = Failure { health: Health::QueryFailed, reason: "fixture_failure" };
    let outside = Batch { received_at: Some(r.as_of), bars: [(first_ts, first)].into_iter().collect(),
        failure: Some(failure), ..Batch::default() };
    let replayed = read(root.root(), &narrow, &mut Fixture::new(vec![Ok(outside.clone()), Ok(outside)])).await.unwrap();
    assert_eq!(replayed.bars.iter().map(|b| b.candle.ts).collect::<Vec<_>>(), vec![last_ts]);
    assert!(!replayed.bars[0].provider_received, "an out-of-window receipt is not an observation of the returned bar");

    let inside = Batch { received_at: Some(r.as_of), bars: [(last_ts, last)].into_iter().collect(), ..Batch::default() };
    let fresh = read(root.root(), &narrow, &mut Fixture::new(vec![Ok(inside.clone()), Ok(inside)])).await.unwrap();
    assert!(fresh.bars.iter().any(|b| b.candle.ts == last_ts && b.provider_received));
}
