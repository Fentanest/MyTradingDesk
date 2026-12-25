/**
 * 전략 타입 정의
 */

import type {
  IndicatorConfig,
  ConditionGroup,
  StrategyListResponse as SharedStrategyListResponse,
  StrategyDetailResponse as SharedStrategyDetailResponse,
} from "@/generated/frontend-shared/strategy/api-types";

export type {
  IndicatorConfig,
  Condition,
  ConditionGroup,
  Category,
  CategoryListResponse,
} from "@/generated/frontend-shared/strategy/api-types";

export interface Strategy {
  id: string;
  name: string;
  description: string;
  category: string;
  tags?: string[];
}

export interface StrategyDetail extends Strategy {
  indicators: IndicatorConfig[];
  entry: ConditionGroup;
  exit: ConditionGroup;
  params: Record<string, number | string>;
  risk_management: RiskConfig;
}

export interface RiskConfig {
  stop_loss?: { enabled: boolean; percent: number };
  take_profit?: { enabled: boolean; percent: number };
  trailing_stop?: { enabled: boolean; percent: number; bull_percent?: number; activation_profit_pct?: number };
  time_stop?: { enabled: boolean; force_exit_at_hhmm: string };
  entry_window?: {
    enabled: boolean;
    allow_entry_after_hhmm: string;
    allow_entry_before_hhmm: string;
    allow_overnight: boolean;
  };
  profit_protect?: {
    enabled: boolean;
    activation_profit_pct?: number;
    protect_profit_pct?: number;
  };
  regime_guard?: {
    enabled: boolean;
    bull_floor?: number;
    regime_lookback?: number;
    rsi_period?: number;
    trend_period?: number;
    bull_sell_fraction?: number;
  };
  max_daily_buys_per_symbol?: number;
}

export interface StrategyListResponse extends SharedStrategyListResponse<Strategy> {}

export interface StrategyDetailResponse extends SharedStrategyDetailResponse<StrategyDetail> {}
