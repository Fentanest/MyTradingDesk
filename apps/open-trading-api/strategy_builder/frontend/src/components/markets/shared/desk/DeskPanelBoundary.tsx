"use client";

/**
 * 데스크 패널 단위 에러 경계 — 한 패널의 렌더 예외가 데스크 전체를 백지로
 * 만들지 않게 그 패널 자리에서만 멈춘다. React 의 에러 경계 API 는 아직
 * 클래스 전용이라 이 파일만 클래스 컴포넌트다.
 *
 * memo 경계(5Hz 라이브 경로)를 깨지 않는다 — 경계는 자식 element 를 그대로
 * 넘길 뿐이라 자식 `React.memo` 의 props 비교는 종전과 동일하게 동작한다.
 */

import { Component, type ErrorInfo, type ReactNode } from "react";

export class DeskPanelBoundary extends Component<
  {
    /** 폴백 카드에 적을 패널명(예: "호가"). */ label: string;
    /**
     * 값이 바뀌면 에러 상태를 자동으로 비운다(예: 선택 종목 코드) — 오류를 낸
     * 데이터 문맥을 떠났는데 폴백 카드가 수동 리셋을 기다리며 남는 것을 막는다.
     * key 리마운트 방식은 정상 경로에서도 자식(차트 인스턴스 등)을 매번 다시
     * 만들므로 쓰지 않는다(규칙 14).
     */
    resetKey?: unknown;
    children: ReactNode;
  },
  { error: Error | null }
> {
  state: { error: Error | null } = { error: null };

  static getDerivedStateFromError(error: Error) {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error(`[DeskPanelBoundary] ${this.props.label} 패널 렌더 오류`, error, info.componentStack);
  }

  componentDidUpdate(prev: { resetKey?: unknown }) {
    if (this.state.error !== null && !Object.is(prev.resetKey, this.props.resetKey)) {
      this.setState({ error: null });
    }
  }

  render() {
    const { error } = this.state;
    if (error === null) return this.props.children;
    return (
      <div className="ds-card ds-stack" style={{ alignItems: "flex-start" }}>
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>{this.props.label}</span>
        <span className="ds-data-sm" style={{ color: "var(--ds-down)" }}>
          패널을 그리는 중 오류가 발생했습니다{error.message ? ` — ${error.message}` : ""}
        </span>
        {/* 리셋 = 경계 상태만 비우고 재렌더 — 원인 데이터가 그대로면 다시 잡힌다. */}
        <button className="ds-btn ds-btn--sm ds-btn--utility" onClick={() => this.setState({ error: null })}>
          다시 시도
        </button>
      </div>
    );
  }
}
