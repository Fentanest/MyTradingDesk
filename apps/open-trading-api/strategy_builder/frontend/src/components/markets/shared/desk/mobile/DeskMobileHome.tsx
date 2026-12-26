"use client";

import { deskUserReason } from "../DeskEmptyState";
import Link from "next/link";
import { useTossWeb } from "@/components/portfolio/TossWebAssets";
import { webMoney, webRealized, webStateLabel, webTotal, webTimestamp } from "@/lib/api/toss-web";
import { Globe2, Moon, Settings, Sun } from "@/generated/frontend-shared/ui/icons";
import type { ThemeName } from "@/generated/frontend-shared/design/tokens";
import type { LsRealtimeVI } from "@/lib/api/market";
import { DeskWatchlistSidebar, deskDirClass } from "../DeskPanels";
import type { DeskController } from "../useDeskController";
import type { DeskProductType } from "@/lib/api/product-info";

export function DeskMobileHome({
  controller,
  theme = "light",
  onToggleTheme,
  otherMarketHref,
  activeVIs,
  onOpenSettings,
  onOpenSymbol,
  onOpenAccount,
}: {
  controller: DeskController;
  theme?: ThemeName;
  onToggleTheme?: () => void;
  otherMarketHref: string;
  activeVIs: Map<string, LsRealtimeVI>;
  onOpenSettings: () => void;
  onOpenSymbol: (code: string, exchange?: string, productType?: DeskProductType) => void;
  onOpenAccount: () => void;
}) {
  const { presentation: P, merged, liveSessionId, authorityResult, authority } = controller;
  const liveSession = P.sessions.find((item) => item.id === liveSessionId);
  const sessionSummary = P.id === "us"
    ? authorityResult.state !== "available" || !authority
      ? "현재 세션 확인 불가"
      : authority.state === "open"
        ? `현재 ${liveSession?.label ?? authority.active_session}`
        : authority.state === "closed"
          ? "미장 휴장"
          : "거래 시간 조회 실패"
    : controller.activeSession?.label ?? "세션 확인 중";
  const official = merged.account;
  const isToss = ["토스증권", "토스", "toss"].includes(official?.broker ?? "");
  const web = useTossWeb(isToss, official?.id + (official?.accountNo ?? ""));
  const account = isToss && official ? { ...official, ...webRealized(web, P.id === "us" ? "usd" : "krw") } : official;
  const total = account?.totalEval;
  const withBonds = P.id === "us" ? webTotal(account?.totalEvalStatus === "complete" ? total : null, web?.bonds.data?.evaluatedAmount.usd) : null;

  return (
    <main className="ds-desk-mobile-home" data-testid="desk-mobile-home">
      <header className="ds-desk-mobile-home-head">
        <nav className="ds-mobile-market-switch" aria-label="시장 선택">
          <Globe2 className="ds-icon ds-icon--md" />
          <Link
            href={P.id === "kr" ? "/markets" : otherMarketHref}
            className={P.id === "kr" ? "is-active" : ""}
            aria-current={P.id === "kr" ? "page" : undefined}
          >
            국장
          </Link>
          <Link
            href={P.id === "us" ? "/markets/overseas-stock" : otherMarketHref}
            className={P.id === "us" ? "is-active" : ""}
            aria-current={P.id === "us" ? "page" : undefined}
          >
            미장
          </Link>
        </nav>
        <span className="ds-badge ds-badge--muted" data-testid="desk-mobile-session-summary">{sessionSummary}</span>
        {onToggleTheme ? (
          <button
            type="button"
            className="ds-icon-btn"
            onClick={onToggleTheme}
            aria-label={theme === "light" ? "다크 테마로 전환" : "라이트 테마로 전환"}
            title={theme === "light" ? "다크 테마로 전환" : "라이트 테마로 전환"}
          >
            {theme === "light" ? <Moon className="ds-icon ds-icon--md" /> : <Sun className="ds-icon ds-icon--md" />}
          </button>
        ) : null}
        <button type="button" className="ds-icon-btn" onClick={onOpenSettings} aria-label="설정">
          <Settings className="ds-icon ds-icon--md" />
        </button>
      </header>

      <button type="button" className="ds-mobile-account-strip" onClick={onOpenAccount}>
        {account ? (
          <>
            {account.stale && <span className="ds-data-sm">계좌 조회 지연 · 확인 중 — 이전 조회 자료</span>}
            <span title={account.totalEvalStatus === "partial" ? "현금 조회가 완료되지 않은 부분값입니다." : undefined}><small>총 평가 ({P.id === "us" ? "USD" : "원"}){account.totalEvalStatus === "partial" ? " · 일부 미조회" : ""}</small><strong>{total == null ? "미조회" : P.price(total)}</strong></span>
            <span><small>평가손익 ({P.id === "us" ? "USD" : "원"})</small><strong className={account.unrealized === null ? undefined : deskDirClass(account.unrealized)}>{account.unrealized === null ? "—" : `${account.unrealized > 0 ? "+" : ""}${P.price(account.unrealized)}`} · {account.unrealizedRate === null ? "미조회" : `${account.unrealizedRate > 0 ? "+" : ""}${account.unrealizedRate.toFixed(2)}%`}</strong></span>
            {isToss && web?.bonds.data && <span><small>{P.id === "us" ? "USD 총자산(현금·채권 포함)" : "채권 평가 합계"}{web.bonds.status !== "ok" ? " · 마지막 채권 값" : ""}</small><strong>{P.id === "us" ? webMoney(withBonds, "usd") : <>{webMoney(web.bonds.data.evaluatedAmount.krw, "krw")} (환산 참고값){web.bonds.data.evaluatedAmount.usd != null && ` / ${webMoney(web.bonds.data.evaluatedAmount.usd, "usd")}`}</>}</strong></span>}
            <span><small>{account.realizedLabel ?? "실현손익"}</small><strong className={account.realized === null ? undefined : deskDirClass(account.realized)}>{account.realized === null ? "—" : `${account.realized > 0 ? "+" : ""}${P.price(account.realized)}`}</strong></span>
          </>
        ) : (
          <span className="ds-data-sm" style={{ gridColumn: "1 / -1" }}>{controller.slot("account").phase === "pending" ? "계좌 조회 중" : deskUserReason(controller.slot("account").reason) ?? "계좌 조회 실패"}</span>
        )}
      </button>

      {isToss && <p className="ds-caption">토스 웹 · {webStateLabel(web?.status ?? "web_session_missing")} · {web?.realized.as_of ? `실현손익 기준 ${webTimestamp(web.realized.as_of)}` : "실현손익 미조회"}{web && web.realized.status !== "ok" && web.realized.data ? " · 마지막 값" : ""}{web && web.bonds.status !== "ok" && web.bonds.data ? ` · 마지막 채권 값 ${webTimestamp(web.bonds.as_of)}` : ""} · 채권 기준 {webTimestamp(web?.bonds.as_of ?? "")} · 상세는 계좌 요약을 누르세요</p>}

      <div className="ds-desk-mobile-watchlist">
        <DeskWatchlistSidebar
          presentation={P}
          items={controller.watchlist}
          selected={controller.selected}
          selectedExchange={controller.selectedExchange}
          onSelect={onOpenSymbol}
          status={controller.listSlot}
          note={controller.live.sparkNote}
          icon={<Globe2 className="ds-icon ds-icon--md" />}
          filterVisible
          autoFocusOnOpen={false}
          filter={controller.filter}
          onFilterChange={controller.setFilter}
          viByCode={activeVIs}
        />
      </div>
    </main>
  );
}
