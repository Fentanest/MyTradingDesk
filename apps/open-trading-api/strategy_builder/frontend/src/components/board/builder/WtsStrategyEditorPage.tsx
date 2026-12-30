"use client";

import Link from "next/link";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import { StrategyFlowEditor } from "@/generated/frontend-shared/strategy-editor/StrategyFlowEditor";
import type { StrategyEditorApiAdapter } from "@/generated/frontend-shared/strategy-editor/types";
import { buildYamlString } from "@/generated/frontend-shared/strategy-editor/flow-model";
import { humanizeServerValidationError, humanizeYamlBuildError } from "@/generated/frontend-shared/strategy/yamlNormalization";
import {
  deleteStrategyYaml,
  getStrategyTemplate,
  getStrategyVersion,
  getStrategyYaml,
  listStrategies,
  listStrategyTemplates,
  listStrategyVersions,
  restoreStrategyVersion,
  saveStrategyYaml,
  validateStrategyImport,
} from "@/lib/api/strategies";
import { deleteStrategy, loadConfirmedStrategies } from "@/lib/builder/storage";
import { deleteImportedStrategy } from "@/lib/builder/import-actions";
import { ImportedStrategyCard } from "./StrategyImportPage";
import { strategyYamlPreview } from "@/lib/builder/import-status";
import type { StoredStrategy } from "@/types/builder";

function rethrowWithFirstErrorDetail(err: unknown, fallback: string): never {
  const firstErr = (err as { payload?: { first_error?: { message?: unknown } } } | null)?.payload?.first_error;
  const detailMsg = typeof firstErr?.message === "string" ? firstErr.message.trim() : "";
  if (detailMsg) {
    const detail = humanizeServerValidationError(detailMsg);
    const baseMsg = err instanceof Error && err.message ? err.message.trim() : fallback;
    if (/[가-힣]/.test(baseMsg) && !baseMsg.includes(detail)) {
      throw new Error(`${baseMsg} (${detail})`);
    }
    if (!/[가-힣]/.test(baseMsg)) {
      throw new Error(detail);
    }
  }
  throw err;
}

function formatLegacyOpenError(itemName: string, err: unknown): string {
  const raw = (err instanceof Error ? err.message : typeof err === "string" ? err : "").trim();
  const ko = humanizeYamlBuildError(err);
  const detail =
    ko !== "입력 중인 조건 값을 확인해 주세요."
      ? raw && !/[가-힣]/.test(raw) && raw.includes(":")
        ? `${ko} (${raw})`
        : ko
      : /[가-힣]/.test(raw)
        ? raw
        : "손상된 전략 데이터 형식입니다. 조건이나 설정값을 읽을 수 없습니다.";
  return `'${itemName}' 기존 보관함 전략을 열지 못했습니다: ${detail}`;
}

export function WtsStrategyEditorPage() {
  const [theme, toggleTheme] = useDsTheme();
  const [legacyItems, setLegacyItems] = useState<StoredStrategy[]>([]);
  const [legacyOpen, setLegacyOpen] = useState(false);
  const [preview, setPreview] = useState<{ id: string; yaml: string } | null>(null);
  const [deletingId, setDeletingId] = useState("");
  const [legacyNotice, setLegacyNotice] = useState("");
  const [legacyOpenError, setLegacyOpenError] = useState<{ id: string; message: string } | null>(null);
  const externalOpenSeqRef = useRef(0);
  const [externalOpen, setExternalOpen] = useState<{
    key: number;
    yaml: string;
    notice?: string;
    asNewCopy?: boolean;
  } | null>(null);

  useEffect(() => {
    let active = true;
    loadConfirmedStrategies()
      .then((items) => {
        if (active) setLegacyItems(items);
      })
      .catch((err) => {
        if (!active) return;
        const detail = err instanceof Error && err.message ? err.message : "잠시 후 다시 시도해 주세요.";
        setLegacyNotice(`기존 보관함 전략을 불러오지 못했습니다: ${detail}`);
      });
    return () => {
      active = false;
    };
  }, []);

  const api = useMemo<StrategyEditorApiAdapter>(
    () => ({
      async listStrategies() {
        const res = await listStrategies();
        return (res.strategies ?? []).map((item) => ({
          id: item.id,
          name: item.name,
          description: item.description,
          category: item.category,
        }));
      },
      async listTemplates() {
        const res = await listStrategyTemplates();
        const items = res.templates ?? res.data ?? [];
        return items.map((tpl) => ({
          id: tpl.id,
          name: tpl.name,
          description: tpl.description,
          category: tpl.category,
          tags: tpl.tags,
        }));
      },
      async getStrategyYaml(id) {
        const res = await getStrategyYaml(id);
        return res.data;
      },
      async getTemplateYaml(id) {
        const res = await getStrategyTemplate(id);
        return { id: res.data.id, name: res.data.name, yaml: res.data.yaml };
      },
      async saveStrategyYaml(id, yaml, expectedSha256) {
        try {
          const res = await saveStrategyYaml(id, yaml, expectedSha256 ?? null);
          return res.data;
        } catch (err) {
          rethrowWithFirstErrorDetail(err, "전략을 저장하지 못했습니다.");
        }
      },
      async deleteStrategyYaml(id, expectedSha256) {
        await deleteStrategyYaml(id, expectedSha256 ?? null);
      },
      async validateYaml(yaml, signal) {
        const res = await validateStrategyImport({ yaml }, signal);
        const valid = Boolean(res?.status === "success" && res.report?.valid);
        const errors = (res?.report?.errors ?? []).map((msg) =>
          /[가-힣]/.test(msg) ? msg : humanizeServerValidationError(msg),
        );
        const warnings = res?.report?.warnings ?? [];
        const rawMessage = valid ? "검증 통과" : errors[0] || res?.message || "전략 내용을 확인해 주세요.";
        const message = valid || /[가-힣]/.test(rawMessage) ? rawMessage : humanizeServerValidationError(rawMessage);
        return {
          valid,
          message,
          errors,
          warnings,
        };
      },
      async listVersions(id) {
        return listStrategyVersions(id);
      },
      async getVersionYaml(id, versionId) {
        return getStrategyVersion(id, versionId);
      },
      async restoreVersion(id, versionId, expectedSha256) {
        try {
          return await restoreStrategyVersion(id, versionId, expectedSha256);
        } catch (err) {
          rethrowWithFirstErrorDetail(err, "버전 복원에 실패했습니다.");
        }
      },
    }),
    [],
  );

  const lastActiveSessionRef = useRef<number | null>(null);
  const handleActiveStrategyChange = useCallback(
    (ctx: { sessionKey: number }) => {
      if (lastActiveSessionRef.current === null) {
        lastActiveSessionRef.current = ctx.sessionKey;
        return;
      }
      if (lastActiveSessionRef.current !== ctx.sessionKey) {
        lastActiveSessionRef.current = ctx.sessionKey;
        setLegacyOpenError(null);
      }
    },
    [],
  );

  const handleOpenLegacy = (item: StoredStrategy) => {
    try {
      const yaml = buildYamlString(item.state);
      setLegacyOpenError(null);
      setExternalOpen({
        key: ++externalOpenSeqRef.current,
        yaml,
        notice: `'${item.name}' 기존 보관함 전략을 편집기에 열었습니다. [저장]하면 서버 .kis.yaml 전략으로 저장됩니다.`,
        asNewCopy: true,
      });
    } catch (err) {
      setLegacyOpenError({ id: item.id, message: formatLegacyOpenError(item.name, err) });
    }
  };

  const handleDeleteLegacy = async (item: StoredStrategy) => {
    if (deletingId) return;
    setDeletingId(item.id);
    try {
      const result = await deleteImportedStrategy(item, {
        confirm: (msg) => window.confirm(msg),
        deleteStrategy,
        loadConfirmedStrategies,
      });
      if (result.status === "deleted") {
        setLegacyItems(result.items);
        if (preview?.id === item.id) setPreview(null);
        setLegacyOpenError((prev) => (prev?.id === item.id ? null : prev));
        setLegacyNotice(result.notice);
      } else if (result.status === "failed") {
        setLegacyNotice(result.message);
      }
    } finally {
      setDeletingId("");
    }
  };

  const legacySlot =
    legacyItems.length > 0 || legacyNotice || legacyOpenError ? (
      <section className="ds-card ds-stack" style={{ padding: 16, marginTop: 8 }} aria-label="기존 보관함 전략">
        {legacyItems.length > 0 && (
          <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
            <button
              type="button"
              className="ds-btn ds-btn--secondary ds-btn--sm"
              aria-expanded={legacyOpen}
              onClick={() => setLegacyOpen((prev) => !prev)}
            >
              {legacyOpen ? "▾" : "▸"} 기존 보관함 전략 (워치봇 호환 · {legacyItems.length}건)
            </button>
            <Link className="ds-btn ds-btn--secondary ds-btn--sm" href="/watch-bot">
              워치봇에서 실행 설정
            </Link>
          </div>
        )}
        {legacyNotice && <p role="status" style={{ margin: 0, fontSize: 12 }}>{legacyNotice}</p>}
        {legacyOpenError && <p role="status" style={{ margin: 0, fontSize: 12 }}>{legacyOpenError.message}</p>}
        {legacyOpen && (
          <div className="ds-stack" style={{ gap: 10 }}>
            {legacyItems.map((item) => (
              <div key={item.id} className="ds-stack" style={{ gap: 6 }}>
                <ImportedStrategyCard
                  item={item}
                  previewOpen={preview?.id === item.id}
                  previewYaml={preview?.id === item.id ? preview.yaml : undefined}
                  locked={Boolean(deletingId)}
                  itemBusy={deletingId === item.id}
                  onTogglePreview={() => {
                    if (preview?.id === item.id) {
                      setPreview(null);
                      return;
                    }
                    try {
                      setPreview({ id: item.id, yaml: strategyYamlPreview(item.state) });
                      setLegacyOpenError((prev) => (prev?.id === item.id ? null : prev));
                    } catch (err) {
                      setLegacyOpenError({ id: item.id, message: formatLegacyOpenError(item.name, err) });
                    }
                  }}
                  onDelete={() => void handleDeleteLegacy(item)}
                />
                <div style={{ display: "flex", justifyContent: "flex-end" }}>
                  <button
                    type="button"
                    className="ds-btn ds-btn--primary ds-btn--sm"
                    onClick={() => handleOpenLegacy(item)}
                  >
                    편집기로 열기 (.kis.yaml로 승격)
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>
    ) : null;

  return (
    <BoardShell
      title="전략 편집기"
      subtitle="알고리즘 흐름도 설계 · YAML 가져오기/내보내기"
      active="/builder"
      theme={theme}
      onToggleTheme={toggleTheme}
    >
      <StrategyFlowEditor
        productMode="wts"
        defaultShowLiveOptions={true}
        api={api}
        onActiveStrategyChange={handleActiveStrategyChange}
        externalOpenRequest={externalOpen}
        legacyCustomStrategiesSlot={legacySlot}
        extraToolbarActions={
          <Link className="ds-btn ds-btn--secondary ds-btn--sm" href="/watch-bot">
            워치봇 실행
          </Link>
        }
      />
    </BoardShell>
  );
}
