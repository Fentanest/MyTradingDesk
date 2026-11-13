import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import { test } from "node:test";

/**
 * 빈 차트 고지가 **캔버스 위에** 있는지 고정한다.
 *
 * ── 왜 이 테스트가 있나 ────────────────────────────────────────────────────
 * 2026-08-17, 빈 축(NXT 미체결) 고지를 만들고 문자열 생성까지 테스트로 덮었는데
 * **화면에는 한 글자도 안 나왔다.** DOM 에는 문구가 있고 `getComputedStyle` 도
 * `visible`/`opacity:1` 이라 기존 테스트가 전부 통과했다. 실제로는
 * lightweight-charts 가 같은 뷰포트에 주입하는 캔버스 두 장(z-index 1·2) 밑에
 * 오버레이가 깔려 있었다 — 위치지정 형제끼리는 DOM 순서보다 z-index 가 이기므로
 * `zIndex` 를 생략한 `auto`(=0)는 캔버스 아래다. playwright 히트테스트가
 * `elementFromPoint → CANVAS#z2` 를 돌려주고 스크린샷에 격자선만 찍혀서야 잡혔다.
 *
 * ── 이 테스트가 하지 '않는' 것 ────────────────────────────────────────────
 * 이 워크스페이스의 러너는 `node --test` 라 DOM 도 레이아웃 엔진도 없다. 그래서
 * 이것은 **렌더 검증이 아니라 소스 불변식 고정**이다 — 진짜 가시성은 e2e
 * (playwright 히트테스트/스크린샷)로만 증명된다. 그 사실을 숨기지 않기 위해
 * 파일 이름과 이 주석에 적어 둔다. 여기서 막는 것은 딱 하나, "다음 사람이 이
 * 블록을 손대면서 zIndex 를 다시 떨어뜨리는 것"이다.
 */

const HERE = dirname(fileURLToPath(import.meta.url));
const SOURCE = readFileSync(join(HERE, "DeskChartPanel.tsx"), "utf8");

/** 오버레이 `<div>` 의 style 블록만 잘라낸다(`data-desk-chart-empty` 앵커 기준). */
function emptyOverlayStyle(): string {
  const anchor = SOURCE.indexOf("data-desk-chart-empty");
  assert.notEqual(
    anchor,
    -1,
    "빈 상태 오버레이의 `data-desk-chart-empty` 앵커가 사라졌다 — 이 테스트가 무엇을 지키는지 다시 정하고 앵커를 붙여라",
  );
  const open = SOURCE.indexOf("style={{", anchor);
  assert.notEqual(open, -1, "오버레이에 style 블록이 없다");
  const close = SOURCE.indexOf("}}", open);
  assert.notEqual(close, -1, "오버레이 style 블록이 닫히지 않았다");
  return SOURCE.slice(open, close);
}

function zIndexOf(style: string, label: string): number {
  const m = /zIndex:\s*(\d+)/.exec(style);
  assert.ok(m, `${label} 에 zIndex 가 없다 — 생략하면 auto(=0)라 차트 캔버스(1·2) 밑에 깔린다`);
  return Number(m[1]);
}

test("빈 차트 고지 오버레이는 차트 캔버스보다 위에 있다", () => {
  const z = zIndexOf(emptyOverlayStyle(), "빈 상태 오버레이");
  // lightweight-charts 가 뷰포트에 주입하는 캔버스는 z-index 1·2 다.
  assert.ok(z > 2, `오버레이 zIndex=${z} 는 차트 캔버스(1·2) 밑이다 — 고지가 화면에 안 보인다`);
});

test("빈 차트 고지는 형제 크로스헤어 readout 보다도 위에 있다", () => {
  // readout 은 같은 뷰포트의 형제이고 `position:absolute; zIndex:5` 다. 고지가
  // 그보다 아래면 커서가 지나갈 때 문구가 가려진다.
  const readout = /ds-desk-chart-readout[\s\S]{0,400}?zIndex:\s*(\d+)/.exec(SOURCE);
  assert.ok(readout, "크로스헤어 readout 의 zIndex 를 찾지 못했다 — 이 테스트의 기준점이 사라졌다");
  const z = zIndexOf(emptyOverlayStyle(), "빈 상태 오버레이");
  assert.ok(
    z >= Number(readout[1]),
    `오버레이 zIndex=${z} 가 readout(${readout[1]}) 보다 낮다`,
  );
});

test("빈 차트 고지 오버레이는 뷰포트를 덮는다", () => {
  const style = emptyOverlayStyle();
  // `inset: 0` + `position: absolute` 가 아니면 zIndex 를 올려도 덮을 영역이 없다.
  assert.match(style, /position:\s*"absolute"/, "오버레이가 absolute 가 아니다");
  assert.match(style, /inset:\s*0/, "오버레이가 inset:0 로 뷰포트를 덮지 않는다");
});
