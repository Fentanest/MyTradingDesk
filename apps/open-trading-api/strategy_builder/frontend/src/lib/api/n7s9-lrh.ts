/** Strict persistence coverage boundary for WTS chart responses. */

type Obj = Record<string, unknown>;
const object = (value: unknown): value is Obj => value !== null && typeof value === "object" && !Array.isArray(value);
const text = (value: unknown): value is string => typeof value === "string";
const nonempty = (value: unknown): value is string => text(value) && value.length > 0;
const count = (value: unknown): value is number => typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
const integerOrNull = (value: unknown): value is number | null => value === null || count(value);
const nullableText = (value: unknown): value is string | null => value === null || text(value);
const utcOrNull = (value: unknown): value is string | null => value === null || text(value) && /(?:Z|[+-]\d{2}:\d{2})$/.test(value) && Number.isFinite(Date.parse(value));
const oneOf = (value: unknown, values: readonly string[]) => text(value) && values.includes(value);
const has = (value: Obj, keys: readonly string[]) => keys.every((key) => Object.hasOwn(value, key));
const allCounts = (value: Obj, keys: readonly string[]) => keys.every((key) => count(value[key]));
const hash = (value: unknown, prefix = "") => text(value) && new RegExp(`^${prefix}[a-f0-9]{64}$`).test(value);

export type PersistenceIdentity = {
  asset: string; market: string; venue: string; symbol: string; timeframe: string; market_timezone: string;
};
export type PersistenceCoverage = Obj & {
  schema_version: 1;
  scope: "returned_confirmed_history";
  identity: PersistenceIdentity;
  requested_range: { from_ts: number | null; to_ts: number | null };
  evaluated_range: { from_ts: number; to_ts: number } | null;
  status: "verified" | "partial" | "unavailable" | "conflict" | "empty";
  coverage_state: "complete" | "incomplete" | "unavailable" | "conflict" | "empty";
  coverage_complete: boolean;
  reason: string | null;
  observed_at: string | null;
  historical_rows: number | null;
  excluded_live_rows: number | null;
  source_mix: { unit: "returned_historical_row"; total: number; ls: number; kis: number; legacy_unattributed: number; unknown: number } | null;
  missing_buckets: { coordinate_id: string; bucket_id: string; reason: string }[] | null;
  generation: { snapshot_id: string | null; calendar: string | null; slot_contract: string | null };
  segments: Array<{
    identity: PersistenceIdentity; from_ts: number; to_ts: number;
    ledger_epoch: string | null; metadata_generation: number | null;
    coordinate_snapshot_id: string; rows_sha256: string; proof_ids: string[]; tx_ids: string[];
  }>;
  rows_sha256: string | null;
  truncated: boolean;
};

export function unavailablePersistenceCoverage(reason: string, truncated = reason === "metadata_too_large"): PersistenceCoverage {
  return {
    schema_version: 1,
    scope: "returned_confirmed_history",
    identity: { asset: "", market: "", venue: "", symbol: "", timeframe: "", market_timezone: "" },
    requested_range: { from_ts: null, to_ts: null }, evaluated_range: null,
    status: "unavailable", coverage_state: "unavailable", coverage_complete: false,
    reason, observed_at: null, historical_rows: null, excluded_live_rows: null,
    source_mix: null, missing_buckets: null,
    generation: { snapshot_id: null, calendar: null, slot_contract: null },
    segments: [], rows_sha256: null, truncated,
  };
}

function persistenceIdentity(value: unknown): value is PersistenceIdentity {
  return object(value) && ["asset", "market", "venue", "symbol", "timeframe", "market_timezone"].every((key) => nonempty(value[key]) && String(value[key]).length <= 128);
}

/** Unknown additive keys survive a valid decode. Invalid/future/absent metadata
 * is downgraded locally and never invalidates the OHLCV response. */
export function decodePersistenceCoverage(raw: unknown, expected: Partial<PersistenceIdentity> = {}): PersistenceCoverage {
  if (raw === undefined) return unavailablePersistenceCoverage("old_server_or_not_supported");
  if (raw === null || !object(raw)) return unavailablePersistenceCoverage("invalid_metadata");
  let encodedBytes = 0;
  try { encodedBytes = new TextEncoder().encode(JSON.stringify(raw)).byteLength; } catch { return unavailablePersistenceCoverage("invalid_metadata"); }
  if (encodedBytes > 1 << 20) return unavailablePersistenceCoverage("metadata_too_large");
  if (typeof raw.schema_version === "number" && raw.schema_version > 1) return unavailablePersistenceCoverage("unsupported_version");
  const required = ["schema_version", "scope", "identity", "requested_range", "evaluated_range", "status", "coverage_state", "coverage_complete", "reason", "observed_at", "historical_rows", "excluded_live_rows", "source_mix", "missing_buckets", "generation", "segments", "rows_sha256", "truncated"];
  if (raw.schema_version !== 1 || raw.scope !== "returned_confirmed_history" || !has(raw, required) || !persistenceIdentity(raw.identity)) return unavailablePersistenceCoverage("invalid_metadata");
  const identity = raw.identity;
  if (Object.entries(expected).some(([key, value]) => value !== undefined && identity[key as keyof PersistenceIdentity] !== value)) return unavailablePersistenceCoverage("identity_mismatch");
  if (!object(raw.requested_range) || !has(raw.requested_range, ["from_ts", "to_ts"]) || !integerOrNull(raw.requested_range.from_ts) || !integerOrNull(raw.requested_range.to_ts)) return unavailablePersistenceCoverage("invalid_metadata");
  if (raw.evaluated_range !== null && (!object(raw.evaluated_range) || !has(raw.evaluated_range, ["from_ts", "to_ts"]) || !count(raw.evaluated_range.from_ts) || !count(raw.evaluated_range.to_ts) || raw.evaluated_range.from_ts > raw.evaluated_range.to_ts)) return unavailablePersistenceCoverage("invalid_metadata");
  if (!oneOf(raw.status, ["verified", "partial", "unavailable", "conflict", "empty"]) || !oneOf(raw.coverage_state, ["complete", "incomplete", "unavailable", "conflict", "empty"]) || typeof raw.coverage_complete !== "boolean" || !nullableText(raw.reason) || !utcOrNull(raw.observed_at) || !(raw.historical_rows === null || count(raw.historical_rows)) || !(raw.excluded_live_rows === null || count(raw.excluded_live_rows)) || typeof raw.truncated !== "boolean") return unavailablePersistenceCoverage("invalid_metadata");
  if (raw.coverage_complete && (raw.status !== "verified" || raw.coverage_state !== "complete" || raw.truncated)) return unavailablePersistenceCoverage("invalid_metadata");
  if (raw.source_mix !== null) {
    const sourceMix = raw.source_mix;
    if (!object(sourceMix) || sourceMix.unit !== "returned_historical_row" || !allCounts(sourceMix, ["total", "ls", "kis", "legacy_unattributed", "unknown"])) return unavailablePersistenceCoverage("invalid_metadata");
    if (Number(sourceMix.total) !== Number(sourceMix.ls) + Number(sourceMix.kis) + Number(sourceMix.legacy_unattributed) + Number(sourceMix.unknown)) return unavailablePersistenceCoverage("invalid_metadata");
  }
  if (raw.missing_buckets !== null && (!Array.isArray(raw.missing_buckets) || raw.missing_buckets.length > 4096 || !raw.missing_buckets.every((item) => object(item) && hash(item.coordinate_id, "coord1:") && nonempty(item.bucket_id) && nonempty(item.reason)))) return unavailablePersistenceCoverage(raw.missing_buckets && Array.isArray(raw.missing_buckets) && raw.missing_buckets.length > 4096 ? "metadata_too_large" : "invalid_metadata");
  if (!object(raw.generation) || !has(raw.generation, ["snapshot_id", "calendar", "slot_contract"]) || ![raw.generation.snapshot_id, raw.generation.calendar, raw.generation.slot_contract].every(nullableText)) return unavailablePersistenceCoverage("invalid_metadata");
  if (!Array.isArray(raw.segments) || raw.segments.length > 256) return unavailablePersistenceCoverage(Array.isArray(raw.segments) && raw.segments.length > 256 ? "metadata_too_large" : "invalid_metadata");
  let proofCount = 0;
  for (const segment of raw.segments) {
    if (!object(segment) || !has(segment, ["identity", "from_ts", "to_ts", "ledger_epoch", "metadata_generation", "coordinate_snapshot_id", "rows_sha256", "proof_ids", "tx_ids"]) || !persistenceIdentity(segment.identity) || !count(segment.from_ts) || !count(segment.to_ts) || segment.from_ts > segment.to_ts || !nullableText(segment.ledger_epoch) || !(segment.metadata_generation === null || count(segment.metadata_generation)) || !nonempty(segment.coordinate_snapshot_id) || !hash(segment.rows_sha256) || !Array.isArray(segment.proof_ids) || !segment.proof_ids.every(nonempty) || !Array.isArray(segment.tx_ids) || !segment.tx_ids.every(nonempty)) return unavailablePersistenceCoverage("invalid_metadata");
    if (segment.proof_ids.length > 1024 || segment.tx_ids.length > 1024) return unavailablePersistenceCoverage("metadata_too_large");
    proofCount += segment.proof_ids.length + segment.tx_ids.length;
    if (proofCount > 1024) return unavailablePersistenceCoverage("metadata_too_large");
  }
  if (!(raw.rows_sha256 === null || hash(raw.rows_sha256))) return unavailablePersistenceCoverage("invalid_metadata");
  if (raw.coverage_complete && (
    raw.evaluated_range === null || raw.historical_rows === null || raw.excluded_live_rows === null ||
    raw.source_mix === null || raw.segments.length === 0 || !hash(raw.rows_sha256) || raw.reason !== null ||
    raw.segments.some(segment => segment.proof_ids.length === 0 || !hash(segment.coordinate_snapshot_id, "csnap1:"))
  )) return unavailablePersistenceCoverage("invalid_metadata");
  return raw as PersistenceCoverage;
}
