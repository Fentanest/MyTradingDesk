//! Read-only observations for the last-value display. No provider, ownership,
//! writer, cache repair or calendar admission is invoked here.
use super::*;
use axum::http::HeaderMap;
use hmac::{Hmac, Mac};
use sha2::Sha256;

#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Input {
    key: Key,
    as_of: DateTime<Utc>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    before: Option<NaiveDate>,
    limit: usize,
}

fn legacy_clock(path: &Path, before: Option<std::fs::Metadata>) -> Option<DateTime<Utc>> {
    let before = before?;
    let after = std::fs::metadata(path).ok()?;
    let modified = after.modified().ok()?;
    // A concurrent replacement must not give older bytes a newer clock.
    (before.len() == after.len() && before.modified().ok() == Some(modified))
        .then(|| modified.into())
}

fn read(root: &str, input: &Input) -> Result<Response> {
    input.key.validate()?;
    if !matches!(input.key.timeframe.as_str(), "D" | "3m") || !(1..=2).contains(&input.limit) {
        bail!("unsupported traded snapshot");
    }
    let request = Request {
        key: input.key.clone(),
        from: NaiveDate::MIN,
        to: NaiveDate::MAX,
        as_of: input.as_of,
        min_bars: 1,
    };
    let mut response = Response::new(&request);
    response.reason = Some("retained_traded_observations".into());
    let id = input.key.file_id()?;
    let dir = Path::new(root).join("history-cache");
    let path = dir.join(format!("{id}.json"));
    let (saved, observed_at) = if input.key.timeframe == "D" {
        let before = segments::observation_id(root, &input.key)?;
        let (legacy, legacy_observed, native) = {
            let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
            let meta = std::fs::metadata(&path).ok();
            let legacy = load_legacy_locked(&path, &input.key)?;
            let observed = legacy_clock(&path, meta);
            let native = segments::load_locked(root, &input.key, false)?;
            // The writable history path treats an invalid index as a cold read.
            // Retained observations distinguish damage from an absent coordinate.
            anyhow::ensure!(
                native.is_some()
                    || !dir
                        .join("segments-v1")
                        .join(&id)
                        .join("index.json")
                        .try_exists()?,
                "invalid native retained index"
            );
            (legacy, observed, native)
        };
        if let Some(native) = native {
            anyhow::ensure!(native.missing.is_empty(), "invalid native retained segment");
            let after = segments::observation_id(root, &input.key)?;
            let observed = if before == after {
                native.observed_at
            } else {
                None
            };
            (Some(merge_saved(native.saved, legacy)), observed)
        } else {
            (legacy, legacy_observed)
        }
    } else {
        let before = std::fs::metadata(&path).ok();
        (load(&path, &input.key)?, legacy_clock(&path, before))
    };
    if let Some(saved) = saved {
        for candle in saved.bars.iter().rev() {
            if candle.volume <= 0.0 || !candle.volume.is_finite() {
                continue;
            }
            if input.key.timeframe.ends_with('m') && candle.ts > input.as_of.timestamp() {
                continue;
            }
            let date = provider::bar_date(&input.key, candle.ts)?;
            if input.before.is_some_and(|before| date >= before) {
                continue;
            }
            response.bars.push(observed_bar_received(
                &request,
                *candle,
                saved.received_at.get(&candle.ts).copied(),
            )?);
            if response.bars.len() == input.limit {
                break;
            }
        }
        response.bars.reverse();
        response.cache_observed_at = observed_at;
    }
    Ok(response)
}

#[derive(Clone, Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Selection {
    before: Option<NaiveDate>,
    limit: usize,
}

const DOMAIN: &[u8] = b"wts-retained-observations-v1\n";
fn verify(key: &[u8], headers: &HeaderMap, input: &Input) -> bool {
    if key.len() < 32 {
        return false;
    }
    let Some(signature) = headers
        .get("X-MTD-Retained-Signature")
        .and_then(|s| s.to_str().ok())
        .and_then(|s| hex::decode(s).ok())
    else {
        return false;
    };
    let Ok(body) = serde_json::to_vec(input) else {
        return false;
    };
    let Ok(mut mac) = Hmac::<Sha256>::new_from_slice(key) else {
        return false;
    };
    mac.update(DOMAIN);
    mac.update(&body);
    mac.verify_slice(&signature).is_ok()
}
fn read_authorized(
    root: &str,
    key: &[u8],
    headers: &HeaderMap,
    input: &Input,
) -> Result<Json<Response>, (StatusCode, Json<serde_json::Value>)> {
    if !verify(key, headers, input) {
        return Err((
            StatusCode::UNAUTHORIZED,
            Json(serde_json::json!({"error":"internal caller required"})),
        ));
    }
    read(root, input).map(Json).map_err(|_| {
        (
            StatusCode::BAD_REQUEST,
            Json(serde_json::json!({"error":"invalid retained observation"})),
        )
    })
}
pub(crate) fn authorized(
    root: &str,
    headers: &HeaderMap,
    wire: &control::HttpRequest,
) -> Result<Json<Response>, (StatusCode, Json<serde_json::Value>)> {
    if wire.control.is_some() || wire.desk.is_some() || wire.display_acquisition.is_some() {
        return Err((
            StatusCode::BAD_REQUEST,
            Json(serde_json::json!({"error":"snapshot cannot collect or own a query"})),
        ));
    }
    let Some(selection) = &wire.retained_snapshot else {
        unreachable!()
    };
    let input = Input {
        key: wire.key.clone(),
        as_of: wire.as_of,
        before: selection.before,
        limit: selection.limit,
    };
    let path = std::env::var("N18_INTERNAL_AUTH_SECRET_FILE")
        .unwrap_or_else(|_| "/run/secrets/ls_coordinator_api_gateway".into());
    let Ok(key) = std::fs::read(path) else {
        return Err((
            StatusCode::SERVICE_UNAVAILABLE,
            Json(serde_json::json!({"error":"internal authentication unavailable"})),
        ));
    };
    read_authorized(root, key.trim_ascii(), headers, &input)
}

#[cfg(test)]
pub(super) fn read_for_test(root: &str, input: serde_json::Value) -> Result<Response> {
    read(root, &serde_json::from_value(input)?)
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn preopen_snapshot_excludes_zero_rows_and_never_changes_saved_data() {
        let root = std::env::temp_dir().join(format!(
            "traded-snapshot-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        for market in ["kr", "us"] {
            let key = Key {
                market: market.into(),
                axis: if market == "kr" { "J" } else { "NAS" }.into(),
                symbol: if market == "kr" { "000660" } else { "AAPL" }.into(),
                timeframe: "D".into(),
                adjusted: false,
                session: if market == "kr" { "J" } else { "regular" }.into(),
            };
            let ts = |day| {
                NaiveDate::from_ymd_opt(2026, 11, day)
                    .unwrap()
                    .and_hms_opt(0, 0, 0)
                    .unwrap()
                    .and_utc()
                    .timestamp()
            };
            let bars = vec![
                Candle::new(ts(10), 1212000., 1212000., 1212000., 1212000., 1.),
                Candle::new(ts(11), 1277000., 1277000., 1277000., 1277000., 3440919.),
                Candle::new(ts(12), 1277000., 1277000., 1277000., 1277000., 0.),
            ];
            let dir = root.join("history-cache");
            let path = dir.join(format!("{}.json", key.file_id().unwrap()));
            save(
                &dir,
                &path,
                &Saved {
                    key: key.clone(),
                    bars,
                    pending_before: None,
                    covered_from: None,
                    first_supplied_ts: None,
                    krx_finality_version: 0, received_at: BTreeMap::new(),
                },
            )
            .unwrap();
            let original = std::fs::read(&path).unwrap();
            let modified = std::fs::metadata(&path).unwrap().modified().unwrap();
            let mut input = Input {
                key,
                as_of: "2026-11-11T22:19:00Z".parse().unwrap(),
                before: None,
                limit: 2,
            };
            let result = read(root.to_str().unwrap(), &input).unwrap();
            assert_eq!(result.bars.len(), 2);
            assert_eq!(result.bars[1].candle.ts, ts(11));
            assert_eq!(result.bars[1].candle.close, 1277000.);
            assert_eq!(result.provider_calls, 0);
            assert_eq!(
                result.cache_observed_at,
                Some(DateTime::<Utc>::from(modified))
            );
            assert!(!result.verified);
            assert!(result.block_new_buy);
            input.before = NaiveDate::from_ymd_opt(2026, 11, 11);
            input.limit = 1;
            let prior = read(root.to_str().unwrap(), &input).unwrap();
            assert_eq!(prior.bars[0].candle.close, 1212000.);
            assert_eq!(std::fs::read(&path).unwrap(), original);
            assert_eq!(
                std::fs::metadata(&path).unwrap().modified().unwrap(),
                modified
            );
        }
        std::fs::remove_dir_all(root).unwrap();
    }
    #[test]
    fn internal_signature_is_required_and_bound_to_the_snapshot() {
        let input = Input {
            key: Key {
                market: "kr".into(),
                axis: "J".into(),
                symbol: "000660".into(),
                timeframe: "D".into(),
                adjusted: false,
                session: "J".into(),
            },
            as_of: "2026-11-11T22:19:00Z".parse().unwrap(),
            before: None,
            limit: 2,
        };
        let key = b"synthetic-retained-secret-32-bytes";
        let mut headers = HeaderMap::new();
        assert!(matches!(
            read_authorized("/nonexistent-retained-test", key, &headers, &input),
            Err((StatusCode::UNAUTHORIZED, _))
        ));
        let mut mac = Hmac::<Sha256>::new_from_slice(key).unwrap();
        mac.update(DOMAIN);
        mac.update(&serde_json::to_vec(&input).unwrap());
        let signature = hex::encode(mac.finalize().into_bytes());
        assert_eq!(
            signature,
            "5858d292d20b93b71a5b20fe94116a0b886dc58bf38a2d4ee1c42433d64ef311"
        );
        headers.insert("X-MTD-Retained-Signature", signature.parse().unwrap());
        assert!(verify(key, &headers, &input));
        assert!(
            read_authorized("/nonexistent-retained-test", key, &headers, &input)
                .unwrap()
                .0
                .bars
                .is_empty()
        );
        let changed = Input { limit: 1, ..input };
        assert!(!verify(key, &headers, &changed));
        assert!(!Path::new("/nonexistent-retained-test").exists());
    }
}
