import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import type { WatchBotBrokerStopProtection as State } from "@/types/watch-bot";
import { brokerStopDerivationNotice, brokerStopProtectionView as view } from "./WatchBotBrokerStopProtection";

const base = (patch: Partial<State>): State => ({
  phase: "Ready", cancel_operation_id: "op", trading_date: "20261129",
  stop: { order_no: "1", venue: "KRX", ordered: 10, trigger_price: 93, limit_price: 92 },
  owner_ack: { cancelled_quantity: null }, ...patch,
});
const text = (s: State | null, mismatch = false) => { const v = view(s, mismatch); return v && `${v.label}|${v.detail}`; };

test("수량 미확정이면 초기 수량 10·0 으로 채우지 않는다", () => {
  const out = text(base({ phase: "CancelUnknown", reason: "cancel_quantity_unverified" }))!;
  assert.match(out, /수량 미확정/);
  assert.doesNotMatch(out, /10주|0주/);
  assert.doesNotMatch(text(base({ phase: "Ready" }))!, /10주|0주/);
});

test("확정되면 실제 수량·조건가·지정가를 보인다", () => {
  const out = text(base({ phase: "Active", stop: { order_no: "2", venue: "KRX", ordered: 7, trigger_price: 93, limit_price: 92 } }))!;
  assert.equal(out, "보호 중|7주 · 조건가 93 · 지정가 92");
  assert.match(text(base({ phase: "Ready", owner_ack: { cancelled_quantity: 7 } }))!, /^확인 중\|7주/);
});

test("보호 공백 다섯 상태와 복원 미확정을 서로 구별한다", () => {
  const labels = [
    text(base({ phase: "CancelUnknown", reason: "cancel_quantity_unverified" })),
    text(base({ phase: "RestoreDue", waiting_for_session: true, owner_ack: { cancelled_quantity: 7 } })),
    text(base({ phase: "Ready", owner_ack: { cancelled_quantity: 7 } }), true),
    text(base({ phase: "Gap", reason: "broker_rejected", owner_ack: { cancelled_quantity: 7 } })),
    text(base({ phase: "Terminal", owner_ack: { cancelled_quantity: 0 } })),
    text(base({ phase: "RestorePending", owner_ack: { cancelled_quantity: 7 } })),
  ].map((t) => t!.split("|")[0]);
  assert.equal(new Set(labels).size, 6);
  assert.deepEqual(labels.slice(0, 5).map((l) => l.startsWith("보호 공백")), [true, true, true, true, true]);
  assert.equal(labels[5], "복원 미확정");
});

test("폴링 3회 동안 같은 상태의 문구는 바뀌지 않는다", () => {
  const polls = [1, 2, 3].map(() => text(base({ phase: "RestoreDue", waiting_for_session: true, owner_ack: { cancelled_quantity: 7 } })));
  assert.equal(new Set(polls).size, 1);
});

test("원문 raw 필드는 화면 문구에 나오지 않는다", () => {
  const leaked = { ...base({ phase: "Active" }), raw: "SECRET-RAW-BODY" } as State;
  assert.doesNotMatch(text(leaked)!, /SECRET-RAW-BODY/);
});

test("사유 코드는 한국어로 보이고 모르는 코드는 기타 사유로 표시되며 원문은 화면 문구에 없다", () => {
  const known = view(base({ phase: "Gap", reason: "broker_rejected", owner_ack: { cancelled_quantity: 7 } }))!;
  assert.match(known.detail, /증권사가 주문을 거절/);
  assert.doesNotMatch(known.detail, /broker_rejected/);
  const unknown = view(base({ phase: "RestoreDue", reason: "weird_new_code", owner_ack: { cancelled_quantity: 7 } }))!;
  assert.match(unknown.detail, /기타 사유/);
  assert.doesNotMatch(`${unknown.label}${unknown.detail}`, /weird_new_code/);
  assert.equal(unknown.diagnostic, "weird_new_code");
});

test("손절 미부착 보호 표기는 서버 문구를 우선한다", () => {
  const status = view(base({
    phase: "Gap",
    reason: "reattach_rejected",
    protection_text: " 보호 없음 · 확인 대기 ",
  }))!;
  assert.equal(status.label, "손절 미부착");
  assert.equal(status.detail, "증권사가 재부착 주문을 거절했습니다 · 보호 없음 · 확인 대기 · 조건가 93 · 지정가 92");
});

test("서버 문구가 없는 구 응답에서 손절 미부착 사유별 보호 상태와 원래 가격을 표시한다", () => {
  const fallback = [
    "reattach_rejected", "reattach_failed", "reattach_session_unavailable",
  ];
  const waiting = [
    "awaiting_exit_settlement", "remaining_quantity_unverified", "reattach_waiting_for_session",
    "reattach_deferred", "reattach_unconfirmed",
  ];
  for (const [reasons, protection] of [
    [fallback, "감시형 손절 유지"],
    [waiting, "보호 없음 · 확인 대기"],
  ] as const) {
    for (const reason of reasons) {
      const phase = reason === "awaiting_exit_settlement" ? "ExitPending" : "Gap";
      const status = view(base({ phase, reason, owner_ack: { cancelled_quantity: 10 } }))!;
      assert.equal(status.label, "손절 미부착", reason);
      assert.ok(status.detail.endsWith(` · ${protection} · 조건가 93 · 지정가 92`), reason);
      assert.doesNotMatch(status.detail, /10주/);
    }
  }
});

test("W3 래칫 종료 5종은 Terminal·cancelled_quantity>0 이어도 가리지 않고 한국어 사유와 감시형 손절 복귀를 표시한다", () => {
  const cases = [
    ["ratchet_target_breached", /조건가 아래로 내려가/],
    ["ratchet_session_rollover", /거래일이 바뀌어/],
    ["ratchet_restore_rejected", /증권사가 상향 손절 재등록을 거절/],
    ["ratchet_live_price_unavailable", /신선한 현재가를 확인할 수 없어/],
    ["ratchet_position_changed", /보유 수량 또는 소유 상태가 바뀌어/],
  ] as const;
  for (const [reason, pattern] of cases) {
    const status = view(base({
      phase: "Terminal",
      reason,
      owner_ack: { cancelled_quantity: 10 },
      protection_text: "증권사 손절 없음 · 감시형 손절 유지",
    }));
    assert.ok(status, `${reason} must not return null`);
    assert.equal(status.kind, "gap", reason);
    assert.equal(status.label, "손절 미부착", reason);
    assert.match(status.detail, pattern, reason);
    assert.match(status.detail, /증권사 손절 없음 · 감시형 손절 유지/, reason);
    assert.doesNotMatch(status.detail, /기타 사유|ratchet_/, reason);
    assert.equal(status.diagnostic, reason);
  }
  // 일반 Terminal(보호 문구 없음, cancelled_quantity>0)은 기존처럼 null 유지.
  assert.equal(view(base({ phase: "Terminal", owner_ack: { cancelled_quantity: 10 } })), null);
});

test("W3 활성 카드와 초기 진입 잔류 스톱은 도출 근거(명시값·전략 손절·ATR·추적)와 가격을 표시한다", () => {
  for (const [source, expected] of [
    ["explicit", "명시값"],
    ["stop_loss", "전략 손절"],
    ["stop_loss_atr", "ATR"],
    ["trailing_stop", "추적"],
  ] as const) {
    const active = view(base({
      phase: "Active",
      trigger_source: source,
      stop: { order_no: "2", venue: "KRX", ordered: 7, trigger_price: 95, limit_price: 94 },
    }))!;
    assert.equal(active.label, "보호 중", source);
    assert.equal(active.detail, `7주 · 근거 ${expected} · 조건가 95 · 지정가 94`, source);

    // 초기 진입 직후(broker_stop_protection 아직 없음): activeStop 으로 가격·근거 표시.
    const initial = view(null, false, {
      order_no: "OD1", trigger_price: 95, limit_price: 94, trigger_source: source,
    })!;
    assert.equal(initial.label, "보호 중", source);
    assert.equal(initial.detail, `근거 ${expected} · 조건가 95 · 지정가 94`, source);
  }
});

test("W3 폼 안내: 증권사 보호 주문 켜고 명시 손절가가 비면 전략 규칙 자동 도출을 안내한다", () => {
  assert.equal(brokerStopDerivationNotice(false, 0), null);
  assert.match(brokerStopDerivationNotice(true, 0)!, /전략 규칙.*자동 도출/);
  assert.match(brokerStopDerivationNotice(true, null)!, /전략 규칙.*자동 도출/);
  assert.match(brokerStopDerivationNotice(true, 95000)!, /명시 손절가.*우선/);
});
