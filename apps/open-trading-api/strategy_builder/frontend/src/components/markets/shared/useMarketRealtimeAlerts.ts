"use client";

import { useEffect, useState } from "react";
import {
  getLsMarketStatus,
  getLsRealtimeVI,
  type LsMarketStatus,
  type LsRealtimeVI,
  type LsRealtimeVIResponse,
} from "@/lib/api/market";

// 공용 폴링 스캐폴딩: setTimeout 체인으로 load를 반복 호출하고, 실패 시 마지막
// 상태를 유지한 채 조용히 다음 tick을 기다린다(bus unavailable — stay quiet).
// load는 모듈 레벨 함수로 넘겨 effect가 pollMs 변경 시에만 재구독되게 한다.
//
// enabled=false 면 폴을 아예 시작하지 않는다 — LS 경보 버스는 국장 전용이라
// 미장 화면에서는 응답이 항상 비는 8~10초 헛폴이 되기 때문이다(규칙 7 — 불필요
// 호출 금지). 꺼진 동안 값은 initial(모듈 상수) 그대로라 참조 identity 도
// 고정된다. 기존 무인자 호출자는 기본값 true 로 동작이 변하지 않는다.
function usePolledValue<T>(
  load: () => Promise<T>,
  initial: T,
  pollMs: number,
  enabled = true,
  onFailure?: T,
): T {
  const [value, setValue] = useState<T>(initial);

  useEffect(() => {
    if (!enabled) {
      return;
    }
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const tick = async () => {
      try {
        const next = await load();
        if (cancelled) {
          return;
        }
        setValue(next);
      } catch {
        // bus unavailable / not configured — keep last state, stay quiet,
        // unless the caller gave a failure value (a confirmation must not
        // outlive a failed read).
        if (!cancelled && onFailure !== undefined) {
          setValue(onFailure);
        }
      } finally {
        if (!cancelled) {
          timer = setTimeout(tick, pollMs);
        }
      }
    };

    void tick();
    return () => {
      cancelled = true;
      if (timer) {
        clearTimeout(timer);
      }
    };
  }, [load, pollMs, enabled, onFailure]);

  return value;
}

async function loadActiveMarketStatusAlerts(): Promise<LsMarketStatus[]> {
  const res = await getLsMarketStatus();
  return (res.markets ?? []).filter(
    (m) => m.sidecar === "on" || m.circuit === "on",
  );
}

export type ActiveVIs = {
  /** 모든 축(KRX·NXT·통합)의 활성 VI — 한 축이라도 발동이면 표시한다. */
  byCode: Map<string, LsRealtimeVI>;
  /** VI 「없음」이 사실인 축(krx·nxt·unified). 없는 축은 미검증이다. */
  verifiedAxes: ReadonlySet<string>;
};

const VI_AXES = ["krx", "nxt", "unified"] as const;
const SESSION_VI_AXIS: Record<string, string> = { J: "krx", NX: "nxt", UN: "unified" };

// md:vi 기록자는 한투 H0ST/NX/UNVIC0 이다(축별). 그 축의 entry_safety.vi 가
// confirmed·measured 가 아니거나 조회가 실패했으면 그 축은 미검증이다.
export function viFeedUnverified(res: LsRealtimeVIResponse, axis: string): boolean {
  const signal = res.entry_safety?.vi?.[axis];
  return res.entry_safety_query_failed === true || signal?.state !== "confirmed" || signal?.measured !== true;
}

/** 선택 세션(J·NX·UN)의 VI 축이 미검증이면 true. 세션을 모르면 미검증. */
export function viUnverifiedFor(vis: ActiveVIs, session: string | null | undefined): boolean {
  const axis = SESSION_VI_AXIS[session ?? ""];
  return axis === undefined || !vis.verifiedAxes.has(axis);
}

async function loadActiveVIsByCode(): Promise<ActiveVIs> {
  const res = await getLsRealtimeVI();
  const next = new Map<string, LsRealtimeVI>();
  for (const vi of res.active ?? []) {
    if (vi.active && !next.has(vi.code)) {
      next.set(vi.code, vi);
    }
  }
  return { byCode: next, verifiedAxes: new Set(VI_AXES.filter((axis) => !viFeedUnverified(res, axis))) };
}

const NO_MARKET_STATUS_ALERTS: LsMarketStatus[] = [];
// 첫 응답 전·조회 실패는 모름 — 모든 축 미검증으로 둔다.
const NO_ACTIVE_VIS: ActiveVIs = { byCode: new Map<string, LsRealtimeVI>(), verifiedAxes: new Set<string>() };

// Polls the LS feed for market-wide 장운영정보 (사이드카/서킷브레이커). Returns the
// markets that currently have an active sidecar or circuit breaker. Self-quiet: an
// empty array means nothing is firing, so the banner stays hidden.
// enabled=false 면 폴을 끈다(국장 전용 버스 — 미장 화면용 스위치).
export function useMarketStatusAlerts(pollMs = 10_000, enabled = true): LsMarketStatus[] {
  return usePolledValue(loadActiveMarketStatusAlerts, NO_MARKET_STATUS_ALERTS, pollMs, enabled);
}

// Polls the LS feed for currently-active VIs and returns them keyed by 6-digit code,
// so any stock view can badge a halt with one lookup.
// enabled=false 면 폴을 끈다(국장 전용 버스 — 미장 화면용 스위치).
export function useActiveVIs(pollMs = 8_000, enabled = true): ActiveVIs {
  return usePolledValue(loadActiveVIsByCode, NO_ACTIVE_VIS, pollMs, enabled, NO_ACTIVE_VIS);
}
