//! Actual Rust supervised sender against authenticated loopback issuer/broker.
//! Fixture construction never calls EngineState::new or reads credentials/data.
//! Recovery regressions bind actual sender artifacts; terminal JSON alone and
//! corrupt raw/hash/permission/identity proofs must retain HALT.
use super::*;
use std::sync::{
    atomic::{AtomicUsize, Ordering},
    Arc,
};

struct Cleanup(PathBuf);

#[test]
fn n18_go_rust_wire_digest_and_signature_fixture() {
    let fixture: Value =
        serde_json::from_slice(include_bytes!("../../contracts/fixtures/n18-command.json"))
            .unwrap();
    let command: Command = serde_json::from_value(fixture["command"].clone()).unwrap();
    assert_eq!(
        command.digest(),
        fixture["command_digest"].as_str().unwrap()
    );
    assert!(verify(
        &[b'k'; 64],
        "consume",
        fixture["consume_body"].as_str().unwrap().as_bytes(),
        fixture["consume_signature"].as_str().unwrap()
    ));
}
impl Drop for Cleanup {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

#[tokio::test]
async fn n18_rust_supervised_physical_once_evidence_and_authenticated_consume() {
    for scenario in [
        "ok",
        "redirect307",
        "redirect308",
        "unauthorized",
        "rate_limit",
        "consume_denied",
        "window_end",
        "response_storage",
        "missing_rt",
        "numeric_rt",
        "server_other",
        "server_quota",
        "failure_flag_only",
        "missing_rt_valid_id",
        "numeric_rt_valid_id",
        "contradictory_id",
        "utc_expired",
        "mono_expired",
        "wrong_boot",
    ] {
        supervised_case(scenario).await;
    }
}
async fn supervised_case(scenario: &'static str) {
    let root = std::env::temp_dir().join(format!("n18-rust-fixture-{}", random_id().unwrap()));
    private_dir(&root).unwrap();
    let _cleanup = Cleanup(root.clone());
    let key = vec![b'k'; 64];
    let sends = Arc::new(AtomicUsize::new(0));
    let consumes = Arc::new(AtomicUsize::new(0));
    let expected = Arc::new(Mutex::new(String::new()));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = listener.local_addr().unwrap();
    assert!(address.ip().is_loopback());
    let (k, s, c, e) = (
        key.clone(),
        sends.clone(),
        consumes.clone(),
        expected.clone(),
    );
    let response_root = root.clone();
    let router=axum::Router::new().fallback(move|req:axum::extract::Request|{let(k,s,c,e,response_root)=(k.clone(),s.clone(),c.clone(),e.clone(),response_root.clone());async move{
        use axum::response::IntoResponse;
        let path=req.uri().path().to_owned();let headers=req.headers().clone();let raw=axum::body::to_bytes(req.into_body(),MAX_BODY).await.unwrap();
        if path=="/internal/n18/consume"{
            assert!(verify(&k,"consume",&raw,headers["X-N18-Signature"].to_str().unwrap()));let claim:Value=serde_json::from_slice(&raw).unwrap();assert_eq!(claim["digest"],*e.lock().unwrap());
            let ok=c.fetch_add(1,Ordering::SeqCst)==0 && scenario!="consume_denied";if scenario=="window_end" { tokio::time::sleep(Duration::from_secs(3)).await; }let payload=serde_json::to_vec(&json!({"request_digest":digest(&raw),"ok":ok,"payload":{"consumed":ok},"error":""})).unwrap();let signature=sign(&k,"consume:response",&payload);
            return ([("X-N18-Signature",signature)],payload).into_response()
        }
        assert_eq!(path,kis_rest::order_path());assert_eq!(headers["tr_id"],"TTTC0012U");assert!(raw.windows(15).any(|w|w==b"fixture-account"));s.fetch_add(1,Ordering::SeqCst);
        if scenario=="response_storage" { for item in fs::read_dir(&response_root).unwrap() { let p=item.unwrap().path(); if p.is_dir() { fs::write(p.join("response.private.bin"),b"fixture collision").unwrap(); } } }
        if ["missing_rt","numeric_rt","server_other","server_quota","failure_flag_only","missing_rt_valid_id","numeric_rt_valid_id","contradictory_id"].contains(&scenario) {
            let (status,mut body)=match scenario {
                "failure_flag_only"=>(200,serde_json::json!({"rt_cd":"1"})),
                "contradictory_id"=>(200,serde_json::json!({"rt_cd":"1","msg_cd":"OTHER_CODE","output":{"ODNO":"0000000017"}})),
                "missing_rt_valid_id"=>(200,serde_json::json!({"output":{"ODNO":"0000000017"}})),
                "numeric_rt_valid_id"=>(200,serde_json::json!({"rt_cd":0,"output":{"ODNO":"0000000017"}})),
                "missing_rt"=>(200,serde_json::json!({"output":{"ODNO":"fixture"}})),
                "numeric_rt"=>(200,serde_json::json!({"rt_cd":0,"output":{"ODNO":"fixture"}})),
                "server_quota"=>(500,serde_json::json!({"rt_cd":"1","msg_cd":"EGW00201"})),
                _=>(500,serde_json::json!({"rt_cd":"1","msg_cd":"OTHER_CODE"})),
            };
            body["private_echo"]="fixture-secret".into();
            return (axum::http::StatusCode::from_u16(status).unwrap(),axum::Json(body)).into_response();
        }
        let status=match scenario { "redirect307"=>307,"redirect308"=>308,"unauthorized"=>401,"rate_limit"=>429,_=>200 };
        (axum::http::StatusCode::from_u16(status).unwrap(),[("Location","/must-not-follow")],r#"{"rt_cd":"0","private_echo":"fixture-secret","output":{"ODNO":"0000000017"}}"#).into_response()
    }});
    let server = tokio::spawn(async move { axum::serve(listener, router).await.unwrap() });
    let client = reqwest::Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .build()
        .unwrap();
    let request = client
        .post(format!("http://{address}{}", kis_rest::order_path()))
        .header("tr_id", "TTTC0012U")
        .header("authorization", "Bearer fixture-token")
        .json(&json!({"CANO":"fixture-account","ORD_QTY":"1","ORD_DVSN":"00"}))
        .build()
        .unwrap();
    let mut command = Command {
        id: random_id().unwrap(),
        provider: "kis".into(),
        profile: "prod".into(),
        account: "fixture-account|01".into(),
        market: "kr".into(),
        venue: "KRX".into(),
        phase: "after".into(),
        symbol: "005930".into(),
        side: "BUY".into(),
        operation: "new".into(),
        original_order: String::new(),
        quantity: "1".into(),
        price: "70000".into(),
        order_type: "00".into(),
        path: kis_rest::order_path().into(),
        tr: "TTTC0012U".into(),
        body_digest: digest(request.body().unwrap().as_bytes().unwrap()),
        credential_digest: wire_binding(&request),
        policy_revision: guard::policy().revision.clone(),
        expires_at: (Utc::now() + chrono::Duration::seconds(60)).to_rfc3339(),
        issuer_boot: "fixture-issuer-boot".into(),
        egress: "core-engine".into(),
        egress_boot: "fixture-egress-boot".into(),
        named_exemption: "n18_supervised_legacy_phase_only".into(),
        execution_window: Some(guard::ExecutionWindow {
            start_utc: Utc::now().timestamp() - 60,
            end_utc: Utc::now().timestamp() + 3600,
            ..Default::default()
        }),
    };
    if scenario == "window_end" {
        command.execution_window.as_mut().unwrap().end_utc = Utc::now().timestamp() + 2;
    }
    if scenario == "utc_expired" {
        command.expires_at = (Utc::now() - chrono::Duration::seconds(1)).to_rfc3339();
    }
    *expected.lock().unwrap() = command.digest();
    let handle = random_id().unwrap();
    let mut wires = HashMap::new();
    wires.insert(
        handle.clone(),
        Wire {
            command: command.clone(),
            request,
            deadline: if scenario == "mono_expired" {
                Instant::now() - Duration::from_secs(1)
            } else {
                Instant::now() + Duration::from_secs(60)
            },
        },
    );
    let supervisor = Arc::new(Supervisor {
        key,
        scope_key: vec![7u8; 32],
        boot: if scenario == "wrong_boot" {
            "other-boot".into()
        } else {
            command.egress_boot.clone()
        },
        root: root.clone(),
        client,
        issuer: format!("http://{address}"),
        wires: Mutex::new(wires),
        halted: Mutex::new(false),
        locks: Mutex::new(HashSet::new()),
    });
    let mut workers = vec![];
    for _ in 0..16 {
        let s = supervisor.clone();
        let submission = Submission {
            handle: handle.clone(),
            command: command.clone(),
        };
        workers.push(tokio::spawn(async move { s.submit(submission).await }))
    }
    let mut successes = 0;
    for worker in workers {
        if let Ok(result) = worker.await.unwrap() {
            successes += 1;
            let public = serde_json::to_string(&result).unwrap();
            assert!(!public.contains("fixture-secret"));
            if scenario == "window_end" {
                assert!(!result.sent);
                assert_eq!(result.phase, "pre_send_rejected");
                assert_eq!(result.code, "order_session_ended");
                assert_eq!(result.outcome, "not_sent");
                continue;
            }
            assert!(result.sent);
            // D2: the gateway splits symbol lock vs connection HALT on this flag.
            assert_eq!(result.evidence_persisted, scenario != "response_storage", "{scenario}");
            assert_eq!(
                result.outcome,
                if [
                    "response_storage",
                    "missing_rt",
                    "numeric_rt",
                    "server_other",
                    "contradictory_id"
                ]
                .contains(&scenario)
                {
                    "outcome_unknown"
                } else if ["server_quota","failure_flag_only"].contains(&scenario) {
                    "rejected"
                } else {
                    "observed"
                }
            )
        }
    }
    if scenario == "window_end" {
        assert_eq!(successes, 1);
        assert_eq!(sends.load(Ordering::SeqCst), 0);
        assert_eq!(consumes.load(Ordering::SeqCst), 1);
        assert!(!evidence_halted(&root).unwrap());
        assert!(!*supervisor.halted.lock().unwrap());
        assert!(supervisor
            .submit(Submission {
                handle: handle.clone(),
                command: command.clone()
            })
            .await
            .is_err());
        let marker: AttemptMarker =
            evidence_json(&root.join(&command.id).join("attempt.json")).unwrap();
        assert_eq!(marker.phase, "pre_send");
        server.abort();
        return;
    }
    if [
        "utc_expired",
        "mono_expired",
        "wrong_boot",
        "consume_denied",
    ]
    .contains(&scenario)
    {
        assert_eq!(successes, 0, "{scenario}");
        assert_eq!(sends.load(Ordering::SeqCst), 0, "{scenario}");
        assert_eq!(
            consumes.load(Ordering::SeqCst),
            usize::from(scenario == "consume_denied")
        );
        assert_eq!(
            evidence_halted(&root).unwrap(),
            scenario == "consume_denied"
        );
        server.abort();
        return;
    }
    assert_eq!(successes, 1);
    if scenario=="contradictory_id" {
        let result:Observed=evidence_json(&root.join(&command.id).join("result.json")).unwrap();
        assert_eq!(result.order_response.unwrap().received_order_id,"0000000017");
    }
    assert_eq!(sends.load(Ordering::SeqCst), 1);
    assert_eq!(consumes.load(Ordering::SeqCst), 1);
    if scenario == "response_storage" {
        // The response file could not be persisted: system evidence damage.
        assert!(*supervisor.halted.lock().unwrap());
        assert!(evidence_halted(&root).unwrap());
        server.abort();
        return;
    }
    if [
        "missing_rt",
        "numeric_rt",
        "server_other",
        "contradictory_id",
    ]
    .contains(&scenario)
    {
        // D2: complete evidence with an unverifiable outcome freezes this
        // symbol only — never the whole provider connection.
        assert!(!*supervisor.halted.lock().unwrap());
        assert!(!evidence_halted(&root).unwrap());
        let scope = command_scope(&[7u8; 32], &command);
        assert!(supervisor.symbol_locked(&command));
        let mut other = command.clone();
        other.symbol = "000660".into();
        assert!(!supervisor.symbol_locked(&other), "different symbol stays allowed");
        let mut cancel = command.clone();
        cancel.operation = "cancel".into();
        assert!(!supervisor.symbol_locked(&cancel), "independent cancel stays allowed");
        let lock_file = lock_path(&root, &scope);
        assert_eq!(
            fs::metadata(&lock_file).unwrap().permissions().mode() & 0o777,
            0o600
        );
        // Restart restores the symbol lock from complete evidence even if the
        // process died before the lock write.
        fs::remove_file(&lock_file).unwrap();
        let restored = restore_symbol_locks(&root, &[7u8; 32]).unwrap();
        assert!(restored.contains(&scope), "restart restores complete unknown lock");
        assert!(lock_path(&root, &scope).exists());
        server.abort();
        return;
    }
    assert!(!*supervisor.halted.lock().unwrap());
    assert!(!evidence_halted(&root).unwrap());
    for name in [
        "command.private.json",
        "request.private.json",
        "binding.private.json",
        "attempt.json",
        "response.private.bin",
        "result.json",
    ] {
        assert_eq!(
            fs::metadata(root.join(&command.id).join(name))
                .unwrap()
                .permissions()
                .mode()
                & 0o777,
            0o600
        )
    }
    let raw = fs::read(root.join(&command.id).join("response.private.bin")).unwrap();
    assert!(String::from_utf8(raw).unwrap().contains("fixture-secret"));
    if scenario == "ok" {
        recovery_corruption_matrix(&root, &root.join(&command.id));
    }
    server.abort();
}

// Every corruption starts with the original six files from the actual mock
// sender above. Restoring them must restore availability; a crafted happy JSON
// fixture would miss a mismatch between writer and recovery reader.
fn recovery_corruption_matrix(root: &Path, dir: &Path) {
    // Old writers had observed/no Decision even when the received body had no
    // acceptance or rejection proof. Match the raw hash so only semantic
    // recovery validation can distinguish this from the positive receipt.
    let response_path=dir.join("response.private.bin");
    let result_path=dir.join("result.json");
    let original_response=fs::read(&response_path).unwrap();
    let original_result=fs::read(&result_path).unwrap();
    let legacy_raw=br#"{"rt_cd":"0"}"#;
    let mut legacy:Value=serde_json::from_slice(&original_result).unwrap();
    legacy.as_object_mut().unwrap().remove("order_response");
    legacy["outcome"]=json!("observed");
    legacy["response_sha256"]=json!(digest(legacy_raw));
    fs::write(&response_path,legacy_raw).unwrap();
    fs::write(&result_path,serde_json::to_vec(&legacy).unwrap()).unwrap();
    assert!(!root.join("HALTED").exists());
    assert!(evidence_halted(root).unwrap(),"legacy observed unknown must halt on restart");
    assert!(evidence_halted(root).unwrap(),"legacy unknown must remain halted on second restart");
    fs::write(&response_path,&original_response).unwrap();
    fs::write(&result_path,&original_result).unwrap();
    assert!(!evidence_halted(root).unwrap(),"restored original accepted receipt readable");
    for name in [
        "command.private.json",
        "request.private.json",
        "binding.private.json",
        "attempt.json",
        "response.private.bin",
        "result.json",
    ] {
        let path = dir.join(name);
        let original = fs::read(&path).unwrap();
        for mutation in [
            "missing",
            "bytes",
            "permissions",
            "symlink",
            "directory",
            "oversized",
        ] {
            match mutation {
                "missing" => fs::remove_file(&path).unwrap(),
                "bytes" => fs::write(&path, b"corrupt").unwrap(),
                "permissions" => {
                    fs::set_permissions(&path, fs::Permissions::from_mode(0o644)).unwrap()
                }
                "symlink" => {
                    fs::remove_file(&path).unwrap();
                    std::os::unix::fs::symlink("command.private.json", &path).unwrap();
                }
                "directory" => {
                    fs::remove_file(&path).unwrap();
                    private_dir(&path).unwrap();
                }
                "oversized" => {
                    let limit = if name == "response.private.bin" {
                        MAX_RESPONSE
                    } else {
                        MAX_BODY
                    };
                    fs::write(&path, vec![b'x'; limit + 1]).unwrap();
                }
                _ => unreachable!(),
            }
            assert!(evidence_halted(root).unwrap(), "{name}/{mutation}");
            if mutation == "directory" {
                fs::remove_dir(&path).unwrap();
            } else if mutation != "missing" {
                fs::remove_file(&path).unwrap();
            }
            exclusive(&path, &original).unwrap();
            assert!(
                !evidence_halted(root).unwrap(),
                "restored {name}/{mutation}"
            );
        }
    }
    for (name, field, value) in [
        ("command.private.json", "id", json!("tampered")),
        ("attempt.json", "request_id", json!("tampered")),
        ("attempt.json", "digest", json!("tampered")),
        ("attempt.json", "issuer_boot", json!("tampered")),
        ("attempt.json", "egress_boot", json!("tampered")),
        (
            "attempt.json",
            "attempt_at",
            json!((Utc::now() + chrono::Duration::seconds(120)).to_rfc3339()),
        ),
        ("result.json", "request_sha256", json!("tampered")),
        ("result.json", "response_sha256", json!("tampered")),
        (
            "result.json",
            "sent_at",
            json!((Utc::now() + chrono::Duration::seconds(120)).to_rfc3339()),
        ),
        ("result.json", "completed_at", json!("2000-01-01T00:00:00Z")),
        ("result.json", "http_status", json!(0)),
    ] {
        let path = dir.join(name);
        let original = fs::read(&path).unwrap();
        let mut value_before: Value = serde_json::from_slice(&original).unwrap();
        value_before[field] = value;
        fs::write(&path, serde_json::to_vec(&value_before).unwrap()).unwrap();
        assert!(evidence_halted(root).unwrap(), "{name}/{field}");
        fs::write(&path, &original).unwrap();
        assert!(!evidence_halted(root).unwrap(), "restored {name}/{field}");
    }
    fs::set_permissions(dir, fs::Permissions::from_mode(0o755)).unwrap();
    assert!(evidence_halted(root).unwrap());
    fs::set_permissions(dir, fs::Permissions::from_mode(0o700)).unwrap();
    assert!(!evidence_halted(root).unwrap());
    eprintln!("Rust recovery: 36 file + 12 binding/permission corruptions HALT; original bytes restore 48 controls");
}

#[test]
fn n18_rust_restart_rejects_incomplete_terminal_evidence() {
    let root =
        std::env::temp_dir().join(format!("n18-rust-corrupt-fixture-{}", random_id().unwrap()));
    private_dir(&root).unwrap();
    let _cleanup = Cleanup(root.clone());
    let dir = root.join("fixture");
    private_dir(&dir).unwrap();
    fs::write(dir.join("attempt.json"), b"{}").unwrap();
    for raw in [
        r#"{}"#,
        r#"{"outcome":"future"}"#,
        r#"{"outcome":"observed","sent":true,"request_id":"other"}"#,
        r#"{"outcome":"observed","sent":false,"request_id":"fixture"}"#,
    ] {
        fs::write(dir.join("result.json"), raw).unwrap();
        assert!(evidence_halted(&root).unwrap(), "{raw}");
    }
}

#[test]
fn review_recovery_does_not_accept_unsubstantiated_terminal() {
    let test_temp = crate::test_temp::TestTempDir::new("n18-rust-review");
    let root = test_temp.path().to_path_buf();
    fs::create_dir_all(root.join("fixture")).unwrap();
    fs::write(root.join("fixture/attempt.json"), b"{}").unwrap();
    fs::write(
        root.join("fixture/result.json"),
        br#"{"request_id":"fixture","sent":true,"outcome":"observed"}"#,
    )
    .unwrap();
    let halted = evidence_halted(&root).unwrap();
    eprintln!(
        "Rust recovery: command/request/response absent; terminal only3fields; halted={halted}"
    );
    assert!(halted, "missing raw evidence was accepted as reconciled");
}
#[test]
fn review_recovery_unresolved_control() {
    let test_temp = crate::test_temp::TestTempDir::new("n18-rust-review-control");
    let root = test_temp.path().to_path_buf();
    fs::create_dir_all(root.join("fixture")).unwrap();
    fs::write(root.join("fixture/attempt.json"), b"{}").unwrap();
    let halted = evidence_halted(&root).unwrap();
    assert!(halted);
}

#[test]
fn d2_transport_timeout_unknown_survives_restart_as_symbol_lock() {
    let test_temp = crate::test_temp::TestTempDir::new("n18-rust-d2-timeout");
    let root = test_temp.path().to_path_buf();
    private_dir(&root).unwrap();
    let id = random_id().unwrap();
    let dir = root.join(&id);
    private_dir(&dir).unwrap();
    let body = br#"{"PDNO":"005930"}"#;
    let binding = br#"{"url":"https://fixture"}"#;
    let now = Utc::now();
    let cmd = Command {
        id: id.clone(),
        provider: "kis".into(),
        profile: "prod".into(),
        account: "acc|01".into(),
        market: "kr".into(),
        venue: "KRX".into(),
        phase: "regular".into(),
        symbol: "005930".into(),
        side: "BUY".into(),
        operation: "new".into(),
        original_order: String::new(),
        quantity: "1".into(),
        price: "70000".into(),
        order_type: "00".into(),
        path: "/uapi/domestic-stock/v1/trading/order-cash".into(),
        tr: "TTTC0012U".into(),
        body_digest: digest(body),
        credential_digest: digest(binding),
        policy_revision: "rev".into(),
        expires_at: (now + chrono::Duration::seconds(30)).to_rfc3339(),
        issuer_boot: "issuer".into(),
        egress: "core-engine".into(),
        egress_boot: "egress".into(),
        named_exemption: "n18_supervised_legacy_phase_only".into(),
        execution_window: None,
    };
    exclusive(&dir.join("command.private.json"), &serde_json::to_vec(&cmd).unwrap()).unwrap();
    exclusive(&dir.join("request.private.json"), body).unwrap();
    exclusive(&dir.join("binding.private.json"), binding).unwrap();
    exclusive(
        &dir.join("attempt.json"),
        &serde_json::to_vec(&json!({
            "request_id": cmd.id, "digest": cmd.digest(), "issuer_boot": cmd.issuer_boot,
            "egress_boot": cmd.egress_boot, "phase": "pre_send",
            "attempt_at": (now - chrono::Duration::seconds(2)).to_rfc3339(),
        }))
        .unwrap(),
    )
    .unwrap();
    exclusive(&dir.join("response.private.bin"), &[]).unwrap();
    let obs = Observed {
        order_response: None,
        phase: "send_entered".into(),
        code: "transport_unknown".into(),
        message: "주문 결과 미확인".into(),
        session: None,
        request_id: cmd.id.clone(),
        sent: true,
        outcome: "outcome_unknown".into(),
        http_status: 0,
        request_sha256: cmd.body_digest.clone(),
        response_sha256: digest(&[]),
        sent_at: (now - chrono::Duration::seconds(1)).to_rfc3339(),
        completed_at: now.to_rfc3339(),
        evidence_persisted: false,
    };
    exclusive(&dir.join("result.json"), &serde_json::to_vec(&obs).unwrap()).unwrap();
    assert!(!evidence_halted(&root).unwrap(), "complete timeout unknown must not HALT connection");
    let locks = restore_symbol_locks(&root, &[7u8; 32]).unwrap();
    assert!(locks.contains(&command_scope(&[7u8; 32], &cmd)), "timeout unknown must restore D2 symbol lock");
}

const GOLDEN_ACCOUNT_REF: &str = "640a436c43759cc0";

#[test]
fn n18_account_ref_is_keyed_and_matches_go_golden_vector() {
    let key = [0x42u8; 32];
    assert_eq!(account_ref_with_key(&key, "kis", "prod", "11112222|01"), GOLDEN_ACCOUNT_REF);
    let other = [0x43u8; 32];
    let a = account_ref_with_key(&key, "kis", "prod", "11112222|01");
    let b = account_ref_with_key(&other, "kis", "prod", "11112222|01");
    assert_ne!(a, b, "different keys must give different refs");
    let unkeyed = digest(b"kis\0prod\x0011112222|01")[..16].to_string();
    assert_ne!(a, unkeyed);
    assert_ne!(b, unkeyed);
    assert_eq!(account_ref_with_key(&key[..31], "kis", "prod", "x"), "");
}

#[test]
fn n18_account_scope_key_created_0600_reused_and_bad_perm_halts() {
    let root = std::env::temp_dir().join(format!("n18-rust-scope-key-{}", random_id().unwrap()));
    private_dir(&root).unwrap();
    let _cleanup = Cleanup(root.clone());
    let path = root.join("locks").join(ACCOUNT_SCOPE_KEY_FILE);
    let first = load_or_create_account_scope_key(&path).unwrap();
    assert_eq!(first.len(), 32);
    assert_eq!(fs::metadata(&path).unwrap().permissions().mode() & 0o777, 0o600);
    assert_eq!(load_or_create_account_scope_key(&path).unwrap(), first);
    assert!(!evidence_halted(&root).unwrap());
    fs::set_permissions(&path, fs::Permissions::from_mode(0o644)).unwrap();
    assert!(load_or_create_account_scope_key(&path).is_err());
    assert!(evidence_halted(&root).unwrap(), "0644 key must HALT");
    fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
    assert!(!evidence_halted(&root).unwrap());
    fs::write(&path, b"short").unwrap();
    fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
    assert!(evidence_halted(&root).unwrap(), "short key must HALT");
}
