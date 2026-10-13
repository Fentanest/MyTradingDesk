"use client";

import { MoreHorizontal, X } from "@/generated/frontend-shared/ui/icons";
import type { DeskMobileTab } from "../types";

export function DeskMobileTabs({
  tabs,
  active,
  onSelect,
  moreOpen,
  onOpenMore,
  onCloseMore,
}: {
  tabs: DeskMobileTab[];
  active: DeskMobileTab["id"];
  onSelect: (tab: DeskMobileTab["id"]) => void;
  moreOpen: boolean;
  onOpenMore: () => void;
  onCloseMore: () => void;
}) {
  const primary = tabs.slice(0, 5);
  const more = tabs.slice(5);
  return (
    <>
      <nav className="ds-desk-mobile-tabs" aria-label="종목 상세 탭">
        {primary.map((tab) => (
          <button key={tab.id} type="button" className={active === tab.id ? "is-active" : ""} onClick={() => onSelect(tab.id)}>{tab.label}</button>
        ))}
        <button type="button" className={more.some((tab) => tab.id === active) ? "is-active" : ""} onClick={onOpenMore} aria-haspopup="dialog">
          <MoreHorizontal className="ds-icon ds-icon--sm" />더보기
        </button>
      </nav>
      {moreOpen ? (
        <div className="ds-mobile-more-layer ds-m-sheet-layer" role="presentation">
          <button type="button" className="ds-mobile-menu-backdrop ds-m-sheet-backdrop" onClick={onCloseMore} aria-label="더보기 닫기" />
          <section className="ds-mobile-menu-sheet ds-m-sheet" role="dialog" aria-modal="true" aria-label="추가 종목 탭">
            <header className="ds-mobile-menu-head">
              <div><span className="ds-eyebrow">MORE</span><strong>추가 종목 정보</strong></div>
              <button type="button" className="ds-icon-btn" onClick={onCloseMore} aria-label="더보기 닫기"><X className="ds-icon ds-icon--md" /></button>
            </header>
            <div className="ds-mobile-more-grid">
              {more.map((tab) => (
                <button key={tab.id} type="button" className={`ds-btn ${active === tab.id ? "ds-btn--primary" : "ds-btn--secondary"}`} onClick={() => { onSelect(tab.id); onCloseMore(); }}>{tab.label}</button>
              ))}
            </div>
          </section>
        </div>
      ) : null}
    </>
  );
}
