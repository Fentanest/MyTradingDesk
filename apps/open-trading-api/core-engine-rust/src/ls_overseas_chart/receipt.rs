//! N15 receipt-backed display projection: one W-A1 snapshot becomes desk rows.
//! Display observations only; never canonical bars or strategy input.
use super::*;
#[derive(Clone, Debug)]
pub(super) struct N15ReceiptAtom {
    pub(super) bar: crate::candle::Candle,
    pub(super) owner_id: Option<String>,
    pub(super) flush_seq: Option<u64>,
    pub(super) origin: Option<String>,
    pub(super) state: crate::n16_writer_receipt_adapter::ReceiptEvidenceState,
    pub(super) source: Option<String>,
    pub(super) session: Option<String>,
    pub(super) capture_coverage: Option<String>,
    pub(super) finality: Option<String>,
    pub(super) observed_at: Option<i64>,
    pub(super) collection_generation: Option<String>,
}

/// Display observations only. This input never supplies canonical bars/candles.
#[derive(Clone, Debug)]
pub(super) struct N15ReceiptSnapshot {
    pub(super) stream_generation: String,
    pub(super) store_revision: u64,
    pub(super) current_authority_verified: bool,
    pub(super) source: String,
    pub(super) session: String,
    pub(super) capture_coverage: String,
    pub(super) observed_at: i64,
    pub(super) atoms: Vec<N15ReceiptAtom>,
}

#[derive(Debug)]
pub(super) struct N15Projection {
    pub(super) rows: Vec<Value>,
    pub(super) source_generation: String,
    pub(super) evidence_generation: String,
    pub(super) content_generation: String,
    pub(super) forming: Option<Value>,
    pub(super) valid_until: Option<i64>,
    pub(super) reason: &'static str,
}

pub(super) fn n15_receipt_snapshot(
    series: crate::series_fetch::CheckedCandleBatchSeries,
    now: chrono::DateTime<chrono::Utc>,
) -> Option<N15ReceiptSnapshot> {
    n15_receipt_snapshot_with_consumer(series, |evidence| {
        crate::n16_writer_receipt_adapter::consume_runtime_writer_receipt_batch(now, evidence).ok()
    })
}

pub(super) fn n15_receipt_snapshot_with_consumer<F>(
    series: crate::series_fetch::CheckedCandleBatchSeries,
    consume: F,
) -> Option<N15ReceiptSnapshot>
where
    F: FnOnce(
        &[crate::n16_writer_receipt_adapter::EvidenceBar],
    ) -> Option<crate::n16_writer_receipt_adapter::ConsumedReceiptBatch>,
{
    let source = series.source.as_deref()?.trim();
    let session = series.session.as_deref()?.trim();
    let capture_coverage = series.capture_coverage.as_deref()?.trim();
    let observed_at = chrono::DateTime::parse_from_rfc3339(series.observed_at.as_deref()?)
        .ok()?
        .timestamp();
    if source.is_empty()
        || source == "mixed"
        || !matches!(
            session,
            us_session::DAYTIME | us_session::PREMARKET | us_session::REGULAR | us_session::AFTER
        )
        || capture_coverage != "complete"
    {
        return None;
    }
    if series.bars.len() != series.writer_receipts.len() {
        return None;
    }
    let mut evidence = Vec::new();
    let mut evidence_indexes = Vec::new();
    let mut atoms = Vec::with_capacity(series.bars.len());
    for (bar, receipt) in series.bars.into_iter().zip(series.writer_receipts) {
        if receipt.ts != bar.ts {
            return None;
        }
        let owner_id = receipt.owner_id.clone();
        let flush_seq = receipt.flush_seq;
        let origin = receipt.origin.clone();
        if let (Some(owner_id), Some(flush_seq), Some(origin)) =
            (owner_id.clone(), flush_seq, origin.clone())
        {
            evidence_indexes.push(atoms.len());
            evidence.push(crate::n16_writer_receipt_adapter::EvidenceBar {
                owner_id,
                flush_seq,
                sink: receipt.sink.clone(),
                bucket_ts: bar.ts,
                o: bar.open,
                h: bar.high,
                l: bar.low,
                c: bar.close,
                v: bar.volume,
                origin,
            });
        }
        atoms.push(N15ReceiptAtom {
            bar,
            owner_id,
            flush_seq,
            origin,
            state: crate::n16_writer_receipt_adapter::ReceiptEvidenceState::AuthorityUnverified,
            source: receipt.source,
            session: receipt.session,
            capture_coverage: receipt.capture_coverage,
            finality: receipt.finality,
            observed_at: receipt.observed_at.as_deref().and_then(|value| {
                chrono::DateTime::parse_from_rfc3339(value)
                    .ok()
                    .map(|instant| instant.timestamp())
            }),
            collection_generation: None,
        });
    }
    if evidence.is_empty() {
        return None;
    }
    let consumed = consume(&evidence)?;
    for ((index, evidence_state), generation) in evidence_indexes
        .into_iter()
        .zip(consumed.states)
        .zip(consumed.collection_generations)
    {
        atoms[index].state = evidence_state;
        atoms[index].collection_generation = generation;
    }
    Some(N15ReceiptSnapshot {
        stream_generation: consumed.stream_generation,
        store_revision: consumed.store_revision,
        current_authority_verified: consumed.current_authority_verified,
        source: source.to_string(),
        session: session.to_string(),
        capture_coverage: capture_coverage.to_string(),
        observed_at,
        atoms,
    })
}

pub(super) fn n15_receipt_projection(
    receipt: &N15ReceiptSnapshot,
    request: &DeskChartRequest,
    windows: &[crate::us_session_authority::DeskSessionWindow],
    authority: &crate::us_session_authority::Authority,
    request_generation: &str,
    as_of: i64,
) -> Option<N15Projection> {
    let minutes: i64 = request.period.strip_suffix('m')?.parse().ok()?;
    if !matches!(minutes, 1 | 3 | 5 | 10 | 15 | 30)
        || receipt.capture_coverage != "complete"
        || receipt.source.trim().is_empty()
    {
        return None;
    }
    let active = windows.iter().find(|window| {
        window.session == receipt.session
            && window.session_start_ts <= as_of
            && as_of < window.end_ts
            && authority.trading_date.as_deref() == Some(window.trading_date.as_str())
    })?;
    let width = minutes * 60;
    let price_basis = "receipt_trade_ohlcv_v1";
    let source_generation = crate::intraday_generation::hash(&json!([
        "n15-b2-source.v1",
        receipt.source,
        receipt.session,
        receipt.capture_coverage,
        receipt.observed_at,
        active.trading_date,
        active.calendar_generation,
        active.slot_generation,
        price_basis,
    ]))
    .ok()?;
    let evidence_identity: Vec<Value> = receipt
        .atoms
        .iter()
        .map(|atom| {
            json!([
                atom.bar.ts,
                atom.owner_id,
                atom.flush_seq,
                atom.origin,
                format!("{:?}", atom.state),
                atom.source,
                atom.session,
                atom.capture_coverage,
                atom.finality,
                atom.observed_at,
                atom.collection_generation,
                atom.bar.open,
                atom.bar.high,
                atom.bar.low,
                atom.bar.close,
                atom.bar.volume,
            ])
        })
        .collect();
    let evidence_generation = crate::intraday_generation::hash(&json!([
        "n15-b2-evidence.v1",
        receipt.stream_generation,
        receipt.store_revision,
        receipt.current_authority_verified,
        source_generation,
        evidence_identity,
    ]))
    .ok()?;

    let mut buckets: BTreeMap<i64, Vec<&N15ReceiptAtom>> = BTreeMap::new();
    for atom in &receipt.atoms {
        if atom.bar.ts < active.session_start_ts
            || atom.bar.ts >= active.end_ts
            || atom.bar.ts % 60 != 0
        {
            continue;
        }
        let bucket = active.session_start_ts
            + (atom.bar.ts - active.session_start_ts).div_euclid(width) * width;
        buckets.entry(bucket).or_default().push(atom);
    }
    let mut rows = Vec::new();
    let mut forming_row_index = None;
    for (bucket_start, atoms) in buckets {
        let bucket_end = (bucket_start + width).min(active.end_ts);
        let time_complete = bucket_end <= as_of;
        let expected_end = if time_complete {
            bucket_end
        } else {
            ((as_of.div_euclid(60) * 60) + 60).min(bucket_end)
        };
        if expected_end <= bucket_start {
            continue;
        }
        let required_count = ((expected_end - bucket_start) / 60) as usize;
        let mut by_slot: BTreeMap<i64, Vec<&N15ReceiptAtom>> = BTreeMap::new();
        for atom in atoms {
            if atom.bar.ts < expected_end {
                by_slot.entry(atom.bar.ts).or_default().push(atom);
            }
        }
        let mut eligible = Vec::with_capacity(required_count);
        let mut failure_reason = None;
        let mut collection_generation: Option<&str> = None;
        for offset in 0..required_count {
            let slot = bucket_start + offset as i64 * 60;
            let Some(slot_atoms) = by_slot.get(&slot) else {
                failure_reason = Some("receipt_missing");
                break;
            };
            if slot_atoms.len() != 1 {
                failure_reason = Some("evidence_conflict");
                break;
            }
            let atom = slot_atoms[0];
            if atom.source.as_deref() != Some(receipt.source.as_str())
                || atom.session.as_deref() != Some(receipt.session.as_str())
                || atom.capture_coverage.as_deref() != Some("complete")
            {
                failure_reason = Some("source_generation_mismatch");
                break;
            }
            let Some(atom_generation) = atom.collection_generation.as_deref() else {
                failure_reason = Some("evidence_generation_unavailable");
                break;
            };
            if collection_generation.is_some_and(|expected| expected != atom_generation) {
                failure_reason = Some("evidence_generation_mismatch");
                break;
            }
            collection_generation = Some(atom_generation);
            match atom.state {
                crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBacked => {
                    eligible.push(atom)
                }
                crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBackedGenerated => {
                    failure_reason = Some("no_trade_proof_unavailable")
                }
                crate::n16_writer_receipt_adapter::ReceiptEvidenceState::StoreFailure => {
                    failure_reason = Some("store_failure")
                }
                crate::n16_writer_receipt_adapter::ReceiptEvidenceState::RetiredFenced => {
                    failure_reason = Some("retired_fenced")
                }
                crate::n16_writer_receipt_adapter::ReceiptEvidenceState::AuthorityUnverified => {
                    failure_reason = Some("authority_unverified")
                }
            }
            if failure_reason.is_some() {
                break;
            }
        }
        let receipt_atoms: Vec<Value> = eligible
            .iter()
            .map(|atom| {
                json!({
                    "ts": atom.bar.ts,
                    "owner_id": atom.owner_id,
                    "flush_seq": atom.flush_seq,
                    "origin": atom.origin,
                    "state": match atom.state {
                        crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBacked => "receipt_backed",
                        _ => unreachable!("only eligible atoms are serialized"),
                    },
                    "source": atom.source,
                    "finality": atom.finality,
                    "observed_at": atom.observed_at,
                    "collection_generation": atom.collection_generation,
                })
            })
            .collect();
        let trade = &eligible;
        let no_trade_count = 0usize;
        let finality_proven = time_complete
            && failure_reason.is_none()
            && eligible.iter().all(|atom| {
                atom.finality.as_deref() == Some("final")
                    && atom
                        .observed_at
                        .is_some_and(|proof_end| proof_end >= atom.bar.ts.saturating_add(60))
            });
        if time_complete && failure_reason.is_none() && !finality_proven {
            failure_reason = Some("finality_unproven");
        }
        let forming_allowed = !time_complete
            && receipt.current_authority_verified
            && failure_reason.is_none()
            && eligible.iter().enumerate().all(|(index, atom)| {
                let Some(proof_end) = atom.observed_at else {
                    return false;
                };
                if proof_end > as_of {
                    return false;
                }
                if index + 1 == eligible.len() {
                    matches!(atom.finality.as_deref(), Some("forming") | Some("final"))
                        // A forming tail is publishable only when this exact
                        // request horizon is proven.  Merely observing some
                        // part of the minute after its start would let a stale
                        // receipt (for example proof_end=610) satisfy a later
                        // request (as_of=620) without any new evidence.
                        && proof_end >= as_of
                } else {
                    atom.finality.as_deref() == Some("final")
                        && proof_end >= atom.bar.ts.saturating_add(60)
                }
            })
            && authority.state == "open"
            && authority.valid_until > as_of
            && authority.active_session.as_deref() == Some(receipt.session.as_str());
        let (state, reason, o, h, l, c, v) = if let Some(reason) = failure_reason {
            (
                "unavailable",
                reason,
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
            )
        } else if !finality_proven && !forming_allowed {
            (
                "unavailable",
                "authority_unverified",
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
            )
        } else if trade.is_empty() {
            (
                "no_trade",
                "verified_no_trade",
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
            )
        } else {
            let first = eligible.first()?.bar;
            let last = eligible.last()?.bar;
            let high = eligible
                .iter()
                .map(|atom| atom.bar.high)
                .fold(f64::NEG_INFINITY, f64::max);
            let low = eligible
                .iter()
                .map(|atom| atom.bar.low)
                .fold(f64::INFINITY, f64::min);
            let volume = eligible.iter().map(|atom| atom.bar.volume).sum::<f64>();
            (
                if finality_proven { "final" } else { "forming" },
                if finality_proven {
                    "verified_aggregate"
                } else {
                    "verified_prefix"
                },
                json!(first.open),
                json!(high),
                json!(low),
                json!(last.close),
                json!(volume),
            )
        };
        let row_index = rows.len();
        rows.push(json!({
            "ts": bucket_start,
            "ts_end": bucket_end,
            "trading_date": active.trading_date,
            "market_session": active.session,
            "attribution": "confirmed",
            "kind": "own_minute",
            "state": state,
            "reason": reason,
            "price_basis": if matches!(state, "final" | "forming") { json!(price_basis) } else { Value::Null },
            "o": o, "h": h, "l": l, "c": c, "v": v,
            "data_as_of": receipt.observed_at.min(as_of),
            "required_count": required_count,
            "verified_trade_count": trade.len(),
            "verified_no_trade_count": no_trade_count,
            "source_generation": source_generation,
            "evidence_generation": evidence_generation,
            "origin": "writer_receipt",
            "receipt_atoms": receipt_atoms,
        }));
        if state == "forming" {
            forming_row_index = Some(row_index);
        }
    }
    if rows.is_empty() {
        return None;
    }
    let content_generation = crate::intraday_generation::hash(&json!([
        "n15-b2-content.v1",
        request_generation,
        source_generation,
        evidence_generation,
        rows,
    ]))
    .ok()?;
    let valid_until = forming_row_index.map(|_| {
        authority
            .valid_until
            .min((as_of.div_euclid(60) + 1).saturating_mul(60))
    });
    let forming = forming_row_index.map(|row_index| {
        let row = &rows[row_index];
        json!({
            "row_index": row_index,
            "ts": row["ts"],
            "ts_end": row["ts_end"],
            "trading_date": active.trading_date,
            "session": active.session,
            "session_start_ts": active.session_start_ts,
            "price_basis": price_basis,
            "request_generation": request_generation,
            "content_generation": content_generation,
            "calendar_generation": active.calendar_generation,
            "slot_generation": active.slot_generation,
            "source_generation": source_generation,
            "evidence_generation": evidence_generation,
            "data_as_of": receipt.observed_at.min(as_of),
            "valid_until": valid_until,
        })
    });
    let reason = if forming.is_some() {
        "verified_prefix"
    } else if rows.iter().any(|row| row["state"] == "final") {
        "verified_aggregate"
    } else if rows.iter().all(|row| row["state"] == "no_trade") {
        "verified_no_trade"
    } else {
        "evidence_unavailable"
    };
    Some(N15Projection {
        rows,
        source_generation,
        evidence_generation,
        content_generation,
        forming,
        valid_until,
        reason,
    })
}
