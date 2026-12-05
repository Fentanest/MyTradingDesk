/** L7-E2: the desk session badge is a projection of the server authority.
 * Browser time may say "regular session" on a server holiday/early close, and
 * an unverified UN override day must stay "미확인".
 */
import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { decodeSessionAuthority, type AuthorityExchange, type ReceivedSessionAuthority } from "../../../../lib/api/session-authority";
import { describeServerMarketStatus } from "../../../../lib/markets/domestic-market-time";

const cases = JSON.parse(readFileSync("../../contracts/fixtures/session-authority-v1/wire.json", "utf8")).cases as { id: string; response: Record<string, unknown> }[];
const authority = (id: string, exchange: AuthorityExchange, remaining = 29_000): ReceivedSessionAuthority => {
  const raw = { ...cases.find((c) => c.id === id)!.response, server_remaining_ms: remaining };
  const decoded = decodeSessionAuthority(raw, exchange);
  assert.ok(decoded, id);
  return decoded;
};

test("서버 권위가 국장 배지 문자열과 상태를 정한다", () => {
  assert.deepEqual(
    [describeServerMarketStatus(authority("kr_nxt_pre", "NXT")).label,
      describeServerMarketStatus(authority("kr_un_regular", "UN")).label,
      describeServerMarketStatus(authority("kr_un_nxt_pre", "UN")).label,
      describeServerMarketStatus(authority("kr_un_nxt_after", "UN")).label,
      describeServerMarketStatus(authority("kr_krx_aftermarket", "KRX")).label,
      describeServerMarketStatus(authority("kr_closed", "UN")).label],
    ["NXT 프리마켓", "KRX 정규장 + NXT 메인", "NXT 프리마켓", "KRX + NXT 장후 시간외", "KRX 장후 시간외", "장 마감"],
  );
  assert.equal(describeServerMarketStatus(authority("kr_closed", "UN")).state, "closed");
  assert.equal(describeServerMarketStatus(authority("kr_un_regular", "UN")).state, "open");
});

test("브라우저 시계가 정규장이어도 서버 휴장/미확인을 그대로 표시한다 (#61 5)", () => {
  const savedNow = Date.now;
  try {
    // 2026-11-19 10:00 KST — a weekday at a normal regular-session wall time.
    Date.now = () => Date.parse("2026-11-19T10:00:00+09:00");
    assert.deepEqual(describeServerMarketStatus(authority("kr_closed", "UN")),
      { label: "장 마감", hint: "서버 달력 기준 휴장입니다.", state: "closed" });
    const unknown = { ...authority("kr_unknown", "UN"), reason: "official_schedule_unverified" };
    assert.deepEqual(describeServerMarketStatus(unknown),
      { label: "미확인", hint: "공식 시간표가 아직 공표되지 않아 장 상태를 확정할 수 없습니다.", state: "unknown" });
    const deskUnknown = { ...authority("kr_unknown", "UN"), reason: "desk_projection_unverified" };
    assert.equal(describeServerMarketStatus(deskUnknown).label, "미확인");
    assert.match(describeServerMarketStatus(deskUnknown).hint, /통합 시간표/);
  } finally { Date.now = savedNow; }
  assert.equal(describeServerMarketStatus(undefined).state, "unknown");
  assert.equal(describeServerMarketStatus(undefined).label, "미확인");
});

test("국장 장 상태 권위가 화면·주문 경로에서 브라우저 시계 판정을 대체한다", () => {
  const deskPage = readFileSync(new URL("./DeskPage.tsx", import.meta.url), "utf8");
  const controller = readFileSync(new URL("./useDeskController.ts", import.meta.url), "utf8");
  assert.ok(!deskPage.includes("describeMarketStatus"), "DeskPage must not derive the KR session from the browser clock");
  assert.ok(!/setInterval\(refresh,\s*30_000\)/.test(deskPage), "DeskPage must not keep the 30-second browser-clock refresh");
  assert.ok(deskPage.includes("describeServerMarketStatus(authority)"));
  assert.match(controller, /authorityExchange\(selected, selectedExchange, selectedSession\)/);
  assert.match(controller, /shouldQueryKrSupplement\(market, authorityExchange, authority\)/);
  assert.match(controller, /sessionAuthorityGatesPrice\(market, rules\.requiresSessionAuthority\)/);
  assert.match(controller, /displayAuthorityCurrent = !priceAuthorityGate/);
  assert.ok(!controller.includes("wallAtEnd"));
  assert.ok(!controller.includes("Date.now() >= authority.as_of * 1000"));
  assert.ok(!/quoteFallbackWindowOpen\([^)]*Date\.now\(\)/.test(controller), "the desk display path must not read the browser clock for a KR session window");
  assert.ok(deskPage.includes('data-testid="domestic-session-supplement"'));
  assert.ok(deskPage.includes("krSupplementText"));
});
