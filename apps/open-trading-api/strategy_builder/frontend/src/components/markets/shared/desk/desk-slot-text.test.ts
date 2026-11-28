import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { deskSlotText } from "./DeskEmptyState";
import type { DeskSlotStatus } from "./DeskEmptyState";

// P8 D2 supersedes verbatim diagnostics; user reasons still survive.
test("사용자 사유는 pending을 제외한 모든 phase에서 유지된다", () => {
  const reason = "선택한 구간에 거래 기록이 없습니다";
  for (const phase of ["pending", "live", "failed", "unsupported"] as DeskSlotStatus["phase"][]) {
    const text = deskSlotText("일봉 차트", { phase, reason });
    if (phase === "pending") assert.equal(text, "일봉 차트 불러오는 중…");
    else assert.ok(text.includes(reason), `${phase}: ${text}`);
  }
});

test("live 사유는 거짓 로딩이 아니며 내부 달력 진단은 사용자 문구로 바뀐다", () => {
  const text = deskSlotText("일봉 차트", { phase: "live", reason: "시세 캐시 미확보: unverified (calendar_unverified)" });
  assert.ok(!text.includes("불러오는 중"));
  assert.match(text, /시세를 불러오지 못했습니다/);
  assert.doesNotMatch(text, /unverified|calendar_/);
});

test("사유 없는 live는 응답 도착 뒤 빈 자료 상태다", () => {
  assert.equal(deskSlotText("일봉 차트", { phase: "live" }), "일봉 차트 데이터가 없습니다.");
  const unsupported = deskSlotText("외국계 매매동향", { phase: "unsupported", reason: "현재 연동 미지원·공식 축 미확인 (0430은 J만 명시)" });
  assert.match(unsupported, /제공되지 않는 자료/);
  assert.doesNotMatch(unsupported, /0430|공식 축/);
});

test("실패는 실패라고 말하며 필요한 지표 부족 사유를 유지한다", () => {
  const text = deskSlotText("계산 지표", { phase: "failed", reason: "지표 계산에 필요한 일봉이 부족합니다" });
  assert.match(text, /조회 실패.*일봉이 부족/);
  assert.ok(!text.includes("불러오는 중"));
});

test("F4 B1: internal diagnostic is translated; short factual flow status survives", () => {
  assert.doesNotMatch(deskSlotText("수급", { phase: "failed", reason: "근거 unavailable · HTTP 502" }), /근거|unavailable|HTTP|502/);
  assert.match(deskSlotText("수급", { phase: "live", reason: "외국계 시간별 자료 없음" }), /외국계 시간별 자료 없음/);
});

test("LIVE2 W06: 공급자 조회 제한 시간 초과 원문은 사용자 지연 안내로 바뀐다", () => {
  const text = deskSlotText("계산 지표", { phase: "failed", reason: "LS 예산(8s) 초과" });
  assert.equal(text, "계산 지표 조회 실패 — 응답이 늦어지고 있습니다. 잠시 후 다시 시도해 주세요.");
  assert.doesNotMatch(text, /예산|LS|8s/);
});

test("LIVE2 F4 core chart budget 504 is a delay, not an ordinary failure reason", () => {
  const text = deskSlotText("일봉 차트", { phase: "failed", reason: "코어엔진 HTTP 504: LS chart request budget exceeded" });
  assert.match(text, /응답이 늦어지고 있습니다/);
  assert.doesNotMatch(text, /504|LS|budget|자료를 불러오지 못했습니다/);
  assert.doesNotMatch(deskSlotText("일봉 차트", { phase: "failed", reason: "코어엔진 HTTP 502: invalid response" }), /응답이 늦어지고/);
});
