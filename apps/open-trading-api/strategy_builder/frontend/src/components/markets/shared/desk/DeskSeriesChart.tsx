"use client";

/**
 * 다계열 꺾은선 차트 — y축 눈금 + 호버 값.
 *
 * 수익성/성장성/안정성 비율을 **분기·반기·년 각각 시계열**로 그리는 데 쓴다.
 * 값 하나만 표로 보여주면 추세를 못 읽는다.
 *
 * `values` 의 `null` 은 결측 구간(공시 전·산출 불가)이다 — 0 으로 메꿔 없는
 * 값을 그리는 대신 **선을 끊어서** 그린다. 호버 툴팁도 결측은 "-" 로 보인다.
 */

import { categoricalColor, type ThemeName } from "@/generated/frontend-shared/design/tokens";
import { ChartTooltip, useChartTooltip } from "./useChartTooltip";
import { formatNumber } from "@/lib/markets/shared/desk-format";

export type DeskSeries = { label: string; values: (number | null)[]; unit: string; failedPeriods?: string[] };

export function DeskSeriesChart({
  periods, series, theme, height = 200, zeroLine = false,
}: {
  periods: string[];
  series: DeskSeries[];
  theme: ThemeName;
  height?: number;
  /** 성장률처럼 0 기준이 의미 있는 계열은 0선을 그린다 */
  zeroLine?: boolean;
}) {
  const { tip, containerWidth, onPointerDown, onPointerMove, onLeave } = useChartTooltip(periods.length);

  const all = series.flatMap((s) => s.values).filter((v): v is number => v != null);
  const rawMax = Math.max(...all, zeroLine ? 0 : -Infinity);
  const rawMin = Math.min(...all, zeroLine ? 0 : Infinity);
  const pad = (rawMax - rawMin) * 0.08 || 1;
  const max = (Number.isFinite(rawMax) ? rawMax : 1) + pad;
  const min = (Number.isFinite(rawMin) ? rawMin : 0) - pad;
  const span = max - min || 1;

  const W = 1000;
  const x = (i: number) => (periods.length <= 1 ? W / 2 : (i / (periods.length - 1)) * W);
  const y = (v: number) => height - ((v - min) / span) * height;
  const ticks = Array.from({ length: 5 }, (_, i) => min + (span * i) / 4);

  // 라벨이 빽빽하면 솎아낸다 — 분기 20개를 다 찍을 수는 없다.
  // 종전 round(k/5·(n-1)) 방식은 간격이 2,2,1,2,2처럼 불균등해져
  // "2023은 H1·H2 둘 다, 2022는 H1만" 식의 들쭉날쭉한 축이 됐다(사용자 제보).
  // 최신 점(맨 오른쪽)을 앵커로 **일정한 보폭**으로 역방향 선별하면
  // 반기(10)는 매년 같은 반기, 분기(20)는 매년 같은 분기가 찍혀 리듬이 고르다.
  const labelIdx = (() => {
    if (periods.length <= 8) return periods.map((_, i) => i);
    const stride = Math.ceil(periods.length / 6);
    const out: number[] = [];
    for (let i = periods.length - 1; i >= 0; i -= stride) out.unshift(i);
    return out;
  })();

  // 결측(null)에서 선을 끊는다 — 연속 구간별 polyline 세그먼트.
  const segmentsOf = (values: (number | null)[]) => {
    const segments: string[][] = [];
    let current: string[] = [];
    values.forEach((v, i) => {
      if (v == null) {
        if (current.length > 0) segments.push(current);
        current = [];
        return;
      }
      current.push(`${x(i)},${y(v)}`);
    });
    if (current.length > 0) segments.push(current);
    return segments;
  };
  const lastDefinedIndex = (values: (number | null)[]) => {
    for (let i = values.length - 1; i >= 0; i--) if (values[i] != null) return i;
    return -1;
  };

  return (
    <div className="ds-stack" style={{ gap: 4 }}>
      {/* 마우스 핸들러는 그리드 전체가 아니라 **플롯 셀**에만 건다.
          `.ds-fin-chart` 는 y축 라벨 72px 열을 포함한 그리드라, 그리드에 걸면
          `getBoundingClientRect()` 가 그만큼 넓고 왼쪽으로 시작해 커서가
          마우스보다 오른쪽으로 밀린다. */}
      <div className="ds-fin-chart">
        <div className="ds-fin-axis" style={{ height }}>
          {[...ticks].reverse().map((t, i) => (
            <span key={i} className="ds-data-sm" style={{ color: "var(--ds-ink-faint)" }}>
              {formatNumber(t, Math.abs(t) < 10 ? 1 : 0)}
            </span>
          ))}
        </div>

        <div style={{ position: "relative", height, touchAction: "pan-y" }} onPointerDown={onPointerDown} onPointerMove={onPointerMove} onPointerLeave={onLeave}>
          {tip && <div className="ds-chart-cursor" style={{ left: `${(x(tip.index) / W) * 100}%`, height }} />}
          <svg viewBox={`0 0 ${W} ${height}`} preserveAspectRatio="none"
               style={{ width: "100%", height, display: "block" }}>
            {ticks.map((t, i) => (
              <line key={i} x1="0" x2={W} y1={y(t)} y2={y(t)}
                    stroke="var(--ds-hairline)" strokeWidth="1" vectorEffect="non-scaling-stroke" />
            ))}
            {zeroLine && min < 0 && max > 0 && (
              <line x1="0" x2={W} y1={y(0)} y2={y(0)}
                    stroke="var(--ds-hairline-strong)" strokeWidth="1.5" vectorEffect="non-scaling-stroke" />
            )}
            {series.map((s, si) =>
              segmentsOf(s.values).map((pts, k) => (
                <polyline
                  key={`${s.label}-${k}`}
                  points={pts.join(" ")}
                  fill="none" stroke={categoricalColor(theme, si)}
                  strokeWidth="1.8" vectorEffect="non-scaling-stroke"
                />
              )),
            )}
            {series.map((s, si) => {
              const last = lastDefinedIndex(s.values);
              if (last < 0) return null;
              return (
                <circle key={s.label} cx={x(last)} cy={y(s.values[last] as number)}
                        r="3" fill={categoricalColor(theme, si)} vectorEffect="non-scaling-stroke" />
              );
            })}
          </svg>

          <ChartTooltip tip={tip} width={containerWidth}>
            {tip && (
              <>
                <div className="ds-tip-head">{periods[tip.index]}</div>
                {series.map((s, i) => {
                  const v = s.values[tip.index];
                  return (
                    <div key={s.label} className="ds-tip-row">
                      <span className="ds-row" style={{ gap: 5 }}>
                        <span style={{ width: 10, height: 2, background: categoricalColor(theme, i) }} />
                        {s.label}
                      </span>
                      <strong>{v == null ? s.failedPeriods?.includes(periods[tip.index]) ? "조회 실패" : "자료 없음" : `${zeroLine && v > 0 ? "+" : ""}${formatNumber(v, 2, s.unit === "%" ? 2 : 0)}${s.unit}`}</strong>
                    </div>
                  );
                })}
              </>
            )}
          </ChartTooltip>
        </div>
      </div>

      <div className="ds-fin-chart">
        <span />
        <div className="ds-flow-axis" style={{ height: 16 }}>
          {labelIdx.map((i) => (
            <span key={i} className="ds-data-sm"
                  style={{ left: `${(x(i) / W) * 100}%`, color: "var(--ds-ink-faint)" }}>
              {periods[i]}
            </span>
          ))}
        </div>
      </div>
    </div>
  );
}
