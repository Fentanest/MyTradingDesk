"use client";

/**
 * 재무제표 패널 — 실제 `FinancialStatementsPanel` 구성을 옮긴다.
 *
 *   ① 기간 선택(연 / 반기 / 분기)
 *   ② 재무제표 5종 — 손익 · 포괄손익 · 재무상태 · 자본변동 · 현금흐름.
 *      **기간 버튼이 컬럼 개수를 바꾼다**(연=5개년 / 반기=10 / 분기=20구간,
 *      최신이 왼쪽). 시계열이 없는 스냅샷 제표는 당기/전기 2컬럼 그대로다.
 *   ③ 핵심 비율 3그룹 — 수익성 / 성장성 / 안정성
 *   ④ 5개년 추이 그래프 — **y축 눈금 + 호버 값**
 *
 * 종전에는 ②가 어느 기간이든 당기/전기 2컬럼뿐이라 분기를 눌러도 최근
 * 분기 하나만 보였다.
 */

import { useState } from "react";
import { categoricalColor, type ThemeName } from "@/generated/frontend-shared/design/tokens";
import type { DeskFinancialPeriod, DeskFinancials, DeskRatioPeriodicity, DeskStatementKind } from "./types";
import { DeskSeriesChart } from "./DeskSeriesChart";
import { DeskResizable } from "./DeskResizable";
import { DeskFinancialSourceBadges } from "./DeskFinancialSourceBadges";
import { deskDirClass } from "./DeskPanels";

const STATEMENT_KINDS: DeskStatementKind[] = [
  "손익계산서", "포괄손익계산서", "재무상태표", "자본변동표", "현금흐름표",
];

/**
 * 화면 전체의 기간 축. **버튼 하나가 재무제표 표·핵심 비율·비율 추이 그래프·
 * 절대치 추이 그래프를 전부 구동한다.** 종전에는 그래프마다 축이 따로 놀거나
 * 아예 고정이라, 버튼을 눌러도 아무 반응이 없었다.
 */
const AXES: DeskRatioPeriodicity[] = ["월", "분기", "반기", "년"];

/**
 * 재무제표 표가 쓸 기간. **월별 재무제표는 공시되지 않으므로** 월을 고르면
 * 표는 분기로 폴백한다(그래프는 월 그대로). 없는 데이터를 지어내지 않는다.
 */
const AXIS_TO_STATEMENT: Record<DeskRatioPeriodicity, DeskFinancialPeriod> = {
  "월": "분기", "분기": "분기", "반기": "반기", "년": "연",
};

export function DeskFinancialsPanel({
  data, theme, storagePrefix, resizable = true,
}: {
  data: DeskFinancials;
  theme: ThemeName;
  /**
   * 리사이즈 높이 저장 키 네임스페이스 — 신 데스크(DeskPage)만 시장별
   * 프리픽스를 넘기고, 구 사용처는 무인자(기존 키 유지). 마이그레이션 없음.
   */
  storagePrefix?: string;
  /** 모바일 데스크는 바깥 단일 스크롤만 사용하므로 내부 높이 조절을 끈다. */
  resizable?: boolean;
}) {
  const [kind, setKind] = useState<DeskStatementKind>("손익계산서");
  const [axisState, setAxis] = useState<DeskRatioPeriodicity>("년");
  // 실데이터에는 없는 축이 있다(예: 월별 시계열 미공시) — 빈 축 버튼은 숨기고,
  // 선택돼 있던 축이 사라지면 가장 긴 주기 쪽으로 되돌린다. 없는 데이터를
  // 지어내지 않는 것과 짝을 이루는 UI 규칙이다.
  const availableAxes = AXES.filter(
    (a) => data.ratioSeries[a].periods.length > 0 || data.absoluteSeries[a].periods.length > 0,
  );
  const axis = availableAxes.includes(axisState)
    ? axisState
    : (availableAxes[availableAxes.length - 1] ?? "년");
  const statementPeriod = AXIS_TO_STATEMENT[axis];
  const period = data.byPeriod[statementPeriod];
  // 선택한 제표의 기간 다중 컬럼 표 — 최신이 왼쪽(periods[0]).
  const table = period.statements[kind];
  // 핵심 비율은 선택한 기간의 시계열 **마지막 값**이다 — 표와 그래프가 같은 출처다.
  const ratioAxis = data.ratioSeries[axis];
  const absAxis = data.absoluteSeries[axis];

  return (
    <div className="ds-stack">
      {/* ① 기간 + 재무제표 종류 */}
      <div className="ds-card ds-stack">
        <div className="ds-row" style={{ flexWrap: "wrap" }}>
          <span className="ds-prose-title">재무제표</span>
          <DeskFinancialSourceBadges badges={period.sourceBadges} />
          <div className="ds-topbar-spacer" />
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
            단위 {data.unitLabel}
            {table.periods.length > 0 &&
              ` · ${table.periods[0]} ~ ${table.periods[table.periods.length - 1]} · ${table.periods.length}개 구간`}
            {axis === "월" && " · 월별 재무제표는 공시되지 않아 분기 기준"}
          </span>
        </div>
        <div className="ds-row" style={{ flexWrap: "wrap" }}>
          {availableAxes.map((g) => (
            <button key={g} onClick={() => setAxis(g)}
                    className={`ds-btn ds-btn--sm ${g === axis ? "ds-btn--primary" : "ds-btn--utility"}`}>
              {g}
            </button>
          ))}
          <span style={{ width: 1, height: 18, background: "var(--ds-hairline)", margin: "0 4px" }} />
          {STATEMENT_KINDS.map((k) => (
            <button key={k} onClick={() => setKind(k)}
                    className={`ds-btn ds-btn--sm ${k === kind ? "ds-btn--primary" : "ds-btn--utility"}`}>
              {k}
            </button>
          ))}
        </div>
      </div>

      {/* ② 선택한 재무제표 — 기간 다중 컬럼(최신 왼쪽), 넓으면 가로 스크롤.
          계정 컬럼은 sticky 로 고정해 20컬럼(분기)에서도 행 라벨을 잃지 않는다. */}
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>{kind}</span>
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
            {data.unitLabel}
            {table.periods.length > 0 && ` · ${table.periods.length}개 기간 · 최신순`}
          </span>
        </div>
        {table.rows.length === 0 ? (
          /* 실데이터 소스(DART/us_finance)에 없는 재무제표 — 지어내는 대신
             빈 상태를 명시한다(예: 포괄손익계산서, 미장 자본변동표). */
          <div className="ds-data-md"
               style={{ color: "var(--ds-ink-muted)", padding: "var(--ds-space-lg) var(--ds-space-md)", textAlign: "center" }}>
            자료 없음
          </div>
        ) : (
          <div className="ds-table-scroll ds-table-tall">
            <table className="ds-table">
              <thead>
                <tr>
                  <th style={{ position: "sticky", left: 0, background: "var(--ds-surface)", zIndex: 1 }}>계정</th>
                  {table.periods.map((p, i) => (
                    <th key={`${p}-${i}`} className="ds-t-right" style={{ whiteSpace: "nowrap" }}>
                      {p}{i === 0 ? " (최신)" : ""}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {table.rows.map((r, i) => (
                  <tr key={`${r.label}-${i}`}>
                    <td style={{ fontWeight: 500, position: "sticky", left: 0, background: "var(--ds-surface)", whiteSpace: "nowrap" }}>
                      {r.label}
                    </td>
                    {table.periods.map((_, j) => (
                      <td key={j} className="ds-t-right"
                          style={j === 0
                            ? { fontWeight: 600, whiteSpace: "nowrap" }
                            : { color: "var(--ds-ink-muted)", whiteSpace: "nowrap" }}>
                        {r.values[j] ?? "-"}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* ③ 핵심 비율 */}
      <div className="ds-grid-3">
        {ratioAxis.groups.map((g) => (
          <div key={g.title} className="ds-card ds-card--flush">
            <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
              <span className="ds-data-lg" style={{ fontWeight: 600 }}>{g.title}</span>
              <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                {ratioAxis.periods[ratioAxis.periods.length - 1]}
              </span>
            </div>
            <table className="ds-table">
              <tbody>
                {g.series.map((r) => {
                  // 마지막 **실측값** — 실데이터는 끝 구간이 결측(null)일 수 있다.
                  const v = [...r.values].reverse().find((x): x is number => x != null) ?? null;
                  return (
                    <tr key={r.label}>
                      <td>{r.label}</td>
                      <td className={`ds-t-right ${v != null && g.zeroLine ? deskDirClass(v) : ""}`} style={{ fontWeight: 600 }}>
                        {v == null ? "—" : `${v > 0 && g.zeroLine ? "+" : ""}${v.toFixed(2)}${r.unit}`}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        ))}
      </div>

      {/* ④ 비율 추이 — 상단 기간 버튼 하나가 이 그래프도 같이 바꾼다.
          종전에는 여기만 별도 셀렉터라 상단 버튼에 반응하지 않았다. */}
      {ratioAxis.groups.map((g) => (
        <DeskResizable key={g.title} storageKey={`fin-ratio-${g.title}`} storagePrefix={storagePrefix} initial={260} min={140} disabled={!resizable}>
          <div className="ds-card ds-stack">
            <div className="ds-row" style={{ flexWrap: "wrap" }}>
              <span className="ds-prose-title">{g.title} 추이</span>
              <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                {axis} · {ratioAxis.periods.length}개 구간
              </span>
              <div className="ds-topbar-spacer" />
              {g.series.map((sr, i) => (
                <span key={sr.label} className="ds-row ds-data-sm" style={{ gap: 4 }}>
                  <span style={{ width: 10, height: 2, background: categoricalColor(theme, i) }} />
                  {sr.label}
                </span>
              ))}
            </div>
            <DeskSeriesChart
              periods={ratioAxis.periods}
              series={g.series}
              theme={theme}
              height={160}
              zeroLine={g.zeroLine}
            />
          </div>
        </DeskResizable>
      ))}

      {/* ⑤ 절대치 추이 — 역시 상단 기간 버튼을 따른다. 종전에는 연간 5개로
          고정된 `fiveYear` 를 그려서 버튼에 아무 반응이 없었다. */}
      <DeskResizable storageKey="fin-absolute" storagePrefix={storagePrefix} initial={300} min={160} disabled={!resizable}>
        <div className="ds-card ds-stack">
          <div className="ds-row" style={{ flexWrap: "wrap" }}>
            <span className="ds-prose-title">실적 추이</span>
            <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
              {axis} · {absAxis.periods.length}개 구간 · {absAxis.groups[0]?.series[0]?.unit}
            </span>
            <div className="ds-topbar-spacer" />
            {absAxis.groups[0]?.series.map((sr, i) => (
              <span key={sr.label} className="ds-row ds-data-sm" style={{ gap: 4 }}>
                <span style={{ width: 10, height: 2, background: categoricalColor(theme, i) }} />
                {sr.label}
              </span>
            ))}
          </div>
          {absAxis.groups[0] && (
            <DeskSeriesChart
              periods={absAxis.periods}
              series={absAxis.groups[0].series}
              theme={theme}
              height={200}
              zeroLine
            />
          )}
        </div>
      </DeskResizable>
    </div>
  );
}
