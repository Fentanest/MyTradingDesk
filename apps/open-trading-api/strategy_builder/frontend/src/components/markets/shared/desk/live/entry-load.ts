import type { DeskDomainPatch } from './types';

/** One KR selection generation. HTTP completion alone never proves a displayed value. */
export type DeskEntryState = {
  context: string; key: string; generation: number; code: string; session: string; timeframe: string;
  chart: 'pending' | 'backfill' | 'display' | 'done'; quote: 'pending' | 'display' | 'done';
  chartAt: number; quoteValue: number | null; chartApplied: boolean; quoteAdopted: boolean;
};
export function newDeskEntry(context: string, generation: number, code: string, session: string, timeframe: string): DeskEntryState {
  return { context, key: `${context}#${generation}`, generation, code, session, timeframe,
    chart: 'pending', quote: 'pending', chartAt: 0, quoteValue: null, chartApplied: false, quoteAdopted: false };
}
export function deskEntryReady(entry: DeskEntryState): boolean {
  return (entry.chart === 'done' || entry.chartApplied) && (entry.quote === 'done' || entry.quoteAdopted);
}
export function settleDeskEntry(entry: DeskEntryState, domain: string, patch?: DeskDomainPatch, at = Date.now()): DeskEntryState {
  if (domain === 'candles' && (entry.chart === 'pending' || entry.chart === 'backfill') && !patch?.retainOverlay) {
    const display = !!patch?.overlay.candles?.length && !patch.quoteError;
    return { ...entry, chart: display ? 'display' : 'done', chartAt: at };
  }
  if (domain === 'quote' && entry.quote === 'pending') {
    const value = patch?.overlay.watchlist?.find(row => row.code === entry.code)?.price;
    return { ...entry, quote: !patch?.quoteError && value != null && value > 0 ? 'display' : 'done',
      quoteValue: value != null && value > 0 ? value : null };
  }
  return entry;
}
export type DeskEntryDisplay = {
  code?: string | null; session?: string | null; timeframe?: string; at?: number; count?: number;
  axis?: string | null; value?: number; source?: string;
};
export function acceptDeskEntryDisplay(entry: DeskEntryState, key: string, kind: 'chart' | 'quote', data: DeskEntryDisplay): DeskEntryState {
  if (key !== entry.key || data.code !== entry.code) return entry;
  if (kind === 'chart' && !entry.chartApplied && entry.chart === 'display' && data.session === entry.session &&
      data.timeframe === entry.timeframe && (data.at ?? 0) >= entry.chartAt && (data.count ?? 0) > 0) {
    return { ...entry, chartApplied: true };
  }
  if (kind === 'quote' && !entry.quoteAdopted && (data.value ?? 0) > 0 &&
      (data.axis === entry.session || (entry.quote === 'display' && data.value === entry.quoteValue && data.source === 'quote'))) {
    return { ...entry, quoteAdopted: true };
  }
  return entry;
}
