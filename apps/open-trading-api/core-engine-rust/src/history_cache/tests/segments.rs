use super::*;
use std::sync::atomic::{AtomicU64, Ordering};
static NEXT: AtomicU64 = AtomicU64::new(0);
struct Root(String);
impl Root {
    fn new() -> Self {
        let path = std::env::temp_dir().join(format!(
            "chart-native-segments-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        std::fs::create_dir_all(&path).unwrap();
        Self(path.to_string_lossy().into_owned())
    }
}
impl Drop for Root {
    fn drop(&mut self) {
        PINS.lock()
            .unwrap()
            .active
            .retain(|(root, _), _| root != &self.0);
        PINS.lock()
            .unwrap()
            .owners
            .retain(|(root, _), _| root != &self.0);
        STATUS.lock().unwrap().remove(&self.0);
        std::fs::remove_dir_all(&self.0).unwrap();
    }
}
fn request(symbol: &str) -> Request {
    Request {
        key: Key {
            market: "us".into(),
            axis: "NAS".into(),
            symbol: symbol.into(),
            timeframe: "1m".into(),
            adjusted: false,
            session: "all".into(),
        },
        from: "2026-11-05".parse().unwrap(),
        to: "2026-11-12".parse().unwrap(),
        as_of: "2026-11-13T00:00:00Z".parse().unwrap(),
        min_bars: 1,
    }
}
fn batch(count: usize) -> provider::Batch {
    let start = crate::us_session::local_yyyymmdd_hhmmss_to_epoch("20261105", "100000");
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
#[test]
fn segment_store_keeps_received_5000_and_legacy_bytes_unchanged() {
    let root = Root::new();
    let r = request("KEEP");
    let source = batch(5000);
    let dir = Path::new(&root.0).join("history-cache");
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
    };
    let old_bytes = serde_json::to_vec(&old).unwrap();
    std::fs::write(&old_path, &old_bytes).unwrap();
    write_received(
        &root.0,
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
    let snapshot = load_native(&root.0, &r.key, false).unwrap().unwrap();
    assert_eq!(snapshot.saved.bars.len(), 5000);
    let index = read_index(&directory(&root.0, &r.key).unwrap(), &r.key)
        .unwrap()
        .unwrap();
    assert_eq!(
        index
            .parts
            .values()
            .map(
                |info| read_part(&directory(&root.0, &r.key).unwrap(), &r.key, info)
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
        load_recent(&root.0, &r.key, MAX_BARS)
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
    let read = index_at(&directory(&root.0, &r.key).unwrap());
    let before = std::fs::read(&read).unwrap();
    let stamp = std::fs::metadata(&read).unwrap().modified().unwrap();
    let _ = load_native(&root.0, &r.key, false).unwrap();
    assert_eq!(std::fs::read(&read).unwrap(), before);
    assert_eq!(
        std::fs::metadata(&read).unwrap().modified().unwrap(),
        stamp,
        "readonly observations never write LRU metadata"
    );
    let _ = load_native(&root.0, &r.key, true).unwrap();
    assert_eq!(
        load_native(&root.0, &r.key, false)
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
    write_with_limit(&root.0, &a, &received, None, u64::MAX).unwrap();
    write_with_limit(&root.0, &b, &received, None, u64::MAX).unwrap();
    let limit = scan(&root.0).unwrap().iter().map(|c| c.bytes).sum::<u64>() + 1024;
    let mut index = read_index(&directory(&root.0, &b.key).unwrap(), &b.key)
        .unwrap()
        .unwrap();
    index.last_used_at = "2020-01-01T00:00:00Z".parse().unwrap();
    atomic(
        &index_at(&directory(&root.0, &b.key).unwrap()),
        &serde_json::to_vec(&index).unwrap(),
    )
    .unwrap();
    load_native(&root.0, &a.key, true).unwrap();
    write_with_limit(&root.0, &c, &received, None, limit).unwrap();
    assert!(load_native(&root.0, &a.key, false).unwrap().is_some());
    assert!(
        load_native(&root.0, &b.key, false).unwrap().is_none(),
        "least recently used unpinned coordinate must go first"
    );
    assert!(load_native(&root.0, &c.key, false).unwrap().is_some());
    STATUS.lock().unwrap().remove(&root.0); // A new process has no usage samples yet.
    set_owner(&root.0, "view", std::slice::from_ref(&a.key)).unwrap();
    assert!(
        status(&root.0).used_bytes > 0,
        "pin registration must account for existing disk data without a new provider write"
    );
    set_owner(&root.0, "job", std::slice::from_ref(&c.key)).unwrap();
    set_owner(&root.0, "second-view", std::slice::from_ref(&b.key)).unwrap();
    write_with_limit(&root.0, &b, &received, None, limit).unwrap();
    assert!(status(&root.0).protected_overflow);
    for r in [&a, &b, &c] {
        assert!(
            load_native(&root.0, &r.key, false).unwrap().is_some(),
            "active coordinate evicted"
        );
    }
    let mut n = c.key.clone();
    n.timeframe = "3m".into();
    set_owner(&root.0, "job", &[n.clone()]).unwrap();
    assert!(protected(&root.0, &n.file_id().unwrap()));
    assert!(protected(&root.0, &native_key(&n).file_id().unwrap()));
    assert!(
        write_received(&root.0, &Request { key: n, ..c }, &received, None).is_err(),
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
    write_received(&root.0, &r, &source, None).unwrap();
    let mut older = source.clone();
    older
        .bars
        .retain(|ts, _| *ts < *source.bars.last_key_value().unwrap().0);
    older.received_at = Some(r.as_of + chrono::Duration::hours(1));
    write_received(&root.0, &r, &older, None).unwrap();
    assert_eq!(
        load_native(&root.0, &r.key, false)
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
    write_received(&root.0, &r, &source, None).unwrap();
    let mut changed = source.clone();
    changed.received_at = Some(r.as_of + chrono::Duration::minutes(1));
    for row in changed.bars.values_mut() {
        row.close = 101.5;
    }
    for row in &mut changed.observation.as_mut().unwrap().candles {
        row.close = 101.5;
    }
    let dir = directory(&root.0, &r.key).unwrap();
    let blocked = index_at(&dir).with_extension("tmp");
    std::fs::create_dir(&blocked).unwrap();
    assert!(write_received(&root.0, &r, &changed, None).is_err());
    let old = load_native(&root.0, &r.key, false).unwrap().unwrap();
    assert_eq!(
        old.saved.bars,
        source.bars.values().copied().collect::<Vec<_>>()
    );
    assert_eq!(old.observed_at, source.received_at);
    std::fs::remove_dir(blocked).unwrap();
    write_received(&root.0, &r, &changed, None).unwrap();
    let new = load_native(&root.0, &r.key, false).unwrap().unwrap();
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
    write_received(&root.0, &r, &source, None).unwrap();
    let cached = load_native(&root.0, &r.key, false).unwrap().unwrap();
    assert_eq!(cached.saved.bars[0].close, 101.0);
    assert_eq!(cached.observation.unwrap().candles[0].close, 101.0);
}
