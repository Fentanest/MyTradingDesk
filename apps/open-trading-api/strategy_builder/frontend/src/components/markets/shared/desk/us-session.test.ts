/**
 * 미장 세션 계약 테스트 (TS 쪽).
 *
 * Go(`api-gateway-go/ussession/contract_test.go`)와 **같은 JSON 파일**을 읽는다.
 * 두 구현 중 한쪽만 시간표를 고치면 반대쪽이 여기서 깨진다 — 그게 이 파일의
 * 존재 이유다. 계약본이 없으면 skip 하지 않고 **실패**한다(skip 하면 장치가
 * 아니라 장식이다).
 *
 * 파일 위치가 `desk/` 인 이유: package.json 의 test 글롭이 이 디렉터리를 이미
 * 포함한다(`src/components/markets/shared/desk/*.test.ts`). 대상 모듈은 한 칸
 * 위(`../us-session`)다.
 */
import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import {
  US_BROKER_ORDER_WINDOWS,
  US_SESSION_WINDOWS,
  parseUsSessionCode,
  usBrokerOrderDateAt,
  usBrokerOrderPolicy,
  usBrokerOrderWindowAt,
  usOrderWindowAt,
  usSessionAt,
  usSessionDeskId,
  usSessionFromLocal,
  type UsSessionCode,
} from "../us-session";
import {
  describeUsOrderCapabilities,
  describeUsSession,
} from "../overseas-market-utils";

type ContractWindow = {
  code: UsSessionCode;
  label: string;
  start_min: number;
  end_min: number;
};

type ContractCase = {
  why: string;
  instant: string;
  et: string;
  code: UsSessionCode;
  trading_date: string;
  open: boolean;
};

type ContractBrokerPolicy = {
  source: string;
  daytime_enabled: boolean;
  daytime_start_et_min: number | null;
  daytime_start_kst_min: number | null;
  daytime_end_et_min: number | null;
  premarket_enabled: boolean;
  regular_enabled: boolean;
  after_enabled: boolean;
  after_end_et_min: number | null;
  after_end_kst_min: number | null;
  order_date_rollover: {
    mode: "et_minute" | "et_date";
    rollover_et_min: number | null;
    effective_from: string | null;
    legacy_mode: "et_minute" | "et_date" | null;
    legacy_rollover_et_min: number | null;
  };
};

type ContractBrokerCase = {
  why: string;
  provider: string;
  instant: string;
  open: boolean;
  phase: UsSessionCode;
  order_date: string;
};

type Contract = {
  version: number;
  timezone: string;
  windows: ContractWindow[];
  cases: ContractCase[];
};

type BrokerContract = {
  version: number;
  timezone: string;
  extends: string;
  broker_order_windows: Record<string, ContractBrokerPolicy>;
  broker_order_cases: ContractBrokerCase[];
};

// `apps/open-trading-api/contracts/...` 를 위로 올라가며 찾는다. 상대 경로 깊이를
// 박아 두면 파일이 한 칸 움직일 때마다 깨진다.
function locateContract() {
  let dir = dirname(fileURLToPath(import.meta.url));
  for (let depth = 0; depth < 12; depth += 1) {
    const candidate = join(dir, "contracts", "us-session-contract.json");
    try {
      return { path: candidate, raw: readFileSync(candidate, "utf8") };
    } catch {
      const parent = dirname(dir);
      if (parent === dir) break;
      dir = parent;
    }
  }
  throw new Error(
    "us-session-contract.json 을 찾지 못했다 — Go/TS 시간표 계약이 끊긴다",
  );
}

const contract = JSON.parse(locateContract().raw) as Contract;
const brokerContractPath = join(
  dirname(locateContract().path),
  "us-broker-order-window-contract.json",
);
const brokerContract = JSON.parse(
  readFileSync(brokerContractPath, "utf8"),
) as BrokerContract;

test("시간표가 계약본과 같다", () => {
  assert.equal(contract.timezone, "America/New_York");
  assert.equal(US_SESSION_WINDOWS.length, contract.windows.length);
  contract.windows.forEach((want, index) => {
    const got = US_SESSION_WINDOWS[index];
    assert.deepEqual(
      { code: got.code, label: got.label, startMin: got.startMin, endMin: got.endMin },
      {
        code: want.code,
        label: want.label,
        startMin: want.start_min,
        endMin: want.end_min,
      },
      `창[${index}] 이 계약본과 다르다`,
    );
  });
  // 하루를 빈틈·겹침 없이 덮는가 — 덮지 않으면 어떤 분은 세션이 없다.
  assert.equal(US_SESSION_WINDOWS[0].startMin, 0);
  assert.equal(US_SESSION_WINDOWS[US_SESSION_WINDOWS.length - 1].endMin, 24 * 60);
  for (let i = 1; i < US_SESSION_WINDOWS.length; i += 1) {
    assert.equal(US_SESSION_WINDOWS[i].startMin, US_SESSION_WINDOWS[i - 1].endMin);
  }
});

test("계약본의 모든 케이스가 고정 시각 주입으로 맞는다", () => {
  for (const tc of contract.cases) {
    const instant = new Date(tc.instant);
    assert.ok(!Number.isNaN(instant.getTime()), `instant 파싱 실패: ${tc.instant}`);

    const got = usSessionAt(instant);
    assert.equal(`${got.etDate} ${got.etTime}`, tc.et, `ET 벽시계: ${tc.why}`);
    assert.equal(got.code, tc.code, `code: ${tc.why}`);
    assert.equal(got.tradingDate, tc.trading_date, `trading_date: ${tc.why}`);
    assert.equal(got.open, tc.open, `open: ${tc.why}`);

    // 피드 경로(ovsdate/trdtm)도 같은 답이어야 한다.
    const local = usSessionFromLocal(tc.et.slice(0, 10), tc.et.slice(11));
    assert.ok(local, `FromLocal 파싱 실패: ${tc.why}`);
    assert.equal(local.code, got.code, `FromLocal code: ${tc.why}`);
    assert.equal(local.tradingDate, got.tradingDate, `FromLocal trading_date: ${tc.why}`);
    assert.equal(local.open, got.open, `FromLocal open: ${tc.why}`);
  }
});

test("피드가 주는 원본 포맷(YYYYMMDD / HHMMSS)을 그대로 받는다", () => {
  // 실측 md:last:AAPL 의 trade_time 이 "175952" 였다.
  assert.equal(usSessionFromLocal("20260807", "175952")?.code, "after");
  assert.equal(usSessionFromLocal("2026-08-07", "17:59:52")?.code, "after");
  assert.equal(usSessionFromLocal("20260807", "0930")?.code, "regular");
  assert.equal(usSessionFromLocal("20260807", "092959")?.code, "premarket");
  for (const [date, clock] of [
    ["", "093000"],
    ["20260807", ""],
    ["2026080", "093000"],
    ["20260807", "9x3000"],
    ["20261307", "093000"],
    ["20260807", "253000"],
  ]) {
    assert.equal(usSessionFromLocal(date, clock), null, `${date}/${clock}`);
  }
});

test("서버/브라우저 로컬 존이 무엇이든 판정이 같다", () => {
  // 같은 절대 시각을 세 가지 표기로 준다.
  const codes = [
    "2026-08-07T13:30:00Z",
    "2026-08-07T09:30:00-04:00",
    "2026-08-07T22:30:00+09:00",
  ].map((iso) => usSessionAt(new Date(iso)));
  for (const got of codes) {
    assert.equal(got.code, "regular");
    assert.equal(got.tradingDate, "2026-08-07");
  }
});

test("세션 토큰 파싱 — 빈 값·미상은 '세션 미지정'", () => {
  const accepted: Record<string, UsSessionCode> = {
    pre: "premarket",
    premarket: "premarket",
    regular: "regular",
    after: "after",
    daytime: "daytime",
    "  REGULAR  ": "regular",
  };
  for (const [token, want] of Object.entries(accepted)) {
    assert.equal(parseUsSessionCode(token), want, token);
  }
  for (const token of ["", "   ", "nxt", "unified", "J", "정규장"]) {
    assert.equal(parseUsSessionCode(token), null, token);
  }
  assert.equal(usSessionDeskId("premarket"), "pre");
  assert.equal(usSessionDeskId("regular"), "regular");
  assert.equal(usSessionDeskId("after"), "after");
});

/* ── 구 데스크 계약 (describeUsSession) ───────────────────────────────── */

test("describeUsSession 이 세션 라벨을 ET 기준으로 낸다", () => {
  // ★ 회귀: KST 22:30 = ET 08:30(EST). 종전 구현은 여기서 정규장이라 했다.
  const winterPre = describeUsSession(new Date("2026-03-06T08:30:00-05:00"));
  assert.equal(winterPre.code, "premarket");
  const winterRegular = describeUsSession(new Date("2026-03-06T09:30:00-05:00"));
  assert.equal(winterRegular.code, "regular");
  // 여름도 같은 ET 시각에 같은 답.
  assert.equal(
    describeUsSession(new Date("2026-08-07T09:30:00-04:00")).code,
    "regular",
  );
  // ★ 한국 월요일 주간거래 — 종전에는 "장 마감" 이었다.
  const koreanMonday = describeUsSession(new Date("2026-08-10T10:00:00+09:00"));
  assert.equal(koreanMonday.code, "daytime");
  assert.equal(koreanMonday.routeHint, "/api/overseas-stock/order/daytime-order");
  // 토요일은 진짜로 닫혀 있다.
  const saturday = describeUsSession(new Date("2026-08-08T10:00:00-04:00"));
  assert.equal(saturday.code, "closed");
  assert.equal(saturday.tradable, false);
  // "after-extended" 는 더 이상 생성되지 않는다(ET 18:30 은 그냥 애프터).
  assert.equal(
    describeUsSession(new Date("2026-08-06T18:30:00-04:00")).code,
    "after",
  );
});

test("세션 라벨과 주문 창은 다른 축이다", () => {
  // ET 목요일 20:30 = KST 금요일 09:30. 세션은 주간거래지만 KIS 접수(10:00 KST)
  // 전이라 tradable=false 여야 한다 — 시장 사실과 브로커 정책의 분리.
  const beforeOrderOpen = describeUsSession(new Date("2026-08-06T20:30:00-04:00"));
  assert.equal(beforeOrderOpen.code, "daytime");
  assert.equal(beforeOrderOpen.tradable, false);
  assert.match(beforeOrderOpen.description, /주문 접수 전/);

  // 한 시간 뒤(KST 10:30)에는 접수가 열린다.
  const afterOrderOpen = describeUsSession(new Date("2026-08-06T21:30:00-04:00"));
  assert.equal(afterOrderOpen.code, "daytime");
  assert.equal(afterOrderOpen.tradable, true);
});

test("주문 창 — KIS 운영 시각(KST)은 KST 로, 시장 경계는 ET 표로", () => {
  // 예약주문 블랙아웃 16:30~16:45 KST (KIS 시스템 정산).
  const blackout = usOrderWindowAt(new Date("2026-08-07T16:35:00+09:00"));
  assert.equal(blackout.reservationBlocked, true);
  assert.equal(blackout.reservation, false);
  const beforeBlackout = usOrderWindowAt(new Date("2026-08-07T16:25:00+09:00"));
  assert.equal(beforeBlackout.reservationBlocked, false);
  assert.equal(beforeBlackout.reservation, true);

  // 예약주문 마감은 **ET 정규장 10분 전**이다(종전에는 22:20 KST 고정이라
  // 겨울에 한 시간 일찍 닫혔다).
  assert.equal(
    usOrderWindowAt(new Date("2026-03-06T09:25:00-05:00")).reservation,
    false,
    "EST 정규장 5분 전에는 닫혀야 한다",
  );
  assert.equal(
    usOrderWindowAt(new Date("2026-03-06T09:15:00-05:00")).reservation,
    true,
    "EST 정규장 15분 전에는 열려 있어야 한다",
  );

  // 일반주문 창 = 프리/정규/애프터. 세션에서 바로 나온다.
  assert.equal(usOrderWindowAt(new Date("2026-08-07T04:00:00-04:00")).general, true);
  assert.equal(usOrderWindowAt(new Date("2026-08-07T19:59:00-04:00")).general, true);
  assert.equal(usOrderWindowAt(new Date("2026-08-06T20:30:00-04:00")).general, false);
});

// ★ 회귀 고정: 예약주문 창이 **정규장 개시 후에 되살아나면 안 된다**.
//
// 종전 구현은 "정규장까지 남은 분"을 자정 랩어라운드로 계산해 상한으로 썼는데,
// 그 값은 개장 직후에도 성립한다(ET 09:31 → 1,439분 남음). 그래서 미국 정규장이
// 이미 열려 거래 중인 KST 22:31~23:59(EDT) / 23:31~23:59(EST) 에 reservation=true
// 가 됐고, KST 자정에 하한이 다시 걸려야 꺼졌다. 종전 테스트는 개장 **전** 두 점만
// 봤기 때문에 이 부활을 잡지 못했다.
test("예약주문 창은 정규장이 열린 뒤 되살아나지 않는다", () => {
  const closedDuringRegular = [
    // EDT
    "2026-08-07T09:30:00-04:00", // 개시 순간
    "2026-08-07T09:31:00-04:00", // ← 종전 true (KST 22:31)
    "2026-08-07T10:00:00-04:00", // ← 종전 true (KST 23:00)
    "2026-08-07T10:59:00-04:00", // ← 종전 true (KST 23:59)
    "2026-08-07T13:00:00-04:00",
    "2026-08-07T15:59:00-04:00",
    // EST 에서도 같은 부활이 재현됐다(KST 23:31~23:59).
    "2026-03-06T10:31:00-05:00",
    "2026-03-06T10:59:00-05:00",
  ];
  for (const iso of closedDuringRegular) {
    const at = new Date(iso);
    assert.equal(usSessionAt(at).code, "regular", `${iso} 는 정규장이어야 한다`);
    assert.equal(
      usOrderWindowAt(at).reservation,
      false,
      `${iso}: 정규장 중인데 예약주문 창이 열려 있다`,
    );
  }

  // 애프터마켓·정규장 사이 어느 지점에서도 다시 열리지 않는다.
  assert.equal(
    usOrderWindowAt(new Date("2026-08-07T16:30:00-04:00")).reservation,
    false,
    "애프터마켓 구간에서 예약주문 창이 열렸다",
  );

  // 반대로, 개시 전 구간은 종전과 똑같이 열려 있어야 한다(수리가 창을 좁히지
  // 않았다는 확인). ET 21:00 EDT = KST 10:00 — KIS 접수 시작 시각.
  assert.equal(
    usOrderWindowAt(new Date("2026-08-06T21:00:00-04:00")).reservation,
    true,
    "KST 10:00 접수 시작이 닫혔다",
  );
  assert.equal(
    usOrderWindowAt(new Date("2026-08-07T03:00:00-04:00")).reservation,
    true,
    "주간거래 구간(KST 16:00)이 닫혔다",
  );
  assert.equal(
    usOrderWindowAt(new Date("2026-08-07T09:19:00-04:00")).reservation,
    true,
    "정규장 11분 전이 닫혔다",
  );
  assert.equal(
    usOrderWindowAt(new Date("2026-08-07T09:20:00-04:00")).reservation,
    false,
    "정규장 10분 전 컷오프가 안 걸렸다",
  );
});

test("KIS US reservation canonical policy is copied unchanged into isolated frontend builds", () => {
  const canonical = join(dirname(locateContract().path), "kis-us-reservation-contract.json");
  const generated = new URL("../../../../generated/kis-us-reservation-contract.json", import.meta.url);
  assert.deepEqual(readFileSync(generated), readFileSync(canonical));
  const cases = JSON.parse(readFileSync(join(dirname(locateContract().path),"fixtures/kis-us-reservation-cases.json"),"utf8")) as {name:string;at:string;reservation:boolean}[];
  for (const row of cases) {
    assert.equal(usOrderWindowAt(new Date(row.at)).reservation,row.reservation,row.name);
  }
});

/* ── 브로커 주문창 (시장 세션과 다른 축) ─────────────────────────────── */

test("브로커 주문창 표가 계약본과 전 필드 1:1 이다", () => {
  assert.equal(brokerContract.version, 1);
  assert.equal(brokerContract.timezone, "America/New_York");
  assert.equal(brokerContract.extends, "us-session-contract.json");
  assert.deepEqual(US_BROKER_ORDER_WINDOWS, brokerContract.broker_order_windows);
  assert.equal(Object.keys(US_BROKER_ORDER_WINDOWS).length, 4);
  assert.equal(usBrokerOrderPolicy("kiwoom")?.daytime_start_et_min, 1230);
  assert.equal(usBrokerOrderPolicy("unknown"), null);
});

test("브로커 주문창 생성 미러는 정본과 바이트 동일하다", () => {
  const generated = new URL(
    "../../../../generated/us-broker-order-window-contract.json",
    import.meta.url,
  );
  assert.deepEqual(readFileSync(generated), readFileSync(brokerContractPath));
});

test("계약본의 브로커 주문 경계 케이스가 고정 시각 주입으로 맞는다", () => {
  assert.ok(brokerContract.broker_order_cases.length > 0);
  for (const tc of brokerContract.broker_order_cases) {
    const instant = new Date(tc.instant);
    assert.ok(!Number.isNaN(instant.getTime()), `instant 파싱 실패: ${tc.instant}`);
    const got = usBrokerOrderWindowAt(tc.provider, instant);
    assert.equal(got.open, tc.open, `open: ${tc.why}`);
    assert.equal(got.phase, tc.phase, `phase: ${tc.why}`);
    assert.equal(got.orderDate, tc.order_date, `order_date: ${tc.why}`);
    assert.equal(
      usBrokerOrderDateAt(tc.provider, instant),
      tc.order_date,
      `usBrokerOrderDateAt: ${tc.why}`,
    );
  }
});

test("키움 주문창은 EST/EDT 모두 ET 20:00~20:30 공백을 차단한다", () => {
  const rows: Array<{
    at: string;
    daytime: boolean;
    general: boolean;
    orderDate: string;
  }> = [
    // 시행 전(legacy, trading_date < 2026-12-07): 구 규칙 ET 20:00 롤오버.
    { at: "2026-12-03T19:59:59-05:00", daytime: false, general: true, orderDate: "2026-12-03" },
    { at: "2026-12-03T20:00:00-05:00", daytime: false, general: false, orderDate: "2026-12-04" },
    { at: "2026-12-03T20:15:00-05:00", daytime: false, general: false, orderDate: "2026-12-04" },
    { at: "2026-10-20T20:01:00-04:00", daytime: false, general: false, orderDate: "2026-10-21" },
    // 시행 첫날 — trading_date=2026-12-07 이라 20:15 는 당일, 20:30 부터 익일.
    { at: "2026-12-06T20:15:00-05:00", daytime: false, general: false, orderDate: "2026-12-06" },
    { at: "2026-12-06T20:30:00-05:00", daytime: true, general: false, orderDate: "2026-12-07" },
    // 시행 후 EST 2026-12-07 (정산 공백은 KST 10:00~10:30): 신 규칙 ET 20:30.
    { at: "2026-12-07T19:59:59-05:00", daytime: false, general: true, orderDate: "2026-12-07" },
    { at: "2026-12-07T20:00:00-05:00", daytime: false, general: false, orderDate: "2026-12-07" },
    { at: "2026-12-07T20:29:59-05:00", daytime: false, general: false, orderDate: "2026-12-07" },
    { at: "2026-12-07T20:30:00-05:00", daytime: true, general: false, orderDate: "2026-12-08" },
    { at: "2026-12-08T00:01:00-05:00", daytime: true, general: false, orderDate: "2026-12-08" },
    // 시행 후 EDT 2027-08-05 (정산 공백은 KST 09:00~09:30): 신 규칙 ET 20:30.
    { at: "2027-08-05T19:59:59-04:00", daytime: false, general: true, orderDate: "2027-08-05" },
    { at: "2027-08-05T20:00:00-04:00", daytime: false, general: false, orderDate: "2027-08-05" },
    { at: "2027-08-05T20:29:59-04:00", daytime: false, general: false, orderDate: "2027-08-05" },
    { at: "2027-08-05T20:30:00-04:00", daytime: true, general: false, orderDate: "2027-08-06" },
    { at: "2027-08-06T00:01:00-04:00", daytime: true, general: false, orderDate: "2027-08-06" },
  ];
  for (const row of rows) {
    const at = new Date(row.at);
    const window = usOrderWindowAt(at, "kiwoom");
    assert.equal(window.daytime, row.daytime, `${row.at} daytime`);
    assert.equal(window.general, row.general, `${row.at} general`);
    assert.equal(usBrokerOrderDateAt("kiwoom", at), row.orderDate, `${row.at} orderDate`);

    const capabilities = describeUsOrderCapabilities(at, "prod", "kiwoom");
    assert.equal(capabilities.daytime, row.daytime, `${row.at} capability daytime`);
    assert.equal(capabilities.general, row.general, `${row.at} capability general`);
    if (usSessionAt(at).code === "daytime" && !row.daytime) {
      assert.equal(
        capabilities.note,
        "키움 미국주식 정산·전환 구간(20:00~20:30 ET)에는 주문을 접수할 수 없습니다.",
        `${row.at} note`,
      );
      const description = describeUsSession(at, "kiwoom");
      assert.equal(description.tradable, false, `${row.at} tradable`);
      assert.match(description.description, /20:00~20:30 ET/);
    }
  }
  // 기본 인자는 KIS 로 100% 하위 호환이다.
  const at = new Date("2026-12-07T20:00:00-05:00");
  assert.deepEqual(usOrderWindowAt(at), usOrderWindowAt(at, "kis"));
});

test("KIS 주문창은 EDT 에서 KST 10:00(=21:00 ET) 전까지 열리지 않는다", () => {
  const before = usOrderWindowAt(new Date("2026-08-06T20:30:00-04:00"), "kis");
  assert.equal(before.daytime, false);
  const open = usOrderWindowAt(new Date("2026-08-06T21:00:00-04:00"), "kis");
  assert.equal(open.daytime, true);
  // EST 에서는 KST 10:00 == ET 20:00 이라 곧바로 열린다.
  const est = usOrderWindowAt(new Date("2026-12-07T20:00:00-05:00"), "kis");
  assert.equal(est.daytime, true);
});
