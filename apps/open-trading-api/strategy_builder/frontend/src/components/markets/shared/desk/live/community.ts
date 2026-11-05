/**
 * 커뮤니티 라이브 매핑 — context-service community 패널 → `DeskCommunity`.
 *
 * **국장/미장 공용 1개** 매퍼다(`live/financials.ts` 선례).
 *
 * ── 게이트웨이 스크래핑을 걷어낸 이유 ───────────────────────────────────
 * 종전 경로는 게이트웨이의 네이버+토스 스크래핑(`getCommunity`) /
 * 해외 커뮤니티(`getOverseasCommunity`)였다. context-service 는 **같은 두 소스에
 * 씽크풀(`kr_thinkpool.py`)까지 이미 수집**하고 있으므로, 데스크가 패널 쪽을
 * 쓰면 씽크풀이 자연히 따라 들어온다(실측 kr/000660: 네이버 6 · 씽크풀 6 ·
 * 토스 4). 스크래퍼를 하나 더 만들지 않고 소스가 늘어난다.
 *
 * ── 왜 마크다운을 되읽는가(중요) ────────────────────────────────────────
 * `community_entries[]` 에는 **`source` 키가 아예 없다.** 백엔드
 * `panel_meta_content.py:88-146` 의 `extract_community_entries()` 가 그 키를 한
 * 번도 쓰지 않는다(프론트 타입의 `source?: string` 은 미구현 선언이다). 게다가
 * 토스 엔트리는 `Author`/`Topic`/`Stats`/`Holding status` 를 통째로 잃고, 씽크풀
 * 엔트리는 조회/추천/댓글 수를 잃는다 — 전부 마크다운 원문에는 있는 값이다.
 * 국장 3열(토스/네이버/씽크풀)은 소스 구분이 **필수**이므로, 소스 구분과 유실
 * 필드를 동시에 살리기 위해 `## ` 블록을 되읽는다. 헤딩 문자열은 어댑터 코드에
 * 고정돼 있다(`adapters/kr_naver.py`, `kr_thinkpool.py`, `kr_toss.py`).
 * 파싱이 한 건도 못 건지면 엔트리 + **링크 도메인** 분류로 폴백한다.
 *
 * ── 미장 실측(us/NVDA) ─────────────────────────────────────────────────
 *  - `community_entries` 30건은 **전부 StockTwits** 이고 `link` 이 **전건 빈 문자열**
 *    이다(`adapters/us_stocktwits.py` 가 permalink 을 만들지 않는다). `sentiment`
 *    만 국장에 없는 추가 필드다.
 *  - Reddit 은 엔트리로 파싱되지 않고 **마크다운 안에만** 있다
 *    (`r/{sub} — N recent posts …` + `  [YYYY-MM-DD] 제목` + `    body excerpt:`).
 *    역시 글 단위 링크가 없다.
 *  → 두 소스 모두 **원문 permalink 을 지어내지 않는다.** 카드 링크는 소스가 실제로
 *    존재하는 허브(심볼 스트림 / 서브레딧)로 보내고, 그 사실을 소스 note 에 적는다.
 */

import type { ContextPanelMeta } from "@/lib/api/context";
import type { DeskCommunity, DeskCommunityPost, DeskCommunitySource } from "../types";
import {
  formatIsoClock,
  decodeEntities,
  formatShortClock,
  formatShortDate,
  keyValueLines,
  loadContextPanel,
  markdownBlocks,
  markdownItems,
  panelEntries,
  panelNotes,
  panelSource,
  parsePanelTime,
  type ContextMarket,
  type MarkdownItem,
} from "./context-panel";
import type { DeskDomainPatch } from "./types";

/* ── 소스 정의 ─────────────────────────────────────────────────────────── */

type CommunityEntry = NonNullable<ContextPanelMeta["community_entries"]>[number];

type SourceSpec = {
  /** `DeskCommunitySource.source` — 패널 스티커 팔레트 키와 같아야 한다. */
  slug: "toss" | "naver" | "thinkpool" | "stocktwits" | "reddit";
  label: string;
  /** `## ` 헤딩 매칭(어댑터 코드에 고정된 문자열). */
  heading: RegExp;
  /** `sources[]` 디스크립터 매칭(수집 상태·건수의 근거). */
  descriptor: RegExp;
  /** 엔트리 폴백 분류용 링크 호스트. */
  host: RegExp;
};

/** 국장 3열 순서 — 토스 / 네이버 / 씽크풀. */
const KR_SOURCES: SourceSpec[] = [
  {
    slug: "toss",
    label: "토스 커뮤니티",
    heading: /^Toss Securities community/i,
    descriptor: /toss/i,
    host: /(^|\.)tossinvest\.com$/i,
  },
  {
    slug: "naver",
    label: "네이버 종토방",
    heading: /^Naver stock discussion/i,
    descriptor: /naver/i,
    host: /(^|\.)naver\.com$/i,
  },
  {
    slug: "thinkpool",
    label: "씽크풀 토론",
    heading: /^ThinkPool stock discussion/i,
    descriptor: /thinkpool/i,
    host: /(^|\.)thinkpool\.com$/i,
  },
];

/* ── 값 파서 ───────────────────────────────────────────────────────────── */

function toCount(raw: string | undefined): number | undefined {
  if (raw == null) return undefined;
  const n = Number(raw.replace(/[,\s]/g, ""));
  return Number.isFinite(n) ? n : undefined;
}

/** `2026-08-04 00:58` / `08/03` → 표시용. 해석 못 하면 원문 그대로 남긴다. */
function writtenLabel(raw: string | undefined): string {
  const text = (raw ?? "").trim();
  const ms = parsePanelTime(text);
  return ms == null ? text : formatShortClock(ms);
}

/** Optional provider fields sometimes encode an absent value as Python/JSON text. */
function optionalCommunityText(raw: string | undefined): string | undefined {
  const text = (raw ?? "").trim();
  return !text || /^(none|null|undefined)$/i.test(text) ? undefined : text;
}

/** 토스 보유상태 코드 → 화면 문구. 모르는 값은 원문 그대로 둔다. */
function holdingLabel(raw: string | undefined): string | undefined {
  const text = optionalCommunityText(raw);
  if (!text) return undefined;
  if (/^holding$/i.test(text)) return "보유중";
  if (/^sold$/i.test(text)) return "매도함";
  if (/^watching$/i.test(text)) return "관심";
  return text;
}

function hostOf(link: string): string {
  try {
    return new URL(link).hostname;
  } catch {
    return "";
  }
}

/** 정렬용 보조 필드가 붙은 글 — 화면 계약(`DeskCommunityPost`)으로 내보내기 전에 뗀다. */
type SortedPost = DeskCommunityPost & { sortAt: number };

/**
 * `### 글` 블록 하나 → 커뮤니티 글.
 *
 * 소스마다 실리는 불릿이 다르다(실측):
 *  - 네이버:  Writer / Written at / Link / Content excerpt
 *  - 씽크풀:  Writer / Written at / Views / Recs / Opposes / Comments / Link / Content excerpt
 *  - 토스:    Author / Topic / Written at / Link / Stats(likes|replies|reads) /
 *            Holding status / Content excerpt
 */
function postFromItem(item: MarkdownItem): SortedPost | null {
  const f = item.fields;
  const title = item.title.trim();
  if (!title) return null;

  const post: SortedPost = {
    sortAt: parsePanelTime(f.get("Written at")) ?? -1,
    title,
    author: (f.get("Writer") ?? f.get("Author") ?? "").trim() || undefined,
    topic: optionalCommunityText(f.get("Topic")),
    writtenAt: writtenLabel(f.get("Written at")),
    url: (f.get("Link") ?? "").trim(),
    excerpt: decodeEntities((f.get("Content excerpt") ?? "").trim()) || undefined,
    holdingStatus: holdingLabel(f.get("Holding status")),
  };

  // 토스: `Stats: likes=12 | replies=3 | reads=720`
  const stats = f.get("Stats");
  if (stats) {
    post.likeCount = toCount(/likes=(-?\d+)/.exec(stats)?.[1]);
    post.replyCount = toCount(/replies=(-?\d+)/.exec(stats)?.[1]);
    post.readCount = toCount(/reads=(-?\d+)/.exec(stats)?.[1]);
  }
  // 씽크풀: `Views / Recs / Opposes / Comments: 7 / 0 / 0 / 0`
  const counters = f.get("Views / Recs / Opposes / Comments");
  if (counters) {
    const parts = counters.split("/").map((s) => s.trim());
    post.readCount = toCount(parts[0]);
    post.likeCount = toCount(parts[1]);
    post.replyCount = toCount(parts[3]);
  }
  return post;
}

/**
 * `###` 앞의 블록 직속 불릿에서 상태/안내를 뽑는다.
 *
 * 토스는 **불안정하다** — 같은 날에도 로그인 export 가 필요하다며
 * `- Status: unavailable` 안내만 오는 회차가 있다(실측). 그 회차의 3열 중 토스
 * 열은 "이번 수집에서 비었음"을 정직하게 보여 줘야 하므로, 블록이 스스로 밝힌
 * 상태를 그대로 끌어올린다.
 */
function blockState(body: string): { status?: string; note?: string } {
  const head = body.split(/^###\s/m)[0] ?? "";
  const kv = keyValueLines(head.replace(/^(Status|Note|Details):/gm, "- $1:"));
  const status = kv.get("Status")?.trim();
  const note = kv.get("Note")?.trim();
  if (!status && !note) return {};
  const label =
    status && /unavailable/i.test(status)
      ? "다음 갱신 때 다시 수집"
      : status
        ? `상태: ${status}`
        : undefined;
  return { status, note: [label, note].filter(Boolean).join(" — ") || undefined };
}

function sourceStatus(
  posts: DeskCommunityPost[],
  declaredStatus: string | undefined,
  descriptorStatus: string | undefined,
): DeskCommunitySource["status"] {
  if (posts.length > 0) return "ok";
  // 블록이 스스로 "unavailable" 이라고 밝혔으면 그 말을 믿는다(연동 불가 배지).
  if (declaredStatus && /unavailable|error/i.test(declaredStatus)) return "unavailable";
  if (descriptorStatus === "ok" || descriptorStatus === "empty") return "empty";
  return "unavailable";
}

/**
 * 최신 글이 위로. 소스마다 정렬 규칙이 다르다(실측: 네이버는 최신순, 토스는
 * 뒤섞여 온다) — 열끼리 나란히 읽는 배치라 세 열의 시간축을 같게 맞춘다.
 * 시각을 못 읽은 글은 원래 순서대로 뒤에 남는다.
 */
function sortPosts(posts: SortedPost[]): DeskCommunityPost[] {
  return [...posts]
    .sort((a, b) => b.sortAt - a.sortAt)
    .map((post) => {
      const stripped: DeskCommunityPost & { sortAt?: number } = { ...post };
      delete stripped.sortAt;
      return stripped;
    });
}

/* ── 국장 ──────────────────────────────────────────────────────────────── */

type Descriptor = { status?: string; refreshedAt?: string; note?: string };

function buildKrSources(
  markdown: string,
  entries: CommunityEntry[],
  descriptorStatus: (spec: SourceSpec) => Descriptor,
): DeskCommunitySource[] {
  const blocks = markdownBlocks(markdown);
  const parsed = new Map<
    SourceSpec["slug"],
    { posts: SortedPost[]; note?: string; declaredStatus?: string }
  >();
  for (const block of blocks) {
    const spec = KR_SOURCES.find((s) => s.heading.test(block.heading));
    if (!spec) continue;
    const posts = markdownItems(block.body)
      .map(postFromItem)
      .filter((p): p is SortedPost => p != null && p.url.length > 0);
    const state = blockState(block.body);
    parsed.set(spec.slug, { posts, note: state.note, declaredStatus: state.status });
  }

  // 폴백 — 마크다운 형태가 바뀌어 한 건도 못 건지면 엔트리를 링크 도메인으로
  // 나눈다. 필드는 줄지만(작성자/조회수 등) 3열 구분은 유지된다.
  const totalParsed = Array.from(parsed.values()).reduce((a, v) => a + v.posts.length, 0);
  if (totalParsed === 0) {
    for (const spec of KR_SOURCES) {
      const posts = entries
        .filter((e) => spec.host.test(hostOf((e.link ?? "").trim())))
        .map<SortedPost>((e) => ({
          sortAt: parsePanelTime(e.published_at) ?? -1,
          title: decodeEntities((e.title ?? "").trim()),
          author: (e.author ?? "").trim() || undefined,
          writtenAt: writtenLabel(e.published_at),
          url: (e.link ?? "").trim(),
          excerpt: decodeEntities((e.excerpt ?? "").trim()) || undefined,
        }))
        .filter((p) => p.title.length > 0);
      const declared = parsed.get(spec.slug);
      parsed.set(spec.slug, { ...declared, posts, note: posts.length > 0 ? "일부 내용" : declared?.note });
    }
  }

  return KR_SOURCES.map((spec) => {
    const hit = parsed.get(spec.slug);
    const posts = sortPosts(hit?.posts ?? []);
    const descriptor = descriptorStatus(spec);
    return {
      source: spec.slug,
      sourceLabel: spec.label,
      status: sourceStatus(posts, hit?.declaredStatus, descriptor.status),
      note: hit?.note ?? descriptor.note,
      refreshedAt: descriptor.refreshedAt,
      posts,
    };
  });
}

/* ── 미장 ──────────────────────────────────────────────────────────────── */

/** `r/{sub}` 블록 파싱 — 미장 Reddit 은 엔트리가 아니라 마크다운에만 있다. */
function parseRedditPosts(markdown: string): SortedPost[] {
  const posts: SortedPost[] = [];
  let sub: string | null = null;
  let last: SortedPost | null = null;
  for (const line of (markdown ?? "").split("\n")) {
    const header = /^r\/([A-Za-z0-9_]+)\s*(?:—|-|:)/.exec(line);
    if (header) {
      sub = header[1];
      last = null;
      continue;
    }
    const head = /^\s{2}\[(\d{4}-\d{2}-\d{2})\]\s*(.+)$/.exec(line);
    if (head && sub) {
      const ms = parsePanelTime(head[1]);
      last = {
        sortAt: ms ?? -1,
        title: decodeEntities(head[2].trim()),
        topic: `r/${sub}`,
        // RSS 는 날짜만 준다 — 없는 시:분을 00:00 으로 지어내지 않는다.
        writtenAt: ms == null ? head[1] : formatShortDate(ms),
        url: `https://www.reddit.com/r/${sub}/`,
      };
      posts.push(last);
      continue;
    }
    const body = /^\s{4}body excerpt:\s*(.+)$/.exec(line);
    if (body && last) last.excerpt = decodeEntities(body[1].trim());
  }
  return posts;
}

function buildUsSources(
  panelMarkdown: string,
  entries: CommunityEntry[],
  ticker: string,
  descriptorStatus: (match: RegExp) => Descriptor,
): DeskCommunitySource[] {
  // StockTwits — 엔트리 전건이 이 소스다. 글 permalink 이 없으므로 카드 링크는
  // 심볼 스트림(실존 페이지)으로 보내고 그 사실을 note 에 적는다.
  const streamUrl = `https://stocktwits.com/symbol/${encodeURIComponent(ticker)}`;
  const stockTwits = sortPosts(
    entries
      .map<SortedPost | null>((e) => {
        const text = decodeEntities((e.excerpt ?? "").trim() || (e.title ?? "").trim());
        if (!text) return null;
        const ms = parsePanelTime(e.published_at);
        const sentiment = (e.sentiment ?? "").trim();
        return {
          sortAt: ms ?? -1,
          title: text,
          author: (e.author ?? "").trim() || undefined,
          // 감성 라벨은 미장 엔트리에만 있는 실데이터다(`no-label` 은 라벨 없음).
          topic: sentiment === "Bearish" ? "하락 전망" : sentiment === "Bullish" ? "상승 전망" : sentiment && sentiment !== "no-label" ? sentiment : undefined,
          writtenAt: ms == null ? (e.published_at ?? "") : formatShortClock(ms),
          url: streamUrl,
        };
      })
      .filter((p): p is SortedPost => p != null),
  );

  const reddit = sortPosts(parseRedditPosts(panelMarkdown));
  const stDesc = descriptorStatus(/stocktwits/i);
  const rdDesc = descriptorStatus(/reddit/i);

  return [
    {
      source: "stocktwits",
      sourceLabel: "StockTwits",
      status: sourceStatus(stockTwits, undefined, stDesc.status),
      note: stockTwits.length > 0 ? "종목 게시판으로 이동합니다" : stDesc.note,
      refreshedAt: stDesc.refreshedAt,
      posts: stockTwits,
    },
    {
      source: "reddit",
      sourceLabel: "Reddit",
      status: sourceStatus(reddit, /<Reddit unavailable\b/i.test(panelMarkdown) ? "unavailable" : undefined, rdDesc.status),
      note: reddit.length > 0 ? "커뮤니티 게시판으로 이동합니다" : rdDesc.note,
      refreshedAt: rdDesc.refreshedAt,
      posts: reddit,
    },
  ];
}

/* ── 매퍼 본체 ─────────────────────────────────────────────────────────── */

export async function fetchContextCommunity(
  market: ContextMarket,
  ticker: string,
  signal?: AbortSignal,
): Promise<DeskDomainPatch> {
  const panel = await loadContextPanel(market, ticker, "community", signal);
  const entries = panelEntries(panel, "community_entries");
  const notes = panelNotes(panel, "커뮤니티");

  // 소스별 상태·갱신 시각은 `sources[]` 디스크립터가 근거다(패널 공통
  // last_refresh_at 과 다를 수 있어 열마다 따로 싣는다).
  const descriptorOf = (match: RegExp) => {
    const found = panelSource(panel, match);
    return {
      status: found?.status,
      refreshedAt: formatIsoClock(found?.last_refresh_at ?? undefined) || undefined,
      note: found ? undefined : "이 수집에는 포함되지 않았습니다",
    };
  };

  const sources =
    market === "kr"
      ? buildKrSources(panel.markdown ?? "", entries, (spec) => descriptorOf(spec.descriptor))
      : buildUsSources(panel.markdown ?? "", entries, ticker, descriptorOf);

  const total = sources.reduce((a, s) => a + s.posts.length, 0);
  if (total === 0 && !["ok", "empty", "partial"].includes(panel.status ?? "")) {
    throw new Error("커뮤니티를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.");
  }

  const empty = sources.filter((s) => s.posts.length === 0).map((s) => s.sourceLabel);
  if (empty.length > 0) notes.push(`이번 수집에서 비어 있음: ${empty.join(" · ")}`);

  const community: DeskCommunity = {
    market: market === "kr" ? "domestic" : "overseas",
    origin: "live",
    refreshedAt: formatIsoClock(panel.last_refresh_at) || "—",
    stale: Boolean(panel.stale_reason) || panel.bundle_status === "stale",
    staleReason: panel.stale_reason ?? null,
    error: null,
    sources,
  };

  return { overlay: { community }, partialNote: notes.join(" · ") || undefined };
}
