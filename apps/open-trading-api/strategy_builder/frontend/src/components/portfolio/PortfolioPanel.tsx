"use client";

/** N13 U1/U8/U12: automated capture coverage and native-currency decimal
 * metrics. Whole projection batches own displayed prices, rows and totals;
 * browser arithmetic cannot invent weighted sums. Manual operator APIs remain
 * outside this page. Selection does not change the all-account denominator. */

import { useEffect, useMemo, useRef, useState } from "react";

import { formatKstTimestamp, formatPrice } from "@/lib/markets/shared/desk-format";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import {
  deskPortfolioQuoteCodes,
  krDeskLiveAdapter,
  useQuoteOnlyStream,
  usDeskLiveAdapter,
} from "@/components/markets/shared/desk/live";
import { SessionAuthorityLifetime, type SessionAuthority } from "@/lib/api/session-authority";
import {
  getPortfolioOverview,
  getPortfolioPublicPerformance,
  getPortfolioSnapshots,
  portfolioErrorMessage,
  type PortfolioPageData,
  type PortfolioPageHolding,
  type PortfolioPublicPerformance,
  type PortfolioTWRPoint,
} from "@/lib/api/portfolio";
import {
  getPortfolioProjection,
  type PortfolioProjection,
} from "@/lib/api/pricing";
import { loadAfterCostPreference, saveAfterCostPreference } from "@/lib/portfolio-preferences";
import { decimalDirection, decimalMoney, decimalPercent, decimalText, stableAccountLabels, cashBasisLabel, portfolioStateLabel, performanceRecordLabel, publicPerformanceLabel } from "./native-display";
import { NativeCashValue } from "./NativeCashValue";
import { unavailableNative, unavailableTotals } from "@/lib/api/portfolio-contract";
import styles from "./portfolio.module.css";
import { PortfolioRevaluationScheduler, portfolioRevaluationIdentity } from "./portfolio-revaluation-scheduler";
import { subscribePricingRevision } from "./pricing-revision-sync";
import { portfolioHoldingColorClasses, projectionEstimateLabel, projectionKey } from "./projection-state";

function krw(value: number | null): string {
  return value != null && Number.isFinite(value) ? formatPrice(value) : "—";
}

function relativePercentage(value: number | null | undefined): string {
  return value == null || !Number.isFinite(value) ? "—" : `${value.toFixed(2)}%`;
}

function TwrChart({ points }: { points: readonly PortfolioTWRPoint[] }) {
  const chart = points.filter(
    (point): point is PortfolioTWRPoint & { cumulative_return_pct: number } =>
      point.cumulative_return_pct != null && Number.isFinite(point.cumulative_return_pct),
  );
  if (chart.length < 2) {
    return (
      <div className="ds-muted" data-testid="portfolio-twr-empty" style={{ padding: "42px 8px", textAlign: "center" }}>
        TWR 그래프는 계산 가능한 스냅샷 2일치부터 그려집니다.
      </div>
    );
  }
  const width = 760;
  const height = 220;
  const pad = 24;
  const low = Math.min(...chart.map((point) => point.cumulative_return_pct));
  const high = Math.max(...chart.map((point) => point.cumulative_return_pct));
  const span = Math.max(high - low, 0.01);
  const path = points.map((point, index) => {
    if (point.cumulative_return_pct == null || !Number.isFinite(point.cumulative_return_pct)) { return ""; }
    const x=pad+(index/Math.max(points.length-1,1))*(width-pad*2);
    const y=height-pad-((point.cumulative_return_pct-low)/span)*(height-pad*2);
    const previous=points[index-1];
    const command=previous?.cumulative_return_pct!=null&&Number.isFinite(previous.cumulative_return_pct)&&point.reason!=="nav_basis_changed"?"L":"M";
    return `${command}${x.toFixed(1)},${y.toFixed(1)}`;
  }).join(" ");
  const latest = chart.at(-1)!;
  return (
    <div>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        role="img"
        aria-label={`계좌 TWR 누적 그래프, 최신 ${latest.cumulative_return_pct.toFixed(2)}퍼센트`}
        data-testid="portfolio-twr-chart"
        style={{ width: "100%", minHeight: 180 }}
      >
        <line x1={pad} y1={height - pad} x2={width - pad} y2={height - pad} stroke="var(--ds-line)" />
        <path d={path} fill="none" stroke="var(--ds-primary)" strokeWidth="3" vectorEffect="non-scaling-stroke" />
      </svg>
      <div className="ds-row" style={{ justifyContent: "space-between", gap: 12 }}>
        <span className="ds-muted">{chart[0].date}</span>
        <strong>{latest.date} · {latest.cumulative_return_pct.toFixed(2)}%</strong>
      </div>
    </div>
  );
}

function PublicReturnChart({ data }: { data: PortfolioPublicPerformance | null }) {
  const chart = (data?.curve ?? []).filter(
    (point) => Number.isFinite(point.cumulative_return_pct) && Boolean(point.date),
  );
  if (chart.length < 2) {
    return <div className="ds-muted" data-testid="portfolio-public-return-empty" style={{ padding: "42px 8px", textAlign: "center" }}>상대성과 곡선은 스냅샷 2일치부터 표시됩니다.</div>;
  }
  const width = 760;
  const height = 220;
  const pad = 24;
  const low = Math.min(...chart.map((point) => point.cumulative_return_pct));
  const high = Math.max(...chart.map((point) => point.cumulative_return_pct));
  const span = Math.max(high - low, 0.01);
  const path = chart.map((point, index) => {
    const x = pad + (index / (chart.length - 1)) * (width - pad * 2);
    const y = height - pad - ((point.cumulative_return_pct - low) / span) * (height - pad * 2);
    return `${index === 0 ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`;
  }).join(" ");
  const latest = chart.at(-1)!;
  return (
    <div>
      <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={`전체 포트폴리오 누적 상대성과, 최신 ${latest.cumulative_return_pct.toFixed(2)}퍼센트`} data-testid="portfolio-public-return-chart" style={{ width: "100%", minHeight: 180 }}>
        <line x1={pad} y1={height - pad} x2={width - pad} y2={height - pad} stroke="var(--ds-line)" />
        <path d={path} fill="none" stroke="var(--ds-primary)" strokeWidth="3" vectorEffect="non-scaling-stroke" />
      </svg>
      <div className="ds-row" style={{ justifyContent: "space-between", gap: 12 }}>
        <span className="ds-muted">{chart[0].date}</span>
        <strong>{latest.date} · {latest.cumulative_return_pct.toFixed(2)}%</strong>
      </div>
    </div>
  );
}

type HoldingRow = { holding: PortfolioPageHolding; price: string | null; native: NonNullable<PortfolioPageHolding["native"]>; projectedReturnPct: string | null; reason: string; live: boolean; assumption: string; quoteChange: number | null; dayChangeDirection: string; estimateLabel: string };

export function PortfolioPanel() {
  const [theme, toggleTheme] = useDsTheme();
  const [data, setData] = useState<PortfolioPageData | null>(null);
  const [publicPerformance, setPublicPerformance] = useState<PortfolioPublicPerformance | null>(null);
  const [pageBusy, setPageBusy] = useState(true);
  const [publicBusy, setPublicBusy] = useState(true);
  const [publicFailed, setPublicFailed] = useState(false);
  const [error, setError] = useState("");
  const [selectedAccount, setSelectedAccount] = useState("");
  const [krSession, setKrSession] = useState("UN");
  const [afterCostEnabled, setAfterCostEnabled] = useState(false);
  const [projectionBusy, setProjectionBusy] = useState(false);
  const [batchPricingRevision, setBatchPricingRevision] = useState("");
  const [pricingChangeSequence, setPricingChangeSequence] = useState(0);
  const [projectionBatch, setProjectionBatch] = useState<{response:PortfolioProjection;scope:string} | null>(null);
  const [revaluationScheduler] = useState(() => new PortfolioRevaluationScheduler<PortfolioProjection>());
  const [authorityLifetime] = useState(() => new SessionAuthorityLifetime());
  const [usAuthority, setUsAuthority] = useState<Readonly<SessionAuthority> | undefined>();
  const labelsRef = useRef<Map<string,string>>(new Map());
  useEffect(() => {
    setAfterCostEnabled(loadAfterCostPreference());
  }, []);

  useEffect(() => subscribePricingRevision(() => {
    setPricingChangeSequence((current) => current + 1);
  }), []);

  useEffect(() => {
    let cancelled = false;
    let timer: number | null = null;
    const refresh = async () => {
      const result = await authorityLifetime.refresh("NAS");
      if (cancelled) return;
      if (result.state !== "available") {
        setUsAuthority(undefined);
        return;
      }
      setUsAuthority(result.authority);
      const delay = Math.max(1, result.expiresMono - performance.now());
      if (timer != null) window.clearTimeout(timer);
      timer = window.setTimeout(() => { void refresh(); }, delay);
    };
    void refresh();
    const onVisibility = () => { if (document.visibilityState !== "hidden") void refresh(); };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      cancelled = true;
      authorityLifetime.reset();
      if (timer != null) window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [authorityLifetime]);

  const effectiveUsSession = usAuthority?.state === "open" && usAuthority.active_session
    ? usAuthority.active_session
    : "regular";

  useEffect(() => {
    const controller = new AbortController();
    setPublicBusy(true);
    setPublicFailed(false);
    void getPortfolioPublicPerformance(controller.signal)
      .then((result) => { if (!controller.signal.aborted) setPublicPerformance(result); })
      .catch(() => {
        if (!controller.signal.aborted) {
          setPublicPerformance(null);
          setPublicFailed(true);
        }
      })
      .finally(() => { if (!controller.signal.aborted) setPublicBusy(false); });
    return () => controller.abort();
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    setPageBusy(true);
    setError("");
    void (async () => {
      try {
        const cached = await getPortfolioSnapshots(controller.signal);
        if (controller.signal.aborted) return;
        setData(cached);
        setSelectedAccount((current) => current || cached.valuations[0]?.account_ref || cached.twr[0]?.account_ref || "");
        const fresh = await getPortfolioOverview(controller.signal);
        if (controller.signal.aborted) return;
        setData(fresh);
        setSelectedAccount((current) => current || fresh.valuations[0]?.account_ref || fresh.twr[0]?.account_ref || "");
      } catch (cause) {
        if (!controller.signal.aborted) setError(portfolioErrorMessage(cause));
      } finally {
        if (!controller.signal.aborted) setPageBusy(false);
      }
    })();
    return () => controller.abort();
  }, []);

  const krCodes = useMemo(() => deskPortfolioQuoteCodes([], (data?.holdings ?? []).filter((holding) => holding.market === "kr").map((holding) => ({ code: holding.symbol })), ""), [data]);
  const usCodes = useMemo(() => deskPortfolioQuoteCodes([], (data?.holdings ?? []).filter((holding) => holding.market === "us").map((holding) => ({ code: holding.symbol })), ""), [data]);
  const krQuotes = useQuoteOnlyStream({ market: "kr", session: krSession, codes: krCodes, enabled: krCodes.length > 0, openStream: krDeskLiveAdapter.openQuoteStream });
  const usQuotes = useQuoteOnlyStream({ market: "us", session: effectiveUsSession, codes: usCodes, usAuthority, enabled: usCodes.length > 0, openStream: usDeskLiveAdapter.openQuoteStream });
  const projectionInput = useMemo(() => {
    if (!data?.holding_generation) return null;
    const accounts = data.valuations.map(account => ({ account_ref: account.account_ref, prices: [] }));
    const krValues = Object.values(krQuotes.byCode);
    const krAxisState = krValues.some(quote => quote.source === "daily_close")
      ? "closed" as const
      : krValues.length > 0 ? "open" as const : "unknown" as const;
    const usAxisState = usAuthority?.state === "open" || usAuthority?.state === "closed"
      ? usAuthority.state
      : "unknown" as const;
    const axisStates = [
      ...(krCodes.length > 0 ? [{ market: "kr" as const, axis: krSession, state: krAxisState }] : []),
      ...(usCodes.length > 0 ? [{
        market: "us" as const,
        axis: effectiveUsSession,
        state: usAxisState,
        trading_date: usAuthority?.trading_date ?? "",
      }] : []),
    ];
    const request = {
      accounts,
      axis_states: axisStates,
      holding_generation: data.holding_generation,
      venue_axis: krSession,
      pricing_revision_seen: batchPricingRevision,
      valuation_basis: "display" as const,
    };
    const quoteRevision = [...krValues, ...Object.values(usQuotes.byCode)].map(quote => ({
      code: quote.code,
      price: quote.price,
      source: quote.source,
      priceDate: quote.priceDate,
      quotedAt: quote.quotedAt,
      axis: quote.axis,
    }));
    return {
      request,
      identity: portfolioRevaluationIdentity({
        request,
        holdingGeneration: data.holding_generation,
        valuationGeneration: data.valuation_generation ?? "",
        pricingChangeSequence,
        afterCostEnabled,
        quoteRevision,
      }),
      scope: `${data.holding_generation}:${krSession}:${effectiveUsSession}`,
    };
  }, [afterCostEnabled, batchPricingRevision, data, effectiveUsSession, krCodes.length, krQuotes.byCode, krSession, pricingChangeSequence, usAuthority, usCodes.length, usQuotes.byCode]);

  useEffect(() => {
    const changed = revaluationScheduler.configure(
      projectionInput?.identity ?? "",
      async (signal) => {
        if (!projectionInput) throw new Error("projection input unavailable");
        const response = await getPortfolioProjection(projectionInput.request, signal);
        if (response.holding_generation !== data?.holding_generation || !response.valuation_generation || !response.recalc_identity) {
          throw new Error("projection identity mismatch");
        }
        return { value: response, identity: response.recalc_identity, nextRevaluationAt: response.next_revaluation_at ?? null };
      },
      (response) => {
        setBatchPricingRevision(response.pricing_revision);
        if (projectionInput) setProjectionBatch({ response, scope: projectionInput.scope });
      },
      setProjectionBusy,
    );
    if (changed) setProjectionBatch(null);
  }, [data?.holding_generation, projectionInput, revaluationScheduler]);
  useEffect(() => () => revaluationScheduler.dispose(), [revaluationScheduler]);
  const acceptedBatch = projectionBatch?.scope===`${data?.holding_generation}:${krSession}:${effectiveUsSession}` ? projectionBatch.response : null;
  const rows=useMemo<HoldingRow[]>(()=>{
    const projections = new Map((acceptedBatch?.projections??[]).map(p=>[projectionKey(p.account_ref??"",p.market,p.symbol),p]));
    return (data?.holdings??[]).map(holding=>{
      const p=projections.get(projectionKey(holding.account_ref,holding.market,holding.symbol));
      const native=p?.native??holding.native??unavailableNative();
      const reason=p?.reason==="etf_tax_evidence_unavailable"?"ETF 과세 근거 미확인":p?.reason??"시세 평가 대기";
      const assumption=p?.assumption_kind==="single_venue"?`${p.applied_venue} 단일 근거 · ${p.missing_venue} 미확인`:p?.assumption_kind==="conservative_max"?"보수적 가정 · 실제 체결 거래소 미상":"가정 청산 후";
      const quote = (holding.market === "kr" ? krQuotes.byCode : usQuotes.byCode)[holding.symbol];
      return {holding,native,price:p ? (p.native?.evaluation_amount.status==="available"?p.projection_price:null) : holding.current_price!=null&&Number.isFinite(holding.current_price)&&holding.current_price>0?String(holding.current_price):null,projectedReturnPct:p?.status==="available"?p.projected_after_cost_return_pct:null,reason,assumption,live:Boolean(p?.native?.evaluation_amount.status==="available"),quoteChange:quote?.change??null,dayChangeDirection:p?.day_change_direction??"unknown",estimateLabel:projectionEstimateLabel(p,holding.market==="kr"?"kr":"us")};
    });
  },[data,acceptedBatch,krQuotes.byCode,usQuotes.byCode]);
  const nativeTotals=acceptedBatch?.native_currency_totals??data?.native_currency_totals??unavailableTotals();
  const accountOptions=useMemo(()=>{
    const accounts=[...(data?.valuations??[])];
    for(const a of data?.twr??[]){if(!accounts.some(v=>v.account_ref===a.account_ref))accounts.push({...a,broker_label:a.broker.toUpperCase(),nav_krw:null,status:"history_only",holding_count:0,return_adjustment:"unavailable"});}
    labelsRef.current=stableAccountLabels(accounts,labelsRef.current);return accounts;
  },[data]);
  const activeTWR = data?.twr.find((item) => item.account_ref === selectedAccount);
  const twrValuation = data?.valuations.find((item) => item.account_ref === activeTWR?.account_ref);

  return (
    <BoardShell
      title="보유종목·수익률"
      subtitle="전 계좌 자동 조회 · 일별 TWR"
      active="/portfolio"
      theme={theme}
      onToggleTheme={toggleTheme}
      status={<span className="ds-badge ds-badge--muted">{pageBusy ? "잔고 갱신 중" : data?.stale ? "이전 조회 · 갱신 대기" : `자동 갱신 · ${data?.as_of ? formatKstTimestamp(data.as_of, { date: true }) : "대기"}`}</span>}
    >
      <div className={styles.root}>
        <section className="ds-card" style={{ padding: 16 }}>
          <div className="ds-row" style={{ alignItems: "flex-start", flexWrap: "wrap", gap: 12 }}>
            <div style={{ flex: "1 1 440px" }}>
              <h1 style={{ margin: "4px 0 6px" }}>설정된 모든 증권계좌를 한 화면에서</h1>
              <p className="ds-muted" style={{ margin: 0 }}>
                등록된 증권계좌의 잔고와 수익률을 함께 확인합니다.
              </p>
              <p className="ds-caption" data-testid="portfolio-freshness" style={{ marginBottom: 0 }}>
                기준: {data?.as_of ? formatKstTimestamp(data.as_of, { date: true }) : "조회 대기"} · 다음 갱신: {data?.next_refresh_at ? formatKstTimestamp(data.next_refresh_at, { date: true }) : "미정"}
              </p>
            </div>
          </div>
          <p className="ds-caption" data-testid="portfolio-automatic-capture">계좌 조회 {data?.valuations.filter(account => account.status === "complete").length ?? 0}개 완료 · 일부 미조회 {data?.valuations.filter(account => account.status !== "complete").length ?? 0}개 · 조회 실패 {data?.broker_errors.length ?? 0}개 · 수익률 기록 {data?.performance_state?.complete_accounts ?? 0}/{data?.performance_state?.expected_accounts ?? 0}계좌 · {performanceRecordLabel(data?.performance_state?.reason)}</p>
          {error ? <p role="alert" className="ds-negative" style={{ marginBottom: 0 }}>{error}</p> : null}
        </section>

        <section className="ds-card" aria-label="공개 상대성과" style={{ marginTop: 14, padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 10 }}>
            <div><h2 style={{ margin: 0 }}>전체 포트폴리오 상대성과</h2><p className="ds-muted" style={{ margin: "5px 0 0" }}>전체 계좌 수익률의 일별 변화를 보여줍니다.</p></div>
            <span className={`ds-badge ${publicFailed ? "ds-negative" : "ds-badge--muted"}`} data-testid="portfolio-public-return-status">{publicPerformanceLabel(publicBusy, publicFailed, publicPerformance?.status)}</span>
          </div>
          {publicFailed ? <p role="alert">수익률을 불러오지 못했습니다. 잠시 후 페이지를 새로고침해 주세요.</p> : <PublicReturnChart data={publicPerformance} />}
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 12, marginTop: 10 }}>
            <span>1일 <strong>{relativePercentage(publicPerformance?.period_returns_pct.one_day)}</strong></span>
            <span>1개월 <strong>{relativePercentage(publicPerformance?.period_returns_pct.one_month)}</strong></span>
            <span>연초 이후 <strong>{relativePercentage(publicPerformance?.period_returns_pct.ytd)}</strong></span>
            <span>전체 <strong>{relativePercentage(publicPerformance?.period_returns_pct.all)}</strong></span>
          </div>
        </section>

        <section aria-label="계좌 요약" style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(230px, 1fr))", gap: 10, marginTop: 14 }}>
          {(data?.valuations ?? []).map((valuation) => (
            <article className="ds-card" key={valuation.account_ref} style={{ padding: 14 }}>
              <div className="ds-row" style={{ justifyContent: "space-between", gap: 8 }}>
                <strong>{valuation.broker_label}</strong>
              </div>
              <div className="ds-caption" style={{ marginTop: 10 }}>총자산 · 원화 환산 (현금 포함)</div>
              <div style={{ fontSize: 21, marginTop: 10 }} title={valuation.status === "complete" ? undefined : "현금 또는 평가 자료가 일부 미조회되어 완전한 합계가 아닙니다."}>{krw(valuation.nav_krw)}{valuation.status === "complete" ? "" : " · 일부 미조회"}</div>
              <p className="ds-caption">잔고 조회 시점의 국내·해외 평가액과 현금을 합산합니다. 아래 평가액은 현재 시세에 따라 달라질 수 있습니다.</p>
              {(acceptedBatch?.account_valuations?.find(a=>a.account_ref===valuation.account_ref)?.native_currency_totals??valuation.native_currency_totals??unavailableTotals()).map(total=><div key={total.currency} data-testid="portfolio-account-native"><strong>{total.currency === "KRW" ? "국내 보유 · 원화" : "해외 보유 · 미국 달러"}</strong><dl className={styles.metrics}>
                <div><dt>매입가액</dt><dd>{decimalMoney(total.purchase_amount.amount,total.currency)}</dd></div><div><dt>평가금액</dt><dd>{decimalMoney(total.evaluation_amount.amount,total.currency)}</dd></div>
				<div><dt>{total.cash_amount.basis === "toss_krw_buying_power" || total.cash_amount.basis === "toss_usd_buying_power" ? "주문가능 현금" : "예수금"}</dt><NativeCashValue cash={total.cash_amount} currency={total.currency} /></div></dl><p className="ds-caption">{total.cash_amount.basis === "toss_krw_buying_power" || total.cash_amount.basis === "toss_usd_buying_power" ? "주문가능 현금" : "예수금"} {portfolioStateLabel(total.cash_amount.status)} · {cashBasisLabel(total.cash_amount.basis)}</p></div>)}
              <div className="ds-muted" style={{ fontSize: 11, marginTop: 6 }}>{labelsRef.current.get(valuation.account_ref) || valuation.broker_label} · {valuation.holding_count}종목 · {portfolioStateLabel(valuation.status)}</div>
            </article>
          ))}
        </section>

        {(data?.broker_errors.length ?? 0) > 0 ? (
          <section className="ds-card" role="alert" style={{ marginTop: 14, padding: 14 }}>
            <strong>일부 계좌 조회 실패</strong>
            <ul>{data?.broker_errors.map((item) => <li key={`${item.broker}:${item.error_class}`}>{item.broker || "unknown"} · {item.error_class}</li>)}</ul>
          </section>
        ) : null}

        <section className="ds-card" style={{ marginTop: 14, padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 10 }}>
            <div><h2 style={{ margin: 0 }}>보유종목 실시간 평가</h2><p className="ds-muted" style={{ margin: "5px 0 0" }}>조회한 보유수량과 평균매입가에 선택한 시장의 시세를 반영합니다.</p></div>
            <div className="ds-row" style={{ flexWrap: "wrap", gap: 8 }}>
              <label><input type="checkbox" checked={afterCostEnabled} onChange={(event) => {
                const checked = event.target.checked;
                setAfterCostEnabled(checked);
                saveAfterCostPreference(checked);
              }} /> 제세금 반영</label>
              <label>국장 축 <select value={krSession} onChange={(event) => setKrSession(event.target.value)}><option value="UN">통합</option><option value="J">KRX</option><option value="NX">NXT</option></select></label>
              <span>미장 축 {usAuthority?.state === "open" || usAuthority?.state === "closed" ? ({daytime:"주간",premarket:"프리",regular:"정규",after:"애프터"} as Record<string,string>)[effectiveUsSession] : "서버 확인 중"}</span>
            </div>
          </div>
          <p className="ds-caption" data-testid="portfolio-return-basis">표시 기준: {afterCostEnabled ? "가정 청산 후 순수익률" : "세전 가격수익률(기본)"} · 매입가액은 수량×평균매입가 기준 · 비용 반영 {projectionBusy ? "갱신 중" : batchPricingRevision ? "반영됨" : "대기"}</p>
        <section className={styles.nativeCards} aria-label="통화별 전체 보유 합계">{nativeTotals.map(total=><article key={total.currency} className={`ds-card ${styles.nativeCard}`} data-testid={`portfolio-native-${total.currency}`}>
          <h3 style={{margin:0}}>{total.currency} 전체 보유</h3>
          <dl className={styles.metrics}>
            <div><dt>매입가액</dt><dd>{decimalMoney(total.purchase_amount.amount,total.currency)}</dd></div>
            <div><dt>평가액</dt><dd className={decimalDirection(total.gross_profit_loss.amount)}>{decimalMoney(total.evaluation_amount.amount,total.currency)}</dd></div>
            <div><dt>평가손익</dt><dd className={decimalDirection(total.gross_profit_loss.amount)}>{decimalMoney(total.gross_profit_loss.amount,total.currency)}</dd></div>
            <div><dt>현금</dt><NativeCashValue cash={total.cash_amount} currency={total.currency} /></div>
            <div><dt>{afterCostEnabled?"가정 청산 후 수익률":"가중 가격수익률"}</dt><dd className={decimalDirection(afterCostEnabled?total.projected_after_cost_return_pct.value_pct:total.gross_return_pct.value_pct)}>{decimalPercent(afterCostEnabled?total.projected_after_cost_return_pct.value_pct:total.gross_return_pct.value_pct)}</dd></div>
          </dl><p className="ds-caption">보유 {portfolioStateLabel(total.purchase_amount.status)} · {total.evaluation_amount.as_of ? formatKstTimestamp(total.evaluation_amount.as_of, { date: true }) : "기준시각 미확인"}</p>
        </article>)}</section>

          <div className={styles.tableWrap}>
            <table className={styles.table} role="table" data-testid="portfolio-holdings-table">
              <thead><tr role="row">{["증권사","시장·종목","수량","평균매입가","현재가 · 전일 종가 대비","매입가액","평가액","평가손익","미실현 수익률"].map(label=><th role="columnheader" key={label}>{label}</th>)}</tr></thead>
              <tbody>{rows.map(row=>{
                const displayed=afterCostEnabled?row.projectedReturnPct:row.native.gross_return_pct.value_pct;
                const colors=portfolioHoldingColorClasses({quoteChange:row.quoteChange,serverDirection:row.dayChangeDirection,grossProfitLoss:row.native.gross_profit_loss.amount,displayedReturnPct:displayed});
                const fields=[
                  {label:"증권사",value:labelsRef.current.get(row.holding.account_ref)||row.holding.broker_label},
                  {label:"시장·종목",value:<><strong>{row.holding.symbol}</strong><small>{row.holding.market.toUpperCase()} · {row.holding.name||"이름 없음"}</small></>},
                  {label:"수량",value:decimalText(row.holding.quantity_decimal,6)},
                  {label:"평균매입가",value:decimalMoney(row.holding.average_price_decimal,row.holding.currency)},
                  {label:"현재가",value:<>{decimalMoney(row.price,row.holding.currency)}{row.estimateLabel?<small>{row.estimateLabel}</small>:null}</>,color:colors.currentPrice},
                  {label:"매입가액",value:decimalMoney(row.native.purchase_amount.amount,row.holding.currency)},
                  {label:"평가액",value:decimalMoney(row.native.evaluation_amount.amount,row.holding.currency),color:colors.evaluation},
                  {label:"평가손익",value:decimalMoney(row.native.gross_profit_loss.amount,row.holding.currency),color:colors.grossProfitLoss},
                  {label:"미실현 수익률",value:<>{decimalPercent(displayed)}<small>{afterCostEnabled?(displayed==null?row.reason:row.assumption):displayed==null?"계산 근거 미확인":"세전 가격 기준"}</small></>,color:colors.displayedReturn},
                ];
                return <tr role="row" key={`${row.holding.account_ref}:${row.holding.market}:${row.holding.symbol}`} data-testid="portfolio-holding-row">{fields.map(field=><td role="cell" key={field.label} className={field.color}><span aria-hidden="true" className={styles.mobileLabel}>{field.label}</span>{field.value}</td>)}</tr>;
              })}</tbody>
            </table>
          </div>
          {!pageBusy && rows.length === 0 ? <p className="ds-muted" data-testid="portfolio-empty">표시할 보유종목이 없습니다.</p> : null}
        </section>

        <section className="ds-card" style={{ marginTop: 14, padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 10 }}>
            <div><h2 style={{ margin: 0 }}>계좌 TWR 누적 그래프</h2><p className="ds-muted" style={{ margin: "5px 0 0" }}>일별 계좌 기록을 바탕으로 수익률 변화를 보여줍니다.</p></div>
            <select aria-label="TWR 계좌" value={selectedAccount} onChange={(event) => setSelectedAccount(event.target.value)}>
              {accountOptions.map(item=><option key={item.account_ref} value={item.account_ref}>{labelsRef.current.get(item.account_ref)||item.broker_label}</option>)}
 {selectedAccount&&!accountOptions.some(a=>a.account_ref===selectedAccount)?<option value={selectedAccount}>선택한 계좌 · 현재 수신 없음</option>:null}
            </select>
          </div>
          <div className="ds-row" style={{ gap: 8, marginTop: 10, flexWrap: "wrap" }}><span className={`ds-badge ${twrValuation?.return_adjustment === "adjusted" ? "ds-badge--solid" : "ds-badge--muted"}`}>{!twrValuation ? "데이터 없음" : twrValuation.return_adjustment === "adjusted" ? "입출금 반영" : "입출금 반영 전"}</span></div>
          <TwrChart points={activeTWR?.points ?? []} />
        </section>
      </div>
    </BoardShell>
  );
}
