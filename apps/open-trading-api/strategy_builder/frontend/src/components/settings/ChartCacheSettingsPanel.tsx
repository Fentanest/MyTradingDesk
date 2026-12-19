"use client";

import { useEffect, useId, useState } from "react";
import {
  CHART_CACHE_SETTINGS, DEFAULT_CHART_CACHE_POLICY, getChartCacheSettings,
  type ChartCachePolicy, type ChartCacheSettings,
} from "@/components/markets/shared/desk/live/minute-source";
import { apiPatch } from "@/lib/api/client";
import { issueOperatorChallenge } from "@/lib/api/system-status";
import { webSessionChain } from "@/lib/api/web-session";
import { randomUUID } from "@/lib/random-uuid";

export async function saveChartCachePolicy(policy: ChartCachePolicy) {
  const session = webSessionChain();
  const idempotency_key = `chart-cache-${randomUUID()}`;
  const challenge = await issueOperatorChallenge({
    operation_class: "chart_cache_settings_update",
    scope: { request_id: "settings:chart-cache" },
    idempotency_key,
  });
  session.check();
  await apiPatch(CHART_CACHE_SETTINGS, { ...policy, idempotency_key, challenge_id: challenge.challenge_id });
  session.check();
}

const byteFormat = new Intl.NumberFormat("ko-KR");

/** 원시 바이트를 사람이 읽기 쉬운 단위로 표시한다(1024 기준, 1024 미만은 B). */
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes)) return "—";
  const value = Math.max(0, bytes);
  if (value < 1024) return `${Math.round(value)} B`;
  const units = ["KB", "MB", "GB", "TB", "PB"];
  let scaled = value / 1024;
  let unit = 0;
  while (scaled >= 1024 && unit < units.length - 1) {
    scaled /= 1024;
    unit += 1;
  }
  return `${scaled.toFixed(1)} ${units[unit]}`;
}

export function ChartCacheUsage({ status, unavailable }: {
  status: ChartCacheSettings["status"];
  unavailable: boolean;
}) {
  if (!status || unavailable) return <p className="ds-muted" role="status">차트 캐시 사용량을 확인할 수 없습니다.</p>;
  return (
    <>
      <dl className="ds-row" style={{ gap: 16, flexWrap: "wrap", margin: "12px 0 0" }}>
        {([["전체 사용량", status.used_bytes], ["보호 중인 자료", status.protected_bytes], ["저장 한도", status.limit_bytes]] as const)
          .map(([label, value]) => (
            <div key={label}>
              <dt className="ds-caption">{label}</dt>
              <dd className="ds-data-md" style={{ margin: 0 }} title={`${byteFormat.format(value)} B`}>{formatBytes(value)}</dd>
            </div>
          ))}
      </dl>
      {status.protected_overflow && (
        <p className="ds-negative" role="status">보호 중인 자료가 저장 한도를 초과했습니다. 보호가 풀릴 때까지 자료를 유지합니다.</p>
      )}
    </>
  );
}

export function ChartCacheSettingsPanel() {
  const heading = useId();
  const [settings, setSettings] = useState<ChartCacheSettings | null>(null);
  const [draft, setDraft] = useState(DEFAULT_CHART_CACHE_POLICY);
  const [state, setState] = useState<"loading" | "ready" | "saving" | "error">("loading");
  const [message, setMessage] = useState("");
  const [reload, setReload] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    void getChartCacheSettings(controller.signal).then(value => {
      if (controller.signal.aborted) return;
      setSettings(value);
      setDraft({ release_policy: value.release_policy, idle_ttl_sec: value.idle_ttl_sec });
      setState("ready");
    }).catch(() => {
      if (!controller.signal.aborted) setState("error");
    });
    return () => controller.abort();
  }, [reload]);

  const busy = state === "loading" || state === "saving";
  const changed = settings?.release_policy !== draft.release_policy || settings?.idle_ttl_sec !== draft.idle_ttl_sec;
  const save = async (event: React.FormEvent) => {
    event.preventDefault();
    if (state !== "ready" || !changed) return;
    setState("saving");
    setMessage("");
    try {
      await saveChartCachePolicy(draft);
      setSettings(previous => previous && { ...previous, ...draft });
      setMessage("차트 보호 설정을 저장했습니다.");
    } catch {
      setMessage("차트 보호 설정을 저장하지 못했습니다.");
    } finally {
      setState("ready");
    }
  };

  return (
    <section className="ds-card" aria-labelledby={heading} style={{ padding: 16, marginTop: 14 }}>
      <h2 id={heading} style={{ margin: "0 0 6px" }}>차트 자료 보호</h2>
      <p className="ds-muted" style={{ margin: "0 0 12px" }}>
        보호 중에는 열린 차트의 자료를 저장 한도에 도달해도 지우지 않습니다.
        연결이 {settings?.disconnect_reclaim_sec ?? 180}초 동안 끊기면 보호가 풀립니다.
      </p>
      <form onSubmit={save} className="ds-row" style={{ gap: 8, flexWrap: "wrap", alignItems: "center" }}>
        <label>보호 해제 시점{" "}
          <select className="ds-select" disabled={state !== "ready"} value={draft.release_policy}
            onChange={event => {
              const release_policy = event.target.value as ChartCachePolicy["release_policy"];
              setDraft({ release_policy, idle_ttl_sec: release_policy === "idle_ttl" ? 300 : null });
            }}>
            <option value="close_only">화면을 닫을 때만 보호 해제</option>
            <option value="on_hide">화면이 숨겨지면 보호 해제</option>
            <option value="idle_ttl">숨김 유지 시간 후 보호 해제</option>
          </select>
        </label>
        {draft.release_policy === "idle_ttl" && (
          <label>숨김 유지 시간{" "}
            <select className="ds-select" disabled={state !== "ready"} value={draft.idle_ttl_sec ?? 300}
              onChange={event => setDraft({ ...draft, idle_ttl_sec: Number(event.target.value) as 300 | 900 | 1800 })}>
              <option value={300}>5분 (300초)</option>
              <option value={900}>15분 (900초)</option>
              <option value={1800}>30분 (1800초)</option>
            </select>
          </label>
        )}
        <button type="submit" className="ds-btn ds-btn--primary" disabled={state !== "ready" || !changed}>
          {state === "saving" ? "저장 중" : "저장"}
        </button>
        <button type="button" className="ds-btn ds-btn--utility" disabled={busy} onClick={() => {
          setState("loading");
          setMessage("");
          setReload(value => value + 1);
        }}>다시 조회</button>
      </form>
      {state === "loading" && <p className="ds-muted" role="status">차트 보호 설정을 불러오는 중입니다.</p>}
      {state === "error" && <p className="ds-negative" role="alert">차트 보호 설정을 불러오지 못했습니다.</p>}
      {message && <p role="status">{message}</p>}
      {settings && <ChartCacheUsage status={settings.status} unavailable={settings.status_unavailable} />}
    </section>
  );
}
