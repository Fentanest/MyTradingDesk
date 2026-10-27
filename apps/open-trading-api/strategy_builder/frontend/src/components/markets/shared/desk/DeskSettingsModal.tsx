"use client";

/**
 * 정식 데스크 설정 모달 — 구 앱 셸 설정의 운영 기능을 ds-* 표면으로 이관했다.
 *
 * 구 모달 항목 대응(전수):
 *   ① 주문/계좌 브로커 선택(한투/키움/LS/토스) — **실동작**. 서버 변이가
 *      아니라 브라우저 로컬 저장(`execution-broker-provider`)이고, 이후 모든
 *      API 요청의 `X-Execution-Broker` 헤더로 전달된다(client.ts). 선택지는
 *      GET /api/execution/providers 의 env 자격증명 구성 목록으로 제한한다.
 *   ② 계좌 프로필 — 구 모달과 동일하게 실전(prod) 고정 표시. 프런트가
 *      paper 를 prod 로 강제하므로(getStoredExecutionProfile) 토글은 없다.
 *   ③ 종목 마스터파일 — GET /api/symbols/status 상태와
 *      POST /api/symbols/collect(국내)·/api/symbols/us/collect(미국) 수집/갱신.
 *      두 시장 결과를 따로 보이고, 한쪽이 실패해도 다른 쪽 결과는 남긴다.
 *   ④ 시세 인증 — AuthProvider를 통해 GET /api/auth/status와
 *      POST /api/auth/login(prod)을 사용한다. 토큰 만료 복구의 정식 표면이다.
 *
 * 렌더 위치: 토큰 상속을 위해 `.ds-root`(DeskLayout) 서브트리 안에서 쓴다.
 * position:fixed 오버레이라 DOM 위치는 화면 배치에 영향을 주지 않는다.
 */

import { screenText } from "@/lib/api/client";
import { useCallback, useEffect, useState } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  Database,
  Radio,
  RefreshCw,
  Shield,
  Wallet,
  X,
} from "@/generated/frontend-shared/ui/icons";
import { useAuth, useExecutionBroker } from "@/hooks";
import { getExecutionProviders } from "@/lib/api/execution";
import { collectMasterFiles, collectUsMasterFile, getMasterStatus } from "@/lib/api/symbols";
import type { CollectResult, MasterStatus, UsCollectResult } from "@/types/symbols";
import {
  executionBrokerLabel,
  type ExecutionBrokerProvider,
} from "@/types/execution";

import { resetOrderConfirmation } from "@/lib/order-confirmation";

const BROKERS: ExecutionBrokerProvider[] = ["kis", "kiwoom", "ls", "toss"];

function formatCount(value: number | undefined): string {
  return Number.isFinite(value) ? Number(value).toLocaleString() : "—";
}

function formatTimestamp(value: string): string {
  const normalized = value.includes("T") ? value : value.replace(" ", "T");
  const date = new Date(normalized);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
}

/** 국내·미국 마스터 갱신 결과를 시장별 문구로 — 성공은 안내, 실패는 오류 줄에 둔다. */
export function masterCollectSummary(
  domestic: PromiseSettledResult<CollectResult>,
  us: PromiseSettledResult<UsCollectResult>,
): { message: string | null; error: string | null } {
  const done: string[] = [];
  const failed: string[] = [];
  if (domestic.status === "fulfilled" && domestic.value.success) {
    done.push(`국내 KOSPI ${formatCount(domestic.value.kospi_count)} / KOSDAQ ${formatCount(domestic.value.kosdaq_count)}`);
  } else {
    const reason = domestic.status === "fulfilled"
      ? domestic.value.errors.join(" · ")
      : domestic.reason instanceof Error ? domestic.reason.message : "";
    failed.push(`국내 갱신 실패 · ${screenText(reason, "기존 목록을 유지합니다.")}`);
  }
  if (us.status === "fulfilled" && us.value.success) {
    done.push(`미국 ${formatCount(us.value.total_count)}종목`);
  } else {
    failed.push("미국 갱신 실패 · 기존 목록을 유지합니다.");
  }
  return {
    message: done.length ? `갱신 완료 · ${done.join(" · ")}` : null,
    error: failed.length ? failed.join(" / ") : null,
  };
}

/** KOSPI/KOSDAQ 갱신 시각 중 더 최근 것 — 구 모달과 같은 규칙. */
function latestMasterTimestamp(status: MasterStatus | null): string | null {
  if (!status) return null;
  const candidates = [status.kospi_updated, status.kosdaq_updated].filter(
    (value): value is string =>
      typeof value === "string" && value.trim().length > 0,
  );
  if (candidates.length === 0) return null;
  return candidates.sort(
    (left, right) => new Date(right).getTime() - new Date(left).getTime(),
  )[0];
}

function SettingsSection({
  icon,
  title,
  children,
}: {
  icon: React.ReactNode;
  title: string;
  children: React.ReactNode;
}) {
  return (
    <section className="ds-stack" style={{ gap: "var(--ds-space-xs)" }}>
      <div className="ds-row" style={{ color: "var(--ds-ink-secondary)" }}>
        {icon}
        <span className="ds-prose-title">{title}</span>
      </div>
      <div
        className="ds-card ds-card--sunken ds-stack"
        style={{ gap: "var(--ds-space-sm)" }}
      >
        {children}
      </div>
    </section>
  );
}

export function DeskSettingsModal({
  open,
  onClose,
  onBrokerChange,
}: {
  open: boolean;
  onClose: () => void;
  /** 브로커 로컬 저장 직후 호출 — 소비자가 계좌/주문 도메인을 재동기화한다. */
  onBrokerChange?: (provider: ExecutionBrokerProvider) => void;
}) {
  const { provider, setProvider, profileLabel } = useExecutionBroker();
  const {
    status: auth,
    isLoading: authLoading,
    error: authError,
    login,
    checkStatus,
  } = useAuth();

  // env 자격증명이 구성된 브로커 목록. null = 미로딩 — 구 모달과 같이 로딩
  // 전에는 전부 허용해 UI 가 막히지 않게 한다.
  const [configured, setConfigured] = useState<string[] | null>(null);
  const [master, setMaster] = useState<MasterStatus | null>(null);
  const [masterError, setMasterError] = useState<string | null>(null);
  const [masterMessage, setMasterMessage] = useState<string | null>(null);
  const [isCollecting, setIsCollecting] = useState(false);

  const refreshMaster = useCallback(async () => {
    try {
      const data = await getMasterStatus();
      setMaster(data);
      setMasterError(null);
    } catch (error: unknown) {
      setMasterError(screenText(error instanceof Error ? error.message : "", "조회 실패"));
    }
  }, []);

  // 열릴 때마다 계좌/마스터/인증 상태를 새로 조회한다.
  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    void getExecutionProviders()
      .then((data) => {
        if (!cancelled) setConfigured(data.providers.map((p) => p.provider));
      })
      .catch(() => {
        if (!cancelled) setConfigured(null);
      });
    void refreshMaster();
    void checkStatus();
    return () => {
      cancelled = true;
    };
  }, [checkStatus, open, refreshMaster]);

  const handleCollectMaster = async () => {
    if (isCollecting) return;
    setIsCollecting(true);
    setMasterError(null);
    setMasterMessage(null);
    try {
      // 두 시장은 서로 독립이다. 한쪽 실패가 다른 쪽 결과를 지우지 않는다.
      const [domestic, us] = await Promise.allSettled([collectMasterFiles(), collectUsMasterFile()]);
      await refreshMaster();
      const summary = masterCollectSummary(domestic, us);
      setMasterMessage(summary.message);
      if (summary.error) setMasterError(summary.error);
    } finally {
      setIsCollecting(false);
    }
  };

  const handleProdLogin = async () => {
    await login("prod");
  };

  // ESC 로 닫기.
  useEffect(() => {
    if (!open) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, onClose]);

  if (!open) return null;

  const masterUpdated = latestMasterTimestamp(master);

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label="데스크 설정"
      style={{
        position: "fixed",
        inset: 0,
        zIndex: 120,
        display: "flex",
        alignItems: "center",
        justifyContent: "center",
        padding: "var(--ds-space-lg)",
      }}
    >
      {/* 오버레이 클릭으로 닫기 */}
      <button
        type="button"
        aria-label="설정 닫기"
        onClick={onClose}
        style={{
          position: "absolute",
          inset: 0,
          border: "none",
          padding: 0,
          background: "rgba(0, 0, 0, 0.5)",
          backdropFilter: "blur(2px)",
          cursor: "default",
        }}
      />

      <div
        className="ds-modal ds-stack"
        style={{
          position: "relative",
          width: "min(94vw, 460px)",
          maxHeight: "min(86vh, 760px)",
          overflow: "auto",
          gap: "var(--ds-space-md)",
        }}
      >
        <div className="ds-row">
          <span className="ds-prose-h3">설정</span>
          <div className="ds-topbar-spacer" />
          <button
            type="button"
            className="ds-icon-btn"
            aria-label="설정 닫기"
            onClick={onClose}
          >
            <X className="ds-icon ds-icon--sm" />
          </button>
        </div>
        <p className="ds-caption" style={{ marginTop: "-6px" }}>
          주문 계좌, 종목 마스터, 한국투자증권 실전 시세 인증을 관리합니다.
        </p>

        {/* ① 연결 계좌 — 주문/계좌 브로커 */}
        <button type="button" className="ds-btn ds-btn--secondary" onClick={() => resetOrderConfirmation()}>주문 확인창 다시 켜기</button>
          <SettingsSection
          icon={<Radio className="ds-icon ds-icon--sm" />}
          title="연결 계좌 — 주문/계좌 브로커"
        >
          <p className="ds-caption">
            실제 주문, 보유 주식, 평가금액, 미체결 조회만 선택한 브로커 계좌를
            사용합니다. 차트와 시세 수집은 계속 한국투자증권 실전 시세를
            사용합니다.
          </p>
          <div className="ds-grid-2">
            {BROKERS.map((candidate) => {
              const isActive = provider === candidate;
              const isConfigured =
                configured === null || configured.includes(candidate);
              return (
                <button
                  key={candidate}
                  type="button"
                  disabled={!isConfigured}
                  title={
                    isConfigured
                      ? undefined
                      : "계좌 설정이 없어 선택할 수 없습니다"
                  }
                  className={`ds-btn ${isActive ? "ds-btn--primary" : "ds-btn--secondary"}`}
                  onClick={() => {
                    if (!isConfigured || isActive) return;
                    setProvider(candidate);
                    onBrokerChange?.(candidate);
                  }}
                >
                  {executionBrokerLabel(candidate)}
                  {isConfigured ? "" : " · 설정 없음"}
                </button>
              );
            })}
          </div>
          <p className="ds-caption">
            현재 활성 브로커: <strong>{executionBrokerLabel(provider)}</strong>{" "}
            — 선택은 이 브라우저에 저장되어 이후 주문·계좌 조회에 사용됩니다.
          </p>
          {/* 키움 실계좌 경고 — 항상 노출(필수 문구) */}
          <div
            className="ds-row"
            style={{
              alignItems: "flex-start",
              padding: "8px 10px",
              borderRadius: "var(--ds-radius-md)",
              border: "1px solid var(--ds-danger)",
              color: "var(--ds-danger)",
            }}
          >
            <AlertTriangle
              className="ds-icon ds-icon--sm"
              style={{ marginTop: 2 }}
            />
            <span className="ds-prose-sm">
              키움증권은 <strong>실계좌</strong>입니다. 키움 선택 시 주문·계좌
              조회가 실계좌 기준으로 동작하므로 실주문 테스트를 금지합니다.
            </span>
          </div>
        </SettingsSection>

        {/* ② 실행 프로파일 — 구 모달과 동일하게 실전 고정 */}
        <SettingsSection
          icon={<Wallet className="ds-icon ds-icon--sm" />}
          title="실행 프로파일"
        >
          <div className="ds-row">
            <span className="ds-badge ds-badge--solid">{profileLabel}</span>
            <span
              className="ds-badge ds-badge--muted"
              title="실전 계좌만 지원합니다"
            >
              모의투자계좌 — 차단됨
            </span>
          </div>
          <p className="ds-caption">
            계좌는 실전으로 고정됩니다. 모의 계좌는 지원하지 않습니다.
          </p>
        </SettingsSection>

        {/* ③ 종목 마스터파일 — 상태 조회와 수집/갱신 */}
        <SettingsSection
          icon={<Database className="ds-icon ds-icon--sm" />}
          title="종목 마스터파일"
        >
          <div className="ds-grid-2">
            <div
              className="ds-card ds-stack"
              style={{ gap: 2, padding: "var(--ds-space-sm)" }}
            >
              <span className="ds-caption">KOSPI 종목</span>
              <span className="ds-data-lg ds-num" style={{ fontWeight: 600 }}>
                {formatCount(master?.kospi_count)}
              </span>
            </div>
            <div
              className="ds-card ds-stack"
              style={{ gap: 2, padding: "var(--ds-space-sm)" }}
            >
              <span className="ds-caption">KOSDAQ 종목</span>
              <span className="ds-data-lg ds-num" style={{ fontWeight: 600 }}>
                {formatCount(master?.kosdaq_count)}
              </span>
            </div>
          </div>
          <div className="ds-row">
            <span className="ds-caption" style={{ flex: 1 }}>
              {masterUpdated
                ? `마지막 갱신: ${formatTimestamp(masterUpdated)}`
                : masterError
                  ? "상태 조회 실패"
                  : master
                    ? "갱신 시각 정보 없음"
                    : "상태 조회 중…"}
            </span>
            {master ? (
              <span
                className={`ds-badge ds-direction-info ${master.needs_update ? "ds-badge--down" : "ds-badge--up"}`}
              >
                {master.needs_update ? "갱신 필요" : "최신"}
              </span>
            ) : null}
          </div>
          {masterError ? (
            <p className="ds-caption" style={{ color: "var(--ds-danger)" }}>
              {masterError}
            </p>
          ) : null}
          {masterMessage ? (
            <p className="ds-caption" style={{ color: "var(--ds-up-text)" }}>
              {masterMessage}
            </p>
          ) : null}
          <button
            type="button"
            className="ds-btn ds-btn--secondary"
            disabled={isCollecting}
            onClick={() => void handleCollectMaster()}
          >
            {isCollecting ? (
              <RefreshCw className="ds-icon ds-icon--sm animate-spin" />
            ) : (
              <Database className="ds-icon ds-icon--sm" />
            )}
            {isCollecting ? "수집 중…" : "마스터파일 수집/갱신"}
          </button>
          <p className="ds-caption">
            종목 검색 결과가 비었거나 갱신 필요로 표시되면 국내·미국 공식 마스터를
            다시 내려받아 서버 저장소를 갱신합니다. 실패한 시장은 기존 목록을 유지합니다.
          </p>
        </SettingsSection>

        {/* ④ 시세 인증 — 토큰 만료 시 정식 복구 표면 */}
        <SettingsSection
          icon={<Shield className="ds-icon ds-icon--sm" />}
          title="시세 인증"
        >
          <div className="ds-row">
            <span className="ds-caption" style={{ flex: 1 }}>
              현재 상태
            </span>
            <span
              className={`ds-badge ds-direction-info ${
                authLoading
                  ? "ds-badge--muted"
                  : auth.authenticated
                    ? "ds-badge--up"
                    : "ds-badge--down"
              }`}
            >
              {authLoading
                ? "조회 중…"
                : auth.authenticated
                  ? "인증됨"
                  : "미인증"}
            </span>
          </div>
          <div className="ds-row">
            <span className="ds-caption" style={{ flex: 1 }}>
              데이터 모드
            </span>
            <span className="ds-badge ds-badge--solid">
              {auth.mode_display} · 고정
            </span>
          </div>
          {auth.hts_id ? (
            <div className="ds-row">
              <span className="ds-caption" style={{ flex: 1 }}>
                HTS ID
              </span>
              <span className="ds-data-md ds-num">{auth.hts_id}</span>
            </div>
          ) : null}
          {authError ? (
            <p className="ds-caption" style={{ color: "var(--ds-danger)" }}>
              {authError}
            </p>
          ) : null}
          {!auth.authenticated ? (
            <button
              type="button"
              className="ds-btn ds-btn--secondary"
              disabled={authLoading}
              onClick={() => void handleProdLogin()}
            >
              {authLoading
                ? "인증 중…"
                : "한국투자증권 실전 시세 인증"}
            </button>
          ) : (
            <div className="ds-row" style={{ color: "var(--ds-up-text)" }}>
              <CheckCircle2 className="ds-icon ds-icon--sm" />
              <span className="ds-caption">
                인증 완료 · 시세와 호가는 실전 데이터 기준입니다.
              </span>
            </div>
          )}
        </SettingsSection>
      </div>
    </div>
  );
}

export default DeskSettingsModal;
