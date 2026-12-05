// 신 데스크(components/markets/shared/desk/live/kr.ts)가 소비 시작 — S3 구 데스크 철거 목록에서 제외(철거 금지).
// 국장 시간 숫자는 contracts/domestic-session-contract.json의 named boundary가
// 유일한 정본이다. Track A에서 공식 09:00:30 경계를 확인해 종전 backend/desk
// 이중 시간표를 기각했고, 이 파일은 같은 초 단위 사실의 desk projection만 구현한다.
import type { SessionQuoteMarket } from "@/lib/api/market";
import type { SessionAuthority } from "@/lib/api/session-authority";
import domesticSessionContract from "@/generated/domestic-session-contract.json";
import {
  readKstDateTimeParts,
  type KstDateTimeParts,
} from "@/lib/markets/shared/desk-format";

/** KRX/NXT 공통 시간표가 돌려주는 현재 장 상태. */
export type MarketStatus = {
  label: string;
  hint: string;
  regularOpen: boolean;
  nxtOpen: boolean;
  singlePrice: boolean;
  tradeable: boolean;
  orderEntryOnly: boolean;
  executionOpen: boolean;
};

export type SeoulDateTimeParts = KstDateTimeParts;

/** Server-owned session display. This is a label adapter, not an order gate:
 * the venue session being `open` never means the venue is orderable. */
export type ServerMarketStatus = {
  label: string;
  hint: string;
  state: "open" | "closed" | "unknown";
};

const KR_VENUE_STATUS: Record<string, { label: string; hint: string }> = {
  opening_auction: { label: "시가 단일가", hint: "08:50~09:00 시가 단일가 구간입니다." },
  regular: { label: "KRX 정규장", hint: "KRX 정규장이 진행 중입니다." },
  closing_auction: { label: "종가 단일가", hint: "15:20~15:30 종가 단일가 구간입니다." },
  post_offhours_close: { label: "KRX 장후 시간외", hint: "15:40~16:00 종가매매 시간외 구간입니다." },
  post_offhours_single: { label: "KRX 장후 단일가", hint: "16:00~18:00 장후 단일가 구간입니다." },
  krx_aftermarket: { label: "KRX 장후 시간외", hint: "16:00~20:00 KRX 장후 시간외 구간입니다." },
  pre: { label: "NXT 프리마켓", hint: "08:00~08:50 NXT 프리마켓 체결 시간입니다." },
  main: { label: "NXT 메인마켓", hint: "09:00:30~15:20 NXT 메인마켓이 진행 중입니다." },
  restricted_order_entry: { label: "NXT 접수 제한", hint: "NXT는 주문 접수만 가능한 구간입니다." },
  after: { label: "NXT 장후 시간외", hint: "NXT 장후 시간외 체결 구간입니다." },
};

const US_ACTIVE_LABELS: Record<string, string> = {
  daytime: "주간거래",
  premarket: "프리마켓",
  regular: "정규장",
  after: "애프터마켓",
};

const UNKNOWN_REASON_HINTS: Record<string, string> = {
  calendar_unverified: "공식 달력 확인 전이라 장 상태를 확정할 수 없습니다.",
  official_schedule_unverified: "공식 시간표가 아직 공표되지 않아 장 상태를 확정할 수 없습니다.",
  boundary_history_unverified: "경계 확인 증거가 부족해 장 상태를 확정할 수 없습니다.",
  desk_projection_unverified: "통합 시간표 투영을 확인하지 못했습니다.",
  authority_response_invalid: "서버 장 상태 응답을 확인할 수 없습니다.",
  authority_request_failed: "서버 장 상태를 조회하지 못했습니다.",
};

/** The desk UI keeps the same vocabulary that the contract projection used. */
function deskUiLabel(label: string): string {
  return label
    .replaceAll("본장", "정규장")
    .replaceAll("NXT 애프터마켓", "NXT 장후 시간외")
    .replaceAll("NXT 애프터", "NXT 장후 시간외");
}

/** Translate the server authority into the desk badge text. It deliberately
 * takes no clock: a browser wall clock that says "regular session" cannot turn
 * a server holiday/early close into an open session, and an unconfirmed
 * authority stays "미확인" instead of guessing from time of day. */
export function describeServerMarketStatus(
  authority: Readonly<SessionAuthority> | undefined,
): ServerMarketStatus {
  if (!authority) {
    return { label: "미확인", hint: "서버 장 상태를 확인하는 중입니다.", state: "unknown" };
  }
  if (authority.state === "closed") {
    return {
      label: "장 마감",
      hint: authority.reason === "calendar_closed"
        ? "서버 달력 기준 휴장입니다."
        : authority.reason === "outside_session_window"
          ? "정규장·NXT 시간 창 밖입니다."
          : "서버 기준 휴장입니다.",
      state: "closed",
    };
  }
  if (authority.state !== "open" || !authority.active_session) {
    const hint = UNKNOWN_REASON_HINTS[authority.reason] ?? "서버 장 상태를 확인하지 못했습니다.";
    return { label: "미확인", hint, state: "unknown" };
  }
  if (authority.market === "us") {
    const label = US_ACTIVE_LABELS[authority.active_session];
    return label
      ? { label, hint: `${label} 세션입니다.`, state: "open" }
      : { label: "미확인", hint: "서버 세션 단계를 확인하지 못했습니다.", state: "unknown" };
  }
  // UN reports the contract's integrated desk phase; KRX/NXT report venue phases.
  const deskWindow = authority.exchange === "UN"
    ? domesticSessionContract.projections.desk_windows.find((window) => window.code === authority.active_session)
    : undefined;
  if (deskWindow) {
    return { label: deskUiLabel(deskWindow.label), hint: `${deskUiLabel(deskWindow.label)} 구간입니다.`, state: "open" };
  }
  const venue = KR_VENUE_STATUS[authority.active_session];
  if (authority.exchange === "KRX" || authority.exchange === "NXT") {
    return venue
      ? { label: venue.label, hint: venue.hint, state: "open" }
      : { label: "미확인", hint: "서버 세션 단계를 확인하지 못했습니다.", state: "unknown" };
  }
  return { label: "미확인", hint: "서버 통합 세션 단계를 확인하지 못했습니다.", state: "unknown" };
}

export function readSeoulDateTimeParts(date = new Date()): SeoulDateTimeParts {
  return readKstDateTimeParts(date);
}

export function buildSeoulDate(
  date: Pick<SeoulDateTimeParts, "year" | "month" | "day">,
  hour: number,
  minute: number,
  second = 0,
) {
  const year = `${date.year}`.padStart(4, "0");
  const month = `${date.month}`.padStart(2, "0");
  const day = `${date.day}`.padStart(2, "0");
  const hh = `${hour}`.padStart(2, "0");
  const mm = `${minute}`.padStart(2, "0");
  const ss = `${second}`.padStart(2, "0");
  return new Date(`${year}-${month}-${day}T${hh}:${mm}:${ss}+09:00`);
}

export function previousSeoulBusinessDay(date = new Date()) {
  let cursor = buildSeoulDate(readSeoulDateTimeParts(date), 0, 0, 0);
  while (true) {
    cursor = new Date(cursor.getTime() - 24 * 60 * 60 * 1000);
    const { weekday } = readSeoulDateTimeParts(cursor);
    if (weekday !== "Sat" && weekday !== "Sun") {
      return cursor;
    }
  }
}

export function formatApiDate(date: Date) {
  const { year, month, day } = readSeoulDateTimeParts(date);
  return `${year}${`${month}`.padStart(2, "0")}${`${day}`.padStart(2, "0")}`;
}

export function formatApiTime(date: Date) {
  const { hour, minute, second } = readSeoulDateTimeParts(date);
  return `${`${hour}`.padStart(2, "0")}${`${minute}`.padStart(2, "0")}${`${second}`.padStart(2, "0")}`;
}

export function readSeoulClock(date = new Date()) {
  const { weekday, hour, minute, second } = readSeoulDateTimeParts(date);
  return {
    weekday,
    hour,
    minute,
    second,
  };
}

export function describeMarketStatus(date = new Date()): MarketStatus {
  const parts = readSeoulDateTimeParts(date);
  const { weekday, hour, minute, second } = parts;
  const seconds = hour * 3600 + minute * 60 + second;
  const boundaries = domesticSessionContract.boundaries;
  const effectiveFrom = domesticSessionContract.effective_selector.rules[0].effective_from;
  const tradingDate = `${parts.year}-${`${parts.month}`.padStart(2, "0")}-${`${parts.day}`.padStart(2, "0")}`;
  const aftermarketEffective = tradingDate >= effectiveFrom;
  const within = (start: keyof typeof boundaries, end: keyof typeof boundaries) =>
    seconds >= boundaries[start] && seconds < boundaries[end];
  const isWeekend = weekday === "Sat" || weekday === "Sun";
  if (isWeekend) {
    return {
      label: "장 마감",
      hint: "주말에는 정규장과 NXT가 모두 닫혀 있습니다.",
      regularOpen: false,
      nxtOpen: false,
      singlePrice: false,
      tradeable: false,
      orderEntryOnly: false,
      executionOpen: false,
    };
  }

  const nxtPreOpen = within("nxt_pre_open", "nxt_pre_close");
  const openingAuction = within("nxt_pre_close", "krx_regular_open");
  const krxLeadOpen = within("krx_regular_open", "nxt_main_open");
  const krxNxtRegular = within("nxt_main_open", "nxt_close_restriction_open");
  const closingRestriction = within("nxt_close_restriction_open", "nxt_after_order_open");
  const closingPriceAfterOrder = within("nxt_after_order_open", "nxt_after_execution_open");
  const closingPriceAfterExecution = within("nxt_after_execution_open", "closing_price_end");
  const nxtAfterOpen = within("closing_price_end", "nxt_after_close");

  if (nxtPreOpen) {
    return {
      label: "NXT 프리마켓",
      hint: "08:00~08:50 NXT 프리마켓 체결 시간입니다.",
      regularOpen: false,
      nxtOpen: true,
      singlePrice: false,
      tradeable: true,
      orderEntryOnly: false,
      executionOpen: true,
    };
  }
  if (openingAuction) {
    return {
      label: "시가 단일가",
      hint: "08:50~09:00 시가 단일가 체결 구간입니다. 예상체결가와 예상수량 중심으로 봐야 합니다.",
      regularOpen: false,
      nxtOpen: false,
      singlePrice: true,
      tradeable: true,
      orderEntryOnly: true,
      executionOpen: false,
    };
  }
  if (krxLeadOpen) {
    return {
      label: "KRX 정규장",
      hint: "09:00~09:00:30 구간입니다. KRX 정규장이 먼저 열리고 NXT 메인은 09:00:30에 시작합니다.",
      regularOpen: true,
      nxtOpen: false,
      singlePrice: false,
      tradeable: true,
      orderEntryOnly: false,
      executionOpen: true,
    };
  }
  if (krxNxtRegular) {
    return {
      label: "KRX 정규장 + NXT 메인",
      hint: "09:00:30~15:20 KRX 정규장과 NXT 메인마켓이 함께 진행 중입니다.",
      regularOpen: true,
      nxtOpen: true,
      singlePrice: false,
      tradeable: true,
      orderEntryOnly: false,
      executionOpen: true,
    };
  }
  if (closingRestriction) {
    return {
      label: "종가 단일가 · NXT 접수 제한",
      hint: "15:20~15:30 KRX 종가 단일가와 NXT 주문 접수 제한 구간입니다.",
      regularOpen: false,
      nxtOpen: false,
      singlePrice: true,
      tradeable: true,
      orderEntryOnly: true,
      executionOpen: false,
    };
  }
  if (closingPriceAfterOrder) {
    return {
      label: "종가매매 · NXT 장후 시간외 접수",
      hint: "15:30~15:40 종가매매는 진행되고 NXT 장후 시간외 연속 체결은 15:40에 시작합니다.",
      regularOpen: false,
      nxtOpen: false,
      singlePrice: false,
      tradeable: true,
      orderEntryOnly: true,
      executionOpen: true,
    };
  }
  if (closingPriceAfterExecution) {
    return {
      label: "종가매매 + NXT 장후 시간외",
      hint: "15:40~16:00 종가매매와 NXT 장후 시간외 체결이 함께 진행 중입니다.",
      regularOpen: false,
      nxtOpen: true,
      singlePrice: false,
      tradeable: true,
      orderEntryOnly: false,
      executionOpen: true,
    };
  }
  if (nxtAfterOpen) {
    return {
      label: aftermarketEffective ? "KRX + NXT 장후 시간외" : "NXT 장후 시간외",
      hint: aftermarketEffective
        ? "16:00~20:00 KRX와 NXT 장후 시간외 체결이 함께 진행 중입니다."
        : "16:00~20:00 NXT 장후 시간외 체결이 계속되는 시간입니다.",
      regularOpen: false,
      nxtOpen: true,
      singlePrice: false,
      tradeable: true,
      orderEntryOnly: false,
      executionOpen: true,
    };
  }

  return {
    label: "장 마감",
    hint: "현재는 정규장과 NXT 사이 휴장 구간입니다.",
    regularOpen: false,
    nxtOpen: false,
    singlePrice: false,
    tradeable: false,
    orderEntryOnly: false,
    executionOpen: false,
  };
}

export function buildIntradayQueryAnchors(
  market: SessionQuoteMarket,
  now = new Date(),
) {
  const marketStatus = describeMarketStatus(now);
  const currentParts = readSeoulDateTimeParts(now);
  const currentSeoul = buildSeoulDate(
    currentParts,
    currentParts.hour,
    currentParts.minute,
    currentParts.second,
  );
  const previousBusinessDay = previousSeoulBusinessDay(now);
  const previousBusinessParts = readSeoulDateTimeParts(previousBusinessDay);
  const anchors: Date[] = [];
  const seen = new Set<string>();
  const push = (value: Date) => {
    const key = `${formatApiDate(value)}-${formatApiTime(value)}`;
    if (seen.has(key)) {
      return;
    }
    seen.add(key);
    anchors.push(value);
  };
  const sameDayAt = (hour: number, minute: number, second = 0) =>
    buildSeoulDate(currentParts, hour, minute, second);
  const previousDayAt = (hour: number, minute: number, second = 0) =>
    buildSeoulDate(previousBusinessParts, hour, minute, second);

  if (market === "J") {
    if (marketStatus.regularOpen) {
      push(currentSeoul);
    }
    push(sameDayAt(15, 30));
    push(previousDayAt(15, 30));
    return anchors;
  }

  if (market === "NX") {
    if (marketStatus.nxtOpen) {
      push(currentSeoul);
    }
    push(sameDayAt(20, 0));
    push(sameDayAt(15, 20));
    push(sameDayAt(8, 50));
    push(previousDayAt(20, 0));
    return anchors;
  }

  if (marketStatus.regularOpen || marketStatus.nxtOpen) {
    push(currentSeoul);
  }
  push(sameDayAt(20, 0));
  push(sameDayAt(15, 30));
  push(sameDayAt(8, 50));
  push(previousDayAt(20, 0));
  return anchors;
}

export function currentSeoulDateDigits(now = new Date()) {
  return formatApiDate(now);
}
