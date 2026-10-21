/** Display-only web supplement; never a Holding, quote or order quantity. */
export type WebMoney = { krw: number | null; usd: number | null };
export type WebBond = { productCode: string; productName: string; maturityDate: string; quantity: number; evaluatedAmount: WebMoney; profitLossAmount: WebMoney; type: "BOND" };
export type WebSale = { baseDate: string; productCode: string; symbol: string; productName: string; quantity: number; profitLossAmount: WebMoney; commission: WebMoney; tax: WebMoney };
export type WebPart<T> = { status: string; as_of: string; data: T | null };
export type TossWebDisplay = {
 source: string; status: string; expires_at?: string; expiring: boolean;
 bonds: WebPart<{ items?: WebBond[]; evaluatedAmount: WebMoney }>;
 realized: WebPart<{ month: string; total: WebMoney; items?: WebSale[] }>;
};
/** The single source of user-facing Toss web states (owned by SW-P5): short facts only,
 * never HTTP codes, session files, operator setup or handling notes. Keys are server codes. */
export const webStateLabel = (status: string): string => ({
 ok: "조회 완료", not_queried: "조회 중", web_session_missing: "토스 웹 로그인 필요",
 web_session_expired: "토스 웹 로그인 필요", invalid_session: "조회 실패", session_file_error: "조회 실패", operator_auth_required: "조회 실패",
 operator_token_unconfigured: "조회 실패",
 blocked: "조회 실패", rate_limited: "조회 지연", timeout: "조회 지연", server_error: "조회 실패",
 network_error: "연결 확인 필요", format_error: "조회 실패", account_mismatch: "계좌 확인 불가",
 account_unverified: "계좌 확인 불가", inconsistent_data: "합계 불일치",
 pagination_error: "일부 조회 실패", partial: "일부 조회 실패", previous_month: "이전 달 값",
 request_blocked: "조회 실패", redirect_blocked: "조회 실패", http_error: "조회 실패",
}[status] ?? "미조회");
export function webMoney(value: number | null | undefined, currency: "krw" | "usd") {
 return value == null || !Number.isFinite(value) ? "미조회" : `${value.toLocaleString("ko-KR", { maximumFractionDigits: currency === "krw" ? 0 : 2 })} ${currency.toUpperCase()}`;
}
export function webTotal(officialTotal: number | null | undefined, bond: number | null | undefined) {
 return officialTotal == null || bond == null || !Number.isFinite(officialTotal) || !Number.isFinite(bond) ? null : officialTotal + bond;
}
export function webRealized(data: TossWebDisplay | null, currency: "krw" | "usd") {
 const part = data?.realized;
 return { realized: part?.data?.total[currency] ?? null, realizedStatus: part?.status ?? "web_session_missing",
  realizedSource: "토스 웹", realizedAsOf: part?.as_of ?? "", realizedCurrency: currency.toUpperCase(),
  realizedLabel: part?.data ? `이번 달 실현손익(전 시장) · ${part.data.month}${part.status === "ok" ? "" : " · 마지막 값"}` : "이번 달 실현손익(전 시장)" };
}

export function webTimestamp(at: string) {
 const date = new Date(at);
 return at && Number.isFinite(date.getTime()) ? `${new Intl.DateTimeFormat("sv-SE", { timeZone: "Asia/Seoul", year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false }).format(date)} KST` : "기준시각 미확인";
}

export function unavailableTossWeb(status: string): TossWebDisplay {
 return { source: "토스 웹", status, expires_at: "", expiring: false,
  bonds: { status, as_of: "", data: null }, realized: { status, as_of: "", data: null } };
}
