/**
 * 재무 출처 배지 — 국장·미장 공용.
 *
 * context-service `statement_history_groups[].source_diagnostics.source_badge`
 * (예: `"비공식 출처(Yahoo)"`, `"정정 공시 반영"`)를 화면에 그대로 싣는다.
 * 연간/분기는 각자 다른 진단을 가질 수 있으므로, 배지는 **기간 축 단위**로
 * 모아서 표시한다(다른 기간의 출처를 섞지 않는다).
 *
 * 색은 방향색(`.ds-badge--up`/`.ds-badge--down`)을 쓰지 않는다 — 상승/하락이
 * 아니라 자료 출처에 대한 경고·안내다.
 */

import type { ContextPanelMeta } from "@/lib/api/context";

type HistoryGroup = NonNullable<ContextPanelMeta["statement_history_groups"]>[number];

/** 그룹들의 `source_badge`를 trim·중복 제거해 순서대로 모은다. */
export function collectFinancialSourceBadges(groups: readonly HistoryGroup[] | undefined): string[] {
  const badges: string[] = [];
  for (const group of groups ?? []) {
    const badge = group.source_diagnostics?.source_badge?.trim();
    if (!badge || badges.includes(badge)) continue;
    badges.push(badge);
  }
  return badges;
}

export function isUnofficialFinancialSourceBadge(badge: string): boolean {
  return badge.includes("비공식");
}

export function DeskFinancialSourceBadges({ badges }: { badges?: readonly string[] }) {
  const valid = (badges ?? []).map((badge) => badge.trim()).filter(Boolean);
  const unique = valid.filter((badge, index) => valid.indexOf(badge) === index);
  if (unique.length === 0) return null;
  return (
    <>
      {unique.map((badge) =>
        isUnofficialFinancialSourceBadge(badge) ? (
          <span
            key={badge}
            className="ds-badge"
            data-financial-source-badge="unofficial"
            style={{ color: "var(--ds-ink)", borderColor: "var(--ds-warning)" }}
          >
            <span className="ds-dot ds-dot--warn" aria-hidden="true" />
            {badge}
          </span>
        ) : (
          <span key={badge} className="ds-badge ds-badge--muted" data-financial-source-badge="notice">
            {badge}
          </span>
        ),
      )}
    </>
  );
}
