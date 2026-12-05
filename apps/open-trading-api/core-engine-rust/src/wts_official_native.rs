//! Native replay of C1's published schedules, never observed trades or candle
//! completeness. The private admission marker is lost on deserialization.
use crate::{
    calendar_contract::{self, hash},
    wts_calendar::types::{CalendarProof, CalendarState, MarketCalendarEntry},
};
use anyhow::{bail, Context, Result};
use chrono::{DateTime, Datelike, NaiveDate, Utc};

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::{
    collections::{BTreeMap, BTreeSet},
    path::Path,
};

pub fn canonical(v: &Value) -> Vec<u8> {
    let mut b = serde_json::to_vec(v).expect("JSON value");
    b.push(b'\n');
    b
}
fn digest(v: &Value) -> String {
    hash(&canonical(v))
}
fn text(v: &Value) -> &str {
    v.as_str().unwrap_or("")
}
fn arr(v: &Value) -> &[Value] {
    v.as_array().map(Vec::as_slice).unwrap_or(&[])
}
fn has(v: &Value, s: &str) -> bool {
    arr(v).iter().any(|x| x == s)
}
fn pattern(p: &str) -> std::sync::Arc<regex_automata::meta::Regex> {
    static PATTERNS: std::sync::LazyLock<
        std::sync::Mutex<BTreeMap<String, std::sync::Arc<regex_automata::meta::Regex>>>,
    > = std::sync::LazyLock::new(|| std::sync::Mutex::new(BTreeMap::new()));
    PATTERNS
        .lock()
        .unwrap()
        .entry(p.to_owned())
        .or_insert_with(|| {
            std::sync::Arc::new(regex_automata::meta::Regex::new(p).expect("fixed official regex"))
        })
        .clone()
}
fn matches(s: &str, p: &str) -> Vec<Vec<String>> {
    pattern(p)
        .captures_iter(s)
        .map(|c| {
            (0..c.group_len())
                .map(|i| {
                    c.get_group(i)
                        .map(|m| s[m.start..m.end].to_owned())
                        .unwrap_or_default()
                })
                .collect()
        })
        .collect()
}
fn plain(s: &str) -> String {
    // Same tag and HTML5 character-reference rules as C1 html.unescape, including
    // an unmatched '<', missing semicolons and invalid numeric code points.
    let mut stripped = String::new();
    let mut end = 0;
    for m in pattern(r"<[^>]*>").find_iter(s) {
        stripped.push_str(&s[end..m.start()]);
        stripped.push(' ');
        end = m.end()
    }
    stripped.push_str(&s[end..]);
    static NAMED: std::sync::LazyLock<BTreeMap<String, String>> = std::sync::LazyLock::new(|| {
        serde_json::from_str(include_str!("official_calendar_html_entities.json"))
            .expect("generated HTML5 table")
    });
    let mut decoded = String::new();
    end = 0;
    for cap in
        pattern(r"&(#[0-9]+;?|#[xX][0-9a-fA-F]+;?|[^\t\n\f <&#;]{1,32};?)").captures_iter(&stripped)
    {
        let m = cap.get_group(0).unwrap();
        let group = cap.get_group(1).unwrap();
        let name = &stripped[group.start..group.end];
        decoded.push_str(&stripped[end..m.start]);
        end = m.end;
        if let Some(number) = name.strip_prefix('#') {
            let number = number.trim_end_matches(';');
            let n = if let Some(hex) = number
                .strip_prefix('x')
                .or_else(|| number.strip_prefix('X'))
            {
                u32::from_str_radix(hex, 16)
            } else {
                number.parse::<u32>()
            }
            .unwrap_or(0x110000);
            if n == 0 || (0xd800..=0xdfff).contains(&n) || n > 0x10ffff {
                decoded.push('�')
            } else if (128..=159).contains(&n) {
                let replacement = [
                    '€', '\u{81}', '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', '\u{8d}',
                    'Ž', '\u{8f}', '\u{90}', '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›',
                    'œ', '\u{9d}', 'ž', 'Ÿ',
                ];
                decoded.push(replacement[(n - 128) as usize]);
            } else if !(matches!(n,1..=8|11|14..=31|127)
                || (0xfdd0..=0xfdef).contains(&n)
                || n & 0xffff >= 0xfffe)
            {
                decoded.push(char::from_u32(n).unwrap())
            }
        } else if let Some(value) = NAMED.get(name) {
            decoded.push_str(value)
        } else if let Some((i, value)) = name
            .char_indices()
            .rev()
            .filter(|(i, _)| *i > 1)
            .find_map(|(i, _)| NAMED.get(&name[..i]).map(|v| (i, v)))
        {
            decoded.push_str(value);
            decoded.push_str(&name[i..])
        } else {
            decoded.push('&');
            decoded.push_str(name)
        }
    }
    decoded.push_str(&stripped[end..]);
    decoded
        .split(|c: char| c.is_whitespace() || ('\u{1c}'..='\u{1f}').contains(&c))
        .filter(|v| !v.is_empty())
        .collect::<Vec<_>>()
        .join(" ")
}
fn date(s: &str) -> Result<NaiveDate> {
    let d = NaiveDate::parse_from_str(s, "%Y%m%d")?;
    if d.format("%Y%m%d").to_string() != s {
        bail!("official date")
    };
    Ok(d)
}
fn days(start: &str, end: &str) -> Result<Vec<String>> {
    let mut d = date(start)?;
    let end = date(end)?;
    if d > end {
        bail!("official date range")
    };
    let mut out = vec![];
    while d <= end {
        out.push(d.format("%Y%m%d").to_string());
        d = d.succ_opt().context("date overflow")?
    }
    Ok(out)
}
fn krx(raw: &[u8], year: &str) -> Result<Vec<String>> {
    let doc: Value = serde_json::from_slice(raw)?;
    let rows = doc["block1"].as_array().context("KRX rows")?;
    if rows.is_empty() || rows.len() > 100 {
        bail!("KRX rows")
    };
    let mut out = BTreeSet::new();
    let mut ends = 0;
    for r in rows {
        let ds = text(&r["calnd_dd"]);
        let d = NaiveDate::parse_from_str(ds, "%Y-%m-%d")?;
        let key = d.format("%Y%m%d").to_string();
        let w = d.weekday().num_days_from_monday() as usize;
        if d.format("%Y-%m-%d").to_string() != ds
            || !key.starts_with(year)
            || w >= 5
            || !out.insert(key)
            || r["calnd_dd_dy"] != ds
            || r["dy_tp_cd"] != ["MON", "TUE", "WED", "THU", "FRI"][w]
            || text(&r["holdy_nm"]).trim().is_empty()
        {
            bail!("KRX annual row identity")
        };
        if r["holdy_nm"] == "연말휴장일" {
            ends += 1
        }
    }
    if ends != 1
        || date(&format!("{year}0101"))?
            .weekday()
            .num_days_from_monday()
            < 5
            && !out.contains(&format!("{year}0101"))
    {
        bail!("KRX annual incomplete")
    };
    Ok(out.into_iter().collect())
}
fn kasi(raw: &[u8], year: &str, publication: bool) -> Result<Value> {
    let s = std::str::from_utf8(raw)?;
    if matches(s, &format!(r#"name="search_year"[^>]*value="{year}""#)).is_empty() {
        bail!("KASI year")
    }
    if publication {
        if !s.contains(&format!("{year}년 월력요항"))
            || matches(s, r"https://(?:www\.)?gwanbo.go.kr/").is_empty()
        {
            bail!("KASI unpublished")
        };
        return Ok(json!({"year":year,"published":true}));
    }
    let tables: Vec<_> = matches(s, r"(?s)<table\b.*?</table>")
        .into_iter()
        .filter(|m| m[0].contains("대체공휴일") && m[0].contains("기독탄신일"))
        .collect();
    if tables.len() != 1 {
        bail!("KASI table")
    };
    let mut out = BTreeSet::new();
    for m in matches(&tables[0][0], r"(?s)<td[^>]*>(.*?)</td>") {
        let cell = plain(&m[1]);
        if !matches(&cell, r"^\*\s*\d+월").is_empty() {
            if !plain(s).contains("국경일이지만 공휴일 아님") {
                bail!("KASI marker")
            };
            continue;
        };
        let mut values = vec![];
        for p in matches(&cell, r"(\d+)월\s*(\d+)일") {
            let ds = format!(
                "{year}{:02}{:02}",
                p[1].parse::<u32>()?,
                p[2].parse::<u32>()?
            );
            date(&ds)?;
            values.push(ds)
        }
        if cell.contains('~') && values.len() == 2 {
            values = days(&values[0], &values[1])?
        };
        out.extend(values);
    }
    if !out.contains(&format!("{year}0101"))
        || !out.contains(&format!("{year}1225"))
        || !(15..=40).contains(&out.len())
    {
        bail!("KASI incomplete")
    };
    Ok(json!({"year":year,"holidays":out}))
}
fn semantic(raw: &[u8], parser: &str) -> Result<Vec<u8>> {
    if parser.starts_with("kasi_") {
        let (kind, year) = parser.split_once(':').context("KASI parser")?;
        return Ok(canonical(&kasi(raw, year, kind == "kasi_publication")?));
    }
    if !matches!(parser, "html" | "krx_rule" | "nxt_notice" | "nxt_list") {
        return Ok(raw.to_vec());
    };
    let s = std::str::from_utf8(raw)?;
    if matches!(parser, "html" | "krx_rule") {
        if parser == "krx_rule"
            && (!s.contains(r#"<p class="title">"#) || !s.contains("layerViewW"))
        {
            bail!("KRX law")
        };
        return Ok(plain(s).into_bytes());
    }
    if parser == "nxt_notice" {
        let titles = matches(s, r#"(?s)<h2 class="tit[^>]*>(.*?)</h2>"#);
        let bodies = matches(
            s,
            r#"(?s)<div class="board-bx" id="conDiv">(.*?)<!-- E : 관리자"#,
        );
        let title = titles.first().context("NXT title")?;
        let body = bodies.first().context("NXT body")?;
        let images: Vec<_> = matches(&body[1], r#"<img[^>]*src="([^"]+)""#)
            .into_iter()
            .map(|m| m[1].clone())
            .collect();
        let attachments: Vec<_> = matches(s, r"gfn_fileDown\('([^']+)','([^']+)'")
            .into_iter()
            .map(|m| vec![m[1].clone(), m[2].clone()])
            .collect();
        return Ok(canonical(
            &json!({"title":plain(&title[1]),"text":plain(&body[1]),"images":images,"attachments":attachments}),
        ));
    }
    let totals = matches(s, r"총\s*<strong>(\d+)</strong>건");
    let total = totals.first().context("NXT total")?[1].parse::<u32>()?;
    let ids: Vec<_> = matches(s, r#"data-nttNo="(\d+)""#)
        .into_iter()
        .map(|m| m[1].clone())
        .collect();
    if ids.is_empty() || ids.iter().collect::<BTreeSet<_>>().len() != ids.len() {
        bail!("NXT list duplicate")
    };
    let mut titles = BTreeMap::new();
    for m in matches(s, r#"(?s)<a\b[^>]*data-nttNo="(\d+)"[^>]*>(.*?)</a>"#) {
        let t = matches(&m[2], r#"(?s)<strong[^>]*class="tit"[^>]*>(.*?)</strong>"#);
        titles.insert(
            m[1].clone(),
            plain(&t.first().context("NXT list title")?[1]),
        );
    }
    Ok(canonical(&json!({"total":total,"ids":ids,"titles":titles})))
}
fn scopes(c: &Value, id: &str) -> Value {
    let mut out = vec![];
    for venue in ["krx", "nxt"] {
        let v = &c["venues"][venue];
        if let Some(annual) = v["annual"].as_object() {
            for (year, a) in annual {
                if has(&a["sources"], id) {
                    out.push(json!({"start":format!("{year}0101"),"end":format!("{year}1231"),"axis":"date"}))
                }
            }
        };
        for (group, key, axis) in [
            ("rules", "date_sources", "date"),
            ("schedules", "sources", "schedule"),
        ] {
            for r in arr(&v[group]) {
                if has(&r[key], id) {
                    out.push(json!({"start":r["start"],"end":r["end"],"axis":axis}))
                }
            }
        }
        for n in arr(&v["notices"]) {
            if has(&n["sources"], id) {
                out.push(json!({"start":n["date"],"end":n["date"],"axis":"date"}))
            }
        }
    }
    json!(out)
}
fn affects(f: &Value, venue: &str, day: &str, axis: &str) -> bool {
    if f["kind"] != "semantic" || f["venue"] != venue {
        return false;
    };
    let fallback = vec![f.clone()];
    let scopes = f["scopes"].as_array().unwrap_or(&fallback);
    scopes
        .iter()
        .any(|s| s["axis"] == axis && text(&s["start"]) <= day && day <= text(&s["end"]))
}
fn entry(
    day: &str,
    venue: &str,
    c: &Value,
    sources: &Value,
    failures: &Value,
    holidays: &BTreeMap<String, Vec<String>>,
) -> Result<Value> {
    let v = &c["venues"][venue];
    let unknown = |reason: &str| json!({"venue":venue,"date":day,"state":"unverified","windows":[],"reason":reason,"proof":null});
    let fail = failures.as_object().context("official failures")?;
    if fail.values().any(|f| affects(f, venue, day, "date")) {
        return Ok(unknown("source_review_pending"));
    };
    if venue == "nxt" && day < text(&v["launch"]) {
        return Ok(unknown("not_launched"));
    };
    let year = &day[..4];
    let annual = &v["annual"][year];
    let rule = arr(&v["rules"])
        .iter()
        .find(|r| text(&r["start"]) <= day && day <= text(&r["end"]));
    let notices: Vec<_> = arr(&v["notices"])
        .iter()
        .filter(|n| n["date"] == day)
        .collect();
    let mut deps = vec![];
    let (mut state, mut kind) = ("unverified", "official_schedule_v1");
    let mut windows = json!([]);
    let d = date(day)?;
    if !annual.is_null() {
        deps.extend_from_slice(arr(&annual["sources"]));
        if venue == "krx" {
            if holidays
                .get(year)
                .is_some_and(|h| h.iter().any(|s| s == day))
            {
                (state, kind) = ("confirmed_closed", "official_explicit_v1")
            } else if let Some(r) = rule {
                deps.extend_from_slice(arr(&r["date_sources"]));
                state = if d.weekday().num_days_from_monday() >= 5 {
                    "rule_projected_closed"
                } else {
                    "rule_projected_open"
                }
            }
        } else if let Some(r) = rule {
            deps.extend_from_slice(arr(&r["date_sources"]));
            let mut end = date(&format!("{year}1231"))?;
            loop {
                let ds = end.format("%Y%m%d").to_string();
                let closed = has(&annual["holidays"], &ds)
                    || arr(&v["notices"])
                        .iter()
                        .any(|n| n["date"] == ds && text(&n["state"]).ends_with("closed"));
                if end.weekday().num_days_from_monday() < 5 && !closed {
                    break;
                };
                if ds == format!("{year}1231")
                    && end.weekday().num_days_from_monday() < 5
                    && !has(&annual["holidays"], &ds)
                {
                    break;
                };
                end = end.pred_opt().context("year end")?
            }
            let year_end = end.format("%Y%m%d").to_string();
            if day == year_end && !day.ends_with("1231") {
                for n in arr(&v["notices"]) {
                    if year_end.as_str() < text(&n["date"])
                        && text(&n["date"]) <= format!("{year}1231").as_str()
                    {
                        deps.extend_from_slice(arr(&n["sources"]))
                    }
                }
            };
            state = if has(&annual["holidays"], day)
                || d.weekday().num_days_from_monday() >= 5
                || r["labor_day"] == true && day.ends_with("0501")
                || day == year_end
            {
                "rule_projected_closed"
            } else {
                "rule_projected_open"
            }
        }
    }
    if !notices.is_empty() {
        for n in &notices {
            deps.extend_from_slice(arr(&n["sources"]));
            if n["state"] != notices[0]["state"] || n["windows"] != notices[0]["windows"] {
                return Ok(unknown("official_conflict"));
            }
        }
        if state.ends_with("closed") && notices[0]["state"] == "confirmed_open" {
            return Ok(unknown("official_conflict"));
        };
        state = text(&notices[0]["state"]);
        windows = notices[0]["windows"].clone();
        kind = "official_explicit_v1"
    }
    if state == "unverified" {
        return Ok(unknown("outside_evidence"));
    };
    if kind == "official_schedule_v1" && state.ends_with("open") {
        if let Some(clock) = arr(&v["schedules"])
            .iter()
            .find(|r| text(&r["start"]) <= day && day <= text(&r["end"]))
        {
            deps.extend_from_slice(arr(&clock["sources"]));
            windows = clock["windows"].clone()
        }
    }
    let mut reason = "published_schedule";
    for b in arr(&c["review_pending"]) {
        if b["venue"] == venue && text(&b["start"]) <= day && day <= text(&b["end"]) {
            if b["axis"] == "date" {
                return Ok(unknown(text(&b["reason"])));
            };
            if state.ends_with("open") {
                windows = json!([]);
                reason = text(&b["reason"])
            }
        }
    }
    let bad: BTreeSet<_> = fail
        .iter()
        .filter(|(_, f)| affects(f, venue, day, "schedule"))
        .map(|(id, _)| id.as_str())
        .collect();
    if !bad.is_empty() && state.ends_with("open") {
        windows = json!([]);
        reason = "schedule_source_review_pending";
        deps.retain(|id| !bad.contains(text(id)))
    }
    let ids: BTreeSet<_> = deps.iter().map(text).collect();
    if ids.iter().any(|id| sources[*id].is_null()) {
        return Ok(unknown("source_missing"));
    };
    let verified = ids
        .iter()
        .map(|id| text(&sources[*id]["verified_at"]))
        .min()
        .context("official dependencies")?;
    let proof = json!({"kind":kind,"evidence_scope":"published_schedule","venue":venue,"date":day,"year":year,"source_ids":ids,"last_verified_at":verified,"rule_edition":rule.map(|r|r["id"].clone()),"schedule_revision":digest(&windows)});
    let mut row = json!({"venue":venue,"date":day,"state":state,"windows":windows,"reason":reason,"proof":proof});
    row["proof"]["proof_sha256"] = json!(digest(&row));
    Ok(row)
}
fn coverage(entries: &[Value]) -> Result<Value> {
    let mut out = json!({});
    for venue in ["krx", "nxt"] {
        for axis in ["date", "schedule"] {
            let mut ranges: Vec<Value> = vec![];
            for r in entries {
                if r["venue"] != venue
                    || r["state"] == "unverified"
                    || axis == "schedule"
                        && arr(&r["windows"]).is_empty()
                        && !text(&r["state"]).ends_with("closed")
                {
                    continue;
                };
                let day = text(&r["date"]);
                if let Some(last) = ranges.last_mut() {
                    if date(text(&last["end"]))?.succ_opt() == Some(date(day)?) {
                        last["end"] = json!(day);
                        continue;
                    }
                };
                ranges.push(json!({"start":day,"end":day}))
            }
            out[venue][axis] = json!(ranges)
        }
    }
    Ok(out)
}

pub struct OfficialCalendar {
    pub files: BTreeMap<std::path::PathBuf, Option<crate::wts_calendar::FileState>>,
    pub doc: Value,
    pub entries: BTreeMap<(String, String), Value>,
    status: Value,
    local_failures: Value,
}
impl OfficialCalendar {
    #[cfg(test)]
    pub fn load(root: &Path) -> Result<Self> {
        Self::load_generation(root, None)
    }
    pub fn load_generation(root: &Path, generation: Option<&str>) -> Result<Self> {
        let files = std::cell::RefCell::new(BTreeMap::new());
        let read = |p: std::path::PathBuf| -> std::io::Result<Vec<u8>> {
            let before = crate::wts_calendar::file_state(&p).ok();
            let raw = std::fs::read(&p);
            let after = crate::wts_calendar::file_state(&p).ok();
            if before != after {
                return Err(std::io::Error::other("official input changed"));
            };
            files.borrow_mut().insert(p, after);
            raw
        };
        let dir = calendar_contract::contract_dir();
        let raw = read(match generation {
            Some(h) => {
                if h.len() != 64 || !h.bytes().all(|b| b.is_ascii_hexdigit()) {
                    bail!("official generation hash")
                };
                root.join(format!("shared/wts-official/generations/{h}.json"))
            }
            None => root.join("shared/wts-official/official-calendar.json"),
        })?;
        if raw.len() as u64 > calendar_contract::MAX_MARKET_BYTES {
            bail!("official byte cap")
        };
        let mut doc: Value = serde_json::from_slice(&raw)?;
        let identity = doc
            .as_object_mut()
            .context("official object")?
            .remove("generation_sha256")
            .context("official identity")?;
        if doc.as_object().unwrap().len() != 14
            || identity != digest(&doc)
            || doc["schema_version"] != 1
            || doc["timezone"] != "Asia/Seoul"
        {
            bail!("official generation identity")
        };
        for key in [
            "catalog",
            "catalog_sha256",
            "contract_sha256",
            "coverage",
            "entries",
            "failures",
            "generated_at",
            "producer_revision",
            "review_pending",
            "schedule_contract_sha256",
            "schema_sha256",
            "schema_version",
            "sources",
            "timezone",
        ] {
            if doc.get(key).is_none() {
                bail!("official envelope field missing: {key}")
            }
        }
        doc["generation_sha256"] = identity;
        for (field, file) in [
            ("contract_sha256", "candle-slot-contract.json"),
            ("schedule_contract_sha256", "domestic-session-contract.json"),
            ("schema_sha256", "official-calendar-v1.schema.json"),
        ] {
            if doc[field] != hash(&read(dir.join(file))?) {
                bail!("official contract {field}")
            }
        }
        let package = dir.join("fixtures/official-calendar");
        let approved: Value = serde_json::from_slice(&read(package.join("catalog.json"))?)?;
        let c = &doc["catalog"];
        let mut known = c.clone();
        for venue in ["krx", "nxt"] {
            if !known["venues"][venue].is_object() {
                bail!("official catalog")
            };
            known["venues"][venue]["annual"] = approved["venues"][venue]["annual"].clone()
        }
        if known != approved
            || doc["catalog_sha256"] != digest(c)
            || doc["review_pending"] != c["review_pending"]
        {
            bail!("unreviewed official catalog")
        }
        let manifest: Value = serde_json::from_slice(&read(package.join("source-manifest.json"))?)?;
        let specs: BTreeMap<_, _> = arr(&manifest["assets"])
            .iter()
            .map(|s| (text(&s["id"]), s))
            .collect();
        let sources = &doc["sources"];
        let mut effective_failures = doc["failures"].clone();
        let mut local_failures = json!({});
        let mut holidays = BTreeMap::new();
        let mut raws = BTreeMap::new();
        for (id, s) in sources.as_object().context("official sources")? {
            if s["id"] != *id {
                bail!("official source key")
            };
            let quarantine = effective_failures[id]["reason"] == "raw_integrity";
            let scope = &s["scope"];
            if quarantine {
                let f = &effective_failures[id];
                let start = scope["start"].as_str().unwrap_or("20250101");
                let end = scope["end"].as_str().unwrap_or("99991231");
                let axis = if scope["kind"] == "time_rule" {
                    "schedule"
                } else {
                    "date"
                };
                if f["kind"] != "semantic"
                    || f["venue"] != scope["venue"]
                    || f["start"] != start
                    || f["end"] != end
                    || f["axis"] != axis
                    || f["scopes"] != scopes(c, id)
                {
                    bail!("official quarantine scope")
                }
            }
            if let Some(y) = id.strip_prefix("krx-annual-") {
                if matches(y, r"^20\d{2}$").is_empty() {
                    bail!("official year")
                };
                let url = "https://open.krx.co.kr/contents/OPN/99/OPN99000001.jspx";
                let req = json!({"method":"POST","url":url,"body":{"search_bas_yy":y,"gridTp":"KRX","pagePath":"/contents/MKD/01/0110/01100305/MKD01100305.jsp"}});
                if s["url"] != url
                    || s["parser"] != "bytes"
                    || s["request"] != req
                    || *scope
                        != json!({"venue":"krx","start":format!("{y}0101"),"end":format!("{y}1231")})
                {
                    bail!("KRX source binding")
                }
            } else if id.starts_with("kasi-annual-") || id.starts_with("kasi-publication-") {
                let y = &id[id.len() - 4..];
                if matches(y, r"^20\d{2}$").is_empty() {
                    bail!("KASI year")
                };
                let (page, parser) = if id.contains("publication") {
                    ("almanac", "kasi_publication:")
                } else {
                    ("calendarData", "kasi_annual:")
                };
                let url = format!("https://astro.kasi.re.kr/kor/life/post/{page}?search_year={y}");
                if s["url"] != url
                    || s["parser"] != format!("{parser}{y}")
                    || s["request"] != json!({"method":"GET","url":url,"body":{}})
                    || *scope
                        != json!({"venue":"nxt","start":format!("{y}0101"),"end":format!("{y}1231")})
                {
                    bail!("KASI source binding")
                }
            } else {
                let spec = specs
                    .get(id.as_str())
                    .context("unreviewed official source")?;
                for key in ["request", "scope", "parser", "semantic_sha256"] {
                    if s[key] != spec[key] {
                        bail!("official source {key}")
                    }
                }
            }
            if quarantine {
                continue;
            };
            let h = text(&s["raw_sha256"]);
            if matches(h, r"^[0-9a-f]{64}$").is_empty() {
                bail!("official raw identity")
            };
            let raw = match read(root.join(format!("shared/wts-official/calendar-raw/{h}.json"))) {
                Ok(raw) if hash(&raw) == h => raw,
                _ => {
                    let f = json!({"kind":"semantic","venue":scope["venue"],"start":scope["start"].as_str().unwrap_or("20250101"),"end":scope["end"].as_str().unwrap_or("99991231"),"axis":if scope["kind"]=="time_rule" {"schedule"}else{"date"},"scopes":scopes(c,id),"reason":"raw_integrity"});
                    effective_failures[id] = f.clone();
                    local_failures[id] = f;
                    continue;
                }
            };
            if hash(&semantic(&raw, text(&s["parser"]))?) != s["semantic_sha256"]
                || digest(&s["request"]) != s["request_sha256"]
            {
                bail!("official semantic/request {id}")
            };
            if let Some(y) = id.strip_prefix("krx-annual-") {
                holidays.insert(y.to_string(), krx(&raw, y)?);
            };
            raws.insert(id.clone(), raw);
        }
        for (y, a) in c["venues"]["krx"]["annual"]
            .as_object()
            .context("KRX annual")?
        {
            if *a != json!({"sources":[format!("krx-annual-{y}")]}) {
                bail!("KRX annual binding")
            }
        }
        for (y, a) in c["venues"]["nxt"]["annual"]
            .as_object()
            .context("NXT annual")?
        {
            let mut ids = vec![format!("kasi-annual-{y}"), format!("kasi-publication-{y}")];
            if y.as_str() < "2026" {
                ids.push("law2023-body.html".into())
            } else if y == "2026" {
                ids.extend(["law2023-body.html".into(), "law-body.html".into()])
            } else {
                ids.push("law-body.html".into())
            };
            if a["sources"] != json!(ids) {
                bail!("NXT annual binding")
            };
            for (i, id) in ids[..2].iter().enumerate() {
                if effective_failures[id]["reason"] == "raw_integrity" {
                    continue;
                };
                let parsed = kasi(raws.get(id).context("KASI source missing")?, y, i == 1)?;
                if i == 0 && a["holidays"] != parsed["holidays"] {
                    bail!("NXT annual extraction")
                }
            }
        }
        let mut entries = vec![];
        let mut index = BTreeMap::new();
        for venue in ["krx", "nxt"] {
            for y in c["venues"][venue]["annual"]
                .as_object()
                .context("official annual")?
                .keys()
            {
                if matches(y, r"^20\d{2}$").is_empty() {
                    bail!("official annual year")
                };
                for d in days(&format!("{y}0101"), &format!("{y}1231"))? {
                    let r = entry(&d, venue, c, sources, &effective_failures, &holidays)?;
                    index.insert((venue.into(), d), r.clone());
                    entries.push(r)
                }
            }
        }
        let published = doc["entries"].as_array().context("official entries")?;
        if published.len() != entries.len() || doc["coverage"] != coverage(published)? {
            bail!("official entry/coverage mismatch")
        }
        for (r, old) in entries.iter().zip(published) {
            let affected = local_failures.as_object().unwrap().values().any(|f| {
                affects(f, text(&r["venue"]), text(&r["date"]), "date")
                    || affects(f, text(&r["venue"]), text(&r["date"]), "schedule")
            });
            if r["venue"] != old["venue"] || r["date"] != old["date"] || !affected && r != old {
                bail!("official entry mismatch")
            }
        }
        let status = read(root.join("shared/wts-official/official-calendar-status.json"))
            .ok()
            .and_then(|b| serde_json::from_slice(&b).ok())
            .unwrap_or(json!({}));
        Ok(Self {
            files: files.into_inner(),
            doc,
            entries: index,
            status,
            local_failures,
        })
    }
    pub fn decision(&self, venue: &str, day: &str, now: DateTime<Utc>) -> Value {
        let mut failures = json!({});
        for (id, f) in self.local_failures.as_object().unwrap() {
            if f["venue"] == venue {
                failures[id] = f.clone()
            }
        }
        if let Some(fs) = self.doc["failures"].as_object() {
            for (id, f) in fs {
                if f["venue"] == venue {
                    failures[id] = f.clone()
                }
            }
        };
        if self.status["generation_sha256"] == self.doc["generation_sha256"] {
            if let Some(fs) = self.status["sources"].as_object() {
                for (id, f) in fs {
                    if f["venue"] == venue && f["state"] != "verified" {
                        failures[id] = f.clone()
                    }
                }
            }
        };
        let empty = json!({});
        let r = self
            .entries
            .get(&(venue.into(), day.into()))
            .unwrap_or(&empty);
        let mut out = json!({"as_of":null,"age_seconds":null,"stale":false,"degraded":!failures.as_object().unwrap().is_empty(),"failures":failures,"date_admissible":false,"schedule_admissible":false,"reason":r["reason"].as_str().unwrap_or("outside_evidence")});
        let p = &r["proof"];
        if p.is_null() {
            return out;
        };
        let Ok(at) = DateTime::parse_from_rfc3339(text(&p["last_verified_at"])) else {
            out["reason"] = json!("verification_time_invalid");
            return out;
        };
        let age = (now - at.with_timezone(&Utc)).num_seconds();
        out["as_of"] = p["last_verified_at"].clone();
        out["age_seconds"] = json!(age);
        out["stale"] = json!(age > 86400);
        out["degraded"] = json!(out["degraded"] == true || age > 86400);
        if now < at {
            out["reason"] = json!("verification_in_future");
            return out;
        };
        out["date_admissible"] = json!(true);
        out["schedule_admissible"] =
            json!(!arr(&r["windows"]).is_empty() || text(&r["state"]).ends_with("closed"));
        out
    }
    pub fn ledger_entry(
        &self,
        venue: &str,
        day: &str,
        now: DateTime<Utc>,
    ) -> Result<MarketCalendarEntry> {
        let r = self
            .entries
            .get(&(venue.into(), day.into()))
            .context("official date absent")?;
        let admissible = self.decision(venue, day, now)["date_admissible"] == true;
        let mut p = CalendarProof {
            import: None,
            official: Some(OfficialEvidence {
                generation_sha256: text(&self.doc["generation_sha256"]).into(),
                entry: r.clone(),
                observed: None,
                verified: admissible,
                health_failures: self.decision(venue, day, now)["failures"].clone(),
            }),
            proof_id: String::new(),
            kind: "official_schedule_v1".into(),
            provider_record_refs: vec![],
            raw_response_refs: vec![],
            request_hashes: vec![],
            response_hashes: vec![],
            end_proofs: vec![],
            source_refs: vec![],
            source_row_hashes: vec![],
        };
        let state = if admissible {
            p.kind = text(&r["proof"]["kind"]).into();
            p.proof_id = text(&r["proof"]["proof_sha256"]).into();
            serde_json::from_value(r["state"].clone())?
        } else {
            CalendarState::Unverified
        };
        Ok(MarketCalendarEntry {
            basis: state.basis().into(),
            market: "kr".into(),
            venue: venue.into(),
            date: day.into(),
            state,
            source: "official:published_schedule".into(),
            proof: p,
            boundary_overrides: None,
            holiday_observation: None,
        })
    }
}
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct OfficialEvidence {
    pub generation_sha256: String,
    pub entry: Value,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub observed: Option<Box<MarketCalendarEntry>>,
    #[serde(skip)]
    pub(crate) verified: bool,
    #[serde(skip)]
    health_failures: Value,
}
pub fn admitted(e: &MarketCalendarEntry) -> bool {
    e.proof.official.as_ref().is_some_and(|p| {
        p.verified
            && DateTime::parse_from_rfc3339(text(&p.entry["proof"]["last_verified_at"]))
                .is_ok_and(|at| at <= Utc::now())
    }) && e.state != CalendarState::Unverified
}
pub fn tagged(e: &MarketCalendarEntry) -> bool {
    e.proof.official.is_some()
        || e.source.starts_with("official:")
        || e.proof.kind.starts_with("official_")
}

/// One calendar-admission rule shared by the session authority, session
/// evaluation and live projection. An admitted official row that is open but
/// whose published schedule is not the ordinary contract schedule (for example
/// a CSAT late open whose clock is still unpublished) cannot claim normal hours.
pub fn open_schedule_unverified(e: &MarketCalendarEntry) -> bool {
    tagged(e) && e.state.is_open() && !ordinary(e) && e.boundary_overrides.is_none()
}

impl OfficialCalendar {
    pub fn integrity_hash(&self) -> String {
        digest(&self.local_failures)
    }
    pub fn has_local_failures(&self) -> bool {
        self.local_failures
            .as_object()
            .is_some_and(|f| !f.is_empty())
    }
    pub fn wts_entry(
        &self,
        venue: &str,
        day: &str,
        now: DateTime<Utc>,
    ) -> Result<MarketCalendarEntry> {
        let mut e = self.ledger_entry(venue, day, now)?;
        e.proof.source_refs = vec!["wts:official-generation".into(), "wts:official-row".into()];
        e.proof.source_row_hashes = vec![
            text(&self.doc["generation_sha256"]).into(),
            digest(&e.proof.official.as_ref().unwrap().entry),
        ];
        if e.proof.proof_id.is_empty() {
            e.proof.proof_id = digest(&json!([
                self.doc["generation_sha256"],
                venue,
                day,
                "unknown"
            ]))
        };
        if e.state.is_open()
            && venue == "nxt"
            && !ordinary(&e)
            && !arr(&e.proof.official.as_ref().unwrap().entry["windows"]).is_empty()
        {
            let mut b = crate::calendar_contract::BoundaryOverrides {
                suppressed_windows: vec![],
                timezone: "Asia/Seoul".into(),
                windows: serde_json::from_value(
                    e.proof.official.as_ref().unwrap().entry["windows"].clone(),
                )?,
                candle_slot_contract_sha256: crate::calendar_contract::Contract::load()?.sha256,
                boundary_proof_id: String::new(),
            };
            b.boundary_proof_id = calendar_contract::boundary_proof_id(
                "kr",
                venue,
                day,
                &b,
                &e.proof
                    .source_refs
                    .iter()
                    .cloned()
                    .zip(e.proof.source_row_hashes.iter().cloned())
                    .collect::<Vec<_>>(),
            );
            e.boundary_overrides = Some(b);
        };
        Ok(e)
    }
}
pub fn ordinary(e: &MarketCalendarEntry) -> bool {
    if !admitted(e) || !e.state.is_open() {
        return false;
    };
    let w = &e.proof.official.as_ref().unwrap().entry["windows"];
    let Ok(raw) =
        std::fs::read(calendar_contract::contract_dir().join("domestic-session-contract.json"))
    else {
        return false;
    };
    let Ok(d) = serde_json::from_slice::<Value>(&raw) else {
        return false;
    };
    w == &ordinary_windows(&d, &e.venue, &e.date)
}
fn ordinary_windows(d: &Value, venue: &str, day: &str) -> Value {
    let mut b = d["boundaries"].clone();
    let selector = &d["effective_selector"];
    let legacy = day
        < text(&selector["rules"][0]["effective_from"])
            .replace('-', "")
            .as_str();
    if legacy {
        if let Some(m) = selector["legacy_overrides"]["boundaries"].as_object() {
            for (k, v) in m {
                b[k] = v.clone()
            }
        }
    }
    let clock = |key: &str| {
        let n = b[key].as_i64().unwrap_or(0);
        format!("{:02}:{:02}:{:02}", n / 3600, n / 60 % 60, n % 60)
    };
    let mut out = vec![];
    for w in arr(&d["official_windows"][venue]) {
        let mut code = text(&w["code"]);
        if venue == "krx"
            && matches!(
                code,
                "opening_auction" | "closing_auction" | "pre_offhours_close"
            )
        {
            continue;
        };
        if venue == "nxt" && !matches!(code, "pre" | "main" | "after_execution") {
            continue;
        };
        let (mut start, mut end) = (text(&w["start_boundary"]), text(&w["end_boundary"]));
        if venue == "krx" && code == "regular" {
            end = "krx_session_close"
        };
        if venue == "krx" && code == "krx_aftermarket" && legacy {
            let old = &selector["legacy_overrides"]["krx_window"];
            code = text(&old["code"]);
            start = text(&old["start_boundary"]);
            end = text(&old["end_boundary"])
        };
        out.push(json!({"window_code":code,"start":clock(start),"end":clock(end)}));
    }
    json!(out)
}

pub fn windows(
    e: &MarketCalendarEntry,
    c: &crate::calendar_contract::Contract,
) -> Result<Vec<crate::calendar_contract::Window>> {
    if !admitted(e) {
        bail!("official date unverified")
    };
    let schedule = arr(&e.proof.official.as_ref().unwrap().entry["windows"]);
    if e.state.is_open() && schedule.is_empty() {
        bail!("official_schedule_unverified")
    };
    let defaults = &c.axes[&e.venue];
    if e.venue == "krx" {
        let regular = schedule
            .iter()
            .find(|w| w["window_code"] == "regular")
            .context("official regular missing")?;
        let start = calendar_contract::clock_seconds(text(&regular["start"]))?;
        let end = calendar_contract::clock_seconds(text(&regular["end"]))?;
        let declaration = defaults
            .iter()
            .find(|w| w.code == "regular")
            .context("regular declaration")?;
        let auction = defaults
            .iter()
            .find(|w| w.code == "closing_auction")
            .context("auction declaration")?;
        if start != declaration.start || end != auction.start {
            bail!("official_auction_attribution_unverified")
        };
        return Ok(defaults
            .iter()
            .filter(|w| w.emission != "None")
            .cloned()
            .collect());
    }
    schedule
        .iter()
        .map(|w| {
            let code = text(&w["window_code"]);
            let d = defaults
                .iter()
                .find(|d| d.code == code && d.emission == "Continuous")
                .context("official continuous code")?;
            Ok(crate::calendar_contract::Window {
                code: code.into(),
                start: calendar_contract::clock_seconds(text(&w["start"]))?,
                end: calendar_contract::clock_seconds(text(&w["end"]))?,
                emission: d.emission.clone(),
            })
        })
        .collect()
}
pub fn close(e: &MarketCalendarEntry) -> Result<i64> {
    if !admitted(e) {
        bail!("official date unverified")
    };
    arr(&e.proof.official.as_ref().unwrap().entry["windows"])
        .iter()
        .filter(|w| e.venue != "krx" || w["window_code"] == "regular")
        .map(|w| calendar_contract::clock_seconds(text(&w["end"])))
        .collect::<Result<Vec<_>>>()?
        .into_iter()
        .max()
        .context("official_schedule_unverified")
}
#[cfg(test)]
pub(crate) mod tests {
    use super::*;
    pub(crate) fn fixture() -> (crate::test_temp::TestTempDir, Value) {
        let test_temp = crate::test_temp::TestTempDir::new("p8-w1-official");
        let root = test_temp.path().to_path_buf();
        let package = calendar_contract::contract_dir().join("fixtures/official-calendar");
        let p: Value =
            serde_json::from_slice(&std::fs::read(package.join("parity.json")).unwrap()).unwrap();
        let dir = root.join("shared/wts-official");
        std::fs::create_dir_all(dir.join("calendar-raw")).unwrap();
        std::fs::write(dir.join("official-calendar.json"), canonical(&p["wire"])).unwrap();
        let manifest: Value =
            serde_json::from_slice(&std::fs::read(package.join("source-manifest.json")).unwrap())
                .unwrap();
        for s in arr(&manifest["assets"]) {
            std::fs::copy(
                package.join(text(&s["path"])),
                dir.join(format!("calendar-raw/{}.json", text(&s["sha256"]))),
            )
            .unwrap();
        }
        (test_temp, p)
    }
    #[test]
    fn official_calendar_c1_parity() {
        assert_eq!(
            plain("<b>&copy;&NotEqualTilde;&#x80;&#1;</b><unfinished"),
            "©≂̸€ <unfinished"
        );
        let (test_temp, p) = super::tests::fixture();
        let root = test_temp.path().to_path_buf();
        let c = OfficialCalendar::load(&root).unwrap();
        assert_eq!(
            digest(&p["canonical_sample"]["value"]),
            p["canonical_sample"]["sha256"]
        );
        for case in arr(&p["cases"]) {
            let r = &c.entries[&(text(&case["venue"]).into(), text(&case["date"]).into())];
            for (key, want) in case["expected"].as_object().unwrap() {
                assert_eq!(&r[key], want, "{} {key}", case["date"])
            }
        }
        for case in arr(&p["read_cases"]) {
            let now = DateTime::parse_from_rfc3339(text(&case["now"]))
                .unwrap()
                .with_timezone(&Utc);
            assert_eq!(
                c.decision(text(&case["venue"]), text(&case["date"]), now),
                case["expected"]
            )
        }
        let mut forged = p["wire"].clone();
        forged["entries"][0]["state"] = json!("confirmed_open");
        forged.as_object_mut().unwrap().remove("generation_sha256");
        forged["generation_sha256"] = json!(digest(&forged));
        std::fs::write(
            root.join("shared/wts-official/official-calendar.json"),
            canonical(&forged),
        )
        .unwrap();
        assert!(OfficialCalendar::load(&root).is_err());
    }
}

#[cfg(test)]
mod w1_consumers {
    use super::*;
    #[test]
    #[ignore = "requires the exact gateway W1 export; selected explicitly in W1 receipts"]
    fn w1_gateway_generation_consumers() {
        let root = std::env::var("W1_EXPORT_ROOT").expect("gateway fixture required");
        let snapshot = crate::wts_calendar::load(&root).unwrap();
        let e = snapshot.entry("kr", "krx", "20261015").unwrap();
        assert!(admitted(&e));
        assert!(!admitted(
            &serde_json::from_value(serde_json::to_value(&e).unwrap()).unwrap()
        ));
        assert!(ordinary(&e));
        assert_eq!(e.state, CalendarState::RuleProjectedOpen);
        assert!(
            !e.state.is_confirmed(),
            "published schedule is not an observed trade"
        );
        for (at, want) in [
            ("2026-10-15T10:00:00+09:00", "open"),
            ("2026-10-17T10:00:00+09:00", "closed"),
            ("2028-01-01T10:00:00+09:00", "unknown"),
        ] {
            let at = DateTime::parse_from_rfc3339(at).unwrap().timestamp();
            let context = crate::session_evaluation::SessionEvaluationContext::live(
                &root,
                "J",
                at,
                at - 60,
                None,
            )
            .unwrap();
            let actual = match context.calendar_state {
                crate::session_evaluation::SessionCalendarState::KnownClosed => "closed",
                crate::session_evaluation::SessionCalendarState::KnownOpen { .. } => "open",
                crate::session_evaluation::SessionCalendarState::Unknown { .. } => "unknown",
            };
            assert_eq!(actual, want);
        }
        let engine = crate::candle_expectations::ExpectationEngine::with_calendar(
            snapshot.clone(),
            &calendar_contract::contract_dir(),
            0,
        )
        .unwrap();
        let day = NaiveDate::from_ymd_opt(2026, 10, 15).unwrap();
        let slots = engine.expected_slots("J", day, "1m").unwrap();
        assert_eq!(
            serde_json::to_value(slots).unwrap()["Available"]["slots"]
                .as_array()
                .unwrap()
                .len(),
            381
        );
        let nxt = engine.expected_slots("NX", day, "1m").unwrap();
        assert!(!serde_json::to_value(nxt).unwrap()["Available"]["slots"]
            .as_array()
            .unwrap()
            .is_empty());
        let special = NaiveDate::from_ymd_opt(2026, 1, 2).unwrap();
        assert!(engine.expected_slots("J", special, "1m").is_err());
        assert!(
            serde_json::to_value(engine.expected_slots("NX", special, "1m").unwrap()).unwrap()
                ["Available"]["slots"]
                .as_array()
                .is_some_and(|a| !a.is_empty())
        );
        let y = engine
            .expected_periods(
                "J",
                "krx",
                "Y",
                crate::candle_expectations::DateRange {
                    start: NaiveDate::from_ymd_opt(2016, 1, 1).unwrap(),
                    end: NaiveDate::from_ymd_opt(2016, 12, 31).unwrap(),
                    as_of: Utc::now(),
                },
            )
            .unwrap();
        let value = serde_json::to_value(y).unwrap();
        assert_eq!(
            value.as_object().unwrap().keys().next().unwrap(),
            "Available",
            "{value}"
        );
        let raw = std::fs::read(Path::new(&root).join("shared/wts-calendar.json")).unwrap();
        let doc: Value = serde_json::from_slice(&raw).unwrap();
        assert_eq!(
            snapshot.official_readiness()["generation_sha256"],
            doc["official_generation"]
        );
        for row in arr(&doc["entries"]) {
            let e = &row["entry"];
            if e["market"] == "us" {
                let read = snapshot
                    .entry("us", text(&e["venue"]), text(&e["date"]))
                    .unwrap();
                assert_eq!(serde_json::to_value(read).unwrap(), *e)
            }
        }
        let c = OfficialCalendar::load_generation(
            Path::new(&root),
            doc["official_generation"].as_str(),
        )
        .unwrap();
        assert_eq!(c.doc["producer_revision"], "b7-producer-a");
        assert_ne!(
            c.doc["producer_revision"],
            std::env::var("IMAGE_REVISION").expect("explicit reader revision required")
        );
        for (at, date, phase) in [
            ("2026-10-15T10:00:00-04:00", "2026-10-15", "regular"),
            ("2026-11-27T14:00:00-05:00", "2026-11-27", "after"),
        ] {
            let context = crate::us_session_authority::desk_context(
                &root,
                "NAS",
                DateTime::parse_from_rfc3339(at).unwrap().timestamp(),
                &[date.to_string()],
            )
            .unwrap();
            assert_eq!(context.authority.trading_date.as_deref(), Some(date));
            assert_eq!(context.authority.active_session.as_deref(), Some(phase));
        }
        let hash = text(&c.doc["sources"]["krx-annual-2026"]["raw_sha256"]);
        let path = Path::new(&root).join(format!("shared/wts-official/calendar-raw/{hash}.json"));
        let original = std::fs::read(&path).unwrap();
        std::fs::write(&path, b"damaged").unwrap();
        assert!(!snapshot.is_current().unwrap());
        let broken = crate::wts_calendar::load(&root).unwrap();
        assert_ne!(snapshot.generation(), broken.generation());
        assert_eq!(
            broken.entry("kr", "krx", "20261015").unwrap().state,
            CalendarState::Unverified
        );
        std::fs::write(path, original).unwrap();
        assert!(admitted(
            &crate::wts_calendar::load(&root)
                .unwrap()
                .entry("kr", "krx", "20261015")
                .unwrap()
        ));
    }
}
