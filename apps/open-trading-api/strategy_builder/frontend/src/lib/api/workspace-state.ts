import { apiGet, apiPost } from "./client";
import type { StoredStrategy } from "@/types/builder";
import type {
  WorkspaceEnvelope,
  WorkspaceStockEntry,
  WorkspaceStocksPayload,
} from "@/generated/frontend-shared/api/workspace-types";

export type {
  WorkspaceEnvelope,
  WorkspaceStockEntry,
  WorkspaceStocksPayload,
} from "@/generated/frontend-shared/api/workspace-types";

export interface BuilderCustomStrategiesPayload {
  user: string;
  mode: string;
  count: number;
  updated_at?: string;
  strategies: StoredStrategy[];
}

export async function listBuilderCustomStrategies(): Promise<BuilderCustomStrategiesPayload> {
  const response = await apiGet<WorkspaceEnvelope<BuilderCustomStrategiesPayload>>(
    "/api/workspace/strategy-builder/custom-strategies"
  );
  return response.data;
}

export async function mutateBuilderCustomStrategy(
  mutation: { strategy?: StoredStrategy; delete_id?: string; expected?: StoredStrategy },
): Promise<BuilderCustomStrategiesPayload> {
  const response = await apiPost<WorkspaceEnvelope<BuilderCustomStrategiesPayload>>(
    "/api/workspace/strategy-builder/custom-strategies/import", mutation,
  );
  return response.data;
}

export async function listExecuteWorkspaceStocks(): Promise<WorkspaceStocksPayload> {
  const response = await apiGet<WorkspaceEnvelope<WorkspaceStocksPayload>>(
    "/api/workspace/strategy-builder/execute-stocks"
  );
  return response.data;
}

export async function syncExecuteWorkspaceStocks(
  entries: WorkspaceStockEntry[],
): Promise<WorkspaceStocksPayload> {
  const response = await apiPost<WorkspaceEnvelope<WorkspaceStocksPayload>>(
    "/api/workspace/strategy-builder/execute-stocks",
    { entries }
  );
  return response.data;
}
