import { buildApiUrl } from "@/lib/api/client";
import type { CommunityPost, CommunitySource } from "@/lib/api/market";

type CommunityMarketScope = "domestic" | "overseas";

function normalizeString(value: unknown) {
  return typeof value === "string" ? value.trim() : "";
}

function normalizeNumber(value: unknown) {
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
}

function normalizeStringArray(value: unknown) {
  if (!Array.isArray(value)) {
    return [] as string[];
  }
  return value
    .map((item) => normalizeString(item))
    .filter((item) => item.length > 0);
}

function normalizeCommunityPost(value: unknown): CommunityPost | null {
  if (!value || typeof value !== "object") {
    return null;
  }

  const row = value as Record<string, unknown>;
  const title = normalizeString(row.title);
  if (!title) {
    return null;
  }

  return {
    id: normalizeString(row.id) || undefined,
    title,
    author: normalizeString(row.author) || undefined,
    topic: normalizeString(row.topic) || undefined,
    written_at: normalizeString(row.written_at) || undefined,
    url: normalizeString(row.url) || undefined,
    excerpt: normalizeString(row.excerpt) || undefined,
    like_count: normalizeNumber(row.like_count),
    reply_count: normalizeNumber(row.reply_count),
    read_count: normalizeNumber(row.read_count),
    holding_status: normalizeString(row.holding_status) || undefined,
    trade_context: normalizeStringArray(row.trade_context),
    image_urls: normalizeStringArray(row.image_urls),
  };
}

export function normalizeCommunitySources(value: unknown): CommunitySource[] {
  if (!Array.isArray(value)) {
    return [];
  }

  const normalized = value.flatMap((item) => {
      if (!item || typeof item !== "object") {
        return [];
      }

      const row = item as Record<string, unknown>;
      const source = normalizeString(row.source);
      const sourceLabel = normalizeString(row.source_label);
      const status =
        row.status === "ok" || row.status === "empty" || row.status === "unavailable"
          ? row.status
          : "unavailable";

      if (!source || !sourceLabel) {
        return [];
      }

      const posts = Array.isArray(row.posts)
        ? row.posts
            .map((post) => normalizeCommunityPost(post))
            .filter((post): post is CommunityPost => post !== null)
        : [];

      return [{
        source,
        source_label: sourceLabel,
        status,
        note: normalizeString(row.note) || undefined,
        posts,
      } satisfies CommunitySource];
    });

  return normalized;
}

export function getCommunityImageProxyUrl(
  market: CommunityMarketScope,
  imageUrl: string,
) {
  const scopePath =
    market === "domestic"
      ? "/api/domestic-stock/quote/community-media"
      : "/api/overseas-stock/quote/community-media";
  const params = new URLSearchParams({ url: imageUrl });
  return buildApiUrl(`${scopePath}?${params.toString()}`);
}
