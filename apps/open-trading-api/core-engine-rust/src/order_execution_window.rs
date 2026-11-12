//! Admission owns calendar I/O; the physical sender receives only immutable UTC bounds.
use crate::n18_order_guard::{self as guard, ExecutionWindow, Operation};
use anyhow::{Context, Result};
use chrono::{DateTime, NaiveDate, TimeZone, Utc};
use serde_json::Value;

pub(crate) fn resolve(
    root: &str,
    path: &str,
    tr: &str,
    body: &Value,
    now: DateTime<Utc>,
) -> Result<Option<ExecutionWindow>> {
    let (_, op) = guard::classify(path, tr, body)?;
    match guard::window_requirement(path, tr, body)? {
        guard::WindowRequirement::Cancel | guard::WindowRequirement::Undefined(_) => {
            return Ok(None)
        }
        guard::WindowRequirement::Required => {}
    }
    resolve_inner(root, path, body, op, now)
        .map(Some)
        .map_err(|_| guard::session_denial(false))
}

fn resolve_inner(
    root: &str,
    path: &str,
    body: &Value,
    op: Operation,
    now: DateTime<Utc>,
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
    let axes: &[&str] = if !domestic {
        &["regular"]
    } else {
        match venue {
            "KRX" => &["krx"],
            "NXT" => &["nxt"],
            "SOR" => &["krx", "nxt"],
            _ => anyhow::bail!("unknown venue"),
        }
    };
    let raw = std::fs::read(crate::calendar_contract::contract_dir().join(if domestic {
        "domestic-session-contract.json"
    } else {
        "us-session-contract.json"
    }))?;
    let document: Value = serde_json::from_slice(&raw)?;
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
            if !allowed(domestic, axis, body, path, code) {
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
            let window = ExecutionWindow {
                start_utc: epoch(start_day, start)?,
                end_utc: epoch(end_day, end)?,
            };
            if window.check(now).is_ok() {
                candidates.push(window);
            }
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
    let first = candidates
        .first()
        .copied()
        .context("no active order window")?;
    Ok(candidates.into_iter().fold(first, |a, b| ExecutionWindow {
        start_utc: a.start_utc.max(b.start_utc),
        end_utc: a.end_utc.min(b.end_utc),
    }))
}

fn allowed(domestic: bool, axis: &str, body: &Value, path: &str, code: &str) -> bool {
    if !domestic {
        return if path.contains("daytime-") {
            code.starts_with("daytime")
        } else {
            matches!(code, "premarket" | "regular" | "after")
        };
    }
    match body["ORD_DVSN"].as_str().unwrap_or("") {
        "05" => axis == "krx" && code == "pre_offhours_close",
        "06" => axis == "krx" && code == "post_offhours_close",
        "41" | "42" | "43" | "44" | "45" | "46" | "47" => {
            axis == "krx" && code == "krx_aftermarket"
        }
        "27" | "28" | "29" => axis == "nxt" && code == "pre",
        "00" | "01" | "02" | "03" | "04" | "11" | "12" | "13" | "14" | "15" | "16" => {
            if axis == "krx" {
                matches!(code, "opening_auction" | "regular" | "closing_auction")
            } else {
                matches!(code, "pre" | "main" | "after_execution")
            }
        }
        _ => false,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn order_window_calendar_contract_ordinary_early_close_and_unknown() {
        let unique = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let root =
            std::env::temp_dir().join(format!("wts-order-window-{}-{unique}", std::process::id()));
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
            "TTTC0802U",
            &body,
            at("2026-10-06T19:59:59+09:00"),
        )
        .unwrap()
        .unwrap();
        assert_eq!(window.end_utc, at("2026-10-06T20:00:00+09:00").timestamp());
        assert!(window.check(at("2026-10-06T20:00:01+09:00")).is_err());
        assert!(resolve(
            root.to_str().unwrap(),
            path,
            "TTTC0802U",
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
        std::fs::remove_dir_all(root).unwrap();
    }
}
