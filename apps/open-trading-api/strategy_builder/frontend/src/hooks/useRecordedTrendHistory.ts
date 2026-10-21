"use client";

import { screenText } from "@/lib/api/client";
import { useCallback, useEffect, useRef, useState } from "react";
import {
  getRecordedTrendHistory,
  type RecordedTrendHistoryData,
  type RecordedTrendMarket,
  type RecordedTrendPoint,
  type RecordedTrendSession,
} from "@/lib/api/trend-recorder";

type RecordedTrendHistoryState = {
  dates: string[];
  selectedDate: string | null;
  points: RecordedTrendPoint[] | null;
  loading: boolean;
  error: string | null;
};

export function useRecordedTrendHistory({
  market,
  symbol,
  session,
  exchange,
  enabled = true,
}: {
  market: RecordedTrendMarket;
  symbol: string;
  session?: RecordedTrendSession;
  exchange?: string;
  enabled?: boolean;
}) {
  const [state, setState] = useState<RecordedTrendHistoryState>({
    dates: [],
    selectedDate: null,
    points: null,
    loading: false,
    error: null,
  });
  const [requestedDate, setRequestedDate] = useState<string | null>(null);
  const requestRef = useRef(0);
  // Per-date cache so re-clicking an already-viewed date in 기록 보기 is instant
  // instead of refetching. Cleared when the symbol/market/session changes (below).
  const cacheRef = useRef<Map<string, RecordedTrendHistoryData>>(new Map());

  const applyData = useCallback((data: RecordedTrendHistoryData) => {
    setState({
      dates: data.dates ?? [],
      selectedDate: data.selected_date ?? null,
      points: data.series?.points ?? null,
      loading: false,
      error: null,
    });
    if (data.selected_date) {
      setRequestedDate(data.selected_date);
    }
  }, []);

  const fetchHistory = useCallback(async (date?: string | null) => {
    if (!enabled || !symbol) {
      setState({
        dates: [],
        selectedDate: null,
        points: null,
        loading: false,
        error: null,
      });
      return;
    }

    const cacheKey = date ?? "__latest__";
    const cached = cacheRef.current.get(cacheKey);
    if (cached) {
      requestRef.current += 1; // cancel any in-flight request
      applyData(cached);
      return;
    }

    const requestId = requestRef.current + 1;
    requestRef.current = requestId;
    setState((previous) => ({
      ...previous,
      loading: true,
      error: null,
    }));

    try {
      const response = await getRecordedTrendHistory({
        market,
        symbol,
        session,
        exchange,
        date: date ?? undefined,
      });
      if (requestId !== requestRef.current) {
        return;
      }

      const data: RecordedTrendHistoryData | undefined =
        response.status === "success" ? response.data : undefined;
      if (data) {
        cacheRef.current.set(cacheKey, data);
        if (data.selected_date) {
          cacheRef.current.set(data.selected_date, data);
        }
        applyData(data);
      } else {
        setState({
          dates: [],
          selectedDate: null,
          points: null,
          loading: false,
          error: response.status === "error" ? screenText(response.message, "기록 조회 실패") : null,
        });
      }
    } catch (error) {
      if (requestId !== requestRef.current) {
        return;
      }
      setState((previous) => ({
        ...previous,
        loading: false,
        error: screenText(error instanceof Error ? error.message : "", "기록 조회 실패"),
      }));
    }
  }, [applyData, enabled, exchange, market, session, symbol]);

  useEffect(() => {
    // Symbol/market/session changed → drop the previous symbol's cached dates.
    cacheRef.current.clear();
    setRequestedDate(null);
    void fetchHistory(null);
  }, [fetchHistory]);

  const selectDate = useCallback((date: string) => {
    setRequestedDate(date);
    void fetchHistory(date);
  }, [fetchHistory]);

  return {
    ...state,
    requestedDate,
    selectDate,
    refresh: fetchHistory,
  };
}
