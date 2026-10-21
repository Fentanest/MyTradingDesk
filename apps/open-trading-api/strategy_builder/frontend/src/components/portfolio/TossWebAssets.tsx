"use client";

import { useEffect, useState, type CSSProperties } from "react";
import { apiGet } from "@/lib/api/client";
import { type TossWebDisplay, type WebMoney, webStateLabel, webTotal, webTimestamp, unavailableTossWeb } from "@/lib/api/toss-web";
import type { PortfolioPageValuation } from "@/lib/api/portfolio";

export function useTossWeb(enabled: boolean, identity = "", expectedAccountRef = "", operatorToken = "") {
 const scope = `${identity}:${expectedAccountRef}:${operatorToken}`;
 const [state, setState] = useState<{ identity: string; value: TossWebDisplay | null }>({ identity: scope, value: null });
 useEffect(() => {
  if (!enabled) return;
  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout>;
  const load = async () => {
   try {
    const value = await apiGet<TossWebDisplay>(`/api/portfolio/toss-web${operatorToken ? "/details" : ""}${expectedAccountRef ? `?account_ref=${encodeURIComponent(expectedAccountRef)}` : ""}`, { signal: controller.signal, headers: operatorToken ? { Authorization: `Bearer ${operatorToken}` } : undefined });
    if (!value || typeof value.status !== "string" || !value.bonds || !value.realized) throw new Error("format");
    if (!controller.signal.aborted) setState({ identity: scope, value });
   } catch (error) {
    const status = (error as { statusCode?: number }).statusCode;
    if (!controller.signal.aborted) setState(previous => ({ identity: scope, value: operatorToken && status === 503 ? unavailableTossWeb("operator_token_unconfigured") : status === 401 || status === 403 ? unavailableTossWeb("operator_auth_required") : previous.identity === scope && previous.value ? {
     ...previous.value, status: "network_error", bonds: { ...previous.value.bonds, status: "network_error" }, realized: { ...previous.value.realized, status: "network_error" },
    } : unavailableTossWeb("network_error") }));
   } finally {
    if (!controller.signal.aborted) timer = setTimeout(load, 5000);
   }
  };
  void load();
  return () => { controller.abort(); clearTimeout(timer); };
 }, [enabled, identity, expectedAccountRef, operatorToken, scope]);
 return enabled && state.identity === scope && state.value ? state.value : unavailableTossWeb("not_queried");
}
const stamp = webTimestamp;
const metricsGrid: CSSProperties = { display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(180px, 1fr))", gap: "8px 16px", margin: "10px 0 0" };
const term: CSSProperties = { fontSize: 12, color: "var(--ds-ink-muted)" };
const value: CSSProperties = { margin: "2px 0 0", fontVariantNumeric: "tabular-nums" };
/** Same units as the rest of the portfolio: 원 without decimals, USD with two. */
function money(value: number | null | undefined, currency: "krw" | "usd") {
 if (value == null || !Number.isFinite(value)) return "미조회";
 return currency === "krw"
  ? `${value.toLocaleString("ko-KR", { maximumFractionDigits: 0 })}원`
  : `${value.toLocaleString("ko-KR", { minimumFractionDigits: 2, maximumFractionDigits: 2 })} USD`;
}
const portfolioDual = (amount: WebMoney) => `${money(amount.krw, "krw")} / ${money(amount.usd, "usd")}`;

/** Portfolio Toss web supplement shown to the account holder: amounts, states and
 * times only. Operator authentication and login procedures are not part of this
 * screen. */
export function PortfolioTossWebSummary({ data, officialUSD, officialKRW, officialAsOf }: {
 data: TossWebDisplay | null; officialUSD?: number | null; officialKRW?: number | null; officialAsOf?: string;
}) {
 const bonds = data?.bonds, realized = data?.realized;
 const stale = bonds?.data != null && bonds.status !== "ok";
 return <section className="ds-card" aria-label="토스 웹 채권 및 실현손익" style={{ padding: 16, marginTop: 14, minWidth: 0 }}>
  <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 8 }}>
   <h3 style={{ margin: 0 }}>토스 채권·실현손익</h3>
   <span className="ds-badge ds-badge--muted" role="status">{webStateLabel(data?.status ?? "web_session_missing")}</span>
  </div>
  {data?.expiring ? <p className="ds-caption">토스 웹 로그인 만료{data.expires_at ? ` ${stamp(data.expires_at)}` : ""} · 24시간 미만</p> : null}
  <dl style={metricsGrid}>
   <div><dt style={term}>공식 총평가(현금 포함)</dt><dd style={value}>{portfolioDual({ krw: officialKRW ?? null, usd: officialUSD ?? null })}</dd></div>
   {bonds?.data && officialUSD !== undefined ? <div><dt style={term}>USD 총자산(현금·채권 포함){stale ? " · 마지막 채권 값" : ""}</dt><dd style={value}>{money(webTotal(officialUSD, bonds.data.evaluatedAmount.usd), "usd")}</dd></div> : null}
   <div><dt style={term}>채권 평가 합계{stale ? " · 마지막 값" : ""}</dt><dd style={value}>{bonds?.data ? portfolioDual(bonds.data.evaluatedAmount) : "미조회"}</dd></div>
   <div><dt style={term}>이번 달 실현손익(전 시장){realized?.data?.month ? ` ${realized.data.month}` : ""}{realized?.data && realized.status !== "ok" ? " · 마지막 값" : ""}</dt><dd style={value}>{realized?.data ? portfolioDual(realized.data.total) : "미조회"}</dd></div>
  </dl>
  <p className="ds-caption" style={{ marginBottom: 0 }}>공식 총평가 {officialAsOf ? stamp(officialAsOf) : "기준시각 미확인"}{bonds?.as_of ? ` · 채권 ${stamp(bonds.as_of)}${bonds.status === "ok" ? "" : ` · ${webStateLabel(bonds.status)}`}` : ""}{realized?.as_of ? ` · 실현손익 ${stamp(realized.as_of)}${realized.status === "ok" ? "" : ` · ${webStateLabel(realized.status)}`}` : ""}</p>
 </section>;
}
export function PortfolioTossWeb({ valuations }: { valuations: PortfolioPageValuation[] }) {
 const toss = valuations.find(v => v.broker === "toss");
 const data = useTossWeb(Boolean(toss), toss?.account_ref, toss?.account_ref);
 if (!toss) return null;
 const official = (currency: "KRW" | "USD") => {
  const total = toss.native_currency_totals?.find(t => t.currency === currency);
  if (total?.evaluation_amount.status !== "available" || total.cash_amount.status !== "available" || total.evaluation_amount.amount === null || total.cash_amount.amount === null) return null;
  return webTotal(Number(total.evaluation_amount.amount), Number(total.cash_amount.amount));
 };
 return <PortfolioTossWebSummary key={toss.account_ref} data={data} officialKRW={official("KRW")} officialUSD={official("USD")} officialAsOf={toss.native_currency_totals?.find(t => t.currency === "USD")?.evaluation_amount.as_of ?? undefined} />;
}
