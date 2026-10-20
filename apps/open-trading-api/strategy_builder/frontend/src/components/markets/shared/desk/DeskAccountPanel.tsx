"use client";

/**
 * 계좌 패널 — 증권사 계좌를 골라 잔고·손익·보유종목을 본다.
 *
 * 실제 `DomesticPortfolioOverview` 가 싣던 항목(계좌번호·실전/모의·예수금·
 * 매입금액·평가금액·평가손익률·총 평가)에 **실현손익**과 보유종목 목록을 더했다.
 * 4사(KIS·키움·LS·토스)를 셀렉터로 전환한다.
 * 수량·평균단가는 30초 계좌 스냅샷, 평가 열은 선택 세션 LS quote SSE를 쓴다.
 *
 * ⚠️ 키움은 실계좌라 코드 추측·실주문 테스트 금지(AGENTS 규칙 19). 프리뷰는
 *    표시 전용이며 주문 액션을 두지 않는다.
 */

import type { DeskAccount, DeskHolding, MarketPresentation } from "./types";
import { TossWebAssets, useTossWeb } from "@/components/portfolio/TossWebAssets";
import { webRealized, webStateLabel, webTimestamp } from "@/lib/api/toss-web";
import { deskDirClass } from "./DeskPanels";
import { deskUserReason } from "./DeskEmptyState";

export function DeskAccountPanel({
  presentation, account: officialAccount, holdings,
}: {
  presentation: MarketPresentation;
  /** 연결 계좌는 **설정(톱니바퀴)** 에서 고른다. 여기서는 고르지 않고 보여만 준다. */
  account: DeskAccount;
  holdings: DeskHolding[];
}) {
  const isToss = ["토스증권", "토스", "toss"].includes(officialAccount.broker);
  const web = useTossWeb(isToss, officialAccount.id + officialAccount.accountNo);
  const account = isToss ? { ...officialAccount, ...webRealized(web, presentation.id === "us" ? "usd" : "krw") } : officialAccount;
  const money = (n: number, currency = "USD") => {
    if (presentation.id !== "us") return presentation.price(Math.round(n));
    return currency === "KRW"
      ? `${n.toLocaleString("ko-KR", { maximumFractionDigits: 20 })}원`
      : `${presentation.price(n)} ${currency}`;
  };

  return (
    <div className="ds-stack" style={{ flex: 1, minHeight: 0, overflow: "auto" }}>
      {/* 연결된 계좌 — 선택은 설정에서 한다 */}
      <div className="ds-card ds-row" style={{ flexWrap: "wrap" }}>
        <span className="ds-prose-title">{account.broker}</span>
        <span className={`ds-badge ${account.mode === "실전" ? "ds-badge--up" : "ds-badge--muted"}`}>
          {account.mode}
        </span>
        <span className="ds-data-md" style={{ color: "var(--ds-ink-muted)" }}>
          계좌번호 {account.accountNo}
        </span>
        <div className="ds-topbar-spacer" />
        <span className="ds-data-sm" style={{ color: "var(--ds-ink-faint)" }}>
          계좌 연결·전환은 설정(톱니바퀴) · 표시 전용, 주문 액션 없음
        </span>
      </div>

      {/* 잔고 요약 */}
      {account.stale && <div className="ds-ob-note">계좌 조회 지연 · 확인 중 — 이전 조회 자료입니다. {deskUserReason(account.staleReason)}</div>}
      <div className="ds-card">
        <div className="ds-hero-stats">
          {[
            { label: account.cashLabel ?? "예수금", value: account.cashState === "unavailable" || account.cash === null ? "미조회" : money(account.cash), title: account.cashState === "unavailable" ? account.cashReason ?? "주문가능 현금 조회 실패" : undefined },
            { label: "매입금액", value: account.buyAmount === null ? "미조회" : money(account.buyAmount) },
            { label: "평가금액", value: money(account.evalAmount) },
            { label: account.totalEvalStatus === "partial" ? "총 평가 · 일부 미조회" : "총 평가", value: money(account.totalEval), title: account.totalEvalStatus === "partial" ? "조회된 평가액만 포함한 부분값입니다. 현금 조회가 완료되지 않았습니다." : undefined },
            { label: "평가손익", value: `${account.unrealized > 0 ? "+" : ""}${money(account.unrealized)}`, tone: deskDirClass(account.unrealized) },
            { label: "평가손익률", value: account.unrealizedRate === null ? "미조회" : `${account.unrealizedRate > 0 ? "+" : ""}${account.unrealizedRate.toFixed(2)}%`, tone: account.unrealizedRate === null ? undefined : deskDirClass(account.unrealizedRate) },
            { label: isToss || presentation.id === "us" ? account.realizedLabel ?? "실현손익" : "실현손익", value: account.realized === null ? "미조회" : `${account.realized > 0 ? "+" : ""}${money(account.realized, account.realizedCurrency)}`, tone: account.realized === null ? undefined : deskDirClass(account.realized), title: account.realizedStatus ? `${webStateLabel(account.realizedStatus)} · ${account.realizedSource ?? ""} · ${webTimestamp(account.realizedAsOf ?? "")}` : undefined },
          ].map((r) => (
            <div key={r.label} className="ds-stat" style={{ gap: 2 }} title={r.title}>
              <span className="ds-stat-label">{r.label}</span>
              <span className={`ds-data-lg ${r.tone ?? ""}`} style={{ fontWeight: 700 }}>{r.value}</span>
            </div>
          ))}
        </div>

      </div>

      {isToss && <>
        <p className="ds-caption">{webStateLabel(account.realizedStatus ?? "web_session_missing")} · 토스 웹 · {webTimestamp(account.realizedAsOf ?? "")}</p>
        <TossWebAssets key={account.id + account.accountNo} data={web} identity={account.id + account.accountNo} officialCurrency={presentation.id === "us" ? "usd" : "krw"} officialUSD={presentation.id === "us" && account.totalEvalStatus === "complete" ? account.totalEval : undefined} officialKRW={presentation.id === "kr" && account.totalEvalStatus === "complete" ? account.totalEval : undefined} />
      </>}

      {/* 보유종목 */}
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>보유종목</span>
          <span className="ds-badge ds-badge--muted">{account.stale ? "보유종목 확인 중" : `${holdings.length}종목`}</span>
          <span className={`ds-badge ${account.valuationLive ? "ds-badge--up" : "ds-badge--muted"}`}>
            {account.stale ? "지연된 계좌 스냅샷" : account.valuationLive ? "평가 실시간 · 수량 30초" : "평가·수량 30초 스냅샷"}
          </span>
        </div>
        <div className="ds-table-scroll">
          <table className="ds-table">
            <thead>
              <tr>
                <th>종목</th>
                <th className="ds-t-right">수량</th>
                <th className="ds-t-right">평균단가</th>
                <th className="ds-t-right">현재가</th>
                <th className="ds-t-right">평가금액</th>
                <th className="ds-t-right">평가손익</th>
                <th className="ds-t-right">수익률</th>
                <th className="ds-t-right">비중</th>
              </tr>
            </thead>
            <tbody>
              {holdings.map((h) => (
                <tr key={h.code}>
                  <td>
                    <span style={{ fontWeight: 600 }}>{h.name}</span>
                    <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)", marginLeft: 6 }}>{h.code}</span>
                  </td>
                  <td className="ds-t-right">{presentation.qty(h.qty)}주</td>
                  <td className="ds-t-right">{money(h.avgPrice)}</td>
                  <td className="ds-t-right" style={{ fontWeight: 600 }}>{money(h.lastPrice)}</td>
                  <td className="ds-t-right">{money(h.evalAmount)}</td>
                  <td className={`ds-t-right ${deskDirClass(h.pnl)}`} style={{ fontWeight: 600 }}>
                    {h.pnl > 0 ? "+" : ""}{money(h.pnl)}
                  </td>
                  <td className={`ds-t-right ${deskDirClass(h.pnlRate)}`}>
                    {h.pnlRate > 0 ? "+" : ""}{h.pnlRate.toFixed(2)}%
                  </td>
                  <td className="ds-t-right ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                    {h.weight.toFixed(1)}%
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}
