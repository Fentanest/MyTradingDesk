"use client";

import {
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { AlertTriangle, Bell, BellOff, BellRing, X } from "@/generated/frontend-shared/ui/icons";
import {
  trippedMetricKeys,
  type JobRisk,
  type RiskMetric,
  type WorkspaceRisk,
} from "@/lib/watch-bot/risk";

type NotificationPermissionState =
  | "default"
  | "granted"
  | "denied"
  | "insecure"
  | "unsupported";

interface AlertLine {
  key: string;
  jobName: string;
  metric: RiskMetric;
}

interface WatchBotRiskAlertsProps {
  risk: WorkspaceRisk;
  killSwitch: boolean;
  attention: { issues: number; recovering: number };
}

const permissionListeners = new Set<() => void>();

/** 비보안 문맥(HTTP)은 권한 API 조회보다 먼저 분류한다 — 브라우저 설정 문제가 아니다. */

/** D538: 킬스위치는 보호 청산(자동 손절·익절)까지 모든 주문 실행을 중지한다. 확인 모달·배지가 같은 사실을 말한다. */
export const KILL_SWITCH_BADGE_TEXT = "전체 주문 차단 중 (손절·익절 포함)";
export const KILL_SWITCH_WARNING_TEXT =
  "킬스위치 활성: 신규 매수뿐 아니라 자동 손절·익절(보호 청산)도 중지됩니다. 기존 보유 종목은 직접 관리해 주세요.";
export const KILL_SWITCH_CONFIRM_ON_TEXT =
  "이 화면의 모든 워치봇 주문 실행을 차단합니다. 신규 매수뿐 아니라 자동 손절·익절(보호 청산)도 모두 중지되므로 기존 보유 종목은 직접 관리해야 합니다. 이미 접수된 주문이나 증권사 잔류 스톱은 취소하지 않습니다. 킬스위치를 해제하면 활성 작업의 주문 실행이 재개됩니다.";

export function readNotificationPermission(): NotificationPermissionState {
  if (typeof window === "undefined") return "unsupported";
  if (window.isSecureContext === false) return "insecure";
  if (!("Notification" in window)) return "unsupported";
  return Notification.permission;
}

function subscribePermission(callback: () => void) {
  permissionListeners.add(callback);
  return () => permissionListeners.delete(callback);
}

function notifyPermissionListeners() {
  permissionListeners.forEach((callback) => callback());
}

function useNotificationPermission(): NotificationPermissionState {
  return useSyncExternalStore(
    subscribePermission,
    readNotificationPermission,
    () => "default",
  );
}

function collectLines(
  jobRisks: JobRisk[],
  severity: "trip" | "warn",
): AlertLine[] {
  return jobRisks.flatMap((jobRisk) =>
    jobRisk.metrics
      .filter((metric) => metric.severity === severity)
      .map((metric) => ({
        key: metric.key,
        jobName: jobRisk.job.name,
        metric,
      })),
  );
}

function formatNumber(value: number): string {
  return value.toLocaleString("ko-KR", { maximumFractionDigits: 1 });
}

export function NotificationControl({
  permission,
  onEnable,
}: {
  permission: NotificationPermissionState;
  onEnable: () => void;
}) {
  if (permission === "unsupported") return null;
  if (permission === "insecure") {
    return (
      <span className="ds-row ds-caption">
        <BellOff className="ds-icon ds-icon--sm" /> HTTP 연결에서는 데스크톱 알림을 사용할 수 없습니다. 화면에서 알림을 확인하세요.
      </span>
    );
  }
  if (permission === "granted") {
    return (
      <span className="ds-row ds-caption">
        <BellRing className="ds-icon ds-icon--sm" /> 데스크톱 알림 켜짐
      </span>
    );
  }
  if (permission === "denied") {
    return (
      <span className="ds-row ds-caption">
        <BellOff className="ds-icon ds-icon--sm" /> 알림 차단됨(브라우저 설정)
      </span>
    );
  }
  return (
    <button
      type="button"
      className="ds-btn ds-btn--sm ds-btn--utility"
      onClick={onEnable}
    >
      <Bell className="ds-icon ds-icon--sm" /> 데스크톱 알림 켜기
    </button>
  );
}

function AlertRow({
  line,
  tone,
  onDismiss,
}: {
  line: AlertLine;
  tone: "trip" | "warn";
  onDismiss: () => void;
}) {
  const color = tone === "trip" ? "var(--ds-danger)" : "var(--ds-warning)";
  return (
    <li
      className="ds-row"
      style={{
        justifyContent: "space-between",
        gap: 12,
        padding: "8px 10px",
        borderRadius: "var(--ds-radius-md)",
        background: "var(--ds-surface-sunken)",
      }}
    >
      <span className="ds-row ds-data-sm" style={{ minWidth: 0, flexWrap: "wrap" }}>
        <span
          className={`ds-dot ${tone === "trip" ? "ds-dot--danger" : "ds-dot--warn"}`}
        />
        <strong>{line.jobName}</strong>
        <span className="ds-caption">· {line.metric.label}</span>
        <span className="ds-num" style={{ color, fontWeight: 700 }}>
          {formatNumber(line.metric.value)}/{formatNumber(line.metric.limit)}
          {line.metric.unit}
          {tone === "trip"
            ? " 초과"
            : ` (${Math.round(line.metric.ratio * 100)}% 소진)`}
        </span>
      </span>
      <button
        type="button"
        className="ds-icon-btn"
        aria-label={`${line.jobName} ${line.metric.label} 알림 닫기`}
        onClick={onDismiss}
      >
        <X className="ds-icon ds-icon--sm" />
      </button>
    </li>
  );
}

/**
 * 워크스페이스의 서킷·킬스위치·오류·복구를 한 개의 조건부 주의 슬롯에 모은다.
 * 기존 대시보드 폴링 결과만 소비하며, 새로 트립된 지표에 한해서 브라우저 알림을
 * 한 번 전송한다. 알림 API가 없거나 권한이 거부돼도 화면 배너는 항상 남는다.
 */
export function WatchBotRiskAlerts({
  risk,
  killSwitch,
  attention,
}: WatchBotRiskAlertsProps) {
  const permission = useNotificationPermission();
  const [dismissedKeys, setDismissedKeys] = useState<Set<string>>(
    () => new Set(),
  );
  const previousTrippedRef = useRef<Set<string>>(new Set());

  useEffect(() => {
    const current = trippedMetricKeys(risk);
    const fresh = [...current].filter(
      (key) => !previousTrippedRef.current.has(key),
    );
    previousTrippedRef.current = current;
    if (
      fresh.length === 0 ||
      typeof window === "undefined" ||
      window.isSecureContext === false ||
      !("Notification" in window) ||
      Notification.permission !== "granted"
    ) {
      return;
    }

    const lines = collectLines(risk.jobRisks, "trip").filter((line) =>
      fresh.includes(line.key),
    );
    const body = lines
      .slice(0, 4)
      .map(
        (line) =>
          `${line.jobName} · ${line.metric.label} ${formatNumber(line.metric.value)}/${formatNumber(line.metric.limit)}${line.metric.unit}`,
      )
      .join("\n");
    try {
      new Notification("워치봇 위험 한도 초과", {
        body: body || "리스크 한도를 초과한 작업이 있습니다.",
        tag: "watch-bot-risk",
      });
    } catch {
      // 사용자 제스처 없는 알림 생성을 막는 브라우저에서는 화면 배너가 대체한다.
    }
  }, [risk]);

  const trips = collectLines(risk.jobRisks, "trip").filter(
    (line) => !dismissedKeys.has(line.key),
  );
  const warnings = collectLines(risk.jobRisks, "warn").filter(
    (line) => !dismissedKeys.has(line.key),
  );
  const hasAttention = attention.issues > 0 || attention.recovering > 0;
  if (
    trips.length === 0 &&
    warnings.length === 0 &&
    !killSwitch &&
    !hasAttention
  ) {
    return null;
  }

  const danger = trips.length > 0 || killSwitch || attention.issues > 0;
  const color = danger ? "var(--ds-danger)" : "var(--ds-warning)";
  const enableNotifications = async () => {
    if (typeof window === "undefined" || window.isSecureContext === false || !("Notification" in window)) return;
    try {
      await Notification.requestPermission();
    } catch {
      // 권한 요청 실패도 permission snapshot을 다시 읽어 화면 상태에 반영한다.
    }
    notifyPermissionListeners();
  };
  const dismiss = (key: string) => {
    setDismissedKeys((previous) => new Set(previous).add(key));
  };

  return (
    <section
      className="ds-card"
      role="alert"
      aria-live="assertive"
      style={{ borderColor: color }}
    >
      <div className="ds-card-head" style={{ padding: "0 0 12px", flexWrap: "wrap", gap: 12 }}>
        <div className="ds-row" style={{ color, flexWrap: "wrap" }}>
          <AlertTriangle className="ds-icon" />
          <strong style={{ whiteSpace: "nowrap" }}>리스크 알림</strong>
          {killSwitch ? (
            <span className="ds-badge" style={{ color, borderColor: color, whiteSpace: "nowrap" }}>
              {KILL_SWITCH_BADGE_TEXT}
            </span>
          ) : null}
        </div>
        <NotificationControl
          permission={permission}
          onEnable={() => void enableNotifications()}
        />
      </div>

      {killSwitch ? (
        <p style={{ color, margin: "12px 0 0", fontWeight: 600 }}>{KILL_SWITCH_WARNING_TEXT}</p>
      ) : null}

      {trips.length > 0 || warnings.length > 0 ? (
        <ul
          style={{
            display: "grid",
            gap: 6,
            listStyle: "none",
            margin: "12px 0 0",
            padding: 0,
          }}
        >
          {trips.map((line) => (
            <AlertRow
              key={line.key}
              line={line}
              tone="trip"
              onDismiss={() => dismiss(line.key)}
            />
          ))}
          {warnings.map((line) => (
            <AlertRow
              key={line.key}
              line={line}
              tone="warn"
              onDismiss={() => dismiss(line.key)}
            />
          ))}
        </ul>
      ) : null}

      {hasAttention ? (
        <div style={{ marginTop: 12, color }}>
          <div className="ds-row" style={{ flexWrap: "wrap" }}>
            {attention.issues > 0 ? (
              <span className="ds-badge" style={{ color, borderColor: color }}>
                오류/주의 {attention.issues}개
              </span>
            ) : null}
            {attention.recovering > 0 ? (
              <span className="ds-badge ds-badge--muted">
                복구 상태 {attention.recovering}개
              </span>
            ) : null}
          </div>
          <p className="ds-caption" style={{ margin: "8px 0 0" }}>
            {attention.issues > 0
              ? "마지막 오류가 남은 작업을 먼저 확인한 뒤 체크포인트 복구 흐름을 점검하세요."
              : "복구 메모와 체크포인트가 계속 전진하는지 확인하세요."}
          </p>
        </div>
      ) : null}
    </section>
  );
}
