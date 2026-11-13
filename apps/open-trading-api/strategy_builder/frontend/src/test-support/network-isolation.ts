/**
 * 프런트 단위 시험 공통 초기화 — 모든 `*.test.ts(x)` 의 **첫 import** 다(정적 검사: network-isolation.test.ts).
 *
 * 제품 API·스트림 모듈(`src/lib/api/client.ts` 등)은 적재 시점에 주소를 정하고, 지정이 없으면 브라우저 밖 기본값
 * 127.0.0.1:2997(이 호스트의 가동 게이트웨이)을 쓴다. 시험이 어떤 방법으로 실행되든(npm test·`node --test`·
 * `--test` 없는 직접 실행·tz-matrix) 이 파일이 제품 모듈보다 먼저 적재되어 주소를 닫힌 값으로 고정한다.
 * 실행기 옵션에 기대지 않는다. 명시적으로 준 주소는 그대로 둔다. 제품 코드는 시험을 알지 못한다.
 */
export const TEST_CLOSED_API_BASE = "http://127.0.0.1:1";

if (!process.env.NEXT_PUBLIC_API_URL) process.env.NEXT_PUBLIC_API_URL = TEST_CLOSED_API_BASE;
