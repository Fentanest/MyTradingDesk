import type { DeskCommunity, DeskCommunitySource } from "./types";

export const COMMUNITY_SOURCE_ORDER: Record<DeskCommunity["market"], readonly string[]> = {
  domestic: ["toss", "naver", "thinkpool"],
  overseas: ["stocktwits", "reddit"],
};

export function deskCommunityHay(source: DeskCommunitySource): string {
  return `${source.source} ${source.sourceLabel}`.toLowerCase();
}

/** 이름을 모르는 출처끼리는 응답 순서를 유지한다. 입력 배열은 바꾸지 않는다. */
export function sortCommunitySources(sources: DeskCommunitySource[], priority: readonly string[]): DeskCommunitySource[] {
  const rank = (source: DeskCommunitySource) => {
    const index = priority.findIndex(key => deskCommunityHay(source).includes(key));
    return index < 0 ? priority.length : index;
  };
  return [...sources].sort((a, b) => rank(a) - rank(b));
}
