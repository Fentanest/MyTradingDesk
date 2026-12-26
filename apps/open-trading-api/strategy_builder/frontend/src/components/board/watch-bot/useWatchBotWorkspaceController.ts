"use client";

import {
  useCallback,
  useEffect,
  useMemo,
  useReducer,
  useRef,
  useState,
} from "react";
import {
  deleteWatchBotJob,
  getWatchBotDashboard,
  getWatchBotJob,
  promoteDryJobToLive,
  runWatchBotJobNow,
  setWatchBotKillSwitch,
  startWatchBotJob,
  stopWatchBotJob,
  upsertWatchBotJob,
} from "@/lib/api/watch-bot";
import type {
  UpsertWatchBotJobRequest,
  WatchBotDashboardData,
  WatchBotPersistedJob,
  WatchBotWorkspaceKind,
} from "@/types/watch-bot";
import { useVisiblePolling } from "./useVisiblePolling";
import { watchBotErrorMessage } from "./workspace-display";

const POLL_MS = 15_000;

interface WorkspaceState {
  kind: WatchBotWorkspaceKind;
  dashboard: WatchBotDashboardData | null;
  details: Record<string, WatchBotPersistedJob>;
  selectedJobId: string | null;
  phase: "pending" | "ready" | "failed";
  stale: boolean;
  busy: string | null;
  error: string | null;
  message: string | null;
  syncedAt: number | null;
}

type WorkspaceAction =
  | { type: "refresh-start"; kind: WatchBotWorkspaceKind; background: boolean }
  | {
      type: "refresh-success";
      kind: WatchBotWorkspaceKind;
      dashboard: WatchBotDashboardData;
      detail: WatchBotPersistedJob | null;
      selectedJobId: string | null;
      syncedAt: number;
    }
  | {
      type: "refresh-failure";
      kind: WatchBotWorkspaceKind;
      error: string;
      background: boolean;
    }
  | { type: "select"; kind: WatchBotWorkspaceKind; jobId: string | null }
  | {
      type: "detail";
      kind: WatchBotWorkspaceKind;
      detail: WatchBotPersistedJob;
    }
  | { type: "busy"; kind: WatchBotWorkspaceKind; busy: string | null }
  | { type: "error"; kind: WatchBotWorkspaceKind; error: string | null }
  | { type: "message"; kind: WatchBotWorkspaceKind; message: string | null };

function initialState(
  kind: WatchBotWorkspaceKind,
  selectedJobId: string | null = null,
): WorkspaceState {
  return {
    kind,
    dashboard: null,
    details: {},
    selectedJobId,
    phase: "pending",
    stale: false,
    busy: null,
    error: null,
    message: null,
    syncedAt: null,
  };
}

function reducer(
  state: WorkspaceState,
  action: WorkspaceAction,
): WorkspaceState {
  const base = state.kind === action.kind ? state : initialState(action.kind);
  switch (action.type) {
    case "refresh-start":
      return action.background
        ? base
        : {
            ...base,
            phase: base.dashboard ? base.phase : "pending",
            error: null,
          };
    case "refresh-success":
      return {
        ...base,
        dashboard: action.dashboard,
        selectedJobId: action.selectedJobId,
        details: action.detail
          ? { ...base.details, [action.detail.config.id]: action.detail }
          : base.details,
        phase: "ready",
        stale: false,
        error: null,
        syncedAt: action.syncedAt,
      };
    case "refresh-failure":
      return {
        ...base,
        phase: base.dashboard ? "ready" : "failed",
        stale: Boolean(base.dashboard),
        error: action.error,
      };
    case "select":
      return {
        ...base,
        selectedJobId: action.jobId,
        error: null,
        message: null,
      };
    case "detail":
      return {
        ...base,
        details: { ...base.details, [action.detail.config.id]: action.detail },
      };
    case "busy":
      return { ...base, busy: action.busy };
    case "error":
      return {
        ...base,
        error: action.error,
        message: action.error ? null : base.message,
      };
    case "message":
      return {
        ...base,
        message: action.message,
        error: action.message ? null : base.error,
      };
  }
}

function errorMessage(error: unknown, fallback: string): string {
  return watchBotErrorMessage(error, fallback);
}

export function useWatchBotWorkspaceController(
  kind: WatchBotWorkspaceKind,
  initialJobId: string | null = null,
) {
  const [state, dispatch] = useReducer(reducer, undefined, () =>
    initialState(kind, initialJobId),
  );
  const [liveConfirmed, setLiveConfirmedState] = useState(false);
  const mountedRef = useRef(true);
  const requestVersionRef = useRef(0);
  const refreshPromiseRef = useRef<{
    version: number;
    promise: Promise<void>;
  } | null>(null);
  const selectedRef = useRef<string | null>(initialJobId);
  const actionInFlightRef = useRef<string | null>(null);

  const visibleState = state.kind === kind ? state : initialState(kind);
  const dashboard = visibleState.dashboard;
  const selectedJobId = initialJobId ?? visibleState.selectedJobId;
  selectedRef.current = selectedJobId;

  const refresh = useCallback(
    (background = false, force = false): Promise<void> => {
      if (refreshPromiseRef.current && !force)
        return refreshPromiseRef.current.promise;
      const version = ++requestVersionRef.current;
      dispatch({ type: "refresh-start", kind, background });
      const request = Promise.resolve().then(async () => {
        try {
          const nextDashboard = await getWatchBotDashboard(kind);
          const preferred = selectedRef.current;
          const nextSelected = initialJobId ?? preferred;
          const exists = nextDashboard.jobs.some((job) => job.id === nextSelected);
          const detail = nextSelected && exists
            ? await getWatchBotJob(kind, nextSelected)
            : null;
          if (!mountedRef.current || requestVersionRef.current !== version)
            return;
          dispatch({
            type: "refresh-success",
            kind,
            dashboard: nextDashboard,
            detail,
            selectedJobId: nextSelected,
            syncedAt: Date.now(),
          });
        } catch (error) {
          if (!mountedRef.current || requestVersionRef.current !== version)
            return;
          dispatch({
            type: "refresh-failure",
            kind,
            error: errorMessage(error, "워치봇 조회 실패"),
            background,
          });
        } finally {
          if (refreshPromiseRef.current?.version === version) {
            refreshPromiseRef.current = null;
          }
        }
      });
      refreshPromiseRef.current = { version, promise: request };
      return request;
    },
    [kind, initialJobId],
  );

  useEffect(() => {
    mountedRef.current = true;
    selectedRef.current = initialJobId;
    setLiveConfirmedState(false);
    return () => {
      mountedRef.current = false;
      requestVersionRef.current += 1;
      refreshPromiseRef.current = null;
    };
  }, [kind, initialJobId]);
  useVisiblePolling(refresh, POLL_MS);

  const selectJob = useCallback(
    (jobId: string | null) => {
      selectedRef.current = jobId;
      setLiveConfirmedState(false);
      dispatch({ type: "select", kind, jobId });
      if (!jobId) return;
      const version = requestVersionRef.current;
      void getWatchBotJob(kind, jobId)
        .then((detail) => {
          if (mountedRef.current && requestVersionRef.current === version) {
            dispatch({ type: "detail", kind, detail });
          }
        })
        .catch((error) => {
          if (mountedRef.current && requestVersionRef.current === version) {
            dispatch({
              type: "error",
              kind,
              error: errorMessage(error, "작업 상세 조회 실패"),
            });
          }
        });
    },
    [kind],
  );

  const requireLiveConfirmation = useCallback(
    (action: string) => {
      if (kind === "live-order" && !liveConfirmed) {
        throw new Error(`실계좌 ${action} 전에 실계좌 확인이 필요합니다`);
      }
    },
    [kind, liveConfirmed],
  );

  const runAction = useCallback(
    async (jobId: string, action: "start" | "stop" | "run-now" | "delete") => {
      if (actionInFlightRef.current) return;
      const busy = `${action}:${jobId}`;
      actionInFlightRef.current = busy;
      dispatch({ type: "busy", kind, busy });
      dispatch({ type: "error", kind, error: null });
      try {
        if (action === "start") {
          requireLiveConfirmation("시작");
          await startWatchBotJob(
            kind,
            jobId,
            kind === "live-order" && liveConfirmed,
          );
        } else if (action === "stop") {
          await stopWatchBotJob(kind, jobId);
        } else if (action === "run-now") {
          requireLiveConfirmation("즉시 실행");
          await runWatchBotJobNow(
            kind,
            jobId,
            kind === "live-order" && liveConfirmed,
          );
        } else {
          await deleteWatchBotJob(kind, jobId);
        }
        dispatch({
          type: "message",
          kind,
          message:
            action === "delete" ? "작업을 삭제했습니다" : "요청을 반영했습니다",
        });
        await refresh(true, true);
      } catch (error) {
        dispatch({
          type: "error",
          kind,
          error: errorMessage(error, "작업 처리 실패"),
        });
        throw error;
      } finally {
        actionInFlightRef.current = null;
        setLiveConfirmedState(false);
        dispatch({ type: "busy", kind, busy: null });
      }
    },
    [kind, liveConfirmed, refresh, requireLiveConfirmation],
  );

  const saveJob = useCallback(
    async (request: UpsertWatchBotJobRequest, runAfterSave = false) => {
      dispatch({ type: "busy", kind, busy: `save:${request.id ?? "new"}` });
      dispatch({ type: "error", kind, error: null });
      try {
        if (kind === "live-order" && (request.enabled || runAfterSave)) {
          requireLiveConfirmation("저장 후 실행");
        }
        const saved = await upsertWatchBotJob(kind, {
          ...request,
          live_confirmed: kind === "live-order" ? liveConfirmed : false,
        });
        if (runAfterSave) {
          await startWatchBotJob(
            kind,
            saved.config.id,
            kind === "live-order" && liveConfirmed,
          );
          await runWatchBotJobNow(
            kind,
            saved.config.id,
            kind === "live-order" && liveConfirmed,
          );
        }
        dispatch({
          type: "message",
          kind,
          message: runAfterSave
            ? "저장 후 즉시 실행했습니다"
            : "작업을 저장했습니다",
        });
        selectedRef.current = saved.config.id;
        await refresh(true, true);
        return saved;
      } catch (error) {
        dispatch({
          type: "error",
          kind,
          error: errorMessage(error, "작업 저장 실패"),
        });
        throw error;
      } finally {
        setLiveConfirmedState(false);
        dispatch({ type: "busy", kind, busy: null });
      }
    },
    [kind, liveConfirmed, refresh, requireLiveConfirmation],
  );

  const setKillSwitch = useCallback(
    async (enabled: boolean) => {
      dispatch({ type: "busy", kind, busy: "kill-switch" });
      try {
        await setWatchBotKillSwitch(kind, enabled);
        dispatch({
          type: "message",
          kind,
          message: enabled ? "킬스위치를 켰습니다" : "킬스위치를 해제했습니다",
        });
        await refresh(true, true);
      } catch (error) {
        dispatch({
          type: "error",
          kind,
          error: errorMessage(error, "킬스위치 변경 실패"),
        });
        throw error;
      } finally {
        setLiveConfirmedState(false);
        dispatch({ type: "busy", kind, busy: null });
      }
    },
    [kind, refresh],
  );

  const promote = useCallback(
    async (dryJobId: string) => {
      if (kind !== "live-order")
        throw new Error("실전 작업 화면에서만 실전 전환할 수 있습니다");
      dispatch({ type: "busy", kind, busy: `promote:${dryJobId}` });
      try {
        const created = await promoteDryJobToLive(
          "dry-run",
          "live-order",
          dryJobId,
        );
        dispatch({
          type: "message",
          kind,
          message: `중지된 실전 작업 '${created.config.name}'을 만들었습니다`,
        });
        selectedRef.current = created.config.id;
        await refresh(true, true);
        return created;
      } catch (error) {
        dispatch({
          type: "error",
          kind,
          error: errorMessage(error, "승격 실패"),
        });
        throw error;
      } finally {
        setLiveConfirmedState(false);
        dispatch({ type: "busy", kind, busy: null });
      }
    },
    [kind, refresh],
  );

  const resetLiveConfirmation = useCallback(
    () => setLiveConfirmedState(false),
    [],
  );
  const setLiveConfirmed = useCallback(
    (confirmed: boolean) => setLiveConfirmedState(confirmed),
    [],
  );
  const selectedDetail = selectedJobId
    && dashboard?.jobs.some((job) => job.id === selectedJobId)
    ? (visibleState.details[selectedJobId] ?? null)
    : null;
  const selectedSummary =
    dashboard?.jobs.find((job) => job.id === selectedJobId) ?? null;

  return useMemo(
    () => ({
      kind,
      state: visibleState,
      dashboard,
      selectedJobId,
      selectedSummary,
      selectedDetail,
      liveConfirmed: kind === "live-order" ? liveConfirmed : false,
      setLiveConfirmed,
      resetLiveConfirmation,
      refresh,
      selectJob,
      runAction,
      saveJob,
      setKillSwitch,
      promote,
    }),
    [
      dashboard,
      kind,
      liveConfirmed,
      promote,
      refresh,
      resetLiveConfirmation,
      runAction,
      saveJob,
      selectJob,
      selectedDetail,
      selectedJobId,
      selectedSummary,
      setKillSwitch,
      setLiveConfirmed,
      visibleState,
    ],
  );
}
