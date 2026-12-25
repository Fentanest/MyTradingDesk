/**
 * 종목 뉴스 라이브 매핑 — context-service headlines 패널 → `DeskNewsItem[]`.
 *
 * **국장/미장 공용 1개** 매퍼다(`live/financials.ts` 선례).
 *
 * ── KIS 헤드라인을 걷어낸 이유 ─────────────────────────────────────────
 * 종전 경로는 국장 `getHeadlines`(KIS), 미장 `getOverseasBreakingNews`(KIS)
 * 였고 **둘 다 원문 링크를 주지 않았다.** 그래서 카드의 제목 링크가
 * `finance.naver.com/item/news.naver?code=…` / `finance.yahoo.com/quote/…/news`
 * 같은 **목록 페이지**로 갔다 — 사용자가 그 기사를 찾아 다시 뒤져야 했다.
 * context-service headlines 는 기사 단위 원문 링크를 싣는다(실측 kr/000660
 * 21건 중 20건 `link` 보유, us/NVDA 32건 전건 보유).
 *
 * ── 실측 스키마(2026-08-04, GET /api/context/{kr|us}/{ticker}/headlines) ──
 *  - 엔트리: `{title, source, published_at, link, excerpt, full_excerpt, link_status}`
 *  - **`sentiment` 필드는 없다.** 국장/미장 둘 다 없다 → `DeskNewsItem.sentiment`
 *    는 채우지 않는다(감성 배지를 지어내지 않는다).
 *  - `published_at` 포맷이 섞인다: 국내 매체 `2026.08.04 00:39`(KST),
 *    해외 와이어/미장 `2026-08-03 13:39 UTC`. 둘 다 파싱해 같은 축에서 정렬한다.
 *  - `source` 는 `조선일보` 같은 매체명이거나 `Bloomberg (global wire)` /
 *    `Invesco (Alpha Vantage)` 처럼 수집 경로가 붙는다. 매체 구성은 빌드마다
 *    바뀌므로 **하드코딩하지 않고** 응답 값을 그대로 보여 준다.
 *  - 섹션 헤딩이 기사로 둔갑한 **쓰레기 엔트리**가 섞인다(국장 1건 실측:
 *    `Global wire coverage for 000660.KS, from …`, link/published_at 전부 빈 값).
 *    원인은 백엔드 `common.py:161-192` 가 `##` 헤딩도 섹션으로 만들기 때문 —
 *    링크와 시각이 **둘 다** 없으면 버린다.
 *  - 링크는 있는데 시각만 없는 기사가 실제로 있다(미장 32건 중 12건 —
 *    Barron's / Insider Monkey). 이건 **버리지 않는다** — 시각만 `—` 로 두고
 *    목록 하단으로 보낸다.
 */

import { hostnameFromOrigin } from "@/generated/frontend-shared/utils/service-links";
import type { DeskNewsItem } from "../types";
import {
  decodeEntities,
  formatShortClock,
  loadContextPanel,
  panelEntries,
  panelNotes,
  parsePanelTime,
  type ContextMarket,
} from "./context-panel";
import type { DeskDomainPatch } from "./types";

/** 카드에 싣는 최대 기사 수 — 표가 스크롤 안에 있어 이 이상은 DOM 낭비다. */
const MAX_HEADLINES = 30;

/** 링크 호스트 — `source` 가 비었을 때만 쓰는 폴백 라벨. */
function hostLabel(link: string): string {
  return hostnameFromOrigin(link).replace(/^www\./, "");
}

export async function fetchContextHeadlines(
  market: ContextMarket,
  ticker: string,
  signal?: AbortSignal,
): Promise<DeskDomainPatch> {
  const panel = await loadContextPanel(market, ticker, "headlines", signal);
  const entries = panelEntries(panel, "headline_entries");
  const notes = panelNotes(panel, "뉴스");

  let dropped = 0;
  let undated = 0;
  let unlinked = 0;
  const rows = entries
    .map((entry) => {
      const link = (entry.link ?? "").trim();
      const title = decodeEntities((entry.title ?? "").trim());
      const at = parsePanelTime(entry.published_at);
      // 링크도 시각도 없는 항목은 기사가 아니라 **섹션 헤딩**이 기사로 둔갑한
      // 것이다(백엔드 `common.py:161-192` 가 `##` 헤딩도 섹션으로 만든다).
      // 실측 kr/000660 의 `Global wire coverage for 000660.KS, from …` 1건.
      if (!title || (!link && at == null)) {
        dropped += 1;
        return null;
      }
      // 발행시각이 없는 기사가 실제로 있다(실측 us/NVDA 32건 중 12건 —
      // Barron's·Insider Monkey 는 링크는 살아 있고 시각만 비어 있다).
      // 시각이 없다는 이유로 **버리지 않는다.** 표기만 `—` 로 두고 뒤로 보낸다.
      if (at == null) undated += 1;
      if (!link) unlinked += 1;
      const excerpt = decodeEntities((entry.excerpt ?? "").trim());
      const item: DeskNewsItem & { sortAt: number } = {
        sortAt: at ?? -1,
        at: at == null ? (entry.published_at ?? "").trim() || "—" : formatShortClock(at),
        source: (entry.source ?? "").trim() || hostLabel(link),
        title,
        // 링크가 없는 건은 `href` 자체를 싣지 않는다 — 빈 문자열을 넣으면 카드가
        // 현재 페이지로 되돌아가는 링크를 그린다. 패널이 요약 다이제스트로 그린다.
        ...(link ? { href: link } : {}),
        // 제목만으로는 무슨 기사인지 모르는 매체가 많다 — 발췌가 있으면 싣는다.
        ...(excerpt && excerpt !== title ? { excerpt } : {}),
        // sentiment 는 소스에 없다 — 넣지 않는다.
      };
      return item;
    })
    .filter((row): row is DeskNewsItem & { sortAt: number } => row != null)
    .sort((a, b) => b.sortAt - a.sortAt)
    .slice(0, MAX_HEADLINES);

  if (rows.length === 0) {
    if (panel.status !== "ok" && panel.status !== "empty") throw new Error("뉴스를 불러오지 못했습니다. 잠시 후 다시 시도해 주세요.");
    return { overlay: { news: [] }, partialNote: "등록된 뉴스가 없습니다." };
  }

  if (dropped > 0) notes.push(`기사가 아닌 섹션 머리글 ${dropped}건 제외`);
  if (unlinked > 0) notes.push(`링크 없음 ${unlinked}건`);
  if (undated > 0) notes.push(`발행시각 미제공 ${undated}건(목록 하단)`);
  const usable = entries.length - dropped;
  if (usable > rows.length) notes.push(`최근 ${rows.length}건만 표시(전체 ${usable}건)`);
  notes.push("감성 태그 미제공");

  const news: DeskNewsItem[] = rows.map((row) => {
    const item: DeskNewsItem & { sortAt?: number } = { ...row };
    delete item.sortAt;
    return item;
  });
  return { overlay: { news }, partialNote: notes.join(" · ") || undefined };
}
