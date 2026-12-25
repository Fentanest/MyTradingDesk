//! Admission owns calendar I/O; the physical sender receives only immutable UTC bounds.
use crate::n18_order_guard::{self as guard, ExecutionWindow, Operation};
use anyhow::{Context, Result};
use chrono::{DateTime, NaiveDate, TimeZone, Utc};
use serde_json::Value;
#[path = "order_input_roundtrip.rs"]
pub(crate) mod roundtrip;

pub(crate) fn resolve(
    root: &str,
    path: &str,
    tr: &str,
    body: &Value,
    now: DateTime<Utc>,
) -> Result<Option<ExecutionWindow>> {
    resolve_for_provider(root, path, tr, body, now, "kis")
}

/// KIS wire 경로 기본은 `"kis"` 다. 게이트웨이는 실제 브로커 주문창을 적용하기
/// 위해 provider 를 넘긴다.
fn resolve_for_provider(
    root: &str,
    path: &str,
    tr: &str,
    body: &Value,
    now: DateTime<Utc>,
    provider: &str,
) -> Result<Option<ExecutionWindow>> {
    let (_, op) = guard::classify(path, tr, body)?;
    match guard::window_requirement(path, tr, body)? {
        guard::WindowRequirement::Cancel | guard::WindowRequirement::Undefined(_) => {
            return Ok(None)
        }
        guard::WindowRequirement::Required => {}
    }
    if path == "/uapi/overseas-stock/v1/trading/order-resv"
        && matches!(tr, "TTTT3014U" | "TTTT3016U")
    {
        return resolve_us_reservation(body, now)
            .map(Some)
            .map_err(|_| guard::session_denial(false));
    }
    resolve_inner(root, path, body, op, now, provider)
        .map(Some)
        .map_err(|_| guard::session_denial(false))
}

// KIS US reservation admission is a different API session from execution.
// The frontend consumes this same contract (through its generated exact copy).
fn resolve_us_reservation(body: &Value, now: DateTime<Utc>) -> Result<ExecutionWindow> {
    anyhow::ensure!(
        matches!(
            body["OVRS_EXCG_CD"].as_str(),
            Some("NASD" | "NYSE" | "AMEX")
        ),
        "not a US reservation"
    );
    let date = now.with_timezone(&chrono_tz::Asia::Seoul).date_naive();
    let raw =
        std::fs::read(crate::calendar_contract::contract_dir().join("us-session-contract.json"))?;
    let contract: Value = serde_json::from_slice(&raw)?;
    let p: Value = serde_json::from_slice(&std::fs::read(
        crate::calendar_contract::contract_dir().join("kis-us-reservation-contract.json"),
    )?)?;
    anyhow::ensure!(
        p["version"] == 1
            && p["timezone"] == "Asia/Seoul"
            && p["regular_open_reference"]
                == "us-session-contract.json#/projections/evaluation_sessions/regular/open_min",
        "reservation contract unavailable"
    );
    let minute = |name: &str| -> Result<i64> {
        p[name]
            .as_i64()
            .filter(|m| (0..1440).contains(m))
            .context("reservation policy unavailable")
    };
    let open = minute("open_kst_min")?;
    let pause = minute("blackout_start_kst_min")?;
    let resume = minute("blackout_end_kst_min")?;
    anyhow::ensure!(open < pause && pause < resume, "invalid reservation policy");
    let regular = contract["projections"]["evaluation_sessions"]["regular"]["open_min"]
        .as_i64()
        .context("regular open")?;
    let cutoff = minute("cutoff_before_regular_min")?;
    anyhow::ensure!(
        cutoff < regular && regular < 1440,
        "invalid reservation cutoff"
    );
    let epoch = |zone: chrono_tz::Tz, min: i64| -> Result<i64> {
        Ok(zone
            .from_local_datetime(
                &date
                    .and_hms_opt((min / 60) as u32, (min % 60) as u32, 0)
                    .context("clock")?,
            )
            .single()
            .context("ambiguous clock")?
            .timestamp())
    };
    let cutoff_min = regular - cutoff;
    // ET 벽시계 기준 — DST 전환일에도 chrono-tz 가 UTC 오프셋을 정한다.
    let end = epoch(chrono_tz::America::New_York, cutoff_min)?;
    let segments = [
        ExecutionWindow::new(
            epoch(chrono_tz::Asia::Seoul, open)?,
            epoch(chrono_tz::Asia::Seoul, pause)?,
        ),
        ExecutionWindow::new(epoch(chrono_tz::Asia::Seoul, resume)?, end),
    ];
    segments
        .into_iter()
        .find(|w| w.check(now).is_ok())
        .context("no active reservation window")
}

fn resolve_inner(
    root: &str,
    path: &str,
    body: &Value,
    op: Operation,
    now: DateTime<Utc>,
    provider: &str,
) -> Result<ExecutionWindow> {
    anyhow::ensure!(
        op != Operation::Reserve,
        "reservation acceptance policy unavailable"
    );
    let domestic = path.starts_with("/uapi/domestic-stock/");
    let us = path.starts_with("/uapi/overseas-stock/")
        && matches!(
            body["OVRS_EXCG_CD"].as_str(),
            Some("NASD" | "NYSE" | "AMEX" | "NAS" | "NYS" | "AMS")
        );
    anyhow::ensure!(domestic || us, "unverified product session");
    // 미등록 브로커는 fail-closed — 후보 창을 만들지 않는다.
    anyhow::ensure!(
        domestic || crate::us_session::broker_order_policy(provider).is_some(),
        "unknown broker order policy"
    );
    let market = if domestic { "kr" } else { "us" };
    let zone = if domestic {
        chrono_tz::Asia::Seoul
    } else {
        chrono_tz::America::New_York
    };
    let local = now.with_timezone(&zone);
    let date = if domestic {
        local.date_naive()
    } else {
        NaiveDate::parse_from_str(
            &crate::us_session::at(now.timestamp()).trading_date,
            "%Y-%m-%d",
        )?
    };
    let snapshot = crate::wts_calendar::load(root)?;
    let venue = body["EXCG_ID_DVSN_CD"].as_str().unwrap_or("KRX");
    let wire_sor = domestic && venue == "SOR" && provider != "toss";
    let axes: &[&str] = if !domestic {
        &["regular"]
    } else {
        match venue {
            "KRX" => &["krx"],
            "NXT" => &["nxt"],
            "SOR" => &["krx", "nxt"],
            // 토스는 wire 거래소가 없어 축별 독립 병합을 쓴다(N1).
            "" if provider == "toss" => &["krx", "nxt"],
            _ => anyhow::bail!("unknown venue"),
        }
    };
    let raw = std::fs::read(crate::calendar_contract::contract_dir().join(if domestic {
        "domestic-session-contract.json"
    } else {
        "us-session-contract.json"
    }))?;
    let document: Value = serde_json::from_slice(&raw)?;
    let date_iso = date.format("%Y-%m-%d").to_string();
    let effective_from = document["effective_selector"]["rules"][0]["effective_from"]
        .as_str()
        .unwrap_or("")
        .to_string();
    anyhow::ensure!(!domestic || !effective_from.is_empty(), "effective date");
    let mut candidates = Vec::new();
    for axis in axes {
        let entry = snapshot.entry(market, axis, &date.format("%Y%m%d").to_string())?;
        crate::wts_calendar::validate_live_entry(&snapshot.contract, &entry)?;
        if !entry.state.is_open() {
            continue;
        }
        anyhow::ensure!(
            entry.boundary_overrides.is_some()
                || if domestic {
                    *axis == "nxt"
                        || crate::wts_calendar::ordinary_kr_schedule(&entry)
                        || crate::wts_calendar::import::ordinary(&entry)
                        || !entry.state.is_confirmed()
                } else {
                    crate::wts_official_native::ordinary(&entry)
                        || crate::wts_calendar::import::ordinary(&entry)
                        || !entry.state.is_confirmed()
                },
            "unverified ordinary window"
        );
        let mut add = |code: &str, start: i64, end: i64| -> Result<()> {
            if !allowed(provider, domestic, axis, body, path, code) {
                return Ok(());
            }
            // D518: LS "82" 시간외 단일가는 시행일 전에만 존재한다.
            if domestic && code == "post_offhours_single" && date_iso >= effective_from {
                return Ok(());
            }
            // D517: wire SOR 는 krx regular ∩ nxt main 에서만 허용한다.
            if wire_sor && !matches!((*axis, code), ("krx", "regular") | ("nxt", "main")) {
                return Ok(());
            }
            let start_day = date
                .checked_add_signed(chrono::Duration::days(start.div_euclid(86400)))
                .context("date overflow")?;
            let end_day = date
                .checked_add_signed(chrono::Duration::days(end.div_euclid(86400)))
                .context("date overflow")?;
            let epoch = |day: NaiveDate, seconds: i64| -> Result<i64> {
                Ok(zone
                    .from_local_datetime(
                        &day.and_hms_opt(
                            (seconds.rem_euclid(86400) / 3600) as u32,
                            ((seconds.rem_euclid(3600)) / 60) as u32,
                            (seconds.rem_euclid(60)) as u32,
                        )
                        .context("clock")?,
                    )
                    .single()
                    .context("ambiguous clock")?
                    .timestamp())
            };
            let mut window = ExecutionWindow {
                start_utc: epoch(start_day, start)?,
                end_utc: epoch(end_day, end)?,
                ..Default::default()
            };
            // 브로커 주간거래 시작(키움 20:30 ET 등)으로 후보 창을 클리핑한다.
            if !domestic && code.starts_with("daytime") {
                let policy = crate::us_session::broker_order_policy(provider)
                    .context("unknown broker order policy")?;
                if !policy.daytime_enabled {
                    return Ok(());
                }
                let broker_start = crate::us_session::broker_daytime_start_utc(provider, date)
                    .context("broker daytime start")?;
                if window.start_utc < broker_start {
                    window.start_utc = broker_start;
                }
                // 클리핑 후 빈 창(특별일 daytime_previous=[20:00,20:20) 등)은 버린다 —
                // Go order_execution_window.go 와 같은 규약. 이 후보 때문에 다른
                // 정상 창(정규장 등)까지 invalid window 로 실패하면 안 된다.
                if window.start_utc >= window.end_utc {
                    return Ok(());
                }
            }
            anyhow::ensure!(
                window.start_utc > 0 && window.end_utc > window.start_utc,
                "invalid window"
            );
            let group = if domestic {
                // 국내는 거래소 축별로 독립 병합한다(SOR 교차 병합 금지).
                axis.to_string()
            } else if code.starts_with("daytime") {
                "daytime".to_owned()
            } else {
                code.to_owned()
            };
            candidates.push((group, window));
            Ok(())
        };
        if let Some(overrides) = &entry.boundary_overrides {
            for w in &overrides.windows {
                if overrides.suppressed_windows.contains(&w.window_code) {
                    continue;
                }
                let offset = if w.window_code == "daytime_previous" {
                    -86400
                } else {
                    0
                };
                add(
                    &w.window_code,
                    crate::calendar_contract::clock_seconds(&w.start)? + offset,
                    crate::calendar_contract::clock_seconds(&w.end)? + offset,
                )?;
            }
        } else if domestic {
            for w in document["official_windows"][axis]
                .as_array()
                .context("official windows")?
            {
                if w["code"] == "krx_aftermarket"
                    && date.format("%Y-%m-%d").to_string().as_str()
                        < document["effective_selector"]["rules"][0]["effective_from"]
                            .as_str()
                            .context("effective date")?
                {
                    continue;
                }
                let boundary = |key: &str| -> Result<i64> {
                    document["boundaries"][w[key].as_str().context("boundary ref")?]
                        .as_i64()
                        .context("boundary")
                };
                add(
                    w["code"].as_str().context("window code")?,
                    boundary("start_boundary")?,
                    boundary("end_boundary")?,
                )?;
            }
            // D518: 시행일 전에는 레거시 시간외 단일가 창(legacy_overrides.krx_window)을 쓴다.
            let legacy = &document["effective_selector"]["legacy_overrides"];
            if *axis == "krx" && date_iso < effective_from && legacy["krx_window"].is_object() {
                let w = &legacy["krx_window"];
                let boundary = |key: &str| -> Result<i64> {
                    let name = w[key].as_str().context("boundary ref")?;
                    legacy["boundaries"][name]
                        .as_i64()
                        .or_else(|| document["boundaries"][name].as_i64())
                        .context("boundary")
                };
                add(
                    w["code"].as_str().context("window code")?,
                    boundary("start_boundary")?,
                    boundary("end_boundary")?,
                )?;
            }
        } else {
            for (code, w) in document["projections"]["evaluation_sessions"]
                .as_object()
                .context("US windows")?
            {
                add(
                    code,
                    w["open_min"].as_i64().context("open")? * 60
                        + w["open_trading_date_offset_days"]
                            .as_i64()
                            .context("open date")?
                            * 86400,
                    w["close_min"].as_i64().context("close")? * 60
                        + w["close_trading_date_offset_days"]
                            .as_i64()
                            .context("close date")?
                            * 86400,
                )?;
            }
        }
    }
    anyhow::ensure!(snapshot.is_current()?, "calendar changed");
    if domestic {
        // 서로 다른 축의 창을 절대 교차 병합하지 않는다. 축별로 독립 병합한 뒤
        // 활성 축 1개면 그 창, 2개면 보수적 교집합, 0개면 fail-closed.
        let mut per_axis: Vec<Vec<ExecutionWindow>> = Vec::new();
        for axis in axes {
            let windows: Vec<ExecutionWindow> = candidates
                .iter()
                .filter(|(group, _)| group.as_str() == *axis)
                .map(|(_, window)| *window)
                .collect();
            per_axis.push(merge_windows(windows));
        }
        let mut active: Vec<ExecutionWindow> = per_axis
            .into_iter()
            .filter_map(|merged| merged.into_iter().find(|window| window.check(now).is_ok()))
            .collect();
        // D517: wire SOR 는 양축이 모두 활성일 때만 허용한다(fail-closed).
        if wire_sor && active.len() != 2 {
            anyhow::bail!("no active order window");
        }
        return match active.len() {
            0 => anyhow::bail!("no active order window"),
            1 => Ok(active.remove(0)),
            _ => {
                let start = active
                    .iter()
                    .map(|window| window.start_utc)
                    .max()
                    .context("no active order window")?;
                let end = active
                    .iter()
                    .map(|window| window.end_utc)
                    .min()
                    .context("no active order window")?;
                anyhow::ensure!(start < end, "no active order window");
                Ok(ExecutionWindow {
                    start_utc: start,
                    end_utc: end,
                    ..Default::default()
                })
            }
        };
    }
    let active_group = candidates
        .iter()
        .find_map(|(code, window)| window.check(now).is_ok().then(|| code.clone()))
        .context("no active US session")?;
    let windows = candidates
        .into_iter()
        .filter(|(code, _)| *code == active_group)
        .map(|(_, window)| window)
        .collect::<Vec<_>>();
    merge_windows(windows)
        .into_iter()
        .find(|window| window.check(now).is_ok())
        .context("no active order window")
}

fn merge_windows(mut windows: Vec<ExecutionWindow>) -> Vec<ExecutionWindow> {
    windows.sort_by_key(|window| window.start_utc);
    let mut merged: Vec<ExecutionWindow> = Vec::new();
    for window in windows {
        if let Some(previous) = merged.last_mut() {
            if window.start_utc <= previous.end_utc {
                previous.end_utc = previous.end_utc.max(window.end_utc);
                continue;
            }
        }
        merged.push(window);
    }
    merged
}

fn allowed(
    provider: &str,
    domestic: bool,
    axis: &str,
    body: &Value,
    path: &str,
    code: &str,
) -> bool {
    if !domestic {
        let session_kind = if let Some(stop_code) = body["broker_stop_code"]
            .as_str()
            .filter(|code| !code.is_empty())
        {
            stop_code
        } else if path.contains("daytime-") {
            "daytime"
        } else {
            "non_daytime"
        };
        let window = if code.starts_with("daytime") {
            "daytime"
        } else {
            code
        };
        return crate::order_routing_contract::execution_window_phase_allowed(
            provider,
            "us",
            "regular",
            "",
            session_kind,
            window,
        );
    }
    let kind = body["ORD_DVSN"].as_str().unwrap_or("");
    let venue = body["EXCG_ID_DVSN_CD"].as_str().unwrap_or("");
    crate::order_routing_contract::execution_window_phase_allowed(
        provider, "kr", axis, venue, kind, code,
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    /// SOR 국내 주문은 KRX·NXT 창을 교차 병합하지 않는다. 15:29:59에는 KRX
    /// 15:30 종료가 유지되고, 동시 개장 구간은 보수적 교집합으로 좁힌다.
    #[test]
    fn sor_domestic_axes_are_not_cross_merged() {
        let test_temp = crate::test_temp::TestTempDir::new("sor-axes");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(root.join("shared")).unwrap();
        let raw = std::fs::read(
            crate::calendar_contract::contract_dir().join("fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let mut doc: Value = serde_json::from_slice(&raw).unwrap();
        let entries = doc["entries"].as_array_mut().unwrap();
        for axis in ["krx", "nxt"] {
            let template = entries
                .iter()
                .find(|row| {
                    row["entry"]["market"] == "kr"
                        && row["entry"]["venue"] == axis
                        && row["entry"]["date"] == "20261006"
                })
                .expect("kr 20261006 template")
                .clone();
            let mut clone = template;
            clone["entry"]["date"] = serde_json::json!("20260914");
            entries.push(clone);
        }
        std::fs::write(
            root.join("shared/wts-calendar.json"),
            serde_json::to_vec(&doc).unwrap(),
        )
        .unwrap();
        let root = root.to_str().unwrap();
        let at = |s: &str| DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        let path = "/uapi/domestic-stock/v1/trading/order-cash";
        let body = serde_json::json!({"ORD_DVSN":"00","EXCG_ID_DVSN_CD":"SOR"});
        // D517: wire SOR 는 양축이 모두 활성(krx regular ∩ nxt main)일 때만 허용한다.
        for blocked in [
            "2026-09-14T08:35:00+09:00",
            "2026-09-14T09:00:15+09:00",
            "2026-09-14T15:25:00+09:00",
            "2026-09-14T15:29:59+09:00",
            "2026-09-14T17:00:00+09:00",
        ] {
            assert!(
                resolve(root, path, "TTTC0012U", &body, at(blocked)).is_err(),
                "SOR must be blocked at {blocked}"
            );
        }
        let window = resolve(
            root,
            path,
            "TTTC0012U",
            &body,
            at("2026-09-14T10:00:00+09:00"),
        )
        .unwrap()
        .unwrap();
        assert_eq!(
            window.start_utc,
            at("2026-09-14T09:00:30+09:00").timestamp()
        );
        assert_eq!(window.end_utc, at("2026-09-14T15:20:00+09:00").timestamp());
    }

    /// D517: 한 축이 휴장이면 wire SOR 는 열린 축 하나로 진행하지 않고 차단한다.
    #[test]
    fn sor_domestic_blocks_when_one_axis_is_closed() {
        let test_temp = crate::test_temp::TestTempDir::new("sor-one-axis");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(root.join("shared")).unwrap();
        let raw = std::fs::read(
            crate::calendar_contract::contract_dir().join("fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let mut doc: Value = serde_json::from_slice(&raw).unwrap();
        // 20261006 템플릿 날짜만 있는 상태에서 20260914 에는 krx 만 복제 → nxt 항목 없음.
        let entries = doc["entries"].as_array_mut().unwrap();
        let mut clone = entries
            .iter()
            .find(|row| {
                row["entry"]["market"] == "kr"
                    && row["entry"]["venue"] == "krx"
                    && row["entry"]["date"] == "20261006"
            })
            .expect("kr krx template")
            .clone();
        clone["entry"]["date"] = serde_json::json!("20260914");
        entries.push(clone);
        std::fs::write(
            root.join("shared/wts-calendar.json"),
            serde_json::to_vec(&doc).unwrap(),
        )
        .unwrap();
        let root = root.to_str().unwrap();
        let at = |s: &str| DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        let path = "/uapi/domestic-stock/v1/trading/order-cash";
        let body = serde_json::json!({"ORD_DVSN":"00","EXCG_ID_DVSN_CD":"SOR"});
        assert!(resolve(
            root,
            path,
            "TTTC0012U",
            &body,
            at("2026-09-14T10:00:00+09:00")
        )
        .is_err());
    }

    /// DST 전환일 앞뒤에서 예약 마감(정규장 개장 10분 전, ET)이 chrono-tz 오프셋을 따른다.
    #[test]
    fn us_reservation_cutoff_follows_new_york_dst() {
        let at = |s: &str| DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        let body = serde_json::json!({"OVRS_EXCG_CD":"NASD"});
        // (마감 직전 KST 시각, 기대 마감 UTC)
        for (before, end_utc) in [
            ("2027-03-12T23:19:59+09:00", "2027-03-12T14:20:00Z"), // EST
            ("2027-03-15T22:19:59+09:00", "2027-03-15T13:20:00Z"), // EDT
            ("2027-11-05T22:19:59+09:00", "2027-11-05T13:20:00Z"), // EDT
            ("2027-11-08T23:19:59+09:00", "2027-11-08T14:20:00Z"), // EST
        ] {
            let now = at(before);
            let window = resolve_us_reservation(&body, now).unwrap();
            assert_eq!(window.end_utc, at(end_utc).timestamp(), "{before}");
            assert!(window.check(now).is_ok(), "{before}");
            let after = at(end_utc);
            assert!(window.check(after).is_err(), "{before} at cutoff");
        }
    }

    #[test]
    fn kis_stop_limit_uses_only_the_krx_regular_window() {
        let path = "/uapi/domestic-stock/v1/trading/order-cash";
        for (venue, axis, phase, expected) in [
            ("KRX", "krx", "regular", true),
            ("KRX", "krx", "opening_auction", false),
            ("KRX", "krx", "closing_auction", false),
            ("NXT", "nxt", "main", false),
            ("SOR", "krx", "regular", false),
        ] {
            let body = serde_json::json!({"ORD_DVSN":"22", "EXCG_ID_DVSN_CD":venue});
            assert_eq!(
                allowed("kis", true, axis, &body, path, phase),
                expected,
                "{venue}/{phase}"
            );
        }
    }

    /// 토스 국내 증권사 손절은 KRX 정규장 한정이다(toss_openapi.json:7704).
    /// 일반 토스 주문(손절 아님)은 기존 후보 창을 유지한다.
    #[test]
    fn gateway_kr_toss_broker_stop_is_krx_regular_only() {
        let test_temp = crate::test_temp::TestTempDir::new("wts-kr-toss-stop");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(root.join("shared")).unwrap();
        std::fs::write(
            root.join("shared/wts-calendar.json"),
            include_bytes!("../../contracts/fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let root = root.to_str().unwrap();
        let at = |s: &str| DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        let stop = serde_json::json!({"venue":"KRX","use_broker_stop":true});
        let w = for_gateway(root, "kr", "toss", &stop, at("2026-10-06T10:00:00+09:00")).unwrap();
        assert_eq!(w.end_utc, at("2026-10-06T15:20:00+09:00").timestamp());
        for time in [
            "2026-10-06T08:20:00+09:00",
            "2026-10-06T15:45:00+09:00",
            "2026-10-06T18:00:00+09:00",
            "2026-10-09T10:00:00+09:00",
        ] {
            assert!(for_gateway(root, "kr", "toss", &stop, at(time)).is_err(), "{time}");
            let numeric = serde_json::json!({"venue":"NXT","stop_price":101});
            assert!(for_gateway(root, "kr", "toss", &numeric, at(time)).is_err(), "numeric {time}");
        }
        // NXT 로 표기해도 손절은 KRX 정규장 창만 쓴다.
        let nxt = serde_json::json!({"venue":"NXT","use_broker_stop":true});
        assert!(for_gateway(root, "kr", "toss", &nxt, at("2026-10-06T18:00:00+09:00")).is_err());
        // 손절이 아닌 일반 주문은 기존 경로(시간외 허용 가능성)를 유지한다.
        let plain = serde_json::json!({"venue":"KRX"});
        assert!(for_gateway(root, "kr", "toss", &plain, at("2026-10-06T10:00:00+09:00")).is_ok());
    }

    #[test]
    fn order_window_calendar_contract_ordinary_early_close_and_unknown() {
        let test_temp = crate::test_temp::TestTempDir::new("wts-order-window");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(root.join("shared")).unwrap();
        std::fs::write(
            root.join("shared/wts-calendar.json"),
            include_bytes!("../../contracts/fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let path = "/uapi/domestic-stock/v1/trading/order-cash";
        let at = |s: &str| DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        let body = serde_json::json!({"ORD_DVSN":"00","EXCG_ID_DVSN_CD":"NXT"});
        let window = resolve(
            root.to_str().unwrap(),
            path,
            "TTTC0012U",
            &body,
            at("2026-10-06T19:59:59+09:00"),
        )
        .unwrap()
        .unwrap();
        assert_eq!(window.end_utc, at("2026-10-06T20:00:00+09:00").timestamp());
        assert!(window.check(at("2026-10-06T20:00:01+09:00")).is_err());
        let krx = serde_json::json!({"ORD_DVSN":"00","EXCG_ID_DVSN_CD":"KRX"});
        let w = resolve(
            root.to_str().unwrap(),
            path,
            "TTTC0012U",
            &krx,
            at("2026-10-06T15:19:59+09:00"),
        )
        .unwrap()
        .unwrap();
        assert_eq!(w.end_utc, at("2026-10-06T15:30:00+09:00").timestamp());
        let w = resolve(
            root.to_str().unwrap(),
            path,
            "TTTC0012U",
            &body,
            at("2026-10-06T15:30:01+09:00"),
        )
        .unwrap()
        .unwrap();
        assert_eq!(w.end_utc, at("2026-10-06T20:00:00+09:00").timestamp());
        assert!(resolve(
            root.to_str().unwrap(),
            path,
            "TTTC0012U",
            &body,
            at("2026-10-09T10:00:00+09:00")
        )
        .is_err());
        let us = "/uapi/overseas-stock/v1/trading/order";
        let body = serde_json::json!({"OVRS_EXCG_CD":"NASD"});
        let window = resolve(
            root.to_str().unwrap(),
            us,
            "TTTT1002U",
            &body,
            at("2026-11-27T12:59:59-05:00"),
        )
        .unwrap()
        .unwrap();
        assert_eq!(window.end_utc, at("2026-11-27T13:00:00-05:00").timestamp());
        assert!(window.check(at("2026-11-27T13:00:01-05:00")).is_err());
        std::fs::remove_file(root.join("shared/wts-calendar.json")).unwrap();
        assert!(resolve(
            root.to_str().unwrap(),
            us,
            "TTTT1002U",
            &body,
            at("2026-11-27T12:59:59-05:00")
        )
        .is_err());
    }

    /// 게이트웨이는 물리 전송 전에 브로커 주문창으로 한 번 더 막는다. 키움은
    /// ET 20:00~20:30 정산 공백에 창이 비어야 하고, 20:30 부터 열려야 한다.
    #[test]
    fn gateway_us_kiwoom_daytime_gap_is_rejected_before_send() {
        let test_temp = crate::test_temp::TestTempDir::new("wts-us-kiwoom-gap");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(root.join("shared")).unwrap();
        std::fs::write(
            root.join("shared/wts-calendar.json"),
            include_bytes!("../../contracts/fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let root = root.to_str().unwrap();
        let at = |s: &str| DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        let daytime = serde_json::json!({"OVRS_EXCG_CD":"NASD","session":"daytime"});
        // 2026-10-05 20:15 EDT (거래일 2026-10-06)
        assert!(for_gateway(
            root,
            "us",
            "kiwoom",
            &daytime,
            at("2026-10-05T20:15:00-04:00")
        )
        .is_err());
        // 20:30 개시
        let w = for_gateway(
            root,
            "us",
            "kiwoom",
            &daytime,
            at("2026-10-05T20:30:00-04:00"),
        )
        .unwrap();
        assert_eq!(w.start_utc, at("2026-10-05T20:30:00-04:00").timestamp());
        // 자정 너머 같은 거래일 창
        let w = for_gateway(
            root,
            "us",
            "kiwoom",
            &daytime,
            at("2026-10-06T00:30:00-04:00"),
        )
        .unwrap();
        assert_eq!(w.end_utc, at("2026-10-06T04:00:00-04:00").timestamp());
        // LS 주간거래 미지원
        assert!(for_gateway(root, "us", "ls", &daytime, at("2026-10-05T20:30:00-04:00")).is_err());
        // KIS EDT 는 KST 10:00(=21:00 ET) 전까지 미접수
        assert!(for_gateway(root, "us", "kis", &daytime, at("2026-10-05T20:30:00-04:00")).is_err());
        let w = for_gateway(root, "us", "kis", &daytime, at("2026-10-05T21:00:00-04:00")).unwrap();
        assert_eq!(w.start_utc, at("2026-10-05T21:00:00-04:00").timestamp());
        // 애프터 1초 전은 키움도 일반 주문 경로로 허용된다.
        let after = serde_json::json!({"OVRS_EXCG_CD":"NASD","session":"after"});
        let w = for_gateway(
            root,
            "us",
            "kiwoom",
            &after,
            at("2026-10-05T19:59:59-04:00"),
        )
        .unwrap();
        assert_eq!(w.end_utc, at("2026-10-05T20:00:00-04:00").timestamp());
    }

    /// 키움 미국 증권사 손절은 정규장 한정이다. 일반 지정가 주문은 기존대로 프리/애프터/주간 허용.
    #[test]
    fn gateway_us_kiwoom_broker_stop_is_regular_session_only() {
        let test_temp = crate::test_temp::TestTempDir::new("wts-us-kiwoom-stop");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(root.join("shared")).unwrap();
        std::fs::write(
            root.join("shared/wts-calendar.json"),
            include_bytes!("../../contracts/fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let root = root.to_str().unwrap();
        let at = |s: &str| DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        let stop = |session: &str| serde_json::json!({
            "OVRS_EXCG_CD":"NASD","session":session,"stop_price":"101.5","use_broker_stop":true
        });
        let w = for_gateway(root, "us", "kiwoom", &stop("regular"), at("2026-10-06T10:00:00-04:00")).unwrap();
        assert_eq!(w.end_utc, at("2026-10-06T16:00:00-04:00").timestamp());
        for (session, time) in [
            ("premarket", "2026-10-06T05:00:00-04:00"),
            ("after", "2026-10-06T17:00:00-04:00"),
            ("daytime", "2026-10-05T21:00:00-04:00"),
            ("daytime", "2026-10-06T01:00:00-04:00"),
            ("regular", "2026-10-05T20:15:00-04:00"),
        ] {
            assert!(for_gateway(root, "us", "kiwoom", &stop(session), at(time)).is_err(), "{session} {time}");
        }
        // numeric stop_price alone also selects the stop path; unknown exchange stays closed.
        let numeric = serde_json::json!({"OVRS_EXCG_CD":"NASD","stop_price":101.5});
        assert!(for_gateway(root, "us", "kiwoom", &numeric, at("2026-10-06T17:00:00-04:00")).is_err());
        // Ordinary limit orders keep the pre/after/daytime behaviour.
        let plain = |session: &str| serde_json::json!({"OVRS_EXCG_CD":"NASD","session":session});
        assert!(for_gateway(root, "us", "kiwoom", &plain("premarket"), at("2026-10-06T05:00:00-04:00")).is_ok());
        assert!(for_gateway(root, "us", "kiwoom", &plain("after"), at("2026-10-06T17:00:00-04:00")).is_ok());
        assert!(for_gateway(root, "us", "kiwoom", &plain("daytime"), at("2026-10-05T21:00:00-04:00")).is_ok());
    }

    /// 토스 미국 증권사 손절(조건주문)은 미국 달력상 열린 모든 세션에서 열리고
    /// 휴장·주말·세션 밖은 닫힌다. 키움 미국 손절은 정규장 한정 그대로다.
    #[test]
    fn gateway_us_toss_broker_stop_opens_every_trading_session_but_not_closed() {
        let test_temp = crate::test_temp::TestTempDir::new("wts-us-toss-stop");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(root.join("shared")).unwrap();
        std::fs::write(
            root.join("shared/wts-calendar.json"),
            include_bytes!("../../contracts/fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let root = root.to_str().unwrap();
        let at = |s: &str| DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        let stop = serde_json::json!({"OVRS_EXCG_CD":"NASD","stop_price":"101.5","use_broker_stop":true});
        for time in [
            "2026-10-05T21:00:00-04:00", // 주간
            "2026-10-06T05:00:00-04:00", // 프리
            "2026-10-06T10:00:00-04:00", // 정규
            "2026-10-06T17:00:00-04:00", // 애프터
        ] {
            assert!(for_gateway(root, "us", "toss", &stop, at(time)).is_ok(), "toss open {time}");
        }
        let w = for_gateway(root, "us", "toss", &stop, at("2026-10-06T10:00:00-04:00")).unwrap();
        assert_eq!(w.end_utc, at("2026-10-06T16:00:00-04:00").timestamp());
        for time in [
            "2026-10-10T10:00:00-04:00", // 토요일
            "2026-10-11T12:00:00-04:00", // 일요일 낮
            "2026-11-27T17:30:00-05:00", // O1: 조기 폐장일(Black Friday) 애프터 종료(17:00 ET) 이후
        ] {
            assert!(for_gateway(root, "us", "toss", &stop, at(time)).is_err(), "toss closed {time}");
        }
        let unknown = serde_json::json!({"OVRS_EXCG_CD":"KRX","stop_price":"101.5"});
        assert!(for_gateway(root, "us", "toss", &unknown, at("2026-10-06T10:00:00-04:00")).is_err());
        // kiwoom 은 여전히 정규장 한정이다.
        assert!(for_gateway(root, "us", "kiwoom", &stop, at("2026-10-06T05:00:00-04:00")).is_err());
    }

    /// 특별일 daytime_previous=[20:00,20:20) 는 키움 클리핑 후 빈 창이다.
    /// 그 후보 때문에 정상 정규장 요청까지 "invalid window" 로 죽으면 안 된다.
    #[test]
    fn gateway_us_kiwoom_clipped_empty_window_does_not_poison_regular() {
        use crate::calendar_contract::{boundary_proof_id, BoundaryOverrides};
        let test_temp = crate::test_temp::TestTempDir::new("wts-us-kiwoom-empty");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(root.join("shared")).unwrap();
        let raw = std::fs::read(
            crate::calendar_contract::contract_dir().join("fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let mut doc: Value = serde_json::from_slice(&raw).unwrap();
        let entries = doc["entries"].as_array_mut().unwrap();
        let target = entries
            .iter()
            .position(|row| row["entry"]["market"] == "us" && row["entry"]["date"] == "20261006")
            .expect("20261006 US entry");
        let mut special = entries
            .iter()
            .find(|row| row["entry"]["market"] == "us" && row["entry"]["date"] == "20261127")
            .expect("override fixture entry")
            .clone();
        special["entry"]["date"] = serde_json::json!("20261006");
        let sources: Vec<(String, String)> = {
            let proof = &special["entry"]["proof"];
            proof["source_refs"]
                .as_array()
                .unwrap()
                .iter()
                .zip(proof["source_row_hashes"].as_array().unwrap())
                .map(|(r, h)| {
                    (
                        r.as_str().unwrap().to_string(),
                        h.as_str().unwrap().to_string(),
                    )
                })
                .collect()
        };
        let mut overrides: BoundaryOverrides = serde_json::from_value(serde_json::json!({
            "timezone": "America/New_York",
            "windows": [
                {"window_code": "regular", "start": "09:30:00", "end": "16:00:00"},
                {"window_code": "daytime_previous", "start": "20:00:00", "end": "20:20:00"}
            ],
            "candle_slot_contract_sha256": crate::calendar_contract::Contract::load().unwrap().sha256,
            "boundary_proof_id": "0".repeat(64)
        }))
        .unwrap();
        overrides.boundary_proof_id =
            boundary_proof_id("us", "regular", "20261006", &overrides, &sources);
        special["entry"]["boundary_overrides"] = serde_json::to_value(&overrides).unwrap();
        entries[target] = special;
        std::fs::write(
            root.join("shared/wts-calendar.json"),
            serde_json::to_vec(&doc).unwrap(),
        )
        .unwrap();
        let root = root.to_str().unwrap();
        let at = |s: &str| DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        let daytime = serde_json::json!({"OVRS_EXCG_CD":"NASD","session":"daytime"});
        assert!(
            for_gateway(
                root,
                "us",
                "kiwoom",
                &daytime,
                at("2026-10-05T20:15:00-04:00")
            )
            .is_err(),
            "clipped empty daytime window must be rejected"
        );
        let regular = serde_json::json!({"OVRS_EXCG_CD":"NASD"});
        let w = for_gateway(
            root,
            "us",
            "kiwoom",
            &regular,
            at("2026-10-06T10:00:00-04:00"),
        )
        .expect("regular must survive the empty daytime candidate");
        assert_eq!(w.start_utc, at("2026-10-06T09:30:00-04:00").timestamp());
        assert_eq!(w.end_utc, at("2026-10-06T16:00:00-04:00").timestamp());
    }

    /// 20261006 템플릿을 지정 날짜로 복제한 달력 루트를 만든다.
    fn cm02_root(test_temp: &crate::test_temp::TestTempDir, dates: &[&str]) -> String {
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(root.join("shared")).unwrap();
        let raw = std::fs::read(
            crate::calendar_contract::contract_dir().join("fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let mut doc: Value = serde_json::from_slice(&raw).unwrap();
        let entries = doc["entries"].as_array_mut().unwrap();
        for date in dates {
            for axis in ["krx", "nxt"] {
                let mut clone = entries
                    .iter()
                    .find(|row| {
                        row["entry"]["market"] == "kr"
                            && row["entry"]["venue"] == axis
                            && row["entry"]["date"] == "20261006"
                    })
                    .expect("kr 20261006 template")
                    .clone();
                clone["entry"]["date"] = serde_json::json!(date);
                entries.push(clone);
            }
        }
        std::fs::write(
            root.join("shared/wts-calendar.json"),
            serde_json::to_vec(&doc).unwrap(),
        )
        .unwrap();
        root.to_str().unwrap().to_string()
    }

    fn gw(root: &str, provider: &str, at: &str, order: Value) -> Result<ExecutionWindow> {
        let now = DateTime::parse_from_rfc3339(at)
            .unwrap()
            .with_timezone(&Utc);
        for_gateway(root, "kr", provider, &order, now)
    }

    /// M5·D515~D518·N1: for_gateway 국내 경로는 공용 계약으로 wire 코드를 도출한다.
    #[test]
    fn for_gateway_domestic_uses_shared_contract() {
        let t = crate::test_temp::TestTempDir::new("cm02-for-gateway");
        let root = cm02_root(&t, &["20260904", "20260914"]);
        let at = |s: &str| {
            DateTime::parse_from_rfc3339(s)
                .unwrap()
                .with_timezone(&Utc)
                .timestamp()
        };
        // M5: 키움 15:45 시간외 종가는 지정가만(옛 KIS "06" 근사 제거).
        let w = gw(
            &root,
            "kiwoom",
            "2026-09-14T15:45:00+09:00",
            serde_json::json!({"venue":"KRX","order_type":"limit"}),
        )
        .unwrap();
        assert_eq!(w.end_utc, at("2026-09-14T16:00:00+09:00"));
        assert!(gw(
            &root,
            "kiwoom",
            "2026-09-14T15:45:00+09:00",
            serde_json::json!({"venue":"KRX","order_type":"market"})
        )
        .is_err());
        // D516: 키움 16:30 애프터마켓은 거래소 미지정 차단, NXT 지정가 허용.
        assert!(gw(
            &root,
            "kiwoom",
            "2026-09-14T16:30:00+09:00",
            serde_json::json!({"venue":"","order_type":"limit"})
        )
        .is_err());
        let w = gw(
            &root,
            "kiwoom",
            "2026-09-14T16:30:00+09:00",
            serde_json::json!({"venue":"NXT","order_type":"limit"}),
        )
        .unwrap();
        assert_eq!(w.end_utc, at("2026-09-14T20:00:00+09:00"));
        // 브로커 스톱: 키움 허용, LS 미지원.
        assert!(gw(
            &root,
            "kiwoom",
            "2026-09-14T10:00:00+09:00",
            serde_json::json!({"stop_price":70000})
        )
        .is_ok());
        assert!(gw(
            &root,
            "ls",
            "2026-09-14T10:00:00+09:00",
            serde_json::json!({"stop_price":70000})
        )
        .is_err());
        // KIS 16:30 애프터마켓: 지정가 "41" 허용, 시장가 차단.
        let w = gw(
            &root,
            "kis",
            "2026-09-14T16:30:00+09:00",
            serde_json::json!({"venue":"","order_type":"limit"}),
        )
        .unwrap();
        assert_eq!(w.end_utc, at("2026-09-14T20:00:00+09:00"));
        assert!(gw(
            &root,
            "kis",
            "2026-09-14T16:30:00+09:00",
            serde_json::json!({"venue":"","order_type":"market"})
        )
        .is_err());
        // D518: LS "82" 는 시행 전(09-04)만 허용.
        let w = gw(
            &root,
            "ls",
            "2026-09-04T17:00:00+09:00",
            serde_json::json!({"venue":"KRX","order_type":"limit"}),
        )
        .unwrap();
        assert_eq!(w.end_utc, at("2026-09-04T18:00:00+09:00"));
        assert!(gw(
            &root,
            "ls",
            "2026-09-14T17:00:00+09:00",
            serde_json::json!({"venue":"KRX","order_type":"limit"})
        )
        .is_err());
        // N1: 토스 15:29:59 는 KRX 15:30 상한(교차 병합 금지).
        let w = gw(
            &root,
            "toss",
            "2026-09-14T15:29:59+09:00",
            serde_json::json!({"venue":"","order_type":"limit"}),
        )
        .unwrap();
        assert_eq!(w.end_utc, at("2026-09-14T15:30:00+09:00"));
    }
}

/// Admission cap before gateway/venue waits. The gateway independently narrows
/// this signed session bound to its exact broker wire; it can never extend it.
pub(crate) fn for_gateway(
    root: &str,
    market: &str,
    provider: &str,
    order: &Value,
    now: DateTime<Utc>,
) -> Result<ExecutionWindow> {
    let raw = order.get("request").unwrap_or(order);
    let (path, tr, body) = match market {
        "kr" => {
            // M5: wire 거래소·전표 코드는 공용 계약(D515~D518)이 정한다.
            let axes = crate::order_api::project_domestic_calendar_axes(root, now.timestamp())
                .map_err(|_| guard::session_denial(false))?;
            let is_broker_stop = order["stop_price"].as_u64().unwrap_or(0) > 0
                || order["use_broker_stop"].as_bool() == Some(true);
            let requested_venue = order["venue"].as_str().unwrap_or("").trim();
            let order_type = match order["order_type"].as_str() {
                Some(t) => t,
                None => {
                    if matches!(order["ord_dvsn"].as_str(), Some("01" | "03" | "3")) {
                        "market"
                    } else {
                        "limit"
                    }
                }
            };
            let intent = order["intent"].as_str().unwrap_or("");
            let (wire_venue, wire_code) =
                crate::order_routing_contract::resolve_gateway_domestic_wire_kind(
                    provider,
                    &axes.krx_state,
                    &axes.krx_phase,
                    &axes.nxt_state,
                    &axes.nxt_phase,
                    axes.krx_pre_offhours_active,
                    order_type,
                    intent,
                    requested_venue,
                    is_broker_stop,
                )
                .map_err(|_| guard::session_denial(false))?;
            let body_venue = if provider == "toss" && wire_venue.is_empty() {
                "SOR"
            } else {
                wire_venue.as_str()
            };
            let body = serde_json::json!({"ORD_DVSN": wire_code, "EXCG_ID_DVSN_CD": body_venue});
            return resolve_inner(
                root,
                crate::kis_rest::order_path(),
                &body,
                Operation::New,
                now,
                provider,
            )
            .map_err(|_| guard::session_denial(false));
        }
        "us" => {
            let exchange = raw["OVRS_EXCG_CD"]
                .as_str()
                .context("US order exchange missing")?;
            // 미국 증권사 손절 허용 세션은 하드코딩하지 않고 공용 계약
            // (contracts/broker-stop-contract.json +
            // contracts/order-session-routing-contract.json
            // execution_window_allowlist.us.broker_special_codes)으로 판정한다:
            // - kiwoom/us "34" STOP LIMIT: 정규장 한정 fail-closed
            //   (docs/broker-apis/attachments/kiwoom/getApiInfoListAjax-20261111.json
            //    resp_data[299] ust20001, 공지 seqid=70)
            // - toss/us "STOP" 조건주문: 미국 달력 개장 전 세션
            //   (docs/broker-apis/toss_openapi.json POST /api/v1/conditional-orders)
            let stop_requested = order["use_broker_stop"].as_bool() == Some(true)
                || positive_stop_price(&order["stop_price"])
                || positive_stop_price(&raw["stop_price"]);
            if stop_requested {
                let Some(stop_code) =
                    core_engine_rust::broker_stop_contract::order_type_code(provider, "us")
                else {
                    return Err(guard::session_denial(false));
                };
                let exchange = match exchange {
                    "NASD" | "NYSE" | "AMEX" | "NAS" | "NYS" | "AMS" => exchange,
                    _ => return Err(guard::invalid()),
                };
                let broker = crate::us_session::broker_order_window_at(provider, now.timestamp());
                let broker_phase = if broker.daytime {
                    "daytime"
                } else {
                    broker.phase
                };
                anyhow::ensure!(
                    broker.open
                        && crate::order_routing_contract::execution_window_phase_allowed(
                            provider,
                            "us",
                            "regular",
                            "",
                            stop_code,
                            broker_phase,
                        ),
                    "broker stop session not allowed by contract"
                );
                (
                    if broker.daytime {
                        "/uapi/overseas-stock/v1/trading/daytime-order"
                    } else {
                        "/uapi/overseas-stock/v1/trading/order"
                    },
                    if broker.daytime {
                        "TTTS6036U"
                    } else {
                        "TTTT1002U"
                    },
                    serde_json::json!({"OVRS_EXCG_CD":exchange,"broker_stop_code":stop_code}),
                )
            } else {
                let daytime = raw["session"] == "daytime";
                (
                    if daytime {
                        "/uapi/overseas-stock/v1/trading/daytime-order"
                    } else {
                        "/uapi/overseas-stock/v1/trading/order"
                    },
                    if daytime { "TTTS6036U" } else { "TTTT1002U" },
                    serde_json::json!({"OVRS_EXCG_CD":exchange}),
                )
            }
        }
        _ => return Err(guard::invalid()),
    };
    // US 주문창은 실제 브로커 정책(키움 20:30 시작 등)으로 판정한다. 국내는
    // KIS 전표 경로 그대로다(브로커별 거래소/전표 코드는 Go 가 다시 좁힌다).
    let wire_provider = if market == "us" { provider } else { "kis" };
    resolve_for_provider(root, path, tr, &body, now, wire_provider)?
        .context("stock session window missing")
}

fn positive_stop_price(value: &Value) -> bool {
    value.as_f64().is_some_and(|v| v > 0.0)
        || value
            .as_str()
            .is_some_and(|v| v.trim().parse::<f64>().is_ok_and(|v| v.is_finite() && v > 0.0))
}

/// Same existing shared key as fill/N18, with a distinct purpose domain.
/// Callers sign and send these exact bytes; neither keys nor signatures are logged.
const GATEWAY_ORDER_INPUT_DOMAIN: &[u8] = b"mytradingdesk:n18:v1:watchbot-input:v1\0";
fn gateway_order_input_key() -> Result<Vec<u8>> {
    let path = std::env::var("FILL_STREAM_SECRET_FILE")
        .unwrap_or_else(|_| "/run/secrets/ls_coordinator_api_gateway".into());
    let key = std::fs::read(path)?;
    let key = key.trim_ascii().to_vec();
    anyhow::ensure!(
        key.len() >= 32 && key.len() <= 4096,
        "internal order authentication unavailable"
    );
    Ok(key)
}
pub(crate) fn sign_gateway_order_input(raw: &[u8]) -> Result<String> {
    let key = gateway_order_input_key()?;
    let mut message = GATEWAY_ORDER_INPUT_DOMAIN.to_vec();
    message.extend_from_slice(raw);
    Ok(crate::util::hmac_sha256_hex(&key, &message))
}
pub(crate) fn verify_gateway_order_input(raw: &[u8], signature: &str) -> Result<bool> {
    if hex::decode(signature).is_err() {
        return Ok(false);
    }
    let key = gateway_order_input_key()?;
    let mut message = GATEWAY_ORDER_INPUT_DOMAIN.to_vec();
    message.extend_from_slice(raw);
    Ok(crate::util::hmac_sha256_verify_hex(
        &key, &message, signature,
    ))
}

#[cfg(test)]
mod signing_tests {
    #[test]
    fn gateway_input_signature_purpose_matches_go_fixture() {
        let _guard = crate::history_cache::lock_owner_tests();
        let test_temp = crate::test_temp::TestTempDir::new("wts-input-sign");
        let dir = test_temp.path().to_path_buf();
        let path = dir.join("fixture-key");
        std::fs::write(&path, vec![b'k'; 64]).unwrap();
        let old = std::env::var_os("FILL_STREAM_SECRET_FILE");
        std::env::set_var("FILL_STREAM_SECRET_FILE", &path);
        let result = super::sign_gateway_order_input(br#"{"fixture":true}"#).unwrap();
        if let Some(old) = old {
            std::env::set_var("FILL_STREAM_SECRET_FILE", old)
        } else {
            std::env::remove_var("FILL_STREAM_SECRET_FILE")
        }
        assert!(
            result == "510a20a6c814941843759c9a3883f443bc8ae996e8662792c7406f5f04d3c21c",
            "signature purpose fixture mismatch"
        );
    }
}
