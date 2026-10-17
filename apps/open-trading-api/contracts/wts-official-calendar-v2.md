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
