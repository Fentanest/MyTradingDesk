use super::*;
use axum::{extract::Query, routing::get, Router};
use serde_json::json;
use std::{collections::HashMap, sync::Mutex};

const DAY: &str = "20261002";

fn input(start: &str, end: &str) -> after_window::WindowInput {
    let mut r = request("30m");
    r.key.adjusted = false;
    r.from = NaiveDate::from_ymd_opt(2026, 10, 2).unwrap();
    r.to = r.from;
    r.as_of = "2026-10-02T11:30:00Z".parse().unwrap(); // 20:30 KST
    serde_json::from_value(json!({"key":r.key,"from":r.from,"to":r.to,"as_of":r.as_of,"min_bars":1,
        "window_start":start,"window_end":end})).unwrap()
}
fn kst(hms: &str) -> i64 {
    chrono_tz::Asia::Seoul
        .from_local_datetime(&NaiveDate::from_ymd_opt(2026, 10, 2).unwrap()
            .and_time(chrono::NaiveTime::parse_from_str(hms, "%H%M%S").unwrap()))
        .single().unwrap().timestamp()
}
fn hms(ts: i64) -> String {
    DateTime::from_timestamp(ts, 0).unwrap().with_timezone(&chrono_tz::Asia::Seoul).format("%H%M%S").to_string()
}
/// Dense minutes through 19:59, 120 rows per page, newest first, like the KIS TR.
async fn gateway(first: &str) -> (String, Arc<Mutex<Vec<String>>>, tokio::task::JoinHandle<()>) {
    let seen = Arc::new(Mutex::new(vec![]));
    let log = seen.clone();
    let first = kst(first);
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        move |Query(q): Query<HashMap<String, String>>| {
            log.lock().unwrap().push(q["time"].clone());
            let cursor = kst(&q["time"]);
            let minutes: Vec<i64> = (first..kst("200000")).step_by(60).collect();
            let rows: Vec<_> = minutes.into_iter().rev()
                .filter(|ts| *ts <= cursor).take(120)
                .map(|ts| json!({"stck_bsop_date":DAY,"stck_cntg_hour":hms(ts),"stck_oprc":100,"stck_hgpr":101,
                    "stck_lwpr":99,"stck_prpr":100,"cntg_vol":10})).collect();
            async move { Json(json!({"rt_cd":"0","output2":rows})) }
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    (base, seen, tokio::spawn(async move { axum::serve(listener, app).await.unwrap() }))
}
fn provider(base: &str) -> BrokerProvider {
    BrokerProvider { http: provider::PAGE_HTTP.clone(), gateway: base.into(), coordinator: None, deadline: None }
}

// The window needs only its own pages, never the whole 09:00-20:00 day.
#[tokio::test]
async fn window_reads_only_the_time_window_pages() {
    let root = FixtureRoot::new();
    let (base, seen, server) = gateway("090000").await;
    let out = after_window::read(root.root(), &input("153000", "200000"), &provider(&base)).await.unwrap();
    assert!(out.verified && out.health == Health::Healthy, "{:?}", out.reason);
    // 15:30..19:59 = 270 minutes = 3 pages of 120; a full day (660 minutes) is 6.
    assert_eq!(out.provider_calls, 3);
    let times = seen.lock().unwrap().clone();
    assert_eq!(times[0], "200000");
    assert!(times.iter().all(|t| t.as_str() >= "153000"), "paged below the window: {times:?}");
    let starts: Vec<_> = out.bars.iter().map(|b| hms(b.candle.ts)).collect();
    assert_eq!(starts.first().map(String::as_str), Some("153000"));
    assert_eq!(starts.last().map(String::as_str), Some("193000"));
    assert_eq!(starts.len(), 9);
    server.abort();
}

#[tokio::test]
async fn window_incomplete_walk_keeps_bars_without_verifying() {
    let root = FixtureRoot::new();
    let (base, seen, server) = gateway("180000").await;
    let out = after_window::read(root.root(), &input("153000", "200000"), &provider(&base)).await.unwrap();
    server.abort();
    assert_eq!(*seen.lock().unwrap(), ["200000", "175959"]);
    assert_eq!((out.health, out.verified, out.reason.as_deref()), (Health::Unverified, false, Some("window_rows_incomplete")));
    assert!(out.block_new_buy && out.block_additional_entry);
    assert!(out.window_observation.is_none());
    let expected: Vec<_> = ["180000", "183000", "190000", "193000"].into_iter()
        .map(|start| Candle::new(kst(start), 100.0, 101.0, 99.0, 100.0, 300.0)).collect();
    assert_eq!(out.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), expected);
}

#[tokio::test]
async fn window_reacquires_a_legacy_incomplete_observation() {
    let root = FixtureRoot::new();
    let input = input("153000", "200000");
    let key = Key { timeframe: "1m".into(), ..input.key.clone() };
    let (lo, hi) = (kst("153000"), kst("200000"));
    let only_row = candle(kst("180000"), 555.0);
    let path = root.path(&key);
    save(path.parent().unwrap(), &path, &Saved {
        key: key.clone(), bars: vec![candle(lo - 60, 555.0), only_row, candle(hi, 555.0)],
        pending_before: None, covered_from: None, first_supplied_ts: None,
        krx_finality_version: 0, received_at: BTreeMap::new(),
    }).unwrap();
    let prior = window_observation::publish(root.root(), window_observation::Frame {
        scope: window_observation::Scope { key, day: input.from, lo, hi, until: hi },
        rows: vec![only_row], covered: false,
    }, None, None).unwrap();

    let (base, _, server) = gateway("090000").await;
    let out = after_window::read(root.root(), &input, &provider(&base)).await.unwrap();
    server.abort();
    assert_eq!(out.provider_calls, 3);
    assert_eq!(out.health, Health::Healthy);
    assert!(out.verified);
    let adopted = out.window_observation.unwrap();
    assert_eq!(adopted.lineage, prior.lineage);
    assert_eq!(adopted.counter, "2");
}

// A stored 1m series of the same axis that provably covers the window is used
// and no provider page is requested; a stored series that does not cover it is not.
#[tokio::test]
async fn window_uses_covering_stored_minutes_first() {
    let root = FixtureRoot::new();
    let (base, seen, server) = gateway("090000").await;
    let input = input("153000", "200000");
    let key_1m = Key { timeframe: "1m".into(), ..input.key.clone() };
    let path = root.path(&key_1m);
    let dir = path.parent().unwrap().to_path_buf();
    std::fs::create_dir_all(&dir).unwrap();
    let stored = |first: &str| Saved {
        key: key_1m.clone(),
        bars: (kst(first)..=kst("200000")).step_by(60).map(|ts| Candle::new(ts, 555.0, 556.0, 554.0, 555.0, 7.0)).collect(),
        pending_before: None, covered_from: None, first_supplied_ts: None, krx_finality_version: 0, received_at: BTreeMap::new(),
    };
    save(&dir, &path, &stored("150000")).unwrap();
    let mut rows = (kst("150000")..kst("200000")).step_by(60).map(|ts|json!({
        "stck_bsop_date":DAY,"stck_cntg_hour":hms(ts),"stck_oprc":555,"stck_hgpr":556,
        "stck_lwpr":554,"stck_prpr":555,"cntg_vol":7})).collect::<Vec<_>>();
    rows.reverse();
    let (fresh, _, fresh_server) = fixed_gateway(json!(rows)).await;
    let observed = after_window::read(root.root(), &input, &provider(&fresh)).await.unwrap();
    assert!(observed.verified && observed.provider_calls > 0);
    fresh_server.abort();
    let out = after_window::read(root.root(), &input, &provider(&base)).await.unwrap();
    assert_eq!(out.provider_calls, 0);
    assert_eq!(serde_json::to_value(&out.window_observation).unwrap(),serde_json::to_value(&observed.window_observation).unwrap());
    assert!(seen.lock().unwrap().is_empty());
    assert!(out.bars.len() == 9 && out.bars.iter().all(|b| b.candle.close == 555.0), "stored minutes not used");
    // Starts after the window start: not proof of coverage, so the provider is asked.
    save(&dir, &path, &stored("160000")).unwrap();
    let out = after_window::read(root.root(), &input, &provider(&base)).await.unwrap();
    assert!(out.provider_calls > 0 && out.bars.iter().all(|b| b.candle.close == 100.0));
    server.abort();
}

// The stored series keeps only the newest rows while first_supplied_ts remembers the
// first row ever seen. A first-seen time before the window with NO stored rows in it
// must not count as coverage, and "no rows" is never a verified empty window.
#[tokio::test]
async fn window_does_not_trust_first_supplied_ts_over_stored_rows() {
    let root = FixtureRoot::new();
    let (base, seen, server) = gateway("090000").await;
    let input = input("153000", "200000");
    let key_1m = Key { timeframe: "1m".into(), ..input.key.clone() };
    let path = root.path(&key_1m);
    let dir = path.parent().unwrap().to_path_buf();
    std::fs::create_dir_all(&dir).unwrap();
    // Newest rows are from a later day; the requested day was trimmed away.
    let later = kst("090000") + 3 * 86_400;
    let saved = Saved {
        key: key_1m.clone(),
        bars: (later..later + 3600).step_by(60).map(|ts| Candle::new(ts, 555.0, 556.0, 554.0, 555.0, 7.0)).collect(),
        pending_before: None, covered_from: None,
        first_supplied_ts: Some(kst("090000") - 86_400), krx_finality_version: 0, received_at: BTreeMap::new(),
    };
    save(&dir, &path, &saved).unwrap();
    let out = after_window::read(root.root(), &input, &provider(&base)).await.unwrap();
    assert!(out.provider_calls > 0 && !seen.lock().unwrap().is_empty(), "trimmed-away day was not queried");
    assert_eq!(out.bars.len(), 9);
    server.abort();
    // Provider returns nothing: not verified.
    let dead = provider("http://127.0.0.1:9");
    let out = after_window::read(root.root(), &input, &dead).await.unwrap();
    assert!(!out.verified);
}

// Trimming can cut the stored series in the middle of the window: rows exist from 17:00
// on but 15:30-17:00 is gone, while first_supplied_ts still says "seen since long ago".
#[tokio::test]
async fn window_partly_trimmed_from_storage_is_requeried() {
    let root = FixtureRoot::new();
    let (base, seen, server) = gateway("090000").await;
    let input = input("153000", "200000");
    let key_1m = Key { timeframe: "1m".into(), ..input.key.clone() };
    let path = root.path(&key_1m);
    let dir = path.parent().unwrap().to_path_buf();
    std::fs::create_dir_all(&dir).unwrap();
    let saved = Saved {
        key: key_1m.clone(),
        bars: (kst("170000")..=kst("200000") + 86_400).step_by(60).map(|ts| Candle::new(ts, 555.0, 556.0, 554.0, 555.0, 7.0)).collect(),
        pending_before: None, covered_from: None,
        first_supplied_ts: Some(kst("090000") - 5 * 86_400), krx_finality_version: 0, received_at: BTreeMap::new(),
    };
    save(&dir, &path, &saved).unwrap();
    let out = after_window::read(root.root(), &input, &provider(&base)).await.unwrap();
    assert!(out.provider_calls > 0 && !seen.lock().unwrap().is_empty(), "partly trimmed window was trusted");
    assert!(out.bars.iter().all(|b| b.candle.close == 100.0) && out.bars.len() == 9);
    server.abort();
}

/// A gateway whose successful (rt_cd=0) answer is `rows` for any cursor.
async fn fixed_gateway(rows: serde_json::Value) -> (String, Arc<Mutex<usize>>, tokio::task::JoinHandle<()>) {
    let calls = Arc::new(Mutex::new(0usize));
    let log = calls.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(move || {
        *log.lock().unwrap() += 1;
        let rows = rows.clone();
        async move { Json(json!({"rt_cd":"0","output2":rows})) }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    (base, calls, tokio::spawn(async move { axum::serve(listener, app).await.unwrap() }))
}

// R3-G4E: a successful walk that reached the 15:29 row (below the window start) with no
// row in 15:30-20:00 is a verified no-trade window once it has closed, "no trade so far"
// while it is open, and an answer without coverage stays "not provided". No bar is made.
#[tokio::test]
async fn window_successful_walk_without_rows_is_no_trade_not_unprovided() {
    let root = FixtureRoot::new();
    let row_1529 = json!([{"stck_bsop_date":DAY,"stck_cntg_hour":"152900","stck_oprc":100,"stck_hgpr":101,
        "stck_lwpr":99,"stck_prpr":100,"cntg_vol":10}]);
    let (base, calls, server) = fixed_gateway(row_1529).await;
    let closed = after_window::read(root.root(), &input("153000", "200000"), &provider(&base)).await.unwrap();
    assert_eq!((closed.health, closed.verified, closed.bars.len(), closed.provider_calls), (Health::NoTrade, true, 0, 1), "{:?}", closed.reason);
    assert_eq!(closed.reason.as_deref(), Some("window_no_trade"));
    let mut open = input("153000", "200000");
    open.as_of = "2026-10-02T09:00:00Z".parse().unwrap(); // 18:00 KST, window still open
    let open = after_window::read(root.root(), &open, &provider(&base)).await.unwrap();
    assert_eq!((open.health, open.verified, open.bars.len()), (Health::NoTrade, false, 0));
    assert_eq!(open.reason.as_deref(), Some("window_no_trade_so_far"));
    assert_eq!(*calls.lock().unwrap(), 2);
    server.abort();
    // A successful answer with no row at all proves nothing about the window.
    let (base, _, server) = fixed_gateway(json!([])).await;
    let none = after_window::read(root.root(), &input("153000", "200000"), &provider(&base)).await.unwrap();
    assert_eq!((none.health, none.verified), (Health::ProviderNotProvided, false));
    server.abort();
}

// WTS #104: before the window opens (08:30~15:29 KST) no trade can exist in it
// yet, so the core answers "no trade so far" and does NOT call the provider. The
// window itself (>= 15:30 KST) keeps R3-G4E: an unproven empty answer stays
// "not provided" (the provider is still walked).
#[tokio::test]
async fn pre_window_open_is_no_trade_so_far_without_a_provider_call() {
    let root = FixtureRoot::new();
    let day = NaiveDate::from_ymd_opt(2026, 12, 7).unwrap();
    let at = |hms: &str| chrono_tz::Asia::Seoul
        .from_local_datetime(&day.and_time(chrono::NaiveTime::parse_from_str(hms, "%H%M%S").unwrap()))
        .single().unwrap().with_timezone(&chrono::Utc);
    let window = || {
        let mut key = request("30m").key;
        key.adjusted = false;
        after_window::WindowInput { key, from: day, to: day, as_of: at("083000"), min_bars: 1,
            window_start: "153000".into(), window_end: "200000".into() }
    };
    // A successful provider answer with no rows: only the unstarted window may skip it.
    let (base, calls, server) = fixed_gateway(json!([])).await;
    let provider = provider(&base);
    for hms in ["083000", "084500", "085959", "090500", "152959"] {
        let mut input = window();
        input.as_of = at(hms);
        let out = after_window::read(root.root(), &input, &provider).await.unwrap();
        assert_eq!((out.health, out.verified, out.reason.as_deref()), (Health::NoTrade, false, Some("window_no_trade_so_far")), "{hms}");
        assert_eq!(out.provider_calls, 0, "provider walked before the window opened at {hms}");
        assert!(out.window_observation.is_none(), "{hms}");
        assert!(out.bars.is_empty(), "{hms}");
        assert_eq!(out.source, "KIS", "{hms}");
        assert_eq!(out.key.symbol, input.key.symbol, "{hms}");
        assert_eq!(out.as_of, input.as_of, "{hms}");
    }
    assert_eq!(*calls.lock().unwrap(), 0, "no provider call may leave the core before the window");
    // From the window start on, an empty provider answer is still NOT "no trade".
    for hms in ["153000", "160500", "203000"] {
        let mut input = window();
        input.as_of = at(hms);
        let out = after_window::read(root.root(), &input, &provider).await.unwrap();
        assert!(out.provider_calls > 0, "provider not walked inside the window at {hms}");
        assert_eq!((out.health, out.verified), (Health::ProviderNotProvided, false), "{hms}");
        assert_eq!(out.reason.as_deref(), Some("window_rows_not_provided"), "{hms}");
    }
    server.abort();
}

// An in-window row whose prices cannot be read is a failure of that window: it is
// not verified (and not "no trade"), the reason is in the response, and the rows
// that were read are still returned, not thrown away.
#[tokio::test]
async fn window_with_an_unreadable_row_is_not_verified_and_keeps_read_rows() {
    let root = FixtureRoot::new();
    let row = |hour: &str, open: serde_json::Value| json!({"stck_bsop_date":DAY,"stck_cntg_hour":hour,
        "stck_oprc":open,"stck_hgpr":101,"stck_lwpr":99,"stck_prpr":100,"cntg_vol":10});
    let (base, _, server) = fixed_gateway(json!([row("173000", json!(100)), row("170000", json!("x")), row("152900", json!(100))])).await;
    let out = after_window::read(root.root(), &input("153000", "200000"), &provider(&base)).await.unwrap();
    assert_eq!((out.health, out.verified, out.reason.as_deref()), (Health::Unverified, false, Some("window_rows_unparsed")));
    assert_eq!(out.bars.iter().map(|b| hms(b.candle.ts)).collect::<Vec<_>>(), vec!["173000"]);
    // Nothing readable in the window: still the parse failure, not "no trade".
    let (base, _, server2) = fixed_gateway(json!([row("170000", json!("x")), row("152900", json!(100))])).await;
    let none = after_window::read(root.root(), &input("153000", "200000"), &provider(&base)).await.unwrap();
    assert_eq!((none.health, none.verified, none.reason.as_deref(), none.bars.len()), (Health::Unverified, false, Some("window_rows_unparsed"), 0));
    server.abort();
    server2.abort();
}

// R4-G4-COORD: a non-blank row whose date or time cannot be read is damaged, not padding.
// Its position is unknown, so the window is not verified (neither data nor no-trade) and
// the reason is in the response; an all-blank padding row is still ignored.
#[tokio::test]
async fn window_with_a_damaged_coordinate_row_is_not_verified() {
    let root = FixtureRoot::new();
    let row = |date: &str, hour: &str| json!({"stck_bsop_date":date,"stck_cntg_hour":hour,
        "stck_oprc":100,"stck_hgpr":101,"stck_lwpr":99,"stck_prpr":100,"cntg_vol":10});
    let blank = json!({"stck_bsop_date":"","stck_cntg_hour":"","stck_oprc":"","stck_hgpr":"","stck_lwpr":"","stck_prpr":"","cntg_vol":""});
    for (case, rows) in [
        ("bad time", json!([row(DAY, "173000"), row(DAY, "17xx00"), row(DAY, "152900")])),
        ("bad date", json!([row("20261x02", "170000"), row(DAY, "152900")])),
    ] {
        let (base, _, server) = fixed_gateway(rows).await;
        let out = after_window::read(root.root(), &input("153000", "200000"), &provider(&base)).await.unwrap();
        assert_eq!((out.health, out.verified, out.reason.as_deref()), (Health::Unverified, false, Some("window_rows_unparsed")), "{case}");
        server.abort();
    }
    let (base, _, server) = fixed_gateway(json!([blank, row(DAY, "152900")])).await;
    let padded = after_window::read(root.root(), &input("153000", "200000"), &provider(&base)).await.unwrap();
    assert_eq!((padded.health, padded.verified), (Health::NoTrade, true), "blank padding is not damage");
    server.abort();
}

// N22/D4: freeze the ordinary owned acquisition after receiving its old batch,
// before it can return to read_owned and commit. The window uses the actual KIS
// decoder against a fake gateway, and deliberately bypasses that owner in base.
#[tokio::test]
async fn n22_late_native_response_must_not_replace_a_newer_window() {
    struct Held {
        batch: Option<Batch>,
        received: Arc<tokio::sync::Notify>,
        release: Arc<tokio::sync::Notify>,
    }
    impl Provider for Held {
        async fn fetch(&mut self, _: &Request, calls: &mut usize) -> std::result::Result<Batch, Failure> {
            *calls += 1;
            let batch = self.batch.take().unwrap(); // old payload already received
            self.received.notify_one();
            self.release.notified().await;
            Ok(batch)
        }
    }
    let root = FixtureRoot::new();
    let input = input("160000", "200000");
    let native = Key { timeframe: "1m".into(), ..input.key.clone() };
    let old = |h, price| Candle::new(kst(h), price, price, price, price, 10.);
    let source = Batch {
        bars: [old("155900",100.), old("160000",100.), old("170000",150.), old("200000",100.)].into_iter().map(|c|(c.ts,c)).collect(),
        received_at: Some("2026-10-02T11:00:00Z".parse().unwrap()),
        ..Default::default()
    };
    let received = Arc::new(tokio::sync::Notify::new());
    let release = Arc::new(tokio::sync::Notify::new());
    let mut held = Held { batch: Some(source), received:received.clone(), release:release.clone() };
    let ordinary_root = root.root().to_owned();
    let ordinary_request = Request { key:native, from:input.from,to:input.to,as_of:input.as_of,min_bars:1 };
    let ordinary = tokio::spawn(async move { read(&ordinary_root,&ordinary_request,&mut held).await.unwrap() });
    received.notified().await;
    let wire = |hour, price| json!({"stck_bsop_date":DAY,"stck_cntg_hour":hour,"stck_oprc":price,"stck_hgpr":price,"stck_lwpr":price,"stck_prpr":price,"cntg_vol":10});
    let (base,calls,server) = fixed_gateway(json!([wire("170000",180),wire("160000",100),wire("155900",100)])).await;
    let broker = provider(&base);
    let window = after_window::read(root.root(),&input,&broker);
    tokio::pin!(window);
    // One explicit poll queues the window behind the held native owner. No sleep.
    assert!(futures::poll!(window.as_mut()).is_pending());
    release.notify_one();
    ordinary.await.unwrap();
    let first = window.await.unwrap();
    assert_eq!(first.bars.last().unwrap().candle.close,180.);
    let second = after_window::read(root.root(),&input,&provider(&base)).await.unwrap();
    println!("N22_REPRO first={} calls={} second={} calls={} physical_calls={}",first.bars.last().unwrap().candle.close,first.provider_calls,second.bars.last().unwrap().candle.close,second.provider_calls,*calls.lock().unwrap());
    server.abort();
    assert_eq!(second.bars.last().unwrap().candle.close,180.,"a pre-existing acquisition overwrote the newer published window");
    assert_eq!((first.provider_calls,second.provider_calls),(1,0));
    assert_eq!(serde_json::to_value(&first.window_observation).unwrap(),serde_json::to_value(&second.window_observation).unwrap());
}

#[tokio::test]
async fn n22_restart_child() {
    let Ok(root) = std::env::var("N22_CHILD_ROOT") else { return; };
    let gateway = std::env::var("N22_CHILD_GATEWAY").unwrap();
    let out = after_window::read(&root,&input("160000","200000"),&provider(&gateway)).await.unwrap();
    println!("N22_CHILD {}",serde_json::to_string(&out).unwrap());
}

#[tokio::test]
async fn n22_whole_contributors_and_process_restart_preserve_observation() {
    let root = FixtureRoot::new();
    let input = input("160000","200000");
    let native = Key {timeframe:"1m".into(),..input.key.clone()};
    let native_request = Request {key:native.clone(),from:input.from,to:input.to,as_of:input.as_of,min_bars:1};
    let c=|h,price| Candle::new(kst(h),price,price,price,price,10.);
    let old = Batch {bars:[c("155900",100.),c("160000",100.),c("170000",150.),c("200000",100.)].into_iter().map(|c|(c.ts,c)).collect(),..Default::default()};
    segments::write_received(root.root(),&native_request,&old,None).unwrap();
    let wire=|h,p|json!({"stck_bsop_date":DAY,"stck_cntg_hour":h,"stck_oprc":p,"stck_hgpr":p,"stck_lwpr":p,"stck_prpr":p,"cntg_vol":10});
    let (base,calls,server)=fixed_gateway(json!([wire("170000",180),wire("160000",100),wire("155900",100)])).await;
    let first=after_window::read(root.root(),&input,&provider(&base)).await.unwrap();
    assert_eq!(first.bars.last().unwrap().candle.close,180.);
    // Astra's max(n) counterexample: an earlier row is newly observed (same100),
    // but the stored closing contributor is still the old150. Even an ABA of
    // all prices must not make that mixed native frame a new window observation.
    let partial=Batch {bars:[(kst("160000"),c("160000",100.))].into(),..Default::default()};
    segments::write_received(root.root(),&native_request,&partial,None).unwrap();
    let second=after_window::read(root.root(),&input,&provider(&base)).await.unwrap();
    assert_eq!(second.provider_calls,1,"a changed native acquisition needs a whole-window observation");
    assert_eq!(second.bars.last().unwrap().candle.close,180.);
    let a=first.window_observation.as_ref().unwrap();let b=second.window_observation.as_ref().unwrap();
    assert_eq!(a.lineage,b.lineage);assert!(b.counter.parse::<u64>().unwrap()>a.counter.parse::<u64>().unwrap());
    assert_eq!(*calls.lock().unwrap(),2);
    let output=tokio::process::Command::new(std::env::current_exe().unwrap())
        .args(["--exact","history_cache::tests::after_window_read::n22_restart_child","--nocapture"])
        .env("N22_CHILD_ROOT",root.root()).env("N22_CHILD_GATEWAY",&base).output().await.unwrap();
    assert!(output.status.success(),"{}",String::from_utf8_lossy(&output.stderr));
    let text=String::from_utf8(output.stdout).unwrap();
    let line=text.lines().find_map(|l|l.strip_prefix("N22_CHILD ")).unwrap();
    let child:serde_json::Value=serde_json::from_str(line).unwrap();
    assert_eq!(child["window_observation"],serde_json::to_value(b).unwrap());
    assert_eq!(child["provider_calls"],0);assert_eq!(child["bars"].as_array().unwrap().last().unwrap()["candle"]["close"],180.);
    assert_eq!(*calls.lock().unwrap(),2,"restart replays the same certified observation");
    // Corrupt publication metadata must fail, never reset a counter/lineage.
    let path=window_observation::path(root.root(),&native).unwrap();
    let good=std::fs::read(&path).unwrap();std::fs::write(&path,b"{broken").unwrap();
    assert!(after_window::read(root.root(),&input,&provider(&base)).await.unwrap_err().is::<window_observation::Unavailable>());
    std::fs::write(&path,good).unwrap();
    // An absent store is a NEW incomparable lineage, not a newer boot rank.
    std::fs::remove_file(path).unwrap();
    let new=after_window::read(root.root(),&input,&provider(&base)).await.unwrap();
    assert_ne!(new.window_observation.as_ref().unwrap().lineage,b.lineage);
    assert_eq!(new.window_observation.as_ref().unwrap().counter,"1");
    server.abort();
}

// U9's after-hours 1m display read is background work: every page carries
// X-MTD-History-Class=background. Foreground KIS reads never carry it.
#[tokio::test]
async fn window_pages_mark_background_class_only() {
    use axum::http::HeaderMap;

    let seen: Arc<Mutex<Vec<Option<String>>>> = Arc::new(Mutex::new(vec![]));
    let log = seen.clone();
    let app = Router::new().route(
        "/internal/candle-ingestion/history-cache/:symbol",
        get(move |headers: HeaderMap| {
            log.lock().unwrap().push(
                headers
                    .get("x-mtd-history-class")
                    .and_then(|value| value.to_str().ok())
                    .map(str::to_string),
            );
            async move { Json(json!({"rt_cd":"0","output2":[]})) }
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });

    let window = after_window::read(FixtureRoot::new().root(), &input("153000", "200000"), &provider(&base))
        .await
        .unwrap();
    assert!(window.provider_calls > 0);
    let backgrounds = seen.lock().unwrap().clone();
    assert!(!backgrounds.is_empty(), "window made no provider page");
    assert!(
        backgrounds.iter().all(|class| class.as_deref() == Some("background")),
        "window pages were not background: {backgrounds:?}"
    );

    seen.lock().unwrap().clear();
    let foreground = FixtureRoot::new();
    let mut foreground_provider = provider(&base);
    let mut calls = 0;
    let _ = foreground_provider.fetch(&request("1m"), &mut calls).await;
    assert!(calls > 0, "foreground read made no provider page");
    let foreground_headers = seen.lock().unwrap().clone();
    assert!(
        foreground_headers.iter().all(Option::is_none),
        "foreground read carried a background class: {foreground_headers:?}"
    );
    assert!(!foreground.root().is_empty());
    server.abort();
}

// Regular-close lookup: one transient KIS 503 is retried once and the single
// closing-auction minute becomes one 30m bar without publishing an observation.
#[tokio::test]
async fn regular_close_window_retries_one_503_and_skips_observation() {
    let root = FixtureRoot::new();
    let calls = Arc::new(Mutex::new(0usize));
    let log = calls.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(move || {
        let n = {
            let mut c = log.lock().unwrap();
            *c += 1;
            *c
        };
        async move {
            if n == 1 {
                return (axum::http::StatusCode::SERVICE_UNAVAILABLE, Json(json!({})));
            }
            let rows = json!([{"stck_bsop_date":DAY,"stck_cntg_hour":"153000","stck_oprc":200000,
                "stck_hgpr":200000,"stck_lwpr":200000,"stck_prpr":200000,"cntg_vol":10}]);
            (axum::http::StatusCode::OK, Json(json!({"rt_cd":"0","output2":rows})))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let input = input("153000", "153100");
    let options = after_window::ReadOptions { max_pages: 3, retry_transient: true, skip_observation: true };
    let mut broker = provider(&base);
    broker.deadline = Some(tokio::time::Instant::now() + std::time::Duration::from_millis(1500));
    let out = after_window::read_with_options(root.root(), &input, &broker, options).await.unwrap();
    server.abort();
    assert!(out.verified && out.health == Health::Healthy, "{:?}", out.reason);
    assert_eq!(*calls.lock().unwrap(), 2);
    assert_eq!(out.bars.len(), 1);
    assert_eq!(hms(out.bars[0].candle.ts), "153000");
    assert_eq!(out.bars[0].candle.close, 200000.0);
    assert!(out.window_observation.is_none());
}
