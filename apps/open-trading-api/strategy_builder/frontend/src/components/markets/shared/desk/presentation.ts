/**
 * 국장/미장 데스크의 표현 계약 — 두 정식 데스크가 같은 골격을 공유한다.
 *
 * 목업 파일에 이 값이 있으면 정식 화면도 목업 모듈을 import해야 하므로, 시장의
 * 고정 사실(세션·통화·기능)을 프리뷰 데이터와 분리한다. 미장 세션 시간표는
 * `shared/us-session.ts` 한 곳에서만 정의하고 여기서는 그 표를 접어 탭을 만든다.
 */

import {
  US_SESSION_WINDOWS,
  usSessionDeskId,
} from "@/components/markets/shared/us-session";
import { formatKrw, formatNumber, nullableDeskNumber } from "@/lib/markets/shared/desk-format";
import type { DeskSession, MarketId, MarketPresentation } from "./types";

const krWon = nullableDeskNumber(formatKrw);
// Quantity consumers add their unit; order/mobile panels already append 주.
const krShares = nullableDeskNumber((n) => formatNumber(Math.round(n)));
const usd = nullableDeskNumber((n) =>
  n.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 }));

// 미장 세션 축·차트 대체 문구의 중립 이름. 종목의 실제 거래소를 모를 때 특정 거래소명을
// 쓰지 않는다(뉴욕·아멕스 종목이 NASDAQ 으로 보이던 문제).
const US_EXCHANGE = "미국";

/** 종목 거래소 코드 -> 화면 이름. 모르는 값은 null(거래소명을 지어내지 않는다). */
export function usExchangeLabel(code: string | null | undefined): string | null {
  switch ((code ?? "").trim().toUpperCase()) {
    case "NAS": return "나스닥";
    case "NYS": return "뉴욕증권거래소";
    case "AMS": return "아멕스";
    default: return null;
  }
}

/** ET 자정 기준 분 → "HH:MM". 1440(자정)은 00:00으로 접힌다. */
function etClock(minuteOfDay: number) {
  const h = Math.floor(minuteOfDay / 60) % 24;
  const m = minuteOfDay % 60;
  return `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}`;
}

/**
 * 주간거래 → 프리마켓 → 정규장 → 애프터마켓 순으로 세션 탭을 만든다.
 * 주간거래가 ET 자정을 넘겨 두 창으로 나뉘므로 같은 code를 한 탭으로 접는다.
 */
function buildUsSessionTabs(): DeskSession[] {
  const first = US_SESSION_WINDOWS[0];
  const last = US_SESSION_WINDOWS[US_SESSION_WINDOWS.length - 1];
  const dayLength = last.endMin;
  const dayStart = first.code === last.code ? last.startMin : 0;
  const rel = (min: number) =>
    min >= dayStart ? min - dayStart : min + dayLength - dayStart;

  type Folded = {
    label: string;
    id: string;
    startMin: number;
    endMin: number;
    relStart: number;
    relEnd: number;
  };
  const folded = new Map<string, Folded>();
  for (const window of US_SESSION_WINDOWS) {
    const relStart = rel(window.startMin);
    const relEnd = relStart + (window.endMin - window.startMin);
    const current = folded.get(window.code);
    if (!current) {
      folded.set(window.code, {
        label: window.label,
        id: usSessionDeskId(window.code),
        startMin: window.startMin,
        endMin: window.endMin,
        relStart,
        relEnd,
      });
      continue;
    }
    if (relStart < current.relStart) {
      current.relStart = relStart;
      current.startMin = window.startMin;
    }
    if (relEnd > current.relEnd) {
      current.relEnd = relEnd;
      current.endMin = window.endMin;
    }
  }

  return [...folded.values()]
    .sort((a, b) => a.relStart - b.relStart)
    .map((window) => ({
      id: window.id,
      label: window.label,
      // 겹치는 구간의 거래소 귀속은 따지지 않고 ET 시각 창만 고지한다.
      axisLabel: `${US_EXCHANGE} · ${window.label} ${etClock(window.startMin)}~${etClock(window.endMin)} ET`,
    }));
}

export const US_SESSION_TABS: DeskSession[] = buildUsSessionTabs();

export const KR_PRESENTATION: MarketPresentation = {
  id: "kr",
  deskLabel: "국내 주식 데스크",
  exchange: "KRX",
  hasFlow: true,
  sessions: [
    { id: "J", label: "정규장", axisLabel: "KRX 정규장" },
    { id: "NX", label: "NXT", axisLabel: "NXT" },
    { id: "UN", label: "통합", axisLabel: "통합(KRX+NXT)" },
  ],
  defaultSession: "UN",
  price: krWon,
  qty: krShares,
  priceMinMove: 1,
  peerLabel: "투자자별 수급 (천주)",
};

export const US_PRESENTATION: MarketPresentation = {
  id: "us",
  deskLabel: "미국 주식 데스크",
  exchange: US_EXCHANGE,
  hasFlow: false,
  sessions: US_SESSION_TABS,
  defaultSession: "regular",
  price: usd,
  qty: (n) => n.toLocaleString("en-US"),
  priceMinMove: 0.01,
  peerLabel: "연장 거래 / 파생",
};

export function presentationForMarket(market: MarketId): MarketPresentation {
  return market === "kr" ? KR_PRESENTATION : US_PRESENTATION;
}
