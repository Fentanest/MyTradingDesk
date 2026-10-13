import { apiGet } from "./client";

export interface ApiGatewayUpstreamHealth {
  name: string;
  url: string;
  health_path: string;
  status: string;
  http_status?: number;
  message?: string;
  payload?: Record<string, unknown>;
}

export interface ApiGatewayHealthResponse {
  status: "healthy" | "degraded" | "error" | string;
  service: string;
  config_loaded: boolean;
  checked_at: string;
  upstream: ApiGatewayUpstreamHealth[];
}

export interface DeployMetadataService {
  service: string;
  image_ref: string;
  digest?: string;
  build_date?: string;
  git_commit?: string;
}

export interface DeployMetadataResponse {
  status: "ok" | "error" | string;
  stack: {
    image_namespace?: string;
    image_tag?: string;
    image_digest?: string;
    build_date?: string;
    git_commit?: string;
    image_pull_policy?: string;
  };
  services: DeployMetadataService[];
}

export interface WriteAuditTimelineEvent {
  timestamp: string;
  trace_id?: string;
  category: string;
  operation: string;
  user_id: string;
  mode?: string;
  route: string;
  outcome: string;
  status_code?: number;
  message?: string;
  stock_code?: string;
  exchange?: string;
  action?: string;
  quantity?: string;
  price?: string;
  order_no?: string;
  order_id?: string;
  reserved_order_no?: string;
  dry_run?: boolean;
  error_code?: string;
  hint?: string;
  retryable?: boolean;
  upstream_status?: string;
  kis_message?: string;
  kis_msg_code?: string;
  kis_rt_code?: string;
  timeline_key: string;
  summary: string;
  request?: Record<string, unknown>;
  response?: Record<string, unknown>;
}

export interface WriteAuditTimelineResponse {
  status: "ok" | "error" | string;
  events: WriteAuditTimelineEvent[];
  stats: {
    total: number;
    success_count: number;
    error_count: number;
  };
  filters: {
    limit: number;
    mode?: string;
    stock_code?: string;
    trace_id?: string;
    outcome?: string;
    operation?: string;
  };
}

export async function getWriteAuditTimeline(params?: {
  limit?: number;
  mode?: string;
  stockCode?: string;
  traceId?: string;
  outcome?: string;
  operation?: string;
}): Promise<WriteAuditTimelineResponse> {
  const search = new URLSearchParams();
  if (params?.limit) {
    search.set("limit", String(params.limit));
  }
  if (params?.mode) {
    search.set("mode", params.mode);
  }
  if (params?.stockCode) {
    search.set("stock_code", params.stockCode);
  }
  if (params?.traceId) {
    search.set("trace_id", params.traceId);
  }
  if (params?.outcome) {
    search.set("outcome", params.outcome);
  }
  if (params?.operation) {
    search.set("operation", params.operation);
  }
  const query = search.toString();
  return apiGet<WriteAuditTimelineResponse>(
    `/api/ops/write-audit${query ? `?${query}` : ""}`,
  );
}

export async function getDeployMetadata(): Promise<DeployMetadataResponse> {
  return apiGet<DeployMetadataResponse>("/api/ops/deploy-metadata");
}

export async function getApiGatewayHealth(): Promise<ApiGatewayHealthResponse> {
  return apiGet<ApiGatewayHealthResponse>("/api/health");
}
