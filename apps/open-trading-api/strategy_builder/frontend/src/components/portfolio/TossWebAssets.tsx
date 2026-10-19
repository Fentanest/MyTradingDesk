"use client";

import { useEffect, useState } from "react";
import { apiGet } from "@/lib/api/client";
import { type TossWebDisplay, type WebMoney, webMoney, webStateLabel, webTotal, webTimestamp, unavailableTossWeb } from "@/lib/api/toss-web";
import type { PortfolioPageValuation } from "@/lib/api/portfolio";

export function useTossWeb(enabled: boolean, identity = "", expectedAccountRef = "") {
 const [state, setState] = useState<{ identity: string; value: TossWebDisplay | null }>({ identity, value: null });
 useEffect(() => {
  if (!enabled) return;
  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout>;
  const load = async () => {
   try {
    const value = await apiGet<TossWebDisplay>(`/api/portfolio/toss-web${expectedAccountRef ? `?account_ref=${encodeURIComponent(expectedAccountRef)}` : ""}`, { signal: controller.signal });
    if (!value || typeof value.status !== "string" || !value.bonds || !value.realized) throw new Error("format");
    if (!controller.signal.aborted) setState({ identity, value });
   } catch {
    if (!controller.signal.aborted) setState(previous => ({ identity, value: previous.identity === identity && previous.value ? {
     ...previous.value, status: "network_error", bonds: { ...previous.value.bonds, status: "network_error" }, realized: { ...previous.value.realized, status: "network_error" },
    } : unavailableTossWeb("network_error") }));
   } finally {
    if (!controller.signal.aborted) timer = setTimeout(load, 5000);
   }
  };
  void load();
  return () => { controller.abort(); clearTimeout(timer); };
 }, [enabled, identity, expectedAccountRef]);
 return enabled && state.identity === identity && state.value ? state.value : unavailableTossWeb("not_queried");
}
const stamp = webTimestamp;
const dual = (amount: WebMoney) => `${webMoney(amount.krw, "krw")} / ${webMoney(amount.usd, "usd")}`;

export function TossWebAssets({ data, stockUSD, stockKRW, stockAsOf }: {
 data: TossWebDisplay | null; stockUSD?: number | null; stockKRW?: number | null; stockAsOf?: string;
}) {
 const bonds = data?.bonds, realized = data?.realized;
 const stale = bonds?.data != null && bonds.status !== "ok";
 return <section className="ds-card" aria-label="토스 웹 채권 및 실현손익" style={{ padding: 16, marginTop: 14, minWidth: 0 }}>
  <h3 style={{ margin: "0 0 8px" }}>토스 웹 · 채권·실현손익</h3>
  <p role="status">{webStateLabel(data?.status ?? "web_session_missing")}</p>
  {data?.expires_at && <p>세션 만료: {stamp(data.expires_at)}{data.expiring ? " · 24시간 미만, 연장 필요" : ""}</p>}
  <p className="ds-caption">로그인·연장: scripts/toss-web-login.py 실행 → QR 승인 → 「이 기기 로그인 유지」 승인 → 게이트웨이 재생성</p>
  <p><strong>토스 총자산 · 주식+채권{stale ? " · 마지막 채권 값 포함" : ""}</strong></p>
  <p>원화 주식: {webMoney(stockKRW, "krw")} · 달러 주식·채권: {webMoney(webTotal(stockUSD, bonds?.data?.evaluatedAmount.usd), "usd")}</p>
  <p className="ds-caption">통화별 합계 · 현금 제외 · 미국 채권은 USD 합계에 한 번만 포함 · NAV/TWR에는 미반영</p>
  <p className="ds-caption">공식 주식 기준: {stockAsOf ? stamp(stockAsOf) : "계좌 잔고 스냅샷"} · 채권: 토스 웹 {bonds?.as_of ? stamp(bonds.as_of) : "미조회"}</p>
  <p className="ds-caption">좁은 화면에서는 표를 좌우로 밀어 금액을 확인하세요.</p>
  <h4>채권 보유{stale ? " · 마지막 값" : ""}</h4>
  <p>{webStateLabel(bonds?.status ?? "web_session_missing")}</p>
  {!bonds?.data ? <p>채권 미조회</p> : bonds.data.items.length === 0 ? <p>조회된 채권 없음</p> : <div className="ds-table-scroll" style={{ overflowX: "auto" }}>
   <table className="ds-table"><thead><tr><th>종목</th><th>만기</th><th>수량</th><th>평가액 KRW / USD</th><th>손익 KRW / USD</th></tr></thead>
    <tbody>{bonds.data.items.map(b => <tr key={b.productCode}><td>{b.productName}</td><td>{b.maturityDate}</td><td>{b.quantity.toLocaleString("ko-KR")}</td><td>{dual(b.evaluatedAmount)}</td><td>{dual(b.profitLossAmount)}</td></tr>)}</tbody></table>
  </div>}
  <h4>{realized?.data?.month ?? "이번 달"} 실현손익{realized?.data && realized.status !== "ok" ? " · 마지막 값" : ""}</h4>
  <p>{webStateLabel(realized?.status ?? "web_session_missing")} · 토스 웹 · {stamp(realized?.as_of ?? "")}</p>
  <p>기간 합계: {realized?.data ? dual(realized.data.total) : "미조회"}</p>
  <p className="ds-caption">KST 월 범위 · 토스 판매수익 기준일 · 수수료·세금은 별도 표시(손익에 다시 차감하지 않음)</p>
  {realized?.data && (realized.data.items.length === 0 ? <p>이번 달 조회된 판매 내역 없음</p> : <div className="ds-table-scroll" style={{ overflowX: "auto" }}>
   <table className="ds-table"><thead><tr><th>날짜</th><th>종목</th><th>수량</th><th>실현손익 KRW / USD</th><th>수수료 KRW / USD</th><th>세금 KRW / USD</th></tr></thead>
    <tbody>{realized.data.items.map((s, i) => <tr key={`${s.baseDate}:${s.productCode}:${i}`}><td>{s.baseDate}</td><td>{s.productName} {s.symbol}</td><td>{s.quantity.toLocaleString("ko-KR")}</td><td>{dual(s.profitLossAmount)}</td><td>{dual(s.commission)}</td><td>{dual(s.tax)}</td></tr>)}</tbody></table>
  </div>)}
 </section>;
}
export function PortfolioTossWeb({ valuations }: { valuations: PortfolioPageValuation[] }) {
 const toss = valuations.find(v => v.broker === "toss");
 const data = useTossWeb(Boolean(toss), toss?.account_ref, toss?.account_ref);
 if (!toss) return null;
 const stock = (currency: "KRW" | "USD") => {
  const m = toss.native_currency_totals?.find(t => t.currency === currency)?.evaluation_amount;
  return m?.status === "available" && m.amount !== null ? Number(m.amount) : null;
 };
 return <TossWebAssets data={data} stockKRW={stock("KRW")} stockUSD={stock("USD")} stockAsOf={toss.native_currency_totals?.find(t => t.currency === "USD")?.evaluation_amount.as_of ?? undefined} />;
}
