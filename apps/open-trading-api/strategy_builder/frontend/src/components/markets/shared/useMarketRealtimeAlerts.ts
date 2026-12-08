"use client";

import { useEffect, useState } from "react";
import {
  getLsMarketStatus,
  getLsRealtimeVI,
  type LsMarketStatus,
  type LsMarketStatusResponse,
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

/** 장운영 스냅샷 — 첫 응답 전(loaded=false)과 조회 실패를 구분한다. */
export type MarketStatusSnapshot = {
  loaded: boolean;
  alerts: LsMarketStatus[];
  entrySafety?: LsMarketStatusResponse["entry_safety"];
  queryFailed: boolean;
};

// 모든 세션 판정의 합집합. sameMarketStatus가 비교하는 고정 좌표이기도 하다.
const MARKET_STATUS_COORDINATES = ["krx:kospi", "krx:kosdaq", "nxt:kospi", "nxt:kosdaq"] as const;

const NO_MARKET_STATUS_SNAPSHOT: MarketStatusSnapshot = {
  loaded: false,
  alerts: [],
  entrySafety: undefined,
  queryFailed: false,
};

// 선택 세션의 실제 확인 대상 좌표. 통합(unified:*)은 KIS 10필드 명세에 종목코드가
// 없어 개별 상장시장 확인이 불가능하므로, UN은 실제 두 거래소(krx·nxt)로 판정한다.
export function marketStatusCoordinates(session: string | null | undefined): string[] {
  switch (session) {
    case "J":
      return ["krx:kospi", "krx:kosdaq"];
    case "NX":
      return ["nxt:kospi", "nxt:kosdaq"];
    default:
      return [...MARKET_STATUS_COORDINATES];
  }
}

type MarketStatusEntry = NonNullable<LsMarketStatusResponse["entry_safety"]>["markets"] extends
  Record<string, infer T> | undefined
  ? T
  : never;

/**
 * KIS MKO0 구독 ACK만 도착하고 아직 운영 프레임은 없는 상태.
 *  · 소켓이 붙어 있고, 현재 세대 등록의 OPSP0000 ACK(ack_at·revision > 0)가 있으며
 *    reason이 운영 프레임 대기일 때만 true.
 * 이 증거가 있으면 "구독 완료·경보 수신 대기"이지 "미등록/실패"가 아니다.
 */
export function isMarketStatusAckedWaiting(entry: MarketStatusEntry | undefined): boolean {
  return (
    entry?.socket?.connected === true &&
    (entry?.registration_ack_at ?? 0) > 0 &&
    (entry?.registration_revision ?? 0) > 0 &&
    entry?.reason === "waiting_for_market_operation_frame"
  );
}

/** 상세 설명에만 표기하는 대기 문구. 상단 칩이 아니라 접힌 설명 영역에 들어간다. */
export const MARKET_STATUS_DETAIL_WAITING = "장운영 경보 수신 대기";

function activeAlertsOf(res: LsMarketStatusResponse): LsMarketStatus[] {
  return (res.markets ?? [])
    .filter((m) => m.sidecar === "on" || m.circuit === "on")
    // HGetAll map order varies between polls; sort so the chip list (and
    // sameMarketStatus) is stable for the same set of alerts.
    .sort((a, b) => {
      const market = a.market.localeCompare(b.market);
      return market !== 0 ? market : (a.axis ?? "").localeCompare(b.axis ?? "");
    });
}

/** 폴 응답 두 개가 화면에 같은 의미인지 비교한다(경보 칩 + 확인 좌표 + 실패). */
export function sameMarketStatus(a: MarketStatusSnapshot, b: MarketStatusSnapshot): boolean {
  if (a === b) {
    return true;
  }
  if (a.loaded !== b.loaded || a.queryFailed !== b.queryFailed) {
    return false;
  }
  if (a.alerts.length !== b.alerts.length) {
    return false;
  }
  for (let i = 0; i < a.alerts.length; i += 1) {
    const x = a.alerts[i];
    const y = b.alerts[i];
    if (x.market !== y.market || x.axis !== y.axis || x.circuit !== y.circuit || x.sidecar !== y.sidecar) {
      return false;
    }
  }
  for (const coordinate of MARKET_STATUS_COORDINATES) {
    const x = a.entrySafety?.markets?.[coordinate];
    const y = b.entrySafety?.markets?.[coordinate];
    if ((x?.state ?? "") !== (y?.state ?? "")) {
      return false;
    }
    if ((x?.measured === true) !== (y?.measured === true)) {
      return false;
    }
    if ((x?.reason ?? "") !== (y?.reason ?? "")) {
      return false;
    }
    // ACK 증거(소켓 연결·등록 ACK·revision)도 화면 의미에 포함한다. 같으면 위
    // reduceMarketStatusSnapshot가 이전 참조를 유지해 배경 갱신 깜빡임이 0이 된다.
    if ((x?.socket?.connected === true) !== (y?.socket?.connected === true)) {
      return false;
    }
    if (((x?.registration_ack_at ?? 0) > 0) !== ((y?.registration_ack_at ?? 0) > 0)) {
      return false;
    }
    if (((x?.registration_revision ?? 0) > 0) !== ((y?.registration_revision ?? 0) > 0)) {
      return false;
    }
  }
  return true;
}

/** 폴 응답을 스냅샷으로 접는다. 의미가 같으면 이전 참조를 그대로 돌려준다. */
export function reduceMarketStatusSnapshot(
  prev: MarketStatusSnapshot,
  res: LsMarketStatusResponse,
): MarketStatusSnapshot {
  const next: MarketStatusSnapshot = {
    loaded: true,
    alerts: activeAlertsOf(res),
    entrySafety: res.entry_safety,
    queryFailed: res.entry_safety_query_failed === true,
  };
  return sameMarketStatus(prev, next) ? prev : next;
}

/**
 * 실제 관측이 없을 때만 true. 관측(state=confirmed·measured=true)이 오면 즉시 false.
 *  · 첫 응답 전(loaded=false)은 초기 마운트 깜빡임을 막기 위해 false.
 *  · 휴장·달력 미확정(모든 대상 좌표 reason=business_date_unconfirmed)은 false.
 *  · 그 밖에 조회 실패 또는 대상 좌표 하나라도 미확인이면 true.
 *  · 구독 ACK만 받고 운영 프레임을 기다리는 좌표(isMarketStatusAckedWaiting)는
 *    "미등록/실패"가 아니므로 미확인으로 치지 않는다(상단 칩 숨김).
 */
export function marketStatusUnverifiedFor(
  status: MarketStatusSnapshot,
  session: string | null | undefined,
): boolean {
  if (!status.loaded) {
    return false;
  }
  const coordinates = marketStatusCoordinates(session);
  const markets = status.entrySafety?.markets ?? {};
  if (status.queryFailed) {
    return true;
  }
  if (coordinates.every((key) => markets[key]?.reason === "business_date_unconfirmed")) {
    return false;
  }
  return !coordinates.every((key) => {
    const entry = markets[key];
    return (entry?.state === "confirmed" && entry?.measured === true) || isMarketStatusAckedWaiting(entry);
  });
}

/**
 * 상세 설명용 대기 문구. 상단 미확인 칩과 경보가 모두 없고, 대상 좌표 하나 이상이
 * 구독 ACK 대기 상태일 때만 `장운영 경보 수신 대기`를 돌려준다. 그 외 null.
 */
export function marketStatusDetailLabelFor(
  status: MarketStatusSnapshot,
  session: string | null | undefined,
): string | null {
  if (
    !status.loaded ||
    status.queryFailed ||
    status.alerts.length > 0 ||
    marketStatusUnverifiedFor(status, session)
  ) {
    return null;
  }
  const markets = status.entrySafety?.markets ?? {};
  const waiting = marketStatusCoordinates(session).some((key) => isMarketStatusAckedWaiting(markets[key]));
  return waiting ? MARKET_STATUS_DETAIL_WAITING : null;
}

/** 폴 한 번을 적용한다. res=null(일시 실패)이면 직전 상태를 그대로 유지한다. */
export function applyMarketStatusPoll(
  prev: MarketStatusSnapshot,
  res: LsMarketStatusResponse | null,
): MarketStatusSnapshot {
  return res === null ? prev : reduceMarketStatusSnapshot(prev, res);
}

/**
 * 장운영정보를 폴링한다. 배경 갱신이 의미상 같으면 이전 참조를 유지해 10초마다
 * 불필요한 재렌더·깜빡임을 막고, 일시적 네트워크 실패는 직전 상태를 덮지 않는다.
 */
export function useMarketStatus(pollMs = 10_000, enabled = true): MarketStatusSnapshot {
  const [value, setValue] = useState<MarketStatusSnapshot>(NO_MARKET_STATUS_SNAPSHOT);

  useEffect(() => {
    if (!enabled) {
      return;
    }
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const tick = async () => {
      let next: LsMarketStatusResponse | null = null;
      try {
        next = await getLsMarketStatus();
      } catch {
        // 일시적 폴 실패: null로 두어 loaded·직전 확인 상태를 유지한다(초기화 금지).
      }
      if (cancelled) {
        return;
      }
      setValue((prev) => applyMarketStatusPoll(prev, next));
      timer = setTimeout(tick, pollMs);
    };

    void tick();
    return () => {
      cancelled = true;
      if (timer) {
        clearTimeout(timer);
      }
    };
  }, [pollMs, enabled]);

  return value;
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

// 첫 응답 전·조회 실패는 모름 — 모든 축 미검증으로 둔다.
const NO_ACTIVE_VIS: ActiveVIs = { byCode: new Map<string, LsRealtimeVI>(), verifiedAxes: new Set<string>() };

// Polls the LS feed for currently-active VIs and returns them keyed by 6-digit code,
// so any stock view can badge a halt with one lookup.
// enabled=false 면 폴을 끈다(국장 전용 버스 — 미장 화면용 스위치).
export function useActiveVIs(pollMs = 8_000, enabled = true): ActiveVIs {
  return usePolledValue(loadActiveVIsByCode, NO_ACTIVE_VIS, pollMs, enabled, NO_ACTIVE_VIS);
}
