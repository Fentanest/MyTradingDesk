"use client";

import { useEffect, useState } from "react";
import { apiGet } from "@/lib/api/client";
import { type TossWebDisplay, type WebMoney, webMoney, webStateLabel, webTotal, webTimestamp, unavailableTossWeb } from "@/lib/api/toss-web";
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
const dual = (amount: WebMoney) => `${webMoney(amount.krw, "krw")} / ${webMoney(amount.usd, "usd")}`;

export function TossWebAssets({ data: summary, officialUSD, officialKRW, officialCurrency, officialAsOf, identity = "", accountRef = "" }: {
 data: TossWebDisplay | null; officialUSD?: number | null; officialKRW?: number | null; officialCurrency?: "krw" | "usd"; officialAsOf?: string; identity?: string; accountRef?: string;
}) {
 const [tokenInput, setTokenInput] = useState("");
 const [token, setToken] = useState("");
 const detail = useTossWeb(Boolean(token), identity, accountRef, token);
 const data = token && detail.status !== "operator_auth_required" && (detail.bonds.data || detail.realized.data) ? detail : summary;
 const hasDetails = data?.bonds.data?.items !== undefined || data?.realized.data?.items !== undefined;
 const bonds = data?.bonds, realized = data?.realized;
 const stale = bonds?.data != null && bonds.status !== "ok";
 return <section className="ds-card" aria-label="토스 웹 채권 및 실현손익" style={{ padding: 16, marginTop: 14, minWidth: 0 }}>
  <h3 style={{ margin: "0 0 8px" }}>토스 웹 · 채권·실현손익</h3>
  <p role="status">{webStateLabel(data?.status ?? "web_session_missing")}</p>
  {data?.expires_at && <p>세션 만료: {stamp(data.expires_at)}{data.expiring ? " · 24시간 미만, 연장 필요" : ""}</p>}
  {!data?.expires_at && data?.expiring && <p>세션 만료까지 24시간 미만 · 연장 필요</p>}
  {!hasDetails && <p>상세는 운영자 인증 필요</p>}
  <form onSubmit={e => { e.preventDefault(); setToken(tokenInput); }}>
   <label>운영자 토큰 (메모리 전용) <input type="password" autoComplete="off" value={tokenInput} onChange={e => setTokenInput(e.target.value)} /></label>
   <button type="submit">상세 조회</button>
  </form>
  {token && detail.status === "operator_auth_required" && <p role="alert">운영자 인증 실패 · 토큰을 확인하세요</p>}
  {token && detail.status === "operator_token_unconfigured" && <p role="alert">{webStateLabel(detail.status)}</p>}
  <p className="ds-caption">로그인·연장: scripts/toss-web-login.py 실행 → QR 승인 → 「이 기기 로그인 유지」 승인 → 게이트웨이 재생성</p>
  <p>공식 총평가(현금 포함): {officialCurrency ? webMoney(officialCurrency === "krw" ? officialKRW : officialUSD, officialCurrency) : dual({ krw: officialKRW ?? null, usd: officialUSD ?? null })}</p>
  {bonds?.data && officialUSD !== undefined && <><p><strong>USD 총자산(현금·채권 포함){stale ? " · 마지막 채권 값 포함" : ""}</strong></p>
  <p>{webMoney(webTotal(officialUSD, bonds.data.evaluatedAmount.usd), "usd")}</p></>}
  <p>채권 평가 합계: {bonds?.data ? dual(bonds.data.evaluatedAmount) : "미조회"}</p>
  <p className="ds-caption">미국 채권은 USD 총자산에만 합산 · 채권 KRW는 환산 참고값 · 현금 포함 여부 미확인 시 총자산 미조회 · NAV/TWR에는 미반영</p>
  <p className="ds-caption">공식 총평가 기준: {officialAsOf ? stamp(officialAsOf) : "기준시각 미확인"} · 채권: 토스 웹 {bonds?.as_of ? stamp(bonds.as_of) : "미조회"}</p>
  <p className="ds-caption">좁은 화면에서는 표를 좌우로 밀어 금액을 확인하세요.</p>
  <h4>채권 보유{stale ? " · 마지막 값" : ""}</h4>
  <p>{webStateLabel(bonds?.status ?? "web_session_missing")}</p>
  {!bonds?.data ? <p>채권 미조회</p> : !bonds.data.items ? null : bonds.data.items.length === 0 ? <p>조회된 채권 없음</p> : <div className="ds-table-scroll" style={{ overflowX: "auto" }}>
   <table className="ds-table"><thead><tr><th>종목</th><th>만기</th><th>수량</th><th>평가액 KRW / USD</th><th>손익 KRW / USD</th></tr></thead>
    <tbody>{bonds.data.items.map(b => <tr key={b.productCode}><td>{b.productName}</td><td>{b.maturityDate}</td><td>{b.quantity.toLocaleString("ko-KR")}</td><td>{dual(b.evaluatedAmount)}</td><td>{dual(b.profitLossAmount)}</td></tr>)}</tbody></table>
  </div>}
  <h4>이번 달 실현손익(전 시장) {realized?.data?.month ?? ""}{realized?.data && realized.status !== "ok" ? " · 마지막 값" : ""}</h4>
  <p>{webStateLabel(realized?.status ?? "web_session_missing")} · 토스 웹 · {stamp(realized?.as_of ?? "")}</p>
  <p>기간 합계: {realized?.data ? dual(realized.data.total) : "미조회"}</p>
  <p className="ds-caption">KST 월 범위 · 토스 판매수익 기준일 · 수수료·세금은 별도 표시(손익에 다시 차감하지 않음)</p>
  {realized?.data?.items && (realized.data.items.length === 0 ? <p>이번 달 조회된 판매 내역 없음</p> : <div className="ds-table-scroll" style={{ overflowX: "auto" }}>
   <table className="ds-table"><thead><tr><th>날짜</th><th>종목</th><th>수량</th><th>실현손익 KRW / USD</th><th>수수료 KRW / USD</th><th>세금 KRW / USD</th></tr></thead>
    <tbody>{realized.data.items.map((s, i) => <tr key={`${s.baseDate}:${s.productCode}:${i}`}><td>{s.baseDate}</td><td>{s.productName} {s.symbol}</td><td>{s.quantity.toLocaleString("ko-KR")}</td><td>{dual(s.profitLossAmount)}</td><td>{dual(s.commission)}</td><td>{dual(s.tax)}</td></tr>)}</tbody></table>
  </div>)}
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
 return <TossWebAssets key={toss.account_ref} data={data} identity={toss.account_ref} accountRef={toss.account_ref} officialKRW={official("KRW")} officialUSD={official("USD")} officialAsOf={toss.native_currency_totals?.find(t => t.currency === "USD")?.evaluation_amount.as_of ?? undefined} />;
}
