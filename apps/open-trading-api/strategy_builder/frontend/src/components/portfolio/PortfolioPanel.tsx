"use client";

/** N13 U1/U8/U12: automated capture coverage and native-currency decimal
 * metrics. Whole projection batches own displayed prices, rows and totals;
 * browser arithmetic cannot invent weighted sums. Manual operator APIs remain
 * outside this page. Selection does not change the all-account denominator. */

import { useEffect, useMemo, useRef, useState } from "react";

import { formatKstTimestamp } from "@/lib/markets/shared/desk-format";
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
  type PortfolioPageValuation,
  type PortfolioPublicPerformance,
  type PortfolioTWRPoint,
} from "@/lib/api/portfolio";
import {
  getPortfolioProjection,
  PortfolioProjectionStale,
  type PortfolioProjection,
} from "@/lib/api/pricing";
import { loadAfterCostPreference, saveAfterCostPreference } from "@/lib/portfolio-preferences";
import { decimalDirection, decimalMoney, decimalPercent, decimalText, stableAccountLabels, portfolioStateLabel, performanceSummaryLabel, nativeTotalCoverageLabel, publicPerformanceLabel } from "./native-display";
import { NativeCashValue } from "./NativeCashValue";
import { PortfolioTossWeb } from "./TossWebAssets";
import { PortfolioAccountTable } from "./PortfolioAccountTable";
import { unavailableNative, unavailableTotals } from "@/lib/api/portfolio-contract";
import styles from "./portfolio.module.css";
import { PortfolioRevaluationScheduler, portfolioRevaluationIdentity, portfolioProjectionScope } from "./portfolio-revaluation-scheduler";
import { subscribePricingRevision } from "./pricing-revision-sync";
import { portfolioHoldingColorClasses, projectionCostReason, projectionEstimateLabel, projectionKey } from "./projection-state";

function relativePercentage(value: number | null | undefined, status?: string): string {
  return value == null || !Number.isFinite(value) ? (status === "available" || status === "available_unadjusted" || status === "insufficient_data" ? "구간 부족" : "—") : `${value.toFixed(2)}%`;
}

function twrChartPoints(points: readonly PortfolioTWRPoint[]) {
  return points.filter(
    (point): point is PortfolioTWRPoint & { cumulative_return_pct: number } =>
      point.cumulative_return_pct != null && Number.isFinite(point.cumulative_return_pct),
  );
}

function defaultTwrAccount(data: PortfolioPageData): string {
  return data.twr.find(account => twrChartPoints(account.points).length >= 2)?.account_ref
    || data.valuations[0]?.account_ref || data.twr[0]?.account_ref || "";
}

function TwrChart({ points, valuation }: { points: readonly PortfolioTWRPoint[]; valuation?: PortfolioPageValuation }) {
  const chart = twrChartPoints(points);
  if (chart.length < 2) {
    return (
      <div className="ds-muted" data-testid="portfolio-twr-empty" style={{ padding: "42px 8px", textAlign: "center" }}>
        TWR 그래프는 계산 가능한 스냅샷 2일치부터 그려집니다.
        <p data-testid="portfolio-twr-empty-reason">
          {valuation ? `${portfolioStateLabel(valuation.status)} · ${valuation.native_currency_totals?.map(total =>
            `${total.currency} 평가 ${portfolioStateLabel(total.evaluation_amount.status)} · 현금 ${total.cash_amount.status === "available" ? "확인" : "미조회"}`,
          ).join(" / ") || "통화별 평가·현금 상태 미확인"}` : "선택 계좌 평가 자료 없음"}
        </p>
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
    return <div className="ds-muted" data-testid="portfolio-public-return-empty" style={{ padding: "42px 8px", textAlign: "center" }}>같은 포함 계좌의 연속 스냅샷 2일치부터 표시됩니다.</div>;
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
      <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={`조회된 계좌의 최신 연속 구간 상대성과, 최신 ${latest.cumulative_return_pct.toFixed(2)}퍼센트`} data-testid="portfolio-public-return-chart" style={{ width: "100%", minHeight: 180 }}>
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
  const userSelectedAccount = useRef(false);
  const [krSession, setKrSession] = useState("UN");
  const [afterCostEnabled, setAfterCostEnabled] = useState(false);
  const [projectionBusy, setProjectionBusy] = useState(false);
  const [projectionError, setProjectionError] = useState("");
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
    // Costs and returns of the previous pricing revision are no longer valid.
    setProjectionBatch(null);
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
        setSelectedAccount((current) => userSelectedAccount.current ? current : defaultTwrAccount(cached));
        const fresh = await getPortfolioOverview(controller.signal);
        if (controller.signal.aborted) return;
        setData(fresh);
        setSelectedAccount((current) => userSelectedAccount.current ? current : defaultTwrAccount(fresh));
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
    // /snapshots returns the previous cache and may start a fast refresh that
    // /overview joins. A projection bound to that cached generation is rejected
    // (stale) or superseded once the refresh publishes, so wait for the page load.
    if (pageBusy || !data?.holding_generation) return null;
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
    return {
      request,
      identity: portfolioRevaluationIdentity({
        request,
        holdingGeneration: data.holding_generation,
        valuationGeneration: data.valuation_generation ?? "",
        pricingChangeSequence,
        afterCostEnabled,
      }),
      scope: portfolioProjectionScope(request),
    };
  }, [afterCostEnabled, batchPricingRevision, data, effectiveUsSession, krCodes.length, krQuotes.byCode, krSession, pageBusy, pricingChangeSequence, usAuthority, usCodes.length]);

  useEffect(() => {
    revaluationScheduler.configure(
      projectionInput?.identity ?? "",
      async (signal) => {
        if (!projectionInput) throw new Error("projection input unavailable");
        let response: PortfolioProjection;
        try {
          response = await getPortfolioProjection(projectionInput.request, signal);
        } catch (cause) {
          if (!signal.aborted && cause instanceof PortfolioProjectionStale) {
            // Expected race: another page, tab or automation published a newer
            // overview or pricing revision. The displayed batch is now known to
            // be invalid: drop it even if reloading or recalculating fails.
            // /overview joins an in-flight refresh and returns the latest
            // generation (/snapshots would return first and start another
            // refresh); the new identity reruns and the scheduler drops this
            // superseded error.
            setProjectionBatch(null);
            if (cause.stale === "pricing_revision") setPricingChangeSequence((current) => current + 1);
            else {
              const fresh = await getPortfolioOverview(signal);
              if (!signal.aborted) setData(fresh);
            }
          }
          throw cause;
        }
        if (response.holding_generation !== data?.holding_generation || !response.valuation_generation || !response.recalc_identity) {
          throw new Error("projection identity mismatch");
        }
        return { value: response, identity: response.recalc_identity, nextRevaluationAt: response.next_revaluation_at ?? null };
      },
      (response) => {
        setProjectionError("");
        setBatchPricingRevision(response.pricing_revision);
        if (projectionInput) setProjectionBatch({ response, scope: projectionInput.scope });
      },
      setProjectionBusy,
      (cause) => {
        setProjectionError(portfolioErrorMessage(cause));
        // Past its server-issued revaluation deadline the batch is expired; a
        // failed refresh must not leave it on screen. A still-valid batch stays.
        setProjectionBatch((current) => {
          const deadline = current?.response.next_revaluation_at;
          return deadline != null && Date.parse(deadline) <= Date.now() ? null : current;
        });
      },
      afterCostEnabled ? 30_000 : 120_000,
    );
  }, [afterCostEnabled, data?.holding_generation, projectionInput, revaluationScheduler]);
  useEffect(() => () => revaluationScheduler.dispose(), [revaluationScheduler]);
  const acceptedBatch = projectionBatch && projectionBatch.scope===projectionInput?.scope ? projectionBatch.response : null;
  const rows=useMemo<HoldingRow[]>(()=>{
    const projections = new Map((acceptedBatch?.projections??[]).map(p=>[projectionKey(p.account_ref??"",p.market,p.symbol),p]));
    return (data?.holdings??[]).map(holding=>{
      const p=projections.get(projectionKey(holding.account_ref,holding.market,holding.symbol));
      const native=p?.native??holding.native??unavailableNative();
      const reason=projectionError ? `계산 실패 · ${projectionError}` : projectionCostReason(p?.reason ?? (p ? undefined : "projection_pending"));
      const assumption=p?.assumption_kind==="single_venue"?`${p.applied_venue} 단일 근거 · ${p.missing_venue} 미확인`:p?.assumption_kind==="conservative_max"?"보수적 가정 · 실제 체결 거래소 미상":"가정 청산 후";
      const quote = (holding.market === "kr" ? krQuotes.byCode : usQuotes.byCode)[holding.symbol];
      return {holding,native,price:p ? (p.native?.evaluation_amount.status==="available"?p.projection_price:null) : holding.current_price!=null&&Number.isFinite(holding.current_price)&&holding.current_price>0?String(holding.current_price):null,projectedReturnPct:p?.status==="available"?p.projected_after_cost_return_pct:null,reason,assumption,live:Boolean(p?.native?.evaluation_amount.status==="available"),quoteChange:quote?.change??null,dayChangeDirection:p?.day_change_direction??"unknown",estimateLabel:projectionEstimateLabel(p,holding.market==="kr"?"kr":"us")};
    });
  },[data,acceptedBatch,krQuotes.byCode,usQuotes.byCode,projectionError]);
  const unresolvedRows = acceptedBatch ? rows.filter(row => row.projectedReturnPct == null) : [];
  const nativeValuation = acceptedBatch?.native_currency_totals
    ? { totals: acceptedBatch.native_currency_totals, accounts: acceptedBatch.account_valuations ?? [] }
    : { totals: data?.native_currency_totals ?? unavailableTotals(), accounts: data?.valuations ?? [] };
  const nativeTotals = nativeValuation.totals;
  const nativeValuations = nativeValuation.accounts.map(account => ({
    ...account,
    broker_label: data?.valuations.find(value => value.account_ref === account.account_ref)?.broker_label || account.broker.toUpperCase(),
  }));
  const accountOptions=useMemo(()=>{
    const accounts=[...(data?.valuations??[])];
    for(const a of data?.twr??[]){if(!accounts.some(v=>v.account_ref===a.account_ref))accounts.push({...a,broker_label:a.broker.toUpperCase(),nav_krw:null,status:"history_only",holding_count:0,return_adjustment:"unavailable"});}
    labelsRef.current=stableAccountLabels(accounts,labelsRef.current);return accounts;
  },[data]);
  const aggregate = data?.aggregate_performance;
  const displayedPerformance = aggregate?.performance ?? publicPerformance;
  const performanceBusy = !aggregate && publicBusy;
  const performanceFailed = !aggregate && publicFailed;
  const activeTWR = data?.twr.find((item) => item.account_ref === selectedAccount);
  const twrValuation = data?.valuations.find((item) => item.account_ref === selectedAccount);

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
              <h1 style={{ margin: "4px 0 6px" }}>전체 계좌 잔고·수익률</h1>
              <p className="ds-caption" data-testid="portfolio-freshness" style={{ marginBottom: 0 }}>
                기준: {data?.as_of ? formatKstTimestamp(data.as_of, { date: true }) : "조회 대기"} · 다음 갱신: {data?.next_refresh_at ? formatKstTimestamp(data.next_refresh_at, { date: true }) : "미정"}
              </p>
            </div>
          </div>
          <p className="ds-caption" data-testid="portfolio-automatic-capture">조회 완료 {data?.valuations.filter(account => account.status === "complete").length ?? 0}계좌 · 미조회 {data?.valuations.filter(account => account.status !== "complete").length ?? 0}개 · 조회 실패 {data?.broker_errors.length ?? 0}개 · {performanceSummaryLabel(data)}</p>
          {error ? <p role="alert" className="ds-negative" style={{ marginBottom: 0 }}>{error}</p> : null}
        </section>

        <section className="ds-card" aria-label="공개 상대성과" style={{ marginTop: 14, padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 10 }}>
            <div><h2 style={{ margin: 0 }}>포트폴리오 상대성과 · 조회된 계좌만</h2></div>
            <span className={`ds-badge ${performanceFailed ? "ds-negative" : "ds-badge--muted"}`} data-testid="portfolio-public-return-status">{publicPerformanceLabel(performanceBusy, performanceFailed, displayedPerformance?.status)}</span>
          </div>
          <p className="ds-caption" data-testid="portfolio-performance-composition">
            포함 계좌: {aggregate ? `${aggregate.included_accounts.map(a => labelsRef.current.get(a.account_ref) || a.broker.toUpperCase()).join(", ") || "없음"} (${aggregate.included_accounts.length}/${aggregate.expected_accounts})` : "확인 중"}
            {" · "}구간 시작일: {displayedPerformance?.curve[0]?.date || "—"}
            {aggregate?.performance.as_of_date ? ` · 분모: ${aggregate.performance.as_of_date} 동결 등록 계좌` : ""}
          </p>
          <p className="ds-caption">계좌 구성 변경·기록 누락 이후의 최신 연속 구간만 표시합니다. 미조정 성과는 입출금으로 왜곡될 수 있습니다.</p>
          {performanceFailed ? <p role="alert">수익률 조회 실패 · 새로고침 필요</p> : <PublicReturnChart data={displayedPerformance} />}
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 12, marginTop: 10 }}>
            <span>1일 <strong>{relativePercentage(displayedPerformance?.period_returns_pct.one_day, displayedPerformance?.status)}</strong></span>
            <span>1개월 <strong>{relativePercentage(displayedPerformance?.period_returns_pct.one_month, displayedPerformance?.status)}</strong></span>
            <span>연초 이후 <strong>{relativePercentage(displayedPerformance?.period_returns_pct.ytd, displayedPerformance?.status)}</strong></span>
            <span>구간 전체 <strong>{relativePercentage(displayedPerformance?.period_returns_pct.all, displayedPerformance?.status)}</strong></span>
          </div>
        </section>

        <PortfolioAccountTable
          valuations={data?.valuations ?? []}
          projectedValuations={acceptedBatch?.account_valuations}
          accountLabels={labelsRef.current}
        />

        <PortfolioTossWeb valuations={data?.valuations ?? []} />

        {(data?.broker_errors.length ?? 0) > 0 ? (
          <section className="ds-card" role="alert" style={{ marginTop: 14, padding: 14 }}>
            <strong>일부 계좌 조회 실패</strong>
            <ul>{data?.broker_errors.map((item) => <li key={`${item.broker}:${item.error_class}`}>{item.broker || "unknown"} · {item.error_class}</li>)}</ul>
          </section>
        ) : null}

        <section className="ds-card" style={{ marginTop: 14, padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 10 }}>
            <div><h2 style={{ margin: 0 }}>보유종목 실시간 평가</h2><p className="ds-muted" style={{ margin: "5px 0 0" }}>조회 수량·평균매입가 기준, 선택 시장 시세 반영</p></div>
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
          <p className="ds-caption" data-testid="portfolio-return-basis">표시 기준: {afterCostEnabled ? "가정 청산 후 순수익률" : "세전 가격수익률(기본)"} · 매입가액은 수량×평균매입가 기준 · 비용 반영 {!afterCostEnabled ? "끔" : acceptedBatch ? `${unresolvedRows.length ? "일부 미확정" : "반영됨"} (${formatKstTimestamp(acceptedBatch.calculated_at)})` : projectionBusy ? "갱신 중" : projectionError ? "실패" : "대기"}{acceptedBatch && projectionBusy ? <small role="status"> · 갱신 중</small> : null}</p>
          {projectionError ? <p role="alert" data-testid="portfolio-cost-error">평가 갱신 실패: {projectionError} <button type="button" className="ds-btn ds-btn--utility" disabled={projectionBusy} onClick={() => setPricingChangeSequence(current => current + 1)}>평가 갱신 재시도</button></p> : null}
          {afterCostEnabled && unresolvedRows.length > 0 ? <div data-testid="portfolio-cost-unresolved" role="status">
            <strong>{unresolvedRows.length}종목 비용 미확정 · 해당 통화 합계 미확정</strong>
            <ul>{unresolvedRows.map(row => <li key={projectionKey(row.holding.account_ref, row.holding.market, row.holding.symbol)}>{row.holding.name || row.holding.symbol} ({row.holding.symbol}) · {labelsRef.current.get(row.holding.account_ref) || row.holding.broker_label}: {row.reason}</li>)}</ul>
          </div> : null}
          {afterCostEnabled ? <p className="ds-caption" data-testid="portfolio-cost-help">예상 비용: 일 합산 반올림 차이·유관기관 제비용 포함 여부 미공시·토스 SEC 반올림에 따른 1센트 차이가 있을 수 있습니다.</p> : null}
        <section className={styles.nativeCards} aria-label="통화별 전체 보유 합계">{nativeTotals.map(total=><article key={total.currency} className={`ds-card ${styles.nativeCard}`} data-testid={`portfolio-native-${total.currency}`}>
          <h3 style={{margin:0}}>{total.currency} 전체 보유</h3>
          <dl className={styles.metrics}>
            <div><dt>매입가액</dt><dd>{decimalMoney(total.purchase_amount.amount,total.currency)}</dd></div>
            <div><dt>평가액</dt><dd className={decimalDirection(total.gross_profit_loss.amount)}>{decimalMoney(total.evaluation_amount.amount,total.currency)}</dd></div>
            <div><dt>평가손익</dt><dd className={decimalDirection(total.gross_profit_loss.amount)}>{decimalMoney(total.gross_profit_loss.amount,total.currency)}</dd></div>
            <div><dt>현금</dt><NativeCashValue cash={total.cash_amount} currency={total.currency} /></div>
            <div><dt>{afterCostEnabled?"가정 청산 후 수익률":"가중 가격수익률"}</dt><dd className={decimalDirection(afterCostEnabled?(acceptedBatch ? total.projected_after_cost_return_pct.value_pct : null):total.gross_return_pct.value_pct)}>{decimalPercent(afterCostEnabled?(acceptedBatch ? total.projected_after_cost_return_pct.value_pct : null):total.gross_return_pct.value_pct)}</dd></div>
          </dl><p className="ds-caption">{nativeTotalCoverageLabel(total, nativeValuations)} · {total.evaluation_amount.as_of ? formatKstTimestamp(total.evaluation_amount.as_of, { date: true }) : "기준시각 미확인"}</p>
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
            <div><h2 style={{ margin: 0 }}>계좌 TWR 누적 그래프</h2><p className="ds-muted" style={{ margin: "5px 0 0" }}>일별 계좌 기록 기준 수익률</p></div>
            <select aria-label="TWR 계좌" value={selectedAccount} onChange={(event) => {
              userSelectedAccount.current = true;
              setSelectedAccount(event.target.value);
            }}>
              {accountOptions.map(item=><option key={item.account_ref} value={item.account_ref}>{labelsRef.current.get(item.account_ref)||item.broker_label}</option>)}
 {selectedAccount&&!accountOptions.some(a=>a.account_ref===selectedAccount)?<option value={selectedAccount}>선택한 계좌 · 현재 수신 없음</option>:null}
            </select>
          </div>
          <div className="ds-row" style={{ gap: 8, marginTop: 10, flexWrap: "wrap" }}><span className={`ds-badge ${twrValuation?.return_adjustment === "adjusted" ? "ds-badge--solid" : "ds-badge--muted"}`}>{!twrValuation ? "데이터 없음" : twrValuation.return_adjustment === "adjusted" ? "입출금 반영" : "입출금 반영 전"}</span></div>
          <TwrChart points={activeTWR?.points ?? []} valuation={twrValuation} />
        </section>
      </div>
    </BoardShell>
  );
}
