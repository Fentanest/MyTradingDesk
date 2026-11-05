import type { IndexDef, TileSnapshot } from "@/lib/boards/indices-data";

/** 공급자 입력만 달리하고 요청 중복·숨김·종료 후 응답 처리는 함께 적용한다. */
export function loadIndexTiles(
  definitions: IndexDef[],
  refreshMs: number,
  fetchTile: (definition: IndexDef, mode?: string) => Promise<TileSnapshot>,
  mode: string | undefined,
  apply: (definitions: IndexDef[], results: PromiseSettledResult<TileSnapshot>[]) => void,
): () => void {
  let cancelled = false;
  let request = 0;
  let pending = false;
  const load = async () => {
    if (pending || cancelled) return;
    pending = true;
    const generation = ++request;
    const results = await Promise.allSettled(definitions.map(definition => fetchTile(definition, mode)));
    pending = false;
    if (!cancelled && generation === request) apply(definitions, results);
  };
  void load();
  const timer = window.setInterval(() => {
    if (document.visibilityState !== "hidden") void load();
  }, refreshMs);
  return () => {
    cancelled = true;
    window.clearInterval(timer);
  };
}
