/** Transport for today/minute/overseas chart reads. The server may still send an
 * `intraday_evidence*` field; the browser no longer hashes, re-judges or
 * demotes display because of it. Only the typed cache-expiry marker is read,
 * because the today-minute shape check accepts a withdrawn-current response. */
import { apiGetResponse, type ApiRequestOptions } from './client';
export type IntradayCarrier = { cacheAuthorityExpired?: boolean };
export async function apiGetIntraday<T>(path: string, options?: ApiRequestOptions): Promise<T & IntradayCarrier> {
  const response = await apiGetResponse(path, options);
  const body = await response.json() as T & IntradayCarrier & { intraday_evidence_result?: { error?: unknown } | null };
  body.cacheAuthorityExpired = body.intraday_evidence_result?.error === 'cache_authority_expired';
  return body;
}
