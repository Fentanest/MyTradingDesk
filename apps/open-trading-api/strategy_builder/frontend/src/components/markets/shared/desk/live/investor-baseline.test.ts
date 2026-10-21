import assert from "node:assert/strict";
import test from "node:test";

import type {
	InvestorTimeTrendInvestors,
	LsRealtimeInvestorBreakdown,
	LsRealtimeInvestorSnapshot,
} from "@/lib/api/market";
import {
	buildInvestorSeriesPatch,
	investorBaselineReady,
	mergeInvestorBaseline,
	mergeInvestorFrame,
	resetInvestorSeries,
	type InvestorSeriesKey,
} from "./investor";

const investors = {
	individual: 100,
	foreign_total: -30,
	institution_total: -70,
	securities: -10,
	invest_trust: -20,
	private_fund: -5,
	bank: -5,
	insurance: -5,
	merchant_bank: 0,
	pension_fund: -25,
	other_corp: 0,
	state_org: 0,
} satisfies InvestorTimeTrendInvestors;

const realtimeInvestors: LsRealtimeInvestorBreakdown = {
	...investors,
	foreign_registered: -30,
	foreign_unregistered: 0,
	other_total: 0,
};

test("KRX SSE 말단 프레임은 KIS 영속 기준선 도착으로 승격되지 않는다", () => {
	const key: InvestorSeriesKey = "K:kospi";
	resetInvestorSeries(key);
	mergeInvestorFrame(key, {
		target: "krx:kospi",
		venue: "krx",
		tr_cd: "BMT",
		upcode: "001",
		ex_upcode: "001",
		date: "",
		time: "15000000",
		label: "15:00",
		session: "regular",
		recv_ts: Date.now(),
		value_unit: "백만원",
		volume_unit: "천주",
		present: true,
		exchange: "K",
		market: "kospi",
		net_value: realtimeInvestors,
		net_volume: realtimeInvestors,
		total_buy_value: 0,
		total_sell_value: 0,
		total_buy_volume: 0,
		total_sell_volume: 0,
		net_check_value: 0,
		slot_codes: [],
	} satisfies LsRealtimeInvestorSnapshot);
	assert.equal(investorBaselineReady(key), false);

	mergeInvestorBaseline(key, [
		{ time: "090000", label: "09:00", investors },
		{ time: "090100", label: "09:01", investors },
	]);
	assert.equal(investorBaselineReady(key), true);
	resetInvestorSeries(key);
});

test("legacy scale=100과 현재 scale=1 프레임은 같은 백만원 축으로 병합된다", () => {
	const key: InvestorSeriesKey = "U:kospi";
	resetInvestorSeries(key);
	const snapshot = (label: string, time: string, value: number, valueScale: number) => ({
		target: "unified:kospi",
		venue: "unified",
		tr_cd: "UBT",
		upcode: "001",
		ex_upcode: "U001",
		date: "",
		time,
		label,
		session: "regular",
		recv_ts: Date.now(),
		value_unit: "백만원",
		volume_unit: "천주",
		value_scale: valueScale,
		volume_scale: 1,
		present: true,
		exchange: "U",
		market: "kospi",
		net_value: { ...realtimeInvestors, individual: value },
		net_volume: realtimeInvestors,
		total_buy_value: 0,
		total_sell_value: 0,
		total_buy_volume: 0,
		total_sell_volume: 0,
		net_check_value: 0,
		slot_codes: [],
	} satisfies LsRealtimeInvestorSnapshot);

	// 배포 전 Redis의 3,112,100(scale=100)과 교정 후 raw 31,121(scale=1)은
	// 둘 다 canonical 31,121백만원 = 화면 311억원이어야 한다.
	mergeInvestorFrame(key, snapshot("15:27", "15273001", 3_112_100, 100));
	mergeInvestorFrame(key, snapshot("15:28", "15283001", 31_121, 1));
	const series = buildInvestorSeriesPatch(key, "scale 회귀 시험");
	assert.ok(series);
	const individual = series.groups[0]?.series.find((row) => row.label === "개인");
	assert.deepEqual(individual?.values, [311, 311]);
	resetInvestorSeries(key);
});
