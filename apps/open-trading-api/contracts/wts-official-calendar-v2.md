# WTS official calendar projection, schema 2

The existing gateway `WTSCalendar.Start` owns the immediate/30-minute collection
and atomic publication. US 2026/2027/Finnhub calculation is unchanged. No candle
service, broker credential, candle filesystem, cross mount, or new service is an
input. The public transport is `wtsOfficialTransportNew().Fetch`.

`shared/wts-official` is WTS-owned. Sanitized public bytes live under
`calendar-raw/<sha256>.json`. The C1 generation format and its catalog, semantic
request identity (without OTP/CSRF/cookies), native replay, scoped failures and
no-hard-expiry rules remain `official-calendar-v1.md`. The current producer
pointer is `official-calendar.json`; immutable generations are retained under
`generations/<generation_sha256>.json` before `shared/wts-calendar.json` changes.

Schema 2 adds `official_generation` to the WTS envelope. Its KR entries carry the
C1 row in `proof.official.entry` and that same generation SHA. Go and Rust verify
that generation, installed contract/catalog/source hashes, annual extraction
and each row at the publication clock. `producer_revision` remains hashed
provenance; it need not equal the reader's `IMAGE_REVISION` (B7). They
then apply the current clock and scoped raw-integrity failures. The private
admission marker is never serialized. A kind, state or boolean in JSON cannot
supply that marker. Cached snapshots invalidate when their actual files change.

The schedule authorizes dates and specified sessions only. RuleProjected remains
RuleProjected; global `is_confirmed` is unchanged. Complete ordinary schedules
reuse existing order/auction declarations. Explicit NXT special windows replace
only the corresponding slots; absent special clocks never regain ordinary hours.
KRX continuous slots end at the existing closing-auction boundary, not at the raw
regular session's end. Date-only historical/special evidence can support period
dates, but minute checks need a verified compatible schedule and period closure
needs the actual last open date's close plus existing settlement delay. Historical
KRX clocks that do not establish the declared auction attribution remain minute
unavailable. This is neither trade observation nor candle completeness proof.

Schema 1 retains its previous validation and limitations. Already validated,
cutoff-limited WTS historical snapshots retain their evidence and do not become
new official proofs. New official coverage has no 20261013 cutoff. Optional
history-import failure does not suppress official dates. US and H0STMKO0/J5/VI,
connection, feed and order protection gates are unchanged.

`official_schedule` in the session/query response exposes generation, as_of, age,
stale/degraded and failure scope. Reader readiness exposes the validated generation
and collection status. Stale is informational; network failure preserves valid
coverage. An unpublished year, raw integrity failure or relevant unresolved
change remains unavailable only within its actual scope.

Runtime migration and rollback commands and unexecuted gates are recorded in
`.sol-logs/P8-OFFICIAL-CALENDAR-W1/migration-runbook.md`. Both readers and the
producer must use compatible contracts and replay semantics. For the first B7
transition, validate new core/feed readers against the existing producer before
switching the API producer. Keep actual image labels and revisions unchanged.
Rollback restores matching old G/R/F images and projection/generation/raw, then
actually reads them with all three old readers; new-reader success is not rollback
proof. Schema 1 rollback also requires its corresponding projection and reader.

— Codx

## CALIMP P2: market-calendar import reader coexistence (2026-10-19)

P2 adds readers only. `WTSCalendar.Start`, collection schedules, and production
`publish` remain unchanged. Schema 1 and existing schema 2 official/historical
rows keep their previous admission, including the current historical cutoff.
The 2026 replacement and historical cutoff reduction belong to P3, after reader
rollout. An import-only schema 2 envelope may omit `official_generation`; a mixed
file retains the matching official generation for its official rows.

An imported row has source `market-calendar:import`, proof kind
`market-calendar-import-v1`, and `proof.import` fields `generation_id`,
`manifest_sha256`, `file_sha256`, `converter_version` (`mcal-convert-v1`), and
`received_at`. Existing `source_refs` and `source_row_hashes` bind the exact raw
JSON row bytes, in NYSE/Nasdaq order for US rows. The canonical proof hash includes
this metadata. Earlier P1 shadow rows without this metadata are unverified and
must be regenerated before consumption.

Readers use the WTS-owned archive
`shared/market-calendar-import/bundles/<manifest_sha256>/{manifest.json,
received.json,calendar-YYYY.json}` and `shared/market-calendar-import/freshness.json`.
They verify archived manifest and file bytes, generation/receipt, row hashes,
converter version and publication clock, and recompute the stored internal row.
Go reuses the P1 converter; feed already imports that Go reader. Rust independently
implements the same normalization, effective-date contract comparison, US merge,
proof hash and boundary validation. No new service, library, network reader,
candle repository input, or gateway HTTP dependency is introduced.

A missing archive, hash mismatch, or conversion mismatch quarantines imported
rows depending on that evidence as `unverified`; unrelated rows remain readable.
Malformed JSON/envelope/coordinates and duplicate coordinates retain file-level
rejection. Verified ordinary imports use the session contract effective on that
date; special windows replace the defaults. US early-close premarket and after
remain explicit; unspecified daytime remains unknown. Missing/held/stale scopes
block admission, except the existing narrow unpublished-US-venue rule. Latest
freshness may revoke but cannot extend the archived valid scope clock. More than
48 hours is shown through `official_schedule.stale`; the session/order response
omits continuously changing `age_seconds` so warning age cannot invalidate an
unchanged order confirmation (the public query retains age). More than seven days is
unverified and blocks orders and history admission. File changes (including
missing-file recovery) and clock thresholds invalidate caches; imported state
changes also change Rust's snapshot generation.
P3 producers must republish `wts-calendar.json` for every new manifest bundle; otherwise the archived scope becomes unverified after seven days despite newer freshness.

P3 preserves all referenced immutable bundles and publishes readable public
archive files for G/R/F (directory traverse and file read permissions, including
feed UID 65532). The P1 shadow importer's private output modes and two-bundle
retention are not an approved production publication policy. A successful
root-user unit test does not prove the feed container can read that archive.

Rollback requires the old G/R/F binaries **and** their matching original
projection/official generation/raw. Old readers reject a mixed schema 2 file
containing an imported KR row at file scope; switching only the binaries is not
a valid rollback. Retain imported bytes for investigation. Deployment gates and
isolated probe evidence are described in the deployment runbook.

— Codx


## CALIMP P3 producer (2026-10-19)

Startup and the existing authenticated manual action now receive the public import;
fixed daily receive times are 06:30, 07:30, 12:00 and 18:00 Asia/Seoul. A successful
receive republishes the projection even for a clock-only manifest change. Failed
receives preserve the prior projection/bundle; newly fetched held/stale scopes
revoke via freshness before year-file downloads finish. The P2 converter and
archived-manifest replay remain the authority. Legacy Finnhub/official collectors
are retained but have no startup or manual entry point (removal belongs to P4).
Before the first successful receive/publication, startup retries every five minutes
(up to twelve retries, or the next scheduled receive if sooner). Manual success
also ends startup recovery. Public import paths remain 0755/0644.
After a verified receive/publication attempt, retain the union of all bundle hashes
referenced by current rows, `previous_import_bundles`, the current receive pointer,
and the three newest bundles by original received time. The previous reference
list and current rows publish atomically in the same document; unreadable references
abort cleanup. Reusing an archived hash preserves its original received clock/bytes.
Older rollback sets must be copied outside the automatically pruned archive.

F1 freezes all **9,029 rows through 20251231** from the 11,219-row WTS publication in
`contracts/wts-calendar-history-frozen-20261019.json`, SHA256
`1114e5a1e590fc97493699e1fa995c6dbf44b44d6da4e520678fbe4bc16f3419`.
Its migration metadata records the source publication SHA, official generation,
publication time and migration time. Status, state, boundaries and proof are copied
without rewriting. New publications carry `frozen_history_sha256`; Go/Rust verify
the file hash, current slot contract and exact pre-cutoff row before admission.
Official rows admitted this way do not load any official generation/raw or collector;
the internal verified flag is set only after exact replay. Historical proof strings
remain the original audit evidence. P4 must retain frozen admission and the existing
proof/schedule interpretation while removing collection code. Each G/R/F image ships
the same file in `/app/contracts`. Missing or invalid frozen input fails publication
and preserves the prior projection. 2026 onward remains import-only.
The new envelope requires matching F1 readers; a P2 reader alone cannot admit it.
Previous images and their matching public evidence are required to restore the old
producer. See deployment-runbook.md, CALIMP P3, for the pre-shipment gates. — Codx

## Public calendar import v2 (2026-12-08)

The public import source moves to `public/v2/`. Both readers accept manifest
`schema_version` `1` (retained v1 bundles replayed from disk) and `2` (library,
rules and cross-check v2 bundles); `0`, `3` and every other value stay rejected.

v2 rows omit `sources`. Their manifests omit `evidence_generation`,
`unpublished`, `unpublished_evidence`, `annual_evidence` and
`source_manifest_sha256`, and add `library_versions`, `cross_check` and
`scopes[].basis` (`historical_seed` or `library_rules`). A US `held` scope
without `unpublished`/`unpublished_evidence` keeps the day `unverified`
(fail-closed); no NYSE-only promotion is inferred from the missing fields.

Replay proof is unchanged: immutable bundle manifest, year-file and raw row
bytes are re-hashed, the projection is recomputed with `scope.basis` recorded in
`source_grades`, and `stale`, `held` and seven-day expiry still block admission.

— DeepSeek
