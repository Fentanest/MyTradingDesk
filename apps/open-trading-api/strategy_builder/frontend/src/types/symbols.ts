/**
 * Symbols Types
 * 
 * Stock Master File Management System
 */

export interface Symbol {
  code: string;
  name: string;
  /** 마스터가 시장을 알려 주지 않으면 null(시장 미확인). */
  exchange: "kospi" | "kosdaq" | null;
  exchange_name: string;
}

export interface SymbolSearchResponse {
  query: string;
  total: number;
  items: Symbol[];
  /** 마스터 수집 전 기본 목록 — 일부 결과만 */
  partial?: boolean;
  /** 마스터 파일을 읽지 못해 이전 목록을 쓴 응답 */
  stale?: boolean;
  /** 실제 사용한 목록의 기준 시각(ISO) */
  master_fetched_at?: string;
}

export interface MasterStatus {
  kospi_count: number;
  kosdaq_count: number;
  total_count: number;
  kospi_updated: string | null;
  kosdaq_updated: string | null;
  needs_update: boolean;
}

export interface CollectResult {
  success: boolean;
  kospi_count: number;
  kosdaq_count: number;
  total_count: number;
  errors: string[];
}

export interface UsCollectResult {
  success: boolean;
  total_count: number;
}
