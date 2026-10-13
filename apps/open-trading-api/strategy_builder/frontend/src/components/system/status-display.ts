export function systemStateLabel(state?: string | null): string {
  // Feed startup states and gateway probes, including downstream readiness.
  // An unknown state cannot be treated as a normal startup wait.
  const labels = new Map<string, string>([
    ["healthy", "정상"], ["fresh", "최신"], ["success", "정상"],
    ["ready", "준비 완료"], ["ok", "정상"], ["live", "정상"],
    ["streaming", "실시간 수신 중"],
    ["idle", "대기"], ["waiting", "대기"], ["initializing", "초기화 중"],
    ["starting", "연결 준비 중"], ["connecting", "연결 중"],
    ["reconnecting", "재연결 중"], ["waiting_coordinator", "증권사 연결 관리 서비스 대기"],
    ["stopped", "중지됨"],
    ["config_error", "설정 오류"], ["not_configured", "설정 누락 · 점검 필요"],
    ["invalid_configuration", "설정 오류"], ["invalid_response", "응답 오류"],
    ["not_ready", "서비스 준비 실패 · 점검 필요"],
    ["degraded", "일부 연결 불안정"], ["unavailable", "확인 불가"],
    ["unreachable", "연결 안 됨"], ["unhealthy", "점검 필요"],
    ["timeout", "응답 지연"], ["stale", "갱신 지연"],
  ]);
  return labels.get(state ?? "") ?? "상태 점검 필요";
}
export function systemServiceLabel(name: string): string {
  return ({"core-engine":"거래 엔진","api-gateway":"API 연결","market-feed":"시세 연결","context-service":"종목 정보", "ls-coordinator":"증권사 연결 관리", "ls-market-feed":"실시간 시세", redis:"실시간 데이터 저장",tradingagents:"AI 분석", "trading-agents":"AI 분석"} as Record<string,string>)[name] ?? "연결 서비스";
}
