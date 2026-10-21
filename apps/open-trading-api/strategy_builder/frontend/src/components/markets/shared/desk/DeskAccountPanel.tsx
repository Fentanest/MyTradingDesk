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
import { useTossWeb } from "@/components/portfolio/TossWebAssets";
import { type TossWebDisplay, webMoney, webRealized, webStateLabel, webTimestamp, webTotal } from "@/lib/api/toss-web";
import { deskDirClass } from "./DeskPanels";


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
  const money = (n: number | null | undefined, currency = "USD") => {
    if (n == null || !Number.isFinite(n)) return "— · 미조회";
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
          계좌번호 {account.accountNo.replace(/.(?=.{4})/g, "*")}
        </span>
        <div className="ds-topbar-spacer" />
        <span className="ds-data-sm" style={{ color: "var(--ds-ink-faint)" }}>
          계좌 변경은 설정에서
        </span>
      </div>

      {/* 잔고 요약 */}
      {account.stale && <div className="ds-ob-note">계좌 조회 지연 · 이전 조회 자료{account.cachedAt ? ` (${webTimestamp(account.cachedAt)})` : " · 조회 시각 미확인"}</div>}
      <div className="ds-card">
        <div className="ds-hero-stats">
          {[
            { label: account.cashLabel ?? "예수금", value: account.cashState === "unavailable" || account.cash === null ? "— · 일부 미조회" : money(account.cash), title: account.cashState === "unavailable" ? "현금 미조회" : undefined },
            { label: "매입금액", value: account.buyAmount === null ? "미조회" : money(account.buyAmount) },
            { label: account.totalEvalStatus === "partial" ? "보유 평가액 · 일부 미조회" : "평가금액", value: money(account.evalAmount) },
            { label: account.totalEvalStatus === "partial" ? "총 평가 · 일부 미조회" : "총 평가", value: account.totalEvalStatus === "partial" ? "— · 일부 미조회" : money(account.totalEval) },
            { label: "평가손익", value: `${account.unrealized > 0 ? "+" : ""}${money(account.unrealized)}`, tone: deskDirClass(account.unrealized) },
            { label: "평가손익률", value: account.unrealizedRate === null ? "미조회" : `${account.unrealizedRate > 0 ? "+" : ""}${account.unrealizedRate.toFixed(2)}%`, tone: account.unrealizedRate === null ? undefined : deskDirClass(account.unrealizedRate) },
            { label: isToss || presentation.id === "us" ? account.realizedLabel ?? "실현손익" : "실현손익", value: account.realized === null ? "미조회" : `${account.realized > 0 ? "+" : ""}${money(account.realized, account.realizedCurrency)}`, tone: account.realized === null ? undefined : deskDirClass(account.realized), title: account.realizedStatus ? `${deskWebStatus(account.realizedStatus)} · ${account.realizedSource ?? ""} · ${webTimestamp(account.realizedAsOf ?? "")}` : undefined },
          ].map((r) => (
            <div key={r.label} className="ds-stat" style={{ gap: 2 }} title={r.title}>
              <span className="ds-stat-label">{r.label}</span>
              <span className={`ds-data-lg ${r.tone ?? ""}`} style={{ fontWeight: 700 }}>{r.value}</span>
            </div>
          ))}
        </div>

      </div>

      {isToss && <DeskTossWebSummary data={web} officialUSD={presentation.id === "us" && account.totalEvalStatus === "complete" ? account.totalEval : undefined} />}


      {/* 보유종목 */}
      <div className="ds-card ds-card--flush">
        <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>보유종목</span>
          <span className="ds-badge ds-badge--muted">{account.stale ? "보유종목 확인 중" : `${holdings.length}종목`}</span>
          <span className={`ds-badge ${account.valuationLive ? "ds-badge--up" : "ds-badge--muted"}`}>
            {account.stale ? "마지막 조회 자료" : account.valuationLive ? "평가 실시간 · 수량 30초" : "30초마다 조회"}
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
              {holdings.length === 0 && <tr><td colSpan={8}>{account.stale ? "보유종목 조회 지연" : "보유종목이 없습니다."}</td></tr>}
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

function deskWebStatus(status: string): string {
  if (/operator_|session_file_error|invalid_session/.test(status)) return "토스 웹 연결 확인 필요";
  if (/account_mismatch|account_unverified/.test(status)) return "토스 웹 계좌 확인 필요";
  return webStateLabel(status);
}

/** Read-only desk summary. Web amounts remain separate from order/account inputs. */
export function DeskTossWebSummary({ data, officialUSD }: { data: TossWebDisplay; officialUSD?: number | null }) {
  const { bonds, realized } = data;
  const dual = (amount: { krw: number | null; usd: number | null } | undefined) => amount
    ? `${webMoney(amount.krw, "krw")} / ${webMoney(amount.usd, "usd")}` : "미조회";
  return <section className="ds-card" aria-label="토스 채권 및 실현손익">
    <div className="ds-row" style={{ flexWrap: "wrap" }}>
      <h3>토스 채권·실현손익</h3><span role="status">{deskWebStatus(data.status)}</span>
    </div>
    {data.expiring && <p>로그인 만료 예정 · {webTimestamp(data.expires_at ?? "")}</p>}
    {bonds.data && officialUSD !== undefined && <p>총자산 (USD·채권 포함){bonds.status !== "ok" ? " · 마지막 채권 값" : ""}: {webMoney(webTotal(officialUSD, bonds.data.evaluatedAmount.usd), "usd")}</p>}
    <p>채권 평가 합계{bonds.data && bonds.status !== "ok" ? " · 마지막 값" : ""}: {dual(bonds.data?.evaluatedAmount)}</p>
    <p className="ds-caption">{deskWebStatus(bonds.status)} · {webTimestamp(bonds.as_of)}</p>
    <p>이번 달 실현손익(전 시장){realized.data?.month ? ` · ${realized.data.month}` : ""}{realized.data && realized.status !== "ok" ? " · 마지막 값" : ""}: {dual(realized.data?.total)}</p>
    <p className="ds-caption">{deskWebStatus(realized.status)} · {webTimestamp(realized.as_of)}</p>
  </section>;
}
