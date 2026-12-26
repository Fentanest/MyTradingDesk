"use client";

/**
 * 검색해서 추가 — 국장은 `/api/symbols/search`(마스터파일), 미장은
 * `/api/symbols/overseas/search`(LS 해외주식 마스터)를 그대로 쓴다.
 * 선택 즉시 POST 로 저장하므로 결과 행은 "선택" 이 아니라 "추가" 버튼이다.
 */

import { useId } from "react";
import { ListPlus, Search, X } from "@/generated/frontend-shared/ui/icons";
import { useListboxNavigation } from "@/generated/frontend-shared/hooks/use-listbox-navigation";
import type { WatchCandidate, WatchlistMarketTab } from "./watchlist-preview-model";

interface WatchlistAddPanelProps {
  tab: WatchlistMarketTab;
  query: string;
  onQueryChange: (next: string) => void;
  candidates: WatchCandidate[];
  searching: boolean;
  searchError: string | null;
  searchNotice: string | null;
  /** 게이트웨이 미응답이거나 저장 진행 중이면 추가를 막는다. */
  disabled: boolean;
  onAdd: (candidate: WatchCandidate) => void;
}

export function WatchlistAddPanel({
  tab,
  query,
  onQueryChange,
  candidates,
  searching,
  searchError,
  searchNotice,
  disabled,
  onAdd,
}: WatchlistAddPanelProps) {
  const domestic = tab === "domestic";
  const trimmed = query.trim();
  const listboxId = useId();
  const isOpen = candidates.length > 0;
  const {
    activeIndex,
    setActiveIndex,
    resetActiveIndex,
    activeDescendantId,
    getOptionId,
    onKeyDown,
  } = useListboxNavigation({
    itemCount: candidates.length,
    open: isOpen,
    listboxId,
    onSelect: (index) => {
      const candidate = candidates[index];
      if (candidate && !disabled && !candidate.already) {
        onAdd(candidate);
      }
    },
    onClose: () => {
      onQueryChange("");
    },
  });

  return (
    <div className="ds-card">
      <div className="ds-row" style={{ justifyContent: "space-between" }}>
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>
          {domestic ? "국내 주식 종목 검색으로 추가" : "미국 주식 종목 추가"}
        </span>
        {searching && <span className="ds-badge ds-badge--muted">검색 중</span>}
      </div>
      <p className="ds-caption" style={{ marginTop: "var(--ds-space-xxs)" }}>
        {domestic
          ? "종목명이나 종목코드를 검색한 뒤 선택하면 바로 국내 주식 구독 목록에 들어갑니다."
          : "종목 코드나 이름으로 찾아 선택하면 바로 미국 주식 구독 목록에 들어갑니다."}
      </p>

      <div style={{ position: "relative", marginTop: "var(--ds-space-sm)" }}>
        <Search
          className="ds-icon ds-icon--sm"
          style={{
            position: "absolute",
            left: 10,
            top: "50%",
            transform: "translateY(-50%)",
            color: "var(--ds-ink-faint)",
          }}
        />
        <input
          className="ds-input"
          role="combobox"
          aria-expanded={isOpen}
          aria-controls={listboxId}
          aria-activedescendant={activeDescendantId}
          aria-autocomplete="list"
          value={query}
          onChange={(event) => {
            onQueryChange(event.target.value);
            resetActiveIndex();
          }}
          onKeyDown={(event) => {
            if (!onKeyDown(event) && event.key === "Escape" && query) {
              onQueryChange("");
            }
          }}
          placeholder={domestic ? "예: 삼성전자, 005930" : "예: SpaceX, IBM, NVDA"}
          style={{ paddingLeft: 32, paddingRight: query ? 32 : 10 }}
          aria-label={domestic ? "국내 주식 종목 검색" : "미국 주식 종목 검색"}
        />
        {query && (
          <button
            type="button"
            onClick={() => onQueryChange("")}
            aria-label="검색어 지우기"
            className="ds-icon-btn"
            style={{
              position: "absolute",
              right: 2,
              top: "50%",
              transform: "translateY(-50%)",
              width: 28,
              height: 28,
            }}
          >
            <X className="ds-icon ds-icon--sm" />
          </button>
        )}
      </div>

      {searchError && (
        <p
          className="ds-caption"
          style={{ marginTop: "var(--ds-space-xs)", color: "var(--ds-down-text)" }}
        >
          검색 실패 — {searchError}
        </p>
      )}

      {trimmed && !searching && searchNotice && (
        <p role="status" className="ds-caption" style={{ marginTop: "var(--ds-space-sm)" }}>
          {searchNotice}
        </p>
      )}

      {trimmed && !searching && candidates.length === 0 && !searchError && !searchNotice && (
        <p className="ds-caption" style={{ marginTop: "var(--ds-space-sm)" }}>
          {domestic
            ? "검색 조건에 맞는 국내 주식 종목이 없습니다."
            : "검색 조건에 맞는 LS증권 미국 주식 종목이 없습니다."}
        </p>
      )}

      {isOpen && (
        // 결과는 최대 10~30건이라 표보다 행 리스트가 읽기 쉽다. 넘치면 이 박스만 스크롤.
        <div
          id={listboxId}
          role="listbox"
          aria-label={domestic ? "국내 주식 검색 결과" : "미국 주식 검색 결과"}
          style={{
            marginTop: "var(--ds-space-sm)",
            maxHeight: 260,
            overflowY: "auto",
            border: "1px solid var(--ds-hairline)",
            borderRadius: "var(--ds-radius-md)",
          }}
        >
          {candidates.map((candidate, index) => {
            const isActive = activeIndex === index;
            return (
              <div
                key={`${candidate.exchange}:${candidate.key}`}
                id={getOptionId(index)}
                role="option"
                aria-selected={isActive}
                onMouseEnter={() => setActiveIndex(index)}
                className="ds-row"
                style={{
                  justifyContent: "space-between",
                  padding: "var(--ds-space-xs) var(--ds-space-sm)",
                  borderBottom: "1px solid var(--ds-hairline)",
                  background: isActive ? "var(--ds-surface-sunken)" : undefined,
                }}
              >
                <div className="ds-row" style={{ minWidth: 0 }}>
                  <span className="ds-num ds-data-md" style={{ fontWeight: 600 }}>
                    {candidate.code}
                  </span>
                  <span
                    className="ds-data-md"
                    style={{
                      overflow: "hidden",
                      textOverflow: "ellipsis",
                      whiteSpace: "nowrap",
                    }}
                  >
                    {candidate.name}
                  </span>
                  <span className="ds-badge ds-badge--muted">{candidate.exchange}</span>
                  {candidate.sector && (
                    <span className="ds-caption">{candidate.sector}</span>
                  )}
                </div>
                <button
                  type="button"
                  className="ds-btn ds-btn--sm ds-btn--primary"
                  disabled={disabled || candidate.already}
                  onClick={() => onAdd(candidate)}
                >
                  <ListPlus className="ds-icon ds-icon--sm" />
                  {candidate.already ? "구독 중" : "추가"}
                </button>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
