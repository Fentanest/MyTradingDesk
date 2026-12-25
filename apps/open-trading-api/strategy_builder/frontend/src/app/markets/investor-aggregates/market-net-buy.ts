/**
 * 시장 전체 순매수 카드 — 데이터 계층.
 *
 * KIS 0404 투자자 매매추이의 최신 일별 행을 사용한다. 단위는 백만원,
 * 카드 표기는 억원(÷100)이며 결측은 null과 원천 사유를 보존한다.
 */

import { screenText } from "@/lib/api/client";
import {
  getInvestorDailyTrend,
  type InvestorAggregateDeskScope,
  type InvestorTimeTrendInvestors,
} from "@/lib/api/market";

export type MarketNetBuyScope = InvestorAggregateDeskScope;

const SCOPE_MARKET: Record<MarketNetBuyScope, "kospi" | "kosdaq" | "kospi200"> = {
  KOSPI: "kospi",
  KOSDAQ: "kosdaq",
  KOSPI200: "kospi200",
};

export interface MarketNetBuyStat {
  label: string;
  /** 순매수 대금(억원, 응답 백만원 ÷ 100 반올림). */
  amountEok: number | null;
  unavailableReason?: string;
  /** 기관계 세부(금융투자~연기금) 여부 — 카드에서 시각적으로 낮춰 표기. */
  sub?: boolean;
}

export interface MarketNetBuyData {
  scope: MarketNetBuyScope;
  /** 응답 최신 행의 영업일(YYYYMMDD) — 주말이면 최근 거래일. */
  basisDate: string;
  stats: MarketNetBuyStat[];
}

/** 0404 최신 amount 필드 → 카드 라벨. */
const FIELD_LABELS: { field: keyof InvestorTimeTrendInvestors; label: string; sub?: boolean }[] = [
  { field: "individual", label: "개인" },
  { field: "foreign_total", label: "외국인" },
  { field: "institution_total", label: "기관계" },
  { field: "securities", label: "금융투자", sub: true },
  { field: "invest_trust", label: "투자신탁", sub: true },
  { field: "private_fund", label: "사모펀드", sub: true },
  { field: "bank", label: "은행", sub: true },
  { field: "insurance", label: "보험", sub: true },
  { field: "merchant_bank", label: "종금", sub: true },
  { field: "pension_fund", label: "연기금", sub: true },
  { field: "other_corp", label: "기타법인" },
  { field: "state_org", label: "기타단체" },
];

export async function fetchMarketNetBuy(scope: MarketNetBuyScope, mode?: string): Promise<MarketNetBuyData> {
  void mode; // 공개 시장 데이터는 계좌 모드와 무관하다.
  const response = await getInvestorDailyTrend(SCOPE_MARKET[scope], "K");
  if (response.status !== "success" || !response.data) {
    throw new Error(screenText(response.message, "시장별 투자자 조회 실패"));
  }
  const latest = response.data.rows.at(-1);
  if (!latest?.date) {
    throw new Error(response.data.unavailable_reason || "투자자 매매동향의 기준 거래일을 확인하지 못했습니다. 다시 조회해 주세요.");
  }
  const summary = latest.amount;

  const stats: MarketNetBuyStat[] = [];
  for (const { field, label, sub } of FIELD_LABELS) {
    const millions = summary[field];
    stats.push({
      label,
      amountEok: millions == null ? null : Math.round(millions / 100),
      ...(millions == null ? {
        unavailableReason: response.data.unavailable_reason || "한국투자증권에서 순매수 대금을 제공하지 않았습니다.",
      } : {}),
      sub,
    });
  }
  return {
    scope,
  basisDate: latest.date,
    stats,
  };
}
