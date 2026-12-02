"use client";

/**
 * 구독 설정(관심종목 추가/삭제) 보드 — 정식 화면 `/markets/watchlist`.
 * design-preview 프리뷰 판을 승격해 구 구독 설정 래퍼 화면을 대체했다(구 화면은 삭제됨).
 *
 * 실데이터: GET/POST `/api/markets/watchlists/domestic`·`/overseas`.
 * 이 화면의 추가/삭제는 **실제로 저장된다** — 주문이 아니라 사용자 구독 설정이고,
 * 구독 설정 화면이 쓰는 엔드포인트다.
 * 주문·계좌 변경 API 는 호출하지 않는다.
 *
 * 게이트웨이가 죽어 있으면 목록을 비우고 '서버 응답 없음'을 보여주며 저장을 막는다.
 */

import { RefreshCw } from "@/generated/frontend-shared/ui/icons";
import { BoardShell } from "@/components/board/BoardShell";
import { formatSyncTime } from "@/lib/boards/live-boards";
import { useDsTheme } from "@/components/board/use-ds-theme";
import { WatchlistAddPanel } from "./WatchlistAddPanel";
import { WatchlistCapacityNotice, WatchlistListPanel } from "./WatchlistListPanel";
import {
  filterRows,
  useWatchlistPreview,
  type WatchlistMarketTab,
} from "./watchlist-preview-model";

const MARKET_TABS: ReadonlyArray<{ value: WatchlistMarketTab; label: string }> = [
  { value: "domestic", label: "국내 주식 구독" },
  { value: "overseas", label: "미국 주식 구독" },
];

export default function MarketsWatchlistPage() {
  const [theme, toggleTheme] = useDsTheme();
  const state = useWatchlistPreview();
  const { board, live, tab, saving } = state;

  const visibleRows = filterRows(state.rows, state.filter);
  const mutationBlocked = !live || saving;

  const status = (
    <span className="ds-row" style={{ gap: 8, flexWrap: "wrap" }}>
      {live && board.ok ? (
        <span className="ds-badge">
          <span className="ds-dot ds-dot--live" />
          {formatSyncTime(board.syncedAt)} 갱신
        </span>
      ) : live ? (
        <span className="ds-badge ds-badge--muted">
          <span className="ds-dot ds-dot--warn" />
          {formatSyncTime(board.syncedAt)} 갱신 · 재시도 중
        </span>
      ) : (
        <span className="ds-badge ds-badge--muted">
          <span className="ds-dot ds-dot--idle" />
          {board.loading ? "불러오는 중" : "서버 응답 없음"}
        </span>
      )}
      {saving && (
        <span className="ds-badge ds-badge--muted">
          <span className="ds-dot ds-dot--warn" />
          저장 중
        </span>
      )}
      <button
        className="ds-btn ds-btn--sm ds-btn--utility"
        onClick={state.refresh}
        disabled={board.loading || saving}
      >
        <RefreshCw className="ds-icon ds-icon--sm" />
        새로고침
      </button>
    </span>
  );

  return (
    <BoardShell
      title="구독 설정"
      subtitle="관심종목 추가·삭제"
      active="/markets/watchlist"
      theme={theme}
      onToggleTheme={toggleTheme}
      status={status}
    >
      <div className="ds-card">
        <span className="ds-eyebrow">구독목록 관리</span>
        <p
          className="ds-data-lg"
          style={{ fontWeight: 600, marginTop: "var(--ds-space-xxs)" }}
        >
          내 구독 종목을 직접 구성합니다.
        </p>
        <p className="ds-caption" style={{ marginTop: "var(--ds-space-xxs)" }}>
          국내 주식과 미국 주식 구독 목록을 분리해서 관리하고, 현재 목록에서 바로 제거할 수
          있습니다. 변경한 목록은 저장되며, 열려 있는 시세 화면에도 반영됩니다.
        </p>

        <div className="ds-row" style={{ marginTop: "var(--ds-space-sm)" }}>
          {MARKET_TABS.map(({ value, label }) => (
            <button
              key={value}
              type="button"
              onClick={() => state.setTab(value)}
              className={`ds-btn ds-btn--sm ds-btn--pill ${
                tab === value ? "ds-btn--primary" : "ds-btn--utility"
              }`}
            >
              {label}
            </button>
          ))}
          {live && !state.configured && (
            <span className="ds-badge ds-badge--muted">
              아직 등록한 관심종목이 없습니다
            </span>
          )}
        </div>

        <hr className="ds-divider" />

        <p className="ds-hint">
          실시간 구독 용량을 넘는 관심종목은 시세를 실시간으로 받지 못하며 목록과 시스템 현황에 표시됩니다.
        </p>
        <WatchlistCapacityNotice tab={tab} rows={state.rows} overflow={state.overflow} capacityUnavailable={state.capacityUnavailable} />
      </div>

      {state.notice && (
        <div className="ds-toast">
          <span
            className={`ds-dot ${
              state.notice.tone === "ok"
                ? "ds-dot--live"
                : state.notice.tone === "error"
                  ? "ds-dot--danger"
                  : "ds-dot--warn"
            }`}
          />
          <span>{state.notice.text}</span>
        </div>
      )}

      {!live && board.error && (
        <p className="ds-caption" style={{ color: "var(--ds-down-text)" }}>
          구독 목록 조회 실패 — {board.error} (20초 간격으로 자동 재시도)
        </p>
      )}

      <WatchlistAddPanel
        tab={tab}
        query={state.query}
        onQueryChange={state.setQuery}
        candidates={state.candidates}
        searching={state.searching}
        searchError={state.searchError}
        searchNotice={state.searchNotice}
        disabled={mutationBlocked}
        onAdd={state.addCandidate}
      />

      <WatchlistListPanel
        tab={tab}
        rows={visibleRows}
        overflow={state.overflow}
        totalCount={state.rows.length}
        filter={state.filter}
        onFilterChange={state.setFilter}
        live={live}
        disabled={mutationBlocked}
        onRemove={state.removeRow}
      />
    </BoardShell>
  );
}
