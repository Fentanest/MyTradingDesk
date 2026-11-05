export type SearchState = { partial?: boolean; warning?: string; stale?: boolean; master_fetched_at?: string };
export type SearchLifecycle<T> = {
  onResult?: (result: T) => void;
  isCancelled?: () => boolean;
};

/** Show the first result immediately, retry partial once, and keep it on failure. */
export async function searchWithPartialRetry<T extends SearchState>(
  load: () => Promise<T>,
  { onResult, isCancelled = () => false }: SearchLifecycle<T> = {},
  wait: () => Promise<void> = () => new Promise(resolve => setTimeout(resolve, 1_500)),
): Promise<T> {
  const first = await load();
  if (isCancelled()) return first;
  onResult?.(first);
  if (!first.partial) return first;
  await wait();
  if (isCancelled()) return first;
  try {
    const second = await load();
    if (isCancelled() || second.warning) return first;
    onResult?.(second);
    return second;
  } catch {
    return first;
  }
}
