/** N14-I projection scheduler.
 *
 * Input changes, server-owned expiry and a low-frequency display refresh wake
 * one flight. While it runs, only the latest configuration is retained. Quote
 * ticks never invalidate it; the server owns display price selection.
 */
export type RevaluationResult<T> = {
  value: T;
  identity: string;
  nextRevaluationAt: string | null;
};

type TimerHandle = ReturnType<typeof setTimeout>;
type Execute<T> = (signal: AbortSignal) => Promise<RevaluationResult<T>>;

export function portfolioRevaluationIdentity(input: {
  request: unknown;
  holdingGeneration: string;
  valuationGeneration: string;
  pricingChangeSequence: number;
  afterCostEnabled: boolean;
  quoteRevision?: unknown; // Ignored even if an older caller still supplies ticks.
}): string {
  const request = input.request && typeof input.request === "object" && !Array.isArray(input.request)
    ? { ...input.request as Record<string, unknown>, pricing_revision_seen: undefined }
    : input.request;
  const { quoteRevision: _quotes, ...identity } = input;
  return JSON.stringify({ ...identity, request });
}

// Use the request's market axes, so absent US holdings cannot invalidate a KR batch.
export function portfolioProjectionScope(request: {
  holding_generation: string;
  venue_axis: string;
  axis_states: readonly { market: string; axis: string }[];
}): string {
  return JSON.stringify([request.holding_generation, request.venue_axis,
    request.axis_states.map(({ market, axis }) => [market, axis])]);
}

function deadlineMillis(value: string): number {
  const parsed = Date.parse(value);
  if (!Number.isFinite(parsed)) return Number.NaN;
  const fraction = value.match(/\.(\d+)(?:Z|[+-]\d{2}:\d{2})$/)?.[1] ?? "";
  // Date.parse truncates sub-millisecond RFC3339 digits. The server deadline
  // is the first invalid instant, so wake at the first representable instant
  // on or after it, never up to 0.999999 ms before it.
  return fraction.length > 3 && /[1-9]/.test(fraction.slice(3)) ? parsed + 1 : parsed;
}

export class PortfolioRevaluationScheduler<T> {
  private inputIdentity = "";
  private generation = 0;
  private timer: TimerHandle | null = null;
  private controller: AbortController | null = null;
  private execute: Execute<T> | null = null;
  private accept: ((value: T, identity: string) => void) | null = null;
  private busy: ((value: boolean) => void) | null = null;

  private refreshIntervalMs = 60_000;

  private failed: ((cause: unknown) => void) | undefined;

  constructor(
    private readonly now: () => number = () => Date.now(),
    private readonly setTimer: (callback: () => void, delay: number) => TimerHandle =
      (callback, delay) => setTimeout(callback, delay),
    private readonly clearTimer: (handle: TimerHandle) => void = (handle) => clearTimeout(handle),
  ) {}

  configure(
    inputIdentity: string,
    execute: Execute<T>,
    accept: (value: T, identity: string) => void,
    busy: (value: boolean) => void,
    failed?: (cause: unknown) => void,
    refreshIntervalMs = 60_000,
  ): boolean {
    this.execute = execute;
    this.accept = accept;
    this.busy = busy;
    this.failed = failed;
    this.refreshIntervalMs = refreshIntervalMs;
    if (inputIdentity === this.inputIdentity) return false;
    this.inputIdentity = inputIdentity;
    this.generation += 1;
    this.cancelTimer();
    if (!inputIdentity) {
      this.controller?.abort();
      busy(false);
    } else if (!this.controller) this.queue(this.generation);
    return true;
  }

  dispose(): void {
    this.generation += 1;
    this.inputIdentity = "";
    this.controller?.abort();
    this.cancelTimer();
    this.busy?.(false);
  }

  private cancelTimer(): void {
    if (this.timer == null) return;
    this.clearTimer(this.timer);
    this.timer = null;
  }

  private queue(generation: number): void {
    this.cancelTimer();
    this.timer = this.setTimer(() => {
      this.timer = null;
      void this.run(generation);
    }, 0);
  }

  private async run(generation: number): Promise<void> {
    if (this.controller || generation !== this.generation || !this.inputIdentity || !this.execute) return;
    const controller = new AbortController();
    this.controller = controller;
    this.busy?.(true);
    try {
      const result = await this.execute(controller.signal);
      if (generation !== this.generation || controller.signal.aborted || !result.identity) return;
      this.accept?.(result.value, result.identity);
      const expiresAt = result.nextRevaluationAt == null ? Number.NaN : deadlineMillis(result.nextRevaluationAt);
      const delay = Number.isFinite(expiresAt)
        ? Math.min(expiresAt - this.now(), this.refreshIntervalMs)
        : this.refreshIntervalMs;
      if (Number.isFinite(delay) && delay > 0) {
        this.timer = this.setTimer(() => {
          this.timer = null;
          this.queue(generation);
        }, delay);
      } else if (Number.isFinite(delay)) {
        // The deadline may elapse while the request is in flight. Accept the
        // response, then queue exactly one fresh server selection immediately;
        // the new response owns the following deadline.
        this.queue(generation);
      }
    } catch (cause) {
      // A cancelled generation must not overwrite the current screen's state.
      if (generation === this.generation && !controller.signal.aborted) {
        this.failed?.(cause);
        this.timer = this.setTimer(() => {
          this.timer = null;
          this.queue(generation);
        }, this.refreshIntervalMs);
      }
    } finally {
      if (this.controller === controller) this.controller = null;
      this.busy?.(false);
      if (generation !== this.generation && this.inputIdentity) this.queue(this.generation);
    }
  }
}
