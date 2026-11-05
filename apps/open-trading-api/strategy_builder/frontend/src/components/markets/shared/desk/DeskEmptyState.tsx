"use client";

/**
 * 빈 상태 프리미티브 — **목업을 걷어낸 자리에 무엇을 그릴지**의 단일 규약.
 *
 * 데스크는 기본이 라이브 전용이다. 값이 아직 없을 때 그럴듯한 숫자를 그리면
 * (예: 시드 랜덤워크 캔들이 만든 "하이닉스 90만원대") 사용자는 그것을 시세로
 * 읽는다. 그래서 원칙은 넷이다.
 *
 *  P1. **숫자 자리에 숫자를 그리지 않는다.** 미도착 값은 `―` 또는 스켈레톤.
 *      `0` 도 금지 — 0 은 "값이 0"이라는 진술이라 그 자체가 가짜 숫자다.
 *  P2. **컨테이너 골격은 유지한다.** 카드 테두리·헤더·표 헤더는 남긴다.
 *      카드가 통째로 사라지면 레이아웃이 튀고 도착 시 리플로우가 인다.
 *  P3. **세 상태를 문구로 구분한다** — 불러오는 중 / 조회 실패 / 소스 미제공.
 *      빈칸 하나로 뭉치면 셋이 구별되지 않는다.
 *  P4. **실패·미제공은 자리에 사유를 남긴다.** 조용히 비우면 사용자가
 *      새로고침만 반복한다.
 *
 * 스켈레톤 CSS 는 이 파일 안에서 끝낸다(React 19 의 `<style href precedence>`
 * 호이스팅으로 head 에 1회만 올라간다) — 공용 `primitives.css` 를 건드리지
 * 않아 디자인 시스템과 충돌하지 않는다.
 */

import type { CSSProperties, ReactNode } from "react";

/**
 * 슬롯 하나의 상태. 라이브 어댑터의 2상태(`live` / `sample`)를 화면 표시용
 * 4상태로 넓힌 것 — 목업이 사라진 이상 "sample" 은 더 이상 표시가 아니라
 * "왜 값이 없는가"로 해석돼야 한다.
 */
export type DeskSlotPhase =
  | "empty"
  | "idle" // Domain deliberately not requested.
  | "pending" // 첫 응답 대기 — 스켈레톤
  | "live" // 실데이터 도착
  | "failed" // 조회 실패 — reason 에 사유
  | "unsupported"; // 이 시장/화면에 소스(또는 배선)가 없음 — reason 에 이유

export type DeskSlotStatus = { phase: DeskSlotPhase; reason?: string };

/** 상태 미지정 슬롯의 기본값 — "아직 안 왔다". */
export const DESK_SLOT_PENDING: DeskSlotStatus = { phase: "pending" };

/* ── 스켈레톤 ──────────────────────────────────────────────────────────── */

function DeskSkeletonStyle() {
  return (
    <style href="ds-desk-skeleton" precedence="default">{`
@keyframes ds-desk-skeleton-pulse { 0%, 100% { opacity: .45 } 50% { opacity: .85 } }
.ds-desk-skeleton {
  display: block;
  background: var(--ds-surface-sunken);
  border-radius: var(--ds-radius-sm);
  animation: ds-desk-skeleton-pulse 1.5s ease-in-out infinite;
}
@media (prefers-reduced-motion: reduce) { .ds-desk-skeleton { animation: none } }
`}</style>
  );
}

/** 값 한 칸짜리 스켈레톤 블록. 폭·높이는 그 자리에 들어올 값의 크기로 준다. */
export function DeskSkeleton({
  width = "100%", height = 12, style,
}: {
  width?: number | string;
  height?: number | string;
  style?: CSSProperties;
}) {
  return (
    <>
      <DeskSkeletonStyle />
      <span className="ds-desk-skeleton" style={{ width, height, ...style }} />
    </>
  );
}

/** 표/목록 자리의 여러 줄 스켈레톤. */
export function DeskSkeletonRows({
  rows = 4, height = 14, gap = 8, style,
}: {
  rows?: number;
  height?: number;
  gap?: number;
  style?: CSSProperties;
}) {
  return (
    <div style={{ display: "flex", flexDirection: "column", gap, width: "100%", ...style }}>
      <DeskSkeletonStyle />
      {Array.from({ length: rows }, (_, i) => (
        <span
          key={i}
          className="ds-desk-skeleton"
          // 마지막 줄만 짧게 — 목록이 "이어지다 끊긴" 느낌을 준다.
          style={{ height, width: i === rows - 1 ? "62%" : "100%" }}
        />
      ))}
    </div>
  );
}

/* ── 문구 ──────────────────────────────────────────────────────────────── */

/**
 * 상태 → 사용자 문구. 조사(을/를) 변형을 피하려고 주어를 앞에 두고 술어를
 * 고정한다 — `{주어} 불러오는 중…` / `{주어} 조회 실패 — {사유}`.
 */
/** API 진단을 거래 화면의 상태 안내로 바꾼다. 원문은 응답에 보존한다. */
export function deskUserReason(reason?: string): string | undefined {
  if (!reason) return undefined;
  if (/구간에 (?:일|주|월|연|년|\d+분)봉이 없습니다/.test(reason)) return "선택한 구간의 봉이 없습니다.";
  if (/calendar|장 달력|거래일.*확인|거래 창 확인/i.test(reason)) return "시세를 불러오지 못했습니다. 잠시 후 다시 시도해 주세요.";
  if (/권위 봉|missing_retryable/.test(reason)) return "차트 데이터를 다시 확인하고 있습니다.";
  if (/일봉.*부족/.test(reason)) return "지표 계산에 필요한 일봉이 부족합니다.";
  if (/timeout|request budget exceeded|타임아웃|HTTP 요청|예산\([^)]*\)\s*초과/i.test(reason)) return "응답이 늦어지고 있습니다. 잠시 후 다시 시도해 주세요.";
  if (/현재 연동 미지원|공식 축 미확인|소스 미제공|LS 등가/.test(reason)) return "선택한 시장은 제공되지 않는 자료입니다.";
  if (/미검증|미확인|검증|완전성|출처|증거|근거|미상|추정|가정|보수적|운영자|세션 파일|\b[45]\d\d\b|폴백|스냅샷|권위|캐시|귀속|공급 정책|API 관측|공식 입력|[a-z_]{3,}|HTS|\b0\d{3}\b|캔들스토어|시세 캐시|원문|공식 시트|파싱/i.test(reason)) return "자료를 불러오지 못했습니다. 잠시 후 다시 시도해 주세요.";
  return reason.replace(/\[[A-Z][A-Z0-9_-]*\]\s*/g, "");
}
export function deskSlotText(subject: string, status: DeskSlotStatus): string {
  if (status.phase === "empty") return `${subject} 자료 없음`;
  if (status.phase === "idle") return `${subject} 미조회`;
  if (status.phase === "pending") return status.reason === "조회 중" ? `${subject} 조회 중…` : `${subject} 불러오는 중…`;
  const reason = deskUserReason(status.reason);
  if (status.phase === "unsupported") return `${subject} · ${reason ?? "제공되지 않는 자료입니다."}`;
  if (status.phase === "failed") return `${subject} 조회 실패${reason ? ` — ${reason}` : ". 잠시 후 다시 시도해 주세요."}`;
  return reason ? `${subject} — ${reason}` : `${subject} 데이터가 없습니다.`;
}

/** 카드 **안쪽** 한 줄 빈 상태 문구. 골격(헤더·표 헤더)은 호출부가 남긴다. */
export function DeskEmptyNote({
  subject, status, align = "center", style, onRetry,
}: {
  subject: string;
  status: DeskSlotStatus;
  align?: "center" | "left";
  style?: CSSProperties;
  /** 실패했을 때만 「다시 시도」 버튼을 붙인다. */
  onRetry?: () => void;
}) {
  const fail = status.phase === "failed";
  return (
    <div
      className="ds-data-md"
      style={{
        color: fail ? "var(--ds-down-text)" : "var(--ds-ink-muted)",
        padding: "var(--ds-space-lg) var(--ds-space-md)",
        textAlign: align,
        ...style,
      }}
    >
      {deskSlotText(subject, status)}
      {fail && onRetry ? (
        <div style={{ marginTop: "var(--ds-space-sm)" }}>
          <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" onClick={onRetry}>다시 시도</button>
        </div>
      ) : null}
    </div>
  );
}

/**
 * 슬롯 하나를 통째로 대신하는 카드. 패널이 아예 그려질 수 없을 때 쓴다.
 * 헤더(제목)를 남겨 탭·레일의 자리와 높이가 유지된다(P2).
 */
export function DeskEmptyCard({
  title, subject, status, rows = 4, fill = false, extra, badge,
}: {
  title: string;
  subject?: string;
  status: DeskSlotStatus;
  /** 스켈레톤 줄 수 — 도착 대기(pending)에서만 그린다. */
  rows?: number;
  /** 메인 영역처럼 남는 세로를 다 먹어야 하는 자리. */
  fill?: boolean;
  extra?: ReactNode;
  /** 입력 대기처럼 phase 배지가 맞지 않는 경우의 헤더 배지. */
  badge?: string;
}) {
  const pending = status.phase === "pending";
  return (
    <div
      className="ds-card ds-card--flush"
      style={fill ? { flex: 1, minHeight: 0, display: "flex", flexDirection: "column" } : undefined}
    >
      <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>{title}</span>
        <span role="status" className="ds-caption">
          {/* `live` 는 "응답은 왔는데 자료가 없다"이지 "배선이 없다"가 아니다.
              else 로 떨어뜨리면 두 상태가 같은 배지("소스 미제공")로 보이고,
              사용자는 전자를 후자로 읽어 다시 시도하지 않는다. */}
          {badge ? badge : pending
            ? "불러오는 중"
            : status.phase === "failed"
              ? "조회 실패"
              : status.phase === "live"
                ? "자료 없음"
                : "미제공"}
        </span>
      </div>
      <div style={{ padding: "var(--ds-space-md)", flex: fill ? 1 : undefined, minHeight: 0 }}>
        {pending && <DeskSkeletonRows rows={rows} />}
        <DeskEmptyNote subject={subject ?? title} status={status} />
        {extra}
      </div>
    </div>
  );
}
