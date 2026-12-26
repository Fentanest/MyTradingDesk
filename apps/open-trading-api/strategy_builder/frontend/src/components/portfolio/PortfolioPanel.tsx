"use client";

/** N13 U1/U8/U12: automated capture coverage and native-currency decimal
 * metrics. Whole projection batches own displayed prices, rows and totals;
 * browser arithmetic cannot invent weighted sums. Manual operator APIs remain
 * outside this page. Selection does not change the all-account denominator. */

import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";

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
  type PortfolioPublicPerformance,
  type PortfolioTWRPoint,
} from "@/lib/api/portfolio";
import {
  getPortfolioProjection,
  PortfolioProjectionStale,
  type PortfolioProjection,
} from "@/lib/api/pricing";
import { loadAfterCostPreference, saveAfterCostPreference } from "@/lib/portfolio-preferences";
import { brokerName, captureSummaryLabel, decimalDirection, decimalMoney, decimalPercent, decimalSubtract, decimalText, excludedAccounts, metricScopeLabel, nativeMetricDisplay, stableAccountLabels, performanceSummaryLabel, nativeTotalCoverageLabel, publicPerformanceLabel } from "./native-display";
import { NativeCashValue } from "./NativeCashValue";
import { PortfolioTossWeb } from "./TossWebAssets";
import { periodPercentage } from "./portfolio-display";
import { PortfolioAccountTable } from "./PortfolioAccountTable";
import { unavailableNative, unavailableTotals } from "@/lib/api/portfolio-contract";
import styles from "./portfolio.module.css";
import { PortfolioRevaluationScheduler, portfolioRevaluationIdentity, portfolioProjectionScope } from "./portfolio-revaluation-scheduler";
import { subscribePricingRevision } from "./pricing-revision-sync";
import { subscribePageVisible } from "@/generated/frontend-shared/hooks/use-page-visibility";
import { portfolioHoldingColorClasses, projectionCostDisplay, projectionCostReason, projectionKey, projectionPriceLabel } from "./projection-state";

/** A failed read retries after this delay; a successful page waits for the server's next refresh time within the bounds. */
const RETRY_MS = 30_000;
const REFRESH_MIN_MS = 60_000;
const REFRESH_MAX_MS = 10 * 60_000;

function relativePercentage(value: number | null | undefined): string {
  return value == null || !Number.isFinite(value) ? "—" : `${value.toFixed(2)}%`;
}

function finitePoints<T extends { cumulative_return_pct: number | null }>(points: readonly T[]) {
  return points.filter(
    (point): point is T & { cumulative_return_pct: number } =>
      point.cumulative_return_pct != null && Number.isFinite(point.cumulative_return_pct),
  );
}

function twrChartPoints(points: readonly PortfolioTWRPoint[]) {
  return finitePoints(points);
}

function defaultTwrAccount(data: PortfolioPageData): string {
  return data.twr.find(account => twrChartPoints(account.points).length >= 2)?.account_ref
    || data.valuations[0]?.account_ref || data.twr[0]?.account_ref || "";
}

/** Keep a manual choice even while absent. An automatic choice without a curve
 * can move to a drawable account; a vanished one falls back to the default. */
function autoTwrAccount(data: PortfolioPageData, current: string, userSelected: string): string {
  const shown = data.twr.find(account => account.account_ref === current);
  const pointCount = shown ? twrChartPoints(shown.points).length : 0;
  if (current && current === userSelected) return current;
  const hasDisplay = data.valuations.some(account => account.account_ref === current)
    || data.holdings.some(holding => holding.account_ref === current)
    || pointCount > 0;
  if (pointCount < 2) {
    const candidate = data.twr.find(account => twrChartPoints(account.points).length >= 2);
    if (candidate) return candidate.account_ref;
  }
  return current && hasDisplay ? current : defaultTwrAccount(data);
}

/** Every page read gets an issue number before awaiting. Only this exit applies
 * balances, kept history and selection, so a late recovery cannot roll them back. */
function applyPortfolioPage(
  shown: { current: PortfolioPageData | null },
  fresh: PortfolioPageData,
  setData: (value: PortfolioPageData) => void,
  setSelectedAccount: (update: (current: string) => string) => void,
  pageOrder: { current: { issued: number; applied: number } },
  request: number,
  userSelectedAccount: { current: string },
) {
  if (request < pageOrder.current.applied) return;
  pageOrder.current.applied = request;
  const kept = keepLastPerformance(shown.current, fresh);
  shown.current = kept;
  setData(kept);
  setSelectedAccount((current) => autoTwrAccount(kept, current, userSelectedAccount.current));
}

/** A performance read failure keeps the last successful curves on screen: the
 * failed page still carries holdings, while account curves and the aggregate
 * come from the previous page, marked by the failed status of the new one. */
function keepLastPerformance(previous: PortfolioPageData | null, fresh: PortfolioPageData): PortfolioPageData {
  if (!previous) return fresh;
  let kept = fresh;
  if (fresh.twr_status === "read_failed" && fresh.twr.length === 0 && previous.twr.length > 0) kept = { ...kept, twr: previous.twr };
  const lastAggregate = previous.aggregate_performance;
  if (fresh.performance_state?.reason === "read_failed" && !fresh.aggregate_performance?.performance.curve.length && lastAggregate?.performance.curve.length) {
    kept = { ...kept, aggregate_performance: lastAggregate };
  }
  return kept;
}

/** Draws only finite points; a missing point or a basis change starts a new segment. */
function ReturnCurve({ points, testId, label }: { points: readonly { date: string; cumulative_return_pct: number | null; reason?: string }[]; testId: string; label: string }) {
  const chart = finitePoints(points);
  const width = 760;
  const height = 220;
  const pad = 24;
  const low = Math.min(...chart.map((point) => point.cumulative_return_pct));
  const high = Math.max(...chart.map((point) => point.cumulative_return_pct));
  const span = Math.max(high - low, 0.01);
  const path = points.map((point, index) => {
    if (point.cumulative_return_pct == null || !Number.isFinite(point.cumulative_return_pct)) { return ""; }
    const x = pad + (index / Math.max(points.length - 1, 1)) * (width - pad * 2);
    const y = height - pad - ((point.cumulative_return_pct - low) / span) * (height - pad * 2);
    const previous = points[index - 1];
    const command = previous?.cumulative_return_pct != null && Number.isFinite(previous.cumulative_return_pct) && point.reason !== "nav_basis_changed" ? "L" : "M";
    return `${command}${x.toFixed(1)},${y.toFixed(1)}`;
  }).join(" ");
  const latest = chart.at(-1)!;
  // 눈금: 최고·최저와(구간 안이면) 0%. 값 없는 선만 두면 높낮이를 가늠할 수 없다(LIVE2 Gemini 10).
  const yOf = (value: number) => height - pad - ((value - low) / span) * (height - pad * 2);
  const ticks = [...new Set([high, ...(low < 0 && high > 0 ? [0] : []), low])];
  return (
    <div>
      <div style={{ display: "grid", gridTemplateColumns: "auto minmax(0, 1fr)", gap: 6, alignItems: "stretch" }}>
        <div aria-hidden="true" style={{ position: "relative", textAlign: "right" }}>
          {ticks.map((value) => (
            <span key={`sizer-${value}`} className="ds-data-sm" style={{ display: "block", visibility: "hidden", whiteSpace: "nowrap" }}>
              {value.toFixed(2)}%
            </span>
          ))}
          {ticks.map((value) => (
            <span key={value} className="ds-data-sm" style={{ position: "absolute", right: 0, top: `${(yOf(value) / height) * 100}%`, transform: "translateY(-50%)", color: "var(--ds-ink-muted)", whiteSpace: "nowrap", pointerEvents: "none" }}>
              {value.toFixed(2)}%
            </span>
          ))}
        </div>
        {/* 눈금 글자를 별도 좌측 열에 두어 390px 모바일에서도 곡선과 겹치지 않게 한다. */}
        <svg viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" role="img" aria-label={`${label}, 최신 ${latest.cumulative_return_pct.toFixed(2)}퍼센트`} data-testid={testId} style={{ display: "block", width: "100%", minHeight: 180 }}>
          {ticks.map((value) => (
            <line key={value} x1={pad} y1={yOf(value)} x2={width - pad} y2={yOf(value)} stroke="var(--ds-hairline-strong)" strokeDasharray={value === 0 ? undefined : "4 4"} vectorEffect="non-scaling-stroke" />
          ))}
          <path d={path} fill="none" stroke="var(--ds-primary)" strokeWidth="3" vectorEffect="non-scaling-stroke" />
        </svg>
      </div>
      <div className="ds-row" style={{ justifyContent: "space-between", gap: 12 }}>
        <span className="ds-muted">{chart[0].date}</span>
        <strong>{latest.date} · {latest.cumulative_return_pct.toFixed(2)}%</strong>
      </div>
    </div>
  );
}

/** One finite point is a fact (its date and value), not a missing chart. */
function ReturnFact({ testId, children }: { testId: string; children: ReactNode }) {
  return <div className="ds-muted" data-testid={testId} style={{ padding: "42px 8px", textAlign: "center" }}>{children}</div>;
}

function TwrChart({ points, readFailed }: { points: readonly PortfolioTWRPoint[]; readFailed?: boolean }) {
  const chart = twrChartPoints(points);
  if (readFailed && chart.length === 0) return <ReturnFact testId="portfolio-twr-empty">계좌 수익률 조회 실패</ReturnFact>;
  if (readFailed) return <div><p role="status" className="ds-caption" data-testid="portfolio-twr-stale">계좌 수익률 조회 실패 · {chart.at(-1)!.date} 기준 마지막 기록</p><TwrChart points={points} /></div>;
  if (chart.length === 0) return <ReturnFact testId="portfolio-twr-empty">기록 없음</ReturnFact>;
  if (chart.length === 1) return <ReturnFact testId="portfolio-twr-empty"><strong>{chart[0].date} · {chart[0].cumulative_return_pct.toFixed(2)}%</strong> (첫 기록일)</ReturnFact>;
  return <ReturnCurve points={points} testId="portfolio-twr-chart" label="계좌 누적 수익률 그래프" />;
}

function PublicReturnChart({ data, busy, failed }: { data: PortfolioPublicPerformance | null; busy: boolean; failed: boolean }) {
  if (busy) return <ReturnFact testId="portfolio-public-return-empty">불러오는 중</ReturnFact>;
  if (failed) return <ReturnFact testId="portfolio-public-return-empty">수익률 조회 실패</ReturnFact>;
  const chart = finitePoints((data?.curve ?? []).filter(point => Boolean(point.date)));
  if (chart.length === 1) return <ReturnFact testId="portfolio-public-return-empty"><strong>{chart[0].date} · {chart[0].cumulative_return_pct.toFixed(2)}%</strong> (첫 기록일)</ReturnFact>;
  if (chart.length === 0) return <ReturnFact testId="portfolio-public-return-empty">{data?.status === "unavailable" ? "기록 확인 불가" : "기록 없음"}</ReturnFact>;
  return <ReturnCurve points={chart} testId="portfolio-public-return-chart" label="조회된 계좌의 누적 수익률 그래프" />;
}

type HoldingRow = { holding: PortfolioPageHolding; price: string | null; native: NonNullable<PortfolioPageHolding["native"]>; projectedReturnPct: string | null; netProfitLoss: string | null; cost: ReturnType<typeof projectionCostDisplay>; reason: string; quoteChange: number | null; dayChangeDirection: string; priceLabel: string };

export function PortfolioPanel() {
  const [theme, toggleTheme] = useDsTheme();
  const [data, setData] = useState<PortfolioPageData | null>(null);
  const [publicPerformance, setPublicPerformance] = useState<PortfolioPublicPerformance | null>(null);
  const [pageBusy, setPageBusy] = useState(true);
  const [publicBusy, setPublicBusy] = useState(true);
  const [publicFailed, setPublicFailed] = useState(false);
  const [error, setError] = useState("");
  const [reloadSequence, setReloadSequence] = useState(0);
  const [selectedAccount, setSelectedAccount] = useState("");
  const userSelectedAccount = useRef("");
  const pageOrder = useRef({ issued: 0, applied: 0 });
  // The page last applied, so a failed read can keep its curves (shared by the load and projection-stale reloads).
  const shownPage = useRef<PortfolioPageData | null>(null);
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
    let timer: ReturnType<typeof setTimeout> | null = null;
    const schedule = (delay: number) => {
      if (timer != null) clearTimeout(timer);
      timer = setTimeout(() => { void refresh(); }, delay);
    };
    let inFlight = false;
    const refresh = async () => {
      // Returning to the tab joins a lookup already in flight instead of superseding it.
      if (inFlight) return;
      inFlight = true;
      let result;
      try { result = await authorityLifetime.refresh("NAS"); } finally { inFlight = false; }
      if (cancelled || (result.state === "unavailable" && result.reason === "superseded_response")) return;
      if (result.state !== "available") {
        setUsAuthority(undefined);
        schedule(RETRY_MS);
        return;
      }
      setUsAuthority(result.authority);
      schedule(Math.max(1, result.expiresMono - performance.now()));
    };
    void refresh();
    const unsubscribeVisibility = subscribePageVisible(() => { void refresh(); });
    return () => {
      cancelled = true;
      authorityLifetime.reset();
      if (timer != null) clearTimeout(timer);
      unsubscribeVisibility();
    };
  }, [authorityLifetime]);

  const effectiveUsSession = usAuthority?.state === "open" && usAuthority.active_session
    ? usAuthority.active_session
    : "regular";

  // Page and relative performance are read and retried independently: one read
  // pending or failing never blocks the other's schedule, a failure keeps the last
  // successful values, and a refresh never cancels a read in flight (the page is
  // rescheduled only after it completes; the performance read is joined).
  useEffect(() => {
    let disposed = false;
    let loaded = false;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let publicTimer: ReturnType<typeof setTimeout> | null = null;
    let active: AbortController | null = null;
    let publicActive: AbortController | null = null;
    // A refresh joins a read already in flight instead of cancelling it; its answer
    // is used when it arrives. Only unmount (or a manual reload) aborts it.
    const runPublic = async () => {
      if (publicActive) return;
      if (publicTimer != null) clearTimeout(publicTimer);
      publicTimer = null;
      const controller = new AbortController();
      publicActive = controller;
      let delay = RETRY_MS;
      try {
        const result = await getPortfolioPublicPerformance(controller.signal);
        if (controller.signal.aborted) return;
        setPublicPerformance(result);
        setPublicFailed(false);
        delay = REFRESH_MIN_MS;
      } catch {
        if (controller.signal.aborted || disposed) return;
        setPublicFailed(true);
      } finally {
        if (publicActive === controller) publicActive = null;
        if (!controller.signal.aborted && !disposed) {
          setPublicBusy(false);
          publicTimer = setTimeout(() => { void runPublic(); }, delay);
        }
      }
    };
    const run = async () => {
      if (active) return;
      if (timer != null) clearTimeout(timer);
      timer = null;
      const controller = new AbortController();
      active = controller;
      let next: string | null = null;
      try {
        if (!loaded) {
          try {
            const request = ++pageOrder.current.issued;
            const cached = await getPortfolioSnapshots(controller.signal);
            if (controller.signal.aborted) return;
            loaded = true;
            applyPortfolioPage(shownPage, cached, setData, setSelectedAccount, pageOrder, request, userSelectedAccount);
          } catch {
            if (controller.signal.aborted) return;
            // The cached read failing must not block the fresh read.
          }
        }
        const request = ++pageOrder.current.issued;
        const fresh = await getPortfolioOverview(controller.signal);
        if (controller.signal.aborted) return;
        loaded = true;
        applyPortfolioPage(shownPage, fresh, setData, setSelectedAccount, pageOrder, request, userSelectedAccount);
        setError("");
        next = request === pageOrder.current.applied ? fresh.next_refresh_at : null;
      } catch (cause) {
        if (!controller.signal.aborted) setError(portfolioErrorMessage(cause));
      } finally {
        if (active === controller) active = null;
        if (!controller.signal.aborted) setPageBusy(false);
      }
      if (disposed || controller.signal.aborted) return;
      const due = next ? Date.parse(next) - Date.now() : Number.NaN;
      const delay = next ? Math.min(REFRESH_MAX_MS, Math.max(REFRESH_MIN_MS, Number.isFinite(due) ? due : REFRESH_MIN_MS)) : RETRY_MS;
      timer = setTimeout(() => { void run(); }, delay);
    };
    void runPublic();
    void run();
    return () => {
      disposed = true;
      active?.abort();
      publicActive?.abort();
      if (timer != null) clearTimeout(timer);
      if (publicTimer != null) clearTimeout(publicTimer);
    };
  }, [reloadSequence]);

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
              const request = ++pageOrder.current.issued;
              const fresh = await getPortfolioOverview(signal);
              if (!signal.aborted) applyPortfolioPage(shownPage, fresh, setData, setSelectedAccount, pageOrder, request, userSelectedAccount);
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
      const reason=!p && projectionError ? "계산 실패" : projectionCostReason(p?.reason ?? (p ? undefined : "projection_pending"));
      const quote = (holding.market === "kr" ? krQuotes.byCode : usQuotes.byCode)[holding.symbol];
      const costAvailable = p?.status === "available" && p.liquidation_cost?.status === "available";
      return {holding,native,
        price:p ? (p.native?.evaluation_amount.status==="available"?p.projection_price:null) : holding.current_price!=null&&Number.isFinite(holding.current_price)&&holding.current_price>0?String(holding.current_price):null,
        projectedReturnPct:p?.status==="available"?p.projected_after_cost_return_pct:null,
        netProfitLoss:costAvailable?decimalSubtract(native.gross_profit_loss.amount,p.liquidation_cost?.amount):null,
        cost:projectionCostDisplay(p),reason,
        quoteChange:quote?.change??null,dayChangeDirection:p?.day_change_direction??"unknown",priceLabel:projectionPriceLabel(p)};
    });
  },[data,acceptedBatch,krQuotes.byCode,usQuotes.byCode,projectionError]);
  const unresolvedRows = acceptedBatch ? rows.filter(row => row.projectedReturnPct == null) : [];
  const nativeValuation = acceptedBatch?.native_currency_totals
    ? { totals: acceptedBatch.native_currency_totals, accounts: acceptedBatch.account_valuations ?? [] }
    : { totals: data?.native_currency_totals ?? unavailableTotals(), accounts: data?.valuations ?? [] };
  const nativeTotals = nativeValuation.totals;
  const nativeValuations = nativeValuation.accounts.map(account => ({
    ...account,
    broker_label: data?.valuations.find(value => value.account_ref === account.account_ref)?.broker_label || "",
  }));
  const accountOptions=useMemo(()=>{
    const accounts=[...(data?.valuations??[])];
    for(const a of data?.twr??[]){if(!accounts.some(v=>v.account_ref===a.account_ref))accounts.push({...a,broker_label:"",nav_krw:null,status:"history_only",holding_count:0,return_adjustment:"unavailable"});}
    labelsRef.current=stableAccountLabels(accounts,labelsRef.current);return accounts;
  },[data]);
  const aggregate = data?.aggregate_performance;
  const pageReadFailed = data?.performance_state?.reason === "read_failed";
  const pagePerformance = aggregate && (!pageReadFailed || aggregate.performance.curve.length > 0) ? aggregate.performance : null;
  const displayedPerformance = pagePerformance ?? publicPerformance;
  const performanceBusy = !displayedPerformance && !pageReadFailed && (pageBusy || publicBusy);
  const performanceFailed = !displayedPerformance && (pageReadFailed || publicFailed);
  const performanceStale = (pageReadFailed && Boolean(pagePerformance)) || (!pagePerformance && Boolean(publicPerformance) && publicFailed);
  const activeTWR = data?.twr.find((item) => item.account_ref === selectedAccount);
  const twrValuation = data?.valuations.find((item) => item.account_ref === selectedAccount);
  const calculatedAt = acceptedBatch ? `${formatKstTimestamp(acceptedBatch.calculated_at)} KST` : "";
  const reload = () => {
    revaluationScheduler.dispose();
    setProjectionBatch(null);
    setPricingChangeSequence(current => current + 1);
    setPageBusy(data == null);
    setReloadSequence(current => current + 1);
  };

  return (
    <BoardShell
      title="보유종목·수익률"
      subtitle="전 계좌 자동 조회"
      active="/portfolio"
      theme={theme}
      onToggleTheme={toggleTheme}
      status={<span className="ds-badge ds-badge--muted">{pageBusy ? "잔고 조회 중" : data?.stale ? "이전 조회 · 갱신 대기" : `자동 갱신 · ${data?.as_of ? formatKstTimestamp(data.as_of, { date: true }) : "대기"}`}</span>}
    >
      <div className={styles.root}>
        <section className="ds-card" style={{ padding: 16 }}>
          <h1 style={{ margin: "4px 0 6px" }}>전체 계좌 잔고·수익률</h1>
          <p className="ds-caption" data-testid="portfolio-freshness" style={{ marginBottom: 0 }}>
            잔고 기준 {data?.as_of ? formatKstTimestamp(data.as_of, { date: true }) : "조회 대기"} · 다음 갱신 {data?.next_refresh_at ? formatKstTimestamp(data.next_refresh_at, { date: true }) : "미정"}
          </p>
          <p className="ds-caption" data-testid="portfolio-automatic-capture">{captureSummaryLabel(data)} · {performanceSummaryLabel(data)}</p>
          {error ? <p role="alert" className="ds-negative" style={{ marginBottom: 0 }}>{data ? "잔고 갱신 실패 · 이전 조회 표시 중" : "잔고 조회 실패"} <button type="button" className="ds-btn ds-btn--utility ds-btn--sm" onClick={reload}>다시 조회</button></p> : null}
        </section>

        <section className="ds-card" aria-label="포트폴리오 수익률" style={{ marginTop: 14, padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 10 }}>
            <h2 style={{ margin: 0 }}>포트폴리오 수익률</h2>
            <span className={`ds-badge ${performanceFailed ? "ds-negative" : "ds-badge--muted"}`} data-testid="portfolio-public-return-status">{publicPerformanceLabel(performanceBusy, performanceFailed, displayedPerformance?.status)}{performanceStale ? " · 갱신 실패" : ""}</span>
          </div>
          <p className="ds-caption" data-testid="portfolio-performance-composition">
            {pagePerformance && aggregate ? `포함 계좌 ${aggregate.included_accounts.map(a => labelsRef.current.get(a.account_ref) || brokerName(a.broker)).join(", ") || "없음"} (${aggregate.included_accounts.length}/${aggregate.expected_accounts}) · ` : ""}
            시작일 {displayedPerformance?.curve[0]?.date || "—"}
          </p>
          <PublicReturnChart data={displayedPerformance} busy={performanceBusy} failed={performanceFailed} />
          {performanceFailed || performanceStale ? <p><button type="button" className="ds-btn ds-btn--utility ds-btn--sm" onClick={reload}>다시 조회</button></p> : null}
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 12, marginTop: 10 }}>
            <span>1일 <strong>{periodPercentage(displayedPerformance?.period_returns_pct.one_day, displayedPerformance?.period_returns_pct.all)}</strong></span>
            <span>1개월 <strong>{periodPercentage(displayedPerformance?.period_returns_pct.one_month, displayedPerformance?.period_returns_pct.all)}</strong></span>
            <span>연초 이후 <strong>{periodPercentage(displayedPerformance?.period_returns_pct.ytd, displayedPerformance?.period_returns_pct.all)}</strong></span>
            <span>전체 <strong>{relativePercentage(displayedPerformance?.period_returns_pct.all)}</strong></span>
          </div>
        </section>

        <PortfolioAccountTable
          valuations={data?.valuations ?? []}
          asOf={data?.as_of}
          accountLabels={labelsRef.current}
          classes={{ scroll: styles.accountScroll, table: styles.accountTable, label: styles.accountLabel }}
        />

        <PortfolioTossWeb valuations={data?.valuations ?? []} />

        <section className="ds-card" style={{ marginTop: 14, padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 10 }}>
            <h2 style={{ margin: 0 }}>보유종목 평가</h2>
            <div className={styles.controls}>
              <label className={styles.toggle}><input type="checkbox" checked={afterCostEnabled} onChange={(event) => {
                const checked = event.target.checked;
                setAfterCostEnabled(checked);
                saveAfterCostPreference(checked);
              }} /> 제세금 반영</label>
              <label className={styles.control}>국내 시세 <select className="ds-select" aria-label="국내 시세 기준" value={krSession} onChange={(event) => setKrSession(event.target.value)}><option value="UN">통합</option><option value="J">KRX</option><option value="NX">NXT</option></select></label>
              <span className={styles.control}>미국 세션 <strong>{usAuthority?.state === "open" || usAuthority?.state === "closed" ? ({daytime:"주간",premarket:"프리마켓",regular:"정규장",after:"애프터마켓"} as Record<string,string>)[effectiveUsSession] ?? "확인 중" : "확인 중"}</strong></span>
            </div>
          </div>
          <p className="ds-caption" data-testid="portfolio-return-basis">수익률 {afterCostEnabled ? `제세금 반영 · ${acceptedBatch ? `${unresolvedRows.length ? "일부 미확정 · " : ""}계산 ${calculatedAt}` : projectionBusy ? "계산 중" : projectionError ? "계산 실패" : "계산 대기"}` : "세전"}{acceptedBatch && projectionBusy ? <small role="status"> · 다시 계산 중</small> : null}</p>
          {projectionError ? <p role="alert" data-testid="portfolio-cost-error">평가 갱신 실패 <button type="button" className="ds-btn ds-btn--utility ds-btn--sm" disabled={projectionBusy} onClick={() => setPricingChangeSequence(current => current + 1)}>다시 계산</button></p> : null}
          {afterCostEnabled && unresolvedRows.length > 0 ? <div data-testid="portfolio-cost-unresolved" role="status">
            <strong>{unresolvedRows.length}종목 비용 미확정</strong>
            <ul>{unresolvedRows.map(row => <li key={projectionKey(row.holding.account_ref, row.holding.market, row.holding.symbol)}>{row.holding.name || row.holding.symbol} ({row.holding.symbol}) · {labelsRef.current.get(row.holding.account_ref) || row.holding.broker_label}: {row.reason}</li>)}</ul>
          </div> : null}
        <section className={styles.nativeCards} aria-label="통화별 전체 보유 합계">{nativeTotals.map(total=>{
          const scope=(field:Parameters<typeof metricScopeLabel>[1])=>metricScopeLabel(total,field,nativeValuations);
          const note=(text:string)=>text?<small> · {text}</small>:null;
          const afterCostReturn=acceptedBatch ? total.projected_after_cost_return_pct.value_pct : null;
          const net=afterCostReturn!=null?decimalSubtract(total.gross_profit_loss.amount,total.projected_liquidation_cost.amount):null;
          const cost=total.projected_liquidation_cost;
          const costExcluded=excludedAccounts(total,"projected_liquidation_cost",nativeValuations);
          return <article key={total.currency} className={`ds-card ${styles.nativeCard}`} data-testid={`portfolio-native-${total.currency}`}>
          <h3 style={{margin:0}}>{total.currency === "USD" ? "달러(USD)" : "원화(KRW)"} 전체 보유</h3>
          <dl className={styles.metrics}>
            <div><dt>매입가액</dt><dd>{nativeMetricDisplay(total.purchase_amount,total.currency).value}{note(scope("purchase_amount"))}</dd></div>
            <div><dt>평가액</dt><dd className={decimalDirection(total.gross_profit_loss.amount)}>{nativeMetricDisplay(total.evaluation_amount,total.currency).value}{note(scope("evaluation_amount"))}</dd></div>
            {afterCostEnabled?<div><dt>제세금</dt><dd>{acceptedBatch&&cost.amount!==null?decimalMoney(cost.amount,total.currency):acceptedBatch?"미확정":"계산 중"}{acceptedBatch&&cost.status!=="available"?note(`일부 미확정${cost.amount!==null&&costExcluded.length?` · ${costExcluded.join("·")} 제외`:""}`):null}</dd></div>:null}
            <div><dt>{afterCostEnabled?"제세금 반영 손익":"평가손익"}</dt><dd className={decimalDirection(afterCostEnabled?net:total.gross_profit_loss.amount)}>{decimalMoney(afterCostEnabled?net:total.gross_profit_loss.amount,total.currency)}{afterCostEnabled?(net!=null?note(scope("projected_liquidation_cost")):null):note(scope("gross_profit_loss"))}</dd></div>
            <div><dt>현금</dt><NativeCashValue cash={total.cash_amount} currency={total.currency} note={scope("cash_amount")} /></div>
            <div><dt>{afterCostEnabled?"제세금 반영 수익률":"수익률(세전)"}</dt><dd className={decimalDirection(afterCostEnabled?afterCostReturn:total.gross_return_pct.value_pct)}>{decimalPercent(afterCostEnabled?afterCostReturn:total.gross_return_pct.value_pct)}{afterCostEnabled?(afterCostReturn!=null?note(scope("projected_liquidation_cost")):null):(total.gross_return_pct.value_pct!=null?note(scope("gross_profit_loss")):null)}</dd></div>
          </dl><p className="ds-caption">{nativeTotalCoverageLabel(total, nativeValuations)} · {total.evaluation_amount.as_of ? formatKstTimestamp(total.evaluation_amount.as_of, { date: true }) : "—"}</p>
        </article>;})}</section>

          <div className={styles.tableWrap}>
            <table className={styles.table} role="table" data-testid="portfolio-holdings-table">
              <thead><tr role="row">{["증권사","종목","수량","평균매입가","현재가","매입가액","평가액",...(afterCostEnabled?["제세금","제세금 반영 손익","제세금 반영 수익률"]:["평가손익","수익률"])].map(label=><th role="columnheader" key={label}>{label}</th>)}</tr></thead>
              <tbody>{rows.map(row=>{
                const displayed=afterCostEnabled?row.projectedReturnPct:row.native.gross_return_pct.value_pct;
                const profitLoss=afterCostEnabled?row.netProfitLoss:row.native.gross_profit_loss.amount;
                const colors=portfolioHoldingColorClasses({quoteChange:row.quoteChange,serverDirection:row.dayChangeDirection,grossProfitLoss:row.native.gross_profit_loss.amount,displayedReturnPct:displayed});
                const accountLabel=labelsRef.current.get(row.holding.account_ref)||row.holding.broker_label;
                const fields=[
                  {label:"증권사",value:<span className={styles.accountName} title={accountLabel}>{accountLabel}</span>},
                  {label:"종목",value:<><strong>{row.holding.symbol}</strong><small>{row.holding.market === "us" ? "미국" : "국내"} · {row.holding.name||"이름 없음"}</small></>},
                  {label:"수량",value:decimalText(row.holding.quantity_decimal,6)},
                  {label:"평균매입가",value:decimalMoney(row.holding.average_price_decimal,row.holding.currency)},
                  {label:"현재가",value:<>{row.price == null ? "미확인" : decimalMoney(row.price,row.holding.currency)}{row.priceLabel?<small>{row.priceLabel}</small>:null}</>,color:colors.currentPrice},
                  {label:"매입가액",value:decimalMoney(row.native.purchase_amount.amount,row.holding.currency)},
                  {label:"평가액",value:row.native.evaluation_amount.amount == null ? "미확인" : decimalMoney(row.native.evaluation_amount.amount,row.holding.currency),color:colors.evaluation},
                  ...(afterCostEnabled?[{label:"제세금",value:<>{row.cost.amount??(row.cost.state==="pending"?"계산 중":row.cost.state==="partial"?"일부 미확정":"미확정")}{row.cost.amount&&row.cost.state==="partial"?<small>일부 미확정</small>:null}{row.cost.parts.length?<small>{row.cost.parts.join(" · ")}</small>:null}</>}]:[]),
                  {label:afterCostEnabled?"제세금 반영 손익":"평가손익",value:decimalMoney(profitLoss,row.holding.currency),color:afterCostEnabled?decimalDirection(profitLoss):colors.grossProfitLoss},
                  {label:afterCostEnabled?"제세금 반영 수익률":"수익률",value:<>{decimalPercent(displayed)}{afterCostEnabled&&displayed==null?<small>{row.reason}</small>:null}</>,color:colors.displayedReturn},
                ];
                return <tr role="row" key={`${row.holding.account_ref}:${row.holding.market}:${row.holding.symbol}`} data-testid="portfolio-holding-row">{fields.map(field=><td role="cell" key={field.label} className={field.color}><span aria-hidden="true" className={styles.mobileLabel}>{field.label}</span>{field.value}</td>)}</tr>;
              })}</tbody>
            </table>
          </div>
          {!pageBusy && data && rows.length === 0 ? <p className="ds-muted" data-testid="portfolio-empty">보유종목 없음</p> : null}
        </section>

        <section className="ds-card" style={{ marginTop: 14, padding: 16 }}>
          <div className="ds-row" style={{ justifyContent: "space-between", flexWrap: "wrap", gap: 10 }}>
            <h2 style={{ margin: 0 }}>계좌별 누적 수익률</h2>
            <select className={`ds-select ${styles.accountSelect}`} aria-label="수익률 계좌" value={selectedAccount} onChange={(event) => {
              userSelectedAccount.current = event.target.value;
              setSelectedAccount(event.target.value);
            }}>
              {selectedAccount && !accountOptions.some(item => item.account_ref === selectedAccount) ? <option value={selectedAccount}>{selectedAccount === userSelectedAccount.current ? "선택한 계좌 · 현재 수신 없음" : "보유 계좌 · 수익률 기록 없음"}</option> : null}
              {accountOptions.map(item=><option key={item.account_ref} value={item.account_ref}>{labelsRef.current.get(item.account_ref)||item.broker_label}</option>)}
            </select>
          </div>
          {twrValuation ? <div className="ds-row" style={{ gap: 8, marginTop: 10, flexWrap: "wrap" }}><span className={`ds-badge ${twrValuation.return_adjustment === "adjusted" ? "ds-badge--solid" : "ds-badge--muted"}`}>{twrValuation.return_adjustment === "adjusted" ? "입출금 반영" : "입출금 미반영"}</span></div> : null}
          <TwrChart points={activeTWR?.points ?? []} readFailed={data?.twr_status === "read_failed"} />
        </section>
      </div>
    </BoardShell>
  );
}
