"use client";

/**
 * 현재 구독 목록 — 코드·종목명·거래소(+미장 섹터)와 제거 버튼.
 * 제거는 곧바로 전량 치환 POST 라서 버튼 문구를 실서비스와 같은 "제거"로 둔다.
 */

import { WATCHLIST_SYMBOL_UNCONFIRMED } from "@/lib/watchlist-normalize";
import { Trash2 } from "@/generated/frontend-shared/ui/icons";
import { useViewportMode } from "@/hooks/useViewportMode";
import Link from "next/link";
import { watchlistOverflowKey, type WatchRow, type WatchlistMarketTab } from "./watchlist-preview-model";

export function WatchlistCapacityNotice({
  tab, rows, overflow, capacityUnavailable,
}: {
  tab: WatchlistMarketTab;
  rows: WatchRow[];
  overflow: ReadonlySet<string> | null;
  capacityUnavailable: boolean;
}) {
  if (capacityUnavailable) {
    return <p className="ds-hint" role="status">실시간 구독 용량을 확인하지 못했습니다.</p>;
  }
  if (!overflow?.size) return null;
  const current = new Set(rows.flatMap((row) => {
    const key = watchlistOverflowKey(row, tab, overflow);
    return key ? [key] : [];
  }));
  return (
    <p className="ds-hint" role="status">
      <span className="ds-badge ds-badge--down">실시간 용량 초과</span>{" "}
      현재 목록 {current.size}종목 · 시스템 전체 {overflow.size}종목 미구독 · <Link href="/system">시스템 현황</Link>
    </p>
  );
}

function WatchlistOverflowBadge({ row, tab, overflow }: Pick<WatchlistListPanelProps, "tab" | "overflow"> & { row: WatchRow }) {
  return watchlistOverflowKey(row, tab, overflow)
    ? <span className="ds-badge ds-badge--down">실시간 미구독 (용량 초과)</span>
    : null;
}

interface WatchlistListPanelProps {
  tab: WatchlistMarketTab;
  rows: WatchRow[];
  overflow: ReadonlySet<string> | null;
  totalCount: number;
  filter: string;
  onFilterChange: (next: string) => void;
  live: boolean;
  /** 게이트웨이 미응답이거나 저장 진행 중이면 제거를 막는다. */
  disabled: boolean;
  onRemove: (row: WatchRow) => void;
}

export function WatchlistListPanel({
  tab,
  rows,
  overflow,
  totalCount,
  filter,
  onFilterChange,
  live,
  disabled,
  onRemove,
}: WatchlistListPanelProps) {
  const domestic = tab === "domestic";
  const mobile = useViewportMode() === "mobile";

  return (
    <div className="ds-card ds-card--flush">
      <div className="ds-card-head" style={{ flexWrap: "wrap" }}>
        <div className="ds-row">
          <span className="ds-data-lg" style={{ fontWeight: 600 }}>
            {domestic ? "현재 구독 중인 국내 주식 종목" : "현재 구독 중인 미국 주식 종목"}
          </span>
          <span className="ds-badge ds-badge--muted">총 {totalCount}개</span>
        </div>
        <input
          className="ds-input"
          value={filter}
          onChange={(event) => onFilterChange(event.target.value)}
          placeholder="현재 목록 필터"
          aria-label="현재 목록 필터"
          style={{ width: 220 }}
        />
      </div>

      {rows.length === 0 ? (
        <div className="ds-empty ds-data-md">
          {!live
            ? "서버 응답이 없어 구독 목록을 불러오지 못했습니다."
            : filter.trim()
              ? "필터에 맞는 구독 종목이 없습니다."
              : "구독 중인 종목이 없습니다. 오른쪽 검색으로 추가하세요."}
        </div>
      ) : mobile ? (
        // WL-05: 모바일은 표 대신 줄 목록 — 제거 버튼이 화면 안에, 같은 줄에 종목명과 함께 보인다.
        <ul style={{ listStyle: "none", margin: 0, padding: 0 }} data-testid="watchlist-mobile-rows">
          {rows.map((row) => (
            <li
              key={row.key}
              style={{ display: "flex", alignItems: "center", gap: 8, padding: "8px 12px", borderTop: "1px solid var(--ds-hairline)" }}
            >
              <div style={{ minWidth: 0, flex: 1 }}>
                <div style={{ fontWeight: 600, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{row.name}</div>
                <div className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                  {[row.code, row.exchange, row.sector, row.symbolUnconfirmed && WATCHLIST_SYMBOL_UNCONFIRMED].filter(Boolean).join(" · ")}
                </div>
                <WatchlistOverflowBadge row={row} tab={tab} overflow={overflow} />
              </div>
              <button
                type="button"
                className="ds-btn ds-btn--sm ds-btn--utility"
                disabled={disabled}
                onClick={() => onRemove(row)}
                aria-label={`${row.name} 구독 제거`}
              >
                <Trash2 className="ds-icon ds-icon--sm" />
                제거
              </button>
            </li>
          ))}
        </ul>
      ) : (
        // ds-table-scroll 은 표에 720px 최소폭을 강제한다 — 여기 표는 4~5열뿐이라
        // 그 최소폭이 오히려 가로 스크롤을 만든다. 자연폭 + 넘칠 때만 스크롤.
        <div style={{ overflowX: "auto" }}>
          <table className="ds-table">
            <thead>
              <tr>
                <th>코드</th>
                <th>종목명</th>
                <th>거래소</th>
                {!domestic && <th>섹터</th>}
                <th className="ds-t-right">구독</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                /* 실응답 매핑: 국장 code→코드(A 접두 제거)/name→종목명/exchange_name→거래소,
                   미국 주식 symbol→코드/name→종목명/exchange→거래소/sector→섹터. */
                <tr key={row.key}>
                  <td className="ds-num" style={{ fontWeight: 600 }}>
                    {row.code}
                  </td>
                  <td>
                    {row.name}{row.symbolUnconfirmed && <div className="ds-data-sm">{WATCHLIST_SYMBOL_UNCONFIRMED}</div>}
                    <WatchlistOverflowBadge row={row} tab={tab} overflow={overflow} />
                  </td>
                  <td>
                    <span className="ds-badge ds-badge--muted">{row.exchange}</span>
                  </td>
                  {!domestic && (
                    <td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>
                      {row.sector || "—"}
                    </td>
                  )}
                  <td className="ds-t-right">
                    <button
                      type="button"
                      className="ds-btn ds-btn--sm ds-btn--utility"
                      disabled={disabled}
                      onClick={() => onRemove(row)}
                      aria-label={`${row.name} 구독 제거`}
                    >
                      <Trash2 className="ds-icon ds-icon--sm" />
                      제거
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
