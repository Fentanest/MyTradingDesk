"use client";

/**
 * SVG 차트 공용 호버 툴팁.
 *
 * 데스크의 모든 차트(투자자별 순매수 추이 · 외국계 시간흐름 · 당일 3분봉 ·
 * 5개년 재무)가 같은 방식으로 값을 보여줘야 한다. `<title>` 만으로는 브라우저
 * 기본 툴팁이라 느리고 서식도 못 준다.
 *
 * 포인터 x 를 데이터 인덱스로 환산해 세로 가이드라인 + 값 카드를 띄운다.
 * Pointer Events 한 경로를 써서 마우스와 터치 드래그를 같은 좌표계로 처리한다.
 */

import { useCallback, useState, type ReactNode } from "react";

export type TooltipState = { index: number; x: number; y: number } | null;

/** Evenly spaced SVG x-coordinate for index within count points (single point centered). */
export function chartX(index: number, count: number, width = 1000): number {
  return count <= 1 ? width / 2 : (index / (count - 1)) * width;
}

export function useChartTooltip(count: number) {
  const [tip, setTip] = useState<TooltipState>(null);
  const [containerWidth, setContainerWidth] = useState(0);

  const onMove = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      const rect = e.currentTarget.getBoundingClientRect();
      if (rect.width <= 0 || count <= 0) return;
      setContainerWidth(rect.width);
      const ratio = (e.clientX - rect.left) / rect.width;
      const index = Math.max(0, Math.min(count - 1, Math.round(ratio * (count - 1))));
      setTip({ index, x: e.clientX - rect.left, y: e.clientY - rect.top });
    },
    [count],
  );

  const onLeave = useCallback(() => setTip(null), []);

  return { tip, containerWidth, onPointerDown: onMove, onPointerMove: onMove, onLeave };
}

/** 값 카드 — 커서 좌우 어느 쪽에 붙일지는 위치를 보고 뒤집는다. */
export function ChartTooltip({
  tip, width, children,
}: {
  tip: TooltipState;
  /** 컨테이너 폭(px). 오른쪽 끝에서 카드가 잘리지 않게 뒤집는 기준. */
  width: number;
  children: ReactNode;
}) {
  if (!tip) return null;
  const flip = tip.x > width * 0.6;
  return (
    <div
      className="ds-chart-tip"
      style={{
        left: tip.x,
        transform: flip ? "translate(calc(-100% - 12px), -50%)" : "translate(12px, -50%)",
        top: Math.max(28, Math.min(tip.y, 400)),
      }}
    >
      {children}
    </div>
  );
}

/** 커서 위치의 세로 가이드라인. SVG 내부가 아니라 오버레이로 그린다. */
export function ChartCursorLine({ tip, ratio }: { tip: TooltipState; ratio: number }) {
  if (!tip) return null;
  return <div className="ds-chart-cursor" style={{ left: `${ratio * 100}%` }} />;
}
