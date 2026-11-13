import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { cashBasisLabel,decimalDirection,decimalMoney,decimalPercent,decimalText,stableAccountLabels,performanceRecordLabel,publicPerformanceLabel } from "./native-display";
test("OPS-5 Toss cash basis names orderable cash and its limit",()=>{
 assert.equal(cashBasisLabel("toss_krw_buying_power"),"주문가능 현금");
 assert.equal(cashBasisLabel("toss_usd_buying_power"),"주문가능 현금");
});
test("N13 U12 decimal display never loses large integer precision or invents null zero",()=>{
 assert.equal(decimalMoney("12345678901234567890.995","USD"),"12,345,678,901,234,567,891.00 USD");assert.equal(decimalText("99.999"),"100");assert.equal(decimalText("-0.004"),"0");assert.equal(decimalText("-0.005"),"-0.01");assert.equal(decimalPercent(null),"—");assert.equal(decimalText("NaN"),"—");assert.equal(decimalText("0"),"0");
});
test("N13 U12 gross directions remain red/blue while after-cost sign can reverse",()=>{
 assert.equal(decimalDirection("0.009"),"ds-up");assert.equal(decimalDirection("-0.011"),"ds-down");assert.equal(decimalDirection("0.00"),"ds-flat");assert.equal(decimalDirection(null),"");
});
test("N13 U12 account labels preserve numbering through reordering, additions and missing history",()=>{
 const accounts=[{broker:"kis",broker_label:"한국투자",account_ref:"acct_b"},{broker:"kis",broker_label:"한국투자",account_ref:"acct_c"}];
 const first=stableAccountLabels(accounts);assert.equal(first.get("acct_b"),"한국투자증권 · 계좌 1");
 const next=stableAccountLabels([{...accounts[0],account_ref:"acct_a"},...accounts.toReversed()],first);assert.equal(next.get("acct_b"),first.get("acct_b"));assert.equal(next.get("acct_a"),"한국투자증권 · 계좌 3");assert.ok([...next.values()].every(v=>!v.includes("acct_")));
});

test("UI-072 record verification reason survives independently of completed account counts", () => {
 assert.equal(performanceRecordLabel("coverage_unverified"), "기록 확인 필요");
 assert.equal(performanceRecordLabel("market_closed", "2026-10-18"), "수익률 기준일 10/18(휴장) 기록");
 assert.equal(performanceRecordLabel("complete"), "기록 확인 완료");
 assert.equal(performanceRecordLabel("unknown_reason"), "기록 확인 필요");
});

test("UI-073 public return badge distinguishes failed requests from pending aggregation", () => {
 assert.equal(publicPerformanceLabel(false, true), "수익률 조회 실패");
 assert.equal(publicPerformanceLabel(false, false, "insufficient_data"), "첫 기록일");
 assert.equal(publicPerformanceLabel(false, false, "no_data"), "기록 없음");
 assert.equal(publicPerformanceLabel(false, false, "available"), "수익률 집계 완료");
});

test("SW-P5 one money format per currency and tiny nonzero returns are not shown as 0.00%",()=>{
 assert.deepEqual(["5713.1","1648.35","-68.2","0"].map(v=>decimalMoney(v,"USD")),["5,713.10 USD","1,648.35 USD","-68.20 USD","0.00 USD"]);
 assert.equal(decimalMoney("38560805","KRW"),"38,560,805원");
 assert.equal(decimalPercent("0.004839000000"),"0.0048%");
 assert.equal(decimalPercent("-0.004"),"-0.004%");
 assert.equal(decimalPercent("0.000000000000"),"0.00%");
 assert.equal(decimalPercent("-41.93"),"-41.93%");
});

test("SW-P5-F3 D+2 cash basis of KIS (SW-P2-F7), Kiwoom and LS, and a short label for an unknown basis",()=>{
 for(const basis of ["kis_prvs_rcdl_excc_amt","kiwoom_krw_d2","ls_krw_d2"])assert.equal(cashBasisLabel(basis),"D+2 예수금");
 assert.equal(cashBasisLabel("new_server_basis"),"예수금");
});
