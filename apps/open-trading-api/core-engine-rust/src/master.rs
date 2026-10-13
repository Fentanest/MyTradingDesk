//! Domestic symbol master persistence.
//!
//! Runtime collection uses the official KIS zipped master files. They are the domestic
//! source that preserves the exchange, ETF/ETN, security-group and SPAC fields
//! needed by the feed. The old fixed-width parser remains only because the
//! transitional US KIS public-master reader reuses its ZIP primitive; domestic
//! collection downloads the two official KIS files once per KST calendar day.

use std::collections::{BTreeMap, BTreeSet};
use std::io::Read;
use std::path::Path;

use anyhow::{Context, Result};
use flate2::read::DeflateDecoder;
use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Symbol {
    pub code: String,
    pub name: String,
    pub market: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DomesticMasterSymbol {
    pub code: String,
    pub name: String,
    pub market: String,
    pub etf_gubun: String,
    pub security_group: String,
    pub is_spac: bool,
}

/// Append-only-in-meaning membership ledger for point-in-time backtests. The
/// current `symbols.json` remains a replaceable serving snapshot; this file is
/// the durable history and therefore never infers membership before its first
/// observed LS master snapshot.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct DomesticLifecycleLedger {
    pub schema_version: u32,
    pub updated_at: String,
    #[serde(default)]
    pub symbols: BTreeMap<String, DomesticLifecycleSymbol>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct DomesticLifecycleSymbol {
    pub code: String,
    #[serde(default)]
    pub generations: Vec<DomesticLifecycleGeneration>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DomesticLifecycleGeneration {
    pub generation: u32,
    pub name: String,
    pub market: String,
    pub etf_gubun: String,
    pub security_group: String,
    pub is_spac: bool,
    pub first_observed_at: String,
    pub last_observed_at: String,
    #[serde(default)]
    pub inactive_observed_at: Option<String>,
    #[serde(default)]
    pub relisted_after: Option<String>,
}

fn same_identity(left: &DomesticLifecycleGeneration, right: &DomesticMasterSymbol) -> bool {
    left.name == right.name
        && left.market == right.market
        && left.etf_gubun == right.etf_gubun
        && left.security_group == right.security_group
        && left.is_spac == right.is_spac
}

fn update_lifecycle_ledger(
    path: &Path,
    symbols: &[DomesticMasterSymbol],
    observed_at: &str,
) -> Result<()> {
    let lifecycle_path = path.with_file_name("symbol-lifecycle.json");
    let mut ledger = match std::fs::read_to_string(&lifecycle_path) {
        Ok(text) => serde_json::from_str::<DomesticLifecycleLedger>(&text)
            .with_context(|| format!("parse {}", lifecycle_path.display()))?,
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => DomesticLifecycleLedger {
            schema_version: 1,
            updated_at: observed_at.to_string(),
            symbols: BTreeMap::new(),
        },
        Err(error) => {
            return Err(error).with_context(|| format!("read {}", lifecycle_path.display()))
        }
    };
    if ledger.schema_version != 1 {
        anyhow::bail!(
            "unsupported symbol lifecycle schema {}",
            ledger.schema_version
        );
    }

    let active_codes = symbols
        .iter()
        .map(|row| row.code.as_str())
        .collect::<BTreeSet<_>>();
    if active_codes.len() != symbols.len() {
        anyhow::bail!("domestic master contains duplicate codes; lifecycle update refused");
    }
    for (code, entry) in &mut ledger.symbols {
        if active_codes.contains(code.as_str()) {
            continue;
        }
        if let Some(current) = entry.generations.last_mut() {
            if current.inactive_observed_at.is_none() {
                current.inactive_observed_at = Some(observed_at.to_string());
            }
        }
    }

    for row in symbols {
        let entry =
            ledger
                .symbols
                .entry(row.code.clone())
                .or_insert_with(|| DomesticLifecycleSymbol {
                    code: row.code.clone(),
                    generations: Vec::new(),
                });
        let same = entry
            .generations
            .last()
            .is_some_and(|generation| same_identity(generation, row));
        if same {
            let current = entry.generations.last_mut().expect("checked generation");
            if let Some(inactive_at) = current.inactive_observed_at.clone() {
                // Same identity disappeared and returned: preserve the closed
                // interval and start a new generation so a PIT query cannot
                // bridge the absence silently.
                let generation = current.generation.saturating_add(1);
                entry.generations.push(DomesticLifecycleGeneration {
                    generation,
                    name: row.name.clone(),
                    market: row.market.clone(),
                    etf_gubun: row.etf_gubun.clone(),
                    security_group: row.security_group.clone(),
                    is_spac: row.is_spac,
                    first_observed_at: observed_at.to_string(),
                    last_observed_at: observed_at.to_string(),
                    inactive_observed_at: None,
                    relisted_after: Some(inactive_at),
                });
            } else {
                current.last_observed_at = observed_at.to_string();
            }
            continue;
        }
        let next_generation = entry
            .generations
            .last()
            .map(|generation| generation.generation.saturating_add(1))
            .unwrap_or(1);
        if let Some(previous) = entry.generations.last_mut() {
            if previous.inactive_observed_at.is_none() {
                previous.inactive_observed_at = Some(observed_at.to_string());
            }
        }
        entry.generations.push(DomesticLifecycleGeneration {
            generation: next_generation,
            name: row.name.clone(),
            market: row.market.clone(),
            etf_gubun: row.etf_gubun.clone(),
            security_group: row.security_group.clone(),
            is_spac: row.is_spac,
            first_observed_at: observed_at.to_string(),
            last_observed_at: observed_at.to_string(),
            inactive_observed_at: None,
            relisted_after: None,
        });
    }
    ledger.updated_at = observed_at.to_string();
    let text = serde_json::to_string_pretty(&ledger)?;
    crate::backfill_util::write_atomic(&lifecycle_path, &text)
        .context("write symbol-lifecycle.json")
}

/// Return the one observed generation active at `at`. `None` is intentionally
/// ambiguous between inactive and pre-ledger history; callers that require PIT
/// membership must fail closed rather than backfill it from today's master.
pub fn lifecycle_generation_at<'a>(
    ledger: &'a DomesticLifecycleLedger,
    code: &str,
    at: &str,
) -> Option<&'a DomesticLifecycleGeneration> {
    let query = chrono::DateTime::parse_from_rfc3339(at).ok()?;
    ledger
        .symbols
        .get(code)?
        .generations
        .iter()
        .find(|generation| {
            let Ok(first) = chrono::DateTime::parse_from_rfc3339(&generation.first_observed_at)
            else {
                return false;
            };
            let before_inactive = generation
                .inactive_observed_at
                .as_deref()
                .map(chrono::DateTime::parse_from_rfc3339)
                .transpose()
                .ok()
                .flatten()
                .is_none_or(|inactive| query < inactive);
            first <= query && before_inactive
        })
}

/// 갱신을 받아들이는 최소 비율(직전 성공 건수 대비). `0` 으로 두면 검사를 끈다 —
/// 상장 규칙이 실제로 크게 바뀐 날의 운영 탈출구다.
///
/// 국장/미장 마스터가 같은 서버·같은 배치라 문턱도 하나로 둔다
/// ([`crate::us_master`] 가 거래소별 floor 에 그대로 쓴다).
pub(crate) fn sanity_min_ratio() -> f64 {
    std::env::var("SYMBOL_MASTER_SANITY_MIN_RATIO")
        .or_else(|_| std::env::var("KIS_MASTER_SANITY_MIN_RATIO"))
        .ok()
        .and_then(|v| v.trim().parse::<f64>().ok())
        .filter(|v| (0.0..=1.0).contains(v))
        .unwrap_or(0.7)
}

/// 서버가 빈/잘린 파일을 줬을 때 기존 명단을 `[]` 로 덮지 않게 막는다.
///
/// 이 방어가 없던 동안 실패 모드가 조용했다: 파싱 0건이면 `symbols.json` 이 빈
/// 배열이 되고, 그것을 읽는 국장 백필·랭킹 종목명 보강·게이트웨이 카탈로그가
/// 전부 "종목이 없다"로 동작한다.
fn guard_record_floor(path: &Path, next: usize) -> Result<()> {
    if next == 0 {
        anyhow::bail!(
            "마스터 파싱 결과가 0건 — {} 를 덮어쓰지 않는다",
            path.display()
        );
    }
    let prev = std::fs::read_to_string(path)
        .ok()
        .and_then(|t| serde_json::from_str::<Vec<Symbol>>(&t).ok())
        .map(|v| v.len())
        .unwrap_or(0);
    if prev == 0 {
        return Ok(()); // 최초 수집이거나 기존 파일이 이미 못 읽는 상태.
    }
    let ratio = sanity_min_ratio();
    let floor = (prev as f64 * ratio).round() as usize;
    if next < floor {
        anyhow::bail!(
            "마스터가 {next}건으로 직전 {prev}건 대비 {:.0}% 미만이다 — 기존 명단을 유지한다",
            ratio * 100.0
        );
    }
    Ok(())
}

/// Persist a symbol list as JSON for the Go gateway to read.
///
/// 원자적 쓰기(write→rename)다. `std::fs::write` 로 직접 쓰던 시절에는 쓰는 도중
/// 프로세스가 죽으면 잘린 JSON 이 남아 읽는 쪽이 통째로 빈 목록으로 떨어졌다.
#[cfg(test)]
pub fn write_json(path: &Path, symbols: &[Symbol]) -> Result<()> {
    guard_record_floor(path, symbols.len())?;
    let text = serde_json::to_string_pretty(symbols)?;
    crate::backfill_util::write_atomic(path, &text).context("write symbols.json")
}

pub fn write_domestic_json(path: &Path, symbols: &[DomesticMasterSymbol]) -> Result<()> {
    guard_record_floor(path, symbols.len())?;
    let observed_at = chrono::Utc::now().to_rfc3339();
    update_lifecycle_ledger(path, symbols, &observed_at)?;
    let text = serde_json::to_string_pretty(symbols)?;
    crate::backfill_util::write_atomic(path, &text).context("write symbols.json")
}

/// KIS 마스터 zip 은 항상 엔트리 1개짜리라, 두어 개 엔드포인트 때문에 `zip` 크레이트를
/// 끌어오는 대신 로컬 파일 헤더를 직접 읽는다.
///
/// 실측(2026-08-09) 4파일 전부 **DEFLATE(method=8)** 다 —
/// `kospi_code.mst.zip` / `nasmst.cod.zip` / `nysmst.cod.zip` / `amsmst.cod.zip`
/// 모두 `flag=0x0002, comp=8`. 예전 주석은 "STORED" 라고 적었는데 사실이 아니었고,
/// 실제로 도는 경로는 아래 `8` 분기다. STORED 분기는 방어적으로만 남겨 둔다.
///
/// 헤더의 `compressed_size` 를 믿을 수 있는 전제는 **데이터 디스크립터 비트가
/// 꺼져 있다**는 것이다(실측 4파일 모두 꺼짐). 켜져 있으면 크기 필드가 0 이라
/// 조용히 빈 본문을 읽게 되므로 그 자리에서 거절한다.
///
/// [`crate::us_master`] 가 미장 `.cod.zip` 3종에 그대로 재사용한다(엔트리 이름을
/// 보지 않으므로 대문자 `NASMST.COD` 든 소문자 `kospi_code.mst` 든 무관하다).
pub(crate) fn unzip_first_entry(data: &[u8]) -> Result<Vec<u8>> {
    // Local file header signature 0x04034b50.
    if data.len() < 30 || &data[0..4] != b"PK\x03\x04" {
        anyhow::bail!("not a ZIP archive (no PK header)");
    }
    let flags = u16::from_le_bytes([data[6], data[7]]);
    if flags & 0x08 != 0 {
        anyhow::bail!("zip local header has the data-descriptor bit set; size fields are unusable");
    }
    let compression = u16::from_le_bytes([data[8], data[9]]);
    let compressed_size = u32::from_le_bytes([data[18], data[19], data[20], data[21]]) as usize;
    let uncompressed_size = u32::from_le_bytes([data[22], data[23], data[24], data[25]]) as usize;
    let name_len = u16::from_le_bytes([data[26], data[27]]) as usize;
    let extra_len = u16::from_le_bytes([data[28], data[29]]) as usize;
    let body_start = 30 + name_len + extra_len;
    let body_end = body_start
        .checked_add(compressed_size)
        .context("zip header size overflow")?;
    if body_end > data.len() {
        anyhow::bail!(
            "zip body truncated: need {body_end} bytes, archive has {}",
            data.len()
        );
    }

    let body = &data[body_start..body_end];
    match compression {
        0 => Ok(body.to_vec()), // STORED
        8 => {
            // 헤더의 `uncompressed_size` 는 신뢰 대상이 아니라 힌트다 — 상한을 씌워
            // 손상된 값이 거대한 선할당을 만들지 못하게 한다(내용은 어차피 다 읽는다).
            const RESERVE_CAP: usize = 64 << 20;
            let reserve = uncompressed_size.max(body.len() * 2).min(RESERVE_CAP);
            let mut out = Vec::with_capacity(reserve);
            let mut decoder = DeflateDecoder::new(body);
            decoder.read_to_end(&mut out).context("inflate")?;
            Ok(out)
        }
        n => anyhow::bail!("unsupported zip compression method: {n}"),
    }
}

/// Parse one fixed-width KIS master file. Each line is a record; we extract
/// code (offset 0..9) and name (offset 21..61, 40-byte EUC-KR field).
///
/// The layout matches the official KIS `kospi_code.mst` / `kosdaq_code.mst`
/// specification: a fixed-width text file where the issuer name occupies
/// exactly 40 bytes after a 12-byte standard-code field.
#[cfg(test)]
pub fn parse_mst(bytes: &[u8], market: &'static str) -> Vec<Symbol> {
    let mut out = Vec::new();
    for line in bytes.split(|b| *b == b'\n') {
        if line.len() < 61 {
            continue;
        }
        let code = ascii_trim(&line[0..9]);
        if code.is_empty() {
            continue;
        }
        let name = decode_name(&line[21..61]);
        if name.is_empty() {
            continue;
        }
        out.push(Symbol {
            code,
            name,
            market: market.to_string(),
        });
    }
    out
}

#[cfg(test)]
fn ascii_trim(b: &[u8]) -> String {
    let s = String::from_utf8_lossy(b).trim().to_string();
    s
}

/// Decode a CP949 (Windows Korean) byte slice — KIS master files use this
/// legacy Korean encoding. `encoding_rs::EUC_KR` is the CP949 superset that
/// covers all KIS symbol names.
#[cfg(test)]
fn decode_name(b: &[u8]) -> String {
    let end = b
        .iter()
        .rposition(|&c| c != 0 && c != b' ')
        .map(|i| i + 1)
        .unwrap_or(0);
    let slice = &b[..end];
    let (decoded, _enc, _had_errors) = encoding_rs::EUC_KR.decode(slice);
    decoded.trim().to_string()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_synthetic_record() {
        // 9 chars code, 12 chars padding (=21 offset), 40 chars name
        let mut line = Vec::new();
        line.extend_from_slice(b"005930   "); // 9
        line.extend_from_slice(b"            "); // 12 padding → offset 21
        line.extend_from_slice(b"Samsung Electronics                     "); // 40
        line.push(b'\n');
        let parsed = parse_mst(&line, "KOSPI");
        assert_eq!(parsed.len(), 1);
        assert_eq!(parsed[0].code, "005930");
        assert!(parsed[0].name.contains("Samsung"));
    }

    #[test]
    fn skips_short_lines() {
        let line = b"short\n";
        assert!(parse_mst(line, "KOSPI").is_empty());
    }

    fn lifecycle_row(code: &str, name: &str, market: &str) -> DomesticMasterSymbol {
        DomesticMasterSymbol {
            code: code.to_string(),
            name: name.to_string(),
            market: market.to_string(),
            etf_gubun: "0".to_string(),
            security_group: "01".to_string(),
            is_spac: false,
        }
    }

    #[test]
    fn lifecycle_preserves_absence_relisting_and_code_reuse() {
        let dir = std::env::temp_dir().join(format!("symbol_lifecycle_{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let master_path = dir.join("symbols.json");

        update_lifecycle_ledger(
            &master_path,
            &[lifecycle_row("000001", "첫회사", "KOSPI")],
            "2026-01-01T00:00:00+00:00",
        )
        .unwrap();
        update_lifecycle_ledger(&master_path, &[], "2026-02-01T00:00:00+00:00").unwrap();
        update_lifecycle_ledger(
            &master_path,
            &[lifecycle_row("000001", "첫회사", "KOSPI")],
            "2026-03-01T00:00:00+00:00",
        )
        .unwrap();
        update_lifecycle_ledger(
            &master_path,
            &[lifecycle_row("000001", "새회사", "KOSDAQ")],
            "2026-04-01T00:00:00+00:00",
        )
        .unwrap();

        let ledger: DomesticLifecycleLedger = serde_json::from_str(
            &std::fs::read_to_string(dir.join("symbol-lifecycle.json")).unwrap(),
        )
        .unwrap();
        let generations = &ledger.symbols["000001"].generations;
        assert_eq!(generations.len(), 3);
        assert_eq!(
            generations[0].inactive_observed_at.as_deref(),
            Some("2026-02-01T00:00:00+00:00")
        );
        assert_eq!(
            generations[1].relisted_after.as_deref(),
            Some("2026-02-01T00:00:00+00:00")
        );
        assert_eq!(
            generations[1].inactive_observed_at.as_deref(),
            Some("2026-04-01T00:00:00+00:00")
        );
        assert_eq!(generations[2].name, "새회사");
        assert_eq!(generations[2].market, "KOSDAQ");
        assert!(lifecycle_generation_at(&ledger, "000001", "2025-12-31T23:59:59+00:00").is_none());
        assert!(lifecycle_generation_at(&ledger, "000001", "2026-02-15T00:00:00+00:00").is_none());
        assert_eq!(
            lifecycle_generation_at(&ledger, "000001", "2026-03-15T00:00:00+00:00")
                .map(|generation| generation.generation),
            Some(2)
        );
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn lifecycle_corruption_and_duplicate_master_fail_closed() {
        let dir =
            std::env::temp_dir().join(format!("symbol_lifecycle_invalid_{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let master_path = dir.join("symbols.json");
        std::fs::write(dir.join("symbol-lifecycle.json"), "{broken").unwrap();
        assert!(update_lifecycle_ledger(
            &master_path,
            &[lifecycle_row("000001", "첫회사", "KOSPI")],
            "2026-01-01T00:00:00+00:00",
        )
        .is_err());
        std::fs::remove_file(dir.join("symbol-lifecycle.json")).unwrap();
        let duplicate = lifecycle_row("000001", "첫회사", "KOSPI");
        assert!(update_lifecycle_ledger(
            &master_path,
            &[duplicate.clone(), duplicate],
            "2026-01-01T00:00:00+00:00",
        )
        .is_err());
        let _ = std::fs::remove_dir_all(dir);
    }

    /// 엔트리 1개짜리 STORED zip 조립(고정 픽스처 — 네트워크 비의존).
    pub(super) fn stored_zip(name: &str, body: &[u8], flags: u16) -> Vec<u8> {
        let mut v = Vec::new();
        v.extend_from_slice(b"PK\x03\x04");
        v.extend_from_slice(&20u16.to_le_bytes()); // version
        v.extend_from_slice(&flags.to_le_bytes()); // flags
        v.extend_from_slice(&0u16.to_le_bytes()); // compression = STORED
        v.extend_from_slice(&0u16.to_le_bytes()); // mod time
        v.extend_from_slice(&0u16.to_le_bytes()); // mod date
        v.extend_from_slice(&0u32.to_le_bytes()); // crc32
        v.extend_from_slice(&(body.len() as u32).to_le_bytes()); // compressed size
        v.extend_from_slice(&(body.len() as u32).to_le_bytes()); // uncompressed size
        v.extend_from_slice(&(name.len() as u16).to_le_bytes());
        v.extend_from_slice(&0u16.to_le_bytes()); // extra len
        v.extend_from_slice(name.as_bytes());
        v.extend_from_slice(body);
        v
    }

    #[test]
    fn unzips_single_stored_entry() {
        let zip = stored_zip("KOSPI_CODE.MST", b"hello", 0);
        assert_eq!(unzip_first_entry(&zip).unwrap(), b"hello");
    }

    #[test]
    fn rejects_data_descriptor_archives() {
        // 비트 3(0x08)이 켜지면 로컬 헤더의 크기 필드가 0 이라 조용히 빈 본문이 된다.
        let zip = stored_zip("X", b"hello", 0x0008);
        assert!(unzip_first_entry(&zip).is_err());
    }

    #[test]
    fn rejects_truncated_body() {
        let mut zip = stored_zip("X", b"hello", 0);
        zip.truncate(zip.len() - 2);
        assert!(unzip_first_entry(&zip).is_err());
    }

    #[test]
    fn rejects_non_zip() {
        assert!(unzip_first_entry(b"not a zip at all, really not").is_err());
    }

    fn sample(n: usize) -> Vec<Symbol> {
        (0..n)
            .map(|i| Symbol {
                code: format!("{i:06}"),
                name: format!("종목{i}"),
                market: "KOSPI".to_string(),
            })
            .collect()
    }

    #[test]
    fn write_json_keeps_existing_list_when_the_new_one_collapses() {
        let dir = std::env::temp_dir().join(format!("kis_master_floor_{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("symbols.json");

        write_json(&path, &sample(100)).expect("최초 수집");
        let before = std::fs::read_to_string(&path).unwrap();

        // 30% 로 쪼그라든 응답은 거부하고 기존 파일을 유지한다.
        assert!(write_json(&path, &sample(30)).is_err());
        assert_eq!(std::fs::read_to_string(&path).unwrap(), before);

        // 빈 응답도 거부한다.
        assert!(write_json(&path, &[]).is_err());
        assert_eq!(std::fs::read_to_string(&path).unwrap(), before);

        // 정상 범위의 변동은 받아들인다.
        write_json(&path, &sample(98)).expect("정상 변동");
        assert_eq!(
            serde_json::from_str::<Vec<Symbol>>(&std::fs::read_to_string(&path).unwrap())
                .unwrap()
                .len(),
            98
        );
        let _ = std::fs::remove_dir_all(&dir);
    }
}

// SPLIT-P3E: the existing core catalog collector remains the only downloader.
static KIS_MASTER_REFRESH: tokio::sync::Mutex<()> = tokio::sync::Mutex::const_new(());
pub async fn refresh_kis_domestic(http: &reqwest::Client, path: &Path) -> Result<usize> {
    refresh_kis_domestic_at(
        http,
        path,
        "https://new.real.download.dws.co.kr/common/master",
    )
    .await
}
async fn refresh_kis_domestic_at(http: &reqwest::Client, path: &Path, base: &str) -> Result<usize> {
    let _lock = KIS_MASTER_REFRESH.lock().await;
    let receipt = path.with_file_name("kis-master-date.txt");
    let today = crate::util::today_kst_yyyymmdd();
    if std::fs::read_to_string(&receipt).ok().as_deref() == Some(today.as_str()) {
        let rows: Vec<DomesticMasterSymbol> = serde_json::from_slice(&std::fs::read(path)?)?;
        if !rows.is_empty() {
            return Ok(rows.len());
        }
    }
    let mut symbols = Vec::new();
    for (file, market) in [
        ("kospi_code.mst.zip", "KOSPI"),
        ("kosdaq_code.mst.zip", "KOSDAQ"),
    ] {
        let bytes = http
            .get(format!("{base}/{file}"))
            .send()
            .await?
            .error_for_status()?
            .bytes()
            .await?;
        let mst = unzip_first_entry(&bytes)?;
        symbols.extend(parse_kis_domestic_master(&mst, market)?);
    }
    let unique: BTreeSet<_> = symbols.iter().map(|r| r.code.as_str()).collect();
    if unique.len() != symbols.len() {
        anyhow::bail!("KIS master contains duplicate codes");
    }
    write_domestic_json(path, &symbols)?;
    crate::backfill_util::write_atomic(&receipt, &today)?;
    Ok(symbols.len())
}

pub fn parse_kis_domestic_master(bytes: &[u8], market: &str) -> Result<Vec<DomesticMasterSymbol>> {
    // Official Python parsers split the decoded row at -228/-222, including LF.
    // Decode first: Korean names have variable CP949 byte width.
    let (decoded, _, errors) = encoding_rs::EUC_KR.decode(bytes);
    if errors {
        anyhow::bail!("invalid CP949 master");
    }
    let tail = match market {
        "KOSPI" => 228,
        "KOSDAQ" => 222,
        _ => anyhow::bail!("unsupported master market"),
    };
    let mut out = Vec::new();
    for line in decoded.split_inclusive('\n') {
        if line.trim().is_empty() {
            continue;
        }
        let chars: Vec<char> = line.chars().collect();
        if chars.len() < tail + 22 {
            anyhow::bail!("truncated KIS master record");
        }
        let start = chars.len() - tail;
        let raw_code = chars[..9].iter().collect::<String>();
        if !raw_code.is_ascii() {
            anyhow::bail!("invalid master code");
        }
        let mut code = raw_code.trim();
        // KIS prefixes ETNs with Q; the serving catalog uses the six digits.
        if code.len() == 7 && code.starts_with('Q') && code[1..].bytes().all(|b| b.is_ascii_digit())
        {
            code = &code[1..];
        }
        // Longer instruments (e.g. warrants) are outside the six-character catalog.
        if code.len() != 6 {
            continue;
        }
        if !code.bytes().all(|b| b.is_ascii_alphanumeric()) {
            anyhow::bail!("invalid master code");
        }
        let name = chars[21..start]
            .iter()
            .collect::<String>()
            .trim()
            .to_string();
        if name.is_empty() {
            anyhow::bail!("empty master name");
        }
        let group = chars[start..start + 2].iter().collect::<String>();
        // ETP product field: official width table index 12 (KOSPI), 8 (KOSDAQ).
        let etp = chars[start + if market == "KOSPI" { 22 } else { 18 }];
        let spac = chars[start + if market == "KOSPI" { 29 } else { 24 }];
        // Keep the serving catalog's LS classification contract for existing consumers.
        // KIS ETP 1/2 are ETF forms; 3/4 are ETN forms (not LS's 2=ETN).
        let etf_gubun = match etp {
            '1' | '2' => "1".to_string(),
            '3' | '4' => "2".to_string(),
            _ => etp.to_string(),
        };
        let security_group = match (group.as_str(), etp) {
            ("ST", '0') => "01".to_string(),
            ("EF" | "FE", '1' | '2') => "08".to_string(),
            (_, '3' | '4') => "15".to_string(),
            _ => group,
        };
        out.push(DomesticMasterSymbol {
            code: code.into(),
            name,
            market: market.into(),
            etf_gubun,
            security_group,
            is_spac: spac == 'Y',
        });
    }
    if out.is_empty() {
        anyhow::bail!("empty KIS master");
    }
    Ok(out)
}

#[cfg(test)]
mod p3e_tests {
    use super::*;

    fn kis_row_with_code(code: &str, group: &str, etp: char) -> Vec<u8> {
        let mut tail = vec!['0'; 227];
        tail[..2].copy_from_slice(&group.chars().collect::<Vec<_>>());
        tail[22] = etp;
        let text = format!(
            "{code:<9}KR7005930003삼성전자   {}\n",
            tail.into_iter().collect::<String>()
        );
        encoding_rs::EUC_KR.encode(&text).0.into_owned()
    }

    fn kis_row(group: &str, etp: char) -> Vec<u8> {
        kis_row_with_code("005930", group, etp)
    }

    #[test]
    fn p8_master_keeps_alphanumeric_codes_and_excludes_long_instruments() {
        let bytes = [
            kis_row_with_code("0001A0", "ST", '0'),
            kis_row_with_code("F70100034", "BC", '0'),
            kis_row_with_code("J0036221D", "SW", '0'),
        ]
        .concat();
        let rows = parse_kis_domestic_master(&bytes, "KOSPI").unwrap();
        assert_eq!(rows.len(), 1);
        assert_eq!(rows[0].code, "0001A0");
    }

    #[test]
    fn p8_master_rejects_non_ascii_code_before_length_exclusion() {
        let bytes = [kis_row("ST", '0'), kis_row_with_code("00001가", "ST", '0')].concat();
        assert!(parse_kis_domestic_master(&bytes, "KOSPI")
            .unwrap_err()
            .to_string()
            .contains("invalid master code"));
    }

    #[test]
    fn p8_master_preserves_failure_boundaries() {
        assert!(parse_kis_domestic_master(&[0xff], "KOSPI")
            .unwrap_err()
            .to_string()
            .contains("CP949"));
        assert!(parse_kis_domestic_master(b"short\n", "KOSPI")
            .unwrap_err()
            .to_string()
            .contains("truncated"));
        assert!(
            parse_kis_domestic_master(&kis_row_with_code("00593!", "ST", '0'), "KOSPI")
                .unwrap_err()
                .to_string()
                .contains("invalid master code")
        );
        let mut empty_name = kis_row("ST", '0');
        let name_end = empty_name.len() - 228;
        empty_name[21..name_end].fill(b' ');
        assert!(parse_kis_domestic_master(&empty_name, "KOSPI")
            .unwrap_err()
            .to_string()
            .contains("empty master name"));
        for bytes in [Vec::new(), kis_row_with_code("F70100034", "BC", '0')] {
            assert!(parse_kis_domestic_master(&bytes, "KOSPI")
                .unwrap_err()
                .to_string()
                .contains("empty KIS master"));
        }
    }

    #[test]
    fn p8_master_normalized_etn_collision_fails_existing_duplicate_guard() {
        let rows = parse_kis_domestic_master(
            &[
                kis_row_with_code("Q500067", "EN", '3'),
                kis_row_with_code("500067", "ST", '0'),
            ]
            .concat(),
            "KOSPI",
        )
        .unwrap();
        assert_eq!(rows[0].code, rows[1].code);
        let dir = std::env::temp_dir().join(format!("p8-master-duplicate-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("symbols.json");
        assert!(write_domestic_json(&path, &rows)
            .unwrap_err()
            .to_string()
            .contains("duplicate"));
        assert!(!path.exists());
        std::fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn p3e_f1_st_preserves_stock_classification_and_lifecycle_identity() {
        let row = parse_kis_domestic_master(&kis_row("ST", '0'), "KOSPI")
            .unwrap()
            .remove(0);
        // The order/portfolio consumer recognizes precisely this pair as stock.
        assert_eq!(
            (row.etf_gubun.as_str(), row.security_group.as_str()),
            ("0", "01")
        );
        let old = DomesticMasterSymbol {
            security_group: "01".into(),
            ..row.clone()
        };
        let dir = std::env::temp_dir().join(format!("p3e_f1_identity_{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("symbols.json");
        update_lifecycle_ledger(&path, &[old], "20261001").unwrap();
        update_lifecycle_ledger(&path, &[row], "20261002").unwrap();
        let ledger: DomesticLifecycleLedger =
            serde_json::from_slice(&std::fs::read(dir.join("symbol-lifecycle.json")).unwrap())
                .unwrap();
        assert_eq!(ledger.symbols["005930"].generations.len(), 1);
        std::fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn p3e_f1_etn_codes_use_existing_exclusion_classification() {
        for etp in ['3', '4'] {
            let row = parse_kis_domestic_master(&kis_row_with_code("Q500067", "EN", etp), "KOSPI")
                .unwrap()
                .remove(0);
            assert_eq!(row.code, "500067");
            // includeNoncommon=false excludes catalog ETF/ETN codes 1/2.
            assert_eq!(
                (row.etf_gubun.as_str(), row.security_group.as_str()),
                ("2", "15")
            );
        }
    }

    #[test]
    fn p3e_official_master_preserves_korean_names_etp_and_spac_flags() {
        for (market, width, etp, spac) in [("KOSPI", 227, 22, 29), ("KOSDAQ", 221, 18, 24)] {
            let mut tail = vec!['0'; width];
            tail[0] = 'E';
            tail[1] = 'F';
            tail[etp] = '2';
            tail[spac] = 'Y';
            let text = format!(
                "005930   KR7005930003삼성전자   {}\n",
                tail.into_iter().collect::<String>()
            );
            let (bytes, _, errors) = encoding_rs::EUC_KR.encode(&text);
            assert!(!errors);
            let rows = parse_kis_domestic_master(&bytes, market).unwrap();
            assert_eq!(rows.len(), 1);
            assert_eq!(rows[0].name, "삼성전자");
            assert_eq!(rows[0].etf_gubun, "1");
            assert_eq!(rows[0].security_group, "08");
            assert!(rows[0].is_spac);
        }
        assert!(parse_kis_domestic_master(b"short\n", "KOSPI").is_err());
    }
}

#[cfg(test)]
mod p3e_refresh_tests {
    use super::*;
    #[tokio::test]
    async fn p3e_master_downloads_both_official_files_once_per_day() {
        use std::sync::{
            atomic::{AtomicUsize, Ordering},
            Arc,
        };
        let requests = Arc::new(AtomicUsize::new(0));
        let seen = requests.clone();
        let app = axum::Router::new().route(
            "/:file",
            axum::routing::get(
                move |axum::extract::Path(file): axum::extract::Path<String>| {
                    let seen = seen.clone();
                    async move {
                        seen.fetch_add(1, Ordering::SeqCst);
                        let (code, width) = match file.as_str() {
                            "kospi_code.mst.zip" => ("005930", 227),
                            "kosdaq_code.mst.zip" => ("000660", 221),
                            _ => panic!("unexpected download"),
                        };
                        let text = format!("{code}   KR7005930003회사 {}\n", "0".repeat(width));
                        let (bytes, _, _) = encoding_rs::EUC_KR.encode(&text);
                        tests::stored_zip("master.mst", &bytes, 0)
                    }
                },
            ),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let root = std::env::temp_dir().join(format!("p3e-master-test-{}", std::process::id()));
        std::fs::create_dir_all(&root).unwrap();
        let path = root.join("symbols.json");
        let client = reqwest::Client::builder().no_proxy().build().unwrap();
        assert_eq!(
            refresh_kis_domestic_at(&client, &path, &base)
                .await
                .unwrap(),
            2
        );
        assert_eq!(
            refresh_kis_domestic_at(&client, &path, &base)
                .await
                .unwrap(),
            2
        );
        assert_eq!(requests.load(Ordering::SeqCst), 2);
        assert_eq!(
            std::fs::read_to_string(root.join("kis-master-date.txt")).unwrap(),
            crate::util::today_kst_yyyymmdd()
        );
        server.abort();
        std::fs::remove_dir_all(root).unwrap();
    }
}

struct LoadedSymbols {
    symbols: Vec<Symbol>,
}

/// Checked loader used by the incremental updater. Missing, unreadable, malformed,
/// and empty masters all block the scope before the first provider call.
fn load_symbols_checked(data_root: &str) -> Result<LoadedSymbols> {
    let path = std::path::Path::new(data_root).join("shared/catalog/kr/symbols.json");
    let bytes = std::fs::read(&path).with_context(|| format!("read {}", path.display()))?;
    let symbols = serde_json::from_slice::<Vec<Symbol>>(&bytes)
        .with_context(|| format!("parse {}", path.display()))?;
    if symbols.is_empty() {
        return Err(anyhow::anyhow!(
            "domestic symbol master contains zero symbols"
        ));
    }
    Ok(LoadedSymbols { symbols })
}

/// Compatibility projection for read/backfill consumers. The incremental updater
/// uses [`load_symbols_checked`] and therefore never turns this fallback into a
/// successful zero-task campaign.
pub(crate) fn load_symbols(data_root: &str) -> Vec<Symbol> {
    load_symbols_checked(data_root)
        .map(|loaded| loaded.symbols)
        .unwrap_or_default()
}
