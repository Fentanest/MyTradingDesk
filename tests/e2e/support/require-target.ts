/**
 * e2e 는 대상 주소를 암묵적 기본값으로 정하지 않는다. 대상이 없으면 시험을 시작하기 전에 실패한다 —
 * 예전에는 미지정 시 http://127.0.0.1:8080(이 호스트의 가동 웹 관문)으로 갔다. 격리 실행은
 * playwright.n13.config.ts(자체 격리 서버 주소를 채움), 가동 환경을 대상으로 하려면 WEB_GATEWAY_URL 을 직접 준다.
 */

/** 시험이 쓰는 대상 주소 — 이 모듈 한 곳에서만 읽는다(스펙마다 개별 대체값을 두지 않는다). 실행 시점에는
 * 아래 globalSetup 이 비어 있지 않음을 보장한다. 목록화(--list)처럼 시험을 실행하지 않을 때는 빈 값일 수 있다. */
export const gateway = process.env.WEB_GATEWAY_URL?.trim() ?? "";
export default function requireExplicitTarget(): void {
  if (!process.env.WEB_GATEWAY_URL?.trim()) {
    throw new Error(
      "WEB_GATEWAY_URL 이 지정되지 않았습니다. e2e 는 대상 주소를 명시해야 합니다(가동 웹 관문을 기본값으로 쓰지 않음). " +
      "격리 실행: --config=playwright.n13.config.ts · 특정 환경 대상: WEB_GATEWAY_URL=<주소> 를 직접 지정",
    );
  }
}
