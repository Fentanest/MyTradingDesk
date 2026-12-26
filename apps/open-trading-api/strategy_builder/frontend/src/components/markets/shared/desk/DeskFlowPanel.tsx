"use client";

/**
 * 수급 패널 — 실제 `DomesticInvestorFlowCard` 구성을 따른다.
 *
 *   ① 투자자 12구분 **꺾은선**(가로축 = 날짜, 최근 일수 필터) + 0 기준선
 *   ② 외국계 시간흐름(HTS 0433 대응)
 *   ③ 장중 기관 잠정 집계 **표** + 오늘 장중 잠정 수량 흐름 **꺾은선**
 *      (당일 시간별(차수별) 외국인·기관계 수급 — 실 카드 대응)
 *   ④ 회원사 합산 현재치 / ⑤ 매수·매도 상위 **회원사** / ⑥ 전체 데이터 **표**
 *
 * 종전 막대 버전은 날짜가 좌측에 쏠리고 값이 안 붙어 읽히지 않았다. 계열이
 * 12개라 색만으로는 구분이 어려우므로 **범례 클릭으로 개별 토글**을 둔다.
 * 색은 `CATEGORICAL_PALETTE` — 방향색(up/down)이나 장식용 스티커와 분리된
 * "계열 구분" 전용 램프다.
 */

import { DeskInvestorRest } from "./DeskInvestorRest";
import { formatYmdDash } from "@/lib/markets/shared/desk-format";
import { useMemo, useState } from "react";
import {
  categoricalColor,
  type ThemeName,
} from "@/generated/frontend-shared/design/tokens";
import type { DeskFlow, MarketPresentation } from "./types";
import { deskDirClass } from "./DeskPanels";
import { DeskResizable } from "./DeskResizable";
import { DeskSeriesChart } from "./DeskSeriesChart";
import { ChartTooltip, chartX, useChartTooltip } from "./useChartTooltip";
import { DESK_SLOT_PENDING, DeskEmptyCard, DeskEmptyNote, deskUserReason, type DeskSlotStatus } from "./DeskEmptyState";

/**
 * 섹션 하나가 비었을 때의 상태. 도메인 자체는 라이브(live)인데 그 섹션만
 * 응답에 없는 경우가 대부분이라, 그때는 "불러오는 중"이 아니라 "응답에 없음"
 * 으로 적어야 정직하다.
 */
function missingSection(status: DeskSlotStatus): DeskSlotStatus {
  return status.phase === "live"
    ? { phase: "unsupported", reason: status.reason ?? "이 응답에 해당 섹션이 없습니다" }
    : status;
}

export function DeskFlowPanel({
  data, theme, presentation, code, session, symbolExchange, defaultMarket, status = DESK_SLOT_PENDING, storagePrefix, resizable = true,
}: {
  /**
   * **Partial** 이다 — 수급은 섹션별로 소스가 갈리고(일별 이력 / 회원사 /
   * 0433 / 0442 / 0403), 응답에 없는 섹션은 목업으로 메우지 않고
   * 그 자리에 사유를 남긴다.
   */
  data: Partial<DeskFlow>;
  code?: string;
  session?: string;
  /** 현재 종목의 실제 시장/거래소 정보 — 종목수급 REST의 market 선택에 사용한다. */
  symbolExchange?: string | null;
  defaultMarket?: string | null;
  theme: ThemeName;
  presentation: MarketPresentation;
  status?: DeskSlotStatus;
  /**
   * 리사이즈 높이 저장 키 네임스페이스 — 신 데스크(DeskPage)만 시장별
   * 프리픽스를 넘기고, 구 사용처는 무인자(기존 키 유지). 마이그레이션 없음.
   */
  storagePrefix?: string;
  /** 모바일 데스크는 바깥 단일 스크롤만 사용하므로 내부 높이 조절을 끈다. */
  resizable?: boolean;
}) {
  // 기본은 상위 3개(개인/외국인/기관계)만 — 12개를 한꺼번에 그리면 실타래가 된다.
  const [visible, setVisible] = useState<Set<number>>(() => new Set([0, 1, 2]));
  const toggle = (i: number) =>
    setVisible((prev) => {
      const next = new Set(prev);
      if (next.has(i)) next.delete(i);
      else next.add(i);
      return next;
    });

  // 표는 최신이 위, 차트는 시간순이라 뒤집어 쓴다.
  const rows = useMemo(() => data.rows ?? [], [data.rows]);
  const columns = useMemo(() => data.columns ?? [], [data.columns]);
  const chronological = useMemo(() => [...rows].reverse(), [rows]);
  const foreignIntradayGap: DeskSlotStatus =
    data.foreignIntradayStatus === "unsupported"
      ? { phase: "unsupported", reason: "자료를 제공하지 않습니다" }
      : data.foreignIntradayStatus === "unavailable"
        ? { phase: "failed", reason: "자료를 일시적으로 사용할 수 없습니다" }
        : missingSection(status);

  // ── 최근 일수 필터(그래프 전용 — 아래 전체 데이터 표에는 적용하지 않는다) ──
  // 기본 30일(사용자 지정): 최근 한 달 수급 반전을 일 단위로 읽는 보폭.
  // 727일 전체는 하루가 뷰박스 1000 기준 1.4px 로 눌려 안 읽힌다.
  // UX 는 차트 봉수 입력(DeskChartPanel)과 동일 — Enter/blur 확정, 비우면 전체.
  const DEFAULT_DAYS = 30;
  const [daysInput, setDaysInput] = useState(String(DEFAULT_DAYS));
  const [days, setDays] = useState<number | null>(DEFAULT_DAYS);
  const commitDays = () => {
    const n = Math.floor(Number(daysInput));
    if (daysInput.trim() === "" || !Number.isFinite(n) || n < 2) {
      // 빈 값·비정상 값은 "전체 보기"로 — 1일 이하는 선이 성립하지 않는다.
      setDays(null);
      setDaysInput("");
      return;
    }
    setDays(n);
    setDaysInput(String(n));
  };
  const shownRows = useMemo(
    () => (days ? chronological.slice(-days) : chronological),
    [chronological, days],
  );

  const shown = columns.map((_, i) => i).filter((i) => visible.has(i));
  /** 일별 순매수 시계열이 실제로 있는가 — ①과 ⑥이 이 판정을 공유한다. */
  const hasSeries = columns.length > 0 && rows.length > 0;
  const gap = missingSection(status);
  const marketInvestorHasData = !!(data.marketInvestorToday?.rows.length || data.marketInvestorIntradaySeries);
  const marketInvestorReason = data.marketInvestorUnavailableReason;
  let marketInvestorStatus: DeskSlotStatus | undefined;
  if (marketInvestorReason === "시장 미확인") {
    marketInvestorStatus = { phase: "unsupported", reason: marketInvestorReason };
  } else if (marketInvestorReason) {
    marketInvestorStatus = { phase: "failed", reason: "잠시 후 다시 시도해 주세요." };
  } else if (data.marketInvestorSeriesEmpty && !marketInvestorHasData) {
    marketInvestorStatus = { phase: "empty" };
  }
  const unit = data.unit ?? "―";

  // ── 좌/우 이중 y축 ────────────────────────────────────────────────────
  // 개인/외국인/기관계는 값이 커서, 증권/투신/사모펀드 같은 세부 기관 계열을
  // 같은 축에 얹으면 세부 선이 0선에 눌려 1자가 된다(사용자 제보). 주체
  // 3계열은 좌축, 나머지 세부 계열은 우축 스케일로 그린다. 컬럼 **라벨**로
  // 판정하므로 목업/라이브 순서가 달라도 동일하게 동작한다.
  // 두 축 모두 0 을 중앙에 둔 대칭(±peak)이라 0선·눈금선의 픽셀 위치가
  // 완전히 일치한다 — 축이 둘이어도 그리드는 하나로 정합된다.
  const PRIMARY_AXIS_LABELS = ["개인", "외국인", "기관계", "기관"];
  const isRightAxis = (ci: number) =>
    !PRIMARY_AXIS_LABELS.includes((columns[ci] ?? "").trim());
  const peakOf = (cols: number[]) =>
    Math.max(...shownRows.flatMap((r) => cols.flatMap((i) => r.values[i] == null ? [] : [Math.abs(r.values[i]!)])), 1);
  const leftPeak = peakOf(shown.filter((i) => !isRightAxis(i)));
  const rightPeak = peakOf(shown.filter((i) => isRightAxis(i)));
  const hasLeft = shown.some((i) => !isRightAxis(i));
  const hasRight = shown.some((i) => isRightAxis(i));

  // 수백 거래일을 그리므로 점은 찍지 않는다 — 점이 선을 완전히 덮는다.
  // viewBox 가로를 크게 잡아 조밀한 구간도 뭉개지지 않게 한다.
  const W = 1000, H = 240, ZERO = H / 2;
  const x = (i: number) => chartX(i, shownRows.length, W);
  const y = (v: number, rightAxis: boolean) =>
    ZERO - (v / (rightAxis ? rightPeak : leftPeak)) * (ZERO - 6);
  const { tip, containerWidth, onPointerDown, onPointerMove, onLeave } = useChartTooltip(shownRows.length);

  // y축 눈금 — 값 없이 선만 있으면 "얼마나 큰 순매수인지"를 읽을 수 없다.
  // 0 을 가운데 두고 ±peak 를 반씩 나눈다. 눈금 **위치**는 두 축 공통 분율
  // 5단계로 잡고, 라벨만 각 축의 peak 를 곱해 쓴다(위치 공유 = 그리드 하나).
  const TICK_FRACS = [1, 0.5, 0, -0.5, -1];
  const tickY = (f: number) => ZERO - f * (ZERO - 6);

  // x축 월 경계 — 날짜가 바뀌는 지점(MM 이 달라지는 첫 인덱스)에 세로
  // 보조선을 긋는다(라벨은 아래 labelIdx 날짜 라벨이 담당).
  // date 는 "YYYY-MM-DD"(정식) 또는 "MM-DD"(구 목업) 둘 다 올 수 있다 —
  // 연도를 잘라낸 키가 해마다 충돌해 React 중복 key 를 만들던 원인이라
  // 데이터는 전체 날짜를 유지하고 표시만 여기서 자른다.
  const monthMarks = useMemo(() => {
    const out: { index: number; label: string }[] = [];
    let prev = "";
    shownRows.forEach((r, i) => {
      const d = String(r.date);
      const mm = d.length >= 10 ? d.slice(5, 7) : d.slice(0, 2);
      if (mm !== prev) {
        prev = mm;
        out.push({ index: i, label: `${Number(mm)}월` });
      }
    });
    return out;
  }, [shownRows]);

  // x축 날짜 라벨 — DeskSeriesChart 와 같은 방식으로 통일: 최신 점(맨 오른쪽)을
  // 앵커로 **일정한 보폭**으로 역방향 선별한다. 균등 분할(round(k/6·n))은
  // 간격이 2,2,1,2… 로 들쭉날쭉해지고, 종전 "N월" 라벨만으로는 727거래일에서
  // 정확한 날짜를 짚을 수 없었다(사용자 제보).
  const labelIdx = useMemo(() => {
    if (shownRows.length <= 8) return shownRows.map((_, i) => i);
    const stride = Math.ceil(shownRows.length / 6);
    const out: number[] = [];
    for (let i = shownRows.length - 1; i >= 0; i -= stride) out.unshift(i);
    return out;
  }, [shownRows]);

  return (
    <div className="ds-stack" style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      {/* ① 꺾은선 — 일별 순매수 이력이 없으면 빈 축(±1)을 그리지 않는다 */}
      {!hasSeries ? (
        <DeskEmptyCard title="투자자별 순매수 추이" subject="일별 순매수 이력" status={gap} rows={5} />
      ) : (
      <div className="ds-card ds-stack">
        <div className="ds-row" style={{ flexWrap: "wrap" }}>
          <span className="ds-prose-title">투자자별 순매수 추이</span>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
            {unit} · 0선 위 순매수 / 아래 순매도 · 범례를 눌러 계열을 켜고 끈다 · 세부 계열(점선)은 우축 스케일
          </span>
          {/* 최근 N일만 그래프에 표시 — 표(전체 데이터)는 항상 전체 유지 */}
          <label className="ds-row" style={{ marginLeft: "auto", whiteSpace: "nowrap" }}>조회 기간:
          <input
            className="ds-input"
            type="number"
            min={2}
            value={daysInput}
            onChange={(e) => setDaysInput(e.target.value)}
            onBlur={commitDays}
            onKeyDown={(e) => { if (e.key === "Enter") e.currentTarget.blur(); }}
            placeholder="일수"
            aria-label="최근 N일만 그래프에 표시"
            title="최근 N일만 그래프에 표시 — Enter 적용, 비우면 전체"
            style={{ width: 72, padding: "3px 8px", fontSize: 12 }}
          /> 거래일</label>
        </div>

        <div className="ds-row" style={{ flexWrap: "wrap", gap: 6 }}>
          {columns.map((c, i) => (
            <button
              key={c}
              onClick={() => toggle(i)}
              className="ds-legend-chip"
              style={{ opacity: visible.has(i) ? 1 : 0.35 }}
            >
              {/* 우축 계열은 스와치도 점선 — 플롯의 점선과 1:1 대응 */}
              {isRightAxis(i) ? (
                <span style={{ width: 10, height: 0, borderTop: `2px dashed ${categoricalColor(theme, i)}` }} />
              ) : (
                <span style={{ width: 10, height: 2, background: categoricalColor(theme, i) }} />
              )}
              {c}
            </button>
          ))}
        </div>

        {/* y축 라벨 열 + 플롯 열(+우축 라벨 열). 마우스 핸들러는 **플롯 셀에만**
            건다 — 그리드 전체에 걸면 라벨 열 폭만큼 커서가 오른쪽으로 밀린다.
            우축 계열이 켜져 있을 때만 우측 72px 열을 추가한다(primitives.css
            의 2열 그리드를 인라인으로만 확장 — 기본 상태 레이아웃 불변). */}
        <div
          className="ds-fin-chart"
          style={hasRight ? { gridTemplateColumns: "72px minmax(0, 1fr) 72px" } : undefined}
        >
          <div className="ds-fin-axis" style={{ height: 260 }}>
            {/* ±반값 눈금은 |값|을 반올림하고 부호를 따로 붙인다 —
                Math.round(-93.5)=-93 이라 +94/-93 처럼 비대칭이 보이는 것 방지 */}
            {hasLeft && TICK_FRACS.map((f) => (
              <span key={f} className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                {f > 0 ? "+" : f < 0 ? "-" : ""}{Math.round(Math.abs(leftPeak * f)).toLocaleString("ko-KR")}
              </span>
            ))}
          </div>

          <div style={{ position: "relative", touchAction: "pan-y" }} onPointerDown={onPointerDown} onPointerMove={onPointerMove} onPointerLeave={onLeave}>
          {tip && shownRows[tip.index] && (
            <div className="ds-chart-cursor"
                 style={{ left: `${(x(tip.index) / W) * 100}%`, height: 260 }} />
          )}
          <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none"
               style={{ width: "100%", height: 260, display: "block" }}>
            {/* 월 경계 보조선 */}
            {monthMarks.map((m) => (
              <line key={m.index} x1={x(m.index)} x2={x(m.index)} y1="0" y2={H}
                    stroke="var(--ds-hairline)" strokeWidth="1" vectorEffect="non-scaling-stroke" />
            ))}
            {/* y축 눈금선 — 좌/우 축의 눈금 분율이 같아 눈금선은 한 벌이다 */}
            {TICK_FRACS.filter((f) => f !== 0).map((f) => (
              <line key={f} x1="0" x2={W} y1={tickY(f)} y2={tickY(f)}
                    stroke="var(--ds-hairline)" strokeWidth="1" vectorEffect="non-scaling-stroke" />
            ))}
            <line x1="0" x2={W} y1={ZERO} y2={ZERO}
                  stroke="var(--ds-hairline-strong)" strokeWidth="1" vectorEffect="non-scaling-stroke" />
            {shown.map((ci) => {
              const rightAxis = isRightAxis(ci);
              return (
                <path
                  key={ci}
                  d={shownRows.map((r, i) => r.values[ci] == null ? "" :
                    `${i === 0 || shownRows[i - 1].values[ci] == null ? "M" : "L"}${x(i)},${y(r.values[ci]!, rightAxis)}`).join(" ")}
                  fill="none"
                  stroke={categoricalColor(theme, ci)}
                  strokeWidth="1.6"
                  strokeDasharray={rightAxis ? "5 4" : undefined}
                  vectorEffect="non-scaling-stroke"
                />
              );
            })}
            {/* 마지막 값만 점을 찍는다 — 전 구간에 찍으면 선이 안 보인다 */}
            {shownRows.length > 0 && shown.map((ci) => {
              const li = shownRows.length - 1;
              const value = shownRows[li].values[ci];
              if (value == null) return null;
              return (
                <circle key={ci} cx={x(li)} cy={y(value, isRightAxis(ci))} r="3"
                        fill={categoricalColor(theme, ci)} vectorEffect="non-scaling-stroke" />
              );
            })}
          </svg>

          {/* 날짜축 — 데이터 포인트 위치에 맞춰 균등 배치(좌측 쏠림 제거).
              tip.index 는 일수 확정으로 shownRows 가 줄어든 직후 범위를 벗어날
              수 있어(마우스가 플롯 위에 머문 채 키보드 확정) 행 존재를 함께 본다. */}
          <ChartTooltip tip={tip} width={containerWidth}>
            {tip && shownRows[tip.index] && (
              <>
                <div className="ds-tip-head">{shownRows[tip.index].date}</div>
                {shown.map((ci) => (
                  <div key={ci} className="ds-tip-row">
                    <span className="ds-row" style={{ gap: 5 }}>
                      {isRightAxis(ci) ? (
                        <span style={{ width: 10, height: 0, borderTop: `2px dashed ${categoricalColor(theme, ci)}` }} />
                      ) : (
                        <span style={{ width: 10, height: 2, background: categoricalColor(theme, ci) }} />
                      )}
                      {columns[ci]}
                      {/* 값은 원값 그대로 — 축 소속만 헷갈리지 않게 부기 */}
                      {isRightAxis(ci) && (
                        <span style={{ fontSize: 10, color: "var(--ds-ink-muted)" }}>(우축)</span>
                      )}
                    </span>
                    <strong className={shownRows[tip.index].values[ci] == null ? "" : deskDirClass(shownRows[tip.index].values[ci]!)}
                            title={deskUserReason(shownRows[tip.index].unavailableReasons?.[ci] ?? undefined) || undefined}>
                      {shownRows[tip.index].values[ci] == null ? "미제공" :
                        `${shownRows[tip.index].values[ci]! > 0 ? "+" : ""}${shownRows[tip.index].values[ci]!.toLocaleString("ko-KR")}`}
                    </strong>
                  </div>
                ))}
              </>
            )}
          </ChartTooltip>

          {/* 날짜 라벨 — 최신 점 앵커 + 일정 보폭(labelIdx). 월 경계 세로선은
              보조 그리드로 남긴다. */}
          <div className="ds-flow-axis">
            {labelIdx.map((i) => (
              <span key={i} className="ds-data-sm"
                    style={{ left: `${(x(i) / W) * 100}%`, color: "var(--ds-ink-muted)" }}>
                {shownRows[i]?.date}
              </span>
            ))}
          </div>
          <div className="ds-row ds-data-sm" style={{ justifyContent: "space-between", color: "var(--ds-ink-muted)", marginTop: 18 }}>
            <span>
              {hasLeft && <>좌축 ±{Math.round(leftPeak).toLocaleString("ko-KR")}</>}
              {hasLeft && hasRight && " · "}
              {hasRight && <>우축 ±{Math.round(rightPeak).toLocaleString("ko-KR")}</>}
              {(hasLeft || hasRight) && <> {unit}</>}
            </span>
            <span>
              {days && shownRows.length < chronological.length
                ? `최근 ${shownRows.length.toLocaleString("ko-KR")} / 전체 ${chronological.length.toLocaleString("ko-KR")} 거래일`
                : `${chronological.length.toLocaleString("ko-KR")} 거래일`}
            </span>
          </div>
          </div>

          {/* 우축 눈금 열 — 세부 계열이 하나라도 켜져 있을 때만. 좌축(faint)과
              구분되도록 muted 잉크, 정렬은 플롯 쪽(왼쪽 붙임). */}
          {hasRight && (
            <div className="ds-fin-axis" style={{ height: 260, textAlign: "left" }}>
              {TICK_FRACS.map((f) => (
                <span key={f} className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                  {f > 0 ? "+" : f < 0 ? "-" : ""}{Math.round(Math.abs(rightPeak * f)).toLocaleString("ko-KR")}
                </span>
              ))}
            </div>
          )}
        </div>
      </div>
      )}

      {/* ② 외국계 시간흐름 — HTS [0433] 대응 장중 순매수 수량 흐름 */}
      {!data.foreignIntraday || data.foreignIntraday.length === 0 ? (
        <DeskEmptyCard title="외국계 시간대별 순매수 추이 (잠정)" subject="외국계 순매수 추이" status={foreignIntradayGap} rows={3} />
      ) : (
      <div className="ds-card ds-stack">
        <div className="ds-row" style={{ flexWrap: "wrap" }}>
          <span className="ds-prose-title">외국계 시간대별 순매수 추이 (잠정)</span>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
            장중 순매수 수량 · 잠정치
          </span>
        </div>
        <ForeignIntradayChart points={data.foreignIntraday} presentation={presentation} />
      </div>
      )}

      {/* ③ 장중 기관 잠정 집계 */}
      {!data.institutionEstimate ? (
        <DeskEmptyCard title="장중 기관 잠정 집계" subject="장중 기관 잠정 집계" status={gap} rows={3} />
      ) : (
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)", flexWrap: "wrap" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>장중 기관 잠정 집계</span>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
            {formatYmdDash(data.institutionEstimate.asOf, "")} 기준 · 장중 가집계이며 기관계에 투자신탁·사모펀드·기금이 합산된다
          </span>
        </div>
        <div className="ds-table-scroll">
          <table className="ds-table">
            <thead>
              <tr>
                <th>시각</th>
                {/* 공식 종목별 외인기관 잠정 집계가집계 시트 B14: 추정(주). 수치는 환산하지 않는다. */}
                {data.institutionEstimate.columns.map((c) => <th key={c} className="ds-t-right">{c}(주)</th>)}
              </tr>
            </thead>
            <tbody>
              {data.institutionEstimate.slots.map((slot) => (
                <tr key={slot.t}>
                  <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{slot.t}</td>
                  {slot.values.map((v, i) => (
                    <td key={i} className={`ds-t-right ${v == null ? "" : deskDirClass(v)}`} style={{ fontWeight: 600 }}>
                      {v == null ? "—" : `${v > 0 ? "+" : ""}${v.toLocaleString("ko-KR")}`}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
      )}

      {/* ③-1 오늘 장중 잠정 수량 흐름 — 실제 카드의 "당일 시간별(차수별)
          기관·외국인 수급" 꺾은선. 위 0442 표와 같은 소스(intraday_estimate
          slots)지만, 표는 최신이 위·차트는 시간순이라 계약을 나눠 받는다.
          실 카드와 동일하게 슬롯 2개 이상일 때만 그린다(1점은 선이 아니다). */}
      {data.institutionIntraday && data.institutionIntraday.slots.length > 1 && (
        <div className="ds-card ds-stack">
          <div className="ds-row" style={{ flexWrap: "wrap" }}>
            <span className="ds-prose-title">오늘 장중 잠정 수량 흐름</span>
            <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
              장중 차수별 가집계 · 외국인·기관 집계 시각은 장 운영에 따라 다름. · 확정 아님
            </span>
          </div>
          <InstitutionIntradayChart
            slots={data.institutionIntraday.slots}
            columns={columns}
            theme={theme}
            presentation={presentation}
          />
        </div>
      )}

      {marketInvestorStatus && (
        <DeskEmptyCard
          title="오늘 시장 전체 투자자별 누적" subject="시장 투자자" status={marketInvestorStatus}
          badge={marketInvestorStatus.phase === "empty" ? "자료 없음" : undefined} rows={3}
        />
      )}
      {presentation.id === "kr" && code && session && <DeskInvestorRest code={code} session={session} symbolExchange={symbolExchange} defaultMarket={defaultMarket} theme={theme} active={status.phase !== "idle"} />}

      {/* ③-2 오늘 시장 전체 투자자별 누적 — 종목 단위 장중 세부 기관 분류는
          거래소가 발표하지 않으므로(위 차트가 외국인/기관계뿐인 이유),
          기관별 세분화는 한투 0403 시장 전체 축의 시간대별 곡선과 현재 누적으로 보여준다. */}
      {!marketInvestorStatus && marketInvestorHasData && (
        <div className="ds-card ds-stack">
          <div className="ds-row" style={{ flexWrap: "wrap" }}>
            <span className="ds-prose-title">오늘 시장 전체 투자자별 누적</span>
            {data.marketInvestorToday && (
              <>
                <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                  {data.marketInvestorToday.note}
                </span>
                <div className="ds-topbar-spacer" />
                <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                  조회 {data.marketInvestorToday.asOf}
                </span>
              </>
            )}
          </div>

          {data.marketInvestorSeriesEmpty && (
            <DeskEmptyNote subject="시장 투자자 시간대별" status={{ phase: "empty" }} align="left" />
          )}
          {/* 곡선의 시각과 안내는 누적 스냅샷의 시각과 별도로 표시한다. */}
          {data.marketInvestorIntradaySeries && (
            <div className="ds-row" style={{ flexWrap: "wrap" }}>
              {data.marketInvestorIntradaySeries.note && (
                <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                  시간대별 곡선: {data.marketInvestorIntradaySeries.note}
                </span>
              )}
              <div className="ds-topbar-spacer" />
              <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                갱신 {data.marketInvestorIntradaySeries.asOf}
              </span>
            </div>
          )}

          {/* 시간대별 곡선 — DeskSeriesChart 재사용(periods=HH:MM, 0선).
              차트 ① 주체 3계열(개인/외국인/기관계), 차트 ② 기관 세부 7계열.
              계열 색은 각 차트의 series 인덱스 → categoricalColor 로, 범례
              칩도 같은 인덱스를 쓴다(DeskSeriesChart 툴팁과 색 일치). */}
          {data.marketInvestorIntradaySeries &&
            data.marketInvestorIntradaySeries.times.length > 1 &&
            data.marketInvestorIntradaySeries.groups.map((group) => (
              <div key={group.title} className="ds-stack" style={{ gap: 4 }}>
                <div className="ds-row" style={{ flexWrap: "wrap", gap: 6 }}>
                  <span className="ds-eyebrow" style={{ color: "var(--ds-ink-muted)" }}>
                    {group.title} · 시간대별 누적 ({data.marketInvestorIntradaySeries!.unit})
                  </span>
                  {group.series.map((s, i) => (
                    <span key={s.label} className="ds-legend-chip">
                      <span style={{ width: 10, height: 2, background: categoricalColor(theme, i) }} />
                      {s.label}
                    </span>
                  ))}
                </div>
                <DeskSeriesChart
                  periods={data.marketInvestorIntradaySeries!.times}
                  series={group.series.map((s) => ({
                    ...s,
                    unit: data.marketInvestorIntradaySeries!.unit,
                  }))}
                  theme={theme}
                  height={group.title === "주체" ? 170 : 150}
                  zeroLine
                />
              </div>
            ))}

          {data.marketInvestorToday &&
            data.marketInvestorToday.rows.length > 0 &&
            (["주체", "기관 세부", "기타"] as const).map((group) => {
            const rows = data.marketInvestorToday!.rows.filter((r) => r.group === group);
            if (rows.length === 0) return null;
            const peakAmt = Math.max(1, ...rows.map((r) => Math.abs(r.netAmtEok ?? 0)));
            return (
              <div key={group} className="ds-stack" style={{ gap: 6 }}>
                <span className="ds-eyebrow" style={{ color: "var(--ds-ink-muted)" }}>{group}</span>
                {rows.map((r) => (
                  <div key={r.label} className="ds-row" style={{ gap: 8 }}>
                    <span className="ds-data-sm" style={{ width: 64, color: "var(--ds-ink-secondary)" }}>{r.label}</span>
                    {/* 0 중앙 기준 좌(매도)/우(매수) 바 — 방향을 폭이 아니라 위치로도 읽게 */}
                    <div style={{ flex: 1, display: "flex", height: 10, borderRadius: "var(--ds-radius-xs)", overflow: "hidden", background: "var(--ds-surface-sunken)" }}>
                      <div style={{ width: "50%", display: "flex", justifyContent: "flex-end" }}>
                        {r.netAmtEok != null && r.netAmtEok < 0 && (
                          <div style={{ width: `${(Math.abs(r.netAmtEok) / peakAmt) * 100}%`, background: "var(--ds-down)", height: "100%" }} />
                        )}
                      </div>
                      <div style={{ width: "50%" }}>
                        {r.netAmtEok != null && r.netAmtEok > 0 && (
                          <div style={{ width: `${(r.netAmtEok / peakAmt) * 100}%`, background: "var(--ds-up)", height: "100%" }} />
                        )}
                      </div>
                    </div>
                    <span className={`ds-data-sm ds-direction-info ds-t-right ${r.netAmtEok == null ? "" : deskDirClass(r.netAmtEok)}`} style={{ width: 92, fontWeight: 600 }}>
                      {r.netAmtEok == null ? "—" : `${r.netAmtEok > 0 ? "+" : ""}${r.netAmtEok.toLocaleString("ko-KR")}억`}
                    </span>
                  </div>
                ))}
              </div>
            );
          })}
        </div>
      )}

      {/* ④ 회원사 합산 현재치 */}
      {!data.memberTotals ? (
        <DeskEmptyCard title="회원사 합산 현재치" subject="회원사 수급" status={gap} rows={2} />
      ) : (
      <div className="ds-card">
        <div className="ds-row" style={{ marginBottom: "var(--ds-space-sm)" }}>
          <span className="ds-prose-title">회원사 합산 현재치</span>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{data.memberBasisDate ? `${data.memberBasisDate} 거래일 기준` : ""}</span>
        </div>
        <div className="ds-hero-stats">
          {data.memberTotals.map((m) => (
            <div key={m.label} className="ds-stat" style={{ gap: 2 }}>
              <span className="ds-stat-label">{m.label}</span>
              <span className={`ds-data-lg ${m.value == null ? "" : deskDirClass(m.value)}`} style={{ fontWeight: 700 }}>
                {m.value == null ? "—" : `${m.value > 0 ? "+" : ""}${presentation.qty(m.value)}주`}
              </span>
            </div>
          ))}
        </div>
      </div>
      )}

      {/* ⑤ 회원사 */}
      {!data.members ? (
        <DeskEmptyCard title="매수·매도 상위 회원사" subject="회원사 순위" status={gap} rows={3} />
      ) : (
      <div className="ds-grid-2">
        {([["매수 상위 회원사", data.members.buy, "ds-up"], ["매도 상위 회원사", data.members.sell, "ds-down"]] as const).map(
          ([title, rows, tone]) => (
            <DeskResizable key={title} storageKey={`flow-member-${title}`} storagePrefix={storagePrefix} initial={300} min={120} disabled={!resizable}>
            <div className="ds-card ds-card--flush">
              <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
                <span className="ds-data-lg" style={{ fontWeight: 600 }}>{title}</span>
              </div>
              <table className="ds-table">
                <tbody>
                  {rows.map((m) => (
                    <tr key={m.name}>
                      <td style={{ fontWeight: 500 }}>{m.name}</td>
                      <td className={`ds-t-right ${tone}`} style={{ fontWeight: 600 }}>
                        {presentation.qty(m.qty)}주
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            </DeskResizable>
          ),
        )}
      </div>
      )}

      {/* ③ 전체 데이터 표 — 727거래일. 기본 높이로도 충분히 보이게 크게 잡고,
          더 보고 싶으면 손잡이로 늘린다. */}
      {!hasSeries ? null : (
      <DeskResizable storageKey="flow-full-table" storagePrefix={storagePrefix} initial={520} min={160} disabled={!resizable}>
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>투자자별 순매수 (전체 데이터)</span>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
            {rows.length.toLocaleString("ko-KR")} 거래일 · {unit}
          </span>
        </div>
        {/* 727행을 그대로 펼치면 페이지가 끝없이 길어진다 — 표만 세로 스크롤 */}
        <div className="ds-table-scroll ds-table-tall">
          <table className="ds-table">
            <thead>
              <tr>
                <th>일자</th>
                {columns.map((c) => <th key={c} className="ds-t-right">{c}</th>)}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.date}>
                  <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{r.date}</td>
                  {r.values.map((v, i) => (
                    <td key={i} className={`ds-t-right ${v == null ? "" : deskDirClass(v)}`} style={{ fontWeight: 600 }}
                        title={deskUserReason(r.unavailableReasons?.[i] ?? undefined) || undefined}>
                      {v == null ? "미제공" : `${v > 0 ? "+" : ""}${v.toLocaleString("ko-KR")}`}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
      </DeskResizable>
      )}
    </div>
  );
}


/* ── 오늘 장중 잠정 수량 흐름 차트 ─────────────────────────────────────────
 * 실제 DomesticInvestorFlowCard 의 "오늘 장중 잠정 수량 흐름" 대응 — x축은
 * HTS 0442 추정 차수(시간순), 계열은 외국인/기관계 두 선. 실 카드처럼 스케일도
 * 두 계열 절대값으로만 잡는다(합산은 선이 아니라 툴팁에서만 보인다). 색은 위
 * 일별 추이 차트의 같은 주체 인덱스를 재사용한다 — 섹션이 달라져도 "외국인
 * 색"이 바뀌면 안 된다(계열 색은 주체를 따른다). */
function InstitutionIntradayChart({
  slots, columns, theme, presentation,
}: {
  slots: { t: string; foreign: number; institution: number; combined: number }[];
  /** 일별 추이 차트의 컬럼 순서 — 외국인/기관계 색 인덱스를 여기서 찾는다 */
  columns: string[];
  theme: ThemeName;
  presentation: MarketPresentation;
}) {
  // hook 은 early return 보다 먼저 — 조건부 호출 금지(rules-of-hooks)
  const { tip, containerWidth, onPointerDown, onPointerMove, onLeave } = useChartTooltip(slots.length);

  const foreignIdx = columns.indexOf("외국인");
  const instIdx = columns.indexOf("기관계");
  const series = [
    { label: "외국인", color: categoricalColor(theme, foreignIdx >= 0 ? foreignIdx : 1), pick: (s: (typeof slots)[number]) => s.foreign },
    { label: "기관계", color: categoricalColor(theme, instIdx >= 0 ? instIdx : 2), pick: (s: (typeof slots)[number]) => s.institution },
  ];

  const peak = Math.max(
    ...slots.flatMap((s) => [Math.abs(s.foreign), Math.abs(s.institution)]),
    1,
  );
  const W = 1000, H = 170, ZERO = H / 2;
  const x = (i: number) => chartX(i, slots.length, W);
  const y = (v: number) => ZERO - (v / peak) * (ZERO - 8);
  const yTicks = [peak, peak / 2, 0, -peak / 2, -peak];

  if (slots.length === 0) return null;

  return (
    <div className="ds-stack" style={{ gap: 6 }}>
      <div className="ds-row" style={{ flexWrap: "wrap", gap: 6 }}>
        {series.map((s) => (
          <span key={s.label} className="ds-legend-chip">
            <span style={{ width: 10, height: 2, background: s.color }} />
            {s.label}
          </span>
        ))}
      </div>

      <div className="ds-fin-chart">
        <div className="ds-fin-axis" style={{ height: 180 }}>
          {yTicks.map((t) => (
            <span key={t} className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
              {t > 0 ? "+" : ""}{Math.round(t).toLocaleString("ko-KR")}
            </span>
          ))}
        </div>

        <div style={{ position: "relative", touchAction: "pan-y" }} onPointerDown={onPointerDown} onPointerMove={onPointerMove} onPointerLeave={onLeave}>
          {tip && slots[tip.index] && (
            <div className="ds-chart-cursor" style={{ left: `${(x(tip.index) / W) * 100}%`, height: 180 }} />
          )}
          <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none"
               style={{ width: "100%", height: 180, display: "block" }}>
            {/* 차수 위치 세로 보조선 — 슬롯이 5개 내외라 전부 그린다 */}
            {slots.map((_, i) => (
              <line key={i} x1={x(i)} x2={x(i)} y1="0" y2={H}
                    stroke="var(--ds-hairline)" strokeWidth="1" vectorEffect="non-scaling-stroke" />
            ))}
            {yTicks.filter((t) => t !== 0).map((t) => (
              <line key={t} x1="0" x2={W} y1={y(t)} y2={y(t)}
                    stroke="var(--ds-hairline)" strokeWidth="1" vectorEffect="non-scaling-stroke" />
            ))}
            <line x1="0" x2={W} y1={ZERO} y2={ZERO}
                  stroke="var(--ds-hairline-strong)" strokeWidth="1" vectorEffect="non-scaling-stroke" />
            {series.map((s) => (
              <polyline
                key={s.label}
                points={slots.map((slot, i) => `${x(i)},${y(s.pick(slot))}`).join(" ")}
                fill="none" stroke={s.color}
                strokeWidth="1.8" vectorEffect="non-scaling-stroke"
              />
            ))}
            {/* 슬롯이 몇 개 안 되므로 실 카드처럼 점을 전부 찍는다 */}
            {series.map((s) =>
              slots.map((slot, i) => (
                <circle key={`${s.label}-${i}`} cx={x(i)} cy={y(s.pick(slot))} r="3"
                        fill={s.color} vectorEffect="non-scaling-stroke" />
              )),
            )}
          </svg>

          <ChartTooltip tip={tip && slots[tip.index] ? tip : null} width={containerWidth}>
            {tip && slots[tip.index] && (
              <>
                <div className="ds-tip-head">{slots[tip.index].t}</div>
                {series.map((s) => {
                  const v = s.pick(slots[tip.index]);
                  return (
                    <div key={s.label} className="ds-tip-row">
                      <span className="ds-row" style={{ gap: 5 }}>
                        <span style={{ width: 10, height: 2, background: s.color }} />
                        {s.label}
                      </span>
                      <strong className={deskDirClass(v)}>
                        {v > 0 ? "+" : ""}{v.toLocaleString("ko-KR")}
                      </strong>
                    </div>
                  );
                })}
                <div className="ds-tip-row">
                  <span>합산</span>
                  <strong className={deskDirClass(slots[tip.index].combined)}>
                    {slots[tip.index].combined > 0 ? "+" : ""}
                    {slots[tip.index].combined.toLocaleString("ko-KR")}
                  </strong>
                </div>
              </>
            )}
          </ChartTooltip>

          {/* 차수 라벨 — 실 카드처럼 "N차 집계"을 "N차"로 줄여 겹침을 막는다 */}
          <div className="ds-flow-axis">
            {slots.map((slot, i) => (
              <span key={slot.t} className="ds-data-sm"
                    style={{ left: `${(x(i) / W) * 100}%`, color: "var(--ds-ink-muted)" }}>
                {slot.t.replace("차 집계 ", "차 ").replace("차 집계", "차")}
              </span>
            ))}
          </div>
          <div className="ds-row ds-data-sm" style={{ justifyContent: "space-between", color: "var(--ds-ink-muted)", marginTop: 18 }}>
            <span>최대 ±{peak.toLocaleString("ko-KR")} 주</span>
            <span>
              최신 합산 {slots[slots.length - 1].combined > 0 ? "+" : ""}
              {presentation.qty(slots[slots.length - 1].combined)} 주
            </span>
          </div>
        </div>
      </div>
    </div>
  );
}


/* ── 외국계 시간흐름 차트 ──────────────────────────────────────────────── */
function ForeignIntradayChart({
  points, presentation,
}: {
  points: { t: string; net: number }[];
  presentation: MarketPresentation;
}) {
  // hook 은 early return 보다 먼저 — 조건부 호출 금지(rules-of-hooks)
  const { tip, containerWidth, onPointerDown, onPointerMove, onLeave } = useChartTooltip(points.length);
  const peak = Math.max(...points.map((p) => Math.abs(p.net)), 1);
  const W = 1000, H = 140, ZERO = H / 2;
  const x = (i: number) => (i / Math.max(1, points.length - 1)) * W;
  const y = (v: number) => ZERO - (v / peak) * (ZERO - 6);
  const last = points[points.length - 1];
  const up = (last?.net ?? 0) >= 0;

  if (!points.length) return null;

  return (
    <div style={{ position: "relative", touchAction: "pan-y" }} onPointerDown={onPointerDown} onPointerMove={onPointerMove} onPointerLeave={onLeave}>
      {tip && points[tip.index] && <div className="ds-chart-cursor" style={{ left: `${(x(tip.index) / W) * 100}%`, height: 150 }} />}
      <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" style={{ width: "100%", height: 150, display: "block" }}>
        <defs>
          <linearGradient id="ds-foreign-fill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={up ? "var(--ds-up)" : "var(--ds-down)"} stopOpacity="0.16" />
            <stop offset="100%" stopColor={up ? "var(--ds-up)" : "var(--ds-down)"} stopOpacity="0" />
          </linearGradient>
        </defs>
        <line x1="0" x2={W} y1={ZERO} y2={ZERO}
              stroke="var(--ds-hairline-strong)" strokeWidth="1" vectorEffect="non-scaling-stroke" />
        <path
          d={`${points.map((p, i) => `${i === 0 ? "M" : "L"}${x(i)},${y(p.net)}`).join(" ")} L${W},${ZERO} L0,${ZERO} Z`}
          fill="url(#ds-foreign-fill)"
        />
        <polyline
          points={points.map((p, i) => `${x(i)},${y(p.net)}`).join(" ")}
          fill="none" stroke={up ? "var(--ds-up)" : "var(--ds-down)"}
          strokeWidth="1.8" vectorEffect="non-scaling-stroke"
        />
      </svg>
      <ChartTooltip tip={tip && points[tip.index] ? tip : null} width={containerWidth}>
        {tip && points[tip.index] && (
          <>
            <div className="ds-tip-head">{points[tip.index].t}</div>
            <div className="ds-tip-row">
              <span>외국계 순매수</span>
              <strong className={deskDirClass(points[tip.index].net)}>
                {points[tip.index].net > 0 ? "+" : ""}{points[tip.index].net.toLocaleString("ko-KR")}
              </strong>
            </div>
          </>
        )}
      </ChartTooltip>
      <div className="ds-flow-axis">
        {[0, Math.floor(points.length / 2), points.length - 1].map((i) => (
          <span key={i} className="ds-data-sm"
                style={{ left: `${(x(i) / W) * 100}%`, color: "var(--ds-ink-muted)" }}>
            {points[i]?.t}
          </span>
        ))}
      </div>
      <div className="ds-row ds-data-sm" style={{ justifyContent: "space-between", color: "var(--ds-ink-muted)", marginTop: 18 }}>
        <span>최대 ±{peak.toLocaleString("ko-KR")} 주</span>
        <span className={`ds-direction-info ${up ? "ds-up" : "ds-down"}`} style={{ fontWeight: 600 }}>
          현재 {last.net > 0 ? "+" : ""}{presentation.qty(last.net)}주
        </span>
      </div>
    </div>
  );
}
