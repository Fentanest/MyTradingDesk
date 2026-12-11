/**
 * Account Types
 */

export interface AccountInfo {
  account_no: string;
  account_no_full: string;
  account_type: string;
  prod_code: string;
  is_vps: boolean;
  mode: string;
  provider?: string;
  provider_display?: string;
  account_profile?: string;
  account_profile_display?: string;
}

export interface Holding {
  stock_code: string;
  stock_name: string;
  quantity: number;
  avg_price: number | null;
  current_price: number | null;
  eval_amount: number | null;
  profit_loss: number | null;
  profit_rate: number | null;
}

export interface Balance {
  deposit: number | null;
  total_eval: number | null;
  purchase_amount: number | null;
  eval_amount: number | null;
  profit_loss: number | null;
  deposit_formatted?: string;
  total_eval_formatted?: string;
  profit_loss_formatted?: string;
}

export interface BuyableInfo {
  stock_code: string;
  price: number;
  amount: number | null;
  quantity: number | null;
  currency?: string;
  exchange_rate?: number | null;
  amount_state?: "actual" | "unavailable";
  quantity_state?: "actual" | "estimated" | "unavailable";
  amount_formatted?: string;
}
