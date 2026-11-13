import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { screenText } from "./client";
import { watchBotMessage } from "../../components/board/watch-bot/workspace-display";

/**
 * SW-INT2-F3 review B F2 block 1: the 33 counterexamples the reviewer ran,
 * plus the F3-N1 raw tails behind a Korean lead.
 * Names inside a Korean fact stay on screen; only text without Korean and raw
 * transport error forms fall back. [input, screenText(·, "대체")].
 */
const CASES: Array<[string, string]> = [
  ["AAPL 주문 거부: 주문가능금액 부족", "AAPL 주문 거부: 주문가능금액 부족"],
  ["NXT 주문 불가 시간", "NXT 주문 불가 시간"],
  ["RSI 기간은 1 이상", "RSI 기간은 1 이상"],
  ["SPY ETF 수수료 미확인", "SPY ETF 수수료 계산 불가"],
  ["KRX/NXT 통합 호가 없음", "KRX/NXT 통합 호가 없음"],
  ["TSLA 손절 -5%", "TSLA 손절 -5%"],
  ["EMA(20) 위 · 종가 기준", "EMA(20) 위 · 종가 기준"],
  ["AAPL: 주문 거부", "AAPL: 주문 거부"],
  ["NXT: 주문 불가 시간", "NXT: 주문 불가 시간"],
  ["Fast MA: 봉 부족(확보 3봉)", "Fast MA: 봉 부족(확보 3봉)"],
  ["sma_fast: 봉 부족(확보 3봉)", "sma_fast: 봉 부족(확보 3봉)"],
  ["sma_slow: 봉 부족(확보 3봉)", "sma_slow: 봉 부족(확보 3봉)"],
  ["수식 오류: highest(식, 기간)에는 값 2개가 필요함", "수식 오류: highest(식, 기간)에는 값 2개가 필요함"],
  ["수식 오류: lowest(식, 기간)에는 값 2개가 필요함", "수식 오류: lowest(식, 기간)에는 값 2개가 필요함"],
  ["수식 오류: slope(식, 기간)에는 값 2개가 필요함", "수식 오류: slope(식, 기간)에는 값 2개가 필요함"],
  ["수식 오류: rising(식, 기간)에는 값 2개가 필요함", "수식 오류: rising(식, 기간)에는 값 2개가 필요함"],
  ["수식 오류: falling(식, 기간)에는 값 2개가 필요함", "수식 오류: falling(식, 기간)에는 값 2개가 필요함"],
  ["수식 오류: bars_since(식)에는 값 1개가 필요함", "수식 오류: bars_since(식)에는 값 1개가 필요함"],
  ["수식 오류: pivot_high에는 값 2개(식, 범위) 또는 3개(식, 왼쪽, 오른쪽)가 필요함", "수식 오류: pivot_high에는 값 2개(식, 범위) 또는 3개(식, 왼쪽, 오른쪽)가 필요함"],
  ["수식 오류: pivot_low에는 값 2개(식, 범위) 또는 3개(식, 왼쪽, 오른쪽)가 필요함", "수식 오류: pivot_low에는 값 2개(식, 범위) 또는 3개(식, 왼쪽, 오른쪽)가 필요함"],
  ["수식 오류: 지원하지 않는 함수 foo", "수식 오류: 지원하지 않는 함수 foo"],
  ["작업 시작: Tesla 단타", "작업 시작: Tesla 단타"],
  ["작업 저장: 미국 스윙 / 종목 2개 / 전략 Golden Cross", "작업 저장: 미국 스윙 / 종목 2개 / 전략 Golden Cross"],
  ["과거 봉 한도로 재현 불가: obv", "과거 봉 한도로 재현 불가: obv"],
  ["Apple Inc. 보유 수량 부족", "Apple Inc. 보유 수량 부족"],
  ["Williams %R 기간은 1 이상", "Williams %R 기간은 1 이상"],
  ["토스 iPhone 앱에서 확인", "토스 iPhone 앱에서 확인"],
  ["STATE_SEMANTICS_UNRESOLVED: builder_state.stateScope: 상태 범위는 종목별만 지원합니다", "상태 범위는 종목별만 지원합니다"],
  ["Failed to fetch", "대체"],
  ["dial tcp 127.0.0.1:8080: connect: connection refused", "대체"],
  ["HTTP 503 Service Unavailable", "대체"],
  ["시세 조회 실패: dial tcp 10.0.0.1:443: i/o timeout", "시세 조회 실패"],
  ["조회 실패 (HTTP 502)", "조회 실패"],
  ["응답 없음: EOF", "응답 없음"],
  // SW-INT2-F4 review B F3-N1: 한글 머리말 + 목록 밖 영문 원문(내부 주소 포함)은 머리말만.
  ["감시 실행 오류: error sending request for url (http://api-gateway:8080/api/orders)", "감시 실행 오류"],
  ["감시 실행 오류: error decoding response body: expected value at line 1 column 1", "감시 실행 오류"],
  ["조회 실패: invalid character '<' looking for beginning of value", "조회 실패"],
  ["조회 실패: json: cannot unmarshal string into Go value of type int", "조회 실패"],
  ["조회 실패: x509: certificate signed by unknown authority", "조회 실패"],
  ["조회 실패: upstream status=500 body=oops", "조회 실패"],
  // SW-INT2-F6 review A N-F5-4: 정상 문구 20개(소문자로 지은 작업·전략·조건 이름 포함)는 그대로.
  ["작업 시작: Golden Cross", "작업 시작: Golden Cross"],
  ["지표: RSI(14) · MACD", "지표: RSI(14) · MACD"],
  ["종목: AAPL · NVDA", "종목: AAPL · NVDA"],
  ["종목: BRK.B", "종목: BRK.B"],
  ["시각: 16:10:00 KST", "시각: 16:10:00 KST"],
  ["조건 미충족: 종가 > 이동평균", "조건 미충족: 종가 > 이동평균"],
  ["감시 대상: 005930 삼성전자", "감시 대상: 005930 삼성전자"],
  ["이름: momentum_v2", "이름: momentum_v2"],
  ["설명: 시장가 매수 후 trailing stop 적용", "설명: 시장가 매수 후 trailing stop 적용"],
  ["전략: ma cross", "전략: ma cross"],
  ["작업 시작: golden cross with volume", "작업 시작: golden cross with volume"],
  ["전략 저장: my first strategy", "전략 저장: my first strategy"],
  ["작업: watch bot alpha", "작업: watch bot alpha"],
  ["지표: ma(period=20)", "지표: ma(period=20)"],
  ["버전: 1.2.3.4", "버전: 1.2.3.4"],
  ["작업 중지: my momentum strategy", "작업 중지: my momentum strategy"],
  ["진입 조건 충족: golden cross with volume", "진입 조건 충족: golden cross with volume"],
  ["청산 조건 충족: trailing stop exit on weakness", "청산 조건 충족: trailing stop exit on weakness"],
  ["작업 시작: timeout scalper", "작업 시작: timeout scalper"],
  ["조건: rsi:30 breakout", "조건: rsi:30 breakout"],
];

test("SW-INT2-F3: 반례 33건과 F3-N1 원문 꼬리 — 한국어 사실 안의 이름은 남고 원문 오류만 가린다", () => {
  assert.ok(CASES.length >= 33);
  for (const [input, expected] of CASES) {
    assert.equal(screenText(input, "대체"), expected, input);
    const shown = watchBotMessage(input);
    assert.equal(shown, expected === "대체" ? "" : expected, input);
  }
});

// WTS-ENDUSER-TEXT: internal diagnostics are hidden, useful failures and names survive.
test("internal evidence codes never become user messages", () => {
  for (const diagnostic of ["VI 실시간 미검증", "시세 provider_error · proof 누락", "조회 상태 미확인 · cache_unverified"]) {
    assert.equal(screenText(diagnostic, "조회 실패"), "조회 실패");
    assert.equal(watchBotMessage(diagnostic), "");
  }
  assert.equal(screenText("[EGW00201] 요청이 많습니다", "조회 실패"), "요청이 많습니다");
  assert.equal(screenText("시세 연결 끊김", "조회 실패"), "시세 연결 끊김");
});
