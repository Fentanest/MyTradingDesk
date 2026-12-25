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
/// JSON 배열 길이 기준으로 `symbols.json`·`bonds.json`·`domestic-fo.json` 공용 보호에 쓴다.
pub(crate) fn guard_json_array_floor(path: &Path, next: usize, label: &str) -> Result<()> {
    guard_json_array_floor_with_ratio(path, next, label, sanity_min_ratio())
}

fn guard_json_array_floor_with_ratio(
    path: &Path,
    next: usize,
    label: &str,
    ratio: f64,
) -> Result<()> {
    if next == 0 {
        anyhow::bail!(
            "{label} 파싱 결과가 0건 — {} 를 덮어쓰지 않는다",
            path.display()
        );
    }
    let prev = std::fs::read_to_string(path)
        .ok()
        .and_then(|t| serde_json::from_str::<Vec<serde_json::Value>>(&t).ok())
        .map(|v| v.len())
        .unwrap_or(0);
    if prev == 0 {
        return Ok(()); // 최초 수집이거나 기존 파일이 이미 못 읽는 상태.
    }
    let floor = (prev as f64 * ratio).ceil() as usize;
    if next < floor {
        anyhow::bail!(
            "{label}가 {next}건으로 직전 {prev}건 대비 {:.0}% 미만이다 — 기존 명단을 유지한다",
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
    guard_json_array_floor(path, symbols.len(), "마스터")?;
    let text = serde_json::to_string_pretty(symbols)?;
    crate::backfill_util::write_atomic(path, &text).context("write symbols.json")
}

pub fn write_domestic_json(path: &Path, symbols: &[DomesticMasterSymbol]) -> Result<()> {
    guard_json_array_floor(path, symbols.len(), "마스터")?;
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
        let test_temp = crate::test_temp::TestTempDir::new("symbol_lifecycle");
        let dir = test_temp.path().to_path_buf();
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
    }

    #[test]
    fn lifecycle_corruption_and_duplicate_master_fail_closed() {
        let test_temp = crate::test_temp::TestTempDir::new("symbol_lifecycle_invalid");
        let dir = test_temp.path().to_path_buf();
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
        let test_temp = crate::test_temp::TestTempDir::new("kis_master_floor");
        let dir = test_temp.path().to_path_buf();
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

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DomesticBondMasterRecord {
    pub code: String,
    pub name: String,
    pub bond_type: String,
    pub bond_class_code: String,
    pub interest_class_code: String,
    pub listed_date: String,
    pub issue_date: String,
    pub maturity_date: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DomesticFOMasterRecord {
    pub code: String,
    pub standard_code: String,
    pub name: String,
    pub fo_subtype: String,
    pub option_type: String,
    pub is_spread: bool,
    pub strike_price: String,
    pub contract_month_code: String,
    pub underlying_code: String,
    pub underlying_name: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DomesticELWMasterRecord {
    pub code: String,
    pub standard_code: String,
    pub name: String,
    pub option_class_code: String,
    pub ko_barrier: String,
    pub is_basket: bool,
    pub underlying_codes: Vec<String>,
    pub issuer_name: String,
    pub issuer_code: String,
    pub strike_price: String,
    pub last_trade_date: String,
    pub days_remaining: String,
    pub right_type: String,
    pub payment_date: String,
}

fn write_bonds_json(path: &Path, bonds: &[DomesticBondMasterRecord]) -> Result<()> {
    guard_json_array_floor(path, bonds.len(), "마스터")?;
    let text = serde_json::to_string_pretty(bonds)?;
    crate::backfill_util::write_atomic(path, &text).context("write bonds.json")
}

fn write_domestic_fo_json(path: &Path, records: &[DomesticFOMasterRecord]) -> Result<()> {
    guard_json_array_floor(path, records.len(), "마스터")?;
    let text = serde_json::to_string_pretty(records)?;
    crate::backfill_util::write_atomic(path, &text).context("write domestic-fo.json")
}

static KIS_BONDS_MASTER_REFRESH: tokio::sync::Mutex<()> = tokio::sync::Mutex::const_new(());
static KIS_FO_MASTER_REFRESH: tokio::sync::Mutex<()> = tokio::sync::Mutex::const_new(());
static KIS_ELW_MASTER_REFRESH: tokio::sync::Mutex<()> = tokio::sync::Mutex::const_new(());

fn write_elw_json(path: &Path, records: &[DomesticELWMasterRecord]) -> Result<()> {
    guard_json_array_floor(path, records.len(), "마스터")?;
    let text = serde_json::to_string_pretty(records)?;
    crate::backfill_util::write_atomic(path, &text).context("write elw.json")
}

pub async fn refresh_kis_bonds(http: &reqwest::Client, path: &Path) -> Result<usize> {
    refresh_kis_bonds_at(
        http,
        path,
        "https://new.real.download.dws.co.kr/common/master",
    )
    .await
}

async fn refresh_kis_bonds_at(http: &reqwest::Client, path: &Path, base: &str) -> Result<usize> {
    let _lock = KIS_BONDS_MASTER_REFRESH.lock().await;
    let receipt = path.with_file_name("kis-bonds-date.txt");
    let today = crate::util::today_kst_yyyymmdd();
    if std::fs::read_to_string(&receipt).ok().as_deref() == Some(today.as_str()) {
        if let Ok(raw) = std::fs::read(path) {
            if let Ok(rows) = serde_json::from_slice::<Vec<DomesticBondMasterRecord>>(&raw) {
                if !rows.is_empty() {
                    return Ok(rows.len());
                }
            }
        }
    }
    let bytes = http
        .get(format!("{base}/bond_code.mst.zip"))
        .send()
        .await?
        .error_for_status()?
        .bytes()
        .await?;
    let mst = unzip_first_entry(&bytes)?;
    let bonds = parse_kis_bond_master(&mst)?;
    write_bonds_json(path, &bonds)?;
    crate::backfill_util::write_atomic(&receipt, &today)?;
    Ok(bonds.len())
}

pub async fn refresh_kis_domestic_fo(http: &reqwest::Client, path: &Path) -> Result<usize> {
    refresh_kis_domestic_fo_at(
        http,
        path,
        "https://new.real.download.dws.co.kr/common/master",
    )
    .await
}

async fn refresh_kis_domestic_fo_at(
    http: &reqwest::Client,
    path: &Path,
    base: &str,
) -> Result<usize> {
    let _lock = KIS_FO_MASTER_REFRESH.lock().await;
    let receipt = path.with_file_name("kis-fo-date.txt");
    let today = crate::util::today_kst_yyyymmdd();
    if std::fs::read_to_string(&receipt).ok().as_deref() == Some(today.as_str()) {
        if let Ok(raw) = std::fs::read(path) {
            if let Ok(rows) = serde_json::from_slice::<Vec<DomesticFOMasterRecord>>(&raw) {
                if !rows.is_empty() {
                    return Ok(rows.len());
                }
            }
        }
    }

    // Fail-closed across all three official domestic FO sources: every zip must
    // download and parse before existing domestic-fo.json is touched.
    let idx_bytes = http
        .get(format!("{base}/fo_idx_code_mts.mst.zip"))
        .send()
        .await?
        .error_for_status()?
        .bytes()
        .await?;
    let idx_rows = parse_kis_fo_index_master(&unzip_first_entry(&idx_bytes)?)?;

    let stk_bytes = http
        .get(format!("{base}/fo_stk_code_mts.mst.zip"))
        .send()
        .await?
        .error_for_status()?
        .bytes()
        .await?;
    let stk_rows = parse_kis_fo_stock_master(&unzip_first_entry(&stk_bytes)?)?;

    let com_bytes = http
        .get(format!("{base}/fo_com_code.mst.zip"))
        .send()
        .await?
        .error_for_status()?
        .bytes()
        .await?;
    let com_rows = parse_kis_fo_commodity_master(&unzip_first_entry(&com_bytes)?)?;

    let mut combined = Vec::with_capacity(idx_rows.len() + stk_rows.len() + com_rows.len());
    let mut seen = BTreeSet::new();
    for row in idx_rows
        .into_iter()
        .chain(stk_rows)
        .chain(com_rows)
    {
        if seen.insert(row.code.clone()) {
            combined.push(row);
        }
    }
    write_domestic_fo_json(path, &combined)?;
    crate::backfill_util::write_atomic(&receipt, &today)?;
    Ok(combined.len())
}

/// Row-level isolation counters shared by the KIS 상품군 master parsers: one bad
/// row must not discard the whole catalog. A file with zero usable rows still
/// fails closed, and the `guard_json_array_floor` guard still rejects a sharp
/// drop when many rows go bad.
#[derive(Default)]
struct RowIsolationStats {
    truncated: usize,
    invalid_cp949: usize,
    empty_fields: usize,
    first_reason: Option<String>,
}

impl RowIsolationStats {
    fn note(&mut self, reason: String) {
        if self.first_reason.is_none() {
            self.first_reason = Some(reason);
        }
    }

    fn record_truncated(&mut self, reason: impl Into<String>) {
        self.truncated += 1;
        self.note(reason.into());
    }

    fn record_invalid_cp949(&mut self, reason: impl Into<String>) {
        self.invalid_cp949 += 1;
        self.note(reason.into());
    }

    fn record_empty_fields(&mut self, reason: impl Into<String>) {
        self.empty_fields += 1;
        self.note(reason.into());
    }

    fn total(&self) -> usize {
        self.truncated + self.invalid_cp949 + self.empty_fields
    }

    /// Fail closed when nothing usable remains; otherwise keep the good rows
    /// and log one structured summary line for the skipped ones.
    fn finish<T>(self, master: &str, out: Vec<T>) -> Result<Vec<T>> {
        let skipped = self.total();
        if out.is_empty() {
            match &self.first_reason {
                Some(reason) if skipped > 0 => {
                    anyhow::bail!("empty {master} (skipped {skipped} rows: {reason})")
                }
                _ => anyhow::bail!("empty {master}"),
            }
        }
        if skipped > 0 {
            tracing::warn!(
                master,
                kept = out.len(),
                skipped,
                truncated = self.truncated,
                invalid_cp949 = self.invalid_cp949,
                empty_fields = self.empty_fields,
                sample_reason = self.first_reason.as_deref().unwrap_or(""),
                "KIS master rows skipped; kept the valid rows"
            );
        }
        Ok(out)
    }
}

/// `ST_BOND_CODE` fixed-width CP949 row: the real `bond_code.mst` rows are 107 bytes
/// (`[0..82]` parsed here, `[82..]` = sale_date/srfc_intrt/rdmt_rate blanks + a trailing
/// `'N'` flag). Offsets are byte offsets; trailing blanks must never be trimmed away
/// before slicing, because `F9MM` rows have blank dates and the tail is not name-relative.
const KIS_BOND_MIN_BYTES: usize = 82;

fn parse_kis_bond_row(line_bytes: &[u8]) -> Result<DomesticBondMasterRecord> {
    const CTX: &str = "bond master";
    Ok(DomesticBondMasterRecord {
        bond_type: decode_cp949_slice(&line_bytes[0..2], CTX)?,
        bond_class_code: decode_cp949_slice(&line_bytes[2..4], CTX)?,
        code: decode_cp949_slice(&line_bytes[4..16], CTX)?.to_uppercase(),
        name: decode_cp949_slice(&line_bytes[16..56], CTX)?,
        interest_class_code: decode_cp949_slice(&line_bytes[56..58], CTX)?,
        listed_date: decode_cp949_slice(&line_bytes[58..66], CTX)?,
        issue_date: decode_cp949_slice(&line_bytes[66..74], CTX)?,
        maturity_date: decode_cp949_slice(&line_bytes[74..82], CTX)?,
    })
}

pub fn parse_kis_bond_master(bytes: &[u8]) -> Result<Vec<DomesticBondMasterRecord>> {
    let mut out = Vec::new();
    let mut seen = BTreeSet::new();
    let mut stats = RowIsolationStats::default();
    for raw_line in bytes.split(|&b| b == b'\n') {
        let line_bytes = raw_line.strip_suffix(b"\r").unwrap_or(raw_line);
        if line_bytes.iter().all(|b| b.is_ascii_whitespace()) {
            continue;
        }
        if line_bytes.len() < KIS_BOND_MIN_BYTES {
            stats.record_truncated("truncated KIS bond master record");
            continue;
        }
        let record = match parse_kis_bond_row(line_bytes) {
            Ok(record) => record,
            Err(err) => {
                stats.record_invalid_cp949(err.to_string());
                continue;
            }
        };
        if record.code.is_empty() || record.name.is_empty() {
            stats.record_empty_fields("empty KIS bond master code/name");
            continue;
        }
        if !seen.insert(record.code.clone()) {
            continue;
        }
        out.push(record);
    }
    stats.finish("KIS bond master", out)
}

/// Collapses the per-row "unknown info_type" warnings of one FO master file
/// into a single summary line.
#[derive(Default)]
struct UnknownInfoTypes {
    count: usize,
    types: BTreeSet<String>,
    sample_code: Option<String>,
}

impl UnknownInfoTypes {
    fn record(&mut self, info_type: &str, code: &str) {
        self.count += 1;
        self.types.insert(info_type.to_string());
        if self.sample_code.is_none() {
            self.sample_code = Some(code.to_string());
        }
    }

    fn warn(&self, master: &str) {
        if self.count == 0 {
            return;
        }
        tracing::warn!(
            master,
            count = self.count,
            info_types = %self.types.iter().cloned().collect::<Vec<_>>().join(","),
            sample_code = self.sample_code.as_deref().unwrap_or(""),
            "unknown KIS FO info_type rows; classified conservatively"
        );
    }
}

fn infer_unknown_fo_option_type(name: &str, strike_price: &str) -> Option<&'static str> {
    let has_call_word = name.contains("콜") || name.split_whitespace().any(|tok| tok == "C");
    let has_put_word = name.contains("풋") || name.split_whitespace().any(|tok| tok == "P");
    if has_call_word && !has_put_word {
        return Some("call");
    }
    if has_put_word && !has_call_word {
        return Some("put");
    }
    let positive_strike = strike_price
        .trim()
        .parse::<f64>()
        .is_ok_and(|value| value > 0.0);
    if positive_strike {
        return Some("");
    }
    None
}

pub fn parse_kis_fo_index_master(bytes: &[u8]) -> Result<Vec<DomesticFOMasterRecord>> {
    let mut out = Vec::new();
    let mut seen = BTreeSet::new();
    let mut stats = RowIsolationStats::default();
    let mut unknown = UnknownInfoTypes::default();
    for raw_line in bytes.split(|&b| b == b'\n') {
        let line_bytes = raw_line.strip_suffix(b"\r").unwrap_or(raw_line);
        if line_bytes.iter().all(|b| b.is_ascii_whitespace()) {
            continue;
        }
        let (decoded, errors) = encoding_rs::EUC_KR.decode_without_bom_handling(line_bytes);
        if errors {
            stats.record_invalid_cp949("invalid CP949 index FO master");
            continue;
        }
        let cols: Vec<&str> = decoded.split('|').collect();
        if cols.len() < 9 {
            stats.record_truncated("truncated KIS index FO master record");
            continue;
        }
        let info_type = cols[0].trim();
        let code = cols[1].trim().to_uppercase();
        let standard_code = cols[2].trim().to_uppercase();
        let name = cols[3].trim().to_string();
        let strike_price = cols[5].trim().to_string();
        let contract_month_code = cols[6].trim().to_string();
        let underlying_code = cols[7].trim().to_uppercase();
        let underlying_name = cols[8].trim().to_string();
        if code.is_empty() || name.is_empty() {
            stats.record_empty_fields("invalid KIS index FO master record");
            continue;
        }
        let (fo_subtype, option_type, is_spread) = match info_type {
            "1" | "3" | "7" | "9" | "B" => ("domestic_index_future", "", false),
            "2" | "4" | "8" | "A" | "C" => ("domestic_index_future", "", true),
            "5" | "D" | "J" | "L" => ("domestic_index_option", "call", false),
            "6" | "E" | "K" | "M" => ("domestic_index_option", "put", false),
            other => {
                unknown.record(other, &code);
                if let Some(opt_type) = infer_unknown_fo_option_type(&name, &strike_price) {
                    ("domestic_index_option", opt_type, false)
                } else {
                    ("domestic_index_future", "", false)
                }
            }
        };
        if !seen.insert(code.clone()) {
            continue;
        }
        out.push(DomesticFOMasterRecord {
            code,
            standard_code,
            name,
            fo_subtype: fo_subtype.to_string(),
            option_type: option_type.to_string(),
            is_spread,
            strike_price,
            contract_month_code,
            underlying_code,
            underlying_name,
        });
    }
    unknown.warn("KIS index FO master");
    stats.finish("KIS index FO master", out)
}

pub fn parse_kis_fo_stock_master(bytes: &[u8]) -> Result<Vec<DomesticFOMasterRecord>> {
    let mut out = Vec::new();
    let mut seen = BTreeSet::new();
    let mut stats = RowIsolationStats::default();
    let mut unknown = UnknownInfoTypes::default();
    for raw_line in bytes.split(|&b| b == b'\n') {
        let line_bytes = raw_line.strip_suffix(b"\r").unwrap_or(raw_line);
        if line_bytes.iter().all(|b| b.is_ascii_whitespace()) {
            continue;
        }
        let (decoded, errors) = encoding_rs::EUC_KR.decode_without_bom_handling(line_bytes);
        if errors {
            stats.record_invalid_cp949("invalid CP949 stock FO master");
            continue;
        }
        let cols: Vec<&str> = decoded.split('|').collect();
        if cols.len() < 9 {
            stats.record_truncated("truncated KIS stock FO master record");
            continue;
        }
        let info_type = cols[0].trim();
        let code = cols[1].trim().to_uppercase();
        let standard_code = cols[2].trim().to_uppercase();
        let name = cols[3].trim().to_string();
        let strike_price = cols[5].trim().to_string();
        let contract_month_code = cols[6].trim().to_string();
        let underlying_code = cols[7].trim().to_uppercase();
        let underlying_name = cols[8].trim().to_string();
        if code.is_empty() || name.is_empty() {
            stats.record_empty_fields("invalid KIS stock FO master record");
            continue;
        }
        let (fo_subtype, option_type, is_spread) = match info_type {
            "1" | "3" => ("domestic_stock_future", "", false),
            "2" | "4" => ("domestic_stock_future", "", true),
            "5" => ("domestic_stock_option", "call", false),
            "6" => ("domestic_stock_option", "put", false),
            other => {
                unknown.record(other, &code);
                if let Some(opt_type) = infer_unknown_fo_option_type(&name, &strike_price) {
                    ("domestic_stock_option", opt_type, false)
                } else {
                    ("domestic_stock_future", "", false)
                }
            }
        };
        if !seen.insert(code.clone()) {
            continue;
        }
        out.push(DomesticFOMasterRecord {
            code,
            standard_code,
            name,
            fo_subtype: fo_subtype.to_string(),
            option_type: option_type.to_string(),
            is_spread,
            strike_price,
            contract_month_code,
            underlying_code,
            underlying_name,
        });
    }
    unknown.warn("KIS stock FO master");
    stats.finish("KIS stock FO master", out)
}

pub async fn refresh_kis_elw(http: &reqwest::Client, path: &Path) -> Result<usize> {
    refresh_kis_elw_at(
        http,
        path,
        "https://new.real.download.dws.co.kr/common/master",
    )
    .await
}

async fn refresh_kis_elw_at(http: &reqwest::Client, path: &Path, base: &str) -> Result<usize> {
    let _lock = KIS_ELW_MASTER_REFRESH.lock().await;
    let receipt = path.with_file_name("kis-elw-date.txt");
    let today = crate::util::today_kst_yyyymmdd();
    if std::fs::read_to_string(&receipt).ok().as_deref() == Some(today.as_str()) {
        if let Ok(raw) = std::fs::read(path) {
            if let Ok(rows) = serde_json::from_slice::<Vec<DomesticELWMasterRecord>>(&raw) {
                if !rows.is_empty() {
                    return Ok(rows.len());
                }
            }
        }
    }
    let bytes = http
        .get(format!("{base}/elw_code.mst.zip"))
        .send()
        .await?
        .error_for_status()?
        .bytes()
        .await?;
    let rows = parse_kis_elw_master(&unzip_first_entry(&bytes)?)?;
    write_elw_json(path, &rows)?;
    crate::backfill_util::write_atomic(&receipt, &today)?;
    Ok(rows.len())
}

/// Parse `elw_code.mst` (`ST_ELW_CODE`, 270 bytes/row) using raw CP949 fixed byte
/// offsets. The official Python sample slices decoded characters and has a
/// `row[-11:-110]` typo, so byte offsets are used instead.
fn parse_kis_elw_row(line: &[u8]) -> Result<DomesticELWMasterRecord> {
    const CTX: &str = "ELW master";
    let code = decode_cp949_slice(&line[0..9], CTX)?.to_uppercase();
    let standard_code = decode_cp949_slice(&line[9..21], CTX)?.to_uppercase();
    let name = decode_cp949_slice(&line[21..61], CTX)?;
    let option_class_code = decode_cp949_slice(&line[61..62], CTX)?;
    let ko_barrier = decode_cp949_slice(&line[62..75], CTX)?;
    let is_basket = decode_cp949_slice(&line[75..76], CTX)? == "Y";
    let mut underlying_codes = Vec::new();
    for slot in 0..5 {
        let start = 76 + slot * 9;
        let value = decode_cp949_slice(&line[start..start + 9], CTX)?.to_uppercase();
        if !value.is_empty() {
            underlying_codes.push(value);
        }
    }
    let issuer_name = decode_cp949_slice(&line[121..161], CTX)?;
    let issuer_code = decode_cp949_slice(&line[161..166], CTX)?;
    let strike_price = decode_cp949_slice(&line[166..175], CTX)?;
    let last_trade_date = decode_cp949_slice(&line[175..183], CTX)?;
    let days_remaining = decode_cp949_slice(&line[183..187], CTX)?;
    let right_type = decode_cp949_slice(&line[187..188], CTX)?.to_uppercase();
    let payment_date = decode_cp949_slice(&line[188..196], CTX)?;
    Ok(DomesticELWMasterRecord {
        code,
        standard_code,
        name,
        option_class_code,
        ko_barrier,
        is_basket,
        underlying_codes,
        issuer_name,
        issuer_code,
        strike_price,
        last_trade_date,
        days_remaining,
        right_type,
        payment_date,
    })
}

/// Row-isolated: a bad row is counted and skipped; only an all-bad file errors.
pub fn parse_kis_elw_master(bytes: &[u8]) -> Result<Vec<DomesticELWMasterRecord>> {
    let mut out = Vec::new();
    let mut seen = BTreeSet::new();
    let mut stats = RowIsolationStats::default();
    for raw_line in bytes.split(|&b| b == b'\n') {
        let mut line = raw_line;
        while let Some(rest) = line.strip_suffix(b"\r") {
            line = rest;
        }
        if line.iter().all(|b| b.is_ascii_whitespace()) {
            continue;
        }
        if line.len() < 196 {
            stats.record_truncated("truncated KIS ELW master record");
            continue;
        }
        let record = match parse_kis_elw_row(line) {
            Ok(record) => record,
            Err(err) => {
                stats.record_invalid_cp949(err.to_string());
                continue;
            }
        };
        if record.code.is_empty() || record.name.is_empty() {
            stats.record_empty_fields("empty KIS ELW master code/name");
            continue;
        }
        if !seen.insert(record.code.clone()) {
            continue;
        }
        out.push(record);
    }
    stats.finish("KIS ELW master", out)
}

fn decode_cp949_slice(slice: &[u8], context: &str) -> Result<String> {
    let (decoded, errors) = encoding_rs::EUC_KR.decode_without_bom_handling(slice);
    if errors {
        anyhow::bail!("invalid CP949 {context}");
    }
    Ok(decoded
        .trim_matches(|c: char| c.is_whitespace() || c == '\0')
        .to_string())
}

fn parse_kis_commodity_row(line_bytes: &[u8]) -> Result<DomesticFOMasterRecord> {
    let _com_type = decode_cp949_slice(&line_bytes[0..1], "commodity FO master")?;
    let info_type = decode_cp949_slice(&line_bytes[1..2], "commodity FO master")?;
    let code = decode_cp949_slice(&line_bytes[2..11], "commodity FO master")?.to_uppercase();
    let standard_code = decode_cp949_slice(&line_bytes[11..23], "commodity FO master")?.to_uppercase();
    let name = decode_cp949_slice(&line_bytes[23..63], "commodity FO master")?;
    let _atm_cls_code = decode_cp949_slice(&line_bytes[63..64], "commodity FO master")?;
    let strike_price = decode_cp949_slice(&line_bytes[64..72], "commodity FO master")?;
    let contract_month_code = decode_cp949_slice(&line_bytes[72..73], "commodity FO master")?;
    let underlying_code = decode_cp949_slice(&line_bytes[73..76], "commodity FO master")?.to_uppercase();
    let underlying_name = decode_cp949_slice(&line_bytes[76..], "commodity FO master")?;
    let option_type = match info_type.as_str() {
        "5" => "call",
        "6" => "put",
        _ => "",
    };
    let is_spread = info_type == "2";
    Ok(DomesticFOMasterRecord {
        code,
        standard_code,
        name,
        fo_subtype: "domestic_commodity_future".to_string(),
        option_type: option_type.to_string(),
        is_spread,
        strike_price,
        contract_month_code,
        underlying_code,
        underlying_name,
    })
}

/// Parse `fo_com_code.mst` using the raw CP949 fixed byte offsets from
/// `ST_FO_COM_CODE` (`종목마스터정보(상품선물옵션).h`) so Korean names longer
/// than 8 characters never shift into `atm_cls_code`/`acpr`/`mmsc_cls_code`.
pub fn parse_kis_fo_commodity_master(bytes: &[u8]) -> Result<Vec<DomesticFOMasterRecord>> {
    let mut out = Vec::new();
    let mut seen = BTreeSet::new();
    let mut stats = RowIsolationStats::default();
    for raw_line in bytes.split(|&b| b == b'\n') {
        let line_bytes = raw_line.strip_suffix(b"\r").unwrap_or(raw_line);
        if line_bytes.iter().all(|b| b.is_ascii_whitespace()) {
            continue;
        }
        if line_bytes.len() < 76 {
            stats.record_truncated("truncated KIS commodity FO master record");
            continue;
        }
        let record = match parse_kis_commodity_row(line_bytes) {
            Ok(record) => record,
            Err(err) => {
                stats.record_invalid_cp949(err.to_string());
                continue;
            }
        };
        if record.code.is_empty() || record.name.is_empty() {
            stats.record_empty_fields("invalid KIS commodity FO master record");
            continue;
        }
        if !seen.insert(record.code.clone()) {
            continue;
        }
        out.push(record);
    }
    stats.finish("KIS commodity FO master", out)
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
        let test_temp = crate::test_temp::TestTempDir::new("p8-master-duplicate");
        let dir = test_temp.path().to_path_buf();
        let path = dir.join("symbols.json");
        assert!(write_domestic_json(&path, &rows)
            .unwrap_err()
            .to_string()
            .contains("duplicate"));
        assert!(!path.exists());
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
        let test_temp = crate::test_temp::TestTempDir::new("p3e_f1_identity");
        let dir = test_temp.path().to_path_buf();
        let path = dir.join("symbols.json");
        update_lifecycle_ledger(&path, &[old], "20261001").unwrap();
        update_lifecycle_ledger(&path, &[row], "20261002").unwrap();
        let ledger: DomesticLifecycleLedger =
            serde_json::from_slice(&std::fs::read(dir.join("symbol-lifecycle.json")).unwrap())
                .unwrap();
        assert_eq!(ledger.symbols["005930"].generations.len(), 1);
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
        let test_temp = crate::test_temp::TestTempDir::new("p3e-master-test");
        let root = test_temp.path().to_path_buf();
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
    }
}

#[cfg(test)]
mod stage2_master_tests {
    use super::*;

    fn encode_cp949(text: &str) -> Vec<u8> {
        let (bytes, _, errors) = encoding_rs::EUC_KR.encode(text);
        assert!(!errors, "fixture must encode cleanly in CP949: {text}");
        bytes.into_owned()
    }

    fn pad_cp949(text: &str, width: usize) -> Vec<u8> {
        let mut bytes = encode_cp949(text);
        assert!(
            bytes.len() <= width,
            "CP949 bytes {} exceed fixed width {width}: {text}",
            bytes.len()
        );
        bytes.resize(width, b' ');
        bytes
    }

    /// Real `ST_BOND_CODE` layout: 107 bytes = 82 parsed + 24 blanks + `'N'` flag.
    fn bond_line(cols: [&str; 8]) -> Vec<u8> {
        let mut row = bond_line_82(cols);
        row.extend_from_slice(&[b' '; 24]);
        row.push(b'N');
        row.push(b'\n');
        assert_eq!(row.len(), 108);
        row
    }

    /// Minimal 82-byte row (no trailing 25 bytes).
    fn bond_line_82(cols: [&str; 8]) -> Vec<u8> {
        let [bond_type, cls, code, name, int_cls, listed, issue, maturity] = cols;
        let mut row = Vec::with_capacity(108);
        row.extend_from_slice(&pad_cp949(bond_type, 2));
        row.extend_from_slice(&pad_cp949(cls, 2));
        row.extend_from_slice(&pad_cp949(code, 12));
        row.extend_from_slice(&pad_cp949(name, 40));
        row.extend_from_slice(&pad_cp949(int_cls, 2));
        row.extend_from_slice(&pad_cp949(listed, 8));
        row.extend_from_slice(&pad_cp949(issue, 8));
        row.extend_from_slice(&pad_cp949(maturity, 8));
        assert_eq!(row.len(), 82);
        row
    }

    fn commodity_line(cols: [&str; 10]) -> Vec<u8> {
        let [com_type, info_type, shrn_iscd, stnd_iscd, kor_name, atm_cls, acpr, mmsc_cls, prod_no, prod_name] =
            cols;
        let mut row = Vec::with_capacity(117);
        row.extend_from_slice(&pad_cp949(com_type, 1));
        row.extend_from_slice(&pad_cp949(info_type, 1));
        row.extend_from_slice(&pad_cp949(shrn_iscd, 9));
        row.extend_from_slice(&pad_cp949(stnd_iscd, 12));
        row.extend_from_slice(&pad_cp949(kor_name, 40));
        row.extend_from_slice(&pad_cp949(atm_cls, 1));
        row.extend_from_slice(&pad_cp949(acpr, 8));
        row.extend_from_slice(&pad_cp949(mmsc_cls, 1));
        row.extend_from_slice(&pad_cp949(prod_no, 3));
        row.extend_from_slice(&pad_cp949(prod_name, 40));
        row.push(b'\n');
        assert_eq!(row.len(), 117);
        row
    }

    #[test]
    fn parses_kis_bond_master_deduplicates_and_rejects_short_rows() {
        let bytes = [
            bond_line([
                "C0",
                "GA",
                "kr2033022d33",
                "국고01125-3909(19-6)",
                "03",
                "20190910",
                "20190910",
                "20390910",
            ]),
            bond_line([
                "A0",
                "GA",
                "KR2033022D33",
                "국고01125-3909(중복)",
                "13",
                "20190910",
                "20190910",
                "20390910",
            ]),
            bond_line([
                "A0",
                "CA",
                "KR6005931D31",
                "삼성전자회사채100",
                "13",
                "20230315",
                "20230315",
                "20280315",
            ]),
        ]
        .concat();

        let rows = parse_kis_bond_master(&bytes).unwrap();
        assert_eq!(rows.len(), 2);
        assert_eq!(rows[0].code, "KR2033022D33");
        assert_eq!(rows[0].bond_type, "C0");
        assert_eq!(rows[0].bond_class_code, "GA");
        assert_eq!(rows[0].name, "국고01125-3909(19-6)");
        assert_eq!(rows[0].interest_class_code, "03");
        assert_eq!(rows[0].listed_date, "20190910");
        assert_eq!(rows[0].issue_date, "20190910");
        assert_eq!(rows[0].maturity_date, "20390910");
        assert_eq!(rows[1].code, "KR6005931D31");

        assert!(parse_kis_bond_master(b"short-bond-line\n")
            .unwrap_err()
            .to_string()
            .contains("truncated"));
        let mut bom_row = vec![0xff, 0xfe];
        bom_row.resize(107, b' ');
        assert!(parse_kis_bond_master(&bom_row)
            .unwrap_err()
            .to_string()
            .contains("CP949"));
    }

    #[test]
    fn bond_master_real_107_byte_rows_keep_dates_clear_of_trailing_flag() {
        // Real rows end with 24 blanks + 'N' (107 bytes, no '\n' on the last one).
        let mut a = bond_line(["F9", "02", "KR101701D716", "국민주택2종17-01", "12", "20170102", "20170131", "20270131"]);
        a.pop(); // drop '\n' -> `'N'` is the last byte of the 107-byte row
        let mut b = bond_line(["F9", "04", "KR6348371EB6", "엔켐14CB", "13", "20241202", "20241129", "20291129"]);
        b.pop();
        let bytes = [a, vec![b'\n'], b, vec![b'\n']].concat();
        let rows = parse_kis_bond_master(&bytes).unwrap();
        assert_eq!(rows.len(), 2);
        assert_eq!(rows[0].bond_type, "F9");
        assert_eq!(rows[0].bond_class_code, "02");
        assert_eq!(rows[0].code, "KR101701D716");
        assert_eq!(rows[0].name, "국민주택2종17-01");
        assert_eq!(rows[0].interest_class_code, "12");
        assert_eq!(rows[0].listed_date, "20170102");
        assert_eq!(rows[0].issue_date, "20170131");
        assert_eq!(rows[0].maturity_date, "20270131");
        assert_eq!(rows[1].code, "KR6348371EB6");
        assert_eq!(rows[1].name, "엔켐14CB");
        assert_eq!(rows[1].interest_class_code, "13");
        assert_eq!(rows[1].listed_date, "20241202");
        assert_eq!(rows[1].issue_date, "20241129");
        assert_eq!(rows[1].maturity_date, "20291129");
    }

    #[test]
    fn bond_master_f9mm_blank_date_row_is_not_truncated() {
        // `F9MML11         서울도철등당월물` + blanks = 107 bytes; every field after name is blank.
        let mut row = encode_cp949("F9MML11         서울도철등당월물");
        assert!(row.len() < 107);
        row.resize(107, b' ');
        row.push(b'\n');
        let rows = parse_kis_bond_master(&row).unwrap();
        assert_eq!(rows.len(), 1);
        assert_eq!(rows[0].bond_type, "F9");
        assert_eq!(rows[0].bond_class_code, "MM");
        assert_eq!(rows[0].code, "L11");
        assert_eq!(rows[0].name, "서울도철등당월물");
        assert_eq!(rows[0].interest_class_code, "");
        assert_eq!(rows[0].listed_date, "");
        assert_eq!(rows[0].issue_date, "");
        assert_eq!(rows[0].maturity_date, "");
    }

    #[test]
    fn bond_master_full_width_name_and_minimal_82_byte_row_keep_offsets() {
        let full_name = "가나다라마바사아자차카타파하거너더러머버"; // 20 Hangul = 40 CP949 bytes
        assert_eq!(encode_cp949(full_name).len(), 40);
        let bytes = [
            bond_line(["A0", "CA", "KR6005931D31", full_name, "13", "20230315", "20230316", "20280317"]),
            bond_line_82(["C0", "GA", "KR2033022D33", "최소행", "03", "20190910", "20190911", "20390912"]),
        ]
        .concat();
        let rows = parse_kis_bond_master(&bytes).unwrap();
        assert_eq!(rows.len(), 2);
        assert_eq!(rows[0].name, full_name);
        assert_eq!(rows[0].interest_class_code, "13");
        assert_eq!(rows[0].listed_date, "20230315");
        assert_eq!(rows[0].issue_date, "20230316");
        assert_eq!(rows[0].maturity_date, "20280317");
        assert_eq!(rows[1].name, "최소행");
        assert_eq!(rows[1].interest_class_code, "03");
        assert_eq!(rows[1].listed_date, "20190910");
        assert_eq!(rows[1].issue_date, "20190911");
        assert_eq!(rows[1].maturity_date, "20390912");
    }

    #[test]
    fn parses_kis_fo_index_master_info_types() {
        let lines = [
            "1|101W09|KR4101W90001|코스피200 F 202609|0|0.00|1|2001|코스피200",
            "2|401W09W12|KR4401W90001|코스피200 SP|0|0.00|1|2001|코스피200",
            "5|201W09440|KR4201W94401|코스피200 C 202609 440.0|1|440.00|1|2001|코스피200",
            "6|301W09440|KR4301W94401|코스피200 P 202609 440.0|2|440.00|1|2001|코스피200",
            "B|A05609|KR4A05690001|미니코스피200 F 202609|0|0.00|1|2001|코스피200",
            "C|405W09W12|KR4405W90001|미니코스피200 SP|0|0.00|1|2001|코스피200",
            "D|205W09440|KR4205W94401|미니코스피200 콜|1|440.00|1|2001|코스피200",
            "E|305W09440|KR4305W94401|미니코스피200 풋|3|440.00|1|2001|코스피200",
            "J|206W09150|KR4206W91501|코스닥150 콜|1|150.00|1|3001|코스닥150",
            "K|306W09150|KR4306W91501|코스닥150 풋|3|150.00|1|3001|코스닥150",
            "L|209W09440|KR4209W94401|위클리 콜|1|440.00|1|2001|코스피200",
            "M|309W09440|KR4309W94401|위클리 풋|3|440.00|1|2001|코스피200",
            "Z|A09999|KR4A09990001|신규지수선물 KOSPI200|0|0.00|2|2001|코스피200",
        ]
        .join("\n");
        let rows = parse_kis_fo_index_master(&encode_cp949(&lines)).unwrap();
        assert_eq!(rows.len(), 13);

        let by_code: BTreeMap<_, _> = rows.iter().map(|r| (r.code.as_str(), r)).collect();
        assert_eq!(by_code["101W09"].fo_subtype, "domestic_index_future");
        assert_eq!(by_code["101W09"].option_type, "");
        assert!(!by_code["101W09"].is_spread);

        assert_eq!(by_code["401W09W12"].fo_subtype, "domestic_index_future");
        assert!(by_code["401W09W12"].is_spread);

        assert_eq!(by_code["201W09440"].fo_subtype, "domestic_index_option");
        assert_eq!(by_code["201W09440"].option_type, "call");
        assert_eq!(by_code["201W09440"].strike_price, "440.00");

        assert_eq!(by_code["301W09440"].fo_subtype, "domestic_index_option");
        assert_eq!(by_code["301W09440"].option_type, "put");

        assert_eq!(by_code["A05609"].fo_subtype, "domestic_index_future");
        assert!(by_code["405W09W12"].is_spread);
        assert_eq!(by_code["205W09440"].option_type, "call");
        assert_eq!(by_code["305W09440"].option_type, "put");
        assert_eq!(by_code["206W09150"].option_type, "call");
        assert_eq!(by_code["306W09150"].option_type, "put");
        assert_eq!(by_code["209W09440"].option_type, "call");
        assert_eq!(by_code["309W09440"].option_type, "put");
        // Unknown info_type with KOSPI in name and 0 strike must stay future (not misread 'P' in KOSPI as put).
        assert_eq!(by_code["A09999"].fo_subtype, "domestic_index_future");

        assert!(parse_kis_fo_index_master(b"1|only|few|cols\n")
            .unwrap_err()
            .to_string()
            .contains("truncated"));
    }

    #[test]
    fn parses_kis_fo_stock_master_info_types() {
        let lines = [
            "1|111W09|KR4111W90001|삼성전자 F 202609|0|0|1|005930|삼성전자",
            "2|411W09W12|KR4411W90001|삼성전자 SP|0|0|1|005930|삼성전자",
            "3|1A1W09|KR41A1W90001|에코프로 F 202609|0|0|1|086520|에코프로",
            "4|4A1W09W12|KR44A1W90001|에코프로 SP|0|0|1|086520|에코프로",
            "5|211W09700|KR4211W97001|삼성전자 콜|1|70000|1|005930|삼성전자",
            "6|311W09700|KR4311W97001|삼성전자 풋|3|70000|1|005930|삼성전자",
        ]
        .join("\n");
        let rows = parse_kis_fo_stock_master(&encode_cp949(&lines)).unwrap();
        assert_eq!(rows.len(), 6);
        assert_eq!(rows[0].fo_subtype, "domestic_stock_future");
        assert!(!rows[0].is_spread);
        assert!(rows[1].is_spread);
        assert_eq!(rows[2].fo_subtype, "domestic_stock_future");
        assert!(rows[3].is_spread);
        assert_eq!(rows[4].fo_subtype, "domestic_stock_option");
        assert_eq!(rows[4].option_type, "call");
        assert_eq!(rows[5].fo_subtype, "domestic_stock_option");
        assert_eq!(rows[5].option_type, "put");

        assert!(parse_kis_fo_stock_master(b"1|too|short\n")
            .unwrap_err()
            .to_string()
            .contains("truncated"));
    }

    #[test]
    fn parses_kis_fo_commodity_master_with_ten_plus_korean_chars_without_shift() {
        // 13 Korean chars = 26 CP949 bytes inside 40-byte kor_name [23..63].
        // Char slicing at 55 would encroach on atm/acpr/mmsc; raw byte offsets stay exact.
        let long_korean_name = "미국달러선물최근월물테스트";
        assert!(long_korean_name.chars().count() >= 10);

        let bytes = [
            commodity_line([
                "2",
                "1",
                "175W09",
                "KR4175W90001",
                long_korean_name,
                "0",
                "0.00",
                "1",
                "USD",
                "미국달러",
            ]),
            commodity_line([
                "1",
                "2",
                "465W09W12",
                "KR4465W90001",
                "삼년국채선물스프레드테스트종목",
                "0",
                "0.00",
                "1",
                "B03",
                "3년국채",
            ]),
            commodity_line([
                "2",
                "5",
                "275W09135",
                "KR4275W91351",
                "미국달러콜옵션행사테스트종목명",
                "1",
                "1350.00",
                "2",
                "USD",
                "미국달러",
            ]),
        ]
        .concat();

        let rows = parse_kis_fo_commodity_master(&bytes).unwrap();
        assert_eq!(rows.len(), 3);

        assert_eq!(rows[0].code, "175W09");
        assert_eq!(rows[0].standard_code, "KR4175W90001");
        assert_eq!(rows[0].name, long_korean_name);
        assert_eq!(rows[0].fo_subtype, "domestic_commodity_future");
        assert_eq!(rows[0].option_type, "");
        assert!(!rows[0].is_spread);
        assert_eq!(rows[0].strike_price, "0.00");
        assert_eq!(rows[0].contract_month_code, "1");
        assert_eq!(rows[0].underlying_code, "USD");
        assert_eq!(rows[0].underlying_name, "미국달러");

        assert!(rows[1].is_spread);
        assert_eq!(rows[1].underlying_code, "B03");
        assert_eq!(rows[1].underlying_name, "3년국채");

        assert_eq!(rows[2].option_type, "call");
        assert_eq!(rows[2].strike_price, "1350.00");
        assert_eq!(rows[2].contract_month_code, "2");

        assert!(parse_kis_fo_commodity_master(b"short-commodity-line\n")
            .unwrap_err()
            .to_string()
            .contains("truncated"));
        let mut bad_cp949 = vec![b' '; 80];
        bad_cp949[23] = 0xff;
        assert!(parse_kis_fo_commodity_master(&bad_cp949)
            .unwrap_err()
            .to_string()
            .contains("CP949"));
    }

    #[test]
    fn guard_json_array_floor_protects_bonds_and_fo_catalogs() {
        let test_temp = crate::test_temp::TestTempDir::new("stage2_floor_guard");
        let dir = test_temp.path().to_path_buf();
        std::fs::create_dir_all(&dir).unwrap();

        let bonds_path = dir.join("bonds.json");
        let initial_bonds: Vec<DomesticBondMasterRecord> = (0..10)
            .map(|i| DomesticBondMasterRecord {
                code: format!("KR2033022D{i:02}"),
                name: format!("국고채{i}"),
                bond_type: "C0".to_string(),
                bond_class_code: "GA".to_string(),
                interest_class_code: "03".to_string(),
                listed_date: "20200101".to_string(),
                issue_date: "20200101".to_string(),
                maturity_date: "20300101".to_string(),
            })
            .collect();
        write_bonds_json(&bonds_path, &initial_bonds).unwrap();
        let before = std::fs::read_to_string(&bonds_path).unwrap();

        assert!(write_bonds_json(&bonds_path, &[]).is_err());
        assert!(write_bonds_json(&bonds_path, &initial_bonds[..5]).is_err());
        assert_eq!(std::fs::read_to_string(&bonds_path).unwrap(), before);

        write_bonds_json(&bonds_path, &initial_bonds[..8]).unwrap();
        let updated: Vec<DomesticBondMasterRecord> =
            serde_json::from_str(&std::fs::read_to_string(&bonds_path).unwrap()).unwrap();
        assert_eq!(updated.len(), 8);
    }

    #[test]
    fn guard_json_array_floor_uses_ceil_boundary() {
        let test_temp = crate::test_temp::TestTempDir::new("stage2_floor_boundary");
        let path = test_temp.path().join("symbols.json");
        let prev = vec![serde_json::json!({"code": "000001"}); 10];
        crate::backfill_util::write_atomic(&path, &serde_json::to_string(&prev).unwrap())
            .unwrap();
        // 10 * 0.74 = 7.4 → ceil = 8 (round would accept 7).
        assert!(guard_json_array_floor_with_ratio(&path, 7, "마스터", 0.74).is_err());
        assert!(guard_json_array_floor_with_ratio(&path, 8, "마스터", 0.74).is_ok());
    }

    fn good_bond(code: &str, name: &str) -> Vec<u8> {
        bond_line(["C0", "GA", code, name, "03", "20190910", "20190910", "20390910"])
    }

    fn invalid_cp949_line() -> Vec<u8> {
        let mut row = vec![0xff, 0xfe];
        row.extend_from_slice(&[b'x'; 105]);
        row.push(b'\n');
        row
    }

    #[test]
    fn bond_master_isolates_bad_rows_and_keeps_good_ones() {
        let bytes = [
            good_bond("KR2033022D33", "국고01125-3909(19-6)"),
            b"short-bond-line\n".to_vec(),
            good_bond("", "코드없는채권"),
            good_bond("KR2033022D44", ""),
            invalid_cp949_line(),
            good_bond("KR6005931D31", "삼성전자회사채100"),
        ]
        .concat();
        let rows = parse_kis_bond_master(&bytes).unwrap();
        let codes: Vec<&str> = rows.iter().map(|r| r.code.as_str()).collect();
        assert_eq!(codes, ["KR2033022D33", "KR6005931D31"]);
    }

    #[test]
    fn bond_master_all_bad_rows_still_fail_closed_with_reason() {
        let bytes = [b"short\n".to_vec(), invalid_cp949_line()].concat();
        let err = parse_kis_bond_master(&bytes).unwrap_err().to_string();
        assert!(err.contains("empty") && err.contains("skipped 2 rows"), "{err}");
        assert!(err.contains("truncated"), "{err}");
    }

    #[test]
    fn elw_master_isolates_bad_rows_and_keeps_good_ones() {
        let good = |code: &str| {
            elw_line(
                [code, "KRA57JBHH000", "격리 시험 ELW", "0", "0", "N", "005930", "발행사",
                 "00001", "100", "20261218", "7", "C", "20261221"],
                270,
            )
        };
        let mut bad_cp949 = good("57BAD1");
        bad_cp949[0] = 0xff;
        bad_cp949[1] = 0xfe;
        let bytes = [
            good("57JBH1"),
            b"57JBHH   KRA57JBHH000\n".to_vec(),
            bad_cp949,
            good("57JBH2"),
        ]
        .concat();
        let rows = parse_kis_elw_master(&bytes).unwrap();
        let codes: Vec<&str> = rows.iter().map(|r| r.code.as_str()).collect();
        assert_eq!(codes, ["57JBH1", "57JBH2"]);
    }

    #[test]
    fn fo_masters_isolate_bad_rows_and_keep_good_ones() {
        let idx = [
            "1|101W09|KR4101W90001|코스피200 F 202609|0|0.00|1|2001|코스피200",
            "1|only|few|cols",
            "1||KR4101W90002|코드없음|0|0.00|1|2001|코스피200",
            "5|201W09440|KR4201W94401|코스피200 C 202609 440.0|1|440.00|1|2001|코스피200",
            "",
        ]
        .join("\n");
        let mut idx_bytes = encode_cp949(&idx);
        idx_bytes.extend_from_slice(&[0xff, 0xfe, b'\n']);
        let rows = parse_kis_fo_index_master(&idx_bytes).unwrap();
        let codes: Vec<&str> = rows.iter().map(|r| r.code.as_str()).collect();
        assert_eq!(codes, ["101W09", "201W09440"]);

        let stk = [
            "1|111W09|KR4111W90001|삼성전자 F 202609|0|0|1|005930|삼성전자",
            "1|too|short",
            "5|211W09700|KR4211W97001||1|70000|1|005930|삼성전자",
            "6|311W09700|KR4311W97001|삼성전자 풋|3|70000|1|005930|삼성전자",
        ]
        .join("\n");
        let rows = parse_kis_fo_stock_master(&encode_cp949(&stk)).unwrap();
        let codes: Vec<&str> = rows.iter().map(|r| r.code.as_str()).collect();
        assert_eq!(codes, ["111W09", "311W09700"]);

        let good = |code: &str| {
            commodity_line([
                "2", "1", code, "KR4175W90001", "미국달러선물최근월물테스트", "0", "0.00", "1",
                "USD", "미국달러",
            ])
        };
        let mut bad_cp949 = good("175W10");
        bad_cp949[23] = 0xff;
        let com = [
            good("175W09"),
            b"short-commodity-line\n".to_vec(),
            bad_cp949,
            good("175W11"),
        ]
        .concat();
        let rows = parse_kis_fo_commodity_master(&com).unwrap();
        let codes: Vec<&str> = rows.iter().map(|r| r.code.as_str()).collect();
        assert_eq!(codes, ["175W09", "175W11"]);
    }

    #[tokio::test]
    async fn refresh_bonds_row_isolation_then_floor_guard_keeps_previous_catalog() {
        use std::sync::Arc;

        // 1 good row + 9 bad rows: row isolation keeps the parse alive (1 row),
        // the floor guard then refuses to shrink the saved 10-row catalog.
        let mut payload = good_bond("KR2033022D33", "국고01125-3909(19-6)");
        for _ in 0..9 {
            payload.extend_from_slice(b"short-bond-line\n");
        }
        assert_eq!(parse_kis_bond_master(&payload).unwrap().len(), 1);
        let zip = Arc::new(tests::stored_zip("bond_code.mst", &payload, 0));
        let app = axum::Router::new().route(
            "/:file",
            axum::routing::get(move || {
                let zip = zip.clone();
                async move { (axum::http::StatusCode::OK, zip.as_ref().clone()) }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let client = reqwest::Client::builder().no_proxy().build().unwrap();

        let test_temp = crate::test_temp::TestTempDir::new("w57_bond_isolation_floor");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(&root).unwrap();
        let bonds_path = root.join("bonds.json");
        let receipt = root.join("kis-bonds-date.txt");
        let initial: Vec<DomesticBondMasterRecord> = (0..10)
            .map(|i| DomesticBondMasterRecord {
                code: format!("KR2033022D{i:02}"),
                name: format!("국고채{i}"),
                bond_type: "C0".to_string(),
                bond_class_code: "GA".to_string(),
                interest_class_code: "03".to_string(),
                listed_date: "20200101".to_string(),
                issue_date: "20200101".to_string(),
                maturity_date: "20300101".to_string(),
            })
            .collect();
        write_bonds_json(&bonds_path, &initial).unwrap();
        std::fs::write(&receipt, "19990101").unwrap();
        let before = std::fs::read_to_string(&bonds_path).unwrap();

        assert!(refresh_kis_bonds_at(&client, &bonds_path, &base).await.is_err());
        assert_eq!(std::fs::read_to_string(&bonds_path).unwrap(), before);
        assert_eq!(std::fs::read_to_string(&receipt).unwrap(), "19990101");

        server.abort();
    }

    #[tokio::test]
    async fn refresh_bonds_and_fo_use_receipts_and_fail_closed_on_partial_fo() {
        use std::sync::{
            atomic::{AtomicBool, AtomicUsize, Ordering},
            Arc,
        };

        let bond_hits = Arc::new(AtomicUsize::new(0));
        let fo_hits = Arc::new(AtomicUsize::new(0));
        let fail_com = Arc::new(AtomicBool::new(false));

        let bond_zip = tests::stored_zip(
            "bond_code.mst",
            &bond_line([
                "C0",
                "GA",
                "KR2033022D33",
                "국고01125-3909(19-6)",
                "03",
                "20190910",
                "20190910",
                "20390910",
            ]),
            0,
        );
        let idx_zip = tests::stored_zip(
            "fo_idx_code_mts.mst",
            &encode_cp949(
                "1|101W09|KR4101W90001|코스피200 F 202609|0|0.00|1|2001|코스피200\n",
            ),
            0,
        );
        let stk_zip = tests::stored_zip(
            "fo_stk_code_mts.mst",
            &encode_cp949("1|111W09|KR4111W90001|삼성전자 F 202609|0|0|1|005930|삼성전자\n"),
            0,
        );
        let com_zip = tests::stored_zip(
            "fo_com_code.mst",
            &commodity_line([
                "2",
                "1",
                "175W09",
                "KR4175W90001",
                "미국달러선물최근월물테스트",
                "0",
                "0.00",
                "1",
                "USD",
                "미국달러",
            ]),
            0,
        );

        let bh = bond_hits.clone();
        let fh = fo_hits.clone();
        let fc = fail_com.clone();
        let app = axum::Router::new().route(
            "/:file",
            axum::routing::get(
                move |axum::extract::Path(file): axum::extract::Path<String>| {
                    let bh = bh.clone();
                    let fh = fh.clone();
                    let fc = fc.clone();
                    let bond_zip = bond_zip.clone();
                    let idx_zip = idx_zip.clone();
                    let stk_zip = stk_zip.clone();
                    let com_zip = com_zip.clone();
                    async move {
                        match file.as_str() {
                            "bond_code.mst.zip" => {
                                bh.fetch_add(1, Ordering::SeqCst);
                                (axum::http::StatusCode::OK, bond_zip)
                            }
                            "fo_idx_code_mts.mst.zip" => {
                                fh.fetch_add(1, Ordering::SeqCst);
                                (axum::http::StatusCode::OK, idx_zip)
                            }
                            "fo_stk_code_mts.mst.zip" => {
                                fh.fetch_add(1, Ordering::SeqCst);
                                (axum::http::StatusCode::OK, stk_zip)
                            }
                            "fo_com_code.mst.zip" => {
                                fh.fetch_add(1, Ordering::SeqCst);
                                if fc.load(Ordering::SeqCst) {
                                    (
                                        axum::http::StatusCode::INTERNAL_SERVER_ERROR,
                                        b"upstream error".to_vec(),
                                    )
                                } else {
                                    (axum::http::StatusCode::OK, com_zip)
                                }
                            }
                            _ => (axum::http::StatusCode::NOT_FOUND, Vec::new()),
                        }
                    }
                },
            ),
        );

        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let client = reqwest::Client::builder().no_proxy().build().unwrap();

        let test_temp = crate::test_temp::TestTempDir::new("stage2_refresh_test");
        let root = test_temp.path().to_path_buf();
        let bonds_path = root.join("bonds.json");
        let fo_path = root.join("domestic-fo.json");
        let symbols_path = root.join("symbols.json");
        std::fs::create_dir_all(&root).unwrap();
        std::fs::write(&symbols_path, r#"[{"code":"005930","name":"삼성전자","market":"KOSPI"}]"#)
            .unwrap();
        let symbols_before = std::fs::read_to_string(&symbols_path).unwrap();

        // Bonds refresh once and reuse receipt.
        assert_eq!(refresh_kis_bonds_at(&client, &bonds_path, &base).await.unwrap(), 1);
        assert_eq!(refresh_kis_bonds_at(&client, &bonds_path, &base).await.unwrap(), 1);
        assert_eq!(bond_hits.load(Ordering::SeqCst), 1);
        assert_eq!(
            std::fs::read_to_string(root.join("kis-bonds-date.txt")).unwrap(),
            crate::util::today_kst_yyyymmdd()
        );

        // Corrupt bonds.json with same-day receipt triggers re-download.
        std::fs::write(&bonds_path, "[]").unwrap();
        assert_eq!(refresh_kis_bonds_at(&client, &bonds_path, &base).await.unwrap(), 1);
        assert_eq!(bond_hits.load(Ordering::SeqCst), 2);

        // FO refresh downloads all 3 zips once and reuses receipt.
        assert_eq!(
            refresh_kis_domestic_fo_at(&client, &fo_path, &base)
                .await
                .unwrap(),
            3
        );
        assert_eq!(
            refresh_kis_domestic_fo_at(&client, &fo_path, &base)
                .await
                .unwrap(),
            3
        );
        assert_eq!(fo_hits.load(Ordering::SeqCst), 3);
        let fo_before = std::fs::read_to_string(&fo_path).unwrap();

        // Fail-closed: expire receipt, fail 1 of 3 zips -> error & existing domestic-fo.json preserved.
        std::fs::write(root.join("kis-fo-date.txt"), "19990101").unwrap();
        fail_com.store(true, Ordering::SeqCst);
        assert!(refresh_kis_domestic_fo_at(&client, &fo_path, &base).await.is_err());
        assert_eq!(std::fs::read_to_string(&fo_path).unwrap(), fo_before);
        // Existing symbols.json must remain completely untouched.
        assert_eq!(std::fs::read_to_string(&symbols_path).unwrap(), symbols_before);

        server.abort();
    }

    /// `fields`: code, standard, name, option_class, ko_barrier, basket,
    /// underlying (comma separated), issuer, issuer_code, strike, last_trade,
    /// days, right, payment. Pads to the official 270-byte `ST_ELW_CODE` row.
    fn elw_line(fields: [&str; 14], total: usize) -> Vec<u8> {
        let [code, std_code, name, opt, ko, basket, underlying, issuer, issuer_code, strike, last, days, right, pay] =
            fields;
        let mut row = Vec::with_capacity(total + 1);
        row.extend_from_slice(&pad_cp949(code, 9));
        row.extend_from_slice(&pad_cp949(std_code, 12));
        row.extend_from_slice(&pad_cp949(name, 40));
        row.extend_from_slice(&pad_cp949(opt, 1));
        row.extend_from_slice(&pad_cp949(ko, 13));
        row.extend_from_slice(&pad_cp949(basket, 1));
        let mut slots: Vec<&str> = underlying.split(',').filter(|v| !v.is_empty()).collect();
        slots.resize(5, "");
        for slot in slots {
            row.extend_from_slice(&pad_cp949(slot, 9));
        }
        row.extend_from_slice(&pad_cp949(issuer, 40));
        row.extend_from_slice(&pad_cp949(issuer_code, 5));
        row.extend_from_slice(&pad_cp949(strike, 9));
        row.extend_from_slice(&pad_cp949(last, 8));
        row.extend_from_slice(&pad_cp949(days, 4));
        row.extend_from_slice(&pad_cp949(right, 1));
        row.extend_from_slice(&pad_cp949(pay, 8));
        assert_eq!(row.len(), 196);
        row.resize(total, b' ');
        row.push(b'\n');
        row
    }

    fn sample_elw_bytes() -> Vec<u8> {
        [
            elw_line(
                [
                    "57JBHH", "KRA57JBHH000", "한국투자 삼성전자 콜 조기종료 ELW 1호", "2",
                    "70000.00", "N", "005930", "한국투자증권발행사명테스트", "00003", "75000",
                    "20261218", "7", "C", "20261221",
                ],
                270,
            ),
            elw_line(
                [
                    "58J297", "KRA58J297000", "미래에셋 바스켓 풋 ELW 제88호", "0", "0", "Y",
                    "005930,000660,035420", "미래에셋증권", "00005", "100", "20270319", "98", "P",
                    "20270322",
                ],
                196,
            ),
            elw_line(
                [
                    "57JBHH", "KRA57JBHH999", "중복 단축코드 종목", "0", "0", "N", "005930",
                    "중복발행사", "00001", "1", "20261218", "7", "C", "20261221",
                ],
                270,
            ),
        ]
        .concat()
    }

    #[test]
    fn parses_kis_elw_master_fixed_offsets_cp949() {
        let rows = parse_kis_elw_master(&sample_elw_bytes()).unwrap();
        assert_eq!(rows.len(), 2, "duplicate short code keeps first row only");

        let koba = &rows[0];
        assert_eq!(koba.code, "57JBHH");
        assert_eq!(koba.standard_code, "KRA57JBHH000");
        assert_eq!(koba.name, "한국투자 삼성전자 콜 조기종료 ELW 1호");
        assert!(koba.name.chars().filter(|c| *c >= '가').count() >= 12);
        assert_eq!(koba.option_class_code, "2");
        assert_eq!(koba.ko_barrier, "70000.00");
        assert!(!koba.is_basket);
        assert_eq!(koba.underlying_codes, vec!["005930"]);
        assert_eq!(koba.issuer_name, "한국투자증권발행사명테스트");
        assert!(koba.issuer_name.chars().count() >= 10);
        assert_eq!(koba.issuer_code, "00003");
        assert_eq!(koba.strike_price, "75000");
        assert_eq!(koba.last_trade_date, "20261218");
        assert_eq!(koba.days_remaining, "7");
        assert_eq!(koba.right_type, "C");
        assert_eq!(koba.payment_date, "20261221");

        let basket = &rows[1];
        assert_eq!(basket.code, "58J297");
        assert!(basket.is_basket);
        assert_eq!(basket.underlying_codes, vec!["005930", "000660", "035420"]);
        assert_eq!(basket.right_type, "P");
        assert_eq!(basket.option_class_code, "0");
    }

    #[test]
    fn parses_kis_elw_master_rejects_bad_rows_and_ignores_bom_bytes() {
        // 196-byte tail-truncated rows (no trailing mrkt_prtt_no) are accepted.
        let truncated = elw_line(
            ["57JBHH", "KRA57JBHH000", "절단행 테스트 종목", "0", "0", "N", "005930",
             "발행사", "00001", "100", "20261218", "7", "P", "20261221"],
            196,
        );
        assert_eq!(parse_kis_elw_master(&truncated).unwrap().len(), 1);

        // Shorter than the 196-byte minimum is rejected.
        assert!(parse_kis_elw_master(b"57JBHH   KRA57JBHH000\n")
            .unwrap_err()
            .to_string()
            .contains("truncated"));

        // A 0xFF 0xFE prefix must not be sniffed as a UTF-16 BOM: it is
        // reported as invalid CP949 with the ELW-specific context.
        let mut bom = truncated.clone();
        bom[0] = 0xff;
        bom[1] = 0xfe;
        let err = parse_kis_elw_master(&bom).unwrap_err().to_string();
        assert!(err.contains("CP949") && err.contains("ELW master"), "{err}");

        // Rows with an empty name are skipped; a file of only such rows is empty.
        let nameless = elw_line(
            ["57JBHH", "KRA57JBHH000", "", "0", "0", "N", "005930", "발행사", "00001", "1",
             "20261218", "7", "C", "20261221"],
            270,
        );
        assert!(parse_kis_elw_master(&nameless)
            .unwrap_err()
            .to_string()
            .contains("empty"));
    }

    #[test]
    fn commodity_fo_decode_error_context_stays_separate_from_elw() {
        let mut bad = vec![b' '; 80];
        bad[23] = 0xff;
        let err = parse_kis_fo_commodity_master(&bad).unwrap_err().to_string();
        assert!(err.contains("commodity FO master") && !err.contains("ELW"), "{err}");
    }

    #[tokio::test]
    async fn refresh_elw_uses_receipt_floor_guard_and_atomic_write() {
        use std::sync::{
            atomic::{AtomicUsize, Ordering},
            Arc,
        };
        let hits = Arc::new(AtomicUsize::new(0));
        let elw_zip = tests::stored_zip("elw_code.mst", &sample_elw_bytes(), 0);
        let one_row_zip = tests::stored_zip(
            "elw_code.mst",
            &elw_line(
                ["57JBHH", "KRA57JBHH000", "하한선 테스트 종목", "0", "0", "N", "005930",
                 "발행사", "00001", "1", "20261218", "7", "C", "20261221"],
                270,
            ),
            0,
        );
        let shrink = Arc::new(std::sync::atomic::AtomicBool::new(false));
        let (h, z, one, sh) = (hits.clone(), elw_zip, one_row_zip, shrink.clone());
        let app = axum::Router::new().route(
            "/:file",
            axum::routing::get(
                move |axum::extract::Path(file): axum::extract::Path<String>| {
                    let (h, z, one, sh) = (h.clone(), z.clone(), one.clone(), sh.clone());
                    async move {
                        if file != "elw_code.mst.zip" {
                            return (axum::http::StatusCode::NOT_FOUND, Vec::new());
                        }
                        h.fetch_add(1, Ordering::SeqCst);
                        if sh.load(Ordering::SeqCst) {
                            (axum::http::StatusCode::OK, one)
                        } else {
                            (axum::http::StatusCode::OK, z)
                        }
                    }
                },
            ),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let client = reqwest::Client::builder().no_proxy().build().unwrap();

        let test_temp = crate::test_temp::TestTempDir::new("stage3_elw_refresh");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(&root).unwrap();
        let elw_path = root.join("elw.json");
        let symbols_path = root.join("symbols.json");
        std::fs::write(&symbols_path, "[]").unwrap();

        assert_eq!(refresh_kis_elw_at(&client, &elw_path, &base).await.unwrap(), 2);
        // Same KST day: receipt hit, no second download.
        assert_eq!(refresh_kis_elw_at(&client, &elw_path, &base).await.unwrap(), 2);
        assert_eq!(hits.load(Ordering::SeqCst), 1);
        assert_eq!(
            std::fs::read_to_string(root.join("kis-elw-date.txt")).unwrap(),
            crate::util::today_kst_yyyymmdd()
        );
        let saved: Vec<DomesticELWMasterRecord> =
            serde_json::from_str(&std::fs::read_to_string(&elw_path).unwrap()).unwrap();
        assert_eq!(saved.len(), 2);
        assert_eq!(saved[0].code, "57JBHH");

        // Floor guard: a sharply smaller next-day payload must not overwrite.
        std::fs::write(root.join("kis-elw-date.txt"), "19990101").unwrap();
        shrink.store(true, Ordering::SeqCst);
        // Make the previous file large enough that 1 row is below the floor.
        let big: Vec<DomesticELWMasterRecord> = (0..20)
            .map(|i| DomesticELWMasterRecord {
                code: format!("5{i:05}"),
                ..saved[0].clone()
            })
            .collect();
        std::fs::write(&elw_path, serde_json::to_string(&big).unwrap()).unwrap();
        let big_before = std::fs::read_to_string(&elw_path).unwrap();
        assert!(refresh_kis_elw_at(&client, &elw_path, &base).await.is_err());
        assert_eq!(std::fs::read_to_string(&elw_path).unwrap(), big_before);
        assert_eq!(
            std::fs::read_to_string(root.join("kis-elw-date.txt")).unwrap(),
            "19990101",
            "failed refresh must not advance the receipt"
        );
        assert_eq!(std::fs::read_to_string(&symbols_path).unwrap(), "[]");

        server.abort();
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
