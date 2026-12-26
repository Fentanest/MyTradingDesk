"use client";

/**
 * 비주식 상품(ETF·ETN) 정보 카드 — 국장·미장 **공용 1개 컴포넌트**.
 *
 * 서버 응답은 이미 G1(`"0"`/`"0.00"` 유효값, `""`/누락 `—`)을 구분해 준다.
 * 이 컴포넌트는 그 값을 숫자·짧은 한국어로만 그린다. TR ID·영문 코드·HTTP
 * 코드는 화면에 내보내지 않는다.
 *
 * 수동 새로고침은 r2 계약이다:
 *  - 종목 키가 바뀌면 진행 중 요청을 즉시 abort 하고 로컬 상태를 초기화한다
 *    (이전 종목의 늦은 응답이 새 종목 화면을 덮는 경합 차단).
 *  - 같은 종목 갱신 중에는 기존 값과 안내 문구를 지우거나 `"확인 중"`으로
 *    덮지 않는다. 버튼만 `갱신 중`으로 비활성화한다.
 *  - 실패해도 기존 값을 유지하고 옆에 `갱신 실패 · 마지막 조회 HH:MM:SS`만
 *    보조로 남긴다.
 */

import { useEffect, useState } from "react";
import { getDeskProductInfo, type DeskProductInfo } from "@/lib/api/product-info";

/**
 * 비주식 상품(ETF·ETN 등)인가 — 주식 전용 재무·개요 섹션을 숨길지 판단한다.
 * `productInfo` 가 없거나 `productType === "stock"` 이면 주식 화면 그대로다.
 * 판정 단일 원천은 순수 TS 모듈(`@/lib/desk-product`)이며, 무접촉
 * `DeskFeaturePanels.tsx` import 호환을 위해 여기서 re-export 한다.
 */
export { isNonStockProductInfo } from "@/lib/desk-product";

export type DeskProductInfoLoader = (
  current: DeskProductInfo,
  signal: AbortSignal,
) => Promise<DeskProductInfo>;

/**
 * React 밖에서도 검증 가능한 새로고침 상태기. 화면은 getter 만 읽는다.
 * `sync` 는 종목/응답 갱신, `refresh` 는 수동 갱신 1회, `dispose` 는 unmount.
 */
export class DeskProductInfoRefreshController {
  private key: string;
  private displayValue: DeskProductInfo;
  private controller: AbortController | null = null;
  private localUpdate = false;
  refreshing = false;
  error = false;

  constructor(
    initial: DeskProductInfo,
    private readonly load: DeskProductInfoLoader,
    private readonly notify: () => void,
    private onUpdate?: (next: DeskProductInfo) => void,
  ) {
    this.key = `${initial.market}:${initial.symbol}`;
    this.displayValue = initial;
  }

  setOnUpdate(onUpdate?: (next: DeskProductInfo) => void): void {
    this.onUpdate = onUpdate;
  }

  get display(): DeskProductInfo {
    return this.displayValue;
  }

  get hasLocalUpdate(): boolean {
    return this.localUpdate;
  }

  /** 현재 컨트롤러가 이 종목을 소유하는가 — 전환 첫 프레임 누출 방지. */
  isCurrent(info: DeskProductInfo): boolean {
    return `${info.market}:${info.symbol}` === this.key;
  }

  /** 부모 응답이 도착했을 때 호출. 키가 바뀌면 진행 중 요청을 취소한다. */
  sync(info: DeskProductInfo): void {
    const key = `${info.market}:${info.symbol}`;
    if (key !== this.key) {
      this.key = key;
      this.controller?.abort();
      this.controller = null;
      this.displayValue = info;
      this.localUpdate = false;
      this.refreshing = false;
      this.error = false;
      return;
    }
    this.displayValue = info;
    this.localUpdate = false;
  }

  async refresh(): Promise<void> {
    if (this.controller) return;
    const key = this.key;
    const controller = new AbortController();
    this.controller = controller;
    this.refreshing = true;
    this.error = false;
    this.notify();
    try {
      const next = await this.load(this.displayValue, controller.signal);
      if (this.controller !== controller || key !== this.key) return;
      this.displayValue = next;
      this.localUpdate = true;
      this.refreshing = false;
      this.onUpdate?.(next);
    } catch {
      // 취소·종목 전환은 실패 표시가 아니다.
      if (this.controller !== controller || key !== this.key || controller.signal.aborted) return;
      this.refreshing = false;
      this.error = true;
    } finally {
      if (this.controller === controller) {
        this.controller = null;
        this.notify();
      }
    }
  }

  dispose(): void {
    this.controller?.abort();
    this.controller = null;
  }
}

export function formatFetchedAt(value: string, market: "kr" | "us"): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  // Zone is explicit: the desk must not inherit the container/browser TZ.
  return new Intl.DateTimeFormat("en-GB", {
    timeZone: market === "us" ? "America/New_York" : "Asia/Seoul",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  }).format(date);
}

export function DeskProductInfoSection({
  info,
  onUpdated,
}: {
  info: DeskProductInfo;
  onUpdated?: (next: DeskProductInfo) => void;
}) {
  const [, forceRender] = useState(0);
  const [controller] = useState(
    () =>
      new DeskProductInfoRefreshController(
        info,
        (current, signal) => getDeskProductInfo(current.market, current.symbol, { productType: current.productType, refresh: true, signal }),
        () => forceRender((value) => value + 1),
      ),
  );

  useEffect(() => {
    controller.setOnUpdate(onUpdated);
  }, [controller, onUpdated]);

  useEffect(() => {
    controller.sync(info);
  }, [controller, info]);

  useEffect(() => () => controller.dispose(), [controller]);

  // A→B 전환 첫 프레임은 이전 종목 display 를 그리지 않는다. effect 는 이후
  // abort·동기화만 맡고, 렌더 값 선택은 isCurrent 로 한다.
  const current = controller.isCurrent(info);
  const display = current && controller.hasLocalUpdate ? controller.display : info;
  const refreshing = current && controller.refreshing;
  const refreshFailed = current && controller.error;

  return <DeskProductInfoSectionView
    info={display}
    refreshing={refreshing}
    refreshFailed={refreshFailed}
    onRefresh={() => {
      if (!controller.isCurrent(info)) controller.sync(info);
      void controller.refresh();
    }}
  />;
}

export function DeskProductInfoSectionView({
  info,
  refreshing,
  refreshFailed,
  onRefresh,
}: {
  info: DeskProductInfo;
  refreshing: boolean;
  refreshFailed: boolean;
  onRefresh?: () => void;
}) {
  const fetchedAt = formatFetchedAt(info.fetchedAt, info.market);
  const snapshot = info.snapshotNature === "rest_snapshot";
  return (
    <div className="ds-stack">
      {/* ① 상품 요약 — 배지·출처·조회 시각·수동 새로고침·핵심 지표 */}
      <div className="ds-card ds-stack">
        <div className="ds-row" style={{ flexWrap: "wrap" }}>
          <span className="ds-badge">{info.productLabel}</span>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{info.sourceLabel}</span>
          {fetchedAt && (
            <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
              {fetchedAt} 조회{snapshot ? " (스냅샷)" : ""}
            </span>
          )}
          <div className="ds-topbar-spacer" />
          {snapshot && onRefresh && (
            <button
              type="button"
              className="ds-btn ds-btn--sm ds-btn--utility"
              disabled={refreshing}
              onClick={onRefresh}
            >
              {refreshing ? "갱신 중" : "새로고침"}
            </button>
          )}
          {refreshFailed && (
            <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
              갱신 실패 · 마지막 조회 {fetchedAt || "—"}
            </span>
          )}
        </div>
        {info.facts.length > 0 ? (
          <div className="ds-grid-4">
            {info.facts.map((fact) => (
              <div key={fact.key} className="ds-stat">
                <span className="ds-stat-label">{fact.label}</span>
                <span className="ds-data-lg" style={{ fontWeight: 700 }}>{fact.value}</span>
                {fact.note && (
                  <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{fact.note}</span>
                )}
              </div>
            ))}
          </div>
        ) : (
          <div className="ds-ob-note">표시할 상품 정보가 아직 없습니다.</div>
        )}
      </div>

      {/* ② 구성종목 — 제공되는 상품만 표, 그 밖에는 짧은 한국어 안내 */}
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>구성종목</span>
          {info.components.status === "available" && (
            <span className="ds-badge ds-badge--muted">{info.components.items.length}건</span>
          )}
        </div>
        {info.components.status === "available" ? (
          <div className="ds-table-tall">
            <table className="ds-table">
              <thead>
                <tr>
                  <th>종목명</th>
                  <th style={{ width: 92 }}>코드</th>
                  <th className="ds-t-right" style={{ width: 72 }}>비중</th>
                  <th className="ds-t-right" style={{ width: 96 }}>현재가</th>
                  <th className="ds-t-right" style={{ width: 108 }}>평가금액</th>
                </tr>
              </thead>
              <tbody>
                {info.components.items.map((item, index) => (
                  <tr key={`${item.code}-${index}`}>
                    <td style={{ whiteSpace: "normal" }}>{item.name || "—"}</td>
                    <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{item.code || "—"}</td>
                    <td className="ds-t-right">{item.weightPct ? `${item.weightPct}%` : "—"}</td>
                    <td className="ds-t-right">{item.price || "—"}</td>
                    <td className="ds-t-right">{item.evalAmount || "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="ds-ob-note">
            {info.components.note
              ?? (info.components.status === "empty"
                ? "구성종목이 없습니다"
                : info.components.status === "unsupported"
                  ? "이 상품은 구성종목 정보를 제공하지 않습니다"
                  : "구성종목을 불러오지 못했습니다")}
          </div>
        )}
      </div>

      {/* ③ 미지원 안내 — 미지원 항목이 있을 때만 카드를 연다 */}
      {(info.unsupportedFields.length > 0 || info.supportStatus === "unsupported" || info.notice) && (
        <div className="ds-card ds-stack">
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>미지원 정보</span>
          {info.notice && <div className="ds-ob-note">{info.notice}</div>}
          {info.unsupportedFields.length > 0 && (
            <div className="ds-table-scroll">
              <table className="ds-table">
                <thead><tr><th>항목</th><th>사유</th></tr></thead>
                <tbody>
                  {info.unsupportedFields.map((field) => (
                    <tr key={field.key}>
                      <td>{field.label}</td>
                      <td className="ds-data-md" style={{ color: "var(--ds-ink-secondary)" }}>{field.reason}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
