import { usSessionAt } from "./us-session";

/**
 * 키움 공지(seqid=72) — 주간거래 개시 후 30분(20:30~21:00 ET) 블루오션 시세
 * 미제공 15종목. **안내 전용**이다. 시세·주문을 여기서 막지 않고, 가격을
 * 추정하지도 않는다. 구간 밖·비대상 종목·주말에는 `null` 로 완전히 침묵한다.
 */

export const BLUE_OCEAN_QUOTE_OUTAGE_SYMBOLS: readonly string[] = [
  "SOXL",
  "SOXS",
  "KORU",
  "BABX",
  "SKUU",
  "SKDD",
  "ETHD",
  "SOLT",
  "XRPT",
  "SKHX",
  "YANG",
  "RAM",
  "RAMZ",
  "SNDU",
  "COIG",
];

export const BLUE_OCEAN_QUOTE_OUTAGE_SYMBOL_SET: ReadonlySet<string> = new Set(
  BLUE_OCEAN_QUOTE_OUTAGE_SYMBOLS,
);

/** ET 자정 기준 20:30 / 21:00. */
export const BLUE_OCEAN_QUOTE_OUTAGE_START_ET_MIN = 20 * 60 + 30; // 1230
export const BLUE_OCEAN_QUOTE_OUTAGE_END_ET_MIN = 21 * 60; // 1260

export type UsBlueOceanQuoteNotice = {
  shortLabel: string;
  detail: string;
};

/**
 * `symbol` 이 15종목이고 `date` 가 주간거래(daytime) 이면서 ET 20:30~21:00
 * ([start, end) 반열림)일 때만 안내를 돌려준다. 그 외에는 전부 `null`.
 *
 * 시간 판정은 `usSessionAt` 의 ET 벽시계만 쓴다 — EST/EDT 고정 오프셋 없음.
 * 금요일 밤 20:30 ET 는 거래일이 토요일이라 `usSessionAt` 이 이미 `closed` 로
 * 판정하므로 주말 거래일도 자동으로 빠진다.
 */
export function usBlueOceanQuoteNotice(
  symbol: string,
  date: Date = new Date(),
): UsBlueOceanQuoteNotice | null {
  if (!BLUE_OCEAN_QUOTE_OUTAGE_SYMBOL_SET.has(symbol.trim().toUpperCase())) {
    return null;
  }
  const session = usSessionAt(date);
  if (!session.open || session.code !== "daytime") return null;

  const [hour, minute] = session.etTime.split(":");
  const minuteOfDay = Number(hour) * 60 + Number(minute);
  if (
    minuteOfDay < BLUE_OCEAN_QUOTE_OUTAGE_START_ET_MIN ||
    minuteOfDay >= BLUE_OCEAN_QUOTE_OUTAGE_END_ET_MIN
  ) {
    return null;
  }

  return {
    shortLabel: "블루오션 시세 미제공 구간 (20:30~21:00 ET)",
    detail:
      "키움 공지(seqid=72): SEC Reg ATS Rule 301(b) 5% 상한 초과 15종목은 주간거래 초반 30분(20:30~21:00 ET, EST 10:30~11:00 KST) 동안 블루오션 시세가 제공되지 않으며, 21:00 ET 나스닥 시세 개시 후 정상화됩니다. 주문은 SOR로 타 ATS 체결될 수 있습니다.",
  };
}
