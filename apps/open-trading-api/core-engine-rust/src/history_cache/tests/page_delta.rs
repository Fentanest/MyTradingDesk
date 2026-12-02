use super::*;
use axum::routing::{get, post};
use serde_json::{json, Value};
use std::sync::atomic::Ordering;

pub(super) struct Scratch(std::path::PathBuf);

impl Scratch {
    pub(super) fn new() -> Self {
        let root =
            std::env::temp_dir().join(format!("w5-c2-{}", window_observation::nonce().unwrap()));
        std::fs::create_dir(&root).unwrap();
        Self(root)
    }

    pub(super) fn root(&self) -> &str {
        self.0.to_str().unwrap()
    }
}

impl Drop for Scratch {
    fn drop(&mut self) {
        std::fs::remove_dir_all(&self.0).unwrap();
    }
}

pub(super) fn request(market: &str, axis: &str, symbol: &str, session: &str) -> Request {
    Request {
        key: Key {
            market: market.into(),
            axis: axis.into(),
            symbol: symbol.into(),
            timeframe: "1m".into(),
            adjusted: false,
            session: session.into(),
        },
        from: "2026-10-01".parse().unwrap(),
        to: "2026-10-02".parse().unwrap(),
        as_of: "2026-10-02T20:01:00Z".parse().unwrap(),
        min_bars: 1,
    }
}

fn gate(root: &str) -> (Arc<Gate>, oneshot::Receiver<provider::Batch>) {
    let (tx, rx) = oneshot::channel();
    let gate = Arc::new(Gate {
        root: root.into(),
        checkpoint: Mutex::new(Some(tx)),
        resume: Notify::new(),
        calls: AtomicUsize::new(0),
    });
    (gate, rx)
}

fn stored(root: &Scratch, r: &Request) -> segments::Snapshot {
    segments::load_window(root.root(), &r.key, r.from, r.to, false)
        .unwrap()
        .unwrap()
}

#[tokio::test]
async fn older_pages_and_finalization_preserve_the_interleaved_newest_receipt() {
    use provider::{BrokerProvider, Provider};

    // Two pages catch a replay in finalization. Three pages also force a
    // second checkpoint after B has published, before the final HTTP send.
    for older_pages in [1, 2] {
        let root = Scratch::new();
        let r = request("us", "NAS", "AAPL", "all");
        let calls = Arc::new(AtomicUsize::new(0));
        let physical = calls.clone();
        let app = axum::Router::new().route(
            "/v2/execute",
            post(move |Json(req): Json<Value>| {
                let turn = physical.fetch_add(1, Ordering::SeqCst);
                async move {
                    let cursor = req["body"]["g3203InBlock"]["cts_time"].as_str().unwrap();
                    let (day, time, close, next) = match (turn, cursor) {
                        (0, "") => ("20261002", "160000", 101, "150000"),
                        (1, "") => ("20261002", "160000", 102, ""),
                        (2, "150000") => ("20261001", "120000", 99, if older_pages == 2 { "110000" } else { "" }),
                        (3, "110000") if older_pages == 2 => ("20261001", "093100", 98, ""),
                        _ => panic!("unexpected LS page {turn}: {cursor}"),
                    };
                    Json(json!({
                        "status":200, "headers":{"tr_cont":if next.is_empty() {"N"} else {"Y"},"tr_cont_key":"continuation"},
                        "payload":{"rsp_cd":"00000","g3203OutBlock":{"cts_date":if next.is_empty() {""} else {day},"cts_time":next},
                            "g3203OutBlock1":[{"date":day,"loctime":time,"open":100,"high":103,"low":97,"close":close,"exevol":10}]},
                        "attempts":1,"result":"success","outcome_unknown":false,"error":null
                    }))
                }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let gateway = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let mut a = BrokerProvider {
            http: provider::PAGE_HTTP.clone(),
            coordinator: Some(crate::ls_coordinator::Client::test_fixture(gateway.clone())),
            gateway: gateway.clone(),
            deadline: None,
        };
        let mut b = BrokerProvider {
            coordinator: a.coordinator.clone(),
            ..a_for(&gateway)
        };
        let (gate, first) = gate(root.root());
        let path = root.root().to_owned();
        let req = r.clone();
        let a_task = tokio::spawn(PAGE.scope(gate.clone(), async move {
            read_with_intent(&path, &req, &mut a, false, false)
                .await
                .unwrap()
        }));
        let first = tokio::time::timeout(std::time::Duration::from_secs(3), first)
            .await
            .unwrap()
            .unwrap();
        assert_eq!(calls.load(Ordering::SeqCst), 1);
        let (&ts, a_bar) = first.bars.last_key_value().unwrap();
        let t1 = first.row_received[&ts];
        let a_stored = stored(&root, &r);
        assert_eq!(a_stored.saved.bars, [*a_bar]);
        assert_eq!(a_stored.observed_at, Some(t1));
        assert_eq!(a_bar.close, 101.0);

        // B is a real mock HTTP receipt. Publish it directly through the
        // existing writer while A holds its owner (owner changes belong to C4).
        let later = b.fetch(&r, &mut 0).await.unwrap();
        let t2 = later.row_received[&ts];
        let generation = later.observation.as_ref().unwrap().request_generation;
        assert!(t2 > t1);
        assert_eq!(later.bars[&ts].close, 102.0);
        persist_received(root.root(), &r, &later, None).unwrap();

        gate.resume.notify_one();
        let response = a_task.await.unwrap();
        assert!(response.verified);
        assert_eq!(response.provider_calls, 1 + older_pages);
        assert_eq!(calls.load(Ordering::SeqCst), 2 + older_pages);
        let final_snapshot = stored(&root, &r);
        assert_eq!(final_snapshot.saved.bars.len(), 1 + older_pages);
        assert_eq!(final_snapshot.saved.bars.last().unwrap().close, 102.0);
        assert_eq!(final_snapshot.saved.received_at[&ts], t2);
        assert_eq!(final_snapshot.observed_at, Some(t2));
        assert_eq!(
            final_snapshot.observation.unwrap().request_generation,
            generation
        );
        assert!(final_snapshot
            .saved
            .received_at
            .iter()
            .filter(|(key, _)| **key < ts)
            .all(|(_, at)| *at > t2));
        assert!(final_snapshot.saved.pending_before.is_none());
        assert!(final_snapshot
            .coverage
            .iter()
            .any(|c| c.complete && c.from == r.from && c.to == r.to));
        server.abort();
    }
}

fn a_for(gateway: &str) -> provider::BrokerProvider {
    provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: gateway.into(),
        coordinator: None,
        deadline: None,
    }
}

#[tokio::test]
async fn identical_kis_boundary_row_keeps_its_actual_second_page_receipt() {
    use axum::extract::Query;

    let root = Scratch::new();
    let mut r = request("kr", "J", "005930", "J");
    r.from = r.to;
    let app = axum::Router::new().route(
        "/internal/candle-ingestion/history-cache/:symbol",
        get(|Query(q): Query<BTreeMap<String, String>>| async move {
            let times = match q["time"].as_str() {
                "235959" => vec!["153000", "090000"],
                "085959" => vec!["090000"],
                cursor => panic!("unexpected KIS cursor {cursor}"),
            };
            Json(json!({"rt_cd":"0","output2":times.iter().map(|t| json!({
                "stck_bsop_date":"20261002","stck_cntg_hour":t,"stck_oprc":100,
                "stck_hgpr":102,"stck_lwpr":99,"stck_prpr":101,"cntg_vol":10
            })).collect::<Vec<_>>() }))
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut reader = a_for(&format!("http://{}", listener.local_addr().unwrap()));
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let (gate, first) = gate(root.root());
    let path = root.root().to_owned();
    let req = r.clone();
    let work = tokio::spawn(PAGE.scope(gate.clone(), async move {
        read_with_intent(&path, &req, &mut reader, false, false)
            .await
            .unwrap()
    }));
    let prefix = tokio::time::timeout(std::time::Duration::from_secs(3), first)
        .await
        .unwrap()
        .unwrap();
    let (&overlap, original) = prefix.bars.first_key_value().unwrap();
    let t1 = prefix.row_received[&overlap];
    gate.resume.notify_one();
    let response = work.await.unwrap();
    assert!(response.verified);
    assert_eq!(response.provider_calls, 2);
    let result = stored(&root, &r);
    assert_eq!(result.saved.bars[0], *original);
    assert!(result.saved.received_at[&overlap] > t1);
    assert_eq!(
        response.bars[0].bar_observed_at,
        Some(result.saved.received_at[&overlap])
    );
    assert_eq!(result.observed_at, Some(t1));
    server.abort();
}
