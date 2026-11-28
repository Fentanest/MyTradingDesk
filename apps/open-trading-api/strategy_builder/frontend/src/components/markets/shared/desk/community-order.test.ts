import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { COMMUNITY_SOURCE_ORDER, sortCommunitySources } from "./community-order";
import type { DeskCommunitySource } from "./types";

test("B5 community uses market priority inputs and retains unknown order without mutating sources", () => {
  for (const priority of Object.values(COMMUNITY_SOURCE_ORDER)) {
    const names = ["other-a", ...[...priority].reverse(), "other-b"];
    const sources: DeskCommunitySource[] = names.map(source => ({ source, sourceLabel: source, status: "empty", posts: [] }));
    assert.deepEqual(sortCommunitySources(sources, priority).map(source => source.source), [...priority, "other-a", "other-b"]);
    assert.deepEqual(sources.map(source => source.source), names);
  }
});
