import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { BRACKET_TAG_PATTERN, requireData, screenErrorMessage, type ApiResponse } from "./client";
import {
  KR_SESSION_TO_VENUE,
  krDeskSessionForExchange,
  krDeskSessionForVenue,
  krExchangeForSession,
  krVenueForSession,
} from "./session-authority";
import { groupThousands } from "@/lib/number-parse";

test("KR session↔venue/exchange mappings are single-sourced and reject unknown values", () => {
  assert.deepEqual(KR_SESSION_TO_VENUE, { J: "krx", NX: "nxt", UN: "unified" });
  assert.equal(krDeskSessionForExchange("KRX"), "J");
  assert.equal(krDeskSessionForExchange("NXT"), "NX");
  assert.equal(krDeskSessionForExchange("UN"), "UN");
  assert.equal(krDeskSessionForExchange("NAS"), null);
  assert.equal(krDeskSessionForExchange(null), null);
  assert.equal(krVenueForSession("J"), "krx");
  assert.equal(krVenueForSession("NX"), "nxt");
  assert.equal(krVenueForSession("UN"), "unified");
  assert.equal(krVenueForSession("bad"), undefined);
  assert.equal(krDeskSessionForVenue("krx"), "J");
  assert.equal(krDeskSessionForVenue("nxt"), "NX");
  assert.equal(krDeskSessionForVenue("unified"), "UN");
  assert.equal(krDeskSessionForVenue("toString"), null);
  assert.equal(krDeskSessionForVenue("bad"), null);
  assert.equal(krExchangeForSession("J"), "KRX");
  assert.equal(krExchangeForSession("NX"), "NXT");
  assert.equal(krExchangeForSession("UN"), "UN");
  assert.equal(krExchangeForSession("bad"), null);
});

test("requireData unwraps success payloads and throws screened fallback messages", () => {
  const ok: ApiResponse<{ value: number }> = { status: "success", data: { value: 7 } };
  assert.deepEqual(requireData(ok, "조회 실패"), { value: 7 });
  assert.throws(
    () => requireData({ status: "error", message: "Failed to fetch" } as ApiResponse<unknown>, "조회 실패"),
    { message: "조회 실패" },
  );
  assert.throws(
    () => requireData({ status: "success" } as ApiResponse<unknown>, "조회 실패"),
    { message: "조회 실패" },
  );
  assert.throws(
    () => requireData({ status: "error", message: "서버가 요청을 거부했습니다" } as ApiResponse<unknown>, "조회 실패"),
    { message: "서버가 요청을 거부했습니다" },
  );
});

test("screenErrorMessage screens Error messages and uses fallback for non-Error causes", () => {
  assert.equal(screenErrorMessage(new Error("조회 실패"), "대체"), "조회 실패");
  assert.equal(screenErrorMessage(new Error("Failed to fetch"), "대체"), "대체");
  assert.equal(screenErrorMessage("문자열 오류", "대체"), "대체");
  assert.equal(screenErrorMessage(null, "대체"), "대체");
});

test("shared helpers keep bracket stripping and thousands grouping", () => {
  assert.equal("[ORDER_REJECTED] 주문 거부".replace(BRACKET_TAG_PATTERN, ""), "주문 거부");
  assert.equal(groupThousands("1234567"), "1,234,567");
  assert.equal(groupThousands("999"), "999");
});
