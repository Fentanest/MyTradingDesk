//! N9-13 reproducible evaluation workload: real evaluation/persistence and the
//! loopback POST candle-batch boundary, with no auth/updater/supervisor. A
//! synthetic timer or broker-backed benchmark was rejected: neither measures
//! the prefetch and per-symbol forming stages safely.
// Unknown quote timestamp keeps the byte comparison deterministic; N7-F freshness
// behavior is separately covered by its fresh-quote mock regression.
use super::*;
use std::sync::atomic::{AtomicUsize, Ordering};

const BATCH_FIXTURE_REVISION: &str = "n913-batch-fixture-v1";

// Test binary only, enabled only inside the ignored workload. Both A/B sides
// use this same counter; production uses the unchanged system allocator.
struct CountingAllocator;
static COUNTING: std::sync::atomic::AtomicBool = std::sync::atomic::AtomicBool::new(false);
static ALLOCATIONS: AtomicUsize = AtomicUsize::new(0);
static ALLOCATED_BYTES: AtomicUsize = AtomicUsize::new(0);
#[global_allocator]
static ALLOCATOR: CountingAllocator = CountingAllocator;
unsafe impl std::alloc::GlobalAlloc for CountingAllocator {
    unsafe fn alloc(&self, layout: std::alloc::Layout) -> *mut u8 {
        count_allocation(layout.size());
        std::alloc::GlobalAlloc::alloc(&std::alloc::System, layout)
    }
    unsafe fn alloc_zeroed(&self, layout: std::alloc::Layout) -> *mut u8 {
        count_allocation(layout.size());
        std::alloc::GlobalAlloc::alloc_zeroed(&std::alloc::System, layout)
    }
    unsafe fn realloc(&self, ptr: *mut u8, layout: std::alloc::Layout, size: usize) -> *mut u8 {
        count_allocation(size);
        std::alloc::GlobalAlloc::realloc(&std::alloc::System, ptr, layout, size)
    }
    unsafe fn dealloc(&self, ptr: *mut u8, layout: std::alloc::Layout) {
        std::alloc::GlobalAlloc::dealloc(&std::alloc::System, ptr, layout)
    }
}
fn count_allocation(size: usize) {
    if COUNTING.load(Ordering::Relaxed) {
        ALLOCATIONS.fetch_add(1, Ordering::Relaxed);
        ALLOCATED_BYTES.fetch_add(size, Ordering::Relaxed);
    }
}

#[tokio::test]
#[ignore = "offline 50/100/200 benchmark; scripts/measure-watch-bot-cycles.py"]
async fn n913_baseline_capture() {
    let count: usize = std::env::var("N913_SYMBOLS").unwrap().parse().unwrap();
    let cycles: usize = std::env::var("N913_CYCLES")
        .unwrap_or("20".into())
        .parse()
        .unwrap();
    assert!([50, 100, 200].contains(&count));
    let root = std::path::PathBuf::from(std::env::var("N913_OUTPUT").unwrap());
    assert!(!root.exists(), "each run needs a new fixture directory");
    std::fs::create_dir_all(root.join("shared/market-calendar")).unwrap();
    std::fs::create_dir_all(root.join("candle-store/krx/1m")).unwrap();
    let today = Utc::now()
        .with_timezone(&crate::util::kst_offset())
        .date_naive();
    let previous = today.pred_opt().unwrap();
    let entries = vec![
        crate::candle_expectations::tests::ordinary("kr", "krx", previous),
        crate::candle_expectations::tests::entry(
            "kr",
            "krx",
            today,
            crate::candle_expectations::CalendarState::ConfirmedClosed,
        ),
    ];
    std::fs::write(root.join("shared/market-calendar/market-ledger.json"),
        serde_json::to_vec(&serde_json::json!({"schema_version":2,"generated_at":Utc::now().to_rfc3339(),"entries":entries})).unwrap()).unwrap();
    let end = previous
        .and_hms_opt(15, 29, 0)
        .unwrap()
        .and_local_timezone(crate::util::kst_offset())
        .unwrap()
        .timestamp();
    let first = end - 500 * 86400;
    let codes = (0..count)
        .map(|index| format!("{:06}", index + 1))
        .collect::<Vec<_>>();
    for code in &codes {
        let mut csv = format!("{first},90,91,89,90,10\n");
        for offset in (0..120).rev() {
            csv.push_str(&format!("{},90,91,89,90,10\n", end - offset * 60));
        }
        std::fs::write(root.join(format!("candle-store/krx/1m/{code}.csv")), csv).unwrap();
    }
    let requests = Arc::new(AtomicUsize::new(0));
    let batch_requests = Arc::new(AtomicUsize::new(0));
    let forbidden = Arc::new(AtomicUsize::new(0));
    let app = axum::Router::new().fallback({
        let codes = codes.clone(); let requests = requests.clone();
        let batch_requests = batch_requests.clone(); let forbidden = forbidden.clone();
        move |request: axum::extract::Request| {
            let codes = codes.clone(); let requests = requests.clone();
            let batch_requests = batch_requests.clone(); let forbidden = forbidden.clone();
            async move {
                requests.fetch_add(1, Ordering::Relaxed);
                let path = request.uri().path();
                if request.method() == axum::http::Method::GET
                    && path == "/api/markets/realtime/prices"
                {
                    return axum::Json(serde_json::json!({"quotes": codes.iter().map(|code| serde_json::json!({"code":code,"price":90.0,"recv_ts":0})).collect::<Vec<_>>() }));
                }
                if request.method() != axum::http::Method::POST
                    || path != "/api/markets/realtime/candles/batch"
                {
                    forbidden.fetch_add(1, Ordering::Relaxed);
                    panic!("unexpected mock request: {}", request.uri());
                }
                batch_requests.fetch_add(1, Ordering::Relaxed);
                let body = axum::body::to_bytes(request.into_body(), 64 * 1024)
                    .await
                    .unwrap();
                let input: serde_json::Value = serde_json::from_slice(&body).unwrap();
                let requested = input["codes"].as_array().unwrap();
                let results = requested
                    .iter()
                    .map(|value| {
                        let code = value.as_str().unwrap();
                        assert!(codes.iter().any(|fixture| fixture == code));
                        // Today is proven closed above. The real Go handler
                        // filters yesterday's rows out and returns typed empty,
                        // so this loopback boundary must preserve that contract.
                        serde_json::json!({
                            "code": code,
                            "status": "empty",
                            "bars": []
                        })
                    })
                    .collect::<Vec<_>>();
                axum::Json(serde_json::json!({
                    "schema_version": 1,
                    "capability_revision": BATCH_FIXTURE_REVISION,
                    "venue": input["venue"],
                    "market_session": input["market_session"],
                    "trading_date": input["trading_date"],
                    "as_of": input["as_of"],
                    "results": results
                }))
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move {
        axum::serve(listener, app).await.unwrap();
    });
    let state = Arc::new(EngineState {
        candles: crate::candle::CandleStore::new(),

        fundamentals: crate::fundamentals::FundamentalsStore::new(),
        http: reqwest::Client::builder()
            .no_proxy()
            .redirect(reqwest::redirect::Policy::none())
            .build()
            .unwrap(),
        auth: None,
        ls_auth: None,

        data_root: root.to_str().unwrap().into(),
        gateway_internal_url: url.clone(),
        context_service_url: url,
        realtime_hub: crate::ws::RealtimeHub::new(),
        watch_bot: WatchBotManager::default(),
    });
    let manager = state.watch_bot.clone();
    let job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({"config": {
        "id":"n913", "name":"N9-13", "strategy_name":"fixture", "execution_provider":"ls",
        "stocks":codes.iter().map(|code| serde_json::json!({"code":code})).collect::<Vec<_>>(),
        "enabled":true,"market_session":"J","signal_timeframe":"1m","interval_seconds":30,
        "dry_run":true,"allow_overnight":true,"strategy_kind":"graph",
        "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
            {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
            {"id":"hold","kind":"action","data":{"action":"buy"}}
        ],"edges":[{"source":"trigger","target":"hold"}]}}}
    }}))
    .unwrap();
    let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
    workspace.kill_switch = true;
    upsert_workspace_job(&mut workspace, job);
    save_workspace_file(&state.data_root, &workspace).unwrap();
    manager.inner.lock().await.workspaces.insert(
        workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN),
        workspace,
    );
    let mut rows = Vec::new();
    for cycle in 0..cycles {
        let allocations = ALLOCATIONS.load(Ordering::Relaxed);
        let allocated_bytes = ALLOCATED_BYTES.load(Ordering::Relaxed);
        COUNTING.store(true, Ordering::Relaxed);
        let start = std::time::Instant::now();
        fixture_cycle(&manager, state.clone()).await;
        let elapsed_us = start.elapsed().as_micros() as u64;
        COUNTING.store(false, Ordering::Relaxed);
        let allocations = ALLOCATIONS.load(Ordering::Relaxed) - allocations;
        let allocated_bytes = ALLOCATED_BYTES.load(Ordering::Relaxed) - allocated_bytes;
        let mut snapshot = manager
            .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
            .await;
        snapshot.jobs[0].runtime.last_cycle_metrics = manager.last_cycle_metrics(&runtime_key(
            "fixture",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
            "n913",
        ));
        assert_eq!(snapshot.jobs[0].runtime.total_cycles, cycle as u64 + 1);
        assert!(snapshot.jobs[0].fills.is_empty());
        if let Some(sample) = &snapshot.jobs[0].runtime.last_cycle_metrics {
            assert_eq!(
                sample.stages.sum() + sample.remainder,
                sample.logical_cycle_total.unwrap()
            );
            assert_eq!(sample.stock_count, count as u32);
            assert_eq!(sample.attempts, 1);
        }
        rows.push(serde_json::json!({"cycle":cycle,"elapsed_us":elapsed_us,"allocations":allocations,"allocated_bytes":allocated_bytes,"runtime":snapshot.jobs[0].runtime}));
    }
    let path = super::super::persistence::workspace_file_path(
        &state.data_root,
        "fixture",
        "prod",
        WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
    );
    let dir = std::path::PathBuf::from(format!("{}.deltas", path.display()));
    let files = std::fs::read_dir(dir)
        .unwrap()
        .map(|entry| entry.unwrap().metadata().unwrap().len())
        .collect::<Vec<_>>();
    let result = serde_json::json!({"symbols":count,"cycles":cycles,"rows":rows,
        "delta_files":files.len(),"delta_bytes":files.iter().sum::<u64>(),
        "mock_requests":requests.load(Ordering::Relaxed),"batch_requests":batch_requests.load(Ordering::Relaxed),
        "broker_requests":forbidden.load(Ordering::Relaxed)});
    assert_eq!(
        batch_requests.load(Ordering::Relaxed),
        cycles,
        "one POST batch prefetch must reach the fixture per evaluation cycle"
    );
    assert_eq!(forbidden.load(Ordering::Relaxed), 0);
    std::fs::write(
        root.join("result.json"),
        serde_json::to_vec_pretty(&result).unwrap(),
    )
    .unwrap();
    println!(
        "N913 symbols={count} cycles={cycles} delta_files={} delta_bytes={} broker_requests=0",
        files.len(),
        files.iter().sum::<u64>()
    );
    server.abort();
}

async fn fixture_cycle(manager: &WatchBotManager, state: Arc<EngineState>) {
    manager
        .run_poll_cycle(
            state,
            "fixture",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
            "n913",
            30,
        )
        .await;
}
