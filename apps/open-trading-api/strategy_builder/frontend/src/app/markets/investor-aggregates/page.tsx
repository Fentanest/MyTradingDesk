"use client";

/**
 * 투자자 집계 보드 — 정식 경로(/markets/investor-aggregates). 국장 데스크·
 * 미장 데스크와 **동급 메뉴**. 실제 페이지 구성(0440 외국인/기관 매매종목
 * 가집계 전체표 + 0441 기관 매매 가집계 상위표, 순매도상위·순매수상위 2개 표
 * 비교)을 따른다.
 *
 * 데이터: GET /api/domestic-stock/quote/investor-aggregate-desk 실데이터를
 * 60초 폴링으로 붙이고, 게이트웨이 장애나 미지원 축은 목업으로 채우지 않고
 * unavailable 사유를 드러낸다. 조회는 `authStatus.mode`(모의/실전)를 함께
 * 넘긴다 — mode 없이 조회하면 실계좌 모드에서 다른 모드 집계가 섞인다.
 * scope(코스피 전체/코스닥 전체/코스피200)·기준(수량/금액)·순매수/순매도상위 버튼은
 * 라벨만 바꾸는 게 아니라 **실제로 재조회 파라미터를 바꿔** 즉시 다시 가져온다.
 * (게이트웨이는 KOSPI/KOSDAQ/KOSPI200 세 scope 를 모두 지원한다. 그래도 응답
 *  scope 가 요청과 다르면 — 게이트웨이 구버전 등 — 대체 사실을 뱃지로 드러낸다.)
 * 0441 절대 매수/매도 열은 공개 응답에 없어 라이브 표를 기관계 순수량 중심
 * 열로 좁힌다. 서버 진단 note는 사용자용 집계 안내로 바꿔 표시한다.
 */

import { useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { RefreshCw } from "@/generated/frontend-shared/ui/icons";
import { useAuth } from "@/hooks/useAuth";
import { useDsTheme } from "@/components/board/use-ds-theme";
import { deskDirClass, DeskResizable } from "@/components/markets/shared/desk";
import {
  getInvestorAggregateDesk,
  type InvestorAggregateDeskData,
  type InvestorAggregateDeskDirection,
  type InvestorAggregateDeskMetric,
  type InvestorAggregateDeskScope,
} from "@/lib/api/market";
import { BoardShell } from "@/components/board/BoardShell";
import { MobileDataCard } from "@/components/ui";
import { useViewportMode } from "@/hooks/useViewportMode";
import { formatSyncTime, useLiveBoard } from "@/lib/boards/live-boards";
import {
  AGG_BASIS, AGG_SCOPES,
} from "@/lib/boards/mock-boards";
import { fetchMarketNetBuy, type MarketNetBuyData } from "./market-net-buy";
import { MarketNetBuyCard } from "./market-net-buy-card";
import { aggregate0441Metric, aggregate0441Net, aggregate0441TableRows, investorAggregateDeskHref, otherInvestorValue } from "./investor-aggregate-display";
import { formatNumber, formatPercent } from "@/generated/frontend-shared/utils/desk-format";

/** UI 라벨 → API 파라미터. 버튼이 라벨만 바꾸던 버그를 없애는 단일 매핑점. */
const SCOPE_PARAM: Record<(typeof AGG_SCOPES)[number], InvestorAggregateDeskScope> = {
  "코스피 전체": "KOSPI",
  "코스닥 전체": "KOSDAQ",
  코스피200: "KOSPI200",
};
const BASIS_PARAM: Record<(typeof AGG_BASIS)[number], InvestorAggregateDeskMetric> = {
  수량: "qty",
  금액: "amount",
};
const SIDE_PARAM: Record<"순매수상위" | "순매도상위", InvestorAggregateDeskDirection> = {
  순매수상위: "buy",
  순매도상위: "sell",
};

/** 집계 값 표기 — 게이트웨이 원값은 수량=주, 금액=원. unit_label(만주/억원)에 맞춰 나눈다. */
/** 숫자 표기 — 응답에 없는 값(null)은 「—」. */
function fmtNum(value: number | null): string {
  return value == null ? "—" : formatNumber(value);
}

function fmtPct(value: number | null): string {
  return value == null ? "—" : formatPercent(value);
}

function fmtChange(value: number | null): string {
  return value == null ? "—" : `${value > 0 ? "+" : ""}${formatNumber(value)}`;
}

function fmtAggValue(value: number | null, metric: string): string {
  if (value == null) return "—";
  const scaled = metric === "amount" ? value / 100_000_000 : value / 10_000;
  const sign = scaled > 0 ? "+" : "";
  return `${sign}${formatNumber(scaled, 1, 1)}`;
}

export default function InvestorAggregatesPage() {
  const router = useRouter();
  const openDesk = (code: string) => router.push(investorAggregateDeskHref(code));
  const [theme, toggleTheme] = useDsTheme();
  const viewportMode = useViewportMode();
  // 모의/실전 mode — mode 없이 조회하면 실계좌 모드에서 다른 모드 집계를 보게 된다.
  const { status: authStatus } = useAuth();
  const [side, setSide] = useState<"순매수상위" | "순매도상위">("순매수상위");
  // 실제 페이지는 조회 범위(코스피 전체/코스닥 전체/코스피200)와 기준(수량/금액)을 함께 고른다.
  const [scope, setScope] = useState<(typeof AGG_SCOPES)[number]>("코스피 전체");
  const [basis, setBasis] = useState<(typeof AGG_BASIS)[number]>("수량");

  const scopeParam = SCOPE_PARAM[scope];
  const metricParam = BASIS_PARAM[basis];
  const directionParam = SIDE_PARAM[side];
  const modeParam = authStatus.mode;

  const board = useLiveBoard<InvestorAggregateDeskData>({
    // scope/기준/방향 버튼과 mode 전환이 key 를 바꿔 즉시 재조회한다 — 이전 선택의 데이터는 표시하지 않는다.
    key: `${scopeParam}|${metricParam}|${directionParam}|${modeParam}`,
    load: async () => {
      const res = await getInvestorAggregateDesk(scopeParam, metricParam, directionParam, modeParam);
      if (res.status !== "success" || !res.data) {
        throw new Error("매매동향 조회 실패");
      }
      return res.data;
    },
    intervalMs: 60_000,
    retryMs: 60_000,
  });

  // 시장 전체 일별 순매수 — KIS 0404 최신 거래일. scope 버튼을 그대로 따라간다.
  const netBuyBoard = useLiveBoard<MarketNetBuyData>({
    key: `net-buy|${scopeParam}|${modeParam}`,
    load: () => fetchMarketNetBuy(scopeParam, modeParam),
    intervalMs: 60_000,
    retryMs: 60_000,
  });
  const netBuy = netBuyBoard.data;

  const data = board.data;
  // 현재 선택의 첫 응답 전 — 실패와 구분해 「불러오는 중」으로 둔다.
  const pending = !data && board.loading;
  const s0440 = data?.hts_0440?.available ? data.hts_0440 : null;
  // 미지원 응답도 안내 유무를 보존하되 TR 번호·개발 진단을 표시하지 않는다.
  const s0441 = data?.hts_0441 ? {
    ...data.hts_0441,
    note: data.hts_0441.note ? "기관 순위는 장중 입력 누계(가집계, 잠정치) 기준입니다. 매수·매도 총량은 제공되지 않습니다." : "",
  } : null;
  // 0441 표도 화면의 수량/금액 전환을 따른다(INV-03). 금액 값이 없는 구버전 응답은 「—」.
  const metric0441 = aggregate0441Metric(s0441);
  const net0441 = (r: { net_qty: number | null; net_amount?: number | null }) => aggregate0441Net(r, metric0441);
  const net0441Text = (r: { net_qty: number | null; net_amount?: number | null }) => {
    const value = net0441(r);
    return value == null ? "—" : fmtAggValue(value, metric0441);
  };
  const net0441Label = metric0441 === "amount" ? "기관계 순매수대금" : "기관계 순수량";
  const netTotalLabel = basis === "수량" ? "순매수 합계" : "순매수대금 합계";
  // 요청은 KOSDAQ 인데 서버가 KOSPI 로 접었으면 그대로 두지 않고 드러낸다.
  const scopeSubstituted = data != null && data.scope !== scopeParam;

  const status = (
    <span className="ds-row" style={{ gap: 8, flexWrap: "wrap" }}>
      {data && board.ok ? (
        <span className="ds-badge">
          <span className="ds-dot ds-dot--live" />
          {formatSyncTime(board.syncedAt)} 갱신
        </span>
      ) : data ? (
        <span className="ds-badge ds-badge--muted">
          <span className="ds-dot ds-dot--warn" />
          {formatSyncTime(board.syncedAt)} 갱신 · 재시도 중
        </span>
      ) : pending ? (
        <span className="ds-badge ds-badge--muted">
          <span className="ds-dot ds-dot--idle" />
          불러오는 중
        </span>
      ) : (
        <span className="ds-badge ds-badge--muted">
          <span className="ds-dot ds-dot--idle" />
          매매동향을 불러오지 못했습니다
        </span>
      )}
      <button className="ds-btn ds-btn--sm ds-btn--utility" onClick={board.refresh} disabled={board.loading}>
        <RefreshCw className="ds-icon ds-icon--sm" />
        새로고침
      </button>
    </span>
  );

  return (
    <BoardShell
      title="투자자 매매동향"
      subtitle={`${data?.scope_label ?? scope} · ${data?.metric_label ?? basis} 기준`}
      active="/markets/investor-aggregates"
      theme={theme}
      onToggleTheme={toggleTheme}
      status={status}
    >
      <MarketNetBuyCard data={netBuy} scope={scope} loading={netBuyBoard.loading} />

      {/* 0440 전체표 — 전종목이라 행이 많다. 기본을 크게 잡고 손잡이로 더 늘린다. */}
      <DeskResizable storageKey="agg-0440" initial={720} min={220} maxHeight={viewportMode === "mobile" ? "60dvh" : undefined}>
      <div className="ds-card ds-card--flush" style={{ display: "flex", flexDirection: "column" }}>
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)", flexWrap: "wrap" }}>
          <div className="ds-row" style={{ flexWrap: "wrap" }}>
            <span className="ds-data-lg" style={{ fontWeight: 600 }}>외국인/기관 매매종목 가집계</span>
            {/* INV-04: 공식 가집계는 장중 수기 입력 누계 — 장 마감 뒤에도 확정치가 아니다. */}
            <span className="ds-badge ds-badge--muted" title="장중 입력 누계 · 확정 전">장중 잠정치</span>
            {s0440 ? (
              <span className="ds-badge ds-badge--muted">단위 {s0440.unit_label}</span>
            ) : data ? (
              <span className="ds-badge ds-badge--muted">{data.hts_0440?.unsupported ? "집계 자료 제공 안 됨" : "집계 자료 수신 안 됨"}</span>
            ) : null}
            {scopeSubstituted && (
              <span className="ds-badge ds-badge--muted" title="선택한 범위 대신 표시된 범위의 자료입니다.">
                {scope} 범위 미제공 · {data?.scope_label} 자료 표시
              </span>
            )}
            {data?.stale && (
              <span className="ds-badge ds-badge--muted">지연 데이터</span>
            )}
          </div>
          {/* 범위·기준·방향 세 묶음은 줄을 넘길 때 묶음째 넘긴다 — 구분선이 줄 끝에 매달리거나
              버튼 하나만 다음 줄로 떨어지지 않게 한다(LIVE2 Gemini 12). */}
          <div className="ds-row" style={{ flexWrap: "wrap" }}>
            <div className="ds-row" role="group" aria-label="조회 범위" style={{ flexWrap: "nowrap" }}>
              {AGG_SCOPES.map((sc) => (
                <button key={sc} onClick={() => setScope(sc)}
                        className={`ds-btn ds-btn--sm ${scope === sc ? "ds-btn--primary" : "ds-btn--utility"}`}>
                  {sc}
                </button>
              ))}
            </div>
            <span className="ds-investor-filter-sep" aria-hidden="true" />
            <div className="ds-row" role="group" aria-label="집계 기준" style={{ flexWrap: "nowrap" }}>
              {AGG_BASIS.map((b) => (
                <button key={b} onClick={() => setBasis(b)}
                        className={`ds-btn ds-btn--sm ${basis === b ? "ds-btn--primary" : "ds-btn--utility"}`}>
                  {b}
                </button>
              ))}
            </div>
            <span className="ds-investor-filter-sep" aria-hidden="true" />
            <div className="ds-row" role="group" aria-label="순매수·순매도" style={{ flexWrap: "nowrap" }}>
              {(["순매수상위", "순매도상위"] as const).map((s2) => (
                <button key={s2} onClick={() => setSide(s2)}
                        className={`ds-btn ds-btn--sm ${side === s2 ? "ds-btn--primary" : "ds-btn--utility"}`}>
                  {s2}
                </button>
              ))}
            </div>
          </div>
        </div>
        {/* 표가 짧으면 전체표 의미가 없다 — 기본을 크게 잡고 사용자가 직접 늘릴 수 있게 한다 */}
        {viewportMode === "mobile" ? (
          <div className="ds-mobile-data-list" data-testid="investor-0440-mobile-cards">
            {s0440
              ? s0440.rows.map((r) => (
                  <MobileDataCard
                    key={`${r.rank}-${r.code}`}
                    title={r.name}
                    subtitle={r.code}
                    highlights={[
                      { label: "현재가", value: fmtNum(r.current_price) },
                      { label: "등락률", value: <span className={deskDirClass(r.change_pct)}>{fmtPct(r.change_pct)}</span> },
                      { label: netTotalLabel, value: <span className={deskDirClass(r.net_value)}>{fmtAggValue(r.net_value, s0440.metric as string)}</span> },
                    ]}
                    details={[
                      { label: "전일대비", value: <span className={deskDirClass(r.change)}>{fmtChange(r.change)}</span> },
                      { label: "외국인", value: <span className={deskDirClass(r.foreign_value)}>{fmtAggValue(r.foreign_value, s0440.metric as string)}</span> },
                      { label: "기관계", value: <span className={deskDirClass(r.institution_value)}>{fmtAggValue(r.institution_value, s0440.metric as string)}</span> },
                      { label: "기타법인·단체", value: <span className={deskDirClass(otherInvestorValue(r))}>{fmtAggValue(otherInvestorValue(r), s0440.metric as string)}</span> },
                      { label: "거래량 (주)", value: fmtNum(r.volume) },
                      { label: "이동", value: <Link className="ds-link" href={investorAggregateDeskHref(r.code)}>데스크에서 열기</Link> },
                    ]}
                  />
                ))
              : <p className="ds-caption">{pending ? "불러오는 중…" : "매매종목 가집계 자료를 불러오지 못했습니다."}</p>}
          </div>
        ) : (
        <div className="ds-table-scroll" style={{ flex: 1, minHeight: 0 }}>
          <table className="ds-table">
            <thead>
              <tr>
                <th>종목명</th><th className="ds-t-right">현재가</th>
                <th className="ds-t-right">전일대비</th><th className="ds-t-right">등락률</th>
                <th className="ds-t-right">외국인</th><th className="ds-t-right">기관계</th>
                <th className="ds-t-right">기타법인·단체</th>
                <th className="ds-t-right">{netTotalLabel}</th>
                <th className="ds-t-right">거래량 <small className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>주</small></th>
              </tr>
            </thead>
            <tbody>
              {s0440
                ? s0440.rows.map((r) => (
                    /* 실응답 매핑: current_price→현재가, change→전일대비, change_pct→등락률,
                       foreign_value→외국인, institution_value→기관계, net_value→순매수(수량/금액),
                       volume→거래량(acml_vol, 주 — 10/20 005930 16,561,224 가 같은 날 KRX 일봉 거래량과 일치). */
                    <tr
                      key={`${r.rank}-${r.code}`}
                      tabIndex={0}
                      onClick={() => openDesk(r.code)}
                      onKeyDown={(event) => {
                        if (event.key === "Enter" || event.key === " ") {
                          event.preventDefault();
                          openDesk(r.code);
                        }
                      }}
                      title="누르면 데스크에서 열립니다"
                      style={{ cursor: "pointer" }}
                    >
                      <td>
                        <span style={{ fontWeight: 600 }}>{r.name}</span>
                        <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", marginLeft: 6 }}>{r.code}</span>
                      </td>
                      <td className="ds-t-right">{fmtNum(r.current_price)}</td>
                      <td className={`ds-t-right ${deskDirClass(r.change)}`}>
                        {fmtChange(r.change)}
                      </td>
                      <td className={`ds-t-right ${deskDirClass(r.change_pct)}`}>
                        {fmtPct(r.change_pct)}
                      </td>
                      <td className={`ds-t-right ${deskDirClass(r.foreign_value)}`} style={{ fontWeight: 600 }}>
                        {fmtAggValue(r.foreign_value, s0440.metric as string)}
                      </td>
                      <td className={`ds-t-right ${deskDirClass(r.institution_value)}`} style={{ fontWeight: 600 }}>
                        {fmtAggValue(r.institution_value, s0440.metric as string)}
                      </td>
                      <td className={`ds-t-right ${deskDirClass(otherInvestorValue(r))}`}>
                        {fmtAggValue(otherInvestorValue(r), s0440.metric as string)}
                      </td>
                      <td className={`ds-t-right ${deskDirClass(r.net_value)}`} style={{ fontWeight: 600 }}>
                        {fmtAggValue(r.net_value, s0440.metric as string)}
                      </td>
                      <td className="ds-t-right">{fmtNum(r.volume)}</td>
                    </tr>
                  ))
                : <tr><td colSpan={9} className="ds-t-center">{pending ? "불러오는 중…" : "매매종목 가집계 자료를 불러오지 못했습니다."}</td></tr>}
            </tbody>
          </table>
        </div>
        )}
      </div>
      </DeskResizable>

      {/* 0441 상위표 — 공식 0440 tuple의 기관계 순매수상위·순매도상위를 비교한다.
          공식 응답에 gross 매수/매도 수량은 없어 typed unsupported로 둔다. */}
      <div className="ds-grid-2">
        {(["순매수상위", "순매도상위"] as const).map((s441) => {
          // F3: 한쪽 표만 실패해도 다른 표는 보이고, 실패한 표만 「조회 실패」와 재조회를 둔다.
          const tableRows = aggregate0441TableRows(s0441, s441 === "순매수상위" ? s0441?.buy_top : s0441?.sell_top);
          const liveRows = Array.isArray(tableRows) ? tableRows : null;
          const failedTable = (
            <span className="ds-row" style={{ gap: 8, flexWrap: "wrap" }}>
              <span>조회 실패</span>
              <button className="ds-btn ds-btn--sm ds-btn--utility" onClick={() => void board.refresh()} disabled={board.loading}>다시 조회</button>
            </span>
          );
          return (
            <DeskResizable key={s441} storageKey={`agg-0441-${s441}`} initial={560} min={200} maxHeight={viewportMode === "mobile" ? "60dvh" : undefined}>
            <div className="ds-card ds-card--flush" style={{ display: "flex", flexDirection: "column" }}>
              <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
                <span className="ds-data-lg" style={{ fontWeight: 600 }}>{s441 === "순매수상위" ? "기관 순매수 상위" : "기관 순매도 상위"}</span>
                {liveRows ? (
                  <span className="ds-badge ds-badge--muted">단위 {s0441?.unit_label ?? "만주"}</span>
                ) : tableRows === "failed" ? (
                  <span className="ds-badge ds-badge--muted">조회 실패</span>
                ) : null}
              </div>
              {viewportMode === "mobile" ? (
                <div className="ds-mobile-data-list" data-testid={`investor-0441-${s441}-mobile-cards`}>
                  {liveRows
                    ? liveRows.map((r) => (
                        <MobileDataCard
                          key={`${r.rank}-${r.code}`}
                          title={r.name}
                          subtitle={r.code}
                          highlights={[
                            { label: net0441Label, value: <span className={deskDirClass(net0441(r) ?? 0)}>{net0441Text(r)}</span> },
                            { label: "현재가", value: fmtNum(r.current_price) },
                            { label: "등락률", value: <span className={deskDirClass(r.change_pct)}>{fmtPct(r.change_pct)}</span> },
                          ]}
                          details={[
                            { label: "전일대비", value: <span className={deskDirClass(r.change)}>{fmtChange(r.change)}</span> },
                            { label: "거래량 (주)", value: fmtNum(r.volume) },
                            { label: "이동", value: <Link className="ds-link" href={investorAggregateDeskHref(r.code)}>데스크에서 열기</Link> },
                          ]}
                        />
                      ))
                    : <div className="ds-caption">{pending ? "불러오는 중…" : failedTable}</div>}
                </div>
              ) : (
              <div className="ds-table-scroll" style={{ flex: 1, minHeight: 0 }}>
                <table className="ds-table">
                  <thead>
                    <tr>
                      <th>종목</th>
                      {(metric0441 === "amount" ? [net0441Label, "현재가", "전일대비", "등락률", "거래량"] : ["기관계 순수량", "현재가", "전일대비", "등락률", "거래량"]).map((c) => (
                        <th key={c} className="ds-t-right">{c}{c === "거래량" && <> <small className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>주</small></>}</th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {liveRows
                      ? liveRows.map((r) => (
                          /* 실응답 매핑: net_qty→기관계 순수량, current_price→현재가,
                             change→전일대비, change_pct→등락률, volume→환산하지 않은 거래량. */
                          <tr
                            key={`${r.rank}-${r.code}`}
                            tabIndex={0}
                            onClick={() => openDesk(r.code)}
                            onKeyDown={(event) => {
                              if (event.key === "Enter" || event.key === " ") {
                                event.preventDefault();
                                openDesk(r.code);
                              }
                            }}
                            title="누르면 데스크에서 열립니다"
                            style={{ cursor: "pointer" }}
                          >
                            <td>
                              <span style={{ fontWeight: 600 }}>{r.name}</span>
                              <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", marginLeft: 6 }}>{r.code}</span>
                            </td>
                            <td className={`ds-t-right ${deskDirClass(net0441(r) ?? 0)}`} style={{ fontWeight: 600 }}>
                              {net0441Text(r)}
                            </td>
                            <td className="ds-t-right">{fmtNum(r.current_price)}</td>
                            <td className={`ds-t-right ${deskDirClass(r.change)}`}>
                              {fmtChange(r.change)}
                            </td>
                            <td className={`ds-t-right ${deskDirClass(r.change_pct)}`}>
                              {fmtPct(r.change_pct)}
                            </td>
                            <td className="ds-t-right">{fmtNum(r.volume)}</td>
                          </tr>
                        ))
                      : <tr><td colSpan={6} className="ds-t-center">{pending ? "불러오는 중…" : failedTable}</td></tr>}
                  </tbody>
                </table>
              </div>
              )}
            </div>
            </DeskResizable>
          );
        })}
      </div>
      {s0441?.note && (
        <p className="ds-caption">{s0441.note}</p>
      )}
    </BoardShell>
  );
}
