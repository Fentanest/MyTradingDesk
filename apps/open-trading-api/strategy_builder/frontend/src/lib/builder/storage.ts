/** Volume is authoritative; cached reads never become replacement writes. */
import { listBuilderCustomStrategies, mutateBuilderCustomStrategy } from "@/lib/api/workspace-state";
import type { StoredStrategy, BuilderState } from "@/types/builder";
import { randomUUID } from "@/lib/random-uuid";
const STORAGE_KEY = "kis2_custom_strategies";

function cache(strategies: StoredStrategy[]) {
  try { localStorage.setItem(STORAGE_KEY, JSON.stringify(strategies)); } catch { /* Cache is optional. */ }
}
function cached(): StoredStrategy[] {
  try { const value = JSON.parse(localStorage.getItem(STORAGE_KEY) || "[]"); return Array.isArray(value) ? value : []; } catch { return []; }
}
export async function loadAllStrategies(): Promise<StoredStrategy[]> {
  try {
    const response = await listBuilderCustomStrategies();
    cache(response.strategies);
    return response.strategies;
  } catch { return cached(); }
}
/** Import page uses strict reads to distinguish confirmed volume from fallback. */
export async function loadConfirmedStrategies(): Promise<StoredStrategy[]> {
  const response = await listBuilderCustomStrategies();
  cache(response.strategies);
  return response.strategies;
}
export async function getStrategy(id: string): Promise<StoredStrategy | null> {
  return (await loadAllStrategies()).find(s => s.id === id) || null;
}
export async function saveStrategy(state: BuilderState, existingId?: string): Promise<StoredStrategy> {
  // A failed GET must abort; never use fallback cache as a write precondition.
  const current = await loadConfirmedStrategies();
  const previous = existingId ? current.find(s => s.id === existingId) : undefined;
  if (existingId && !previous) throw new Error("교체할 전략을 다시 확인해주세요.");
  if (!previous && current.length >= 50) throw new Error("전략은 50개까지 보관할 수 있습니다. 기존 전략을 확인한 뒤 다시 가져와주세요.");
  const now = new Date().toISOString();
  const strategy: StoredStrategy = {
    id: previous?.id || `custom_${randomUUID()}`,
    name: state.metadata.name, createdAt: previous?.createdAt || now, updatedAt: now, state,
  };
  const response = await mutateBuilderCustomStrategy({ strategy, ...(previous ? { expected: previous } : {}) });
  const saved = response.strategies.find(s => s.id === strategy.id);
  if (!saved || JSON.stringify(saved.state) !== JSON.stringify(state)) throw new Error("가져온 전략의 보관 상태를 확인하지 못했습니다. 새로고침해주세요.");
  cache(response.strategies);
  return saved;
}
export async function deleteStrategy(id: string): Promise<boolean> {
  const previous = (await loadConfirmedStrategies()).find(s => s.id === id);
  if (!previous) return false;
  const response = await mutateBuilderCustomStrategy({ delete_id: id, expected: previous });
  cache(response.strategies);
  return !response.strategies.some(s => s.id === id);
}
export function isStorageAvailable(): boolean {
  try { localStorage.setItem("__storage_test__", "1"); localStorage.removeItem("__storage_test__"); return true; } catch { return false; }
}
export function getStorageInfo(): { used: number; count: number } {
  try { const raw = localStorage.getItem(STORAGE_KEY) || "[]"; return { used: new Blob([raw]).size, count: cached().length }; } catch { return { used: 0, count: 0 }; }
}
