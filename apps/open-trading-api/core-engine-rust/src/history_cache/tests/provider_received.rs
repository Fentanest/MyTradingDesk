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
        failure: Some(Failure { health: failure.health, reason: failure.reason }), ..Batch::default() };
    let replayed = read(root.root(), &narrow, &mut Fixture::new(vec![Ok(outside.clone()), Ok(outside)])).await.unwrap();
    assert_eq!(replayed.bars.iter().map(|b| b.candle.ts).collect::<Vec<_>>(), vec![last_ts]);
    assert!(!replayed.bars[0].provider_received, "an out-of-window receipt is not an observation of the returned bar");
    assert!(replayed.latest_received.is_none(), "no confirmation of the newest returned bar");

    let inside = Batch { received_at: Some(r.as_of), bars: [(last_ts, last)].into_iter().collect(), ..Batch::default() };
    let fresh = read(root.root(), &narrow, &mut Fixture::new(vec![Ok(inside.clone()), Ok(inside)])).await.unwrap();
    assert!(fresh.bars.iter().any(|b| b.candle.ts == last_ts && b.provider_received));
}

/// The confirmation of the newest returned bar is stated only when that very bar was
/// delivered, with the time of the page that carried it: an earlier bar's correction
/// is returned as received but does not confirm the newest stored bar, and a later
/// failure does not move the receipt time.
#[tokio::test]
async fn latest_received_names_the_newest_bar_only_when_it_was_delivered() {
    let root = FixtureRoot::new();
    let r = request("D");
    let all = full(root.root(), &r);
    read(root.root(), &r, &mut Fixture::new(vec![Ok(all.clone())])).await.unwrap();
    let keys: Vec<i64> = all.bars.keys().copied().collect();
    let (earlier, newest) = (keys[keys.len() - 2], keys[keys.len() - 1]);
    let failure = Failure { health: Health::QueryFailed, reason: "fixture_failure" };

    // A corrected (earlier) bar arrives, the newest is the stored one.
    let corrected = Candle { close: 101.0, ..all.bars[&earlier] };
    let batch = Batch { received_at: Some(r.as_of), bars: [(earlier, corrected)].into_iter().collect(),
        failure: Some(Failure { health: failure.health, reason: failure.reason }), ..Batch::default() };
    let out = read(root.root(), &r, &mut Fixture::new(vec![Ok(batch.clone()), Ok(batch)])).await.unwrap();
    let flags: Vec<(i64, f64, bool)> = out.bars.iter().rev().take(2).rev()
        .map(|b| (b.candle.ts, b.candle.close, b.provider_received)).collect();
    assert_eq!(flags, vec![(earlier, 101.0, true), (newest, 100.0, false)]);
    assert!(out.latest_received.is_none(), "an earlier bar's receipt must not confirm the stored newest bar");

    // The newest bar itself is received at T1; the walk fails afterwards.
    let t1: DateTime<Utc> = "2026-10-05T11:12:13Z".parse().unwrap();
    let batch = Batch { received_at: Some(t1), bars: [(newest, all.bars[&newest])].into_iter().collect(),
        failure: Some(Failure { health: failure.health, reason: failure.reason }), ..Batch::default() };
    let out = read(root.root(), &r, &mut Fixture::new(vec![Ok(batch.clone()), Ok(batch)])).await.unwrap();
    let got = out.latest_received.expect("newest bar was delivered");
    assert_eq!((got.ts, got.at), (newest, t1));
}
