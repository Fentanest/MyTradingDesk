"use client";

// Read-only REST cards. Undocumented quantities and amounts stay unscaled (D1).
import { useEffect, useState } from "react";
import { apiGet } from "@/lib/api/client";
import { getSymbolByCode } from "@/lib/api/symbols";
import { formatKstTimestamp, formatNumber, formatPrice, normalizeIntradayTimeLabelWithSeconds } from "@/lib/markets/shared/desk-format";
import type { ThemeName } from "@/generated/frontend-shared/design/tokens";
import { DeskEmptyCard } from "./DeskEmptyState";
import { DeskSeriesChart } from "./DeskSeriesChart";
import { withDeskRequestTimeout } from "./live/request-timeout";

export const INVESTOR_REST_CARDS = [
  ["foreign-estimate", "외국계 매매종목 가집계"],
  ["member-ticks", "회원사 실시간 매매동향"],
  ["member-daily", "회원사 종목매매동향"],
  ["program-time", "시간대별 프로그램 매매동향"],
  ["program-daily", "일별 프로그램 매매동향"],
  ["program-investors", "당일 프로그램 매매동향"],
  ["stock-program-ticks", "종목별 프로그램 매매 추이"],
  ["stock-program-daily", "종목별 일별 프로그램 매매 추이"],
  ["short-top", "공매도 상위"],
  ["trade-partition", "체결금액별 매매비중"],
] as const;
// 한투 공식 명세가 KRX(J) 축만 정의한 표면(0430·0432·공매도 상위). NXT·통합 탭에서는
// 칸을 만들지 않는다(사용자 10/22 결정 4).
const KRX_ONLY_INVESTOR_REST = new Set<string>(["foreign-estimate", "member-ticks", "short-top"]);
export function investorRestCardsFor(exchange: string) {
  return INVESTOR_REST_CARDS.filter(([surface]) => exchange === "J" || !KRX_ONLY_INVESTOR_REST.has(surface));
}
export interface InvestorRestData {
  available: boolean;
  unavailable_reason?: string;
  note?: string;
  observed_at?: string;
  columns: { key: string; label: string }[];
  rows: Record<string, unknown>[];
  raw_output?: Record<string, unknown>;
  recording_reason?: string;
  series?: { time: string; rows: Record<string, unknown>[] }[];
}
// Workbook 20261004, 0466 B44:B59 / G44:G59: no quantity/amount unit.
// Missing fields remain gaps, and no thousand-share or million-won guess is made.
export function programInvestorCurves(data: InvestorRestData) {
  const samples = data.series ?? [];
  const investors = new Map<string, string>();
  for (const s of samples) for (const r of s.rows) {
    if (r.invr_cls_code && r.invr_cls_name) investors.set(String(r.invr_cls_code), String(r.invr_cls_name).replace(/\s/g, ""));
  }
  return {
    times: samples.map((s) => normalizeIntradayTimeLabelWithSeconds(s.time)),
    series: [...investors].map(([code, label]) => ({ label, unit: "", values: samples.map((s) => {
      const raw = s.rows.find((r) => String(r.invr_cls_code) === code)?.all_ntby_qty;
      if (raw == null || String(raw).trim() === "") return null;
      const value = Number(String(raw).replaceAll(",", ""));
      return Number.isFinite(value) ? value : null;
    }) })),
  };
}
const COLUMN_LABELS: Record<string, string> = {
  bsop_hour: "시간", stck_prpr: "현재가(원)", stck_clpr: "종가(원)",
  stck_bsop_date: "거래일", invr_cls_name: "투자자 구분",
  whol_smtn_shnu_vol: "매수량", whol_smtn_seln_vol: "매도량",
  whol_smtn_ntby_qty: "순매수량", whol_smtn_ntby_tr_pbmn: "순매수대금",
};
export function investorRestColumns(data: InvestorRestData) {
  return data.columns.filter((c) => c.key !== "invr_cls_code").map((c) => ({
    ...c, label: COLUMN_LABELS[c.key] ?? c.label.replaceAll("매수2", "매수").replaceAll("HTS", ""),
  }));
}
export function formatInvestorRestCell(key: string, raw: unknown): string {
  if (raw == null || String(raw).trim() === "") return "―";
  const text = String(raw).trim();
  if (key === "bsop_hour") return normalizeIntradayTimeLabelWithSeconds(text);
  if (key === "stck_bsop_date" && /^\d{8}$/.test(text)) return `${text.slice(0, 4)}-${text.slice(4, 6)}-${text.slice(6)}`;
  if (key === "invr_cls_name") return text.replace(/\s/g, "");
  // Names and codes are not numeric values; preserve leading zeroes.
  if (/(?:code|iscd|name|isnm)$/.test(key)) return text;
  const n = Number(text.replaceAll(",", ""));
  if (!Number.isFinite(n)) return text;
  if (key === "stck_prpr" || key === "stck_clpr") return formatPrice(n);
  return formatNumber(n, 8);
}
export function InvestorRestResult({ surface, title, data, theme }: {
  surface: string; title: string; data: InvestorRestData; theme: ThemeName;
}) {
  const curves = programInvestorCurves(data);
  const hasSeries = surface === "program-investors" && curves.times.length > 1;
  const columns = investorRestColumns(data);
  return <div className="ds-card ds-stack">
    <div className="ds-row" style={{ flexWrap: "wrap" }}>
      <span className="ds-prose-title">{title}</span>
      {data.observed_at && <span className="ds-caption">조회 {formatKstTimestamp(data.observed_at)} KST</span>}
      {data.rows[0]?.bsop_hour != null && <span className="ds-caption">자료 시각 {formatInvestorRestCell("bsop_hour", data.rows[0].bsop_hour)} KST</span>}
      <small className="ds-caption">수량·금액은 제공 원문 단위</small>
    </div>
    {hasSeries && <>
      <p className="ds-caption">투자자별 누적 순매수 · 오늘 확보된 기록부터 표시</p>
      {!data.available && <p className="ds-caption">최근 조회에 실패해 마지막 기록을 표시합니다.</p>}
      <DeskSeriesChart periods={curves.times} series={curves.series} theme={theme} height={180} zeroLine />
    </>}
    <div className="ds-desk-rest-table"><table className="ds-table"><thead><tr>{columns.map((c) => <th key={c.key} scope="col">{c.label}</th>)}</tr></thead>
      <tbody>{data.rows.map((row, i) => <tr key={i}>{columns.map((c) => <td key={c.key}>{formatInvestorRestCell(c.key, row[c.key])}</td>)}</tr>)}</tbody>
    </table></div>
  </div>;
}
function InvestorRestCard({ surface, title, query, theme, enabled }: { surface: string; title: string; query: string; theme: ThemeName; enabled: boolean }) {
  const [state, setState] = useState<{ data?: InvestorRestData; reason?: string }>({});
  useEffect(() => {
    if (!enabled) { setState({}); return; }
    const abort = new AbortController();
    let active = true;
    let inFlight = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    setState({});
    const visible = (): boolean => document.visibilityState !== "hidden";
    const refresh = async () => {
      if (!active || !visible() || inFlight) return;
      inFlight = true;
      try {
        const result = await withDeskRequestTimeout(abort.signal, (signal) => apiGet<{ status: string; data?: InvestorRestData; message?: string }>(
          `/api/domestic-stock/quote/investor-rest/${surface}?${query}`, { signal },
        ));
        if (!active || !visible()) return;
        if (result.status !== "success" || !result.data) throw new Error("조회 결과가 없습니다");
        setState({ data: result.data });
      } catch {
        if (active && visible()) setState({ reason: "자료를 불러오지 못했습니다. 잠시 후 다시 조회합니다." });
      } finally {
        inFlight = false;
        if (active && visible()) timer = setTimeout(refresh, 60_000);
      }
    };
    const onVisibilityChange = () => {
      if (!active) return;
      if (visible()) {
        clearTimeout(timer);
        void refresh();
      } else {
        clearTimeout(timer);
      }
    };
    document.addEventListener?.("visibilitychange", onVisibilityChange);
    void refresh();
    return () => {
      active = false;
      document.removeEventListener?.("visibilitychange", onVisibilityChange);
      abort.abort();
      clearTimeout(timer);
    };
  }, [surface, query, enabled]);
  if (!enabled) return <DeskEmptyCard title={title} subject={title} rows={3} status={{phase:"idle"}} />;
  const { data, reason } = state;
  const hasSeries = surface === "program-investors" && (data?.series?.length ?? 0) > 1;
  const filters = new URLSearchParams(query);
  const memberInputMissing = surface === "member-daily" && (
    !/^\d{5}$/.test(filters.get("member") ?? "") ||
    !/^\d{8}$/.test(filters.get("from") ?? "") ||
    !/^\d{8}$/.test(filters.get("to") ?? "") ||
    filters.get("from")! > filters.get("to")!
  );
  const unavailableReason = data?.unavailable_reason;
  // The gateway also reports successful empty results here.
  const queryFailed = reason || (!data?.available && unavailableReason &&
    !/공식 응답에 조회 결과가 없습니다/.test(unavailableReason));
  if ((!data?.available || data.rows.length === 0) && !hasSeries) {
    const noResults = unavailableReason === "공식 응답에 조회 결과가 없습니다";
    const inputRequired = memberInputMissing && data;
    return <DeskEmptyCard title={title} subject={title} rows={3} badge={inputRequired ? "입력 필요" : undefined} status={{
      phase: inputRequired ? "unsupported" : queryFailed ? "failed" : !data ? "pending" : noResults ? "live" : "unsupported",
      reason: inputRequired ? "회원사와 조회 기간을 선택해 주세요."
        : queryFailed ? "잠시 후 다시 시도해 주세요."
        : noResults ? "조회된 자료가 없습니다." : "선택한 시장은 제공되지 않는 자료입니다.",
    }} />;
  }
  return <InvestorRestResult surface={surface} title={title} data={data!} theme={theme} />;
}
interface MemberOption { code: string; name: string; foreign: boolean }
// KST 기준 yyyy-mm-dd (달력 초기값·최대값).
function kstDay(offsetDays = 0): string {
  const t = new Date(Date.now() + 9 * 3600_000 + offsetDays * 86_400_000);
  return t.toISOString().slice(0, 10);
}
export type InvestorRestMarket = "kospi" | "kosdaq";

export function investorRestMarketFor(value?: string | null): InvestorRestMarket | null {
  const normalized = (value ?? "").trim().toLowerCase();
  if (normalized === "kosdaq" || normalized === "kq") return "kosdaq";
  if (normalized === "kospi" || normalized === "ks") return "kospi";
  return null;
}

export async function resolveDeskInvestorRestMarket(code: string, signal?: AbortSignal): Promise<InvestorRestMarket | null> {
  if (!code.trim()) return null;
  const symbol = await getSymbolByCode(code, signal ? { signal } : undefined);
  return investorRestMarketFor(symbol?.exchange);
}

export function buildInvestorRestQuery(input: {
  code: string; exchange: string; market: string; member: string; from: string; to: string;
}): string {
  return new URLSearchParams({
    code: input.code, exchange: input.exchange, market: input.market,
    member: input.member, from: input.from, to: input.to,
  }).toString();
}

export function DeskInvestorRest({
  code, session, theme, active = true, symbolExchange, defaultMarket, market: marketProp,
}: {
  code: string; session: string; theme: ThemeName; active?: boolean;
  /** 현재 종목의 실제 거래소/시장 정보(kosdaq/KQ, kospi/KS). */
  symbolExchange?: string | null;
  defaultMarket?: string | null;
  market?: string | null;
}) {
  const propMarket = investorRestMarketFor(symbolExchange)
    ?? investorRestMarketFor(defaultMarket)
    ?? investorRestMarketFor(marketProp);
  const [marketState, setMarketState] = useState<{
    code: string; propMarket: InvestorRestMarket | null; market: InvestorRestMarket | null; resolved: boolean;
  }>(() => ({ code, propMarket, market: propMarket, resolved: propMarket != null }));
  if (marketState.code !== code || marketState.propMarket !== propMarket) {
    setMarketState({ code, propMarket, market: propMarket, resolved: propMarket != null });
  }
  useEffect(() => {
    if (marketState.resolved) return;
    const abort = new AbortController();
    void resolveDeskInvestorRestMarket(marketState.code, abort.signal)
      .then((resolved) => {
        if (abort.signal.aborted) return;
        setMarketState((prev) => prev.code === marketState.code && prev.propMarket === propMarket && !prev.resolved
          ? { ...prev, market: resolved, resolved: true }
          : prev);
      })
      .catch(() => {
        if (abort.signal.aborted) return;
        setMarketState((prev) => prev.code === marketState.code && prev.propMarket === propMarket && !prev.resolved
          ? { ...prev, market: null, resolved: true }
          : prev);
      });
    return () => abort.abort();
  }, [marketState.code, marketState.propMarket, marketState.resolved, propMarket]);
  const market = marketState.market;
  const [members, setMembers] = useState<MemberOption[]>([]);
  const [member, setMember] = useState("");
  const [memberFailed, setMemberFailed] = useState(false);
  const [memberRetry, setMemberRetry] = useState(0);
  const [from, setFrom] = useState(() => kstDay(-7));
  const [to, setTo] = useState(() => kstDay());
  const exchange = session === "NX" ? "NX" : session === "UN" ? "UN" : "J";
  const range = from && to && from <= to;
  const query = buildInvestorRestQuery({
    code, exchange, market: market ?? "", member,
    from: range ? from.replaceAll("-", "") : "", to: range ? to.replaceAll("-", "") : "",
  });
  useEffect(() => {
    if (!active || members.length > 0) return;
    const abort = new AbortController();
    apiGet<{ data?: { members?: MemberOption[] } }>("/api/domestic-stock/quote/member-master", { signal: abort.signal })
      .then((r) => { if (!abort.signal.aborted) {
        const list = r.data?.members ?? [];
        setMembers(list); setMemberFailed(list.length === 0);
      } })
      .catch(() => { if (!abort.signal.aborted) setMemberFailed(true); });
    return () => abort.abort();
  }, [active, members.length, memberRetry]);
  return <div className="ds-stack">
    <div className="ds-card ds-row" style={{ flexWrap: "wrap" }}>
      <label>시장 <select value={market ?? ""} onChange={(e) => {
        const next = investorRestMarketFor(e.target.value);
        if (next) setMarketState((prev) => ({ ...prev, market: next, resolved: true }));
      }}>
        {market == null ? <option value="" disabled>{marketState.resolved ? "시장 미확인" : "시장 확인 중"}</option> : null}
        <option value="kospi">코스피</option>
        <option value="kosdaq">코스닥</option>
      </select></label>
      <span className="ds-caption">{code} · {exchange === "J" ? "KRX" : exchange === "NX" ? "NXT" : "통합"}</span>
      <label>회원사 <select value={member} onChange={(e) => setMember(e.target.value)}>
        <option value="">{members.length ? "회원사 선택" : memberFailed ? "회원사 목록 조회 실패" : "회원사 목록 불러오는 중"}</option>
        {members.map((m) => <option key={m.code} value={m.code}>{m.name}{m.foreign ? " (외국계)" : ""}</option>)}
      </select></label>
      {memberFailed && <button type="button" onClick={() => { setMemberFailed(false); setMemberRetry((n) => n + 1); }}>다시 시도</button>}
      <label>시작일 <input type="date" value={from} max={to || undefined} onChange={(e) => setFrom(e.target.value)} /></label>
      <label>종료일 <input type="date" value={to} min={from || undefined} max={kstDay()} onChange={(e) => setTo(e.target.value)} /></label>
      <details><summary className="ds-caption">조회 안내</summary>
        <p className="ds-caption">회원사와 기간을 고르면 바로 조회합니다. 일별 조회의 기준일은 시작일입니다.</p></details>
    </div>
    {investorRestCardsFor(exchange).map(([surface, title]) => <InvestorRestCard key={`${surface}|${query}`} surface={surface} title={title} query={query} theme={theme} enabled={active && market != null} />)}
  </div>;
}
