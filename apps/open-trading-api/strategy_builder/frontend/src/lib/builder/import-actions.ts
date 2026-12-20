import { screenText } from "@/lib/api/client";
import type { StoredStrategy } from "@/types/builder";

export type DeleteImportedStrategyDeps = {
  confirm: (message: string) => boolean;
  deleteStrategy: (id: string) => Promise<boolean>;
  loadConfirmedStrategies: () => Promise<StoredStrategy[]>;
};

export type DeleteImportedStrategyResult =
  | { status: "cancelled" }
  | { status: "deleted"; items: StoredStrategy[]; notice: string }
  | { status: "failed"; message: string };

/**
 * Delete confirmation + server-authoritative reload flow for imported strategy
 * cards. Kept pure so the confirm/delete/reload order is directly testable.
 */
export async function deleteImportedStrategy(
  item: Pick<StoredStrategy, "id" | "name">,
  deps: DeleteImportedStrategyDeps,
): Promise<DeleteImportedStrategyResult> {
  const confirmed = deps.confirm(`'${item.name}' 전략을 삭제할까요? 삭제한 전략은 되돌릴 수 없습니다.`);
  if (!confirmed) return { status: "cancelled" };
  try {
    const removed = await deps.deleteStrategy(item.id);
    if (!removed) return { status: "failed", message: "삭제할 전략을 다시 확인해주세요." };
    const items = await deps.loadConfirmedStrategies();
    return { status: "deleted", items, notice: `'${item.name}' 전략을 삭제했습니다.` };
  } catch (error) {
    const raw = error instanceof Error ? error.message : "";
    return {
      status: "failed",
      message: screenText(raw, "전략을 삭제하지 못했습니다. 보관 상태를 새로고침 후 확인해주세요."),
    };
  }
}
