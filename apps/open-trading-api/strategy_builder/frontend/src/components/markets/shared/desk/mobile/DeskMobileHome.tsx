"use client";

import Link from "next/link";
import { Globe2, Settings } from "@/generated/frontend-shared/ui/icons";
import type { LsRealtimeVI } from "@/lib/api/market";
import { DeskWatchlistSidebar, deskDirClass } from "../DeskPanels";
import type { DeskController } from "../useDeskController";

export function DeskMobileHome({
  controller,
  otherMarketHref,
  activeVIs,
  onOpenSettings,
  onOpenSymbol,
  onOpenAccount,
}: {
  controller: DeskController;
  otherMarketHref: string;
  activeVIs: Map<string, LsRealtimeVI>;
  onOpenSettings: () => void;
  onOpenSymbol: (code: string) => void;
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
          : "현재 세션 미확인"
    : controller.activeSession?.label ?? "세션 확인 중";
  const account = merged.account;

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
        <button type="button" className="ds-icon-btn" onClick={onOpenSettings} aria-label="설정">
          <Settings className="ds-icon ds-icon--md" />
        </button>
      </header>

      <button type="button" className="ds-mobile-account-strip" onClick={onOpenAccount}>
        {account ? (
          <>
            <span title={account.totalEvalStatus === "partial" ? "현금 조회가 완료되지 않은 부분값입니다." : undefined}><small>총 평가{account.totalEvalStatus === "partial" ? " · 일부 미조회" : ""}</small><strong>{P.price(Math.round(account.totalEval))}</strong></span>
            <span><small>평가손익</small><strong className={deskDirClass(account.unrealized)}>{account.unrealized > 0 ? "+" : ""}{P.price(Math.round(account.unrealized))} · {account.unrealizedRate === null ? "미조회" : `${account.unrealizedRate > 0 ? "+" : ""}${account.unrealizedRate.toFixed(2)}%`}</strong></span>
            <span><small>실현손익</small><strong className={deskDirClass(account.realized)}>{account.realized > 0 ? "+" : ""}{P.price(Math.round(account.realized))}</strong></span>
          </>
        ) : (
          <span className="ds-data-sm">{controller.slot("account").reason ?? "계좌 요약 동기화 중"}</span>
        )}
      </button>

      <div className="ds-desk-mobile-watchlist">
        <DeskWatchlistSidebar
          presentation={P}
          items={controller.watchlist}
          selected={controller.selected}
          onSelect={onOpenSymbol}
          status={controller.listSlot}
          note={controller.live.sparkNote}
          icon={<Globe2 className="ds-icon ds-icon--md" />}
          filterVisible
          filter={controller.filter}
          onFilterChange={controller.setFilter}
          viByCode={activeVIs}
        />
      </div>
    </main>
  );
}
